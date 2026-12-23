// Package ws is the server's half of a WebSocket (RFC 6455): the upgrade, and
// messages in both directions. It offers no extension, so a client that asks
// for permessage-deflate does without.
package ws

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Message kinds.
const (
	Text   = 1
	Binary = 2
)

const (
	opClose = 8
	opPing  = 9
	opPong  = 10
	// MaxMessage bounds a message, whose length the client states.
	MaxMessage = 64 << 20
	writeLimit = 30 * time.Second
)

// Conn is an open WebSocket. One goroutine may read; any may write.
type Conn struct {
	nc      net.Conn
	r       *bufio.Reader
	mu      sync.Mutex
	closed  bool
	Request *http.Request
}

// Is reports whether a request asks for a WebSocket.
func Is(r *http.Request) bool {
	return hasToken(r.Header, "Connection", "upgrade") && hasToken(r.Header, "Upgrade", "websocket")
}

func hasToken(h http.Header, name, want string) bool {
	for _, v := range h.Values(name) {
		for _, one := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(one), want) {
				return true
			}
		}
	}
	return false
}

// Accept upgrades a request. protocols are the subprotocols served, the first
// of them that the client offers being the one agreed; with none given the
// client's first offer is agreed, and with "" none is. After an error nothing
// has been answered.
func Accept(w http.ResponseWriter, r *http.Request, protocols ...string) (*Conn, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if !Is(r) || key == "" || r.Header.Get("Sec-WebSocket-Version") != "13" {
		return nil, errors.New("the request is not a WebSocket upgrade, version 13")
	}
	agreed := ""
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, one := range strings.Split(v, ",") {
			one = strings.TrimSpace(one)
			ok := len(protocols) == 0
			for _, p := range protocols {
				ok = ok || strings.EqualFold(p, one)
			}
			if ok && agreed == "" {
				agreed = one
			}
		}
	}
	if agreed == "" && len(protocols) > 0 && protocols[0] != "" {
		return nil, fmt.Errorf("the WebSocket subprotocol must be one of %s", strings.Join(protocols, ", "))
	}
	nc, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, err
	}
	_ = nc.SetDeadline(time.Time{}) // the server's own limits are for requests
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	head := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(sum[:]) + "\r\n"
	if agreed != "" {
		head += "Sec-WebSocket-Protocol: " + agreed + "\r\n"
	}
	if _, err := io.WriteString(nc, head+"\r\n"); err != nil {
		_ = nc.Close()
		return nil, err
	}
	return &Conn{nc: nc, r: rw.Reader, Request: r}, nil
}

// Read is the next message. Pings are answered and pongs skipped. A close from
// the client is answered and is io.EOF.
func (c *Conn) Read() (kind int, data []byte, err error) {
	for {
		var h [2]byte
		if _, err = io.ReadFull(c.r, h[:]); err != nil {
			return 0, nil, err
		}
		fin, op := h[0]&0x80 != 0, int(h[0]&0xf)
		if h[0]&0x70 != 0 || h[1]&0x80 == 0 {
			c.CloseWith(1002, "a frame is unmasked or uses an extension that was not agreed")
			return 0, nil, errors.New("ws: a frame that breaks the protocol")
		}
		n := uint64(h[1] & 0x7f)
		var ext [8]byte
		switch n {
		case 126:
			_, err = io.ReadFull(c.r, ext[:2])
			n = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			_, err = io.ReadFull(c.r, ext[:])
			n = binary.BigEndian.Uint64(ext[:])
		}
		if err != nil {
			return 0, nil, err
		}
		if n > MaxMessage || n+uint64(len(data)) > MaxMessage { // the sum alone may wrap
			c.CloseWith(1009, "the message is too large")
			return 0, nil, errors.New("ws: a message past the limit")
		}
		var mask [4]byte
		if _, err = io.ReadFull(c.r, mask[:]); err != nil {
			return 0, nil, err
		}
		p := make([]byte, n)
		if _, err = io.ReadFull(c.r, p); err != nil {
			return 0, nil, err
		}
		for i := range p {
			p[i] ^= mask[i&3]
		}
		switch op {
		case opClose:
			code := 1000
			if len(p) >= 2 {
				code = int(binary.BigEndian.Uint16(p))
			}
			c.CloseWith(code, "")
			return 0, nil, &Closed{code, reason(p)}
		case opPing:
			_ = c.frame(opPong, p)
			continue
		case opPong:
			continue
		case 0:
			if kind == 0 {
				return 0, nil, errors.New("ws: a continuation of nothing")
			}
		default:
			kind = op
		}
		data = append(data, p...)
		if fin {
			if data == nil {
				data = []byte{}
			}
			return kind, data, nil
		}
	}
}

func reason(p []byte) string {
	if len(p) > 2 {
		return string(p[2:])
	}
	return ""
}

// Closed is the client's close. It is io.EOF to errors.Is.
type Closed struct {
	Code   int
	Reason string
}

func (e *Closed) Error() string        { return fmt.Sprintf("closed with %d %s", e.Code, e.Reason) }
func (e *Closed) Is(target error) bool { return target == io.EOF }

func (c *Conn) frame(op int, p []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	b := []byte{0x80 | byte(op)}
	switch {
	case len(p) < 126:
		b = append(b, byte(len(p)))
	case len(p) < 1<<16:
		b = binary.BigEndian.AppendUint16(append(b, 126), uint16(len(p)))
	default:
		b = binary.BigEndian.AppendUint64(append(b, 127), uint64(len(p)))
	}
	_ = c.nc.SetWriteDeadline(time.Now().Add(writeLimit))
	_, err := c.nc.Write(append(b, p...))
	if err != nil || op == opClose {
		c.closed = true
		_ = c.nc.Close()
	}
	return err
}

// Write sends a message.
func (c *Conn) Write(kind int, p []byte) error { return c.frame(kind, p) }

// Ping keeps a quiet connection open.
func (c *Conn) Ping() error { return c.frame(opPing, nil) }

// CloseWith ends the connection with a code and a reason.
func (c *Conn) CloseWith(code int, why string) {
	if code == 1005 || code == 1006 { // never sent, only reported
		code = 1000
	}
	if len(why) > 123 {
		why = why[:123]
	}
	_ = c.frame(opClose, append(binary.BigEndian.AppendUint16(nil, uint16(code)), why...))
}

// Stream is the connection as a stream of bytes, for a protocol that only
// uses a WebSocket to be carried.
func (c *Conn) Stream() net.Conn { return &stream{Conn: c.nc, ws: c} }

type stream struct {
	net.Conn // deadlines and addresses
	ws       *Conn
	rest     []byte
}

func (s *stream) Read(p []byte) (int, error) {
	for len(s.rest) == 0 {
		_, data, err := s.ws.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.EOF
			}
			return 0, err
		}
		s.rest = data
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

func (s *stream) Write(p []byte) (int, error) {
	if err := s.ws.Write(Binary, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *stream) Close() error { s.ws.CloseWith(1000, ""); return nil }
