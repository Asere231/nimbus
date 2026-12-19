package run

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

// Two services started at the same time must be given two host ports.
//
// Measured before this existed, with azurerm 4.81.0 creating two container
// apps in one apply at default parallelism: both `docker run`s asked for
// `-p 127.0.0.1:9500:80` and the second failed with "Bind for
// 127.0.0.1:9500 failed: port is already allocated" -- 2 of 5 applies,
// and on the commit before the FQDN change too. FreePort asks the OS
// whether a port is free, and two starts in flight both hear yes because
// neither container has bound its port yet.
//
// Against the Docker Fake nothing is ever bound, so the bug is not a
// matter of timing here: without a reservation every start gets the base.

// hostPortOf is the single host port a run published.
func hostPortOf(t *testing.T, opts docker.RunOptions) int {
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

func runsSnapshot(f *docker.Fake) []docker.RunOptions {
	var out []docker.RunOptions
	for _, c := range f.Containers() {
		if o, ok := f.RunOptionsFor(c.Name); ok {
			out = append(out, o)
		}
	}
	return out
}

// entering counts calls that have REACHED docker run, before the Fake's
// BlockRun holds them -- which is when a start has already chosen its port.
type entering struct {
	*docker.Fake
	n atomic.Int32
}

func (c *entering) Run(ctx context.Context, opts docker.RunOptions) (string, error) {
	c.n.Add(1)
	return c.Fake.Run(ctx, opts)
}

func TestTwoServicesStartedAtOnceGetTwoPorts(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images = map[string]bool{"nginx:alpine": true}
	c := &entering{Fake: f}
	e := New(Config{NamePrefix: "nimbus-run", PortBase: 19300, StartTimeout: shortTimeout}, c)
	block := make(chan struct{})
	f.BlockRun = block

	// The first start chooses its port and then waits inside `docker run`,
	// which is exactly where the real race sits: the container has been
	// promised a port and has not bound it. Only THEN does the second start
	// choose. Starting both at the same instant does not test this -- two
	// FreePort probes running together collide on their own net.Listen and
	// the second skips the base by accident, which passed without the fix.
	var wg sync.WaitGroup
	start := func(name string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.Start(context.Background(), &Service{ResourceID: "id-" + name, Name: name, Image: "nginx:alpine"})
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

	runs := runsSnapshot(f)
	if len(runs) != 2 {
		t.Fatalf("started %d containers, want 2", len(runs))
	}
	if a, b := hostPortOf(t, runs[0]), hostPortOf(t, runs[1]); a == b {
		t.Fatalf("two services started at once were both given host port %d", a)
	}
}

const shortTimeout = 300 * time.Millisecond

// One service, as before: the base port.
func TestASingleServiceGetsTheBasePort(t *testing.T) {
	e, f := newTestEngine(t)
	_ = e.Start(context.Background(), &Service{ResourceID: "id", Name: "a", Image: "nginx:alpine"})
	if got := hostPortOf(t, f.Runs[0]); got != 19300 {
		t.Errorf("a single service got port %d, want the base 19300", got)
	}
}

// A port is held while its service runs and given back when it stops: a
// reservation never released would walk every later start up the range,
// and the range is finite.
func TestAPortIsReleasedAfterAFailedStartAndAfterForget(t *testing.T) {
	e, f := newTestEngine(t)
	ctx := context.Background()

	// The readiness probe cannot succeed against the Fake, so this start
	// fails -- and must give its port back.
	_ = e.Start(ctx, &Service{ResourceID: "id-1", Name: "one", Image: "nginx:alpine"})
	_ = f.Remove(ctx, f.Runs[0].Name)
	_ = e.Start(ctx, &Service{ResourceID: "id-2", Name: "two", Image: "nginx:alpine"})
	if got := hostPortOf(t, f.Runs[1]); got != 19300 {
		t.Errorf("after a failed start the next one got %d, want 19300 back", got)
	}
	// Its container holds the port as Docker's would; what is under test
	// is the engine's reservation, so it goes.
	_ = f.Remove(ctx, f.Runs[1].Name)

	// A RUNNING service holds its port, replicas included...
	e.Put(&Service{ResourceID: "id-running", Name: "running", Port: 19300,
		Extra: []Replica{{Port: 19301}}})
	_ = e.Start(ctx, &Service{ResourceID: "id-3", Name: "three", Image: "nginx:alpine"})
	if got := hostPortOf(t, f.Runs[2]); got != 19302 {
		t.Errorf("a start beside a running service and its replica got %d, want 19302", got)
	}
	_ = f.Remove(ctx, f.Runs[2].Name)
	// ...until it is forgotten.
	e.Forget("id-running")
	_ = e.Start(ctx, &Service{ResourceID: "id-4", Name: "four", Image: "nginx:alpine"})
	if got := hostPortOf(t, f.Runs[3]); got != 19300 {
		t.Errorf("after Forget the next start got %d, want 19300 back", got)
	}
}

// After a restart, a service adopted by Reattach holds the port its
// container publishes, so a new service is not handed the same one.
func TestAReattachedServiceKeepsItsPort(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images = map[string]bool{"nginx:alpine": true}
	ctx := context.Background()
	if _, err := f.Run(ctx, docker.RunOptions{
		Name: "nimbus-run-old", Image: "nginx:alpine",
		Ports: map[string]string{"127.0.0.1:19300": "8080"},
		Labels: map[string]string{docker.LabelService: "old",
			docker.LabelResource: "id-old", docker.LabelRole: "service"},
	}); err != nil {
		t.Fatal(err)
	}
	e := New(Config{NamePrefix: "nimbus-run", PortBase: 19300, StartTimeout: shortTimeout}, f)
	e.Reattach(ctx, func(string) bool { return true })

	_ = e.Start(ctx, &Service{ResourceID: "id-new", Name: "new", Image: "nginx:alpine"})
	o, ok := f.RunOptionsFor(replicaName("nimbus-run", &Service{ResourceID: "id-new", Name: "new"}, 0))
	if !ok {
		t.Fatal("the new service was not started")
	}
	if got := hostPortOf(t, o); got != 19301 {
		t.Errorf("a new service beside an adopted one on 19300 got %d, want 19301", got)
	}
}

// Between Nimbus judging a port free and `docker run` binding it, something
// else may take it. Docker then refuses the publish, and the start is
// retried on the next free port.
func TestAStartIsRetriedOnceWhenDockerSaysThePortIsTaken(t *testing.T) {
	e, f := newTestEngine(t)
	f.FailRunNext = []error{errors.New("docker: Error response from daemon: driver failed programming " +
		"external connectivity: Bind for 127.0.0.1:19300 failed: port is already allocated")}
	_ = e.Start(context.Background(), &Service{ResourceID: "id", Name: "a", Image: "nginx:alpine"})
	if len(f.Runs) != 1 {
		t.Fatalf("after one refused publish %d containers were started, want 1 (retried)", len(f.Runs))
	}
	if got := hostPortOf(t, f.Runs[0]); got == 19300 {
		t.Errorf("the retry asked for the same port %d again", got)
	}
}

// Only a TAKEN PORT is retried, and at most five tries in all: anything
// else is a real failure the caller must see, and five refusals in a row
// say something is wrong beyond a race.
func TestOnlyATakenPortIsRetriedAtMostFiveTimes(t *testing.T) {
	for _, tc := range []struct {
		name string
		errs []error
	}{
		{"other error", []error{errors.New("docker: no such image")}},
		{"taken five times", []error{
			errors.New("listen tcp4 127.0.0.1:19300: bind: address already in use"),
			errors.New("listen tcp4 127.0.0.1:19301: bind: address already in use"),
			errors.New("listen tcp4 127.0.0.1:19302: bind: address already in use"),
			errors.New("listen tcp4 127.0.0.1:19303: bind: address already in use"),
			errors.New("listen tcp4 127.0.0.1:19304: bind: address already in use"),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := newTestEngine(t)
			f.FailRunNext = tc.errs
			err := e.Start(context.Background(), &Service{ResourceID: "id", Name: "a", Image: "nginx:alpine"})
			if err == nil || !strings.Contains(err.Error(), "starting the service container") {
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
func TestAServiceIsStartedOnItsFifthTry(t *testing.T) {
	e, f := newTestEngine(t)
	f.FailRunNext = []error{
		errors.New("listen tcp4 127.0.0.1:19300: bind: address already in use"),
		errors.New("listen tcp4 127.0.0.1:19301: bind: address already in use"),
		errors.New("listen tcp4 127.0.0.1:19302: bind: address already in use"),
		errors.New("listen tcp4 127.0.0.1:19303: bind: address already in use"),
	}
	_ = e.Start(context.Background(), &Service{ResourceID: "id", Name: "a", Image: "nginx:alpine"})
	if len(f.Runs) != 1 || len(f.FailRunNext) != 0 {
		t.Fatalf("after four refused publishes %d containers were started and %d refusals were left, want 1 and 0", len(f.Runs), len(f.FailRunNext))
	}
	if got := hostPortOf(t, f.Runs[0]); got < 19304 {
		t.Errorf("the fifth try asked for port %d, which was refused before", got)
	}
}
