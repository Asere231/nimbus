package amqp

import (
	"context"
	"encoding/binary"
	"sync"
)

type session struct {
	c  *Conn
	ch uint16
	// The client's half of the session's flow control, in transfer frames.
	nextIncoming uint32
	// Ours: how many more transfer frames the client will take.
	nextOutgoing uint32
	window       uint32
	nextDelivery uint32
	links        map[uint32]*link
	unsettled    map[uint32]unsettled
}

type unsettled struct {
	l *link
	d *Delivery
}

type link struct {
	s      *session
	handle uint32
	a      Attach
	node   Node
	ctx    context.Context
	cancel context.CancelFunc
	closed bool

	// credit and count are the receiver's: the client's when it receives,
	// ours when it sends.
	credit uint32
	count  uint32
	drain  bool
	wake   context.CancelFunc // ends the wait for a message, to look again

	// A message arriving in several transfers.
	partial []byte
	format  uint32
	settled bool
	id      uint32
	started bool
}

func (s *session) closeLocked() {
	for _, l := range s.links {
		l.closeLocked()
	}
}

func (l *link) closeLocked() {
	if l.closed {
		return
	}
	l.closed = true
	l.cancel()
	delete(l.s.links, l.handle)
	for id, u := range l.s.unsettled {
		if u.l == l {
			delete(l.s.unsettled, id)
		}
	}
	l.s.c.cond.Broadcast()
	l.closeNode()
}

func (l *link) closeNode() {
	if l.node.Source != nil {
		go l.node.Source.Close()
	}
	if l.node.Sink != nil {
		go l.node.Sink.Close()
	}
}

// frame carries out one performative. An error ends the connection.
func (c *Conn) frame(code int64, ch uint16, f []any, payload []byte) *Error {
	c.mu.Lock()
	s := c.sessions[ch]
	c.mu.Unlock()
	if code == codeBegin {
		if s != nil {
			return errorf("amqp:not-allowed", "channel %d already has a session", ch)
		}
		next, _ := Int(field(f, 1))
		window, _ := Int(field(f, 2))
		s = &session{c: c, ch: ch, nextIncoming: uint32(next), window: uint32(window),
			links: map[uint32]*link{}, unsettled: map[uint32]unsettled{}}
		c.mu.Lock()
		c.sessions[ch] = s
		c.mu.Unlock()
		_ = c.write(ch, codeBegin, []any{ch, uint32(0), uint32(sessionWindow), uint32(sessionWindow), uint32(255)}, nil)
		return nil
	}
	if s == nil {
		switch code {
		case codeDetach, codeFlow, codeDisposition, codeEnd:
			return nil // about a session that has ended, which a client may still do
		}
		return errorf("amqp:not-allowed", "channel %d has no session", ch)
	}
	switch code {
	case codeAttach:
		return s.attach(f)
	case codeFlow:
		s.flow(f)
	case codeTransfer:
		return s.transfer(f, payload)
	case codeDisposition:
		s.disposition(f)
	case codeDetach:
		h, _ := Int(field(f, 0))
		c.mu.Lock()
		l := s.links[uint32(h)]
		if l != nil {
			l.closeLocked()
		}
		c.mu.Unlock()
		if l != nil { // otherwise it answers a detach of ours
			closed, _ := field(f, 1).(bool)
			_ = c.write(ch, codeDetach, []any{uint32(h), closed}, nil)
		}
	case codeEnd:
		c.mu.Lock()
		s.closeLocked()
		delete(c.sessions, ch)
		c.mu.Unlock()
		_ = c.write(ch, codeEnd, []any{}, nil)
	default:
		return errorf("amqp:not-implemented", "0x%02x is not a performative", code)
	}
	return nil
}

func terminus(v any) ([]any, string) {
	d, _ := v.(Described)
	list, _ := d.Value.([]any)
	return list, Text(field(list, 0))
}

