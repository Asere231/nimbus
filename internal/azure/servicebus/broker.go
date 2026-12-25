// Package servicebus holds the messages of Azure Service Bus queues and topic
// subscriptions, and hands them out over AMQP. What an entity is, who may use
// it and which subscriptions a topic has is the azure package's business.
//
// From Microsoft's "Message transfers, locks, and settlement", "Dead-letter
// queues", "Message sessions", "Duplicate detection", "Message deferral" and
// "AMQP 1.0 request/response operations", and from azure-servicebus 7.15.0
// (read 2026-12-23).
//
// A message is ACTIVE, SCHEDULED until its time, or DEFERRED: received and set
// aside, to be fetched by its sequence number only. An active or deferred
// message may be locked. Every time is an instant and not a timer, so a lock
// held when a --persist Nimbus stopped is still held by the same token, until
// the same moment.
package servicebus

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/journal"
)

// DeadLetter is the suffix of a queue's dead-letter queue.
const DeadLetter = "/$DeadLetterQueue"

// Settings are a queue's or a subscription's, read at each operation so that
// an update counts from the next one.
type Settings struct {
	Lock              time.Duration
	MaxDelivery       int
	TTL               time.Duration // 0: a message lives for ever
	DeadLetterExpired bool
	Sessions          bool
	DuplicateWindow   time.Duration // 0: duplicates are not looked for
	MaxBytes          int64
	// NoSend and NoReceive say why the entity takes or gives nothing now,
	// "" when it does.
	NoSend, NoReceive string
}

const (
	active    = 0
	deferred  = 1
	scheduled = 2
)

type message struct {
	Seq      int64     `json:"seq"`
	State    int       `json:"state,omitempty"`
	Enqueued time.Time `json:"enqueued"`
	Due      time.Time `json:"due,omitempty"`     // of a scheduled one
	Expires  time.Time `json:"expires,omitempty"` // zero: never
	Count    int       `json:"count,omitempty"`
	// Token is the lock, empty when nobody holds one.
	Token  string    `json:"token,omitempty"`
	Until  time.Time `json:"until,omitempty"`
	ID     string    `json:"id,omitempty"`
	Group  string    `json:"session,omitempty"`
	Source string    `json:"source,omitempty"` // of a dead letter
	Raw    []byte    `json:"raw"`
}

type session struct {
	State []byte `json:"state,omitempty"`
	// owner is the link that holds it. Never saved: a link does not outlive
	// its connection, nor a connection its Nimbus.
	owner *Receiver
	until time.Time
}

type queue struct {
	id       string
	next     int64
	bytes    int64
	messages []*message // by sequence number
	sessions map[string]*session
	seen     map[string]time.Time
	wake     chan struct{}
	log      *journal.File
}

// change is one line of a queue's journal.
type change struct {
	Queue   string    `json:"queue,omitempty"` // the first line, for a reader
	Next    int64     `json:"next,omitempty"`
	Put     *message  `json:"put,omitempty"`
	Gone    int64     `json:"gone,omitempty"`
	Session string    `json:"session,omitempty"`
	State   []byte    `json:"state,omitempty"`
	Seen    string    `json:"seen,omitempty"`
	At      time.Time `json:"at,omitempty"`
}

// Broker is every queue there is.
type Broker struct {
	mu  sync.Mutex
	m   map[string]*queue
	dir string
	// Settings answers an entity's, false when it does not exist.
	Settings func(id string) (Settings, bool)
	now      func() time.Time // the clock, which a test may set
}

// New reads the queues kept under dir; "" keeps them in memory only.
func New(dir string, settings func(id string) (Settings, bool)) *Broker {
	b := &Broker{m: map[string]*queue{}, dir: dir, Settings: settings, now: time.Now}
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	for _, f := range files {
		if dir == "" {
			break
		}
		q := newQueue("")
		q.log = journal.Open(f, q.load)
		if q.id != "" {
			b.m[strings.ToLower(q.id)] = q
		}
	}
	return b
}

func newQueue(id string) *queue {
	return &queue{id: id, next: 1, sessions: map[string]*session{}, seen: map[string]time.Time{}, wake: make(chan struct{})}
}

func (b *Broker) queueLocked(id string) *queue {
	k := strings.ToLower(id)
	if q := b.m[k]; q != nil {
		return q
	}
	q := newQueue(id)
	if b.dir != "" {
		sum := sha256.Sum256([]byte(k))
		q.log = journal.Open(filepath.Join(b.dir, hex.EncodeToString(sum[:16])+".log"), q.load)
		if q.next == 1 && len(q.seen) == 0 {
			q.log.Add(change{Queue: id})
		}
	}
	b.m[k] = q
	return q
}

