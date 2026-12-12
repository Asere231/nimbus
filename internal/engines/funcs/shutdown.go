package funcs

import (
	"context"
	"fmt"
	"time"
)

// Shutting down while a function is still starting.
//
// A start spends its time pulling the image, in `docker run` and in the
// readiness probe, and a function is registered only once its container
// answers. Nimbus's shutdown removes a function's containers by LABEL
// (aws.Server.shutdownLambdas, through RemoveOwned), so a start already
// past `docker run` is swept whether or not it is registered -- which is
// why this was not a leak in the ordinary case. Measured 2026-12-10: a
// function whose readiness probe could not succeed had its container
// removed within a second of SIGTERM, with no --persist.
//
// The window that is left is `docker run` ITSELF. The sweep finds nothing,
// and the `docker` CLI child outlives the parent process and goes on to
// create the container -- the same thing that makes an AKS cluster's
// container appear after its Nimbus has gone (CLAUDE.md, 2026-12-06). So
// Shutdown closes the door first -- no new start begins -- then waits,
// within its context, for the starts already in flight; such a start stops
// waiting for readiness and removes what it made.
//
// The run and vm engines have had this since 2026-12-05 and 2026-12-04.
// This engine was the last one without it.

// shutdownPoll is how often Shutdown looks for starts still in flight.
const shutdownPoll = 20 * time.Millisecond

func errShuttingDown(fn *Function) error {
	return fmt.Errorf("function %s was not started: Nimbus is shutting down", fn.Name)
}

// CloseForShutdown stops new starts beginning and waits, within ctx, for
// those in flight. The caller removes the containers afterwards: this
// engine's containers are swept by label rather than from its registry, so
// unlike run.Engine.Shutdown there is nothing here to remove.
//
// Separate from the sweep because --persist must reach neither: a caller
// that keeps its containers keeps the starts in flight too.
func (e *Engine) CloseForShutdown(ctx context.Context) {
	e.mu.Lock()
	e.closing = true
	e.mu.Unlock()
	e.waitForStarts(ctx)
}

// beginStart counts a start in, unless shutdown has begun.
func (e *Engine) beginStart() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return false
	}
	e.starting++
	return true
}

func (e *Engine) endStart() {
	e.mu.Lock()
	e.starting--
	e.mu.Unlock()
}

func (e *Engine) isClosing() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closing
}

// uncancelled is ctx without its cancellation, for a `docker run`: killing the
// docker client does not stop the daemon making the container.
func (e *Engine) uncancelled(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), e.cfg.StartTimeout)
}

// waitForStarts returns once no start is in flight or ctx is done.
func (e *Engine) waitForStarts(ctx context.Context) {
	t := time.NewTicker(shutdownPoll)
	defer t.Stop()
	for {
		e.mu.Lock()
		n := e.starting
		e.mu.Unlock()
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

// discard undoes a start that finished after shutdown began, registered or
// not: the container it made is one nothing else will ever reach.
func (e *Engine) discard(fn *Function) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	e.mu.Lock()
	delete(e.funcs, fn.ResourceID)
	e.mu.Unlock()
	_ = e.docker.Remove(ctx, fn.Container)
}
