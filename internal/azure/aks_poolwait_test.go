package azure

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// A node pool must not read Succeeded until its nodes have JOINED.
//
// Measured on 2026-12-11 against AKS with azurerm 4.x: scaling the default
// pool from 3 to 5 nodes, `terraform apply` finished at +3.8 s with 3 of 5
// nodes registered and all 5 Ready at +6.3 s; adding a second pool of 2,
// Terraform reported "Creation complete after 1s" with neither new node
// registered, and both were Ready at +5.1 s. The pool's Provision started
// the agent containers and returned without waiting -- unlike the cluster's
// own create, which waits for every node and was measured honest.
func TestANodePoolIsNotSucceededUntilItsNodesJoin(t *testing.T) {
	srv, az, f := newAKSTestServer(t)
	f.ExecAny = true
	api := k3stest.New(t, f)
	api.Nodes.Store(1)

	rg := sub + "/resourceGroups/rg-poolwait"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/pw"
	// The cluster goes straight into the store, as one that finished its
	// create: through ARM its Provision would run against the Fake, fail its
	// readiness probe and deregister the cluster this test registers.
	body, _ := json.Marshal(map[string]any{
		"id": id, "name": "pw", "type": typeManagedCluster, "location": "eastus",
		"properties": map[string]any{
			"provisioningState": "Succeeded",
			"agentPoolProfiles": []any{map[string]any{"name": "default", "count": float64(1)}},
		},
	})
	az.store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeManagedCluster, Name: "pw",
		ParentID: rg, Location: "eastus", Backing: "real", Body: body})

	cl := &k3s.Cluster{ResourceID: id, Name: "pw", Container: "nimbus-aks-pw", Network: "net",
		Port: api.Port, CA: api.CA, Cert: api.CA, Key: api.Key}
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: az.cfg.K3sImage}); err != nil {
		t.Fatal(err)
	}
	az.k3s.Put(cl)

	pool := id + "/agentPools/extra"
	if code, b := do(t, srv, "PUT", pool, map[string]any{
		"properties": map[string]any{"count": float64(2), "vmSize": "Standard_DS2_v2"},
	}); code >= 300 {
		t.Fatalf("PUT pool = %d %v", code, b)
	}

	state := func() string {
		_, b := do(t, srv, "GET", pool, nil)
		p, _ := b["properties"].(map[string]any)
		return str(p["provisioningState"])
	}
	// The agents are started (the Fake answers at once) and the API still
	// reports one node: the pool must not claim to be done.
	time.Sleep(2500 * time.Millisecond)
	if got := state(); got == "Succeeded" {
		t.Fatalf("the pool reads Succeeded with 1 of 3 nodes registered")
	}

	// Once all three have registered it finishes.
	api.Nodes.Store(3)
	deadline := time.Now().Add(10 * time.Second)
	for state() != "Succeeded" {
		if time.Now().After(deadline) {
			t.Fatalf("the pool never reached Succeeded once 3 of 3 nodes registered; state %q", state())
		}
		time.Sleep(100 * time.Millisecond)
	}
	az.waitForProvisions()
}
