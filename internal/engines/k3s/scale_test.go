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
	e, f, cl, _ := scaleEngineWithBus(t, agents)
	return e, f, cl
}

// scaleEngineWithBus is scaleEngine with the bus its store publishes to,
// for a test about what a scale reports.
func scaleEngineWithBus(t *testing.T, agents int) (*Engine, *docker.Fake, *Cluster, *core.Bus) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFakeFor(t)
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
	return e, f, cl, bus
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
		if strings.Contains(call, "kubectl drain") {
			t.Errorf("scaling up drained a node: %s", call)
		}
	}
}

// A GHOST is a Node no container of the cluster stands behind: what a
// scale-down left before 2026-12-11, when Nimbus removed the agent
// container and not its Node. k3s never deletes one, so it stayed
// NotReady in `kubectl get nodes` for good (measured on AKS, 2026-12-11).
// Every node of a Nimbus cluster is registered by one of its containers --
// the server or an agent, running or stopped -- under the container's
// hostname, so a node whose name matches none of them is a ghost, and a
// scale removes it (Bryan's choice, 2026-12-11; option A).
func TestAScaleRemovesGhostNodes(t *testing.T) {
	e, f, cl := scaleEngine(t, 1)
	server, _ := f.Inspect(context.Background(), cl.Container)
	agent, _ := f.Inspect(context.Background(), cl.Agents[0])
	if server.Hostname == "" || agent.Hostname == "" {
		t.Fatal("the Fake gives a container no hostname")
	}
	f.ExecOutput["kubectl get nodes -o name"] = []byte("node/" + server.Hostname + "\nnode/" +
		agent.Hostname + "\nnode/ghost0001\n")
	f.Calls = nil

	if err := e.ScaleAgents(context.Background(), cl, 2); err != nil { // no change in size
		t.Fatal(err)
	}
	var deleted []string
	for _, call := range f.Calls {
		if i := strings.Index(call, "kubectl delete node "); i >= 0 {
			deleted = append(deleted, strings.Fields(call[i+len("kubectl delete node "):])[0])
		}
	}
	if len(deleted) != 1 || deleted[0] != "ghost0001" {
		t.Errorf("deleted %v, want exactly the ghost [ghost0001]; calls:\n  %s",
			deleted, strings.Join(f.Calls, "\n  "))
	}
}

// A STOPPED agent's node is not a ghost: its container is still there,
// and a delete or scale removes the container and the node together.
func TestAStoppedAgentsNodeIsNotAGhost(t *testing.T) {
	e, f, cl := scaleEngine(t, 1)
	agent, _ := f.Inspect(context.Background(), cl.Agents[0])
	server, _ := f.Inspect(context.Background(), cl.Container)
	f.SetState(cl.Agents[0], false, "exited")
	f.ExecOutput["kubectl get nodes -o name"] = []byte("node/" + server.Hostname + "\nnode/" + agent.Hostname + "\n")
	f.Calls = nil
	if err := e.RemoveGhostNodes(context.Background(), cl); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.Calls {
		if strings.Contains(call, "kubectl delete node") {
			t.Errorf("deleted a node whose container exists: %s", call)
		}
	}
}
