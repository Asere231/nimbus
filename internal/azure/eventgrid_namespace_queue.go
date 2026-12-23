package azure

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// THE QUEUES BEHIND PULL DELIVERY: one per Queue event subscription.
//
// An event is in one of three states. AVAILABLE: a receive may take it.
// LOCKED: one was given it with a lock token, for receiveLockDurationInSeconds;
// an acknowledge removes it, a release makes it available again now or after
// a delay, a reject ends it, and a renewLock starts the lock's time again. A
// lock nobody settles runs out and the event is available again. ENDED:
// dead-lettered, or dropped when there is no dead-letter destination, because
// it was rejected, was received maxDeliveryCount times or outlived
// eventTimeToLive.
//
// Every time is an instant and not a timer, so a restart changes nothing: a
// lock held when a --persist Nimbus stopped is still held, by the same token,
// until the same moment. Each queue is one file named by a digest of its
// subscription's id, because an id is longer than a file name may be.

type egQueued struct {
	Seq       int64           `json:"seq"`
	Event     json.RawMessage `json:"event"`
	EventType string          `json:"eventType"`
	Published time.Time       `json:"published"`
	Count     int             `json:"deliveryCount"`
	// Available is when the event may be received: the past, or the end of
	// a release's delay.
	Available time.Time `json:"available"`
	// Token is the lock; empty when nobody holds one.
	Token       string    `json:"lockToken,omitempty"`
	LockedUntil time.Time `json:"lockedUntil,omitempty"`
	LockedAt    time.Time `json:"lockedAt,omitempty"` // the receive
}

type egQueue struct {
	ID     string      `json:"subscription"`
	Next   int64       `json:"next"`
	Events []*egQueued `json:"events"`
	wake   chan struct{}
}

// egQueueRules are a subscription's settings, read at each operation so that
// an update counts from the next one.
type egQueueRules struct {
	lock     time.Duration
	maxCount int
	ttl      time.Duration
}

// egEnded is an event that has left a queue without being acknowledged.
type egEnded struct {
	ev     *egQueued
	reason string // a key of namespaceReasons
	result string
	at     time.Time // of the last delivery
}

type egQueues struct {
	mu  sync.Mutex
	m   map[string]*egQueue
	dir string
}

func newEgQueues(dir string) *egQueues {
	q := &egQueues{m: map[string]*egQueue{}, dir: dir}
	if dir == "" {
		return q
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, f := range files {
		var one egQueue
		if raw, err := os.ReadFile(f); err == nil && json.Unmarshal(raw, &one) == nil && one.ID != "" {
			one.wake = make(chan struct{})
			q.m[strings.ToLower(one.ID)] = &one
		}
	}
	return q
}

func (q *egQueues) getLocked(id string) *egQueue {
	k := strings.ToLower(id)
	one := q.m[k]
	if one == nil {
		one = &egQueue{ID: id, wake: make(chan struct{})}
		q.m[k] = one
	}
	return one
}

func (q *egQueues) path(id string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(id)))
	return filepath.Join(q.dir, hex.EncodeToString(sum[:16])+".json")
}

func (q *egQueues) saveLocked(one *egQueue) {
	if q.dir == "" {
		return
	}
	raw, _ := json.Marshal(one)
	p := q.path(one.ID)
	if os.MkdirAll(q.dir, 0o755) == nil && os.WriteFile(p+".tmp", raw, 0o600) == nil {
		_ = os.Rename(p+".tmp", p)
	}
}

func (q *egQueues) remove(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	k := strings.ToLower(id)
	if one := q.m[k]; one != nil {
		close(one.wake)
		delete(q.m, k)
	}
	if q.dir != "" {
		_ = os.Remove(q.path(id))
	}
}

type egPublished struct {
	event     json.RawMessage
	eventType string
}

func (q *egQueues) add(id string, events []egPublished, now time.Time) {
	if len(events) == 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	one := q.getLocked(id)
	for _, e := range events {
		one.Next++
		one.Events = append(one.Events, &egQueued{Seq: one.Next, Event: e.event, EventType: e.eventType, Published: now, Available: now})
	}
	q.saveLocked(one)
	close(one.wake)
	one.wake = make(chan struct{})
}

// woken is closed the next time an event is added, or the queue is removed.
func (q *egQueues) woken(id string) <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.getLocked(id).wake
}

