// Package mqtt is a broker for MQTT 3.1.1 and 5.0, as much of both as Azure
// Event Grid's broker has: quality of service 0 and 1, sessions that outlive
// their connection, wills, retained messages, shared subscriptions, topic
// aliases and flow control. Who a client is and what it may do is asked of a
// Policy.
//
// From the OASIS specifications, and from Microsoft's "MQTT features supported
// by the Azure Event Grid MQTT broker" for the limits and for what differs
// (read 2026-12-23).
package mqtt

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// Packet types.
const (
	tConnect = iota + 1
	tConnack
	tPublish
	tPuback
	tPubrec
	tPubrel
	tPubcomp
	tSubscribe
	tSuback
	tUnsubscribe
	tUnsuback
	tPingreq
	tPingresp
	tDisconnect
	tAuth
)

// Reason codes, MQTT 5's. A 3.1.1 client is told the nearest its version has,
// which is often only that the connection ends.
type Reason byte

const (
	Success             Reason = 0x00
	NoSubscription      Reason = 0x11
	Reauthenticate      Reason = 0x19
	Malformed           Reason = 0x81
	ProtocolError       Reason = 0x82
	NotSupported        Reason = 0x83
	BadVersion          Reason = 0x84
	BadClientID         Reason = 0x85
	BadCredentials      Reason = 0x86
	NotAuthorized       Reason = 0x87
	ShuttingDown        Reason = 0x8B
	BadAuthMethod       Reason = 0x8C
	KeepAliveTimeout    Reason = 0x8D
	TakenOver           Reason = 0x8E
	BadFilter           Reason = 0x8F
	BadTopic            Reason = 0x90
	BadAlias            Reason = 0x94
	TooLarge            Reason = 0x95
	QuotaExceeded       Reason = 0x97
	BadPayload          Reason = 0x99
	QoSNotSupported     Reason = 0x9B
	administrative      Reason = 0x98
	withWill            Reason = 0x04
	maxPacket                  = 1 << 20 // "a message size limit of 1 MB"
	maxAliases                 = 10
	maxKeepAlive               = 1160
	protocol311, proto5        = 4, 5
)

// Fault is why a connection ends or a packet is refused.
type Fault struct {
	Code Reason
	Text string
	// Kind is the disconnectionReason Event Grid reports; "" is ClientError.
	Kind string
}

func (f *Fault) Error() string { return fmt.Sprintf("%s (0x%02X)", f.Text, byte(f.Code)) }

func fault(code Reason, format string, args ...any) *Fault {
	return &Fault{Code: code, Text: fmt.Sprintf(format, args...)}
}

// Message is a published message.
type Message struct {
	Topic         string      `json:"topic"`
	Payload       []byte      `json:"payload,omitempty"`
	QoS           byte        `json:"qos,omitempty"`
	Retain        bool        `json:"retain,omitempty"`
	UTF8          *bool       `json:"utf8,omitempty"` // the payload format indicator, nil when none was sent
	ContentType   string      `json:"contentType,omitempty"`
	ResponseTopic string      `json:"responseTopic,omitempty"`
	Correlation   []byte      `json:"correlation,omitempty"`
	User          [][2]string `json:"user,omitempty"`
	At            time.Time   `json:"at"`
	Expires       time.Time   `json:"expires,omitempty"`
}

func (m *Message) gone(now time.Time) bool { return !m.Expires.IsZero() && !now.Before(m.Expires) }

// Size is a message's, headers included.
func (m *Message) Size() int {
	n := len(m.Topic) + len(m.Payload) + len(m.ContentType) + len(m.ResponseTopic) + len(m.Correlation)
	for _, u := range m.User {
		n += len(u[0]) + len(u[1])
	}
	return n
}

