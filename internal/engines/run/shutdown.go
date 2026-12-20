package run

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Shutting down while a service is still starting.
//
// A start spends its time building or pulling the image, in `docker run`
// and in the readiness probe, and a service is registered only once it
// answers. A Shutdown that only stopped registered services would miss it:
// Nimbus would exit and the container a `docker run` already created would
// run on with nothing left to remove it. Measured with an Azure function
// app whose container had been up less than a second: still Up, image and
// all, after the server had gone.
//
// So Shutdown closes the door first -- no new start begins -- then waits,
// within its context, for the starts already in flight; such a start stops
// waiting for readiness and removes what it made. One that outlasts the
// wait (a slow build or pull) removes its own when it gets there, and can
// still leak if the process exits first: nothing here can reach a
// container that does not exist yet. The vm engine handles booting
// instances the same way.
//
// Every caller whose services must not outlive Nimbus calls this: Azure's
// function apps and container apps, and GCP's Cloud Run services and Cloud
// Functions, each from its cloud's Shutdown after the --persist return.
// Until 2026-12-05 only function apps did, and the other three left a
// service still in its readiness probe Up after Nimbus exited.

// shutdownPoll is how often Shutdown looks for starts still in flight.
const shutdownPoll = 20 * time.Millisecond

// ErrCalledOff is in every error for a start that was right and is no longer
// wanted: Nimbus is stopping, or the service was deleted.
var ErrCalledOff = errors.New("not started")

func errShuttingDown(svc *Service) error {
	return fmt.Errorf("service %s was %w: Nimbus is shutting down", svc.Name, ErrCalledOff)
}

// Shutdown stops every service, with the images Nimbus built for them,
// including any whose start is still in flight.
func (e *Engine) Shutdown(ctx context.Context) {
	e.mu.Lock()
	e.closing = true
	e.mu.Unlock()
	e.waitForStarts(ctx)
	rctx, cancel := removalContext(ctx)
	defer cancel()
	for _, svc := range e.All() {
		e.Stop(rctx, svc)
	}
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

// beginRemoval counts a delete in, so a shutdown waits for it. Unlike a start
// it is never refused.
func (e *Engine) beginRemoval() {
	e.mu.Lock()
	e.starting++
	e.mu.Unlock()
}

// uncancelled is ctx without its cancellation, for a `docker run`. Killing the
// docker client does not stop the daemon, which would make the container after
// the delete that cancelled the start had looked for it.
func (e *Engine) uncancelled(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), e.cfg.StartTimeout)
}

func errDeleted(svc *Service) error {
	return fmt.Errorf("service %s was %w: it was deleted or stopped", svc.Name, ErrCalledOff)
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

// discard undoes a start that finished after shutdown began: its whole
// container group and the image built for it, registered or not.
func (e *Engine) discard(svc *Service) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	e.Stop(ctx, svc)
}

// removalContext is ctx, unless waiting for starts used it up: removing
// services that ARE registered must not fail because a slow build spent
// the budget.
func removalContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() == nil {
		return ctx, func() {}
	}
	return context.WithTimeout(context.Background(), 30*time.Second)
}
