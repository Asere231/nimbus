package core

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A cloud's root -- the subscription, the account, the project -- is there from
// the start, and a reset has to leave a server as it was at the start. Without
// it `az login` finds no subscription, and the picture has no cities.
func TestAResetPutsBackWhatAFreshServerHas(t *testing.T) {
	bus := NewBus(10)
	s, err := NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	root := func([]*Resource) {
		if !s.Exists("root") {
			s.Put(&Resource{Cloud: "aws", ID: "root", Type: "AWS::Account", Name: "root"})
		}
	}
	root(nil)
	s.OnReset(root)
	s.Put(&Resource{Cloud: "aws", ID: "thing", Type: "T", Name: "thing"})
	s.Reset()
	if !s.Exists("root") || s.Exists("thing") {
		t.Errorf("after a reset: root %v, thing %v", s.Exists("root"), s.Exists("thing"))
	}
	events := bus.AllEvents()
	if last := events[len(events)-1]; last.Kind != "resource" || last.Action != "create" {
		t.Errorf("the page hears of it last as %q %q, and it must come after the reset", last.Kind, last.Action)
	}
}

func newResetStore(t *testing.T) (*Store, *Bus) {
	t.Helper()
	bus := NewBus(100)
	s, err := NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	return s, bus
}

// What runs is stopped while its record still says whose it is, in every
// cloud, and Reset is not over before that is.
func TestAResetStopsWhatRunsBeforeTheRecordsGo(t *testing.T) {
	s, _ := newResetStore(t)
	s.Put(&Resource{Cloud: "aws", ID: "thing", Type: "T"})
	for _, i := range []string{"d", "a", "e", "b", "c"} {
		s.Put(&Resource{Cloud: "aws", ID: "/group/" + i, Type: "T"})
	}
	s.Put(&Resource{Cloud: "aws", ID: "/group", Type: "T"})
	s.OnReset(func(gone []*Resource) {
		if !slices.IsSortedFunc(gone, func(a, b *Resource) int { return strings.Compare(a.ID, b.ID) }) || len(gone) != 7 {
			t.Error("the records that went are not told in order, a parent first")
		}
	})
	var stopped atomic.Int32
	for range 3 {
		s.BeforeReset(func() {
			if !s.Exists("thing") {
				t.Error("the record went before what it runs")
			}
			time.Sleep(10 * time.Millisecond)
			stopped.Add(1)
		})
	}
	s.Reset()
	if stopped.Load() != 3 || s.Exists("thing") {
		t.Errorf("stopped %d of 3, and the record exists: %v", stopped.Load(), s.Exists("thing"))
	}
}

// Stopping takes seconds, and a resource made in them was not there to be
// stopped. Dropping its record would leave its container with nobody's name on
// it, which is the fault this is about.
func TestAResetKeepsWhatWasMadeWhileItRan(t *testing.T) {
	s, bus := newResetStore(t)
	for _, id := range []string{"changed", "replaced"} {
		s.Put(&Resource{Cloud: "aws", ID: id, Type: "T"})
	}
	s.BeforeReset(func() {
		time.Sleep(time.Millisecond)
		s.Put(&Resource{Cloud: "aws", ID: "changed", Type: "T"})
		s.Put(&Resource{Cloud: "aws", ID: "new", Type: "T"})
		_, _ = s.Delete("replaced")
		s.Put(&Resource{Cloud: "aws", ID: "replaced", Type: "T"})
	})
	var gone []string
	s.OnReset(func(list []*Resource) {
		for _, r := range list {
			gone = append(gone, r.ID)
		}
	})
	s.Reset()
	if len(gone) != 1 || gone[0] != "changed" {
		t.Errorf("told that %v went, and only one did", gone)
	}
	if s.Exists("changed") {
		t.Error("a resource that was there and only changed was kept")
	}
	// The page empties itself at the reset, so it has to hear of these after.
	after := map[string]bool{}
	for _, e := range bus.AllEvents() {
		if e.Kind == "reset" {
			after = map[string]bool{}
		} else if e.Action == "create" {
			after[e.ResourceID] = true
		}
	}
	for _, id := range []string{"new", "replaced"} {
		if !s.Exists(id) || !after[id] {
			t.Errorf("%s: kept %v, told to the page after the reset %v", id, s.Exists(id), after[id])
		}
	}
}