// properties are MQTT 5's, of any packet. A nil pointer is one not sent.
type properties struct {
	utf8                                   *bool
	expiry, sessionExpiry, delay, maxSize  *uint32
	receiveMax, aliasMax, alias, keepAlive *uint16
	contentType, responseTopic             string
	authMethod, assignedID, why            string
	correlation, authData                  []byte
	subIDs                                 []int
	user                                   [][2]string
	oneQoS                                 bool // CONNACK: the most is 1
}

// Property ids, and the packets each may be in.
var propertyOf = map[int]string{
	0x01: "publish will", 0x02: "publish will", 0x03: "publish will", 0x08: "publish will", 0x09: "publish will",
	0x0B: "publish subscribe", 0x11: "connect disconnect", 0x15: "connect auth", 0x16: "connect auth", 0x17: "connect", 0x18: "will",
	0x19: "connect", 0x1F: "ack disconnect auth", 0x21: "connect", 0x22: "connect", 0x23: "publish",
	0x26: "publish will connect ack subscribe unsubscribe disconnect auth", 0x27: "connect",
}

type reader struct {
	b   []byte
	err *Fault
}

func (r *reader) take(n int) []byte {
	if r.err != nil || n > len(r.b) {
		if r.err == nil {
			r.err = fault(Malformed, "the packet ends before its fields do")
		}
		return nil
	}
	p := r.b[:n]
	r.b = r.b[n:]
	return p
}

func (r *reader) u8() byte {
	if p := r.take(1); p != nil {
		return p[0]
	}
	return 0
}

func (r *reader) u16() uint16 {
	if p := r.take(2); p != nil {
		return binary.BigEndian.Uint16(p)
	}
	return 0
}

func (r *reader) u32() uint32 {
	if p := r.take(4); p != nil {
		return binary.BigEndian.Uint32(p)
	}
	return 0
}

func (r *reader) bytes() []byte { return append([]byte(nil), r.take(int(r.u16()))...) }

func (r *reader) text() string {
	s := string(r.take(int(r.u16())))
	if r.err == nil && (!utf8.ValidString(s) || strings.ContainsRune(s, 0)) {
		r.err = fault(Malformed, "a string is not UTF-8, or has a null character in it")
	}
	return s
}

func (r *reader) varint() int {
	n, shift := 0, 0
	for i := 0; i < 4; i++ {
		c := r.u8()
		n |= int(c&0x7f) << shift
		if c&0x80 == 0 {
			return n
		}
		shift += 7
	}
	if r.err == nil {
		r.err = fault(Malformed, "a length of more than four bytes")
	}
	return 0
}

// properties reads the block of one packet.
func (r *reader) properties(packet string) properties {
	var p properties
	in := &reader{b: r.take(r.varint()), err: r.err}
	seen := map[int]bool{}
	for in.err == nil && len(in.b) > 0 {
		id := in.varint()
		if !strings.Contains(" "+propertyOf[id]+" ", " "+packet+" ") {
			in.err = fault(ProtocolError, "property 0x%02X does not belong in this packet", id)
			break
		}
		if seen[id] && id != 0x26 {
			in.err = fault(ProtocolError, "property 0x%02X is given twice", id)
			break
		}
		seen[id] = true
		u16 := func() *uint16 { v := in.u16(); return &v }
		u32 := func() *uint32 { v := in.u32(); return &v }
		switch id {
		case 0x01:
			v := in.u8()
			if v > 1 {
				in.err = fault(ProtocolError, "the payload format indicator must be 0 or 1")
			}
			on := v == 1
			p.utf8 = &on
		case 0x02:
			p.expiry = u32()
		case 0x03:
			p.contentType = in.text()
		case 0x08:
			p.responseTopic = in.text()
		case 0x09:
			p.correlation = in.bytes()
		case 0x0B:
			n := in.varint()
			if n == 0 || packet == "publish" { // a server alone puts one there
				in.err = fault(ProtocolError, "a subscription identifier of 0, or one in a PUBLISH")
			}
			p.subIDs = append(p.subIDs, n)
		case 0x11:
			p.sessionExpiry = u32()
		case 0x15:
			p.authMethod = in.text()
		case 0x16:
			p.authData = in.bytes()
		case 0x17, 0x19: // asks for problem and response information, given or not
			_ = in.u8()
		case 0x18:
			p.delay = u32()
		case 0x1F:
			p.why = in.text()
		case 0x21:
			if p.receiveMax = u16(); *p.receiveMax == 0 {
				in.err = fault(ProtocolError, "a receive maximum of 0")
			}
		case 0x22:
			p.aliasMax = u16()
		case 0x23:
			p.alias = u16()
		case 0x26:
			p.user = append(p.user, [2]string{in.text(), in.text()})
		case 0x27:
			if p.maxSize = u32(); *p.maxSize == 0 {
				in.err = fault(ProtocolError, "a maximum packet size of 0")
			}
		}
	}
	r.err = in.err
	return p
}

