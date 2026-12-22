// Package avro writes Apache Avro object container files, which is the format
// the Azure blob change feed's log files are in.
//
// Stdlib-only, so this is hand-written. It is deliberately the smallest
// writer that satisfies a REAL reader rather than a general Avro library:
// what it has to satisfy is azure-storage-blob's own vendored reader
// (_shared/avro/datafile.py), which the change feed SDK uses, and that reader
// settles every question the specification leaves open here.
//
// From that reader, read on 2026-12-22:
//
//   - A file begins with the magic "Obj" followed by the format version, 1,
//     compared byte for byte ("Not an Avro data file").
//   - The header is itself a datum of a record carrying the magic as a
//     fixed(4), `meta` as a map of bytes, and `sync` as a fixed(16).
//   - The schema travels in the metadata under "avro.schema" and the reader
//     PARSES it to read any datum, so the schema in the file is the only
//     thing that decides how the bytes are read. A writer whose bytes
//     disagree with its own declared schema does not produce a wrong value:
//     it produces an unreadable file from that point on, because every datum
//     after it is decoded at the wrong offset.
//   - The codec is "avro.codec"; only "null" and "deflate" are accepted, and
//     Nimbus writes "null". Under that codec a block is a long count, a long
//     byte-size that the reader SKIPS, the data, then the sync marker.
//
// Nothing here compresses: a deflate block would be a second thing to get
// right for no gain, since the reader accepts null and the files are small.
package avro

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
)

// SyncSize is the length of the marker that ends every block. The reader
// reads exactly this many bytes after a block, so it is contract.
const SyncSize = 16

var magic = []byte{'O', 'b', 'j', 1}

// Writer writes one object container file.
type Writer struct {
	w      io.Writer
	schema map[string]any
	sync   [SyncSize]byte
	block  bytes.Buffer
	count  int64
	header bool
	err    error
}

// NewWriter starts a file carrying schemaJSON. The schema is checked here,
// rather than when the first record is appended, so a type the writer cannot
// encode is refused before any bytes are written -- a half-written file whose
// schema names something unencodable is worse than no file.
func NewWriter(w io.Writer, schemaJSON string) (*Writer, error) {
	var parsed any
	if err := json.Unmarshal([]byte(schemaJSON), &parsed); err != nil {
		return nil, fmt.Errorf("avro: the schema is not JSON: %w", err)
	}
	rec, _ := parsed.(map[string]any)
	if rec == nil {
		return nil, fmt.Errorf("avro: the schema must be a record object")
	}
	if err := checkSchema(parsed); err != nil {
		return nil, err
	}
	aw := &Writer{w: w, schema: rec}
	if _, err := rand.Read(aw.sync[:]); err != nil {
		return nil, err
	}
	return aw, aw.start(schemaJSON)
}

// newWriterWithSync is NewWriter with the marker chosen rather than random, so
// a test can compare a file byte for byte against one a real reader has
// already accepted. Production never calls it: a predictable marker is
// exactly what the marker exists not to be.
func newWriterWithSync(w io.Writer, schemaJSON string, sync [SyncSize]byte) (*Writer, error) {
	var parsed any
	if err := json.Unmarshal([]byte(schemaJSON), &parsed); err != nil {
		return nil, fmt.Errorf("avro: the schema is not JSON: %w", err)
	}
	rec, _ := parsed.(map[string]any)
	if rec == nil {
		return nil, fmt.Errorf("avro: the schema must be a record object")
	}
	if err := checkSchema(parsed); err != nil {
		return nil, err
	}
	aw := &Writer{w: w, schema: rec, sync: sync}
	return aw, aw.start(schemaJSON)
}

func (w *Writer) start(schemaJSON string) error {
	// The schema is written back as it was GIVEN, not re-marshalled from the
	// parse, so a reader comparing it sees what the caller declared.
	return w.writeHeader(schemaJSON)
}