func (s *session) attach(f []any) *Error {
	c := s.c
	h, _ := Int(field(f, 1))
	clientReceives, _ := field(f, 2).(bool)
	sndMode, given := Int(field(f, 3))
	source, sourceAddr := terminus(field(f, 5))
	_, targetAddr := terminus(field(f, 6))
	a := Attach{Name: Text(field(f, 0)), ClientSends: !clientReceives}
	a.Properties, _ = field(f, 13).(Map)
	for _, c := range append(List(field(f, 12)), field(f, 12)) { // one, or an array
		if t := Text(c); t != "" {
			a.Capabilities = append(a.Capabilities, t)
		}
	}
	if a.ClientSends {
		a.Address, a.ClientAddress = targetAddr, sourceAddr
	} else {
		a.Address, a.ClientAddress = sourceAddr, targetAddr
		a.Settled = given && sndMode == 1
		a.Filter, _ = field(source, 7).(Map)
	}
	l := &link{s: s, handle: uint32(h), a: a}
	l.ctx, l.cancel = context.WithCancel(c.ctx)
	if a.ClientSends {
		n, _ := Int(field(f, 9))
		l.count, l.credit = uint32(n), senderCredit
	}
	l.a.Detach = l.fail
	c.mu.Lock()
	_, taken := s.links[l.handle]
	if !taken {
		s.links[l.handle] = l
	}
	c.mu.Unlock()
	if taken {
		l.cancel()
		return errorf("amqp:session:handle-in-use", "handle %d is in use", h)
	}
	// Off the read loop, since a session's lock may be waited for. What the
	// client sends meanwhile about the link is kept on it.
	go s.answerAttach(l, f, source)
	return nil
}

func (s *session) answerAttach(l *link, f, source []any) {
	c, a := s.c, &l.a
	defer c.contain()
	node, aerr := c.h.Attach(l.ctx, c, a)
	if aerr == nil && node.Service != nil && !a.ClientSends {
		node.Source = &replies{wake: make(chan struct{}, 1)}
	}
	if aerr == nil && (a.ClientSends && node.Sink == nil && node.Service == nil || !a.ClientSends && node.Source == nil) {
		aerr = errorf("amqp:not-allowed", "%s cannot be used in this direction", a.Address)
	}
	reply := []any{a.Name, l.handle, a.ClientSends, field(f, 3), field(f, 4), field(f, 5), field(f, 6), nil, nil, nil, nil, nil, nil, nil}
	if !a.ClientSends {
		reply[9] = uint32(0) // initial-delivery-count, required of a sender
		if len(source) > 7 {
			shown := append([]any(nil), source...)
			shown[7] = nil
			if len(node.Filter) > 0 {
				shown[7] = node.Filter
			}
			reply[5] = Described{uint64(codeSource), shown}
		}
	}
	if node.MaxMessageSize == 0 {
		node.MaxMessageSize = defaultMaxSize
	}
	reply[10] = node.MaxMessageSize
	if len(node.Properties) > 0 {
		reply[13] = node.Properties
	}
	if aerr != nil {
		// A refusal has no frame of its own: the link is attached with no
		// terminus and then detached with the error.
		reply[5], reply[6], reply[10] = nil, nil, nil
		c.mu.Lock()
		closed := l.closed
		c.mu.Unlock()
		if !closed {
			_ = c.write(s.ch, codeAttach, reply, nil)
			l.fail(aerr)
		}
		return
	}
	c.mu.Lock()
	l.node = node
	if l.closed { // the client left while it waited
		c.mu.Unlock()
		l.closeNode()
		return
	}
	c.mu.Unlock()
	_ = c.write(s.ch, codeAttach, reply, nil)
	if a.ClientSends {
		s.sendFlow(l, false)
	} else {
		go l.pump()
	}
}

// sendFlow tells the client where the session, and a link, stand.
func (s *session) sendFlow(l *link, drained bool) {
	s.c.mu.Lock()
	f := []any{s.nextIncoming, uint32(sessionWindow), s.nextOutgoing, uint32(sessionWindow)}
	if l != nil {
		f = append(f, l.handle, l.count, l.credit)
		if drained {
			f = append(f, uint32(0), true)
		}
	}
	s.c.mu.Unlock()
	_ = s.c.write(s.ch, codeFlow, f, nil)
}

func (s *session) flow(f []any) {
	c := s.c
	c.mu.Lock()
	next, _ := Int(field(f, 0)) // absent until the client has seen our begin, when it is 0
	window, _ := Int(field(f, 1))
	s.window = uint32(next) + uint32(window) - s.nextOutgoing
	var l *link
	if h, ok := Int(field(f, 4)); ok {
		l = s.links[uint32(h)]
	}
	if l != nil && !l.a.ClientSends {
		count, ok := Int(field(f, 5))
		if !ok {
			count = 0
		}
		credit, _ := Int(field(f, 6))
		l.credit = uint32(count) + uint32(credit) - l.count
		if int32(l.credit) < 0 {
			l.credit = 0
		}
		l.drain, _ = field(f, 8).(bool)
		if l.wake != nil {
			l.wake()
		}
	}
	echo, _ := field(f, 9).(bool)
	c.cond.Broadcast()
	c.mu.Unlock()
	if echo {
		s.sendFlow(l, false)
	}
}

