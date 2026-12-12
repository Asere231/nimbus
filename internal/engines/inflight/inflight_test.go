package inflight

import (
	"context"
	"testing"
	"time"
)

func TestStartsOfOneResourceTakeTurnsAndOthersDoNot(t *testing.T) {
	var g Group
	_, end1, err := g.Begin(context.Background(), "A")
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan struct{})
	go func() {
		_, end, err := g.Begin(context.Background(), "a")
		defer end()
		if err != nil {
			t.Error(err)
		}
		close(second)
	}()
	_, endB, err := g.Begin(context.Background(), "b")
	if err != nil {
		t.Fatal(err)
	}
	endB()
	select {
	case <-second:
		t.Fatal("the second start did not wait for the first")
	case <-time.After(50 * time.Millisecond):
	}
	end1()
	<-second
}

func TestCancelCallsOffEveryStartAndWaitsForThem(t *testing.T) {
	var g Group
	ctx, end, _ := g.Begin(context.Background(), "a")
	waiting := make(chan error)
	go func() {
		_, end, err := g.Begin(context.Background(), "a")
		end()
		waiting <- err
	}()
	for {
		g.mu.Lock()
		n := len(g.m["a"])
		g.mu.Unlock()
		if n == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancelled := make(chan struct{})
	go func() { g.Cancel(context.Background(), "A"); close(cancelled) }()
	<-ctx.Done()
	if err := <-waiting; err == nil {
		t.Error("a start waiting its turn went ahead")
	}
	select {
	case <-cancelled:
		t.Fatal("Cancel returned with a start still under way")
	case <-time.After(50 * time.Millisecond):
	}
	end()
	<-cancelled
	if len(g.m) != 0 {
		t.Errorf("left behind: %v", g.m)
	}
}
