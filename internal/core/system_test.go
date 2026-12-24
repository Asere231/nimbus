package core

import (
	"testing"
	"time"
)

func TestSystemEventsNeitherMakeARunNorFillTheFeed(t *testing.T) {
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	ev := func(s int, name string, system bool) Event {
		return Event{Time: at.Add(time.Duration(s) * time.Second), Kind: "resource", Action: "create", ResourceID: "/" + name, Name: name, System: system}
	}
	// A pod of the cluster's own an hour later is not somebody's run, and one
	// in between two applies does not join them into one.
	events := []Event{ev(0, "sys-before", true), ev(5, "a", false), ev(25, "sys", true), ev(45, "b", false), ev(3600, "later", true)}
	runs := Runs(events)
	if len(runs) != 2 || runs[0].Created != 1 || runs[1].Created != 1 {
		t.Fatalf("runs = %+v, want two that created one each", runs)
	}
	run, _ := FindRun(events, runs[0].ID)
	if len(run.Baseline) != 1 || run.Baseline[0].Name != "a" {
		t.Errorf("baseline = %+v, want only a", run.Baseline)
	}
	if full := run.WithSystem(events); len(full.Baseline) != 3 || full.ID != run.ID {
		t.Errorf("with the system ones the baseline = %+v, want all three before it", full.Baseline)
	}

	bus := NewBus(100)
	bus.Publish(ev(0, "mine", false))
	for i := 0; i < 20; i++ {
		bus.Publish(ev(i, "pod", true))
	}
	if got := bus.RecentWithoutSystem(5); len(got) != 1 || got[0].Name != "mine" {
		t.Errorf("the feed = %+v, want the one event that is somebody's", got)
	}
}

// The mark has to survive a restart, and to be on every event about the thing.
func TestTheSystemMarkIsSavedAndPublished(t *testing.T) {
	dir := t.TempDir()
	bus := NewBus(100)
	store, err := NewStore(bus, dir)
	if err != nil {
		t.Fatal(err)
	}
	store.Put(&Resource{ID: "/pod", Name: "pod", Body: []byte(`{}`), System: true})
	_ = store.Update("/pod", func(b map[string]any) error { b["x"] = 1; return nil })
	_, _ = store.Delete("/pod")
	for _, e := range bus.RecentEvents(10) {
		if !e.System {
			t.Errorf("%s was published without the mark", e.Action)
		}
	}
	store.Put(&Resource{ID: "/pod", Name: "pod", Body: []byte(`{}`), System: true})
	again, err := NewStore(NewBus(1), dir)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := again.Get("/pod"); err != nil || !r.System {
		t.Errorf("after a restart: %+v, %v", r, err)
	}
}
