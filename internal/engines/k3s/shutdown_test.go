package k3s

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// enteredFake reports each Run as it is entered, before BlockRun holds it.
type enteredFake struct {
	*docker.Fake
	entered chan string
}

func (e enteredFake) Run(ctx context.Context, opts docker.RunOptions) (string, error) {
	select {
	case e.entered <- opts.Name:
	default:
	}
	return e.Fake.Run(ctx, opts)
}

func shutdownEngine(t *testing.T) (*Engine, enteredFake) {
	t.Helper()
	store, err := core.NewStore(core.NewBus(10), "")
	if err != nil {
		t.Fatal(err)
	}
	f := enteredFake{Fake: docker.NewFakeFor(t), entered: make(chan string, 4)}
	f.Images["rancher/k3s:test"] = true
	// A minute, so a test that passes did not simply wait it out.
	return New(Config{Image: "rancher/k3s:test", Timeout: time.Minute, PortBase: 16900,
		NamePrefix: "nimbus-test"}, f, store, "gcp"), f
}

func within(t *testing.T, d time.Duration, what string, do func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { do(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s took longer than %s", what, d)
	}
}

func startAsync(t *testing.T, e *Engine) (*Cluster, chan error) {
	t.Helper()
	cl, err := e.NewCluster("id-c", "c")
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 1)
	go func() { errs <- e.Start(context.Background(), cl) }()
	return cl, errs
}

// The measured case: `docker run` is in flight when Nimbus is told to stop.
func TestShutdownRemovesAClusterWhoseContainerIsBeingMade(t *testing.T) {
	e, f := shutdownEngine(t)
	f.BlockRun = make(chan struct{})
	_, errs := startAsync(t, e)
	<-f.entered
	// The caller gives the cluster up as it would on any failure, and
	// Shutdown must not depend on finding it registered.
	e.Remove("id-c")
	time.AfterFunc(30*time.Millisecond, func() { close(f.BlockRun) })
	within(t, 10*time.Second, "Shutdown", func() { e.Shutdown(context.Background()) })
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
	if err := <-errs; !errors.Is(err, errShuttingDown) {
		t.Errorf("Start returned %v, want the shutdown", err)
	}
}

func TestShutdownDoesNotWaitOutReadiness(t *testing.T) {
	e, f := shutdownEngine(t)
	_, errs := startAsync(t, e)
	for i := 0; len(f.Containers()) == 0 && i < 1000; i++ {
		time.Sleep(time.Millisecond)
	}
	within(t, 5*time.Second, "Shutdown", func() { e.Shutdown(context.Background()) })
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
	<-errs
}

func TestNothingStartsAfterShutdown(t *testing.T) {
	e, f := shutdownEngine(t)
	e.Shutdown(context.Background())
	e.Shutdown(context.Background()) // and twice is harmless
	cl, _ := e.NewCluster("id-c", "c")
	if err := e.Start(context.Background(), cl); !errors.Is(err, errShuttingDown) {
		t.Errorf("Start = %v", err)
	}
	if err := e.ScaleAgents(context.Background(), cl, 3); !errors.Is(err, errShuttingDown) {
		t.Errorf("ScaleAgents = %v", err)
	}
	if len(f.Calls) != 0 {
		t.Errorf("docker was asked to %v", f.Calls)
	}
}

// A scale half way through: the agent being made goes too, and no more are.
func TestShutdownRemovesAnAgentBeingMade(t *testing.T) {
	e, f := shutdownEngine(t)
	f.ExecAny = true
	cl, _ := e.NewCluster("id-c", "c")
	if _, err := f.Fake.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: "i"}); err != nil {
		t.Fatal(err)
	}
	f.BlockRun = make(chan struct{})
	errs := make(chan error, 1)
	go func() { errs <- e.ScaleAgents(context.Background(), cl, 4) }()
	<-f.entered
	time.AfterFunc(30*time.Millisecond, func() { close(f.BlockRun) })
	within(t, 10*time.Second, "Shutdown", func() { e.Shutdown(context.Background()) })
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
	if err := <-errs; !errors.Is(err, errShuttingDown) {
		t.Errorf("ScaleAgents = %v", err)
	}
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left once the scale ended: %v", left)
	}
	if len(f.Runs) != 2 { // the server above, and one agent
		t.Errorf("%d agents were started, want the one in flight", len(f.Runs)-1)
	}
}

