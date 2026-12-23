package core

import (
	"crypto/rand"
	"encoding/hex"
	"sort"
	"time"
)

// Runs that say where they begin and end.
//
// Everything in runs.go is inferred, because a client does not announce
// itself. `nimbus run -- terraform apply` does: it marks the moment before the
// command starts and the moment after it ends, so two commands seconds apart
// are two runs and one with a long silence in it is one.
//
// A mark is an ordinary event of kind "run", so it is in the journal and a
// run survives a restart of Nimbus in the middle of it.

// RunMark names one marked command.
type RunMark struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	Start time.Time `json:"start"`
	// Exit is the command's exit status, and nil until it has one.
	Exit *int `json:"exit,omitempty"`
}

// StartRun marks the beginning of a run.
//
// Its time is later than every event before it, because time decides which
// side of the mark an event is on, and Windows's clock is coarse enough for
// a create and the mark after it to read the same.
func (b *Bus) StartRun(name string) RunMark {
	raw := make([]byte, 8)
	_, _ = rand.Read(raw)
	b.mu.Lock()
	var last time.Time
	for _, e := range b.history {
		if e.Time.After(last) {
			last = e.Time
		}
	}
	b.mu.Unlock()
	now := time.Now().UTC()
	// Bounded: a clock set back an hour is no reason to wait an hour.
	for i := 0; i < 100 && !now.After(last); i++ {
		time.Sleep(time.Millisecond)
		now = time.Now().UTC()
	}
	m := RunMark{ID: hex.EncodeToString(raw), Name: name, Start: now}
	b.Publish(Event{Kind: "run", Action: "start", Time: now, Name: name, Run: &m})
	return m
}

// EndRun marks the end of a run. The mark carries when it began, because the
// start can be gone by now: the memory of a Nimbus without --persist holds
// the last thousand events, and none after a restart.
func (b *Bus) EndRun(m RunMark, exit int) {
	m.Exit = &exit
	b.Publish(Event{Kind: "run", Action: "end", Name: m.Name, Run: &m})
}

// withStarts puts back the start of each run whose end is here and whose
// start is not. events are in time order, and so is the result.
func withStarts(events []Event) []Event {
	started := map[string]bool{}
	var missing []Event
	for _, e := range events {
		if e.Kind != "run" || e.Run == nil {
			continue
		}
		if e.Action == "end" && !started[e.Run.ID] {
			m := *e.Run
			m.Exit = nil
			missing = append(missing, Event{Kind: "run", Action: "start", Time: m.Start, Name: m.Name, Run: &m})
		}
		started[e.Run.ID] = true
	}
	for _, m := range missing {
		i := sort.Search(len(events), func(i int) bool { return !events[i].Time.Before(m.Time) })
		events = append(events[:i:i], append([]Event{m}, events[i:]...)...)
	}
	return events
}

// marks follows the marked commands while events are grouped.
type marks struct {
	ends map[string]bool // the runs that are known to end
	open map[string]bool // those of them going on now
	seen []RunMark       // every mark in the group so far
}

func newMarks(events []Event) *marks {
	m := &marks{ends: map[string]bool{}, open: map[string]bool{}}
	for _, e := range events {
		if e.Kind == "run" && e.Run != nil && e.Action == "end" {
			m.ends[e.Run.ID] = true
		}
	}
	return m
}

// inside says whether a marked run is going on, when no gap splits anything.
// Only one that is known to end counts: a wrapper that was killed never ends,
// and would swallow everything after it.
func (m *marks) inside() bool { return len(m.open) > 0 }

// begins says whether an event starts a new group whatever the gap.
func (m *marks) begins(e Event) bool {
	return e.Kind == "run" && e.Action == "start" && !m.inside()
}

// take records an event and says whether it ends the group.
func (m *marks) take(e Event) bool {
	if e.Kind != "run" || e.Run == nil {
		return false
	}
	if e.Action == "start" {
		m.seen = append(m.seen, *e.Run)
		if m.ends[e.Run.ID] {
			m.open[e.Run.ID] = true
		}
		return false
	}
	if !m.open[e.Run.ID] {
		return false
	}
	delete(m.open, e.Run.ID)
	for i := range m.seen {
		if m.seen[i].ID == e.Run.ID {
			m.seen[i].Exit = e.Run.Exit
		}
	}
	return !m.inside()
}
