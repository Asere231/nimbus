// Package mqtttest is the client half of MQTT, for tests. It writes and reads
// packets with code of its own, so that a mistake in the broker's is not made
// twice.
package mqtttest

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

// Packet types a test names.
const (
	Connack    = 2
	Publish    = 3
	Puback     = 4
	Suback     = 9
	Unsuback   = 11
	Pingresp   = 13
	Disconnect = 14
	Auth       = 15
)

// Prop is one property, by its id. Value is a byte, uint16, uint32, int (a
// variable byte integer), string, []byte or [2]string.
type Prop struct {
	ID    byte
	Value any
}

// Packet is one the broker sent. Type 0 is the end of the connection.
type Packet struct {
	Type, Flags byte
	ID          uint16
	Session     bool   // CONNACK: one was there
	Code        byte   // CONNACK, PUBACK, DISCONNECT, AUTH
	Codes       []byte // SUBACK, UNSUBACK
	Topic       string
	Payload     []byte
	Props       map[byte]any
	User        [][2]string
	SubIDs      []int
}

func (p Packet) QoS() byte    { return p.Flags >> 1 & 3 }
func (p Packet) Retain() bool { return p.Flags&1 != 0 }
func (p Packet) Dup() bool    { return p.Flags&8 != 0 }

// Conn is a connection. Version is 4 or 5.
type Conn struct {
	T       *testing.T
	Net     net.Conn
	Version byte
	r       *bufio.Reader
	id      uint16
	early   []Packet // messages Reply read past
}

func New(t *testing.T, nc net.Conn, version byte) *Conn {
	t.Cleanup(func() { _ = nc.Close() })
	return &Conn{T: t, Net: nc, Version: version, r: bufio.NewReader(nc)}
}

// Login is a CONNECT.
type Login struct {
	ID        string
	Clean     bool
	KeepAlive uint16
	Username  string
	Password  string
	Props     []Prop
	Will      *Will
}

type Will struct {
	Topic   string
	Payload string
	QoS     byte
	Retain  bool
	Props   []Prop
}

func str(b []byte, s string) []byte {
	return append(binary.BigEndian.AppendUint16(b, uint16(len(s))), s...)
}

func varint(b []byte, n int) []byte {
	for n > 127 {
		b, n = append(b, byte(n)|0x80), n>>7
	}
	return append(b, byte(n))
}

func (c *Conn) props(b []byte, list []Prop) []byte {
	if c.Version != 5 {
		return b
	}
	var in []byte
	for _, p := range list {
		in = append(in, p.ID)
		switch v := p.Value.(type) {
		case byte:
			in = append(in, v)
		case uint16:
			in = binary.BigEndian.AppendUint16(in, v)
		case uint32:
			in = binary.BigEndian.AppendUint32(in, v)
		case int:
			in = varint(in, v)
		case string:
			in = str(in, v)
		case []byte:
			in = str(in, string(v))
		case [2]string:
			in = str(str(in, v[0]), v[1])
		default:
			c.T.Fatalf("a property of type %T", v)
		}
	}
	return append(varint(b, len(in)), in...)
}

// Send writes a packet as it is given.
func (c *Conn) Send(first byte, body []byte) {
	c.T.Helper()
	if _, err := c.Net.Write(append(varint([]byte{first}, len(body)), body...)); err != nil {
		c.T.Logf("writing: %v", err)
	}
}

// Connect sends a CONNECT and answers what came back.
func (c *Conn) Connect(l Login) Packet {
	c.T.Helper()
	flags := byte(0)
	if l.Clean {
		flags |= 2
	}
	b := append(str(nil, "MQTT"), c.Version, 0)
	b = c.props(binary.BigEndian.AppendUint16(b, l.KeepAlive), l.Props)
	b = str(b, l.ID)
	if w := l.Will; w != nil {
		flags |= 4 | w.QoS<<3
		if w.Retain {
			flags |= 0x20
		}
		b = str(str(c.props(b, w.Props), w.Topic), w.Payload)
	}
	if l.Username != "" {
		flags |= 0x80
		b = str(b, l.Username)
	}
	if l.Password != "" {
		flags |= 0x40
		b = str(b, l.Password)
	}
	b[7] = flags
	c.Send(1<<4, b)
	return c.Next()
}

// Subscribe asks for one filter and answers its SUBACK, or what came instead.
func (c *Conn) Subscribe(filter string, options byte, props ...Prop) Packet {
	c.T.Helper()
	c.id++
	b := c.props(binary.BigEndian.AppendUint16(nil, c.id), props)
	c.Send(8<<4|2, append(str(b, filter), options))
	return c.Next()
}

func (c *Conn) Unsubscribe(filter string) Packet {
	c.T.Helper()
	c.id++
	c.Send(10<<4|2, str(c.props(binary.BigEndian.AppendUint16(nil, c.id), nil), filter))
	return c.Next()
}

// Publish sends a message and does not wait. flags are the QoS and retain bits
// as they are on the wire; the packet's id is answered.
func (c *Conn) Publish(topic, payload string, flags byte, props ...Prop) uint16 {
	c.T.Helper()
	b := str(nil, topic)
	if flags&6 != 0 {
		c.id++
		b = binary.BigEndian.AppendUint16(b, c.id)
	}
	c.Send(3<<4|flags, append(c.props(b, props), payload...))
	return c.id
}

