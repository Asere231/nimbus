package vm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// The shutdown of a Nimbus that was not asked to --persist must leave no
// instance container behind -- including one whose boot was still in
// docker run when the signal came. Measured before this existed: a SIGTERM
// left an EC2, a GCE and an Azure instance all running, orphaned, since
// the store that knew about them went with the process.

func instanceContainers(f *docker.Fake) []string {
	var out []string
	for _, c := range f.Containers() {
		if c.Labels[docker.LabelRole] == "instance" {
			out = append(out, c.Name)
		}
	}
	return out
}

// waitStarting waits until n starts are inside Start.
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

// A boot held in docker run when shutdown arrives: Shutdown WAITS for it
// rather than returning while it is still about to create a container --
// the process exits as soon as Shutdown returns, and a `docker run` already
// sent goes on to create its container with nobody left to remove it.
func TestShutdownWaitsForABootInFlightAndLeavesNoContainer(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["alpine:3.20"] = true
	f.BlockRun = make(chan struct{})
	e := New(Config{NamePrefix: "nimbus-test-vm"}, f)
	ctx := context.Background()

	started := make(chan error, 1)
	go func() { started <- e.Start(ctx, inst()) }()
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
		t.Fatal("Shutdown returned while a boot was still in docker run")
	case <-time.After(200 * time.Millisecond):
	}
	close(f.BlockRun)
	<-shut

	if err := <-started; err == nil {
		t.Error("a boot interrupted by shutdown reported success")
	}
	if left := instanceContainers(f); len(left) != 0 {
		t.Errorf("containers left after shutdown: %v", left)
	}
}

// A boot that outlasts Shutdown's time budget -- a very slow pull -- cannot
// be waited for. When it does finish, it must remove its own container
// rather than leave one nothing will ever clean up.
func TestABootThatOutlastsShutdownRemovesItsOwnContainer(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["alpine:3.20"] = true
	f.BlockRun = make(chan struct{})
	e := New(Config{NamePrefix: "nimbus-test-vm"}, f)
	ctx := context.Background()

	started := make(chan error, 1)
	go func() { started <- e.Start(ctx, inst()) }()
	waitStarting(t, e, 1)

	sctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	e.Shutdown(sctx)
	cancel()
	close(f.BlockRun)

	err := <-started
	if err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("the late boot = %v, want an error saying Nimbus is shutting down", err)
	}
	if left := instanceContainers(f); len(left) != 0 {
		t.Errorf("the late boot left its container: %v", left)
	}
	if e.Get(inst().ResourceID) != nil {
		t.Error("the late boot is still registered")
	}
}

// After shutdown has begun, nothing new boots.
func TestAStartAfterShutdownIsRefused(t *testing.T) {
	e, f := testEngine(t)
	e.Shutdown(context.Background())
	err := e.Start(context.Background(), inst())
	if err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("a start after shutdown = %v, want it refused", err)
	}
	if len(f.Runs) != 0 {
		t.Errorf("ran %d containers after shutdown", len(f.Runs))
	}
}

// Shutdown closes each instance's SSH listener, not only its container.
func TestShutdownClosesEveryInstancesSSHListener(t *testing.T) {
	x := newSSHFixture(t)
	i := inst()
	if err := x.e.Start(context.Background(), i); err != nil {
		t.Fatal(err)
	}
	port := i.SSHPort
	x.e.Shutdown(context.Background())
	if c, err := dialLocal(port); err == nil {
		c.Close()
		t.Errorf("SSH still listening on %d after shutdown", port)
	}
}
