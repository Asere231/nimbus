package funcs

import (
	"context"
	"fmt"
	"strings"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// allocPort hands out a host port at or above the engine's base and
// RESERVES it -- the run engine's allocPort, for the same reason.
//
// docker.FreePort alone asks the OS whether a port is free, and a port
// promised to a container still inside `docker run` has not been bound
// yet. Measured with aws-cli 1.40.33 against a scratch server: four
// `aws lambda create-function` calls 150 ms apart, and two failed with
// "Bind for 127.0.0.1:9102 failed: port is already allocated".
//
// So the choice and the reservation are one step under the engine's lock,
// and a port is skipped when it is reserved by a start in flight, published
// by a registered function (a reattached one included), or refused by the
// OS -- which still catches anything else on the machine.
func (e *Engine) allocPort(base int) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	taken := map[int]bool{}
	for p := range e.reserved {
		taken[p] = true
	}
	for _, fn := range e.funcs {
		taken[fn.Port] = true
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

// releasePorts drops reservations when a Start returns.
func (e *Engine) releasePorts(ports []int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, p := range ports {
		delete(e.reserved, p)
	}
}

// runPublished runs the function's container on a reserved port and
// retries on the next free port when Docker says the port was taken
// anyway, publishTries tries in all -- something outside this process can
// bind it in the instant between the OS check and `docker run`, and no lock
// here can close that. A refused publish leaves the container CREATED, so
// it is removed before a retry reuses the name. The last refusal, or any
// other error, is reported.
func (e *Engine) runPublished(ctx context.Context, held *[]int,
	opts func(port int) docker.RunOptions) (int, error) {

	port, err := e.allocPort(e.cfg.PortBase)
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
// published: "port is already allocated" from Docker Desktop's proxy, and
// "address already in use" when the bind itself fails -- which is what the
// k3s and registry collisions measured here reported.
func portTaken(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "port is already allocated") ||
		strings.Contains(msg, "address already in use")
}
