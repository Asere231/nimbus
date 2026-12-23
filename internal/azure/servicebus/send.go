package servicebus

import (
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
)

// prepared is a message ready for one queue, and the one it was made of.
type prepared struct {
	*message
	from *amqp.Message
}

func disabled(why string) *amqp.Error { return fault("com.microsoft:entity-disabled", why) }

var errNoSession = fault("amqp:not-allowed", "The entity requires sessions, and a message for it needs a SessionId (group-id).")

// prepareLocked makes a queue's messages of what was sent, and refuses them
// when the queue has no room. Nothing is changed yet.
func (q *queue) prepareLocked(set Settings, list []*amqp.Message, now time.Time) ([]prepared, *amqp.Error) {
	var size int64
	var made []prepared
	for _, m := range list {
		if m.Property(amqp.PropMessageID) == nil {
			// A receiver must have one: @azure/service-bus 7.9 cannot settle
			// a message without.
			m.SetProperty(amqp.PropMessageID, strings.ReplaceAll(newToken(), "-", ""))
		}
		one := &message{Enqueued: now, ID: text(m.Property(amqp.PropMessageID)), Group: text(m.Property(amqp.PropGroupID))}
		ttl := set.TTL
		if ms, given := amqp.Int(header(m, 2)); given && (ttl == 0 || time.Duration(ms)*time.Millisecond < ttl) {
			ttl = time.Duration(ms) * time.Millisecond
		}
		if due, _ := m.MessageAnn.Get("x-opt-scheduled-enqueue-time").(time.Time); due.After(now) {
			one.State, one.Due = scheduled, due
		}
		if ttl > 0 {
			from := now
			if one.State == scheduled {
				from = one.Due
			}
			one.Expires = from.Add(ttl)
		}
		one.Raw = m.Bytes()
		size += int64(len(one.Raw))
		made = append(made, prepared{one, m})
	}
	if set.MaxBytes > 0 && q.bytes+size > set.MaxBytes {
		return nil, fault("amqp:resource-limit-exceeded", "The entity has reached its maximum size, maxSizeInMegabytes.")
	}
	return made, nil
}

// takeLocked adds messages to a queue, less the duplicates, and answers their
// sequence numbers, 0 for a duplicate.
func (q *queue) takeLocked(made []prepared, window time.Duration, now time.Time) []int64 {
	seqs := make([]int64, len(made))
	var lines []any
	for i, m := range made {
		if q.duplicate(m.ID, window, now, &lines) {
			continue // accepted and dropped, as documented
		}
		m.Seq = q.next
		q.next++
		q.bytes += int64(len(m.Raw))
		q.messages = append(q.messages, m.message)
		seqs[i] = m.Seq
		lines = append(lines, change{Put: m.message})
	}
	q.log.Add(lines...)
	q.changed()
	return seqs
}

// Send adds messages to a queue or a subscription and answers their sequence
// numbers, 0 for a duplicate.
func (b *Broker) Send(id string, list []*amqp.Message, now time.Time) ([]int64, *amqp.Error) {
	set, ok := b.settings(id)
	if !ok {
		return nil, notFound(id)
	}
	if set.NoSend != "" {
		return nil, disabled(set.NoSend)
	}
	for _, m := range list {
		if set.Sessions && text(m.Property(amqp.PropGroupID)) == "" {
			return nil, errNoSession
		}
	}
	now = millis(now)
	b.mu.Lock()
	defer b.mu.Unlock()
	q := b.queueLocked(id)
	made, aerr := q.prepareLocked(set, list, now)
	if aerr != nil {
		return nil, aerr
	}
	return q.takeLocked(made, set.DuplicateWindow, now), nil
}

// Copy is what one subscription is to have of the messages sent to its topic.
type Copy struct {
	ID       string
	Messages []*amqp.Message
	// Left is how many Publish left out: the subscription requires sessions
	// and they have none.
	Left int
}

// Publish gives every subscription its copies, or none of them any: with one
// that has no room, the whole send is refused and can be made again. window is
// the topic's duplicate detection, 0 for none.
func (b *Broker) Publish(topic string, window time.Duration, list []*amqp.Message, copies []Copy, now time.Time) *amqp.Error {
	now = millis(now)
	var sets []Settings
	for i := range copies {
		c := &copies[i]
		set, ok := b.settings(c.ID)
		if !ok || set.NoSend != "" { // deleted or closed since it was looked up
			c.Messages = nil
		}
		if set.Sessions {
			var in []*amqp.Message
			for _, m := range c.Messages {
				if text(m.Property(amqp.PropGroupID)) != "" {
					in = append(in, m)
				}
			}
			c.Left, c.Messages = len(c.Messages)-len(in), in
		}
		sets = append(sets, set)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	made := make([][]prepared, len(copies))
	for i, c := range copies {
		if len(c.Messages) == 0 {
			continue
		}
		var aerr *amqp.Error
		if made[i], aerr = b.queueLocked(c.ID).prepareLocked(sets[i], c.Messages, now); aerr != nil {
			return aerr
		}
	}
	seen := map[*amqp.Message]bool{}
	if window > 0 {
		q := b.queueLocked(topic)
		var lines []any
		for _, m := range list {
			seen[m] = q.duplicate(text(m.Property(amqp.PropMessageID)), window, now, &lines)
		}
		q.log.Add(lines...)
	}
	for i, c := range copies {
		var fresh []prepared
		for _, m := range made[i] {
			if !seen[m.from] {
				fresh = append(fresh, m)
			}
		}
		if len(fresh) > 0 {
			b.queueLocked(c.ID).takeLocked(fresh, 0, now)
		}
	}
	return nil
}

// duplicate notes a message id and says whether it was seen within a window.
func (q *queue) duplicate(id string, window time.Duration, now time.Time, lines *[]any) bool {
	for old, at := range q.seen {
		if !at.Add(window).After(now) {
			delete(q.seen, old)
		}
	}
	if window <= 0 || id == "" {
		return false
	}
	if _, dup := q.seen[id]; dup {
		return true
	}
	q.seen[id] = now
	*lines = append(*lines, change{Seen: id, At: now})
	return false
}
