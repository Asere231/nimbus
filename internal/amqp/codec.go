// Package amqp is an AMQP 1.0 server: the wire format, the connection, its
// sessions and links, and request-response nodes. It knows nothing about any
// cloud. Azure's Service Bus and Event Hubs are what is behind it.
//
// From the OASIS AMQP 1.0 specification (types, transport, messaging and
// security) as Service Bus's protocol guide describes its use of it, and from
// what azure-servicebus 7.15.0 and azure-eventhub 5.15.1 send (measured
// 2026-12-23). What the clouds here do not need is refused, not ignored:
// transactions, resuming a link's unsettled state, and SCRAM.
package amqp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"
)

// The Go types of AMQP values. Whatever is not here decodes to the obvious Go
// type: string, []byte, bool, the sized integers and floats, []any for a list.
type (
	// Symbol is an ASCII constant, a type of its own on the wire.
	Symbol string
	UUID   [16]byte
	// Map keeps its order, since a described composite may depend on it.
	Map []Pair
	// Array is a list of one type.
	Array []any
	// Described is a value with a descriptor, a ulong or a symbol.
	Described struct{ Descriptor, Value any }
	// raw is a decimal, which Nimbus stores and hands back unread.
	raw struct {
		code byte
		b    []byte
	}
	Pair struct{ Key, Value any }
)

func (u UUID) String() string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

// Get finds a key by its text, whether it is a symbol or a string.
func (m Map) Get(key string) any {
	for _, p := range m {
		if Text(p.Key) == key {
			return p.Value
		}
	}
	return nil
}

// Set replaces a key, or adds it.
func (m Map) Set(key, value any) Map {
	for i, p := range m {
		if Text(p.Key) == Text(key) {
			out := append(Map(nil), m...)
			out[i].Value = value
			return out
		}
	}
	return append(append(Map(nil), m...), Pair{key, value})
}

// Without is the map less one key.
func (m Map) Without(key string) Map {
	var out Map
	for _, p := range m {
		if Text(p.Key) != key {
			out = append(out, p)
		}
	}
	return out
}

// Text is a string or a symbol as a string, and "" for anything else.
func Text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case Symbol:
		return string(x)
	}
	return ""
}

// Int is any integer as an int64.
func Int(v any) (int64, bool) {
	switch x := v.(type) {
	case uint8:
		return int64(x), true
	case uint16:
		return int64(x), true
	case uint32:
		return int64(x), true
	case uint64:
		return int64(x), x <= math.MaxInt64
	case int8:
		return int64(x), true
	case int16:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	}
	return 0, false
}

// List is a list's or an array's elements.
func List(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case Array:
		return x
	}
	return nil
}

var errShort = errors.New("the AMQP value is cut short")

const maxDepth = 32

// maxHollow is how many elements that take no bytes, a null, a boolean or a
// zero in an array, one value may have altogether. Their count is only a claim,
// and a few bytes could otherwise ask for a million of them.
const maxHollow = 4096

type decoder struct {
	b      []byte
	hollow *int
}

// Decode reads one value and answers what follows it.
func Decode(b []byte) (any, []byte, error) {
	d := decoder{b, new(int)}
	v, err := d.value(0)
	return v, d.b, err
}

func (d *decoder) take(n int) ([]byte, error) {
	if n < 0 || n > len(d.b) {
		return nil, errShort
	}
	out := d.b[:n:n]
	d.b = d.b[n:]
	return out, nil
}

func (d *decoder) value(depth int) (any, error) {
	if depth > maxDepth {
		return nil, errors.New("the AMQP value is nested too deeply")
	}
	c, err := d.take(1)
	if err != nil {
		return nil, err
	}
	if c[0] == 0 {
		desc, err := d.value(depth + 1)
		if err != nil {
			return nil, err
		}
		v, err := d.value(depth + 1)
		return Described{desc, v}, err
	}
	return d.body(c[0], depth)
}

