package core

import (
	"sync"
	"sync/atomic"
	"time"
)

// ActionInvoke is the action of the record that a function ran, whoever asked
// for it. It is kept beside the request, if there was one, and is no request.
const ActionInvoke = "invoke"

// Event is something that happened in the emulator. The visualizer streams
// these to the browser over Server-Sent Events.
type Event struct {
	Seq        int64     `json:"seq"`
	Time       time.Time `json:"time"`
	Kind       string    `json:"kind"`   // "resource", "request", "reset", "run"
	Action     string    `json:"action"` // create, update, delete, read, call, reset, start, end
	Cloud      string    `json:"cloud,omitempty"`
	ResourceID string    `json:"resourceId,omitempty"`
	// CallerID is the resource whose code made the call, only where the
	// credential it sent was given to that one resource. See CalledBy.
	CallerID     string   `json:"callerId,omitempty"`
	ResourceType string   `json:"resourceType,omitempty"`
	Name         string   `json:"name,omitempty"`
	ParentID     string   `json:"parentId,omitempty"`
	Method       string   `json:"method,omitempty"`
	Path         string   `json:"path,omitempty"`
	Status       int      `json:"status,omitempty"`
	DurationMs   float64  `json:"durationMs,omitempty"`
	Note         string   `json:"note,omitempty"`   // e.g. "unimplemented action: listKeys"
	Run          *RunMark `json:"run,omitempty"`    // kind "run" only
	System       bool     `json:"system,omitempty"` // about a Resource whose System is set
}

// WithoutSystem leaves out what happened to a cluster's own machinery.
func WithoutSystem(events []Event) []Event {
	out := make([]Event, 0, len(events))
	for _, e := range events {
		if !e.System {
			out = append(out, e)
		}
	}
	return out
}

// Bus is a simple fan-out pub/sub with a ring buffer of recent events, so a
// browser that connects late still sees what just happened.
type Bus struct {
	mu      sync.Mutex
	subs    map[int]chan Event
	nextID  int
	seq     atomic.Int64
	history []Event
	calls   int // how many of them are requests
	max     int
	journal *Journal
}

// changesKept is how many times as many changes as requests a bus remembers. A
// replay is made of the changes, and a container that polls would push them
// out within the hour if one limit held for both.
const changesKept = 20

// NewBus creates a bus that remembers the last `keep` requests, and
// changesKept times as many of everything else.
func NewBus(keep int) *Bus {
	return &Bus{subs: map[int]chan Event{}, max: keep}
}

// Publish sends an event to every subscriber. Slow subscribers drop events
// rather than block the emulator.
func (b *Bus) Publish(e Event) {
	e.Seq = b.seq.Add(1)
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	b.mu.Lock()
	b.history = append(b.history, e)
	if e.Kind == "request" {
		b.calls++
	}
	// A quarter over before anything is dropped, so that it is not done for
	// every event.
	if over := b.max + b.max/4; b.calls > over || len(b.history)-b.calls > changesKept*over {
		b.forget()
	}
	for _, ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
	journal := b.journal
	b.mu.Unlock()
	journal.Append(e)
}

// forget drops the oldest requests and the oldest changes over their limits.
func (b *Bus) forget() {
	calls, changes := b.calls-b.max, len(b.history)-b.calls-changesKept*b.max
	kept := make([]Event, 0, len(b.history))
	for _, e := range b.history {
		left := &changes
		if e.Kind == "request" {
			left = &calls
		}
		if *left > 0 {
			*left--
			continue
		}
		kept = append(kept, e)
	}
	b.history, b.calls = kept, min(b.calls, b.max)
}

// SetJournal gives the bus somewhere durable to write events. Without one,
// runs can still be replayed, but only those from the current process.
func (b *Bus) SetJournal(j *Journal) {
	b.mu.Lock()
	b.journal = j
	b.mu.Unlock()
}

// AllEvents returns everything available for building runs: the journal when
// there is one, otherwise the in-memory ring.
//
// The two are never merged. Sequence numbers restart at 1 in a new process,
// so events from different runs of Nimbus cannot be deduplicated by seq --
// and they do not need to be, because every published event is journalled,
// which makes the journal a superset of the ring.
func (b *Bus) AllEvents() []Event {
	b.mu.Lock()
	journal := b.journal
	b.mu.Unlock()
	if journal != nil {
		return journal.Events()
	}
	return b.History()
}

// RecentEvents returns the last n events a browser should be shown when it
// connects, newest last.
//
// It exists because the activity feed used to be seeded from the in-memory
// ring alone, which a new process starts empty: after a restart the feed
// said nothing had ever happened, while the timeline beside it replayed
// the whole history from the journal. The journal is the superset, so this
// reads from it when there is one and falls back to the ring otherwise.
//
// **Snapshots are excluded**, which is the reason this is not just
// AllEvents with a limit. Startup writes one `kind: "snapshot"` record per
// surviving resource straight to the journal -- never through the bus --
// to give a later replay its baseline. They are a statement that something
// already existed, not something that happened, and a feed listing them
// would make every restart look like somebody had recreated the world.
func (b *Bus) RecentEvents(n int) []Event { return recent(b.AllEvents(), n) }

// RecentWithoutSystem is RecentEvents with the clusters' own machinery left
// out BEFORE counting to n, so that a busy kube-system cannot push somebody's
// apply off the end.
func (b *Bus) RecentWithoutSystem(n int) []Event { return recent(WithoutSystem(b.AllEvents()), n) }

func recent(all []Event, n int) []Event {

	out := make([]Event, 0, len(all))
	for _, e := range all {
		if e.Kind == "snapshot" {
			continue
		}
		out = append(out, e)
	}
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// Subscribe returns a channel of events plus the recent history, and a
// function to unsubscribe.
func (b *Bus) Subscribe() (<-chan Event, []Event, func()) {
	ch := make(chan Event, 256)
	b.mu.Lock()
	id := b.nextID
	b.nextID++
	b.subs[id] = ch
	hist := append([]Event(nil), b.history...)
	b.mu.Unlock()
	return ch, hist, func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

// History returns a copy of the recent events.
func (b *Bus) History() []Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Event(nil), b.history...)
}
