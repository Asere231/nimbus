package avro

import (
	"bytes"
	"strings"
	"testing"
)

// The writer is pinned against the reader that will really read it:
// azure-storage-blob's own vendored Avro (_shared/avro/datafile.py), which
// the change feed SDK uses. What that reader demands is the whole contract
// here -- see avro.go.

func schemaFor(t *testing.T) string {
	t.Helper()
	return `{"type":"record","name":"E","fields":[
		{"name":"n","type":"long"},
		{"name":"s","type":"string"},
		{"name":"b","type":"boolean"},
		{"name":"m","type":{"type":"map","values":"string"}},
		{"name":"u","type":["null","string"]}
	]}`
}

func TestAFileBeginsWithTheMagicAndCarriesItsSchema(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf, schemaFor(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got := buf.Bytes()
	// "Obj" plus the format version, which the reader compares byte for byte.
	if !bytes.HasPrefix(got, []byte("Obj\x01")) {
		t.Fatalf("file does not begin with the Avro magic: %q", got[:min(8, len(got))])
	}
	// The schema travels in the file, under the key the reader looks up.
	if !bytes.Contains(got, []byte("avro.schema")) {
		t.Error("the header does not carry avro.schema, which the reader parses to read any datum")
	}
	// The codec is declared rather than left to a default, so a reader that
	// requires the key finds it; null is the only one Nimbus writes.
	if !bytes.Contains(got, []byte("avro.codec")) || !bytes.Contains(got, []byte("null")) {
		t.Error("the header does not declare the null codec")
	}
}

// A sync marker is 16 bytes and ends every block. The reader reads exactly
// that many after a block and compares them, so a short or absent one is an
// unreadable file.
func TestEveryBlockEndsWithTheSixteenByteSyncMarker(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewWriter(&buf, schemaFor(t))
	if err := w.Append(map[string]any{"n": int64(1), "s": "a", "b": true, "m": map[string]string{}, "u": nil}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got := buf.Bytes()
	sync := got[4+0:] // the marker is the last 16 bytes of the header, and of each block
	_ = sync
	if len(got) < SyncSize {
		t.Fatalf("file is shorter than one sync marker: %d bytes", len(got))
	}
	tail := got[len(got)-SyncSize:]
	// The marker that ends the block is the one declared in the header.
	if !bytes.Contains(got[:len(got)-SyncSize], tail) {
		t.Error("the marker ending the block is not the one the header declared")
	}
}

// A value that is not what the schema says must be REFUSED, never written.
// A file whose bytes disagree with its own schema is not a readable file: the
// reader decodes by the schema, so a long written where a string was declared
// makes every datum after it garbage, and the failure appears in the consumer
// rather than here.
func TestAValueThatDoesNotMatchTheSchemaIsRefused(t *testing.T) {
	for _, tc := range []struct {
		what string
		rec  map[string]any
	}{
		{"a string where a long is declared", map[string]any{"n": "no", "s": "a", "b": true, "m": map[string]string{}, "u": nil}},
		{"a number where a string is declared", map[string]any{"n": int64(1), "s": 7, "b": true, "m": map[string]string{}, "u": nil}},
		{"a missing field", map[string]any{"n": int64(1), "b": true, "m": map[string]string{}, "u": nil}},
	} {
		var buf bytes.Buffer
		w, _ := NewWriter(&buf, schemaFor(t))
		if err := w.Append(tc.rec); err == nil {
			t.Errorf("%s was written rather than refused", tc.what)
		}
	}
}

func TestAnUnknownSchemaTypeIsRefusedByName(t *testing.T) {
	var buf bytes.Buffer
	_, err := NewWriter(&buf, `{"type":"record","name":"E","fields":[{"name":"x","type":"decimal"}]}`)
	if err == nil {
		t.Fatal("a type the writer cannot encode was accepted")
	}
	if !strings.Contains(err.Error(), "decimal") {
		t.Errorf("the refusal does not name the type it could not encode: %v", err)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