// settleLocked ends what has run out by now: locks, lives and delivery counts.
func (one *egQueue) settleLocked(r egQueueRules, now time.Time) (ended []egEnded) {
	keep := one.Events[:0:0]
	for _, e := range one.Events {
		result := "Event was not acknowledged nor rejected."
		if e.Token != "" && !now.Before(e.LockedUntil) {
			e.Token = ""
			e.Available = e.LockedUntil
		}
		switch {
		case e.Token != "":
		case e.Count >= r.maxCount:
			ended = append(ended, egEnded{e, "MaxDeliveryAttemptsExceeded", result, e.LockedAt})
			continue
		case !now.Before(e.Published.Add(r.ttl)):
			if e.Count == 0 {
				result = "Event was never received."
			}
			ended = append(ended, egEnded{e, "TimeToLiveExceeded", result, e.LockedAt})
			continue
		}
		keep = append(keep, e)
	}
	one.Events = keep
	return ended
}

// sweep ends what has run out in one queue.
func (q *egQueues) sweep(id string, r egQueueRules, now time.Time) []egEnded {
	q.mu.Lock()
	defer q.mu.Unlock()
	one := q.m[strings.ToLower(id)]
	if one == nil {
		return nil
	}
	ended := one.settleLocked(r, now)
	if len(ended) > 0 {
		q.saveLocked(one)
	}
	return ended
}

// ids is every subscription with a queue.
func (q *egQueues) ids() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []string
	for _, one := range q.m {
		out = append(out, one.ID)
	}
	return out
}

// receive locks up to max available events, oldest first.
func (q *egQueues) receive(id string, r egQueueRules, max int, now time.Time) (got []egQueued, ended []egEnded) {
	q.mu.Lock()
	defer q.mu.Unlock()
	one := q.getLocked(id)
	ended = one.settleLocked(r, now)
	for _, e := range one.Events {
		if len(got) == max {
			break
		}
		if e.Token != "" || now.Before(e.Available) {
			continue
		}
		e.Count++
		e.Token, e.LockedAt, e.LockedUntil = lockToken(e.Seq, e.Count), now, now.Add(r.lock)
		got = append(got, *e)
	}
	if len(got)+len(ended) > 0 {
		q.saveLocked(one)
	}
	return got, ended
}

// lockToken is opaque to a client. It names the event and the delivery, so a
// token whose lock is gone is told apart from one that never was a token.
func lockToken(seq int64, count int) string {
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("nimbus:%d:%d:%s", seq, count, hex.EncodeToString(b))))
}

func isLockToken(t string) bool {
	raw, err := base64.StdEncoding.DecodeString(t)
	return err == nil && strings.HasPrefix(string(raw), "nimbus:")
}

// lockLifetime: "A client requests to renew a lock within 1 hour from the
// time the lock was created".
const lockLifetime = time.Hour

type lockFailure struct {
	LockToken        string `json:"lockToken"`
	ErrorCode        string `json:"errorCode"`
	ErrorDescription string `json:"errorDescription"`
}

// settle carries out one of the four operations on locked events.
func (q *egQueues) settle(id string, r egQueueRules, op string, tokens []string, delay time.Duration, now time.Time) (ok []string, failed []lockFailure, ended []egEnded) {
	ok, failed = []string{}, []lockFailure{}
	q.mu.Lock()
	defer q.mu.Unlock()
	one := q.getLocked(id)
	ended = one.settleLocked(r, now)
	for _, tok := range tokens {
		at := -1
		for i, e := range one.Events {
			if e.Token != "" && e.Token == tok {
				at = i
			}
		}
		if at < 0 {
			f := lockFailure{tok, "TokenLost", "Token has expired."}
			if !isLockToken(tok) {
				f = lockFailure{tok, "BadToken", "The value is not a lock token."}
			}
			failed = append(failed, f)
			continue
		}
		e := one.Events[at]
		switch op {
		case "renewLock":
			if now.After(e.LockedAt.Add(lockLifetime)) {
				failed = append(failed, lockFailure{tok, "TokenLost", "The event was received more than an hour ago, so its lock can no longer be renewed."})
				continue
			}
			e.LockedUntil = now.Add(r.lock)
		case "release":
			e.Token, e.Available = "", now.Add(delay)
		case "acknowledge", "reject":
			one.Events = append(one.Events[:at:at], one.Events[at+1:]...)
			if op == "reject" {
				ended = append(ended, egEnded{e, "Rejected", "Event was rejected.", e.LockedAt})
			}
		}
		ok = append(ok, tok)
	}
	// A release of the last delivery is the end of the event.
	ended = append(ended, one.settleLocked(r, now)...)
	if len(ok)+len(ended) > 0 {
		q.saveLocked(one)
	}
	if op == "release" && delay == 0 && len(ok) > 0 {
		close(one.wake)
		one.wake = make(chan struct{})
	}
	return ok, failed, ended
}

// count is how many events a queue holds, locked ones included.
func (q *egQueues) count(id string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if one := q.m[strings.ToLower(id)]; one != nil {
		return len(one.Events)
	}
	return 0
}
