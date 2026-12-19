package azure

import (
	"os"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// Each test process searches for cluster ports in a range of its own, because
// a k3s start cannot retry on another port and the Fake publishes ports as
// Docker does: eight processes searching from one fixed base lost ports to
// each other. See clusterPortBase.
func TestMain(m *testing.M) {
	clusterPortBase = processClusterPortBase()
	os.Exit(m.Run())
}

// processClusterPortBase is 25 ports of this process's own, between 10000
// and 47500, picked by its pid.
func processClusterPortBase() int { return 10000 + os.Getpid()%1500*25 }

func TestATestServerSearchesItsOwnClusterPorts(t *testing.T) {
	if clusterPortBase == DefaultClusterPortBase || clusterPortBase != processClusterPortBase() {
		t.Errorf("test servers look for cluster ports from %d, want this process's %d", clusterPortBase, processClusterPortBase())
	}
	store, _ := core.NewStore(core.NewBus(10), "")
	if got := New(Config{PublicURL: "https://localhost:4701"}, store, core.NewBus(10)).cfg.ClusterPortBase; got != clusterPortBase {
		t.Errorf("a server with no cluster port base looks from %d, want %d", got, clusterPortBase)
	}
}