// pump sends a link's messages as the client gives credit for them.
func (l *link) pump() {
	s, c := l.s, l.s.c
	defer c.contain()
	for {
		c.mu.Lock()
		for !l.closed && l.credit == 0 {
			if l.drain {
				l.drain = false // nothing left to use up
				c.mu.Unlock()
				s.sendFlow(l, true)
				c.mu.Lock()
				continue
			}
			c.cond.Wait()
		}
		if l.closed {
			c.mu.Unlock()
			return
		}
		drain := l.drain
		ctx, cancel := context.WithCancel(l.ctx)
		l.wake = cancel
		c.mu.Unlock()

		d, aerr := l.node.Source.Next(ctx, !drain)
		cancel()
		if aerr != nil {
			l.fail(aerr)
			return
		}
		c.mu.Lock()
		l.wake = nil
		if d == nil {
			done := drain && l.drain && !l.closed
			if done {
				l.count += l.credit
				l.credit, l.drain = 0, false
			}
			c.mu.Unlock()
			if done {
				s.sendFlow(l, true)
			}
			continue
		}
		if l.closed || l.credit == 0 {
			c.mu.Unlock()
			if d.Release != nil {
				d.Release()
			}
			continue
		}
		id := s.nextDelivery
		s.nextDelivery++
		l.credit--
		l.count++
		if d.Settle != nil {
			s.unsettled[id] = unsettled{l, d}
		}
		c.mu.Unlock()
		if !l.send(id, d) {
			return
		}
	}
}

// send writes one delivery in as many transfers as it takes.
func (l *link) send(id uint32, d *Delivery) bool {
	s, c := l.s, l.s.c
	const overhead = 256
	chunk := c.peerMax - overhead
	if chunk < 256 {
		chunk = 256
	}
	for first, rest := true, d.Payload; first || len(rest) > 0; first = false {
		c.mu.Lock()
		for !l.closed && int32(s.window) <= 0 {
			c.cond.Wait()
		}
		if l.closed {
			c.mu.Unlock()
			return false
		}
		s.window--
		s.nextOutgoing++
		c.mu.Unlock()
		part := rest
		if len(part) > chunk {
			part = part[:chunk]
		}
		rest = rest[len(part):]
		f := []any{l.handle, nil, nil, nil, d.Settle == nil, len(rest) > 0}
		if first {
			f[1], f[2], f[3] = id, d.Tag, uint32(0)
		}
		if c.write(s.ch, codeTransfer, f, part) != nil {
			return false
		}
	}
	return true
}

// fail ends a link from this side.
func (l *link) fail(e *Error) {
	c := l.s.c
	c.mu.Lock()
	was := l.closed
	l.closeLocked()
	c.mu.Unlock()
	if !was {
		_ = c.write(l.s.ch, codeDetach, []any{l.handle, true, e.encode()}, nil)
	}
}

func (s *session) transfer(f []any, payload []byte) *Error {
	c := s.c
	h, _ := Int(field(f, 0))
	c.mu.Lock()
	s.nextIncoming++
	refresh := s.nextIncoming%(sessionWindow/4) == 0
	l := s.links[uint32(h)]
	c.mu.Unlock()
	if refresh {
		s.sendFlow(nil, false)
	}
	if l == nil {
		return nil // sent before it saw our detach
	}
	if !l.a.ClientSends || l.node.Sink == nil && l.node.Service == nil {
		return errorf("amqp:not-allowed", "a transfer on a link that does not take one")
	}
	if !l.started {
		id, _ := Int(field(f, 1))
		format, _ := Int(field(f, 3))
		l.started, l.id, l.format, l.partial, l.settled = true, uint32(id), uint32(format), nil, false
	}
	if settled, _ := field(f, 4).(bool); settled {
		l.settled = true
	}
	l.partial = append(l.partial, payload...)
	if aborted, _ := field(f, 9).(bool); aborted {
		l.started, l.partial = false, nil
		return nil
	}
	if uint64(len(l.partial)) > l.node.MaxMessageSize {
		l.fail(errorf("amqp:link:message-size-exceeded", "a message is at most %d bytes on this link", l.node.MaxMessageSize))
		return nil
	}
	if more, _ := field(f, 5).(bool); more {
		return nil
	}
	l.started = false
	rejected := l.deliver(l.format, l.partial)
	l.partial = nil
	if !l.settled {
		state := Described{uint64(codeAccepted), []any{}}
		if rejected != nil {
			state = Described{uint64(codeRejected), []any{rejected.encode()}}
		}
		_ = c.write(s.ch, codeDisposition, []any{true, l.id, l.id, true, state}, nil)
	}
	c.mu.Lock()
	l.count++
	l.credit--
	low := l.credit < senderCredit/2
	if low {
		l.credit = senderCredit
	}
	c.mu.Unlock()
	if low {
		s.sendFlow(l, false)
	}
	return nil
}

