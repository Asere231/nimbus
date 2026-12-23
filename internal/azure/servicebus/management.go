package servicebus

import (
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
)

// Rights a management operation needs.
type Rights struct{ Send, Listen bool }

func reply(status int, description string) *amqp.Message {
	return &amqp.Message{AppProps: amqp.Map{{Key: "statusCode", Value: int32(status)}, {Key: "statusDescription", Value: description}}, Body: amqp.ValueBody(nil)}
}

func replyValue(v amqp.Map) *amqp.Message {
	m := reply(200, "OK")
	m.Body = amqp.ValueBody(v)
	return m
}

func replyError(e *amqp.Error) *amqp.Message {
	status := 400
	switch e.Condition {
	case "amqp:not-found", "com.microsoft:message-not-found":
		status = 404
	case "com.microsoft:message-lock-lost", "com.microsoft:session-lock-lost":
		status = 410
	case "amqp:unauthorized-access":
		status = 401
	case "amqp:not-implemented":
		status = 501
	}
	m := reply(status, e.Description)
	m.AppProps = append(m.AppProps, amqp.Pair{Key: "errorCondition", Value: amqp.Symbol(e.Condition)})
	return m
}

func tokensOf(v any) []string {
	var out []string
	for _, x := range amqp.List(v) {
		if u, ok := x.(amqp.UUID); ok {
			out = append(out, u.String())
		}
	}
	return out
}

func numbers(v any) []int64 {
	var out []int64
	for _, x := range amqp.List(v) {
		if n, ok := amqp.Int(x); ok {
			out = append(out, n)
		}
	}
	return out
}

// Manage answers a request to an entity's $management node.
func (b *Broker) Manage(id string, have Rights, req *amqp.Message) *amqp.Message {
	body, _ := req.Value().(amqp.Map)
	op := amqp.Text(req.AppProps.Get("operation"))
	need := func(ok bool, right string) *amqp.Message {
		if ok {
			return nil
		}
		return replyError(fault("amqp:unauthorized-access", "Unauthorized access. '"+right+"' claim(s) are required to perform this operation."))
	}
	switch op {
	case "com.microsoft:schedule-message", "com.microsoft:cancel-scheduled-message":
		if no := need(have.Send, "Send"); no != nil {
			return no
		}
	default:
		if no := need(have.Listen, "Listen"); no != nil {
			return no
		}
	}
	set, ok := b.settings(id)
	if !ok {
		return replyError(notFound(id))
	}
	switch op {
	// Settling what was received, and keeping its lock, is not receiving.
	case "com.microsoft:peek-message", "com.microsoft:receive-by-sequence-number", "com.microsoft:get-message-sessions":
		if set.NoReceive != "" {
			return replyError(disabled(set.NoReceive))
		}
	}
	now := b.now()
	n := func(key string) int64 { v, _ := amqp.Int(body.Get(key)); return v }
	name := amqp.Text(body.Get("session-id"))
	by := amqp.Text(req.AppProps.Get("associated-link-name"))
	switch op {
	case "com.microsoft:renew-lock":
		return b.renew(id, tokensOf(body.Get("lock-tokens")), now)
	case "com.microsoft:peek-message":
		return b.peek(id, name, body.Get("session-id") != nil, n("from-sequence-number"), int(n("message-count")), now)
	case "com.microsoft:schedule-message":
		return schedule(req, func(list []*amqp.Message, now time.Time) ([]int64, *amqp.Error) { return b.Send(id, list, now) })
	case "com.microsoft:cancel-scheduled-message":
		return b.cancel(id, numbers(body.Get("sequence-numbers")), now)
	case "com.microsoft:receive-by-sequence-number":
		mode, _ := amqp.Int(body.Get("receiver-settle-mode"))
		return b.receiveDeferred(id, numbers(body.Get("sequence-numbers")), mode == 0, now)
	case "com.microsoft:update-disposition":
		var what action
		switch amqp.Text(body.Get("disposition-status")) {
		case "completed":
			what = complete
		case "abandoned":
			what = abandon
		case "defered": // as the service and every SDK spell it
			what = deferIt
		case "suspended":
			what = deadLetterIt
		default:
			return replyError(fault("com.microsoft:argument-error", "disposition-status is completed, abandoned, defered or suspended."))
		}
		props, _ := body.Get("properties-to-modify").(amqp.Map)
		for _, token := range tokensOf(body.Get("lock-tokens")) {
			if aerr := b.settle(id, token, what, amqp.Text(body.Get("deadletter-reason")), amqp.Text(body.Get("deadletter-description")), props); aerr != nil {
				return replyError(aerr)
			}
		}
		return reply(200, "OK")
	case "com.microsoft:renew-session-lock":
		return b.sessionOp(id, name, by, now, func(set Settings, q *queue, s *session) *amqp.Message {
			s.until = millis(now).Add(set.Lock)
			for _, m := range q.messages {
				if m.Group == name && m.Token != "" {
					m.Until = s.until
					q.put(m)
				}
			}
			return replyValue(amqp.Map{{Key: "expiration", Value: s.until}})
		})
	case "com.microsoft:set-session-state":
		return b.sessionOp(id, name, by, now, func(_ Settings, q *queue, s *session) *amqp.Message {
			s.State, _ = body.Get("session-state").([]byte)
			q.log.Add(change{Session: name, State: s.State})
			return reply(200, "OK")
		})
	case "com.microsoft:get-session-state":
		return b.sessionOp(id, name, by, now, func(_ Settings, _ *queue, s *session) *amqp.Message {
			var v any
			if len(s.State) > 0 {
				v = s.State
			}
			return replyValue(amqp.Map{{Key: "session-state", Value: v}})
		})
	case "com.microsoft:get-message-sessions":
		return b.listSessions(id, body, int(n("skip")), int(n("top")), now)
	}
	return replyError(fault("amqp:not-implemented", "Nimbus does not implement the management operation "+op+
		"; a subscription's rules are changed through Azure Resource Manager."))
}

