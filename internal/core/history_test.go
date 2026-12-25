package core

import (
	"fmt"
	"testing"
	"time"
)

// A function's host asks for its queue every other second for as long as it
// runs. What was built has to stay on record all the same, and be found under
// the name the list gave it.
func TestPollingDoesNotPushWhatWasBuiltOffTheRecord(t *testing.T) {
	b, at := NewBus(100), time.Now().Add(-time.Hour)
	next := func(e Event) { at = at.Add(2 * time.Second); e.Time = at; b.Publish(e) }
	for i := 0; i < 40; i++ {
		next(Event{Kind: "request", Method: "GET"})
		next(Event{Kind: "resource", Action: "create", ResourceID: fmt.Sprint("r", i)})
	}
	before := Runs(b.AllEvents())
	if len(before) != 1 || before[0].Created != 40 {
		t.Fatalf("%d runs", len(before))
	}
	for i := 0; i < 1000; i++ {
		next(Event{Kind: "request", Method: "GET"})
	}
	run, ok := FindRun(b.AllEvents(), before[0].ID)
	if !ok || run.Created != 40 {
		t.Errorf("found %v with %d created, want the same 40", ok, run.Created)
	}
	if n := len(b.History()); n > 40+125 {
		t.Errorf("%d events kept: requests are still only the newest", n)
	}
	last := b.History()
	for i := 1; i < len(last); i++ {
		if last[i].Seq <= last[i-1].Seq {
			t.Fatal("out of order")
		}
	}
	// Changes are bounded too, and the newest are the ones kept.
	for i := 0; i < 2600; i++ {
		next(Event{Kind: "resource", Action: "update", ResourceID: fmt.Sprint("u", i)})
	}
	if h := b.History(); len(h) > 2500+125 || h[len(h)-1].ResourceID != "u2599" {
		t.Errorf("%d kept, the last is %s", len(h), h[len(h)-1].ResourceID)
	}
}

// Two applies with a poller between them are two runs, and the long wait for a
// key vault inside one of them is not a gap.
func TestAPollerDoesNotJoinTwoAppliesIntoOne(t *testing.T) {
	at, events := time.Now(), []Event{}
	add := func(kind string, after time.Duration) {
		at = at.Add(after)
		events = append(events, Event{Kind: kind, Action: "create", Time: at, ResourceID: fmt.Sprint(len(events))})
	}
	poll := func(d time.Duration) {
		for i := time.Duration(0); i < d; i += 10 * time.Second {
			add("request", 10*time.Second)
		}
	}
	add("resource", 0)
	poll(3 * time.Minute)
	add("resource", 0)
	poll(20 * time.Minute)
	add("resource", 0)
	if runs := Runs(events); len(runs) != 2 || runs[1].Created != 2 || runs[0].Created != 1 {
		t.Errorf("%d runs", len(runs))
	}
}

func TestABusKeepsManyMoreChangesThanRequests(t *testing.T) {
	const keep = 10
	b := NewBus(keep)
	for i := 0; i < changesKept*keep; i++ {
		b.Publish(Event{Kind: "resource", Action: "create", ResourceID: string(rune('a' + i))})
		b.Publish(Event{Kind: "request"})
	}
	changes := 0
	for _, e := range b.history {
		if e.Kind == "resource" {
			changes++
		}
	}
	if changes < 10*keep {
		t.Fatalf("%d of %d changes kept beside a poller; a replay of a large stack needs them", changes, changesKept*keep)
	}
}
