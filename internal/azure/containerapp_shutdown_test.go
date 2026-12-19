package azure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// A container app still STARTING when Nimbus shuts down leaves nothing
// behind.
//
// Measured 2026-12-05 with azurerm 4.x against a scratch server without
// --persist: an azurerm_container_app whose ingress targets a port the
// image does not listen on stays in the readiness probe, and a SIGTERM
// while it was there left `nimbus-aca-slow-...` Up after Nimbus had
// exited. The run engine registers a service only once it answers, and
// Shutdown stopped registered services one by one, so a start in flight
// was in nobody's list. Function apps had the same gap and were fixed by
// calling the engine's own Shutdown, which closes the door, waits for
// starts in flight and makes a late one remove what it made; container
// apps now go through it too.

// enteredFake is the Docker Fake, reporting each Run as it is ENTERED --
// before BlockRun holds it -- so a test knows a start is in flight rather
// than guessing from timing.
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

func TestAContainerAppStillStartingAtShutdownLeavesNothing(t *testing.T) {
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 2 * time.Second}, store, bus)
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	f.BlockRun = make(chan struct{})
	ef := enteredFake{Fake: f, entered: make(chan string, 8)}
	s.useDocker(ef)

	svc := &run.Service{
		ResourceID:    "/subscriptions/0/resourceGroups/rg/providers/Microsoft.App/containerApps/slow",
		Name:          "slow",
		Image:         "nginx:alpine",
		ContainerPort: 80,
	}
	store.Put(&core.Resource{Cloud: "azure", ID: svc.ResourceID, Body: []byte(`{}`)})
	started := make(chan error, 1)
	go func() { started <- s.apps.Start(context.Background(), svc) }()
	select {
	case <-ef.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the start never reached docker run")
	}

	shut := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.Shutdown(ctx)
		close(shut)
	}()
	// Shutdown must WAIT for the start in flight: returning now is the
	// process exiting while `docker run` is about to create a container
	// nothing will remove.
	select {
	case <-shut:
		t.Fatal("Shutdown returned while a container app was still in docker run")
	case <-time.After(200 * time.Millisecond):
	}
	close(f.BlockRun)
	select {
	case <-shut:
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown did not return once the start in flight had finished")
	}

	if err := <-started; err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("the interrupted start = %v, want an error saying Nimbus is shutting down", err)
	}
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left when Shutdown returned: %v", left)
	}
}

// After Shutdown, a container app cannot start at all: the engine is
// closed, so nothing a late request asks for can outlive the process.
func TestAContainerAppCannotStartAfterShutdown(t *testing.T) {
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 2 * time.Second}, store, bus)
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	s.useDocker(f)
	s.Shutdown(context.Background())

	err := s.apps.Start(context.Background(), &run.Service{
		ResourceID: "/subscriptions/0/resourceGroups/rg/providers/Microsoft.App/containerApps/late",
		Name:       "late", Image: "nginx:alpine", ContainerPort: 80,
	})
	if err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("a start after Shutdown = %v, want it refused", err)
	}
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("a start after Shutdown left %v", left)
	}
}
