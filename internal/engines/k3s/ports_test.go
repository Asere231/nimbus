package k3s

import (
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Two clusters created back to back must be given two API ports.
//
// Measured before this existed, against a scratch server with az 2.90.0:
// two AKS clusters PUT 100 ms apart were both handed 6443, because
// NewCluster asked docker.FreePort and the first cluster's container had
// not bound its port yet -- so the second failed with "listen tcp4
// 127.0.0.1:6443: bind: address already in use". NewCluster already
// REGISTERS the cluster with its port at the moment it chooses one, so the
// fix is to skip every registered cluster's port in the same locked step:
// the registration is the reservation. Against the Docker Fake nothing is
// ever bound, so without that every cluster gets the base.
func TestTwoNewClustersGetTwoPorts(t *testing.T) {
	store, err := core.NewStore(core.NewBus(10), "")
	if err != nil {
		t.Fatal(err)
	}
	e := New(Config{Image: "rancher/k3s:test", Timeout: 50 * time.Millisecond,
		PortBase: 16800, NamePrefix: "nimbus-test"}, docker.NewFakeFor(t), store, "azure")

	a, err := e.NewCluster("id-a", "a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.NewCluster("id-b", "b")
	if err != nil {
		t.Fatal(err)
	}
	if a.Port == b.Port {
		t.Fatalf("two clusters were both given API port %d", a.Port)
	}
	if got := e.Get("id-b").Port; got != b.Port {
		t.Errorf("the registry holds port %d for b, the caller was told %d", got, b.Port)
	}

	// A removed cluster gives its port back, or every later create walks
	// up a finite range.
	e.Remove("id-a")
	c, err := e.NewCluster("id-c", "c")
	if err != nil {
		t.Fatal(err)
	}
	if c.Port != a.Port {
		t.Errorf("after removing a cluster on %d the next one got %d, want it back", a.Port, c.Port)
	}
}
