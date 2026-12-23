// Package amqptest is an AMQP client for tests: enough of one to attach, send,
// receive, settle and ask, and strict about what it is answered.
package amqptest

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
)

const patience = 10 * time.Second

// Client is one connection with one session.
type Client struct {
	t    testing.TB
	nc   net.Conn
	wmu  sync.Mutex
	mu   sync.Mutex
	cond *sync.Cond
	// what has arrived
	links    map[uint32]*Link
	outcomes map[uint32]amqp.Described
	settled  map[uint32]amqp.Described
	dead     bool

	nextHandle, nextID, seen uint32
}

// Link is one of the client's links.
type Link struct {
	c        *Client
	handle   uint32
	Attached []any       // the server's attach
	Err      *amqp.Error // why the server ended it
	ended    bool
	list     []Received
	partial  *Received
	count    uint32
	credit   uint32
}

// Received is one delivery.
type Received struct {
	ID      uint32
	Tag     []byte
	Settled bool
	raw     []byte
	Msg     *amqp.Message
}

// Pipe connects to a handler directly, for a hostname.
func Pipe(t testing.TB, host string, h amqp.Handler) *Client {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(done)
		if c, err := ln.Accept(); err == nil {
			_ = amqp.Serve(ctx, c, host, h)
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); c.Close(); <-done })
	return Dial(t, c, "MSSBCBS", nil)
}

// Dial logs in on a connection and opens a session.
func Dial(t testing.TB, nc net.Conn, mechanism string, initial []byte) *Client {
	t.Helper()
	c := &Client{t: t, nc: nc, links: map[uint32]*Link{}, outcomes: map[uint32]amqp.Described{}, settled: map[uint32]amqp.Described{}}
	c.cond = sync.NewCond(&c.mu)
	_ = nc.SetDeadline(time.Now().Add(2 * time.Minute))
	c.hello(3)
	c.frame(1, 0x41, []any{amqp.Symbol(mechanism), initial}, nil)
	for {
		code, f, _, err := c.read()
		if err != nil {
			t.Fatalf("login: %v", err)
		}
		if code == 0x44 {
			if f[0] != uint8(0) {
				t.Fatalf("the login was refused")
			}
			break
		}
	}
	c.hello(0)
	c.frame(0, 0x10, []any{"amqptest"}, nil)
	c.frame(0, 0x11, []any{nil, uint32(0), uint32(10000), uint32(10000)}, nil)
	go c.loop()
	return c
}

func (c *Client) hello(proto byte) {
	b := []byte{'A', 'M', 'Q', 'P', proto, 1, 0, 0}
	_, _ = c.nc.Write(b)
	if _, err := io.ReadFull(c.nc, b); err != nil {
		c.t.Fatalf("protocol header: %v", err)
	}
}

func (c *Client) frame(kind byte, code int, f []any, payload []byte) {
	b := amqp.Encode([]byte{0, 0, 0, 0, 2, kind, 0, 0}, amqp.Described{Descriptor: uint64(code), Value: f})
	b = append(b, payload...)
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, _ = c.nc.Write(b)
}

func (c *Client) read() (int64, []any, []byte, error) {
	for {
		var h [8]byte
		if _, err := io.ReadFull(c.nc, h[:]); err != nil {
			return 0, nil, nil, err
		}
		b := make([]byte, binary.BigEndian.Uint32(h[:])-8)
		if _, err := io.ReadFull(c.nc, b); err != nil {
			return 0, nil, nil, err
		}
		if len(b) == 0 {
			continue
		}
		v, rest, err := amqp.Decode(b)
		if err != nil {
			return 0, nil, nil, err
		}
		d := v.(amqp.Described)
		code, _ := amqp.Int(d.Descriptor)
		return code, d.Value.([]any), rest, nil
	}
}

func at(f []any, i int) any {
	if i < len(f) {
		return f[i]
	}
	return nil
}

func num(v any) uint32 { n, _ := amqp.Int(v); return uint32(n) }