// body reads a value whose constructor has been read.
func (d *decoder) body(code byte, depth int) (any, error) {
	switch code {
	case 0x40:
		return nil, nil
	case 0x41:
		return true, nil
	case 0x42:
		return false, nil
	case 0x43:
		return uint32(0), nil
	case 0x44:
		return uint64(0), nil
	case 0x45:
		return []any{}, nil
	}
	var width int
	switch code >> 4 {
	case 0x5:
		width = 1
	case 0x6:
		width = 2
	case 0x7:
		width = 4
	case 0x8:
		width = 8
	case 0x9:
		width = 16
	case 0xa, 0xc, 0xe:
		n, err := d.take(1)
		if err != nil {
			return nil, err
		}
		width = int(n[0])
	case 0xb, 0xd, 0xf:
		n, err := d.take(4)
		if err != nil {
			return nil, err
		}
		width = int(int32(binary.BigEndian.Uint32(n)))
	default:
		return nil, fmt.Errorf("0x%02x is not an AMQP type", code)
	}
	b, err := d.take(width)
	if err != nil {
		return nil, err
	}
	be := binary.BigEndian
	switch code {
	case 0x56:
		return b[0] == 1, nil
	case 0x50:
		return b[0], nil
	case 0x51:
		return int8(b[0]), nil
	case 0x52:
		return uint32(b[0]), nil
	case 0x53:
		return uint64(b[0]), nil
	case 0x54:
		return int32(int8(b[0])), nil
	case 0x55:
		return int64(int8(b[0])), nil
	case 0x60:
		return be.Uint16(b), nil
	case 0x61:
		return int16(be.Uint16(b)), nil
	case 0x70:
		return be.Uint32(b), nil
	case 0x71:
		return int32(be.Uint32(b)), nil
	case 0x72:
		return math.Float32frombits(be.Uint32(b)), nil
	case 0x80:
		return be.Uint64(b), nil
	case 0x81:
		return int64(be.Uint64(b)), nil
	case 0x82:
		return math.Float64frombits(be.Uint64(b)), nil
	case 0x83:
		return time.UnixMilli(int64(be.Uint64(b))).UTC(), nil
	case 0x73, 0x74, 0x84, 0x94:
		return raw{code, append([]byte(nil), b...)}, nil
	case 0x98:
		return UUID(b), nil
	case 0xa0, 0xb0:
		return append([]byte{}, b...), nil
	case 0xa1, 0xb1:
		return string(b), nil
	case 0xa3, 0xb3:
		return Symbol(b), nil
	case 0xc0, 0xc1, 0xe0, 0xd0, 0xd1, 0xf0:
		return compound(code, decoder{b, d.hollow}, depth)
	}
	return nil, fmt.Errorf("0x%02x is not an AMQP type", code)
}

func compound(code byte, d decoder, depth int) (any, error) {
	var count int
	if code>>4 == 0xc || code>>4 == 0xe {
		n, err := d.take(1)
		if err != nil {
			return nil, err
		}
		count = int(n[0])
	} else {
		n, err := d.take(4)
		if err != nil {
			return nil, err
		}
		count = int(int32(binary.BigEndian.Uint32(n)))
	}
	// Every element of a list or a map takes a byte, so a count past what is
	// there is a lie worth no allocation.
	if count < 0 || count > len(d.b)+1 && code != 0xe0 && code != 0xf0 || count > 1<<20 {
		return nil, errShort
	}
	if code == 0xe0 || code == 0xf0 {
		c, err := d.take(1)
		if err != nil {
			return nil, err
		}
		var desc any
		described := c[0] == 0
		if described {
			if desc, err = d.value(depth + 1); err != nil {
				return nil, err
			}
			if c, err = d.take(1); err != nil {
				return nil, err
			}
		}
		if c[0]>>4 == 4 {
			if *d.hollow += count; *d.hollow > maxHollow {
				return nil, fmt.Errorf("an AMQP value has more than %d elements without bytes of their own", maxHollow)
			}
		}
		out := Array{}
		for i := 0; i < count; i++ {
			v, err := d.body(c[0], depth+1)
			if err != nil {
				return nil, err
			}
			if described {
				v = Described{desc, v}
			}
			out = append(out, v)
		}
		return out, nil
	}
	items := make([]any, 0, count)
	for i := 0; i < count; i++ {
		v, err := d.value(depth + 1)
		if err != nil {
			return nil, err
		}
		items = append(items, v)
	}
	if code == 0xc0 || code == 0xd0 {
		return items, nil
	}
	if len(items)%2 != 0 {
		return nil, errors.New("an AMQP map has a key without a value")
	}
	m := Map{}
	for i := 0; i < len(items); i += 2 {
		m = append(m, Pair{items[i], items[i+1]})
	}
	return m, nil
}

