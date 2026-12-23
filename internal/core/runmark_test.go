package core

import (
	"testing"
	"time"
)

// when puts an event n seconds after the base time.
func when(n int, e Event) Event {
	e.Time = at(float64(n))
	return e
}

func made(name string) Event {
	return Event{Kind: "resource", Action: "create", ResourceID: "/" + name, Name: name}
}

func began(id string) Event {
	return Event{Kind: "run", Action: "start", Run: &RunMark{ID: id, Name: "cmd " + id}}
}

func ended(id string, startSec, exit int) Event {
	return Event{Kind: "run", Action: "end", Run: &RunMark{ID: id, Name: "cmd " + id, Exit: &exit,
		Start: at(float64(startSec))}}
}

// names is what each run created, newest run first.
func names(runs []Run) []string {
	var out []string
	for _, r := range runs {
		s := ""
		for _, e := range r.Events {
			if e.Kind == "resource" {
				s += e.Name
			}
		}
		out = append(out, s)
	}
	return out
}

func wantRuns(t *testing.T, runs []Run, want ...string) {
	t.Helper()
	got := names(runs)
	if len(got) != len(want) {
		t.Fatalf("runs %q, want %q", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("runs %q, want %q", got, want)
		}
	}
}

// What the gap rule cannot do: two commands seconds apart are two runs, and
// one with a long silence in it is one.
func TestAMarkedRunIsOneRunWhateverTheGaps(t *testing.T) {
	runs := Runs([]Event{
		when(0, made("a")),
		when(5, began("1")), when(6, made("b")), when(300, made("c")), when(301, ended("1", 5, 0)),
		when(303, began("2")), when(304, made("d")), when(305, ended("2", 303, 1)),
		when(306, made("e")),
	})
	wantRuns(t, runs, "e", "d", "bc", "a")
	r := runs[2]
	if len(r.Marks) != 1 || r.Marks[0].Name != "cmd 1" || r.Marks[0].Exit == nil || *r.Marks[0].Exit != 0 {
		t.Errorf("the run's marks are %+v", r.Marks)
	}
	if got := r.End.Sub(r.Start); got != 296*time.Second {
		t.Errorf("it lasted %v, want from mark to mark", got)
	}
	if got := runs[1].Marks[0].Exit; got == nil || *got != 1 {
		t.Errorf("the second run's exit is %v, want 1", got)
	}
	if len(runs[0].Marks)+len(runs[3].Marks) != 0 {
		t.Error("work outside a wrapper carries a mark")
	}
}

// Nothing says whose request is whose, so commands that overlap are one run
// under both names.
func TestOverlappingMarkedRunsAreOne(t *testing.T) {
	runs := Runs([]Event{
		when(0, began("1")), when(1, made("a")), when(100, began("2")), when(150, made("b")),
		when(200, ended("1", 0, 0)), when(260, made("c")), when(300, ended("2", 100, 0)),
	})
	wantRuns(t, runs, "abc")
	if m := runs[0].Marks; len(m) != 2 || m[0].ID != "1" || m[1].ID != "2" || m[0].Exit == nil || m[1].Exit == nil {
		t.Errorf("marks %+v, want both commands, finished", m)
	}
}

// A killed wrapper never says it ended. Its mark still begins a run, and the
// gaps decide the rest, or one kill would swallow the rest of the day.
func TestARunWithNoEndFallsBackToTheGaps(t *testing.T) {
	runs := Runs([]Event{
		when(0, made("a")), when(5, began("1")), when(6, made("b")), when(20, made("c")), when(100, made("d")),
	})
	wantRuns(t, runs, "d", "bc", "a")
	if m := runs[1].Marks; len(m) != 1 || m[0].Exit != nil {
		t.Errorf("marks %+v, want one with no exit", m)
	}
	if len(runs[0].Marks) != 0 {
		t.Error("the later run took the killed one's mark")
	}
	// It must not hold a finished run open either.
	runs = Runs([]Event{
		when(0, began("dead")), when(1, made("a")), when(2, began("2")), when(3, made("b")), when(4, ended("2", 2, 0)),
		when(60, made("c")),
	})
	wantRuns(t, runs, "c", "b", "a")
}

// The start can be gone: the in-memory history holds 1,000 events, and a
// restart without --persist empties it. The end says when it began.
func TestAnEndWhoseStartIsGoneStillMarksTheRun(t *testing.T) {
	runs := Runs([]Event{
		when(1, made("a")), when(6, made("b")), when(90, made("c")), when(200, ended("1", 5, 0)), when(201, made("d")),
	})
	wantRuns(t, runs, "d", "bc", "a")
	if len(runs[1].Marks) != 1 || runs[1].Marks[0].Exit == nil {
		t.Errorf("marks %+v", runs[1].Marks)
	}
}

// A marked run is listed though it changed nothing: a plan, or an apply that
// failed at once. Reads with no mark around them still are not a run.
func TestAMarkedRunNeedsNoChanges(t *testing.T) {
	read := Event{Kind: "request", Method: "GET", Status: 200}
	runs := Runs([]Event{when(0, began("1")), when(1, read), when(2, ended("1", 0, 1)), when(100, read)})
	if len(runs) != 1 || runs[0].Requests != 1 || runs[0].Steps != 0 {
		t.Fatalf("runs %+v, want the marked one alone", runs)
	}
}

// What was there before a marked run is its baseline, and an event that shares
// the mark's clock tick must land on one side of it: Windows's clock is coarse
// enough for a create and a start to share one.
func TestTheMarkComesAfterEverythingBeforeIt(t *testing.T) {
	bus := NewBus(100)
	ahead := time.Now().UTC().Add(20 * time.Millisecond)
	e := made("before")
	e.Time = ahead
	bus.Publish(e)
	m := bus.StartRun("terraform apply")
	if !m.Start.After(ahead) {
		t.Fatalf("the run starts at %v, not after the event at %v", m.Start, ahead)
	}
	bus.Publish(made("during"))
	bus.EndRun(m, 3)

	runs := Runs(bus.AllEvents())
	wantRuns(t, runs, "during", "before")
	run, ok := FindRun(bus.AllEvents(), runs[0].ID)
	if !ok || len(run.Baseline) != 1 || run.Baseline[0].Name != "before" {
		t.Errorf("baseline %+v, want what was there before", run.Baseline)
	}
	if got := runs[0].Marks; len(got) != 1 || got[0].Name != "terraform apply" || got[0].Exit == nil || *got[0].Exit != 3 {
		t.Errorf("marks %+v", got)
	}
}
