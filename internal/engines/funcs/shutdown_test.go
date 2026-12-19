package funcs

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

func shutdownEngine(t *testing.T) (*Engine, *docker.Fake) {
	t.Helper()
	f := docker.NewFakeFor(t)
	// Long, so a start that is NOT told about the shutdown would still be
	// in the readiness probe when the shutdown returns -- the probe can
	// never succeed against the Fake, which publishes no real port.
	return New(Config{NamePrefix: "nimbus-lambda", StartTimeout: 30 * time.Second,
		PortBase: 19000, Dir: t.TempDir()}, f), f
}

func lambdaFunction() *Function {
	return &Function{
		ResourceID: "arn:aws:lambda:us-east-1:000000000000:function:writer",
		Name:       "writer",
		Image:      "public.ecr.aws/lambda/python:3.12",
	}
}

func functionContainers(f *docker.Fake) []string {
	var out []string
	for _, c := range f.Containers() {
		if c.Labels[docker.LabelRole] == "function" {
			out = append(out, c.Name)
		}
	}
	return out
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

// A start still inside `docker run` is the one window the label sweep
// cannot cover: it finds nothing, and the `docker` CLI child outlives this
// process and goes on to create the container. So the shutdown waits for
// it, and the start it interrupts removes what it made.
func TestCloseForShutdownWaitsForAStartInFlight(t *testing.T) {
	e, f := shutdownEngine(t)
	f.BlockRun = make(chan struct{})
	ctx := context.Background()

	started := make(chan error, 1)
	go func() { started <- e.Start(ctx, lambdaFunction()) }()
	waitStarting(t, e, 1)

	shut := make(chan struct{})
	go func() {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		e.CloseForShutdown(sctx)
		close(shut)
	}()
	select {
	case <-shut:
		t.Fatal("the shutdown returned while a start was still in docker run")
	case <-time.After(200 * time.Millisecond):
	}
	close(f.BlockRun)
	select {
	case <-shut:
	case <-time.After(5 * time.Second):
		t.Fatal("the shutdown waited out the readiness probe of a function it is throwing away")
	}

	if left := functionContainers(f); len(left) != 0 {
		t.Errorf("containers left when the shutdown returned: %v", left)
	}
	if err := <-started; err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("the interrupted start = %v, want an error saying Nimbus is shutting down", err)
	}
}

// A start that BEGINS after the door is closed never reaches docker run.
func TestAStartAfterShutdownBeganDoesNothing(t *testing.T) {
	e, f := shutdownEngine(t)
	e.CloseForShutdown(context.Background())

	err := e.Start(context.Background(), lambdaFunction())
	if err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("Start after shutdown = %v, want an error saying Nimbus is shutting down", err)
	}
	if left := functionContainers(f); len(left) != 0 {
		t.Errorf("a start after shutdown made %v", left)
	}
	// And it never reached `docker run` at all. Asserting only that no
	// container is LEFT has no teeth: without the gate the start runs on,
	// the readiness probe sees the closed door, and discard removes what
	// was made -- so the end state is identical and a container was
	// created and destroyed after Nimbus had decided to go. Found by
	// injecting a beginStart whose answer is ignored.
	if len(f.Runs) != 0 {
		t.Errorf("a start after shutdown reached docker run: %d time(s)", len(f.Runs))
	}
}

// onCancellable arranges for a channel to be closed once a start can be called
// off. waitStarting is not enough for a test about a delete: a start is counted
// a moment BEFORE it is registered as one a delete can cancel, and a delete
// landing between the two finds nothing to call off. CI's -race leg hit that gap
// on 2026-12-18. The engine asks Wanted right after registering, so that is the
// signal. It always answers yes here: a real server answers no for a deleted
// function, which would hide whether the delete itself called the start off.
func onCancellable(e *Engine) <-chan struct{} {
	ready := make(chan struct{})
	var once sync.Once
	e.cfg.Wanted = func(string) bool {
		once.Do(func() { close(ready) })
		return true
	}
	return ready
}

// A delete finds nothing registered for a function still starting, so it has
// to call the start off and wait for what that makes. Measured 2026-12-12: a
// function deleted 0.05 to 0.4 s after its create came up after the delete.
func TestADeleteCallsOffAStartInFlight(t *testing.T) {
	e, f := shutdownEngine(t)
	f.Answer = true
	defer f.Shut()
	f.BlockRun = make(chan struct{})
	fn := lambdaFunction()
	cancellable := onCancellable(e)
	started := make(chan error, 1)
	go func() { started <- e.Start(context.Background(), fn) }()
	select {
	case <-cancellable:
	case <-time.After(5 * time.Second):
		t.Fatal("the start never became one a delete can call off")
	}
	time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
	if err := e.Delete(context.Background(), fn.ResourceID); err != nil {
		t.Fatal(err)
	}
	if err := <-started; err == nil {
		t.Error("the start of a deleted function succeeded")
	}
	if left := functionContainers(f); len(left) != 0 || e.Get(fn.ResourceID) != nil {
		t.Errorf("left %v", left)
	}
}
