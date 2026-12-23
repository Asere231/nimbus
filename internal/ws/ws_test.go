package ws

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// dial makes the client's half by hand.
func dial(t *testing.T, h http.HandlerFunc, protocol string) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\nConnection: keep-alive, Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\n"+
		"Sec-WebSocket-Extensions: permessage-deflate\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Protocol: "+protocol+"\r\n\r\n")
	r := bufio.NewReader(c)
	res, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, r, res
}

func masked(first byte, p []byte) []byte {
	b := []byte{first}
	if len(p) < 126 {
		b = append(b, 0x80|byte(len(p)))
	} else {
		b = binary.BigEndian.AppendUint64(append(b, 0x80|127), uint64(len(p)))
	}
	b = append(b, 1, 2, 3, 4)
	for i, c := range p {
		b = append(b, c^byte(i&3+1))
	}
	return b
}

func echo(protocols ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := Accept(w, r, protocols...)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		for {
			kind, p, err := c.Read()
			if err != nil {
				return
			}
			_ = c.Write(kind, p)
		}
	}
}

func TestMessagesGoBothWays(t *testing.T) {
	c, r, res := dial(t, echo("b"), "a, b")
	// The key and its answer are RFC 6455's own example.
	if res.StatusCode != 101 || res.Header.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" || res.Header.Get("Sec-WebSocket-Protocol") != "b" ||
		res.Header.Get("Sec-WebSocket-Extensions") != "" {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	big := bytes.Repeat([]byte("nimbus"), 20000)
	go func() {
		_, _ = c.Write(masked(0x01, []byte("he"))) // in two frames, with a ping between
		_, _ = c.Write(masked(0x89, []byte("p")))
		_, _ = c.Write(masked(0x80, []byte("llo")))
		_, _ = c.Write(masked(0x82, big))
		_, _ = c.Write(masked(0x88, []byte{0x0f, 0xa1, 'x'}))
	}()
	want := append([]byte("\x8a\x01p\x81\x05hello\x82\x7f"), binary.BigEndian.AppendUint64(nil, uint64(len(big)))...)
	want = append(append(want, big...), 0x88, 2, 0x0f, 0xa1)
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%v; %q", err, got[:20])
	}
	if _, err := r.ReadByte(); err != io.EOF {
		t.Errorf("after the close: %v", err)
	}
}

func TestWhatIsNotAccepted(t *testing.T) {
	if _, _, res := dial(t, echo("b"), "a"); res.StatusCode != 400 {
		t.Errorf("another subprotocol: %d", res.StatusCode)
	}
	if _, _, res := dial(t, echo(), "first, second"); res.Header.Get("Sec-WebSocket-Protocol") != "first" {
		t.Errorf("any subprotocol: %v", res.Header)
	}
	c, r, _ := dial(t, echo(), "")
	_, _ = c.Write([]byte("\x81\x02hi")) // not masked
	got, _ := io.ReadAll(r)
	if !strings.HasPrefix(string(got), "\x88") || binary.BigEndian.Uint16(got[2:]) != 1002 {
		t.Errorf("an unmasked frame: %q", got)
	}
	c, r, _ = dial(t, echo(), "")
	_, _ = c.Write(append([]byte{0x82, 0x80 | 127}, binary.BigEndian.AppendUint64(nil, 1<<40)...))
	if got, _ = io.ReadAll(r); binary.BigEndian.Uint16(got[2:]) != 1009 {
		t.Errorf("a message of a terabyte: %q", got)
	}
}

func TestAStreamOverAWebSocket(t *testing.T) {
	c, r, _ := dial(t, func(w http.ResponseWriter, q *http.Request) {
		ws, _ := Accept(w, q)
		s := ws.Stream()
		b := make([]byte, 5)
		_, _ = io.ReadFull(s, b) // across two messages
		_, _ = s.Write(bytes.ToUpper(b))
		_ = s.Close()
	}, "")
	_, _ = c.Write(append(masked(0x82, []byte("abc")), masked(0x82, []byte("de"))...))
	if got, _ := io.ReadAll(r); string(got) != "\x82\x05ABCDE\x88\x02\x03\xe8" {
		t.Errorf("%q", got)
	}
}

// A length the client states is compared before it is added to what came
// before it, or one near 2^64 wraps past the limit.
func TestALengthThatWrapsIsRefused(t *testing.T) {
	result := make(chan error, 1)
	c, r, _ := dial(t, func(w http.ResponseWriter, req *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				result <- fmt.Errorf("panic: %v", p)
			}
		}()
		conn, err := Accept(w, req)
		if err == nil {
			_, _, err = conn.Read()
		}
		result <- err
	}, "p")
	_, _ = c.Write(masked(Text, []byte("a"))) // not the last fragment
	rest := append([]byte{0x80, 0x80 | 127}, bytes.Repeat([]byte{0xff}, 8)...)
	_, _ = c.Write(append(rest, 1, 2, 3, 4))
	if err := <-result; err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("read answered %v", err)
	}
	if b, _ := io.ReadAll(r); len(b) < 4 || binary.BigEndian.Uint16(b[2:]) != 1009 {
		t.Errorf("the client was told %v", b)
	}
}
