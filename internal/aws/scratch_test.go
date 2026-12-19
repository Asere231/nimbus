package aws

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// Two memory-only servers must not share EKS webhook kubeconfigs: they were
// in $TMPDIR/nimbus-aws/eks-webhooks for every Nimbus on the machine, so a
// cluster deleted in one removed the files another's same-named cluster had
// mounted. See core/scratch.go.
func TestTwoMemoryOnlyServersShareNoWebhooks(t *testing.T) {
	mk := func() *Server {
		bus := core.NewBus(10)
		store, _ := core.NewStore(bus, "")
		return New(Config{}, store, bus)
	}
	a, b := mk(), mk()
	if a.webhookDir == "" || a.webhookDir == b.webhookDir {
		t.Errorf("both servers keep cluster webhooks in %q", a.webhookDir)
	}
	if strings.HasPrefix(a.webhookDir, filepath.Join(os.TempDir(), "nimbus-aws")) {
		t.Errorf("%s is under the shared nimbus-aws", a.webhookDir)
	}
	a.Shutdown(context.Background())
	if _, err := os.Stat(a.webhookDir); !os.IsNotExist(err) {
		t.Errorf("the webhooks outlived their server: %v", err)
	}
	if _, err := os.Stat(b.webhookDir); err != nil {
		t.Errorf("one server's shutdown took the other's: %v", err)
	}
	b.Shutdown(context.Background())
}
