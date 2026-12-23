package amqp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"runtime/debug"
	"sync"
	"time"
)

// Error is an AMQP error: a condition a client matches on and a description a
// person reads.
type Error struct{ Condition, Description string }

func (e *Error) Error() string { return e.Condition + ": " + e.Description }

func errorf(condition, format string, args ...any) *Error {
	return &Error{condition, fmt.Sprintf(format, args...)}
}

func (e *Error) encode() any {
	if e == nil {
		return nil
	}
	return Described{uint64(codeError), []any{Symbol(e.Condition), e.Description}}
}

// Handler is what is behind the protocol.
type Handler interface {
	// Login decides a SASL login. ANONYMOUS and EXTERNAL carry no user.
	Login(c *Conn, mechanism, user, password string) bool
	// Attach answers a client's link with the node it asked for. It may
	// wait; ctx ends when the client leaves.
	Attach(ctx context.Context, c *Conn, a *Attach) (Node, *Error)
}

// Attach is a client's request for a link.
type Attach struct {
	Name string
	// ClientSends: the client is the sender and Address the target;
	// otherwise the client receives and Address is the source.
	ClientSends   bool
	Address       string
	ClientAddress string // the client's own end, which a reply is sent to
	Settled       bool   // a receiver that wants messages already settled
	Filter        Map
	Properties    Map
	Capabilities  []string // those the client would like
	// Detach ends the link later, from the server's side.
	Detach func(*Error)
}

// Node is one of the three: a source of messages, a sink for them, or a
// service that answers each request with one reply.
type Node struct {
	Source         Source
	Sink           Sink
	Service        func(req *Message) *Message
	Properties     Map
	Filter         Map // echoed in the source, for a filter that was applied
	MaxMessageSize uint64
}

// Source gives messages to a client.
type Source interface {
	// Next is the next message. With wait it blocks until there is one or
	// ctx is done; without, or then, it answers nil. An error ends the link.
	Next(ctx context.Context, wait bool) (*Delivery, *Error)
	Close()
}

// Delivery is one message on its way to a client.
type Delivery struct {
	Tag     []byte
	Payload []byte
	// Settle carries out what the client decided. nil for one given settled.
	Settle func(Outcome) *Error
	// Release takes back a message that could not be sent.
	Release func()
}

// Sink takes messages from a client. An error rejects the message.
type Sink interface {
	Receive(format uint32, payload []byte) *Error
	Close()
}

type OutcomeKind int

const (
	Accepted OutcomeKind = iota
	Rejected
	Released
	Modified
)

// Outcome is what a client says became of a message.
type Outcome struct {
	Kind              OutcomeKind
	Condition         string // Rejected
	Description       string
	Info              Map
	UndeliverableHere bool // Modified
	Annotations       Map
}

const (
	codeOpen = 0x10 + iota
	codeBegin
	codeAttach
	codeFlow
	codeTransfer
	codeDisposition
	codeDetach
	codeEnd
	codeClose
)

const (
	codeError      = 0x1d
	codeAccepted   = 0x24
	codeRejected   = 0x25
	codeReleased   = 0x26
	codeModified   = 0x27
	codeSource     = 0x28
	codeTarget     = 0x29
	codeMechanisms = 0x40
	codeInit       = 0x41
	codeOutcome    = 0x44

	maxFrame       = 1 << 16
	sessionWindow  = 2048
	senderCredit   = 200
	defaultMaxSize = 1 << 20
	loginTimeout   = 60 * time.Second
	writeTimeout   = 30 * time.Second
)

// Conn is one client's connection.
type Conn struct {
	// State is the handler's own, for what a connection has proved.
	State any

	nc      net.Conn
	h       Handler
	sni     string
	host    string
	ctx     context.Context
	cancel  context.CancelFunc
	writeMu sync.Mutex

	mu       sync.Mutex
	cond     *sync.Cond
	sessions map[uint16]*session
	peerMax  int
}

// Host is the hostname the client asked for: in its open, its SASL login or
// its TLS handshake, whichever it gave.
func (c *Conn) Host() string {
	if c.host != "" {
		return c.host
	}
	return c.sni
}

// RemoteAddr is the client's address.
func (c *Conn) RemoteAddr() string { return c.nc.RemoteAddr().String() }

