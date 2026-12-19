package azure

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Two container apps created in one apply must be given two host ports.
//
// Measured with azurerm 4.81.0 at default parallelism, two apps in two
// environments: both `docker run`s asked for `-p 127.0.0.1:9500:80` and the
// second failed with "Bind for 127.0.0.1:9500 failed: port is already
// allocated" in 2 of 5 applies. Through ARM, so the wiring is covered and
// not only the engine: the second app's PUT arrives while the first app's
// container has been promised its port and is still inside `docker run`.

// runEntering counts runs that have REACHED docker run -- the moment a
// start has already chosen its port -- and records the host ports asked
// for, so the assertion does not depend on a container that a failed
// readiness probe may already have removed.
type runEntering struct {
	*docker.Fake
	n     atomic.Int32
	mu    sync.Mutex
	hosts []string
}

func (c *runEntering) Run(ctx context.Context, opts docker.RunOptions) (string, error) {
	c.mu.Lock()
	for h := range opts.Ports {
		c.hosts = append(c.hosts, h)
	}
	c.mu.Unlock()
	c.n.Add(1)
	return c.Fake.Run(ctx, opts)
}

func TestTwoContainerAppsCreatedTogetherGetTwoPorts(t *testing.T) {
	s, _ := fqdnServer(t, "")
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	c := &runEntering{Fake: f}
	s.useDocker(c)
	block := make(chan struct{})
	f.BlockRun = block
	defer func() {
		select {
		case <-block:
		default:
			close(block)
		}
	}()

	waitEntered := func(n int32) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for c.n.Load() < n {
			if time.Now().After(deadline) {
				t.Fatalf("only %d of %d app containers reached docker run", c.n.Load(), n)
			}
			time.Sleep(time.Millisecond)
		}
	}

	sput(t, s, "/subscriptions/"+DefaultSubscriptionID+"/resourceGroups/rg-us", map[string]any{"location": "eastus"})
	sput(t, s, "/subscriptions/"+DefaultSubscriptionID+"/resourceGroups/rg-eu", map[string]any{"location": "westeurope"})
	sput(t, s, fqdnEnvPath("rg-us", "cae"), map[string]any{"location": "eastus"})
	sput(t, s, fqdnEnvPath("rg-eu", "cae"), map[string]any{"location": "westeurope"})

	sput(t, s, fqdnAppPath("rg-us", "web"), fqdnAppBody(fqdnEnvPath("rg-us", "cae")))
	waitEntered(1)
	sput(t, s, fqdnAppPath("rg-eu", "web"), fqdnAppBody(fqdnEnvPath("rg-eu", "cae")))
	waitEntered(2)
	close(block)

	c.mu.Lock()
	hosts := append([]string(nil), c.hosts...)
	c.mu.Unlock()
	if len(hosts) != 2 {
		t.Fatalf("published %d host ports for two apps, want 2: %v", len(hosts), hosts)
	}
	if hosts[0] == hosts[1] {
		t.Fatalf("two container apps created together were both given %s", hosts[0])
	}
	for _, h := range hosts {
		if !strings.HasPrefix(h, "127.0.0.1:") {
			t.Errorf("host port %q is not on loopback", h)
		}
	}
}