func (q *queue) load(line []byte) {
	var c change
	if json.Unmarshal(line, &c) != nil {
		return
	}
	if c.Queue != "" {
		q.id = c.Queue
	}
	if c.Next > q.next {
		q.next = c.Next
	}
	switch {
	case c.Put != nil:
		if i := q.index(c.Put.Seq); i >= 0 {
			q.messages[i] = c.Put
		} else {
			q.messages = append(q.messages, c.Put)
			sort.Slice(q.messages, func(i, j int) bool { return q.messages[i].Seq < q.messages[j].Seq })
			q.bytes += int64(len(c.Put.Raw))
		}
		if c.Put.Seq >= q.next {
			q.next = c.Put.Seq + 1
		}
	case c.Gone > 0:
		q.drop(c.Gone)
	case c.Session != "":
		q.session(c.Session).State = c.State
	case c.Seen != "":
		q.seen[c.Seen] = c.At
	}
}

func (q *queue) index(seq int64) int {
	// The messages are kept in this order.
	i := sort.Search(len(q.messages), func(i int) bool { return q.messages[i].Seq >= seq })
	if i < len(q.messages) && q.messages[i].Seq == seq {
		return i
	}
	return -1
}

func (q *queue) drop(seq int64) {
	if i := q.index(seq); i >= 0 {
		q.bytes -= int64(len(q.messages[i].Raw))
		q.messages = append(q.messages[:i], q.messages[i+1:]...)
	}
}

func (q *queue) session(id string) *session {
	s := q.sessions[id]
	if s == nil {
		s = &session{}
		q.sessions[id] = s
	}
	return s
}

func (q *queue) put(m *message) { q.log.Add(change{Put: m}) }

func (q *queue) remove(m *message) {
	q.drop(m.Seq)
	q.log.Add(change{Gone: m.Seq})
	if q.log.Stale(len(q.messages) + len(q.seen)) {
		lines := []any{change{Queue: q.id, Next: q.next}}
		for _, m := range q.messages {
			lines = append(lines, change{Put: m})
		}
		for id, s := range q.sessions {
			if len(s.State) > 0 {
				lines = append(lines, change{Session: id, State: s.State})
			}
		}
		for id, at := range q.seen {
			lines = append(lines, change{Seen: id, At: at})
		}
		q.log.Rewrite(lines...)
	}
}

func (q *queue) changed() {
	close(q.wake)
	q.wake = make(chan struct{})
}

func newToken() string {
	var u amqp.UUID
	_, _ = rand.Read(u[:])
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	return u.String()
}

func parseToken(s string) (u amqp.UUID) {
	b, _ := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	copy(u[:], b)
	return u
}

// tagOf is a lock token as a delivery tag: a .NET Guid's bytes, whose first
// three fields are little-endian.
func tagOf(token string) []byte {
	u := parseToken(token)
	return []byte{u[3], u[2], u[1], u[0], u[5], u[4], u[7], u[6], u[8], u[9], u[10], u[11], u[12], u[13], u[14], u[15]}
}