func (w *Writer) writeHeader(schemaJSON string) error {
	var b bytes.Buffer
	b.Write(magic)
	// meta is a map of bytes: a long count, then each key and value, then a
	// zero count to end it.
	meta := map[string]string{"avro.schema": schemaJSON, "avro.codec": "null"}
	writeLong(&b, int64(len(meta)))
	// The order of a map's entries is not contract, but a stable one keeps
	// two files of the same schema byte-identical, which a test can compare.
	for _, k := range []string{"avro.codec", "avro.schema"} {
		writeBytes(&b, []byte(k))
		writeBytes(&b, []byte(meta[k]))
	}
	writeLong(&b, 0)
	b.Write(w.sync[:])
	_, err := w.w.Write(b.Bytes())
	w.header = err == nil
	return err
}

// Append encodes one record against the schema.
func (w *Writer) Append(rec map[string]any) error {
	if w.err != nil {
		return w.err
	}
	var b bytes.Buffer
	if err := encode(&b, w.schema, rec); err != nil {
		return err
	}
	w.block.Write(b.Bytes())
	w.count++
	return nil
}

// Close writes the pending block. A file with no records is header-only,
// which is what the change feed's own initialisation file is.
func (w *Writer) Close() error {
	if w.err != nil {
		return w.err
	}
	if w.count == 0 {
		return nil
	}
	return w.flush()
}

func (w *Writer) flush() error {
	var b bytes.Buffer
	writeLong(&b, w.count)
	writeLong(&b, int64(w.block.Len()))
	b.Write(w.block.Bytes())
	b.Write(w.sync[:])
	_, err := w.w.Write(b.Bytes())
	w.block.Reset()
	w.count = 0
	w.err = err
	return err
}

// --- the binary encoding ---------------------------------------------------

// writeLong is Avro's zigzag varint, which every length and every int or long
// goes through.
func writeLong(b *bytes.Buffer, v int64) {
	u := uint64(v<<1) ^ uint64(v>>63)
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], u)
	b.Write(tmp[:n])
}

func writeBytes(b *bytes.Buffer, p []byte) {
	writeLong(b, int64(len(p)))
	b.Write(p)
}

// typeOf reads a schema node's type, which Avro writes either as a bare
// string ("long") or as an object ({"type":"map",...}) or as a union (a list).
func typeOf(node any) (string, map[string]any) {
	switch t := node.(type) {
	case string:
		return t, nil
	case map[string]any:
		if s, ok := t["type"].(string); ok {
			return s, t
		}
	case []any:
		return "union", map[string]any{"union": t}
	}
	return "", nil
}