// A delete in flight has already unregistered its cluster, so only waiting
// for it gets its containers removed before the process goes.
func TestShutdownWaitsForADelete(t *testing.T) {
	e, _ := shutdownEngine(t)
	e.beginRemoval()
	finished := false
	time.AfterFunc(60*time.Millisecond, func() { finished = true; e.end() })
	e.Shutdown(context.Background())
	if !finished {
		t.Error("Shutdown returned with a delete still running")
	}
	e.Shutdown(context.Background())
	e.beginRemoval() // never refused
	e.end()
}

func TestShutdownStillRemovesClustersWhenTheWaitUsedUpItsTime(t *testing.T) {
	e, f := shutdownEngine(t)
	cl, _ := e.NewCluster("id-c", "c")
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: "i"}); err != nil {
		t.Fatal(err)
	}
	e.beginRemoval() // one that never ends
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	e.docker = ctxFake{f.Fake}
	within(t, 5*time.Second, "Shutdown", func() { e.Shutdown(ctx) })
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
}

// ctxFake refuses a removal on a spent context, as the real client does.
type ctxFake struct{ *docker.Fake }

func (c ctxFake) Remove(ctx context.Context, name string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.Fake.Remove(ctx, name)
}

// Cancelling a start or a scale must not cancel a `docker run` under way: the
// daemon finishes it, and the container appears after everyone has looked.
func TestACancelledStartLetsDockerRunFinish(t *testing.T) {
	e, f := shutdownEngine(t)
	f.ExecAny = true
	for _, what := range []string{"start", "scale"} {
		cl, _ := e.NewCluster("id-"+what, what)
		if what == "scale" {
			if _, err := f.Fake.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: "i"}); err != nil {
				t.Fatal(err)
			}
		}
		before := len(f.Containers())
		f.BlockRun = make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		errs := make(chan error, 1)
		go func() {
			if what == "start" {
				errs <- e.Start(ctx, cl)
			} else {
				errs <- e.ScaleAgents(ctx, cl, 4)
			}
		}()
		<-f.entered
		cancel()
		time.Sleep(20 * time.Millisecond)
		close(f.BlockRun)
		if err := <-errs; !errors.Is(err, context.Canceled) {
			t.Errorf("%s = %v, want it cancelled", what, err)
		}
		if made := len(f.Containers()) - before; made != 1 {
			t.Errorf("%s: %d containers made, want the one in flight", what, made)
		}
		f.BlockRun = nil
	}
}

