package k3s

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// scaleEngine is an engine on the Docker Fake with a running server
// container and n agents, as a cluster looks once it has scaled to n+1.
func scaleEngine(t *testing.T, agents int) (*Engine, *docker.Fake, *Cluster) {
	t.Helper()
	store, err := core.NewStore(core.NewBus(10), "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFake()
	f.Images["rancher/k3s:test"] = true
	f.ExecOutput["cat /var/lib/rancher/k3s/server/node-token"] = []byte("token\n")
	f.ExecAny = true // the node delete answers nothing worth reading
	e := New(Config{Image: "rancher/k3s:test", Timeout: 50 * time.Millisecond,
		PortBase: 6900, NamePrefix: "nimbus-test"}, f, store, "azure")
	cl, err := e.NewCluster("/subscriptions/s/resourceGroups/rg/providers/Microsoft.ContainerService/managedClusters/c", "c")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: "rancher/k3s:test"}); err != nil {
		t.Fatal(err)
	}
	e.Put(cl)
	if err := e.ScaleAgents(context.Background(), cl, agents+1); err != nil {
		t.Fatal(err)
	}
	return e, f, cl
}

// Scaling DOWN must delete the removed agent's Node from Kubernetes, not
// only its container.
//
// Measured on 2026-12-11 against AKS with azurerm 4.x: scaling a pool from
// 5 nodes to 1 removed four agent containers, and `kubectl get nodes` went
// on listing all five -- the four removed ones NotReady after about 40 s and
// still listed past two minutes. A node's name is its container's hostname,
// and k3s never deletes a Node whose kubelet simply went away. Microsoft's
// scale-cluster page (read 2026-12-11) says a scale-in cordons and drains
// the nodes it removes. The delete also has to come AFTER the container is
// gone: a kubelet that is still running re-registers a Node deleted under
// it.
func TestScalingDownDeletesTheRemovedAgentsNode(t *testing.T) {
	e, f, cl := scaleEngine(t, 2)
	gone := cl.Agents[1]
	c, err := f.Inspect(context.Background(), gone)
	if err != nil {
		t.Fatal(err)
	}
	if c.Hostname == "" {
		t.Fatal("the Fake gives a container no hostname, so this test cannot name its node")
	}
	f.Calls = nil

	if err := e.ScaleAgents(context.Background(), cl, 2); err != nil {
		t.Fatal(err)
	}

	removeAt, deleteAt := -1, -1
	for i, call := range f.Calls {
		if call == "remove "+gone {
			removeAt = i
		}
		// The FIRST delete: one issued before the container went is the
		// fault, even if another follows it.
		if deleteAt < 0 && strings.HasPrefix(call, "exec "+cl.Container+" kubectl delete node "+c.Hostname) {
			deleteAt = i
		}
	}
	if deleteAt < 0 {
		t.Fatalf("scaling down did not delete node %s from Kubernetes; calls:\n  %s",
			c.Hostname, strings.Join(f.Calls, "\n  "))
	}
	if removeAt < 0 || deleteAt < removeAt {
		t.Errorf("the node was deleted before its container was removed (a running kubelet re-registers it); calls:\n  %s",
			strings.Join(f.Calls, "\n  "))
	}
	for _, call := range f.Calls {
		if strings.Contains(call, "kubectl delete node") && !strings.Contains(call, c.Hostname) {
			t.Errorf("deleted a node that was not removed: %s", call)
		}
	}
}

// Scaling up deletes nothing.
func TestScalingUpDeletesNoNode(t *testing.T) {
	e, f, cl := scaleEngine(t, 1)
	f.Calls = nil
	if err := e.ScaleAgents(context.Background(), cl, 4); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.Calls {
		if strings.Contains(call, "kubectl delete node") {
			t.Errorf("scaling up deleted a node: %s", call)
		}
	}
}
