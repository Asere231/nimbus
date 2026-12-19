package run

import (
	"context"
	"fmt"
	"strings"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// allocPort hands out a host port at or above base and RESERVES it.
//
// docker.FreePort alone asks the OS whether a port is free, and a port
// promised to a container that is still inside `docker run` has not been
// bound yet -- so two starts in flight both heard "9500 is free", and the
// second container failed with "port is already allocated". Measured with
// azurerm creating two container apps in one apply at default parallelism:
// 2 applies in 5 failed that way.
//
// So the choice and the reservation are one step under the engine's lock,
// and a port is skipped when it is reserved by a start still in flight,
// published by a service already registered (every replica's port
// included), or refused by the OS -- which still catches anything else on
// the machine. Reservations live in memory only: after a restart Reattach
// registers what is running, and its ports are skipped from then on.
func (e *Engine) allocPort(base int) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	taken := map[int]bool{}
	for p := range e.reserved {
		taken[p] = true
	}
	for _, svc := range e.svcs {
		taken[svc.Port] = true
		for _, rep := range svc.Extra {
			taken[rep.Port] = true
		}
	}
	for port := base; port < base+500; port++ {
		if taken[port] || !docker.PortFree(port) {
			continue
		}
		e.reserved[port] = true
		return port, nil
	}
	return 0, fmt.Errorf("no free port found between %d and %d", base, base+500)
}

// releasePorts drops reservations. Start releases everything it was
// promised when it returns: on success the registered service's own ports
// cover them from then on, and on failure nothing should keep them.
func (e *Engine) releasePorts(ports []int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, p := range ports {
		delete(e.reserved, p)
	}
}

// runPublished runs one container that publishes a single host port,
// allocated from base, and retries on the next free port when Docker says
// the port was taken anyway, publishTries tries in all.
//
// The reservation covers Nimbus's own starts. Something else on the
// machine -- another engine, another program -- can still bind a port in
// the instant between the OS check and `docker run`, and that is a race no
// lock in this process can close. A few retries are the cheap answer; the
// last refusal is reported, because a port range that keeps losing is a
// problem somebody should see. Any other error is reported at once.
//
// A refused port stays reserved until the start returns, so a retry
// cannot be handed it again. A `docker run` whose publish failed leaves
// the container CREATED, so it is removed before the retry reuses the name.
func (e *Engine) runPublished(ctx context.Context, base int, held *[]int,
	opts func(port int) docker.RunOptions) (int, error) {

	port, err := e.allocPort(base)
	if err != nil {
		return 0, err
	}
	*held = append(*held, port)
	ctx, cancel := e.uncancelled(ctx)
	defer cancel()
	o := opts(port)
	_, err = e.docker.Run(ctx, o)
	if err == nil || !portTaken(err) {
		return port, err
	}
	for try := 2; try <= publishTries; try++ {
		_ = e.docker.Remove(ctx, o.Name)
		port, err = e.allocPort(port + 1)
		if err != nil {
			return 0, err
		}
		*held = append(*held, port)
		o = opts(port)
		_, err = e.docker.Run(ctx, o)
		if err == nil || !portTaken(err) {
			return port, err
		}
	}
	return port, err
}

// publishTries is how many ports a start tries before it reports a taken
// port. It was two -- one retry -- until 2026-12-18, when eight test
// processes per cloud at once, each allocating from the same bases, lost a
// port to another twice in a row and failed starts nothing was wrong with.
// Two Nimbus processes on one machine meet the same race. Five refusals in
// a row are still reported, because a range that keeps losing is a problem
// somebody should see.
const publishTries = 5

// portTaken reports whether a docker error says the host port could not be
// published. Docker Desktop says "port is already allocated"; Docker Engine
// can surface the bind itself as "address already in use".
func portTaken(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "port is already allocated") ||
		strings.Contains(msg, "address already in use")
}