type writer struct{ b []byte }

func (w *writer) u8(v byte) *writer    { w.b = append(w.b, v); return w }
func (w *writer) u16(v uint16) *writer { w.b = binary.BigEndian.AppendUint16(w.b, v); return w }
func (w *writer) u32(v uint32) *writer { w.b = binary.BigEndian.AppendUint32(w.b, v); return w }
func (w *writer) data(v []byte) *writer {
	w.u16(uint16(len(v)))
	w.b = append(w.b, v...)
	return w
}
func (w *writer) text(v string) *writer { return w.data([]byte(v)) }
func (w *writer) varint(n int) *writer {
	for {
		c := byte(n & 0x7f)
		if n >>= 7; n > 0 {
			w.u8(c | 0x80)
			continue
		}
		return w.u8(c)
	}
}

func (w *writer) properties(p properties) *writer {
	in := &writer{}
	if p.utf8 != nil {
		v := byte(0)
		if *p.utf8 {
			v = 1
		}
		in.u8(0x01).u8(v)
	}
	if p.expiry != nil {
		in.u8(0x02).u32(*p.expiry)
	}
	for id, s := range map[byte]string{0x03: p.contentType, 0x08: p.responseTopic, 0x12: p.assignedID, 0x15: p.authMethod, 0x1F: p.why} {
		if s != "" {
			in.u8(id).text(s)
		}
	}
	if p.correlation != nil {
		in.u8(0x09).data(p.correlation)
	}
	if p.authData != nil {
		in.u8(0x16).data(p.authData)
	}
	for _, n := range p.subIDs {
		in.u8(0x0B).varint(n)
	}
	if p.sessionExpiry != nil {
		in.u8(0x11).u32(*p.sessionExpiry)
	}
	if p.keepAlive != nil {
		in.u8(0x13).u16(*p.keepAlive)
	}
	if p.receiveMax != nil {
		in.u8(0x21).u16(*p.receiveMax)
	}
	if p.aliasMax != nil {
		in.u8(0x22).u16(*p.aliasMax)
	}
	if p.oneQoS {
		in.u8(0x24).u8(1)
	}
	if p.maxSize != nil {
		in.u8(0x27).u32(*p.maxSize)
	}
	for _, u := range p.user {
		in.u8(0x26).text(u[0]).text(u[1])
	}
	w.varint(len(in.b))
	w.b = append(w.b, in.b...)
	return w
}

func packet(first byte, body []byte) []byte {
	w := &writer{}
	w.u8(first).varint(len(body))
	return append(w.b, body...)
}

// readPacket reads one packet's first byte and its body.
func readPacket(r *bufio.Reader) (byte, []byte, error) {
	first, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	n, shift := 0, 0
	for i := 0; ; i++ {
		if i == 4 {
			return 0, nil, fault(Malformed, "a packet length of more than four bytes")
		}
		c, err := r.ReadByte()
		if err != nil {
			return 0, nil, unexpected(err)
		}
		n |= int(c&0x7f) << shift
		shift += 7
		if c&0x80 == 0 {
			break
		}
	}
	if n > maxPacket {
		return 0, nil, fault(TooLarge, "the packet has %d bytes, and the most is %d", n, maxPacket)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, unexpected(err)
	}
	return first, body, nil
}

