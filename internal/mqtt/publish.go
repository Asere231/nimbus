package mqtt

import (
	"math/rand/v2"
	"sort"
)

// Publish gives a message to everybody who subscribed to it. from is the
// session it came from, "" for none.
func (b *Broker) Publish(m *Message, from string) *Fault {
	b.mu.Lock()
	if m.Retain {
		if len(m.Payload) > maxRetained {
			b.mu.Unlock()
			return fault(QuotaExceeded, "a retained message has at most %d bytes", maxRetained)
		}
		if len(m.Payload) == 0 {
			if b.retained[m.Topic] != nil {
				delete(b.retained, m.Topic)
				b.save(change{Unretain: m.Topic})
			}
		} else {
			if b.retained[m.Topic] == nil && len(b.retained) >= retainedMessages {
				b.mu.Unlock()
				return fault(QuotaExceeded, "the namespace has %d retained messages, the most it may have", retainedMessages)
			}
			b.retained[m.Topic] = m
			b.save(change{Retain: m})
		}
	}
	shared := map[string][]*session{}
	var full []*conn
	give := func(s *session, subs ...*subscription) {
		qos, retain := byte(0), false
		var ids []int
		for _, sub := range subs {
			qos = max(qos, min(m.QoS, sub.QoS))
			retain = retain || m.Retain && sub.AsWritten
			if sub.ID != 0 {
				ids = append(ids, sub.ID)
			}
		}
		if c := b.put(s, m, qos, retain, ids); c != nil {
			full = append(full, c)
		}
	}
	for _, s := range b.sessions {
		var own []*subscription
		for _, sub := range s.Subs {
			group, filter, _ := SplitShare(sub.Filter)
			switch {
			case !Matches(filter, m.Topic) || sub.NoLocal && s.ID == from:
			case group != "":
				shared[sub.Filter] = append(shared[sub.Filter], s)
			default:
				own = append(own, sub)
			}
		}
		if len(own) > 0 {
			give(s, own...)
		}
	}
	for filter, members := range shared {
		// One of the group, and of those that are connected when any is.
		sort.Slice(members, func(i, j int) bool {
			if on := members[i].conn != nil; on != (members[j].conn != nil) {
				return on
			}
			return members[i].ID < members[j].ID
		})
		n := 0
		for n < len(members) && members[n].conn != nil {
			n++
		}
		if n == 0 {
			n = len(members)
		}
		s := members[b.turns[filter]%n]
		b.turns[filter]++
		give(s, s.Subs[filter])
	}
	b.mu.Unlock()
	for _, c := range full {
		c.end(&Fault{Code: QuotaExceeded, Text: "too many messages wait for this client", Kind: "SessionOverflow"})
	}
	return nil
}

// Retained is what is kept on the topics a filter takes, by topic.
func (b *Broker) Retained(filter string) []*Message {
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []*Message
	for t, m := range b.retained {
		if m.gone(now) {
			delete(b.retained, t)
			b.save(change{Unretain: t})
		} else if Matches(filter, t) {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Topic < out[j].Topic })
	return out
}

// Recheck asks the policy again about everybody, after its rules changed.
func (b *Broker) Recheck() {
	type held struct {
		s    *session
		c    *conn
		who  Client
		subs []string
	}
	var all []held
	b.mu.Lock()
	for _, s := range b.sessions {
		h := held{s, s.conn, s.Owner, nil}
		for f := range s.Subs {
			h.subs = append(h.subs, f)
		}
		all = append(all, h)
	}
	b.mu.Unlock()
	for _, h := range all {
		if h.c != nil && !b.policy.Valid(h.who) {
			h.c.end(&Fault{Code: NotAuthorized, Text: "the client was disabled, deleted or changed", Kind: "ClientAuthenticationError"})
			continue
		}
		for _, f := range h.subs {
			_, filter, _ := SplitShare(f)
			if b.policy.MaySubscribe(h.who, filter) {
				continue
			}
			b.mu.Lock()
			delete(h.s.Subs, f)
			if h.s.kept() && b.sessions[h.s.ID] == h.s {
				b.save(change{Session: h.s})
			}
			b.mu.Unlock()
			if h.c != nil {
				h.c.end(&Fault{Code: NotAuthorized, Text: "the client may no longer subscribe to " + filter, Kind: "ClientAuthorizationError"})
				break
			}
		}
	}
}

func newClientID() string {
	const letters = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 22)
	for i := range b {
		b[i] = letters[rand.IntN(len(letters))]
	}
	return "auto-" + string(b)
}