// Encode appends a value. Wide constructors are used throughout except where a
// client is known to care, since a reader must take either.
func Encode(b []byte, v any) []byte {
	be := binary.BigEndian
	switch x := v.(type) {
	case nil:
		return append(b, 0x40)
	case bool:
		if x {
			return append(b, 0x41)
		}
		return append(b, 0x42)
	case uint8:
		return append(b, 0x50, x)
	case uint16:
		return be.AppendUint16(append(b, 0x60), x)
	case uint32:
		if x < 256 {
			return append(b, 0x52, byte(x))
		}
		return be.AppendUint32(append(b, 0x70), x)
	case uint64:
		if x < 256 {
			return append(b, 0x53, byte(x))
		}
		return be.AppendUint64(append(b, 0x80), x)
	case int8:
		return append(b, 0x51, byte(x))
	case int16:
		return be.AppendUint16(append(b, 0x61), uint16(x))
	case int32:
		return be.AppendUint32(append(b, 0x71), uint32(x))
	case int64:
		return be.AppendUint64(append(b, 0x81), uint64(x))
	case int:
		return Encode(b, int32(x))
	case float32:
		return be.AppendUint32(append(b, 0x72), math.Float32bits(x))
	case float64:
		return be.AppendUint64(append(b, 0x82), math.Float64bits(x))
	case time.Time:
		return be.AppendUint64(append(b, 0x83), uint64(x.UnixMilli()))
	case UUID:
		return append(append(b, 0x98), x[:]...)
	case raw:
		return append(append(b, x.code), x.b...)
	case []byte:
		return append(sized(b, 0xa0, len(x)), x...)
	case string:
		return append(sized(b, 0xa1, len(x)), x...)
	case Symbol:
		return append(sized(b, 0xa3, len(x)), x...)
	case Described:
		return Encode(Encode(append(b, 0), x.Descriptor), x.Value)
	case []any:
		if len(x) == 0 {
			return append(b, 0x45)
		}
		var body []byte
		for _, e := range x {
			body = Encode(body, e)
		}
		return counted(b, 0xd0, len(x), body)
	case Map:
		var body []byte
		for _, p := range x {
			body = Encode(Encode(body, p.Key), p.Value)
		}
		return counted(b, 0xd1, 2*len(x), body)
	case Array:
		return encodeArray(b, x)
	}
	panic(fmt.Sprintf("amqp: %T has no AMQP type", v))
}

func sized(b []byte, code byte, n int) []byte {
	if n < 256 {
		return append(b, code, byte(n))
	}
	return binary.BigEndian.AppendUint32(append(b, code+0x10), uint32(n))
}

func counted(b []byte, code byte, count int, body []byte) []byte {
	b = binary.BigEndian.AppendUint32(append(b, code), uint32(len(body)+4))
	return append(binary.BigEndian.AppendUint32(b, uint32(count)), body...)
}

// encodeArray writes every element after one constructor. Elements of more than
// one type, which no array read from a client has, are written as a list.
func encodeArray(b []byte, x Array) []byte {
	code := []byte{0xb3} // an empty array still names a type; symbol is as good as any
	var body []byte
	for i, e := range x {
		c, value := element(e)
		if i == 0 {
			code = c
		} else if !bytes.Equal(c, code) {
			return Encode(b, []any(x))
		}
		body = append(body, value...)
	}
	return counted(b, 0xf0, len(x), append(append([]byte(nil), code...), body...))
}

// element is a value's constructor and the bytes that follow it, in the form
// every value of its type can take.
func element(v any) (code, value []byte) {
	be := binary.BigEndian
	long := func(code byte, n int, s string) ([]byte, []byte) {
		return []byte{code}, append(be.AppendUint32(nil, uint32(n)), s...)
	}
	switch x := v.(type) {
	case bool:
		if x {
			return []byte{0x56}, []byte{1}
		}
		return []byte{0x56}, []byte{0}
	case uint32:
		return []byte{0x70}, be.AppendUint32(nil, x)
	case uint64:
		return []byte{0x80}, be.AppendUint64(nil, x)
	case []byte:
		return long(0xb0, len(x), string(x))
	case string:
		return long(0xb1, len(x), x)
	case Symbol:
		return long(0xb3, len(x), string(x))
	case Described:
		code, value = element(x.Value)
		return append(Encode([]byte{0}, x.Descriptor), code...), value
	case []any:
		if len(x) == 0 {
			return []byte{0xd0}, []byte{0, 0, 0, 4, 0, 0, 0, 0}
		}
	}
	whole := Encode(nil, v)
	return whole[:1], whole[1:]
}
