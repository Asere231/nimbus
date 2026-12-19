package run

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Shutting down a run engine whose services must not outlive Nimbus.
//
// Measured before this existed, with Azure's function apps: a SIGTERM on a
// server without --persist left the function app's container Up and its
// 3.19 GB built image behind -- and so did one whose container had been up
// less than a second, still short of ready and so not yet registered.

const fnImage = "nimbus-fnapp-app-abc12345:latest"

func newShutdownEngine(t *testing.T) (*Engine, *docker.Fake) {
	t.Helper()
	f := docker.NewFakeFor(t)
	// Long, so a start that is NOT told about the shutdown would still be
	// in the readiness probe when Shutdown returns -- the probe can never
	// succeed against the Fake.
	return New(Config{NamePrefix: "nimbus-fnapp", Role: "functionapp", StartTimeout: 30 * time.Second}, f), f
}

func fnService() *Service {
	return &Service{ResourceID: "/subscriptions/x/sites/app", Name: "app", Image: fnImage, BuildDir: "/tmp/app-code"}
}

func serviceContainers(f *docker.Fake) []string {
	var out []string
	for _, c := range f.Containers() {
		if c.Labels[docker.LabelRole] == "functionapp" {
			out = append(out, c.Name)
		}
	}
	return out
}

func imagePresent(t *testing.T, f *docker.Fake, tag string) bool {
	t.Helper()
	ok, err := f.ImagePresent(context.Background(), tag)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func waitStarting(t *testing.T, e *Engine, n int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		e.mu.Lock()
		got := e.starting
		e.mu.Unlock()
		if got == n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never saw %d start(s) in flight", n)
}

// A start held in docker run when shutdown arrives: Shutdown WAITS for it,
// and by the time it returns -- which is when the process exits -- the
// start has removed its container and its built image.
func TestShutdownWaitsForAStartInFlightAndLeavesNothing(t *testing.T) {
	e, f := newShutdownEngine(t)
	f.BlockRun = make(chan struct{})
	ctx := context.Background()

	started := make(chan error, 1)
	go func() { started <- e.Start(ctx, fnService()) }()
	waitStarting(t, e, 1)

	shut := make(chan struct{})
	go func() {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		e.Shutdown(sctx)
		close(shut)
	}()
	select {
	case <-shut:
		t.Fatal("Shutdown returned while a start was still in docker run")
	case <-time.After(200 * time.Millisecond):
	}
	close(f.BlockRun)
	select {
	case <-shut:
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown waited out the readiness probe of a service it is throwing away")
	}

	if left := serviceContainers(f); len(left) != 0 {
		t.Errorf("containers left when Shutdown returned: %v", left)
	}
	if imagePresent(t, f, fnImage) {
		t.Errorf("the built image %s was left when Shutdown returned", fnImage)
	}
	if err := <-started; err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("the interrupted start = %v, want an error saying Nimbus is shutting down", err)
	}
}

// A start that outlasts Shutdown's budget cannot be waited for; when it
// does get past docker run it must remove what it made.
func TestAStartThatOutlastsShutdownRemovesItsOwnContainerAndImage(t *testing.T) {
	e, f := newShutdownEngine(t)
	f.BlockRun = make(chan struct{})
	ctx := context.Background()

	started := make(chan error, 1)
	go func() { started <- e.Start(ctx, fnService()) }()
	waitStarting(t, e, 1)

	sctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	e.Shutdown(sctx)
	cancel()
	close(f.BlockRun)

	err := <-started
	if err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("the late start = %v, want an error saying Nimbus is shutting down", err)
	}
	if left := serviceContainers(f); len(left) != 0 {
		t.Errorf("the late start left its container: %v", left)
	}
	if imagePresent(t, f, fnImage) {
		t.Errorf("the late start left its built image %s", fnImage)
	}
	if e.Get(fnService().ResourceID) != nil {
		t.Error("the late start is still registered")
	}
}

// After shutdown has begun, nothing new is built or run.
func TestAServiceStartAfterShutdownIsRefused(t *testing.T) {
	e, f := newShutdownEngine(t)
	e.Shutdown(context.Background())
	err := e.Start(context.Background(), fnService())
	if err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("a start after shutdown = %v, want it refused", err)
	}
	if len(f.Runs) != 0 || len(f.Builds) != 0 {
		t.Errorf("after shutdown: %d runs, %d builds", len(f.Runs), len(f.Builds))
	}
}

// A service that is running goes, with the image Nimbus built for it.
func TestShutdownStopsEveryRegisteredServiceAndItsBuiltImage(t *testing.T) {
	e, f := newShutdownEngine(t)
	ctx := context.Background()
	svc := fnService()
	svc.Container = "nimbus-fnapp-app-abc12345"
	if err := f.Build(ctx, svc.BuildDir, svc.Image); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Run(ctx, docker.RunOptions{Name: svc.Container, Image: svc.Image,
		Labels: map[string]string{docker.LabelRole: "functionapp", docker.LabelResource: svc.ResourceID}}); err != nil {
		t.Fatal(err)
	}
	e.Put(svc)

	e.Shutdown(ctx)
	if left := serviceContainers(f); len(left) != 0 {
		t.Errorf("containers left after shutdown: %v", left)
	}
	if imagePresent(t, f, fnImage) {
		t.Errorf("the built image %s was left after shutdown", fnImage)
	}
	if e.Get(svc.ResourceID) != nil {
		t.Error("the service is still registered after shutdown")
	}
}

// onCancellable arranges for a channel to be closed once a start can be called
// off. waitStarting is not enough for a test about a delete: a start is counted
// a moment BEFORE it is registered as one a delete can cancel, and a delete
// landing between the two finds nothing to call off. CI's -race leg hit that gap
// on 2026-12-18. The engine asks Wanted right after registering, so that is the
// signal. It always answers yes here: a real server answers no for a deleted
// service, which would hide whether the delete itself called the start off.
func onCancellable(e *Engine) <-chan struct{} {
	ready := make(chan struct{})
	var once sync.Once
	e.cfg.Wanted = func(string) bool {
		once.Do(func() { close(ready) })
		return true
	}
	return ready
}

// A delete finds nothing registered for a service still starting, so it has to
// call the start off and wait for what that makes. Measured 2026-12-12: a
// service deleted 0.05 to 0.4 s after its create came up after the delete, and
// stayed up.
func TestADeleteCallsOffAStartInFlight(t *testing.T) {
	e, f := newShutdownEngine(t)
	f.Answer = true
	defer f.Shut()
	f.BlockRun = make(chan struct{})
	svc := &Service{ResourceID: "/subscriptions/x/sites/app", Name: "app", Image: fnImage}
	f.Images[fnImage] = true
	cancellable := onCancellable(e)
	started := make(chan error, 1)
	go func() { started <- e.Start(context.Background(), svc) }()
	select {
	case <-cancellable:
	case <-time.After(5 * time.Second):
		t.Fatal("the start never became one a delete can call off")
	}
	time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
	if err := e.Delete(context.Background(), svc.ResourceID); err != nil {
		t.Fatal(err)
	}
	if err := <-started; err == nil {
		t.Error("the start of a deleted service succeeded")
	}
	if left := serviceContainers(f); len(left) != 0 || e.Get(svc.ResourceID) != nil {
		t.Errorf("left %v", left)
	}
}
