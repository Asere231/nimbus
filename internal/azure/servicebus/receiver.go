package servicebus

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
)

// Receiver is one client's link that takes messages. It is an amqp.Source.
type Receiver struct {
	b       *Broker
	id      string
	link    string // the name of its link, which a client gives to say who it is
	session string // of an entity that requires them
	inOrder bool   // it holds a session
	destroy bool   // receive and delete: no lock, no settling
}

// Receive opens a receiver on an entity that does not require sessions.
func (b *Broker) Receive(id string, destroy bool) (*Receiver, *amqp.Error) {
	set, ok := b.settings(id)
	if !ok {
		return nil, notFound(id)
	}
	if set.Sessions {
		return nil, fault("amqp:not-allowed", "It is not possible for an entity that requires sessions to create a non-sessionful message receiver.")
	}
	return &Receiver{b: b, id: id, destroy: destroy}, nil
}

// AcceptSession locks a session, the one named or, with "" and any, the next
// that has a message and no owner, waiting for one until ctx is done.
func (b *Broker) AcceptSession(ctx context.Context, id, link, name string, any, destroy bool) (*Receiver, *amqp.Error) {
	for {
		set, ok := b.settings(id)
		if !ok {
			return nil, notFound(id)
		}
		if set.NoReceive != "" {
			return nil, disabled(set.NoReceive)
		}
		if !set.Sessions {
			return nil, fault("amqp:not-allowed", "A sessionful message receiver cannot be created on an entity that does not require sessions.")
		}
		now := b.now()
		b.mu.Lock()
		q := b.queueLocked(id)
		next := b.settleLocked(q, set, now)
		found := !any
		if any {
			for _, m := range q.messages {
				if m.State == active && q.session(m.Group).owner == nil {
					name, found = m.Group, true
					break
				}
			}
		}
		if found {
			s := q.session(name)
			if s.owner != nil {
				b.mu.Unlock()
				return nil, fault("com.microsoft:session-cannot-be-locked", "The requested session '"+name+"' cannot be accepted. It may be locked by another receiver.")
			}
			r := &Receiver{b: b, id: id, link: link, session: name, inOrder: true, destroy: destroy}
			s.owner, s.until = r, millis(now).Add(set.Lock)
			b.mu.Unlock()
			return r, nil
		}
		wake := q.wake
		b.mu.Unlock()
		if !pause(ctx, wake, next, now) {
			return nil, fault("com.microsoft:timeout", "The operation did not complete within the allotted time: no session with a message is free.")
		}
	}
}

// Session is the session held and until when.
func (r *Receiver) Session() (string, time.Time) {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	return r.session, r.b.queueLocked(r.id).session(r.session).until
}

// pause waits for a change, for the instant next, or for ctx; false for ctx.
func pause(ctx context.Context, wake <-chan struct{}, next, now time.Time) bool {
	var due <-chan time.Time
	if !next.IsZero() {
		t := time.NewTimer(next.Sub(now) + time.Millisecond)
		defer t.Stop()
		due = t.C
	}
	select {
	case <-wake:
	case <-due:
	case <-ctx.Done():
		return false
	}
	return true
}

func (r *Receiver) Next(ctx context.Context, wait bool) (*amqp.Delivery, *amqp.Error) {
	for {
		set, ok := r.b.settings(r.id)
		if !ok {
			return nil, notFound(r.id)
		}
		if set.NoReceive != "" {
			return nil, disabled(set.NoReceive)
		}
		now := r.b.now()
		r.b.mu.Lock()
		q := r.b.queueLocked(r.id)
		next := r.b.settleLocked(q, set, now)
		if r.inOrder && q.session(r.session).owner != r {
			r.b.mu.Unlock()
			return nil, errSessionLost
		}
		var got *message
		for _, m := range q.messages {
			if m.State != active || r.inOrder && m.Group != r.session {
				continue
			}
			if m.Token == "" {
				got = m
				break
			}
		}
		if got != nil {
			d := r.deliver(q, set, got, millis(now))
			r.b.mu.Unlock()
			return d, nil
		}
		wake := q.wake
		r.b.mu.Unlock()
		if !wait || !pause(ctx, wake, next, now) {
			return nil, nil
		}
	}
}

var errSessionLost = fault("com.microsoft:session-lock-lost", "The session lock has expired on the MessageSession. Accept a new MessageSession.")

func (r *Receiver) deliver(q *queue, set Settings, m *message, now time.Time) *amqp.Delivery {
	if r.destroy {
		d := &amqp.Delivery{Tag: tagOf(newToken()), Payload: wire(m), Release: func() {
			r.b.mu.Lock()
			defer r.b.mu.Unlock()
			q.messages = append(q.messages, m)
			sort.Slice(q.messages, func(i, j int) bool { return q.messages[i].Seq < q.messages[j].Seq })
			q.bytes += int64(len(m.Raw))
			q.put(m)
			q.changed()
		}}
		q.remove(m)
		return d
	}
	m.Token, m.Until = newToken(), now.Add(set.Lock)
	if r.inOrder { // the session's lock is the message's
		m.Until = q.session(r.session).until
	}
	q.put(m)
	token := m.Token
	return &amqp.Delivery{Tag: tagOf(token), Payload: wire(m),
		Settle: func(o amqp.Outcome) *amqp.Error { return r.b.settleDelivery(r.id, token, o) },
		Release: func() {
			r.b.mu.Lock()
			defer r.b.mu.Unlock()
			if m.Token == token {
				m.Token, m.Until = "", time.Time{}
				q.put(m)
				q.changed()
			}
		}}
}