func (c *Client) loop() {
	for {
		code, f, payload, err := c.read()
		c.mu.Lock()
		if err != nil {
			c.dead = true
			c.cond.Broadcast()
			c.mu.Unlock()
			return
		}
		switch code {
		case 0x12:
			if l := c.links[num(f[1])]; l != nil {
				l.Attached = f
			}
		case 0x13:
			if l := c.links[num(at(f, 4))]; l != nil && at(f, 4) != nil && l.Attached != nil {
				l.credit = num(at(f, 5)) + num(at(f, 6)) - l.count
			}
		case 0x14:
			c.seen++
			l := c.links[num(f[0])]
			if l.partial == nil {
				tag, _ := at(f, 2).([]byte)
				l.partial = &Received{ID: num(at(f, 1)), Tag: tag}
			}
			if s, _ := at(f, 4).(bool); s {
				l.partial.Settled = true
			}
			l.partial.raw = append(l.partial.raw, payload...)
			if more, _ := at(f, 5).(bool); !more {
				if l.partial.Msg, err = amqp.ParseMessage(l.partial.raw); err != nil {
					c.t.Errorf("a message that cannot be read: %v", err)
				}
				l.list = append(l.list, *l.partial)
				l.partial = nil
			}
		case 0x15:
			first, last := num(f[1]), num(f[1])
			if at(f, 2) != nil {
				last = num(f[2])
			}
			state, _ := at(f, 4).(amqp.Described)
			for id := first; id <= last; id++ {
				if f[0] == true {
					c.outcomes[id] = state
				} else {
					c.settled[id] = state
				}
			}
		case 0x16:
			if l := c.links[num(f[0])]; l != nil {
				l.ended = true
				l.Err = readError(at(f, 2))
				delete(c.links, l.handle)
			}
		case 0x18:
			c.dead = true
		}
		c.cond.Broadcast()
		c.mu.Unlock()
	}
}

func readError(v any) *amqp.Error {
	d, _ := v.(amqp.Described)
	list, _ := d.Value.([]any)
	if len(list) == 0 {
		return nil
	}
	return &amqp.Error{Condition: amqp.Text(list[0]), Description: amqp.Text(at(list, 1))}
}

// wait holds until done, or fails to within a limit.
func (c *Client) wait(limit time.Duration, done func() bool) bool {
	t := time.AfterFunc(limit, func() { c.mu.Lock(); c.cond.Broadcast(); c.mu.Unlock() })
	defer t.Stop()
	end := time.Now().Add(limit)
	c.mu.Lock()
	defer c.mu.Unlock()
	for !done() {
		if c.dead || !time.Now().Before(end) {
			return done()
		}
		c.cond.Wait()
	}
	return true
}

// Options are what an attach may ask for.
type Options struct {
	Settled    bool // receive and delete
	Filter     amqp.Map
	Properties amqp.Map
	Address    string // the client's own end
}

func (c *Client) attach(address string, receiver bool, o Options) (*Link, *amqp.Error) {
	c.t.Helper()
	c.mu.Lock()
	l := &Link{c: c, handle: c.nextHandle}
	c.nextHandle++
	c.links[l.handle] = l
	c.mu.Unlock()
	if o.Address == "" {
		o.Address = address
	}
	var filter any
	if o.Filter != nil {
		filter = o.Filter
	}
	src := amqp.Described{Descriptor: uint64(0x28), Value: []any{o.Address}}
	dst := amqp.Described{Descriptor: uint64(0x29), Value: []any{address}}
	if receiver {
		src.Value, dst.Value = []any{address, nil, nil, nil, nil, nil, nil, filter}, []any{o.Address}
	}
	mode := uint8(0)
	if o.Settled {
		mode = 1
	}
	var props any
	if o.Properties != nil {
		props = o.Properties
	}
	c.frame(0, 0x12, []any{string(rune('a'+l.handle)) + address, l.handle, receiver, mode, nil, src, dst, nil, nil, uint32(0), nil, nil, nil, props}, nil)
	if !c.wait(patience, func() bool {
		return l.ended || l.Attached != nil && (at(l.Attached, 5) != nil || at(l.Attached, 6) != nil)
	}) {
		c.t.Fatalf("no answer to an attach to %s", address)
	}
	if l.ended {
		return nil, l.Err
	}
	return l, nil
}

// Sender attaches a link to send on.
func (c *Client) Sender(address string, o Options) (*Link, *amqp.Error) {
	return c.attach(address, false, o)
}

// Receiver attaches a link to receive on.
func (c *Client) Receiver(address string, o Options) (*Link, *amqp.Error) {
	return c.attach(address, true, o)
}

// Send sends a message and answers why it was refused.
func (l *Link) Send(m *amqp.Message) *amqp.Error { return l.SendRaw(0, m.Bytes()) }

