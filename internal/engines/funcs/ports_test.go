package funcs

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Two functions started close together must be given two host ports.
//
// Measured before this existed, against a scratch server with aws-cli
// 1.40.33: four `aws lambda create-function` calls 150 ms apart, and two
// of them failed with "Bind for 127.0.0.1:9102 failed: port is already
// allocated". docker.FreePort asks the OS whether a port is free, and a
// port promised to a container still inside `docker run` has not been
// bound yet -- the container-app port clash, one engine over. Against the
// Docker Fake nothing is ever bound, so without a reservation every start
// gets the base.

func fnHostPort(t *testing.T, opts docker.RunOptions) int {
	t.Helper()
	for host := range opts.Ports {
		_, p, _ := strings.Cut(host, ":")
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatalf("unreadable host port %q", host)
		}
		return n
	}
	t.Fatalf("no port published: %v", opts.Ports)
	return 0
}

// enteringRuns counts calls that have REACHED docker run, before the Fake's
// BlockRun holds them -- which is when a start has already chosen its port.
type enteringRuns struct {
	*docker.Fake
	n atomic.Int32
}

func (c *enteringRuns) Run(ctx context.Context, opts docker.RunOptions) (string, error) {
	c.n.Add(1)
	return c.Fake.Run(ctx, opts)
}

func newPortEngine(t *testing.T, d docker.Client) *Engine {
	t.Helper()
	return New(Config{NamePrefix: "nimbus-lambda", PortBase: 19400,
		StartTimeout: 50 * time.Millisecond, Dir: t.TempDir()}, d)
}

func TestTwoFunctionsStartedTogetherGetTwoPorts(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["img"] = true
	c := &enteringRuns{Fake: f}
	e := newPortEngine(t, c)
	block := make(chan struct{})
	f.BlockRun = block

	// The first start chooses its port and then waits inside `docker run`,
	// which is where the real race sits. Only THEN does the second choose:
	// two starts at the same instant collide on their own net.Listen
	// probes and skip the base by accident, which passes without the fix.
	var wg sync.WaitGroup
	start := func(name string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.Start(context.Background(), &Function{ResourceID: "arn:" + name,
				Name: name, Image: "img", Dir: t.TempDir()})
		}()
	}
	waitEntered := func(n int32) {
		deadline := time.Now().Add(10 * time.Second)
		for c.n.Load() < n {
			if time.Now().After(deadline) {
				t.Fatalf("only %d of %d starts reached docker run", c.n.Load(), n)
			}
			time.Sleep(time.Millisecond)
		}
	}
	start("a")
	waitEntered(1)
	start("b")
	waitEntered(2)
	close(block)
	wg.Wait()

	var ports []int
	for _, ct := range f.Containers() {
		if o, ok := f.RunOptionsFor(ct.Name); ok {
			ports = append(ports, fnHostPort(t, o))
		}
	}
	if len(ports) != 2 {
		t.Fatalf("started %d containers, want 2", len(ports))
	}
	if ports[0] == ports[1] {
		t.Fatalf("two functions started together were both given host port %d", ports[0])
	}
}

// A REGISTERED function holds its port -- after a restart that is how a
// reattached one keeps a new start off it -- and a failed start gives its
// reservation back, or every later start walks up the range.
func TestAFunctionPortIsHeldWhileRegisteredAndReleasedAfterAFailedStart(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["img"] = true
	e := newPortEngine(t, f)
	ctx := context.Background()

	// The readiness probe cannot succeed against the Fake, so this fails.
	// Its container is kept for `docker logs`, and holds its port as Docker
	// does, so it is removed here: what is under test is the ENGINE giving
	// its reservation back, which a container still publishing the port
	// would hide.
	_ = e.Start(ctx, &Function{ResourceID: "arn:one", Name: "one", Image: "img", Dir: t.TempDir()})
	_ = f.Remove(ctx, f.Runs[0].Name)
	_ = e.Start(ctx, &Function{ResourceID: "arn:two", Name: "two", Image: "img", Dir: t.TempDir()})
	_ = f.Remove(ctx, f.Runs[1].Name)
	if got := fnHostPort(t, f.Runs[1]); got != 19400 {
		t.Errorf("after a failed start the next one got %d, want 19400 back", got)
	}

	e.Put(&Function{ResourceID: "arn:running", Name: "running", Port: 19400})
	_ = e.Start(ctx, &Function{ResourceID: "arn:three", Name: "three", Image: "img", Dir: t.TempDir()})
	if got := fnHostPort(t, f.Runs[2]); got != 19401 {
		t.Errorf("a start beside a registered function on 19400 got %d, want 19401", got)
	}
	_ = f.Remove(ctx, f.Runs[2].Name)
	e.Forget("arn:running")
	_ = e.Start(ctx, &Function{ResourceID: "arn:four", Name: "four", Image: "img", Dir: t.TempDir()})
	if got := fnHostPort(t, f.Runs[3]); got != 19400 {
		t.Errorf("after Forget the next start got %d, want 19400 back", got)
	}
}