// Delete finds containers no registry mentions, and only this cluster's.
func TestDeleteRemovesContainersAnEarlierNimbusLeft(t *testing.T) {
	e, f := shutdownEngine(t)
	for _, c := range [][3]string{
		{"left-server", "id-c", "server"}, {"left-agent-1", "id-c", "agent"}, {"left-agent-2", "id-c", "agent"},
		{"other-server", "id-d", "server"}, {"not-k3s", "id-c", "service"},
	} {
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: c[0], Image: "i", Labels: map[string]string{
			docker.LabelResource: c[1], docker.LabelRole: c[2]}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Delete(context.Background(), "id-c", "c"); err != nil {
		t.Fatal(err)
	}
	var left, removed []string
	for _, c := range f.Containers() {
		left = append(left, c.Name)
	}
	for _, call := range f.Calls {
		if name, ok := strings.CutPrefix(call, "remove "); ok {
			removed = append(removed, name)
		}
	}
	if strings.Join(left, " ") != "not-k3s other-server" {
		t.Errorf("left %v", left)
	}
	// Agents first: a stop cut short must leave the server.
	if got := strings.Join(removed, " "); !strings.HasPrefix(got, "left-agent-1 left-agent-2 ") {
		t.Errorf("removed in the order %s", got)
	}
	if e.gateWorking() != 0 {
		t.Error("the delete never counted itself out")
	}

	f.Unavailable = true
	if err := e.Delete(context.Background(), "id-d", "d"); !errors.Is(err, docker.ErrUnavailable) {
		t.Errorf("with Docker down Delete = %v, want it said", err)
	}
}

func (e *Engine) gateWorking() int {
	e.gate.Lock()
	defer e.gate.Unlock()
	return e.working
}

// Measured 2026-12-12 on AKS and EKS: a cluster deleted 0.05 s after its
// create left a Created container, because the delete looked for containers
// while the `docker run` making one was still in flight.
func TestADeleteWaitsForTheContainerBeingMade(t *testing.T) {
	for _, what := range []string{"start", "scale"} {
		t.Run(what, func(t *testing.T) {
			e, f := shutdownEngine(t)
			f.ExecAny = true
			cl, _ := e.NewCluster("ID-c", "c")
			other, _ := e.NewCluster("id-other", "other")
			octx, oend, err := e.begin(context.Background(), other.ResourceID)
			if err != nil {
				t.Fatal(err)
			}
			defer oend()
			if what == "scale" {
				if _, err := f.Fake.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: "i",
					Labels: map[string]string{docker.LabelResource: "ID-c", docker.LabelRole: "server"}}); err != nil {
					t.Fatal(err)
				}
			}
			f.BlockRun = make(chan struct{})
			errs := make(chan error, 1)
			go func() {
				if what == "start" {
					errs <- e.Start(context.Background(), cl)
				} else {
					errs <- e.ScaleAgents(context.Background(), cl, 4)
				}
			}()
			<-f.entered
			time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
			within(t, 10*time.Second, "Delete", func() {
				// Another casing, as ARM resolves ids without one.
				if err := e.Delete(context.Background(), "id-C", "c"); err != nil {
					t.Errorf("Delete = %v", err)
				}
			})
			if left := f.Containers(); len(left) != 0 {
				t.Errorf("containers left: %v", left)
			}
			// Already over: the delete waited for it rather than leaving
			// it to make a container afterwards.
			select {
			case err := <-errs:
				if err == nil {
					t.Errorf("the %s of a deleted cluster succeeded", what)
				}
			case <-time.After(time.Second):
				t.Errorf("the delete returned with the %s still going", what)
			}
			if left := f.Containers(); len(left) != 0 {
				t.Errorf("containers left once the %s ended: %v", what, left)
			}
			if octx.Err() != nil {
				t.Error("another cluster's work was cancelled")
			}
			if len(e.inFlight) != 1 {
				t.Errorf("%d clusters still have work in flight, want only the other one", len(e.inFlight))
			}
		})
	}
}

// The provisioning goroutine may not have reached Start when the delete runs.
func TestNothingStartsAfterADelete(t *testing.T) {
	e, f := shutdownEngine(t)
	cl, _ := e.NewCluster("id-c", "c")
	if err := e.Delete(context.Background(), "id-c", "c"); err != nil {
		t.Fatal(err)
	}
	if err := e.Start(context.Background(), cl); !errors.Is(err, errDeleted) {
		t.Errorf("Start = %v", err)
	}
	if err := e.ScaleAgents(context.Background(), cl, 3); !errors.Is(err, errDeleted) {
		t.Errorf("ScaleAgents = %v", err)
	}
	if len(f.Runs) != 0 {
		t.Errorf("%d containers were started", len(f.Runs))
	}
	// The name is free again.
	if again, _ := e.NewCluster("id-c", "c"); again == nil {
		t.Error("the cluster cannot be created again")
	} else if _, end, err := e.begin(context.Background(), "id-c"); err != nil {
		t.Errorf("work on the new cluster: %v", err)
	} else {
		end()
	}
}

// A delete gives up waiting when its own time is spent.
func TestADeleteIsBoundedByItsContext(t *testing.T) {
	e, _ := shutdownEngine(t)
	cl, _ := e.NewCluster("id-c", "c")
	_, end, err := e.begin(context.Background(), cl.ResourceID)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	within(t, 5*time.Second, "Delete", func() { _ = e.Delete(ctx, "id-c", "c") })
}
