package vm

import (
	"context"
	"fmt"
	"time"
)

// Shutting down while an instance is still booting.
//
// A boot spends most of its time in `docker pull` and `docker run`, and the
// instance is registered only once its container runs. A Shutdown that
// only removed registered instances would miss it, Nimbus would exit, and
// the `docker run` already sent would go on to create a container with
// nothing left to remove it -- the store that knew about it went with the
// process.
//
// So a Shutdown that removes containers (not --persist) closes the door
// first -- no new start begins -- then waits, within its context, for the
// boots already in flight. A boot that finishes after closing began removes
// its own container. One that outlasts the wait (a very slow pull) can
// still leak if the process exits before it finishes; nothing here can
// reach a container that does not exist yet.

// shutdownPoll is how often Shutdown looks for boots still in flight.
const shutdownPoll = 20 * time.Millisecond

func errShuttingDown(i *Instance) error {
	return fmt.Errorf("instance %s was not started: Nimbus is shutting down", i.Name)
}

// beginStart counts a boot in, unless shutdown has begun.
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

// waitForStarts returns once no boot is in flight or ctx is done.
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

// discard undoes a boot that finished after shutdown began.
func (e *Engine) discard(i *Instance) {
	e.closeMetadata(i)
	e.closeSSH(i)
	e.mu.Lock()
	if e.inst[i.ResourceID] == i {
		delete(e.inst, i.ResourceID)
	}
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = e.docker.Remove(ctx, i.Container)
}

// removalContext is ctx, unless waiting for boots used it up: removing
// containers that ARE registered must not fail because a slow pull spent
// the budget.
func removalContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() == nil {
		return ctx, func() {}
	}
	return context.WithTimeout(context.Background(), 30*time.Second)
}
