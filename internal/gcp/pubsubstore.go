package gcp

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Asere231/nimbus/internal/datadir"
)

// Where Pub/Sub's messages live: beside the resource store, not in it.
//
// A topic and a subscription are resources -- they are created, read,
// listed and destroyed by Terraform, and they belong in the graph. The
// messages on them are data, and a thousand of them must not become a
// thousand boxes in the visualizer. This is the same split AWS made for
// DynamoDB's items and S3's objects, and the reason is the same.
//
// They are bounded, and with --persist they SURVIVE a restart. This note
// used to say they did not, calling it "the harmless direction to diverge
// in" -- see pubsubdisk.go for why that was a hedge rather than a
// measurement: real Pub/Sub keeps an unacknowledged message for seven
// days, so an empty pull after a restart is indistinguishable from
// nothing ever having been published.

// maxQueued is how many messages a subscription holds before the oldest
// are dropped. Generous for a local apply, small enough that a runaway
// publisher cannot grow the process without bound.
const maxQueued = 10000

// defaultAckDeadline is Pub/Sub's own default, in seconds.
const defaultAckDeadline = 10

// message is one published message, in the shape a client reads it.
type message struct {
	ID          string            `json:"messageId"`
	Data        string            `json:"data,omitempty"` // base64, exactly as it arrived
	Attributes  map[string]string `json:"attributes,omitempty"`
	PublishTime string            `json:"publishTime"`
	OrderingKey string            `json:"orderingKey,omitempty"`
}

// queued is a message on one subscription, waiting, held or acknowledged.
type queued struct {
	msg message
	// ackID identifies this DELIVERY, not the message: the same message
	// delivered twice has two ack ids, which is what lets a client
	// acknowledge the attempt it actually received.
	ackID string
	// leaseUntil is when an unacknowledged delivery becomes available
	// again. Zero means nobody holds it.
	leaseUntil time.Time
	retryAt    time.Time // not before, after a delivery that failed
	deliveries int
	acked      bool // kept for a seek, or because an earlier one of its key may come again
}

// leasePolicy is what a subscription's settings say about its deliveries.
type leasePolicy struct {
	deadline    time.Duration
	ordered     bool
	minBackoff  time.Duration // both 0 is "as soon as possible"
	maxBackoff  time.Duration
	retention   time.Duration
	retainAcked bool
	exactlyOnce bool
}

type messageStore struct {
	mu sync.Mutex
	// bySub is keyed on a resource name: a subscription, a topic that keeps
	// what was published to it, or a snapshot.
	bySub map[string][]*queued
	seq   atomic.Uint64

	// dir is where backlogs are written, empty without --persist -- and
	// then nothing is written or read.
	dir string
	// writeMu is held over a whole flush, so that a file is not written back
	// while keepOnly removes it.
	writeMu sync.Mutex
	// dirty is the subscriptions whose backlog has changed since the last
	// flush, so a tick rewrites what moved rather than everything.
	dirty map[string]bool
}

func newMessageStore(dir string) *messageStore {
	m := &messageStore{
		bySub: map[string][]*queued{},
		dir:   dir,
		dirty: map[string]bool{},
	}
	// From the clock, as Pub/Sub's own ids are, so that a restart never uses
	// a number again: two messages with one ack id are acknowledged together.
	m.seq.Store(uint64(time.Now().UnixMicro()))
	return m
}

// nextID numbers messages and ack ids. Pub/Sub's own ids are opaque
// strings, so a counter is as valid as anything -- and it makes a log
// readable, which a random id does not.
func (m *messageStore) nextID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, m.seq.Add(1))
}

func (q *queued) published() time.Time {
	t, _ := time.Parse(time.RFC3339, q.msg.PublishTime)
	return t
}

// publish appends a message to one queue.
func (m *messageStore) publish(sub string, msg message) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := append(m.bySub[sub], &queued{msg: msg, ackID: m.nextID("ack")})
	if len(q) > maxQueued {
		q = q[len(q)-maxQueued:]
	}
	m.bySub[sub] = q
	m.dirty[sub] = true
}