// Serve speaks AMQP on a connection until it ends. serverName is the TLS SNI,
// or the Host of a WebSocket. Cancelling ctx closes the connection.
func Serve(ctx context.Context, nc net.Conn, serverName string, h Handler) error {
	c := &Conn{nc: nc, h: h, sni: serverName, sessions: map[uint16]*session{}, peerMax: 512}
	c.cond = sync.NewCond(&c.mu)
	c.ctx, c.cancel = context.WithCancel(ctx)
	stop := context.AfterFunc(c.ctx, func() { _ = nc.Close() })
	defer func() {
		c.mu.Lock()
		for _, s := range c.sessions {
			s.closeLocked()
		}
		c.sessions = map[uint16]*session{}
		c.cond.Broadcast()
		c.mu.Unlock()
		c.cancel()
		stop()
		_ = nc.Close()
	}()
	defer c.contain()
	err := c.run()
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// contain is deferred in every goroutine that acts on what a client sent. A
// panic there is a bug, and it costs the client its connection and not Nimbus
// every other one, as in net/http.
func (c *Conn) contain() {
	if p := recover(); p != nil {
		log.Printf("nimbus: an AMQP connection from %s ended: %v\n%s", c.RemoteAddr(), p, debug.Stack())
		c.cancel()
	}
}

func (c *Conn) run() error {
	_ = c.nc.SetDeadline(time.Now().Add(loginTimeout))
	if err := c.sasl(); err != nil {
		return err
	}
	if err := c.header(0); err != nil {
		return err
	}
	code, f, _, _, err := c.read()
	if err != nil {
		return err
	}
	if code != codeOpen {
		return errors.New("amqp: the first frame is not an open")
	}
	if host := Text(field(f, 1)); host != "" {
		c.host = host
	}
	if n, ok := Int(field(f, 2)); ok && n >= 512 && n < maxFrame {
		c.peerMax = int(n)
	} else {
		c.peerMax = maxFrame
	}
	_ = c.nc.SetDeadline(time.Time{})
	if ms, ok := Int(field(f, 4)); ok && ms > 0 {
		go c.keepAlive(time.Duration(ms) * time.Millisecond / 2)
	}
	if err := c.write(0, codeOpen, []any{"nimbus", nil, uint32(maxFrame), uint16(4999)}, nil); err != nil {
		return err
	}
	for {
		code, f, payload, channel, err := c.read()
		if err != nil {
			return err
		}
		if code == codeClose {
			return c.write(0, codeClose, []any{}, nil)
		}
		if aerr := c.frame(code, channel, f, payload); aerr != nil {
			_ = c.write(0, codeClose, []any{aerr.encode()}, nil)
			return aerr
		}
	}
}

// keepAlive sends an empty frame often enough for the client's idle timeout.
func (c *Conn) keepAlive(every time.Duration) {
	if every < 10*time.Millisecond {
		every = 10 * time.Millisecond
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			if c.writeRaw([]byte{0, 0, 0, 8, 2, 0, 0, 0}) != nil {
				return
			}
		}
	}
}

// header exchanges a protocol header: 3 for SASL, 0 for AMQP.
func (c *Conn) header(proto byte) error {
	want := []byte{'A', 'M', 'Q', 'P', proto, 1, 0, 0}
	got := make([]byte, 8)
	if _, err := io.ReadFull(c.nc, got); err != nil {
		return err
	}
	if err := c.writeRaw(want); err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("amqp: the client asked for %q, which is not AMQP 1.0 with SASL", got)
	}
	return nil
}

func (c *Conn) sasl() error {
	if err := c.header(3); err != nil {
		return err
	}
	mechanisms := Array{Symbol("MSSBCBS"), Symbol("PLAIN"), Symbol("ANONYMOUS"), Symbol("EXTERNAL")}
	if err := c.writeFrame(1, 0, codeMechanisms, []any{mechanisms}, nil); err != nil {
		return err
	}
	code, f, _, _, err := c.read()
	if err != nil {
		return err
	}
	if code != codeInit {
		return errors.New("amqp: expected a sasl-init")
	}
	c.host = Text(field(f, 2))
	mech, user, pass := Text(field(f, 0)), "", ""
	ok := true
	switch mech {
	case "MSSBCBS", "ANONYMOUS", "EXTERNAL":
	case "PLAIN": // authzid NUL authcid NUL password
		initial, _ := field(f, 1).([]byte)
		parts := bytes.SplitN(initial, []byte{0}, 3)
		if ok = len(parts) == 3; ok {
			user, pass = string(parts[1]), string(parts[2])
		}
	default:
		ok = false
	}
	if ok {
		ok = c.h.Login(c, mech, user, pass)
	}
	result := uint8(0)
	if !ok {
		result = 1 // auth
	}
	if err := c.writeFrame(1, 0, codeOutcome, []any{result}, nil); err != nil {
		return err
	}
	if !ok {
		return errors.New("amqp: the SASL login was refused")
	}
	return nil
}

// read is one frame's performative, skipping empty ones.
func (c *Conn) read() (code int64, fields []any, payload []byte, channel uint16, err error) {
	var h [8]byte
	for {
		if _, err = io.ReadFull(c.nc, h[:]); err != nil {
			return
		}
		size := binary.BigEndian.Uint32(h[:4])
		off := int(h[4]) * 4
		if size < 8 || size > maxFrame || off < 8 || off > int(size) {
			err = fmt.Errorf("amqp: a frame of %d bytes with its body at %d", size, off)
			return
		}
		body := make([]byte, size-8)
		if _, err = io.ReadFull(c.nc, body); err != nil {
			return
		}
		body = body[off-8:]
		if len(body) == 0 {
			continue
		}
		v, rest, derr := Decode(body)
		if derr != nil {
			err = derr
			return
		}
		d, _ := v.(Described)
		code, _ = Int(d.Descriptor)
		fields, _ = d.Value.([]any)
		return code, fields, rest, binary.BigEndian.Uint16(h[6:]), nil
	}
}

// fieldCount is how many fields each performative has. Trailing nulls may be
// left out, and azure-eventhub 5.15.1 reads an open's tenth field without
// looking whether there is one ("list index out of range"), so they never are.
var fieldCount = [...]int{codeOpen: 10, codeBegin: 8, codeAttach: 14, codeFlow: 11, codeTransfer: 11, codeDisposition: 6, codeDetach: 3, codeEnd: 1, codeClose: 1}

func (c *Conn) write(channel uint16, code int, fields []any, payload []byte) error {
	for len(fields) < fieldCount[code] {
		fields = append(fields, nil)
	}
	return c.writeFrame(0, channel, code, fields, payload)
}

func (c *Conn) writeFrame(kind byte, channel uint16, code int, fields []any, payload []byte) error {
	b := []byte{0, 0, 0, 0, 2, kind, byte(channel >> 8), byte(channel)}
	b = Encode(b, Described{uint64(code), fields})
	b = append(b, payload...)
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	return c.writeRaw(b)
}

func (c *Conn) writeRaw(b []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.nc.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := c.nc.Write(b)
	if err != nil {
		c.cancel()
	}
	return err
}