// millis is an instant as the service keeps one, so that what a client is told
// and what is compared are the same.
func millis(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

func text(v any) string {
	switch x := v.(type) {
	case amqp.UUID:
		return x.String()
	case string:
		return x
	}
	return ""
}

func fault(condition, description string) *amqp.Error {
	return &amqp.Error{Condition: condition, Description: description}
}

func notFound(id string) *amqp.Error {
	return fault("amqp:not-found", "The messaging entity "+id+" could not be found.")
}

func (b *Broker) settings(id string) (Settings, bool) {
	base, dead := strings.CutSuffix(strings.ToLower(id), strings.ToLower(DeadLetter))
	s, ok := b.Settings(base)
	if dead {
		// A dead letter stays until somebody takes it.
		s = Settings{Lock: s.Lock, MaxDelivery: 1 << 30, NoReceive: s.NoReceive}
	}
	return s, ok
}

func header(m *amqp.Message, i int) any {
	if i < len(m.Header) {
		return m.Header[i]
	}
	return nil
}

// settleLocked does what time has done to a queue: scheduled messages come
// due, locks run out and messages expire. It answers the next such instant.
func (b *Broker) settleLocked(q *queue, set Settings, now time.Time) time.Time {
	var next time.Time
	soon := func(t time.Time) {
		if !t.IsZero() && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	for _, m := range append([]*message(nil), q.messages...) {
		if m.State == scheduled {
			if m.Due.After(now) {
				soon(m.Due)
				continue
			}
			m.State, m.Enqueued = active, m.Due
			q.put(m)
		}
		if m.Token != "" {
			if m.Until.After(now) {
				soon(m.Until)
				continue // a locked message does not expire
			}
			b.unlock(q, set, m, now)
			if q.index(m.Seq) < 0 {
				continue
			}
		}
		// A deferred message expires only when it is asked for.
		if m.State == active && !m.Expires.IsZero() {
			if m.Expires.After(now) {
				soon(m.Expires)
			} else {
				b.expire(q, set, m, now)
			}
		}
	}
	for _, s := range q.sessions {
		if s.owner != nil && !s.until.After(now) {
			b.leaveSession(q, set, s, now)
		} else if s.owner != nil {
			soon(s.until)
		}
	}
	return next
}

// unlock makes a message available again after a delivery that came to nothing.
func (b *Broker) unlock(q *queue, set Settings, m *message, now time.Time) {
	m.Token, m.Until = "", time.Time{}
	m.Count++
	if m.State == active && m.Count >= set.MaxDelivery {
		b.deadLetter(q, m, "MaxDeliveryCountExceeded", "Message could not be consumed after "+itoa(set.MaxDelivery)+" delivery attempts.", nil, now)
		return
	}
	q.put(m)
}

func (b *Broker) expire(q *queue, set Settings, m *message, now time.Time) {
	if set.DeadLetterExpired {
		b.deadLetter(q, m, "TTLExpiredException", "The message expired and was dead lettered.", nil, now)
		return
	}
	q.remove(m)
}

// deadLetter moves a message to the queue's dead-letter queue.
func (b *Broker) deadLetter(q *queue, m *message, reason, description string, props amqp.Map, now time.Time) {
	msg, err := amqp.ParseMessage(m.Raw)
	if err == nil {
		for _, p := range props {
			msg.AppProps = msg.AppProps.Set(amqp.Text(p.Key), p.Value)
		}
		if reason != "" {
			msg.AppProps = msg.AppProps.Set("DeadLetterReason", reason)
		}
		if description != "" {
			msg.AppProps = msg.AppProps.Set("DeadLetterErrorDescription", description)
		}
		dead := b.queueLocked(q.id + DeadLetter)
		moved := &message{Seq: dead.next, Enqueued: m.Enqueued, Count: m.Count, ID: m.ID, Group: m.Group, Source: nameOf(q.id), Raw: msg.Bytes()}
		dead.next++
		dead.messages = append(dead.messages, moved)
		dead.bytes += int64(len(moved.Raw))
		dead.put(moved)
		dead.changed()
	}
	q.remove(m)
}

// nameOf is an entity's name as a client knows it: a queue, or a subscription
// with its topic.
func nameOf(id string) string {
	parts := strings.Split(id, "/")
	if n := len(parts); n >= 4 && strings.EqualFold(parts[n-2], "subscriptions") {
		return parts[n-3] + "/Subscriptions/" + parts[n-1]
	}
	return parts[len(parts)-1]
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// RemoveUnder forgets an entity's messages and those of everything under it.
func (b *Broker) RemoveUnder(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	low := strings.ToLower(id)
	for k, q := range b.m {
		if k == low || strings.HasPrefix(k, low+"/") {
			q.changed()
			q.log.Remove()
			delete(b.m, k)
		}
	}
}

// Close lets go of the files. What is in them stays.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, q := range b.m {
		q.log.Close()
	}
}

// Changed has whoever waits on an entity, or on its dead letters, read its
// settings again.
func (b *Broker) Changed(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	low := strings.ToLower(id)
	for _, k := range []string{low, low + strings.ToLower(DeadLetter)} {
		if q := b.m[k]; q != nil {
			q.changed()
		}
	}
}

// Counts is what ARM reports about a queue.
type Counts struct {
	Active, Scheduled, DeadLetter int
	// Held are the active ones that a receive would not find: locked by
	// somebody, or deferred, which only their number finds.
	Held  int
	Bytes int64
}

func (b *Broker) Counts(id string, now time.Time) Counts {
	set, _ := b.settings(id)
	b.mu.Lock()
	defer b.mu.Unlock()
	q := b.queueLocked(id)
	b.settleLocked(q, set, now)
	dead := b.queueLocked(id + DeadLetter)
	c := Counts{DeadLetter: len(dead.messages), Bytes: q.bytes + dead.bytes}
	for _, m := range q.messages {
		if m.State == scheduled {
			c.Scheduled++
		} else {
			c.Active++
			if m.Token != "" || m.State != 0 {
				c.Held++
			}
		}
	}
	return c
}
