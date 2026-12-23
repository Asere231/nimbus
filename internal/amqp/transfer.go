package amqp

import (
	"context"
	"encoding/binary"
	"sync"
)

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