// fail makes a delivery that was refused, or ran out of time, available
// again -- after the backoff of the subscription's retry policy. On an ordered
// subscription what followed it comes again too, "even acknowledged ones"
// (docs.cloud.google.com/pubsub/docs/ordering, read 2026-12-24).
func fail(list []*queued, i int, at time.Time, p leasePolicy) {
	q := list[i]
	q.leaseUntil = time.Time{}
	q.retryAt = at.Add(p.backoff(q.deliveries))
	if !p.ordered || q.msg.OrderingKey == "" {
		return
	}
	for _, after := range list[i+1:] {
		if after.msg.OrderingKey == q.msg.OrderingKey && (after.acked || !after.leaseUntil.IsZero()) {
			after.acked, after.leaseUntil, after.ackID = false, time.Time{}, ""
		}
	}
}

// backoff is the wait after the nth delivery failed.
func (p leasePolicy) backoff(deliveries int) time.Duration {
	wait := p.minBackoff
	for i := 1; i < deliveries && wait < p.maxBackoff; i++ {
		wait *= 2
	}
	return min(wait, p.maxBackoff)
}

// tidyLocked ends the leases that ran out and drops what need not be kept.
func (m *messageStore) tidyLocked(sub string, p leasePolicy, now time.Time) []*queued {
	list := m.bySub[sub]
	for i, q := range list {
		if !q.acked && !q.leaseUntil.IsZero() && !q.leaseUntil.After(now) {
			fail(list, i, q.leaseUntil, p)
		}
	}
	waiting := map[string]bool{} // keys with an earlier message to come
	kept := list[:0:0]
	for _, q := range list {
		if p.retention > 0 && !q.published().Add(p.retention).After(now) {
			continue
		}
		if q.acked && !p.retainAcked && !(p.ordered && waiting[q.msg.OrderingKey]) {
			continue
		}
		if !q.acked && q.msg.OrderingKey != "" {
			waiting[q.msg.OrderingKey] = true
		}
		kept = append(kept, q)
	}
	if len(kept) != len(list) {
		m.bySub[sub] = kept
		m.dirty[sub] = true
	}
	return kept
}

// tidy is tidyLocked for whoever does not hold the lock.
func (m *messageStore) tidy(sub string, p leasePolicy, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tidyLocked(sub, p, now)
}

// pull leases up to max available messages and returns them as they are now.
//
// On an ordered subscription a message waits while an earlier one of its key
// is held or is to be tried again. one gives out at most one message of a key,
// for a push, which cannot send two of them side by side.
func (m *messageStore) pull(sub string, max int, p leasePolicy, one bool) []queued {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var out []queued
	blocked := map[string]bool{}
	for _, q := range m.tidyLocked(sub, p, now) {
		if len(out) >= max {
			break
		}
		key := ""
		if p.ordered {
			key = q.msg.OrderingKey
		}
		if q.acked || key != "" && blocked[key] {
			continue
		}
		if q.leaseUntil.After(now) || q.retryAt.After(now) {
			blocked[key] = true
			continue
		}
		blocked[key] = one
		q.leaseUntil = now.Add(p.deadline)
		q.deliveries++
		// The delivery COUNT is persisted (the lease is not), so a pull
		// changes what is on disk. modifyAckDeadline deliberately does
		// not mark anything dirty: it only moves a lease, and a lease is
		// not written.
		m.dirty[sub] = true
		// A new ack id per delivery, as Pub/Sub does.
		q.ackID = m.nextID("ack")
		out = append(out, *q)
	}
	return out
}

// wakeAt is when the next held or failed message can be delivered, or zero.
func (m *messageStore) wakeAt(sub string) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	var next time.Time
	for _, q := range m.bySub[sub] {
		at := q.leaseUntil
		if q.retryAt.After(at) {
			at = q.retryAt
		}
		if !q.acked && !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return next
}

// ack acknowledges the deliveries a client names. An ack id it does not
// recognise is ignored: a late ack for a message that was already
// acknowledged is normal. With exactly-once delivery it is not, and stale says
// so.
func (m *messageStore) ack(sub string, ackIDs []string, p leasePolicy) (stale bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	held := heldBy(m.tidyLocked(sub, p, now))
	for _, id := range ackIDs {
		q := held[id]
		if q == nil || p.exactlyOnce && q.leaseUntil.IsZero() {
			stale = true
			continue
		}
		q.acked, q.leaseUntil, q.retryAt = true, time.Time{}, time.Time{}
		m.dirty[sub] = true
	}
	m.tidyLocked(sub, p, now)
	return stale
}

