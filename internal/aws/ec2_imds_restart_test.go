package aws

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// The WIRING, not the engine: a restarted Nimbus adopts the container and
// serves the instance's metadata again on the port the instance recorded
// -- through the cloud's own reattach, which is the call a unit test of the
// engine alone cannot prove is made. The same assertion
// TestARestartServesSSHAgainOnTheRecordedPort makes for SSH, and the same
// reason: vm.Engine.Reattach was once written, unit-tested and called by
// nobody.
//
// Measured 2026-12-10 with aws-cli 1.40.33 against a scratch server, a
// debian:12 instance with an instance profile: before a --persist restart
// the host listened on *:51551 and a request from inside the container
// returned the role name; after it nothing listened on 51551 and the same
// request answered "Network is unreachable", while the instance read
// `running` and nothing said the credential path was dead.
func TestARestartServesInstanceMetadataOnTheRecordedPort(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := newPersistingServer(t, store, bus)
	f := docker.NewFakeFor(t)
	s.UseDocker(f)
	f.Images[DefaultInstanceImage] = true

	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateRunning)

	port := s.metadataPort(id)
	if port == 0 {
		t.Fatal("a running instance recorded no metadata port")
	}
	if code, body := metadataGet(t, port, "instance-id"); code != 200 || body != id {
		t.Fatalf("before the restart: %d %q, want 200 %s", code, body, id)
	}

	// The process goes away; --persist leaves the container running.
	s.vms.Shutdown(context.Background())
	if code, _ := metadataGet(t, port, "instance-id"); code != 0 {
		t.Fatal("the old listener is still up")
	}

	fresh := newPersistingServer(t, store, bus)
	fresh.UseDocker(f)
	fresh.reattach(context.Background())

	if got := fresh.metadataPort(id); got != port {
		t.Errorf("the recorded metadata port moved from %d to %d", port, got)
	}
	if code, body := metadataGet(t, port, "instance-id"); code != 200 || body != id {
		t.Errorf("after the restart, on the recorded port %d: %d %q", port, code, body)
	}
}

func newPersistingServer(t *testing.T, store *core.Store, bus *core.Bus) *Server {
	t.Helper()
	return New(Config{
		PublicURL: "http://localhost:4702", DataDir: t.TempDir(),
		ClusterTimeout: 2 * time.Second,
		KeepClusters:   true, // what --persist sets
	}, store, bus)
}

func metadataGet(t *testing.T, port int, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/latest/meta-data/%s", port, path))
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}
