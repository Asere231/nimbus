package azure

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// Two memory-only servers must not share AKS webhook kubeconfigs: they were
// in $TMPDIR/nimbus-azure/aks-webhooks for every Nimbus on the machine. See
// core/scratch.go.
func TestTwoMemoryOnlyServersShareNoWebhooks(t *testing.T) {
	mk := func() *Server {
		bus := core.NewBus(10)
		store, _ := core.NewStore(bus, "")
		return New(Config{PublicURL: "https://localhost:4701", EnforceIAM: true, CAFile: "ca.pem"}, store, bus)
	}
	a, b := mk(), mk()
	if a.aksWebhookDir == "" || a.aksWebhookDir == b.aksWebhookDir {
		t.Errorf("both servers keep cluster webhooks in %q (%v)", a.aksWebhookDir, a.aksWebhookErr)
	}
	if strings.HasPrefix(a.aksWebhookDir, filepath.Join(os.TempDir(), "nimbus-azure")) {
		t.Errorf("%s is under the shared nimbus-azure", a.aksWebhookDir)
	}
	a.Shutdown(context.Background())
	if _, err := os.Stat(a.aksWebhookDir); !os.IsNotExist(err) {
		t.Errorf("the webhooks outlived their server: %v", err)
	}
	if _, err := os.Stat(b.aksWebhookDir); err != nil {
		t.Errorf("one server's shutdown took the other's: %v", err)
	}
	b.Shutdown(context.Background())
}
