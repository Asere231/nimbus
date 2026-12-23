package amqp

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestValuesRoundTrip(t *testing.T) {
	now := time.UnixMilli(1766480000123).UTC()
	for _, v := range []any{nil, true, false, uint8(7), uint16(300), uint32(0), uint32(255), uint32(70000), uint64(9), uint64(1 << 40), int8(-3), int16(-300),
		int32(-70000), int64(-1 << 40), float32(1.5), 2.25, now, UUID{1, 2, 3}, []byte("bin"), []byte{}, "text", strings.Repeat("x", 300), Symbol("sym"),
		[]any{}, []any{"a", uint32(1), nil}, Map{{Symbol("k"), "v"}, {"n", int64(3)}}, Array{Symbol("a"), Symbol("b")}, Array{int64(1), int64(-2)}, Array{now}, Array{UUID{9}},
		Described{uint64(0x24), []any{}}, Described{Symbol("a:b"), Map{}}} {
		got, rest, err := Decode(Encode(nil, v))
		if err != nil || len(rest) != 0 || !reflect.DeepEqual(got, v) {
			t.Errorf("%#v came back as %#v, %d left, %v", v, got, len(rest), err)
		}
	}
}

// The compact forms a client may use and this package never writes.
func TestCompactFormsAreRead(t *testing.T) {
	for in, want := range map[string]any{"\x43": uint32(0), "\x44": uint64(0), "\x56\x01": true, "\x54\xff": int32(-1), "\x55\xfe": int64(-2),
		"\xc0\x03\x02\x52\x05": nil, "\xc1\x05\x02\xa3\x01a\x41": Map{{Symbol("a"), true}}, "\xe0\x04\x02\x54\x01\x02": Array{int32(1), int32(2)},
		"\xe0\x02\x03\x41": Array{true, true, true}} {
		got, _, err := Decode([]byte(in))
		if want == nil {
			if err == nil {
				t.Errorf("%q, a list short of an element, read as %#v", in, got)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %#v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "\xb0\xff\xff\xff\xff", "\xd0\x00\x00\x00\x04\x7f\xff\xff\xff", "\xa1\x05ab", "\x3f", "\xc1\x02\x01\x40", strings.Repeat("\x00", 100)} {
		if v, _, err := Decode([]byte(bad)); err == nil {
			t.Errorf("%q read as %#v", bad, v)
		}
	}
}

func TestAValueNestedTooDeeplyIsRefused(t *testing.T) {
	nest := func(n int) []byte {
		v := any("x")
		for i := 0; i < n; i++ {
			v = []any{v}
		}
		return Encode(nil, v)
	}
	if _, _, err := Decode(nest(maxDepth)); err != nil {
		t.Errorf("%d deep: %v", maxDepth, err)
	}
	if _, _, err := Decode(nest(maxDepth + 1)); err == nil {
		t.Errorf("%d deep was read", maxDepth+1)
	}
}

func TestAMessageKeepsItsBodyByteForByte(t *testing.T) {
	// A body in a compact form, two data sections and a footer.
	body := "\x00\x53\x75\xa0\x02hi" + "\x00\x53\x75\xa0\x01!" + "\x00\x53\x78\xc1\x01\x00"
	m := &Message{Header: []any{true}, MessageAnn: Map{{Symbol("x-opt-a"), "b"}}, AppProps: Map{{"p", int32(4)}}, Body: []byte(body)}
	m.SetProperty(PropGroupID, "g1")
	back, err := ParseMessage(m.Bytes())
	if err != nil || string(back.Body) != body || back.Property(PropGroupID) != "g1" || back.Property(PropMessageID) != nil ||
		back.AppProps.Get("p") != int32(4) || back.MessageAnn.Get("x-opt-a") != "b" || string(back.Data()) != "hi!" {
		t.Fatalf("%+v %v", back, err)
	}
	batch := append(DataBody(m.Bytes()), DataBody((&Message{Body: ValueBody("two")}).Bytes())...)
	list, err := Unpack(BatchFormat, batch)
	if err != nil || len(list) != 2 || list[1].Value() != "two" {
		t.Fatalf("batch %v %v", list, err)
	}
	if _, err := Unpack(7, batch); err == nil {
		t.Error("an unknown message format was read")
	}
}

// memory is a node that keeps what it is sent and gives it back.
type memory struct {
	mu       sync.Mutex
	list     [][]byte
	wake     chan struct{}
	outcomes []Outcome
	released int
	closed   int
	refuse   bool
	fail     *Error
	slow     time.Duration // taken by Close
}

func (m *memory) Receive(format uint32, p []byte) *Error {
	if m.refuse {
		return errorf("test:no", "refused")
	}
	m.mu.Lock()
	m.list = append(m.list, append([]byte(nil), p...))
	close(m.wake)
	m.wake = make(chan struct{})
	m.mu.Unlock()
	return nil
}

func (m *memory) Next(ctx context.Context, wait bool) (*Delivery, *Error) {
	for {
		m.mu.Lock()
		if m.fail != nil {
			defer m.mu.Unlock()
			return nil, m.fail
		}
		if len(m.list) > 0 {
			p := m.list[0]
			m.list = m.list[1:]
			m.mu.Unlock()
			return &Delivery{Tag: []byte{1}, Payload: p, Settle: func(o Outcome) *Error {
				m.mu.Lock()
				defer m.mu.Unlock()
				m.outcomes = append(m.outcomes, o)
				if o.Kind == Released {
					return errorf("test:lost", "too late")
				}
				return nil
			}, Release: func() { m.mu.Lock(); m.released++; m.list = append([][]byte{p}, m.list...); m.mu.Unlock() }}, nil
		}
		wake := m.wake
		m.mu.Unlock()
		if !wait {
			return nil, nil
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return nil, nil
		}
	}
}

func (m *memory) Close() { time.Sleep(m.slow); m.mu.Lock(); m.closed++; m.mu.Unlock() }

type faulty struct{}

func (faulty) Next(context.Context, bool) (*Delivery, *Error) { panic("a bug in a source") }
func (faulty) Close()                                         {}

type testHandler struct {
	mem   *memory
	hold  chan struct{}
	links chan *Attach
}

func (h *testHandler) Login(c *Conn, mech, user, pass string) bool {
	return mech != "PLAIN" || user == "u" && pass == "p"
}

func (h *testHandler) Attach(ctx context.Context, c *Conn, a *Attach) (Node, *Error) {
	select {
	case h.links <- a:
	default:
	}
	switch a.Address {
	case "mem":
		return Node{Source: h.mem, Sink: h.mem, MaxMessageSize: 200000}, nil
	case "slow":
		select {
		case <-h.hold:
		case <-ctx.Done():
		}
		return Node{Source: h.mem}, nil
	case "attach!":
		panic("a bug in Attach")
	case "next!":
		return Node{Source: faulty{}}, nil
	case "service!":
		return Node{Service: func(*Message) *Message { panic("a bug in a service") }}, nil
	case "echo":
		return Node{Service: func(req *Message) *Message {
			return &Message{Body: ValueBody("re: " + Text(req.Value()) + " at " + c.Host())}
		}}, nil
	}
	return Node{}, errorf("amqp:not-found", "no %s", a.Address)
}

// client is just enough of the other end.
type client struct {
	t *testing.T
	c *Conn
}

func dial(t *testing.T, h Handler, mech string, initial []byte) *client {
	t.Helper()
	a, b := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		if err := Serve(ctx, b, "sni.example", h); err != nil {
			t.Logf("server: %v", err)
		}
		close(done)
	}()
	t.Cleanup(func() { cancel(); a.Close(); <-done })
	c := &client{t, &Conn{nc: a, peerMax: maxFrame, cancel: func() {}}}
	_ = a.SetDeadline(time.Now().Add(10 * time.Second))
	c.head(3)
	if code, f := c.next(); code != codeMechanisms || len(List(f[0])) != 4 {
		t.Fatalf("mechanisms: %x %v", code, f)
	}
	_ = c.c.writeFrame(1, 0, codeInit, []any{Symbol(mech), initial}, nil)
	return c
}

func (c *client) head(p byte) {
	want := []byte{'A', 'M', 'Q', 'P', p, 1, 0, 0}
	got := make([]byte, 8)
	go func() { _, _ = c.c.nc.Write(want) }()
	if _, err := c.c.nc.Read(got); err != nil || !bytes.Equal(got, want) {
		c.t.Fatalf("header %q %v", got, err)
	}
}

func (c *client) next() (int64, []any) { code, f, _ := c.nextPayload(); return code, f }

func (c *client) nextPayload() (int64, []any, []byte) {
	c.t.Helper()
	_ = c.c.nc.SetReadDeadline(time.Now().Add(10 * time.Second))
	code, f, p, _, err := c.c.read()
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	return code, f, p
}

func (c *client) expect(code int64) []any {
	c.t.Helper()
	got, f := c.next()
	if got != code {
		c.t.Fatalf("frame %x %v, want %x", got, f, code)
	}
	return f
}

func (c *client) send(code int, f []any, payload []byte) {
	c.t.Helper()
	if err := c.c.write(0, code, f, payload); err != nil {
		c.t.Fatal(err)
	}
}

// open gets as far as a session.
func (c *client) open(maxFrame uint32) {
	c.t.Helper()
	if f := c.expect(codeOutcome); f[0] != uint8(0) {
		c.t.Fatalf("login %v", f)
	}
	c.head(0)
	c.send(codeOpen, []any{"me", "host.example", maxFrame}, nil)
	if f := c.expect(codeOpen); len(f) != 10 {
		c.t.Errorf("an open of %d fields: a client reads the tenth", len(f))
	}
	c.send(codeBegin, []any{nil, uint32(0), uint32(1000), uint32(1000)}, nil)
	c.expect(codeBegin)
}

func (c *client) attach(name string, h uint32, receiver bool, address string) []any {
	src, dst := any(Described{uint64(codeSource), []any{"mine"}}), any(Described{uint64(codeTarget), []any{address}})
	if receiver {
		src, dst = Described{uint64(codeSource), []any{address}}, Described{uint64(codeTarget), []any{"mine"}}
	}
	c.send(codeAttach, []any{name, h, receiver, nil, nil, src, dst, nil, nil, uint32(0)}, nil)
	return c.expect(codeAttach)
}

func (c *client) credit(h, count, n uint32, drain bool) {
	c.send(codeFlow, []any{uint32(0), uint32(1000), uint32(0), uint32(1000), h, count, n, nil, drain}, nil)
}

func (c *client) transfer(h, id uint32, more bool, p []byte) {
	c.send(codeTransfer, []any{h, id, []byte{1}, uint32(0), false, more}, p)
}

func newHandler() *testHandler {
	return &testHandler{mem: &memory{wake: make(chan struct{})}, hold: make(chan struct{}), links: make(chan *Attach, 10)}
}

func TestSendThenReceiveInManyFrames(t *testing.T) {
	h := newHandler()
	c := dial(t, h, "ANONYMOUS", nil)
	c.open(1024)
	c.attach("tx", 0, false, "mem")
	if f := c.expect(codeFlow); f[6] != uint32(senderCredit) {
		t.Fatalf("credit %v", f)
	}
	big := (&Message{Body: DataBody(bytes.Repeat([]byte("nimbus "), 5000))}).Bytes()
	c.transfer(0, 0, true, big[:20000])
	c.transfer(0, 0, false, big[20000:])
	f := c.expect(codeDisposition)
	if d := f[4].(Described); d.Descriptor != uint64(codeAccepted) || f[3] != true {
		t.Fatalf("disposition %v", f)
	}
	c.attach("rx", 1, true, "mem")
	c.credit(1, 0, 1, false)
	var got []byte
	frames := 0
	for more := true; more; {
		code, f, p := c.nextPayload()
		if code != codeTransfer || len(p) > 1024 {
			t.Fatalf("%x with %d bytes", code, len(p))
		}
		more, _ = field(f, 5).(bool)
		got = append(got, p...)
		frames++
	}
	if !bytes.Equal(got, big) || frames < 30 {
		t.Fatalf("%d of %d bytes in %d frames", len(got), len(big), frames)
	}
	// Not settled by the client: the server says it is settled.
	c.send(codeDisposition, []any{true, uint32(0), nil, false, Described{uint64(codeModified), []any{true, true, Map{{Symbol("k"), "v"}}}}}, nil)
	c.expect(codeDisposition)
	if o := h.mem.outcomes[0]; o.Kind != Modified || !o.UndeliverableHere || o.Annotations.Get("k") != "v" {
		t.Fatalf("outcome %+v", o)
	}
}

func TestCreditIsKeptTo(t *testing.T) {
	h := newHandler()
	for i := 0; i < 5; i++ {
		_ = h.mem.Receive(0, (&Message{Body: ValueBody(fmt.Sprint(i))}).Bytes())
	}
	c := dial(t, h, "MSSBCBS", nil)
	c.open(0)
	c.attach("rx", 0, true, "mem")
	c.credit(0, 0, 2, false)
	c.expect(codeTransfer)
	c.expect(codeTransfer)
	// Echo asks for a flow: had a third been sent it would come first.
	c.send(codeFlow, []any{uint32(0), uint32(1000), uint32(0), uint32(1000), uint32(0), uint32(2), uint32(0), nil, false, true}, nil)
	if f := c.expect(codeFlow); f[5] != uint32(2) || f[6] != uint32(0) {
		t.Fatalf("flow %v", f)
	}
	// A drain takes what there is and hands back the rest of the credit.
	c.credit(0, 2, 10, true)
	for i := 0; i < 3; i++ {
		c.expect(codeTransfer)
	}
	if f := c.expect(codeFlow); f[5] != uint32(12) || f[6] != uint32(0) || f[8] != true {
		t.Fatalf("after a drain: %v", f)
	}
	// Settling something it is told is lost.
	c.send(codeDisposition, []any{true, uint32(1), uint32(2), false, Described{uint64(codeReleased), []any{}}}, nil)
	for i := 0; i < 2; i++ {
		if f := c.expect(codeDisposition); f[4].(Described).Descriptor != uint64(codeRejected) {
			t.Fatalf("a lost lock: %v", f)
		}
	}
}

func TestASenderIsGivenMoreCredit(t *testing.T) {
	c := dial(t, newHandler(), "ANONYMOUS", nil)
	c.open(0)
	c.attach("tx", 0, false, "mem")
	c.expect(codeFlow)
	for i := uint32(0); i <= senderCredit/2; i++ {
		c.transfer(0, i, false, (&Message{Body: ValueBody("m")}).Bytes())
		c.expect(codeDisposition)
	}
	if f := c.expect(codeFlow); f[5] != uint32(senderCredit/2+1) || f[6] != uint32(senderCredit) {
		t.Errorf("the credit is not renewed: %v", f)
	}
}

func TestTheSessionWindowHoldsATransferBack(t *testing.T) {
	h := newHandler()
	_ = h.mem.Receive(0, (&Message{Body: ValueBody("a")}).Bytes())
	_ = h.mem.Receive(0, (&Message{Body: ValueBody("b")}).Bytes())
	c := dial(t, h, "ANONYMOUS", nil)
	c.open(0)
	c.attach("rx", 0, true, "mem")
	c.send(codeFlow, []any{uint32(0), uint32(1), uint32(0), uint32(1000), uint32(0), uint32(0), uint32(5)}, nil)
	c.expect(codeTransfer)
	c.send(codeFlow, []any{uint32(1), uint32(0), uint32(0), uint32(1000), nil, nil, nil, nil, nil, true}, nil)
	c.expect(codeFlow) // and not the second transfer
	c.send(codeFlow, []any{uint32(1), uint32(1), uint32(0), uint32(1000)}, nil)
	c.expect(codeTransfer)
}

func TestRequestResponse(t *testing.T) {
	c := dial(t, newHandler(), "PLAIN", []byte("\x00u\x00p"))
	c.open(0)
	c.attach("req", 0, false, "echo")
	c.expect(codeFlow)
	c.attach("resp", 1, true, "echo")
	c.credit(1, 0, 10, false)
	req := &Message{Body: ValueBody("hello")}
	req.SetProperty(PropMessageID, uint64(42))
	req.SetProperty(PropReplyTo, "mine")
	c.transfer(0, 0, false, req.Bytes())
	for i := 0; i < 2; i++ { // the disposition and the reply, in either order
		code, _, p := c.nextPayload()
		if code == codeTransfer {
			m, err := ParseMessage(p)
			if err != nil || m.Value() != "re: hello at host.example" || m.Property(PropCorrelationID) != uint64(42) {
				t.Fatalf("reply %v %v", m, err)
			}
		}
	}
}

func TestRefusals(t *testing.T) {
	c := dial(t, newHandler(), "PLAIN", []byte("\x00u\x00wrong"))
	if f := c.expect(codeOutcome); f[0] != uint8(1) {
		t.Errorf("a wrong password: %v", f)
	}
	c = dial(t, newHandler(), "SCRAM", nil)
	if f := c.expect(codeOutcome); f[0] != uint8(1) {
		t.Errorf("an unknown mechanism: %v", f)
	}
	h := newHandler()
	c = dial(t, h, "ANONYMOUS", nil)
	c.open(0)
	if f := c.attach("rx", 0, true, "nowhere"); field(f, 5) != nil {
		t.Errorf("a refused link has a source: %v", f)
	}
	if f := c.expect(codeDetach); field(f[2].(Described).Value.([]any), 0) != Symbol("amqp:not-found") {
		t.Errorf("detach %v", f)
	}
	// The handle can be used again once the client has answered.
	c.send(codeDetach, []any{uint32(0), true}, nil)
	h.mem.refuse = true
	c.attach("tx", 0, false, "mem")
	c.expect(codeFlow)
	c.transfer(0, 0, false, (&Message{Body: ValueBody(1)}).Bytes())
	if f := c.expect(codeDisposition); f[4].(Described).Descriptor != uint64(codeRejected) {
		t.Errorf("a refused message: %v", f)
	}
	c.transfer(0, 1, false, make([]byte, 60000))
	c.expect(codeDisposition)
	for i := 0; i < 4; i++ {
		c.transfer(0, 2, true, make([]byte, 60000))
	}
	if f := c.expect(codeDetach); field(f[2].(Described).Value.([]any), 0) != Symbol("amqp:link:message-size-exceeded") {
		t.Errorf("a message too large: %v", f)
	}
	c.send(codeEnd, []any{}, nil)
	c.expect(codeEnd)
	c.send(codeClose, []any{}, nil)
	c.expect(codeClose)
}

func TestALinkEndedFromEitherSide(t *testing.T) {
	h := newHandler()
	c := dial(t, h, "ANONYMOUS", nil)
	c.open(0)
	c.attach("rx", 0, true, "mem")
	go (<-h.links).Detach(errorf("test:gone", "bye"))
	if f := c.expect(codeDetach); field(f[2].(Described).Value.([]any), 0) != Symbol("test:gone") {
		t.Fatalf("%v", f)
	}
	// One that waits does not hold up the rest of the connection.
	c.send(codeAttach, []any{"slow", uint32(1), true, nil, nil, Described{uint64(codeSource), []any{"slow"}}, nil}, nil)
	c.attach("rx2", 2, true, "mem")
	c.credit(1, 0, 1, false) // kept until the link is answered
	close(h.hold)
	c.expect(codeAttach)
	_ = h.mem.Receive(0, (&Message{Body: ValueBody("x")}).Bytes())
	if f := c.expect(codeTransfer); f[0] != uint32(1) {
		t.Fatalf("the transfer went to %v", f)
	}
	c.send(codeDetach, []any{uint32(2), true}, nil)
	c.expect(codeDetach)
	for i := 0; ; i++ {
		h.mem.mu.Lock()
		n := h.mem.closed
		h.mem.mu.Unlock()
		if n == 4 { // each is a source and a sink
			break
		}
		if i > 200 {
			t.Fatalf("%d of 4 ends closed", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAnIdleConnectionIsKept(t *testing.T) {
	c := dial(t, newHandler(), "ANONYMOUS", nil)
	c.expect(codeOutcome)
	c.head(0)
	c.send(codeOpen, []any{"me", nil, uint32(4096), uint16(1), uint32(40)}, nil)
	c.expect(codeOpen)
	var h [8]byte
	start := time.Now()
	for i := 0; i < 3; i++ {
		if _, err := c.c.nc.Read(h[:]); err != nil || h != [8]byte{0, 0, 0, 8, 2, 0, 0, 0} {
			t.Fatalf("%v %v", h, err)
		}
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("three empty frames took %s", d)
	}
}

// Whatever a client can send is written back, since Service Bus and Event Hubs
// write a message's annotations and properties again.
func TestEveryArrayAClientCanSendIsWrittenBack(t *testing.T) {
	array := func(count byte, constructorAndBody ...byte) []byte {
		return append([]byte{0xe0, byte(len(constructorAndBody) + 1), count}, constructorAndBody...)
	}
	for name, wire := range map[string][]byte{
		"empty": array(0, 0xa3), "null": array(3, 0x40), "true": array(2, 0x41), "false": array(2, 0x42), "bool": array(2, 0x56, 1, 0), "uint 0": array(2, 0x43), "ulong 0": array(2, 0x44),
		"empty list": array(2, 0x45), "ubyte": array(2, 0x50, 1, 2), "byte": array(2, 0x51, 1, 0xff), "smalluint": array(2, 0x52, 1, 2), "smallulong": array(2, 0x53, 1, 2),
		"smallint": array(2, 0x54, 1, 0xff), "smalllong": array(2, 0x55, 1, 0xff), "ushort": array(1, 0x60, 1, 2), "short": array(1, 0x61, 0xff, 2), "uint": array(1, 0x70, 1, 2, 3, 4),
		"int": array(1, 0x71, 1, 2, 3, 4), "float": array(1, 0x72, 0x40, 0, 0, 0), "decimal32": array(1, 0x74, 1, 2, 3, 4), "ulong": array(1, 0x80, 1, 2, 3, 4, 5, 6, 7, 8),
		"long": array(1, 0x81, 1, 2, 3, 4, 5, 6, 7, 8), "double": array(1, 0x82, 0x40, 0, 0, 0, 0, 0, 0, 0), "timestamp": array(1, 0x83, 0, 0, 1, 2, 3, 4, 5, 6),
		"uuid": array(1, append([]byte{0x98}, make([]byte, 16)...)...), "binary": array(2, 0xa0, 1, 9, 0), "string": array(2, 0xa1, 1, 'a', 1, 'b'), "symbol": array(1, 0xa3, 1, 'a'),
		"list": array(2, 0xc0, 3, 1, 0x50, 7, 1, 0), "map": array(1, 0xc1, 5, 2, 0xa1, 1, 'k', 0x41), "array": array(1, 0xe0, 4, 2, 0x50, 1, 2),
		"described": array(2, 0, 0x53, 9, 0x50, 1, 2), "described list": array(1, 0, 0xa3, 1, 'd', 0x45),
	} {
		v, rest, err := Decode(wire)
		if err != nil || len(rest) != 0 {
			t.Errorf("%s was not read: %v", name, err)
			continue
		}
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("%s: %v", name, p)
				}
			}()
			again, rest, err := Decode(Encode(nil, v))
			if err != nil || len(rest) != 0 || !reflect.DeepEqual(v, again) {
				t.Errorf("%s: %#v came back as %#v, %v", name, v, again, err)
			}
		}()
	}
	// One constructor serves small numbers and large ones, and long texts.
	for _, x := range []Array{{uint32(1), uint32(300)}, {uint64(1), uint64(300)}, {[]byte("a"), make([]byte, 300)}, {"a", strings.Repeat("b", 300)}, {[]any{}, []any{uint32(1)}}} {
		if v, _, err := Decode(Encode(nil, x)); err != nil || !reflect.DeepEqual(v, x) {
			t.Errorf("%T: %v %v", x[0], v, err)
		}
	}
	// Two types in one array cannot be written as one, and are kept as a list.
	if v, _, err := Decode(Encode(nil, Array{int32(1), "a"})); err != nil || !reflect.DeepEqual(v, []any{int32(1), "a"}) {
		t.Errorf("a mixed array: %#v %v", v, err)
	}
}

// An array of nulls has no bytes for its elements, so its count is only a
// claim; many of them in one value may claim no more together.
func TestElementsWithoutBytesAreFew(t *testing.T) {
	nulls := func(n uint32) []byte {
		return binary.BigEndian.AppendUint32([]byte{0xf0, 0, 0, 0, 5}, n)
	}
	if v, _, err := Decode(append(nulls(1000), 0x40)); err != nil || len(v.(Array)) != 1000 {
		t.Errorf("a thousand nulls: %v", err)
	}
	if _, _, err := Decode(append(nulls(1<<20), 0x40)); err == nil {
		t.Error("a million nulls in ten bytes were read")
	}
	var body []byte
	for i := 0; i < 100; i++ {
		body = append(append(body, nulls(1000)...), 0x41)
	}
	list := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32([]byte{0xd0}, uint32(len(body)+4)), 100)
	if _, _, err := Decode(append(list, body...)); err == nil {
		t.Error("a hundred thousand in a hundred arrays were read")
	}
}

func FuzzWhatIsReadCanBeWritten(f *testing.F) {
	f.Add([]byte{0xe0, 3, 2, 0x56, 1, 0})
	f.Add([]byte{0, 0x53, 0x72, 0xc1, 5, 2, 0xa1, 1, 'k', 0x41})
	f.Fuzz(func(t *testing.T, b []byte) {
		v, _, err := Decode(b)
		if err != nil {
			return
		}
		if _, _, err := Decode(Encode(nil, v)); err != nil {
			t.Errorf("%#v was written as something that cannot be read: %v", v, err)
		}
	})
}

// A bug met on one connection ends that one, and not Nimbus with every other.
func TestAPanicEndsOnlyItsConnection(t *testing.T) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	h := newHandler()
	other := dial(t, h, "ANONYMOUS", nil)
	other.open(0)
	for _, address := range []string{"attach!", "next!", "service!"} {
		c := dial(t, h, "ANONYMOUS", nil)
		c.open(0)
		c.send(codeAttach, []any{"x", uint32(0), address == "next!", nil, nil, Described{uint64(codeSource), []any{address}}, Described{uint64(codeTarget), []any{address}}, nil, nil, uint32(0)}, nil)
		if address == "next!" {
			c.credit(0, 0, 1, false)
		} else if address == "service!" {
			c.expect(codeAttach)
			c.transfer(0, 0, false, (&Message{Body: ValueBody("x")}).Bytes())
		}
		_ = c.c.nc.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.Copy(io.Discard, c.c.nc); err != nil {
			t.Errorf("%s: the connection was not closed: %v", address, err)
		}
	}
	if f := other.attach("rx", 0, true, "mem"); f[0] != "rx" {
		t.Errorf("another connection: %v", f)
	}
}