func (b *Broker) with(id string, now time.Time, f func(set Settings, q *queue) *amqp.Message) *amqp.Message {
	set, _ := b.settings(id)
	b.mu.Lock()
	defer b.mu.Unlock()
	q := b.queueLocked(id)
	b.settleLocked(q, set, now)
	return f(set, q)
}

// sessionOp is for the receiver that holds a session. by is the link the
// request says it is for, which every SDK gives: one that has lost the session
// may not act for whoever has it now.
func (b *Broker) sessionOp(id, name, by string, now time.Time, f func(Settings, *queue, *session) *amqp.Message) *amqp.Message {
	return b.with(id, now, func(set Settings, q *queue) *amqp.Message {
		s := q.session(name)
		if s.owner == nil || by != "" && by != s.owner.link {
			return replyError(errSessionLost)
		}
		return f(set, q, s)
	})
}

func (b *Broker) renew(id string, tokens []string, now time.Time) *amqp.Message {
	return b.with(id, now, func(set Settings, q *queue) *amqp.Message {
		out := amqp.Array{}
		until := millis(now).Add(set.Lock)
		for _, t := range tokens {
			m := q.locked(t)
			if m == nil {
				return replyError(errLockLost)
			}
			m.Until = until
			q.put(m)
			out = append(out, until)
		}
		return replyValue(amqp.Map{{Key: "expirations", Value: out}})
	})
}

func (b *Broker) peek(id, group string, inGroup bool, from int64, max int, now time.Time) *amqp.Message {
	return b.with(id, now, func(_ Settings, q *queue) *amqp.Message {
		list := []any{}
		for _, m := range q.messages {
			if m.Seq < from || inGroup && m.Group != group {
				continue
			}
			if len(list) == max {
				break
			}
			shown := *m
			shown.Token = "" // a peek gives no lock, nor shows one
			list = append(list, amqp.Map{{Key: "message", Value: wire(&shown)}})
		}
		if len(list) == 0 {
			return reply(204, "No content")
		}
		return replyValue(amqp.Map{{Key: "messages", Value: list}})
	})
}

