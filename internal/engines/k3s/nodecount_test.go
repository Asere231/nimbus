package k3s_test

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

const countID = "/clusters/c"

func adopted(t *testing.T, agents ...int) (*k3s.Engine, *docker.Fake) {
	t.Helper()
	store, err := core.NewStore(core.NewBus(10), "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFakeFor(t)
	e := k3s.New(k3s.Config{NamePrefix: "nimbus-t", Timeout: 3 * time.Second}, f, store, "t")
	k3stest.New(t, f).Run("nimbus-t", countID, "c", agents...)
	if found := e.Reattach(context.Background(), nil); len(found) != 1 || !found[0].Ready {
		t.Fatalf("found %+v", found)
	}
	return e, f
}

func agentNumbers(f *docker.Fake) string {
	var out []string
	for _, c := range f.Containers() {
		if _, n, ok := strings.Cut(c.Name, "-agent-"); ok {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// A cluster's pools and node groups share its agents, so the second change of
// size counts what the first one made, and what was asked for meanwhile.
func TestChangesOfSizeTakeTurns(t *testing.T) {
	e, f := adopted(t)
	block := make(chan struct{})
	f.BlockRun = block
	var want, asked atomic.Int64
	want.Store(2)
	errs := make(chan error, 2)
	scale := func() {
		errs <- e.Scale(context.Background(), countID, func() int { asked.Add(1); return int(want.Load()) })
	}
	go scale()
	for asked.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	go scale()
	time.Sleep(50 * time.Millisecond)
	if asked.Load() != 1 {
		t.Error("the second was counted before the first had finished")
	}
	want.Store(5)
	close(block)
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if got := agentNumbers(f); got != "1 2 3 4" {
		t.Errorf("agents %s, want four", got)
	}
}

// A delete does not sit out a scale, nor the one waiting behind it.
func TestADeleteCallsOffScalesInTurn(t *testing.T) {
	e, f := adopted(t)
	f.BlockRun = make(chan struct{})
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- e.Scale(context.Background(), countID, func() int { return 3 }) }()
	}
	time.Sleep(50 * time.Millisecond)
	time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
	if err := e.Delete(context.Background(), countID, "c"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-errs; err == nil {
			t.Error("a scale of a deleted cluster succeeded")
		}
	}
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// Docker lists the newest first, which is the order a restart adopted agents
// in: a scale then removed the oldest, and the next one wanted a name that was
// taken. Measured 2026-12-12 on AKS and GKE with 4 nodes, 2, and 4 again.
func TestAClusterScalesDownAndUpAfterARestart(t *testing.T) {
	e, f := adopted(t, 10, 9, 3, 2, 1)
	for _, c := range []struct {
		nodes int
		want  string
	}{{4, "1 2 3"}, {3, "1 2"}, {5, "1 2 3 4"}} {
		if err := e.Scale(context.Background(), countID, func() int { return c.nodes }); err != nil {
			t.Fatal(err)
		}
		if got := agentNumbers(f); got != c.want {
			t.Errorf("at %d nodes the agents are %s, want %s", c.nodes, got, c.want)
		}
	}
	// One missing from the middle is the number the next one gets.
	e2, f2 := adopted(t, 1, 3)
	if err := e2.Scale(context.Background(), countID, func() int { return 4 }); err != nil {
		t.Fatal(err)
	}
	if got := agentNumbers(f2); got != "1 2 3" {
		t.Errorf("the agents are %s, want 1 2 3", got)
	}
}