func (c *Conn) Ack(id uint16) { c.Send(4<<4, binary.BigEndian.AppendUint16(nil, id)) }

// Bye sends a DISCONNECT with a reason and closes.
func (c *Conn) Bye(code byte, props ...Prop) {
	var b []byte
	if c.Version == 5 && (code != 0 || len(props) > 0) {
		b = c.props([]byte{code}, props)
	}
	c.Send(14<<4, b)
	_ = c.Net.Close()
}

// Auth sends an AUTH and answers what came back.
func (c *Conn) Auth(code byte, props ...Prop) Packet {
	c.Send(15<<4, c.props([]byte{code}, props))
	return c.Next()
}

// Next is the next packet, waiting up to ten seconds.
func (c *Conn) Next() Packet {
	c.T.Helper()
	p, ok := c.Within(10 * time.Second)
	if !ok {
		c.T.Fatal("nothing came from the broker")
	}
	return p
}

// Reply is the answer of one type. A message may come before it, since a
// client that subscribes to what it publishes can get the message first; Next
// gives that one afterwards.
func (c *Conn) Reply(typ byte) Packet {
	c.T.Helper()
	var early []Packet
	p := c.Next()
	for ; p.Type == Publish && typ != Publish; p = c.Next() {
		early = append(early, p)
	}
	c.early = append(early, c.early...)
	if p.Type != typ {
		c.T.Fatalf("wanted a packet of type %d: %+v", typ, p)
	}
	return p
}

// Quiet fails when anything but a ping's answer comes, then or a moment after.
func (c *Conn) Quiet() {
	c.T.Helper()
	c.Send(12<<4, nil)
	if p := c.Next(); p.Type != Pingresp {
		c.T.Fatalf("expected nothing, and got %+v", p)
	}
	if p, ok := c.Within(50 * time.Millisecond); ok {
		c.T.Fatalf("expected nothing, and got %+v", p)
	}
}

// Within is Next with a wait of its own. ok is false when nothing came.
func (c *Conn) Within(d time.Duration) (Packet, bool) {
	if len(c.early) > 0 {
		p := c.early[0]
		c.early = c.early[1:]
		return p, true
	}
	c.T.Helper()
	_ = c.Net.SetReadDeadline(time.Now().Add(d))
	first, err := c.r.ReadByte()
	if err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			return Packet{}, false
		}
		return Packet{}, true
	}
	n, shift := 0, 0
	for {
		x, err := c.r.ReadByte()
		if err != nil {
			return Packet{}, true
		}
		n |= int(x&0x7f) << shift
		if shift += 7; x < 0x80 {
			break
		}
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(c.r, b); err != nil {
		return Packet{}, true
	}
	return c.parse(first, b), true
}

func (c *Conn) parse(first byte, b []byte) Packet {
	p := Packet{Type: first >> 4, Flags: first & 0xf}
	u16 := func() uint16 { v := binary.BigEndian.Uint16(b); b = b[2:]; return v }
	text := func() string { n := u16(); v := string(b[:n]); b = b[n:]; return v }
	vi := func() int {
		n, shift := 0, 0
		for {
			x := b[0]
			b = b[1:]
			n |= int(x&0x7f) << shift
			if shift += 7; x < 0x80 {
				return n
			}
		}
	}
	props := func() {
		if c.Version != 5 || len(b) == 0 {
			return
		}
		p.Props = map[byte]any{}
		n := vi()
		rest := b[n:]
		b = b[:n]
		for len(b) > 0 {
			id := b[0]
			b = b[1:]
			switch id {
			case 0x01, 0x24, 0x25, 0x28, 0x29, 0x2A:
				p.Props[id] = b[0]
				b = b[1:]
			case 0x13, 0x21, 0x22, 0x23:
				p.Props[id] = u16()
			case 0x02, 0x11, 0x18, 0x27:
				p.Props[id] = binary.BigEndian.Uint32(b)
				b = b[4:]
			case 0x0B:
				p.SubIDs = append(p.SubIDs, vi())
			case 0x26:
				k := text()
				p.User = append(p.User, [2]string{k, text()})
			case 0x03, 0x08, 0x09, 0x12, 0x15, 0x16, 0x1A, 0x1C, 0x1F:
				p.Props[id] = text()
			default:
				c.T.Errorf("the broker sent property 0x%02X", id)
				b = nil
			}
		}
		b = rest
	}
	switch p.Type {
	case Connack:
		p.Session, p.Code = b[0] == 1, b[1]
		b = b[2:]
		props()
	case Publish:
		p.Topic = text()
		if p.QoS() > 0 {
			p.ID = u16()
		}
		props()
		p.Payload = b
	case Puback:
		p.ID = u16()
		if len(b) > 0 {
			p.Code, b = b[0], b[1:]
			props()
		}
	case Suback, Unsuback:
		p.ID = u16()
		props()
		p.Codes = b
	case Disconnect, Auth:
		if len(b) > 0 {
			p.Code, b = b[0], b[1:]
			props()
		}
	}
	return p
}