// wire is a message as a client receives it.
func wire(m *message) []byte {
	msg, err := amqp.ParseMessage(m.Raw)
	if err != nil {
		return m.Raw
	}
	for len(msg.Header) < 5 {
		msg.Header = append(msg.Header, nil)
	}
	msg.Header[4] = uint32(m.Count)
	set := func(k string, v any) { msg.MessageAnn = msg.MessageAnn.Set(amqp.Symbol(k), v) }
	set("x-opt-sequence-number", m.Seq)
	set("x-opt-enqueued-time", m.Enqueued)
	set("x-opt-message-state", int32(m.State))
	if m.Token != "" {
		set("x-opt-locked-until", m.Until)
	}
	if m.Source != "" {
		set("x-opt-deadletter-source", m.Source)
	}
	if !m.Expires.IsZero() {
		for len(msg.Properties) <= amqp.PropAbsoluteExpiry {
			msg.Properties = append(msg.Properties, nil)
		}
		msg.Properties[amqp.PropAbsoluteExpiry] = m.Expires
	}
	return msg.Bytes()
}

// Close ends the link. A session goes back, with what it had locked; a lock on
// a message of an entity without sessions lasts until it runs out.
func (r *Receiver) Close() {
	if !r.inOrder {
		return
	}
	set, _ := r.b.settings(r.id)
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	q := r.b.queueLocked(r.id)
	if s := q.session(r.session); s.owner == r {
		r.b.leaveSession(q, set, s, r.b.now())
	}
}

func (b *Broker) leaveSession(q *queue, set Settings, s *session, now time.Time) {
	name := s.owner.session
	s.owner = nil
	for _, m := range append([]*message(nil), q.messages...) {
		if m.Group == name && m.Token != "" {
			b.unlock(q, set, m, now)
		}
	}
	q.changed()
}

// Actions are what a client may do with a message it has locked.
type action int

const (
	complete action = iota
	abandon
	deferIt
	deadLetterIt
	release
)

func (b *Broker) settleDelivery(id, token string, o amqp.Outcome) *amqp.Error {
	switch o.Kind {
	case amqp.Accepted:
		return b.settle(id, token, complete, "", "", nil)
	case amqp.Rejected:
		reason, description := amqp.Text(o.Info.Get("DeadLetterReason")), amqp.Text(o.Info.Get("DeadLetterErrorDescription"))
		if reason == "" && description == "" && o.Condition != "com.microsoft:dead-letter" {
			reason, description = o.Condition, o.Description
		}
		return b.settle(id, token, deadLetterIt, reason, description, o.Info.Without("DeadLetterReason").Without("DeadLetterErrorDescription"))
	case amqp.Modified:
		if o.UndeliverableHere {
			return b.settle(id, token, deferIt, "", "", o.Annotations)
		}
		return b.settle(id, token, abandon, "", "", o.Annotations)
	}
	return b.settle(id, token, release, "", "", nil)
}

var errLockLost = fault("com.microsoft:message-lock-lost",
	"The lock supplied is invalid. Either the lock expired, or the message has already been removed from the queue.")

func (b *Broker) settle(id, token string, what action, reason, description string, props amqp.Map) *amqp.Error {
	set, ok := b.settings(id)
	if !ok {
		return notFound(id)
	}
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	q := b.queueLocked(id)
	b.settleLocked(q, set, now)
	m := q.locked(token)
	if m == nil {
		return errLockLost
	}
	if what == complete {
		q.remove(m)
		return nil
	}
	if what == deadLetterIt && !strings.HasSuffix(id, DeadLetter) {
		b.deadLetter(q, m, reason, description, props, now)
		return nil
	}
	if len(props) > 0 {
		if msg, err := amqp.ParseMessage(m.Raw); err == nil {
			for _, p := range props {
				msg.AppProps = msg.AppProps.Set(amqp.Text(p.Key), p.Value)
			}
			q.bytes -= int64(len(m.Raw))
			m.Raw = msg.Bytes()
			q.bytes += int64(len(m.Raw))
		}
	}
	switch what {
	case deferIt:
		m.State, m.Token, m.Until = deferred, "", time.Time{}
		q.put(m)
	case release:
		m.Token, m.Until = "", time.Time{}
		q.put(m)
	default:
		b.unlock(q, set, m, now)
	}
	q.changed()
	return nil
}

func (q *queue) locked(token string) *message {
	for _, m := range q.messages {
		if token != "" && m.Token == token {
			return m
		}
	}
	return nil
}