func (l *link) deliver(format uint32, payload []byte) *Error {
	if l.node.Service == nil {
		return l.node.Sink.Receive(format, payload)
	}
	req, err := ParseMessage(payload)
	if err != nil {
		return errorf("amqp:decode-error", "%s", err)
	}
	resp := l.node.Service(req)
	resp.SetProperty(PropCorrelationID, req.Property(PropMessageID))
	to := Text(req.Property(PropReplyTo))
	if r := l.s.c.replyLink(to, l.a.Address); r != nil {
		r.add(resp.Bytes())
	}
	return nil
}

// replyLink is where a reply goes: the receiving link whose own address the
// request gave, or else the one on the same node.
func (c *Conn) replyLink(to, node string) *replies {
	c.mu.Lock()
	defer c.mu.Unlock()
	var same *replies
	for _, s := range c.sessions {
		for _, l := range s.links {
			r, ok := l.node.Source.(*replies)
			switch {
			case !ok:
			case to != "" && l.a.ClientAddress == to:
				return r
			case l.a.Address == node:
				same = r
			}
		}
	}
	return same
}

// disposition settles deliveries the client has decided about.
func (s *session) disposition(f []any) {
	if receiver, _ := field(f, 0).(bool); !receiver {
		return // about messages it sent, which were settled when they arrived
	}
	first, _ := Int(field(f, 1))
	last, ok := Int(field(f, 2))
	if !ok {
		last = first
	}
	bySettled, _ := field(f, 3).(bool)
	state, _ := field(f, 4).(Described)
	c := s.c
	type one struct {
		id uint32
		u  unsettled
	}
	var due []one
	c.mu.Lock()
	for id, u := range s.unsettled {
		if id-uint32(first) <= uint32(last)-uint32(first) {
			due = append(due, one{id, u})
			delete(s.unsettled, id)
		}
	}
	c.mu.Unlock()
	o := outcomeOf(state)
	for _, d := range due {
		err := d.u.d.Settle(o)
		if bySettled {
			continue
		}
		// The outcome that was applied and nothing of what came with it: a
		// rejected with an error in it is how a settling that failed is
		// told, and azure-servicebus 7.15.0 compares the two.
		answer := Described{uint64(codeReleased), []any{}}
		if code, ok := Int(state.Descriptor); ok {
			answer.Descriptor = uint64(code)
		}
		if err != nil {
			answer = Described{uint64(codeRejected), []any{err.encode()}}
		}
		_ = c.write(s.ch, codeDisposition, []any{false, d.id, d.id, true, answer}, nil)
	}
}

func outcomeOf(state Described) Outcome {
	code, _ := Int(state.Descriptor)
	list, _ := state.Value.([]any)
	switch code {
	case codeAccepted:
		return Outcome{Kind: Accepted}
	case codeRejected:
		d, _ := field(list, 0).(Described)
		e, _ := d.Value.([]any)
		info, _ := field(e, 2).(Map)
		return Outcome{Kind: Rejected, Condition: Text(field(e, 0)), Description: Text(field(e, 1)), Info: info}
	case codeModified:
		o := Outcome{Kind: Modified}
		o.UndeliverableHere, _ = field(list, 1).(bool)
		o.Annotations, _ = field(list, 2).(Map)
		return o
	}
	return Outcome{Kind: Released}
}

// replies is the source of a service's answers.
type replies struct {
	mu   sync.Mutex
	list [][]byte
	n    uint64
	wake chan struct{}
}

func (r *replies) add(b []byte) {
	r.mu.Lock()
	r.list = append(r.list, b)
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *replies) Next(ctx context.Context, wait bool) (*Delivery, *Error) {
	for {
		r.mu.Lock()
		if len(r.list) > 0 {
			b := r.list[0]
			r.list = r.list[1:]
			r.n++
			tag := binary.BigEndian.AppendUint64(nil, r.n)
			r.mu.Unlock()
			return &Delivery{Tag: tag, Payload: b, Release: func() {
				r.mu.Lock()
				r.list = append([][]byte{b}, r.list...)
				r.mu.Unlock()
			}}, nil
		}
		r.mu.Unlock()
		if !wait {
			return nil, nil
		}
		select {
		case <-r.wake:
		case <-ctx.Done():
			return nil, nil
		}
	}
}

func (r *replies) Close() {}
