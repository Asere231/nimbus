// Package wstest is the client's half of a WebSocket, for tests of what is
// served over one.
package wstest

import (
	"bufio"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const patience = 10 * time.Second

// Conn is an open client connection.
type Conn struct {
	t        testing.TB
	nc       net.Conn
	r        *bufio.Reader
	Response *http.Response
}

// Dial asks for a WebSocket at a URL and gives the answer, open or refused.
// addr is where to connect, whatever the URL's host is.
func Dial(t testing.TB, addr, rawURL string, h http.Header) *Conn {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	nc, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme == "wss" {
		nc = tls.Client(nc, &tls.Config{InsecureSkipVerify: true, ServerName: u.Hostname()})
	}
	t.Cleanup(func() { nc.Close() })
	_ = nc.SetDeadline(time.Now().Add(patience))
	var b strings.Builder
	fmt.Fprintf(&b, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n", u.RequestURI(), u.Host)
	_ = h.Write(&b)
	if _, err := io.WriteString(nc, b.String()+"\r\n"); err != nil {
		t.Fatal(err)
	}
	c := &Conn{t: t, nc: nc, r: bufio.NewReader(nc)}
	if c.Response, err = http.ReadResponse(c.r, nil); err != nil {
		t.Fatalf("no answer from %s: %v", rawURL, err)
	}
	return c
}

// Open is whether the connection was upgraded.
func (c *Conn) Open() bool { return c.Response.StatusCode == 101 }

func (c *Conn) frame(op byte, p []byte) {
	b := []byte{0x80 | op}
	switch {
	case len(p) < 126:
		b = append(b, 0x80|byte(len(p)))
	case len(p) < 1<<16:
		b = binary.BigEndian.AppendUint16(append(b, 0x80|126), uint16(len(p)))
	default:
		b = binary.BigEndian.AppendUint64(append(b, 0x80|127), uint64(len(p)))
	}
	b = append(b, 1, 2, 3, 4)
	for i, x := range p {
		b = append(b, x^byte(i&3+1))
	}
	_, _ = c.nc.Write(b)
}

// Text sends a string, or anything else as JSON.
func (c *Conn) Text(v any) {
	s, ok := v.(string)
	if !ok {
		raw, _ := json.Marshal(v)
		s = string(raw)
	}
	c.frame(1, []byte(s))
}

// Binary sends bytes.
func (c *Conn) Binary(p []byte) { c.frame(2, p) }

// Close sends a close with a code.
func (c *Conn) Close(code int) { c.frame(8, binary.BigEndian.AppendUint16(nil, uint16(code))) }

// Read is the next message, or the code the server closed with; -1 is a
// connection that was cut or silent.
func (c *Conn) Read() (data []byte, closed int) {
	_ = c.nc.SetDeadline(time.Now().Add(patience))
	for {
		var h [2]byte
		if _, err := io.ReadFull(c.r, h[:]); err != nil {
			return nil, -1
		}
		n := uint64(h[1])
		var ext [8]byte
		switch n {
		case 126:
			_, _ = io.ReadFull(c.r, ext[:2])
			n = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			_, _ = io.ReadFull(c.r, ext[:])
			n = binary.BigEndian.Uint64(ext[:])
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(c.r, p); err != nil {
			return nil, -1
		}
		switch h[0] & 0xf {
		case 8:
			return nil, int(binary.BigEndian.Uint16(p))
		case 9, 10:
			continue
		}
		return p, 0
	}
}

// JSON is the next message, decoded.
func (c *Conn) JSON() map[string]any {
	c.t.Helper()
	p, closed := c.Read()
	var out map[string]any
	if closed != 0 || json.Unmarshal(p, &out) != nil {
		c.t.Fatalf("no JSON message: %q, closed %d", p, closed)
	}
	return out
}