func (l *Link) SendRaw(format uint32, payload []byte) *amqp.Error {
	c := l.c
	c.t.Helper()
	c.mu.Lock()
	id := c.nextID
	c.nextID++
	l.count++
	c.mu.Unlock()
	for first := true; first || len(payload) > 0; first = false {
		part := payload
		if len(part) > 60000 {
			part = part[:60000]
		}
		payload = payload[len(part):]
		c.frame(0, 0x14, []any{l.handle, id, []byte{byte(id)}, format, false, len(payload) > 0}, part)
	}
	var got amqp.Described
	if !c.wait(patience, func() bool { d, ok := c.outcomes[id]; got = d; return ok || l.ended }) {
		c.t.Fatal("a message was not answered")
	}
	if l.Err != nil {
		return l.Err
	}
	if got.Descriptor != uint64(0x24) {
		return readError(at(got.Value.([]any), 0))
	}
	return nil
}

// Receive takes up to n messages, waiting no longer than limit for them.
func (l *Link) Receive(n int, limit time.Duration) []Received {
	c := l.c
	c.t.Helper()
	c.mu.Lock()
	have := l.count
	flow := []any{c.seen, uint32(10000), c.nextID, uint32(10000), l.handle, have, uint32(n)}
	c.mu.Unlock()
	c.frame(0, 0x13, flow, nil)
	c.wait(limit, func() bool { return len(l.list) >= n || l.ended })
	// What was not used is taken back, and what was sent meanwhile kept.
	c.mu.Lock()
	out := l.list
	l.list = nil
	l.count += uint32(len(out))
	flow = []any{c.seen, uint32(10000), c.nextID, uint32(10000), l.handle, l.count, uint32(0)}
	c.mu.Unlock()
	c.frame(0, 0x13, flow, nil)
	return out
}

// Settle answers a delivery with an outcome and waits for the server's own.
// It is the reason when the server could not do it.
func (l *Link) Settle(r Received, descriptor int, fields ...any) *amqp.Error {
	c := l.c
	c.t.Helper()
	if fields == nil {
		fields = []any{}
	}
	c.frame(0, 0x15, []any{true, r.ID, r.ID, false, amqp.Described{Descriptor: uint64(descriptor), Value: fields}}, nil)
	var got amqp.Described
	if !c.wait(patience, func() bool { d, ok := c.settled[r.ID]; got = d; return ok }) {
		c.t.Fatal("a settlement was not answered")
	}
	if got.Descriptor == uint64(0x25) {
		return readError(at(got.Value.([]any), 0))
	}
	if got.Descriptor != uint64(descriptor) {
		c.t.Errorf("settled with 0x%x and answered 0x%x", descriptor, got.Descriptor)
	}
	return nil
}

// Close detaches the link.
func (l *Link) Close() {
	l.c.frame(0, 0x16, []any{l.handle, true}, nil)
	l.c.wait(patience, func() bool { return l.ended })
}

// Ended waits for the server to end the link and answers why.
func (l *Link) Ended(limit time.Duration) *amqp.Error {
	l.c.wait(limit, func() bool { return l.ended })
	return l.Err
}

// Ask sends a request to a node that answers and returns its reply.
func (c *Client) Ask(node string, req *amqp.Message) *amqp.Message {
	c.t.Helper()
	in, aerr := c.Receiver(node, Options{Address: "reply"})
	if aerr == nil {
		var out *Link
		if out, aerr = c.Sender(node, Options{}); aerr == nil {
			req.SetProperty(amqp.PropMessageID, "ask")
			req.SetProperty(amqp.PropReplyTo, "reply")
			if aerr = out.Send(req); aerr == nil {
				got := in.Receive(1, patience)
				in.Close()
				out.Close()
				if len(got) != 1 || got[0].Msg.Property(amqp.PropCorrelationID) != "ask" {
					c.t.Fatalf("no reply from %s", node)
				}
				return got[0].Msg
			}
		}
	}
	return &amqp.Message{AppProps: amqp.Map{{Key: "statusCode", Value: int32(0)}, {Key: "errorCondition", Value: aerr.Condition}, {Key: "statusDescription", Value: aerr.Description}}}
}

// PutToken proves the client for an entity and answers the status.
func (c *Client) PutToken(kind, audience, token string) (int64, string) {
	c.t.Helper()
	m := c.Ask("$cbs", &amqp.Message{AppProps: amqp.Map{{Key: "operation", Value: "put-token"}, {Key: "type", Value: kind}, {Key: "name", Value: audience}}, Body: amqp.ValueBody(token)})
	n, _ := amqp.Int(m.AppProps.Get("status-code"))
	return n, amqp.Text(m.AppProps.Get("status-description"))
}
