// Package inflight keeps track of the starts an engine has under way, by
// resource, so that a delete can call them off.
//
// An engine registers a resource when it has started, so a delete that asks
// only the registry finds nothing for one still starting. Measured
// 2026-12-12 with a delete 0.05 to 0.4 s after the create: a container app,
// a web app, a Cloud Run service, a Lambda and a container registry each came
// up after their delete and stayed up, with no record of them. The k3s engine
// has had its own version of this since earlier that day (its starts and
// scales share the cluster's record).
package inflight

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
)

// Group is the starts in flight. The zero value is ready to use.
type Group struct {
	mu     sync.Mutex
	m      map[string][]*start
	closed bool
}

var errClosed = errors.New("Nimbus is shutting down")

type start struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Begin registers a start of id and waits for the ones already under way for
// it, so two updates of one resource finish in the order they were made. The
// context it returns is cancelled by Cancel. end must be called when the
// start has finished, whether or not err is nil.
func (g *Group) Begin(ctx context.Context, id string) (c context.Context, end func(), err error) {
	id = strings.ToLower(id)
	c, cancel := context.WithCancel(ctx)
	w := &start{cancel: cancel, done: make(chan struct{})}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return c, cancel, errClosed
	}
	if g.m == nil {
		g.m = map[string][]*start{}
	}
	before := slices.Clone(g.m[id])
	g.m[id] = append(g.m[id], w)
	g.mu.Unlock()

	end = func() {
		cancel()
		g.mu.Lock()
		defer g.mu.Unlock()
		g.m[id] = slices.DeleteFunc(g.m[id], func(o *start) bool { return o == w })
		if len(g.m[id]) == 0 {
			delete(g.m, id)
		}
		close(w.done)
	}
	for _, b := range before {
		select {
		case <-b.done:
		case <-c.Done():
			return c, end, c.Err()
		}
	}
	return c, end, c.Err() // one called off before it came here included
}

// Cancel calls off every start of id and waits, within ctx, until they have
// let go. A start that begins afterwards is not called off: the caller must
// already have recorded that the resource is not wanted, and the engine asks
// about that once its start is registered here.
func (g *Group) Cancel(ctx context.Context, id string) {
	g.mu.Lock()
	all := slices.Clone(g.m[strings.ToLower(id)])
	g.mu.Unlock()
	cancelAll(ctx, all)
}

// Wait waits, within ctx, for every start there is, calling none off.
func (g *Group) Wait(ctx context.Context) { waitAll(ctx, g.all()) }

// Close calls off every start there is, waits for them within ctx, and
// refuses any more.
func (g *Group) Close(ctx context.Context) {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	cancelAll(ctx, g.all())
}

func (g *Group) all() []*start {
	g.mu.Lock()
	defer g.mu.Unlock()
	var all []*start
	for _, w := range g.m {
		all = append(all, w...)
	}
	return all
}

func cancelAll(ctx context.Context, all []*start) {
	for _, w := range all {
		w.cancel()
	}
	waitAll(ctx, all)
}

func waitAll(ctx context.Context, all []*start) {
	for _, w := range all {
		select {
		case <-w.done:
		case <-ctx.Done():
			return
		}
	}
}
