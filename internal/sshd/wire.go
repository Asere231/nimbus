package sshd

import (
	"encoding/binary"
	"errors"
	"math/big"
	"strings"
)

// The SSH wire encoding (RFC 4251 section 5): big-endian integers, strings
// prefixed with a uint32 length, name-lists as comma-joined strings, and
// mpints as two's-complement big-endian with no unnecessary leading byte.

// Message numbers this server sends or reads (RFC 4250 section 4.1,
// RFC 8308 for EXT_INFO, RFC 5656 for the ECDH pair).
const (
	msgDisconnect       = 1
	msgIgnore           = 2
	msgUnimplemented    = 3
	msgDebug            = 4
	msgServiceRequest   = 5
	msgServiceAccept    = 6
	msgExtInfo          = 7
	msgKexInit          = 20
	msgNewKeys          = 21
	msgKexECDHInit      = 30
	msgKexECDHReply     = 31
	msgUserAuthRequest  = 50
	msgUserAuthFailure  = 51
	msgUserAuthSuccess  = 52
	msgUserAuthPKOK     = 60
	msgGlobalRequest    = 80
	msgRequestFailure   = 82
	msgChannelOpen      = 90
	msgChannelOpenOK    = 91
	msgChannelOpenFail  = 92
	msgChannelWindow    = 93
	msgChannelData      = 94
	msgChannelExtData   = 95
	msgChannelEOF       = 96
	msgChannelClose     = 97
	msgChannelRequest   = 98
	msgChannelSuccess   = 99
	msgChannelFailure   = 100
	disconnectProtocol  = 2
	disconnectKexFailed = 3
	disconnectNoAuth    = 14
	openProhibited      = 1
)

var errShort = errors.New("ssh: message too short")

// builder appends wire values to a message.
type builder struct{ b []byte }

func msg(t byte) *builder { return &builder{b: []byte{t}} }

func (w *builder) byte(v byte) *builder { w.b = append(w.b, v); return w }

func (w *builder) uint32(v uint32) *builder {
	w.b = binary.BigEndian.AppendUint32(w.b, v)
	return w
}

func (w *builder) bool(v bool) *builder {
	if v {
		return w.byte(1)
	}
	return w.byte(0)
}

func (w *builder) bytes(v []byte) *builder {
	w.uint32(uint32(len(v)))
	w.b = append(w.b, v...)
	return w
}

func (w *builder) str(v string) *builder { return w.bytes([]byte(v)) }

func (w *builder) names(v []string) *builder { return w.str(strings.Join(v, ",")) }

// mpint writes a non-negative integer given as big-endian bytes.
func (w *builder) mpint(v []byte) *builder { return w.bytes(mpintBody(v)) }

func mpintBody(v []byte) []byte {
	for len(v) > 0 && v[0] == 0 {
		v = v[1:]
	}
	if len(v) > 0 && v[0]&0x80 != 0 {
		return append([]byte{0}, v...)
	}
	return v
}

// reader consumes wire values; the first short read poisons it, so a
// caller checks ok() once at the end rather than after every field.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) ok() bool { return !r.bad }

func (r *reader) byte() byte {
	if len(r.b) < 1 {
		r.bad = true
		return 0
	}
	v := r.b[0]
	r.b = r.b[1:]
	return v
}

func (r *reader) uint32() uint32 {
	if len(r.b) < 4 {
		r.bad = true
		return 0
	}
	v := binary.BigEndian.Uint32(r.b)
	r.b = r.b[4:]
	return v
}

func (r *reader) bool() bool { return r.byte() != 0 }

func (r *reader) bytes() []byte {
	n := r.uint32()
	if r.bad || uint32(len(r.b)) < n {
		r.bad = true
		return nil
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

func (r *reader) str() string { return string(r.bytes()) }

func (r *reader) names() []string {
	s := r.str()
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// mpint reads a non-negative mpint. A negative one is malformed here: no
// key or signature field this server reads may be negative.
func (r *reader) mpint() *big.Int {
	b := r.bytes()
	if len(b) > 0 && b[0]&0x80 != 0 {
		r.bad = true
		return new(big.Int)
	}
	return new(big.Int).SetBytes(b)
}