func heldBy(list []*queued) map[string]*queued {
	out := map[string]*queued{}
	for _, q := range list {
		if !q.acked && q.ackID != "" {
			out[q.ackID] = q
		}
	}
	return out
}

// modifyAckDeadline extends a lease, or with a deadline of zero gives it up,
// which is how a client says "I cannot handle this".
func (m *messageStore) modifyAckDeadline(sub string, ackIDs []string, seconds int, p leasePolicy) (stale bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	list := m.tidyLocked(sub, p, now)
	for _, id := range ackIDs {
		q := heldBy(list)[id]
		if q == nil || q.leaseUntil.IsZero() {
			stale = true
			continue
		}
		if seconds > 0 {
			q.leaseUntil = now.Add(time.Duration(seconds) * time.Second)
			continue
		}
		for i := range list {
			if list[i] == q {
				fail(list, i, now, p)
			}
		}
	}
	return stale
}

// unacked is every message of a queue that nobody has acknowledged.
func (m *messageStore) unacked(sub string, p leasePolicy) []message {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []message
	for _, q := range m.tidyLocked(sub, p, time.Now()) {
		if !q.acked {
			out = append(out, q.msg)
		}
	}
	return out
}

// set replaces a queue.
func (m *messageStore) set(name string, msgs []message) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := make([]*queued, 0, len(msgs))
	for _, msg := range msgs {
		q = append(q, &queued{msg: msg, ackID: m.nextID("ack")})
	}
	m.bySub[name] = q
	m.dirty[name] = true
}

// seek marks every message of a subscription acknowledged or not, as pending
// says, after adding the ones from elsewhere it no longer holds.
func (m *messageStore) seek(sub string, p leasePolicy, more []message, pending func(message) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := append([]*queued{}, m.bySub[sub]...)
	have := map[string]bool{}
	for _, q := range list {
		have[q.msg.ID] = true
	}
	for _, msg := range more {
		if !have[msg.ID] && pending(msg) {
			list = append(list, &queued{msg: msg})
		}
	}
	number := func(q *queued) uint64 {
		n, _ := strconv.ParseUint(q.msg.ID[strings.LastIndex(q.msg.ID, "-")+1:], 10, 64)
		return n
	}
	sort.SliceStable(list, func(i, j int) bool { return number(list[i]) < number(list[j]) })
	for _, q := range list {
		*q = queued{msg: q.msg, acked: !pending(q.msg)}
	}
	m.bySub[sub] = list
	m.dirty[sub] = true
	m.tidyLocked(sub, p, time.Now())
}

// drop forgets a subscription's queue, when the subscription is deleted.
//
// From disk as well as from memory, or a subscription created again under
// the same name would inherit the previous one's messages -- the rule a
// DynamoDB stream's records and a CloudWatch group's events already
// follow.
func (m *messageStore) drop(sub string) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.Lock()
	delete(m.bySub, sub)
	delete(m.dirty, sub)
	dir := m.dir
	m.mu.Unlock()
	if dir == "" {
		return
	}
	if name, ok := subFileName(sub); ok {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

// keepOnly forgets the messages of every subscription, topic and snapshot but
// these.
func (m *messageStore) keepOnly(names map[string]bool) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	files := map[string]bool{}
	for name := range names {
		if file, ok := subFileName(name); ok {
			files[file] = true
		}
	}
	m.mu.Lock()
	maps.DeleteFunc(m.bySub, func(name string, _ []*queued) bool { return !names[name] })
	maps.DeleteFunc(m.dirty, func(name string, _ bool) bool { return !names[name] })
	dir := m.dir
	m.mu.Unlock()
	datadir.KeepOnly(dir, files)
}

// depth is how many messages of a subscription are not acknowledged.
func (m *messageStore) depth(sub string) (n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, q := range m.bySub[sub] {
		if !q.acked {
			n++
		}
	}
	return n
}