// Something outside Nimbus can still bind a port between the OS check and
// `docker run`. Docker then refuses the publish, and the start is retried
// ONCE on the next free port -- with the CREATED container the refusal left
// behind removed first, since the retry reuses its name.
func TestAFunctionStartIsRetriedOnceWhenDockerSaysThePortIsTaken(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["img"] = true
	e := newPortEngine(t, f)
	f.FailRunNext = []error{errors.New("docker: Error response from daemon: driver failed programming " +
		"external connectivity: Bind for 127.0.0.1:19400 failed: port is already allocated")}
	_ = e.Start(context.Background(), &Function{ResourceID: "arn:a", Name: "a", Image: "img", Dir: t.TempDir()})
	if len(f.Runs) != 1 {
		t.Fatalf("after one refused publish %d containers were started, want 1 (retried)", len(f.Runs))
	}
	if got := fnHostPort(t, f.Runs[0]); got == 19400 {
		t.Errorf("the retry asked for the same port %d again", got)
	}
}

// Only a taken port is retried, and at most five tries in all.
func TestOnlyATakenFunctionPortIsRetriedAtMostFiveTimes(t *testing.T) {
	for _, tc := range []struct {
		name string
		errs []error
	}{
		{"other error", []error{errors.New("docker: no such image")}},
		{"taken five times", []error{
			errors.New("listen tcp4 127.0.0.1:19400: bind: address already in use"),
			errors.New("listen tcp4 127.0.0.1:19401: bind: address already in use"),
			errors.New("listen tcp4 127.0.0.1:19402: bind: address already in use"),
			errors.New("listen tcp4 127.0.0.1:19403: bind: address already in use"),
			errors.New("listen tcp4 127.0.0.1:19404: bind: address already in use"),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := docker.NewFakeFor(t)
			f.Images["img"] = true
			e := newPortEngine(t, f)
			f.FailRunNext = tc.errs
			err := e.Start(context.Background(), &Function{ResourceID: "arn:a", Name: "a", Image: "img", Dir: t.TempDir()})
			if err == nil || !strings.Contains(err.Error(), "starting the function container") {
				t.Fatalf("err = %v, want the docker failure", err)
			}
			if len(f.Runs) != 0 {
				t.Errorf("%d containers started, want none", len(f.Runs))
			}
			if len(f.FailRunNext) != 0 {
				t.Errorf("not every expected attempt was made: %d errors left", len(f.FailRunNext))
			}
		})
	}
}

// Four refusals in a row are still a race another process is winning, and
// the fifth try starts it: measured 2026-12-18, eight test processes per
// cloud at once lost a port to each other twice in a row, which one retry
// turned into a failed start.
func TestAFunctionIsStartedOnItsFifthTry(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["img"] = true
	e := newPortEngine(t, f)
	f.FailRunNext = []error{
		errors.New("listen tcp4 127.0.0.1:19400: bind: address already in use"),
		errors.New("listen tcp4 127.0.0.1:19401: bind: address already in use"),
		errors.New("listen tcp4 127.0.0.1:19402: bind: address already in use"),
		errors.New("listen tcp4 127.0.0.1:19403: bind: address already in use"),
	}
	_ = e.Start(context.Background(), &Function{ResourceID: "arn:a", Name: "a", Image: "img", Dir: t.TempDir()})
	if len(f.Runs) != 1 || len(f.FailRunNext) != 0 {
		t.Fatalf("after four refused publishes %d containers were started and %d refusals were left, want 1 and 0", len(f.Runs), len(f.FailRunNext))
	}
	if got := fnHostPort(t, f.Runs[0]); got < 19404 {
		t.Errorf("the fifth try asked for port %d, which was refused before", got)
	}
}