// azure-servicebus 7.15.0 detaches a receiver's management links after it has
// ended their session. Ending the connection for that left the client a broken
// pipe, which its TLS library then also reported on another connection.
func TestAnEndedSessionIsStillSpokenOf(t *testing.T) {
	c := dial(t, newHandler(), "ANONYMOUS", nil)
	c.open(0)
	c.attach("rx", 0, true, "mem")
	c.send(codeEnd, []any{}, nil)
	c.expect(codeEnd)
	c.send(codeDetach, []any{uint32(0), false}, nil)
	c.credit(0, 0, 1, false)
	c.send(codeDisposition, []any{true, uint32(0), uint32(0), true, Described{uint64(codeAccepted), []any{}}}, nil)
	c.send(codeClose, []any{}, nil)
	if f := c.expect(codeClose); field(f, 0) != nil {
		t.Errorf("closed with %v", f)
	}
}

// A client told that its link has ended may open the next one at once, and
// what the first one held, a session's lock for one, is free by then.
func TestALinkHasLetGoWhenItsEndIsAnswered(t *testing.T) {
	for code, f := range map[int][]any{codeDetach: {uint32(0), true}, codeEnd: {}} {
		h := newHandler()
		h.mem.slow = 30 * time.Millisecond
		c := dial(t, h, "ANONYMOUS", nil)
		c.open(0)
		c.attach("rx", 0, true, "mem")
		c.send(code, f, nil)
		c.expect(int64(code))
		h.mem.mu.Lock()
		n := h.mem.closed
		h.mem.mu.Unlock()
		if n != 2 { // a source and a sink
			t.Errorf("%x was answered with %d of 2 ends closed", code, n)
		}
	}
}
