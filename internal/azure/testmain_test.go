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

// processClusterPortBase is 25 ports of this process's own, picked by its pid.
func processClusterPortBase() int { return clusterPortsFor(os.Getpid()) }

// clusterPortsFor picks from 10000 to 47500, leaving out 16800 to 20000: the
// engines' own tests assert exact ports there, in other processes. On
// 2026-12-19 a Windows CI run failed three of them with 19300 already taken.
func clusterPortsFor(pid int) int {
	n := pid % 1372
	if n < 272 {
		return 10000 + n*25
	}
	return 20000 + (n-272)*25
}

func TestClusterPortsKeepOffTheEnginesOwn(t *testing.T) {
	seen := map[int]bool{}
	for pid := 0; pid < 1372; pid++ {
		p := clusterPortsFor(pid)
		if seen[p] || p < 10000 || p+25 > 47500 || p+25 > 16800 && p < 20000 {
			t.Fatalf("pid %d searches from %d", pid, p)
		}
		seen[p] = true
	}
}

func TestATestServerSearchesItsOwnClusterPorts(t *testing.T) {
	if clusterPortBase == DefaultClusterPortBase || clusterPortBase != processClusterPortBase() {
		t.Errorf("test servers look for cluster ports from %d, want this process's %d", clusterPortBase, processClusterPortBase())
	}
	store, _ := core.NewStore(core.NewBus(10), "")
	if got := New(Config{PublicURL: "https://localhost:4701"}, store, core.NewBus(10)).cfg.ClusterPortBase; got != clusterPortBase {
		t.Errorf("a server with no cluster port base looks from %d, want %d", got, clusterPortBase)
	}
}