func unexpected(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

type connect struct {
	version   byte
	clean     bool
	keepAlive int
	clientID  string
	username  string
	hasUser   bool
	password  []byte
	props     properties
	will      *Message
	willDelay time.Duration
	// willExpiry is 0 for a will that does not expire.
	willExpiry time.Duration
}

func readConnect(body []byte, now time.Time) (*connect, *Fault) {
	r := &reader{b: body}
	c := &connect{version: protocol311}
	name := r.text()
	if r.err != nil {
		return c, r.err
	}
	c.version = r.u8()
	if name != "MQTT" || c.version != protocol311 && c.version != proto5 {
		v := c.version
		c.version = min(max(v, protocol311), proto5)
		return c, fault(BadVersion, "%s version %d is not served: MQTT 3.1.1 and 5.0 are", name, v)
	}
	flags := r.u8()
	if flags&1 != 0 {
		return c, fault(Malformed, "the reserved bit of the CONNECT flags is set")
	}
	c.clean = flags&2 != 0
	c.keepAlive = int(r.u16())
	if c.version == proto5 {
		c.props = r.properties("connect")
	}
	c.clientID = r.text()
	if flags&4 != 0 {
		var p properties
		if c.version == proto5 {
			p = r.properties("will")
		}
		m := &Message{Topic: r.text(), Payload: r.bytes(), QoS: flags >> 3 & 3, Retain: flags&0x20 != 0}
		if m.QoS > 1 {
			return c, fault(QoSNotSupported, "the will's quality of service is %d, and the most is 1", m.QoS)
		}
		m.setProperties(p, now)
		m.Expires = time.Time{}
		if p.expiry != nil { // which is counted from when it is published
			c.willExpiry = time.Duration(*p.expiry) * time.Second
		}
		c.will = m
		if p.delay != nil {
			c.willDelay = time.Duration(*p.delay) * time.Second
		}
	} else if flags&0x38 != 0 {
		return c, fault(Malformed, "a will's flags, and no will")
	}
	if flags&0x80 != 0 {
		c.username, c.hasUser = r.text(), true
	}
	if flags&0x40 != 0 {
		c.password = r.bytes()
	}
	if r.err == nil && len(r.b) > 0 {
		r.err = fault(Malformed, "bytes after the end of the CONNECT")
	}
	return c, r.err
}

func (m *Message) setProperties(p properties, now time.Time) {
	m.UTF8, m.ContentType, m.ResponseTopic, m.Correlation, m.User, m.At = p.utf8, p.contentType, p.responseTopic, p.correlation, p.user, now
	if p.expiry != nil {
		m.Expires = now.Add(time.Duration(*p.expiry) * time.Second)
	}
}

// publishPacket is a message for a client.
func publishPacket(version byte, m *Message, qos byte, retain, dup bool, id uint16, subIDs []int, now time.Time) []byte {
	first := byte(tPublish<<4) | qos<<1
	if retain {
		first |= 1
	}
	if dup && qos > 0 {
		first |= 8
	}
	w := &writer{}
	w.text(m.Topic)
	if qos > 0 {
		w.u16(id)
	}
	if version == proto5 {
		p := properties{utf8: m.UTF8, contentType: m.ContentType, responseTopic: m.ResponseTopic, correlation: m.Correlation, user: m.User, subIDs: subIDs}
		if !m.Expires.IsZero() {
			left := uint32(max(m.Expires.Sub(now)/time.Second, 1))
			p.expiry = &left
		}
		w.properties(p)
	}
	w.b = append(w.b, m.Payload...)
	return packet(first, w.b)
}