// checkSchema refuses a type this writer cannot encode, BY NAME. A writer
// that silently skipped an unknown type would produce a file whose bytes do
// not match its own schema, which is unreadable rather than merely wrong.
func checkSchema(node any) error {
	kind, obj := typeOf(node)
	switch kind {
	case "null", "boolean", "int", "long", "float", "double", "bytes", "string":
		return nil
	case "record":
		for _, f := range asList(obj["fields"]) {
			fm, _ := f.(map[string]any)
			if fm == nil {
				return fmt.Errorf("avro: a record field is not an object")
			}
			if err := checkSchema(fm["type"]); err != nil {
				return err
			}
		}
		return nil
	case "map":
		return checkSchema(obj["values"])
	case "array":
		return checkSchema(obj["items"])
	case "union":
		for _, b := range asList(obj["union"]) {
			if err := checkSchema(b); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("avro: Nimbus's writer cannot encode the type %q", kind)
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func encode(b *bytes.Buffer, node any, v any) error {
	kind, obj := typeOf(node)
	switch kind {
	case "null":
		if v != nil {
			return fmt.Errorf("avro: null is declared but the value is %T", v)
		}
		return nil

	case "boolean":
		x, ok := v.(bool)
		if !ok {
			return fmt.Errorf("avro: boolean is declared but the value is %T", v)
		}
		if x {
			b.WriteByte(1)
		} else {
			b.WriteByte(0)
		}
		return nil

	case "int", "long":
		x, err := asInt64(v)
		if err != nil {
			return fmt.Errorf("avro: %s is declared but %w", kind, err)
		}
		writeLong(b, x)
		return nil

	case "float":
		x, err := asFloat(v)
		if err != nil {
			return fmt.Errorf("avro: float is declared but %w", err)
		}
		var p [4]byte
		binary.LittleEndian.PutUint32(p[:], math.Float32bits(float32(x)))
		b.Write(p[:])
		return nil

	case "double":
		x, err := asFloat(v)
		if err != nil {
			return fmt.Errorf("avro: double is declared but %w", err)
		}
		var p [8]byte
		binary.LittleEndian.PutUint64(p[:], math.Float64bits(x))
		b.Write(p[:])
		return nil

	case "string":
		x, ok := v.(string)
		if !ok {
			return fmt.Errorf("avro: string is declared but the value is %T", v)
		}
		writeBytes(b, []byte(x))
		return nil

	case "bytes":
		x, ok := v.([]byte)
		if !ok {
			return fmt.Errorf("avro: bytes is declared but the value is %T", v)
		}
		writeBytes(b, x)
		return nil

	case "record":
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("avro: a record is declared but the value is %T", v)
		}
		for _, f := range asList(obj["fields"]) {
			fm, _ := f.(map[string]any)
			name, _ := fm["name"].(string)
			fv, present := m[name]
			if !present {
				// A field the schema declares and the record does not carry
				// cannot be skipped: every later field would be decoded at
				// the wrong offset. A nullable field is written as null
				// through its union, which is explicit.
				return fmt.Errorf("avro: the record has no field %q, which the schema declares", name)
			}
			if err := encode(b, fm["type"], fv); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		return nil

	case "map":
		entries, err := asStringMap(v)
		if err != nil {
			return fmt.Errorf("avro: a map is declared but %w", err)
		}
		if len(entries) > 0 {
			writeLong(b, int64(len(entries)))
			for _, k := range sortedKeys(entries) {
				writeBytes(b, []byte(k))
				if err := encode(b, obj["values"], entries[k]); err != nil {
					return fmt.Errorf("map[%q]: %w", k, err)
				}
			}
		}
		writeLong(b, 0)
		return nil

	case "array":
		items, ok := v.([]any)
		if !ok {
			return fmt.Errorf("avro: an array is declared but the value is %T", v)
		}
		if len(items) > 0 {
			writeLong(b, int64(len(items)))
			for i, it := range items {
				if err := encode(b, obj["items"], it); err != nil {
					return fmt.Errorf("array[%d]: %w", i, err)
				}
			}
		}
		writeLong(b, 0)
		return nil

	case "union":
		// A union's value carries the branch INDEX, so the branch is chosen
		// here and written before the value. The first branch that encodes
		// is taken, which for the ["null", X] shape every change feed field
		// uses is exactly "null when nil, X otherwise".
		branches := asList(obj["union"])
		for i, br := range branches {
			var probe bytes.Buffer
			if err := encode(&probe, br, v); err == nil {
				writeLong(b, int64(i))
				b.Write(probe.Bytes())
				return nil
			}
		}
		return fmt.Errorf("avro: no branch of the union encodes a %T", v)
	}
	return fmt.Errorf("avro: Nimbus's writer cannot encode the type %q", kind)
}

func asInt64(v any) (int64, error) {
	switch x := v.(type) {
	case int64:
		return x, nil
	case int:
		return int64(x), nil
	case int32:
		return int64(x), nil
	case json.Number:
		return x.Int64()
	case float64:
		// A number that came back from JSON is a float64; one with a
		// fractional part is not a long and is refused rather than truncated.
		if x != math.Trunc(x) {
			return 0, fmt.Errorf("the value %v is not a whole number", x)
		}
		return int64(x), nil
	}
	return 0, fmt.Errorf("the value is %T", v)
}

func asFloat(v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case int:
		return float64(x), nil
	}
	return 0, fmt.Errorf("the value is %T", v)
}

func asStringMap(v any) (map[string]any, error) {
	switch x := v.(type) {
	case map[string]any:
		return x, nil
	case map[string]string:
		out := make(map[string]any, len(x))
		for k, s := range x {
			out[k] = s
		}
		return out, nil
	}
	return nil, fmt.Errorf("the value is %T", v)
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
