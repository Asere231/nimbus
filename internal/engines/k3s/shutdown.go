package k3s

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Shutting down while a cluster is still starting, scaling or being deleted.
//
// Measured 2026-12-11 without --persist, on GKE, AKS and EKS alike: a
// SIGTERM 0.1 s after the create left the cluster's container behind, since
// the `docker run` in flight finished after Shutdown had removed whatever
// was there to remove.
//
// So Shutdown closes the door, waits within its context for the work in
// flight, and then removes every cluster. A start that meets the closed door
// gives up on readiness and removes what it made. The vm, run and funcs
// engines do the same; a slow image pull can outlast the wait there too.

// shutdownPoll is how often Shutdown looks for work still in flight.
const shutdownPoll = 20 * time.Millisecond

// discardTimeout bounds removing what a start made after the door closed,
// when that start's own context may already be spent.
const discardTimeout = 30 * time.Second

var errShuttingDown = errors.New("the cluster was not started: Nimbus is shutting down")

var errDeleted = errors.New("the cluster was deleted")

// Shutdown removes every cluster's containers, one still starting included.
// A caller whose containers outlive Nimbus must not call it.
func (e *Engine) Shutdown(ctx context.Context) {
	e.gate.Lock()
	if !e.isClosing() {
		close(e.closing)
	}
	e.gate.Unlock()
	e.waitForWork(ctx)
	if ctx.Err() != nil { // the wait spent it; the rest must still go
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), discardTimeout)
		defer cancel()
	}
	for _, cl := range e.All() {
		e.Stop(ctx, cl)
	}
}

// begin counts a start or a scale of one cluster in, unless shutdown has
// begun or the cluster is not registered, which is what a delete does to it
// first. The work runs on the context returned, which the cluster's delete
// cancels, and ends by calling the function returned.
func (e *Engine) begin(ctx context.Context, id string) (context.Context, func(), error) {
	e.gate.Lock()
	defer e.gate.Unlock()
	if e.isClosing() {
		return nil, nil, errShuttingDown
	}
	if e.clusters.get(id) == nil {
		return nil, nil, errDeleted
	}
	e.working++
	ctx, cancel := context.WithCancel(ctx)
	key, w := strings.ToLower(id), &work{cancel: cancel, done: make(chan struct{})}
	e.inFlight[key] = append(e.inFlight[key], w)
	return ctx, func() {
		cancel()
		e.gate.Lock()
		defer e.gate.Unlock()
		e.working--
		e.inFlight[key] = slices.DeleteFunc(e.inFlight[key], func(o *work) bool { return o == w })
		if len(e.inFlight[key]) == 0 {
			delete(e.inFlight, key)
		}
		close(w.done)
	}, nil
}

// work is one start or scale in flight.
type work struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Changing reports whether a cluster is starting, scaling or being deleted,
// which is when one of its nodes may be a k3s that has only just begun.
func (e *Engine) Changing(id string) bool {
	e.gate.Lock()
	defer e.gate.Unlock()
	return len(e.inFlight[strings.ToLower(id)]) > 0
}

// endWork cancels every start and scale of one cluster and waits, within
// ctx, for them to have ended. The cluster must be unregistered first, so
// that none can begin behind this.
//
// Measured 2026-12-12 on AKS and EKS: a cluster deleted 0.05 s after its
// create left a container in `docker ps -a` as Created, which a normal stop
// of Nimbus did not remove either. The delete had looked for containers
// while the `docker run` that made it was still in flight.
func (e *Engine) endWork(ctx context.Context, id string) {
	e.gate.Lock()
	all := slices.Clone(e.inFlight[strings.ToLower(id)])
	e.gate.Unlock()
	for _, w := range all {
		w.cancel()
	}
	for _, w := range all {
		select {
		case <-w.done:
		case <-ctx.Done():
		}
	}
}

// beginRemoval counts a delete in. Shutdown waits for one but never refuses
// it: removing containers is what both are for.
func (e *Engine) beginRemoval() {
	e.gate.Lock()
	e.working++
	e.gate.Unlock()
}

func (e *Engine) end() {
	e.gate.Lock()
	e.working--
	e.gate.Unlock()
}

func (e *Engine) isClosing() bool {
	select {
	case <-e.closing:
		return true
	default:
		return false
	}
}

func (e *Engine) waitForWork(ctx context.Context) {
	t := time.NewTicker(shutdownPoll)
	defer t.Stop()
	for {
		e.gate.Lock()
		n := e.working
		e.gate.Unlock()
		if n == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// untilClosing is ctx, cancelled as well when shutdown begins.
func (e *Engine) untilClosing(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-e.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}