func (b *Broker) cancel(id string, seqs []int64, now time.Time) *amqp.Message {
	return b.with(id, now, func(_ Settings, q *queue) *amqp.Message {
		var due []*message
		for _, seq := range seqs {
			i := q.index(seq)
			if i < 0 || q.messages[i].State != scheduled {
				return replyError(fault("com.microsoft:message-not-found", "Failed to locate the scheduled message "+itoa(int(seq))+"."))
			}
			due = append(due, q.messages[i])
		}
		for _, m := range due {
			q.remove(m)
		}
		return reply(200, "OK")
	})
}

func (b *Broker) receiveDeferred(id string, seqs []int64, destroy bool, now time.Time) *amqp.Message {
	return b.with(id, now, func(set Settings, q *queue) *amqp.Message {
		var due []*message
		for _, seq := range seqs {
			i := q.index(seq)
			if i < 0 || q.messages[i].State != deferred || q.messages[i].Token != "" {
				return replyError(fault("com.microsoft:message-not-found", "Failed to lock one or more specified messages: "+itoa(int(seq))+" is not deferred here."))
			}
			due = append(due, q.messages[i])
		}
		list := []any{}
		for _, m := range due {
			if !m.Expires.IsZero() && !m.Expires.After(now) {
				b.expire(q, set, m, now)
				continue
			}
			one := amqp.Map{}
			if !destroy {
				m.Token, m.Until = newToken(), millis(now).Add(set.Lock)
				q.put(m)
				one = append(one, amqp.Pair{Key: "lock-token", Value: parseToken(m.Token)})
			}
			list = append(list, append(one, amqp.Pair{Key: "message", Value: wire(m)}))
			if destroy {
				q.remove(m)
			}
		}
		return replyValue(amqp.Map{{Key: "messages", Value: list}})
	})
}

func (b *Broker) listSessions(id string, body amqp.Map, skip, top int, now time.Time) *amqp.Message {
	since, _ := body.Get("last-updated-time").(time.Time)
	return b.with(id, now, func(_ Settings, q *queue) *amqp.Message {
		names, had := amqp.Array{}, map[string]bool{}
		at := 0
		for _, m := range q.messages {
			// The far future is how a client asks for every session with
			// messages, whenever they came.
			if had[m.Group] || m.Group == "" || since.Year() < 9999 && !m.Enqueued.After(since) {
				continue
			}
			had[m.Group] = true
			if at++; at > skip && len(names) < top {
				names = append(names, m.Group)
			}
		}
		if len(names) == 0 {
			return reply(204, "No content")
		}
		return replyValue(amqp.Map{{Key: "skip", Value: int32(skip + len(names))}, {Key: "sessions-ids", Value: names}})
	})
}

// ManageTopic answers a topic's management node, which only schedules.
func (b *Broker) ManageTopic(have Rights, req *amqp.Message, send func([]*amqp.Message, time.Time) ([]int64, *amqp.Error)) *amqp.Message {
	op := amqp.Text(req.AppProps.Get("operation"))
	if op != "com.microsoft:schedule-message" {
		return replyError(fault("amqp:not-implemented", "Nimbus does not implement "+op+" on a topic: a scheduled message is held in each subscription."))
	}
	if !have.Send {
		return replyError(fault("amqp:unauthorized-access", "Unauthorized access. 'Send' claim(s) are required to perform this operation."))
	}
	return schedule(req, send)
}

func schedule(req *amqp.Message, send func([]*amqp.Message, time.Time) ([]int64, *amqp.Error)) *amqp.Message {
	body, _ := req.Value().(amqp.Map)
	var list []*amqp.Message
	for _, raw := range amqp.List(body.Get("messages")) {
		one, _ := raw.(amqp.Map)
		enc, _ := one.Get("message").([]byte)
		m, err := amqp.ParseMessage(enc)
		if err != nil {
			return replyError(fault("com.microsoft:argument-error", err.Error()))
		}
		list = append(list, m)
	}
	seqs, aerr := send(list, time.Now())
	if aerr != nil {
		return replyError(aerr)
	}
	out := amqp.Array{}
	for _, s := range seqs {
		out = append(out, s)
	}
	return replyValue(amqp.Map{{Key: "sequence-numbers", Value: out}})
}
