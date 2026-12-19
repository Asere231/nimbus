package gcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

func memoryOnlyServer(t *testing.T) *Server {
	t.Helper()
	bus := core.NewBus(10)
	store, _ := core.NewStore(bus, "")
	return New(Config{PublicURL: base}, store, bus)
}

// Two memory-only servers -- two Nimbus processes on one machine, or eight
// copies of a test binary -- must not share a function's code or a cluster's
// webhook kubeconfigs. Until 2026-12-18 both lived under fixed names in the
// system temp directory, and eight test processes deploying the function
// "fn" failed 25 of 40 runs, on main.py and Dockerfile files another process
// had rewritten or removed.
func TestTwoMemoryOnlyServersShareNoFiles(t *testing.T) {
	a, b := memoryOnlyServer(t), memoryOnlyServer(t)
	id := "projects/p/locations/us-central1/functions/fn"
	da, err := a.functionCodeDir(id)
	if err != nil {
		t.Fatal(err)
	}
	db, _ := b.functionCodeDir(id)
	if da == db {
		t.Errorf("both servers put the function's code in %s", da)
	}
	if a.gkeWebhookDir == "" || a.gkeWebhookDir == b.gkeWebhookDir {
		t.Errorf("both servers keep cluster webhooks in %q", a.gkeWebhookDir)
	}
	for _, d := range []string{da, a.gkeWebhookDir} {
		for _, shared := range []string{"nimbus-gcf", "nimbus-gcp"} {
			if strings.HasPrefix(d, filepath.Join(os.TempDir(), shared)) {
				t.Errorf("%s is under the shared %s", d, shared)
			}
		}
	}
	// And a server's own goes with it.
	a.Shutdown(context.Background())
	if _, err := os.Stat(da); !os.IsNotExist(err) {
		t.Errorf("the function code outlived its server: %v", err)
	}
	if _, err := os.Stat(db); err != nil {
		t.Errorf("one server's shutdown took the other's code: %v", err)
	}
	b.Shutdown(context.Background())
}
