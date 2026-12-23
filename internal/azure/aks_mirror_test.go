package azure

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A registry that becomes ready while a cluster is starting must not run
// anything in that cluster's nodes; the cluster is pointed at it when it has
// finished.
func TestANewRegistryLeavesAStartingClusterAlone(t *testing.T) {
	_, az, f := newAKSTestServer(t)
	f.ExecAny = true
	cl, err := az.k3s.NewCluster("/sub/aks1", "aks1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: "k3s"}); err != nil {
		t.Fatal(err)
	}
	reg := &registry{ResourceID: "/sub/acr1", Name: "acr1", Container: "acr1", Port: 5001}
	execs := func() int { return strings.Count(strings.Join(f.AllCalls(), "\n"), "exec ") }

	az.announceRegistryToClusters(context.Background(), reg)
	if n := execs(); n != 0 {
		t.Errorf("a starting cluster had %d commands run in it", n)
	}
	cl.Kubeconfig = []byte("kc")
	az.k3s.Put(cl)
	az.announceRegistryToClusters(context.Background(), reg)
	if execs() == 0 {
		t.Error("a cluster that is up was not told of the registry")
	}
}

// A registry whose container dies is not waited on for its ninety seconds.
func TestARegistryWhoseContainerDiesFailsAtOnce(t *testing.T) {
	_, az, f := newAKSTestServer(t)
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: "acr2", Image: "registry:2"}); err != nil {
		t.Fatal(err)
	}
	f.AppendLog("acr2", "panic: no certificate\n")
	f.Exit("acr2", 2)
	done := make(chan error, 1)
	go func() {
		done <- az.waitForRegistry(context.Background(), &registry{Name: "acr2", Container: "acr2", Port: docker.FreeLoopbackPort()})
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "exit code 2") || !strings.Contains(err.Error(), "no certificate") {
			t.Errorf("the error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting for a registry whose container has ended")
	}
}

// The same of one that is up and being scaled: its new node's k3s is the one
// starting.
func TestANewRegistryLeavesAScalingClusterAlone(t *testing.T) {
	_, az, f := newAKSTestServer(t)
	f.ExecAny = true
	cl, err := az.k3s.NewCluster("/sub/aks2", "aks2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: "k3s"}); err != nil {
		t.Fatal(err)
	}
	cl.Kubeconfig = []byte("kc")
	az.k3s.Put(cl)
	hold := make(chan struct{})
	f.BlockRun = hold
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { defer close(done); _ = az.k3s.Scale(ctx, cl.ResourceID, func() int { return 2 }) }()
	defer func() { cancel(); close(hold); <-done }()
	for !strings.Contains(strings.Join(f.AllCalls(), "\n"), "node-token") { // the new node is being made
		time.Sleep(time.Millisecond)
	}
	before := len(f.AllCalls())
	az.announceRegistryToClusters(context.Background(), &registry{Name: "acr1", Container: "acr1", Port: 5001})
	if after := f.AllCalls()[before:]; len(after) != 0 {
		t.Errorf("a scaling cluster was touched: %v", after)
	}
}

// A registry made while a cluster scales is left for the end of the scale,
// which has to come to it when the scale fails as well.
func TestAFailedScaleStillPointsTheClusterAtItsRegistries(t *testing.T) {
	_, az, f := newAKSTestServer(t)
	f.ExecAny = true
	cl, err := az.k3s.NewCluster("/sub/aks3", "aks3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: "k3s"}); err != nil {
		t.Fatal(err)
	}
	cl.Kubeconfig = []byte("kc")
	az.k3s.Put(cl)
	az.store.Put(&core.Resource{ID: "/sub/aks3", Name: "aks3", Type: typeManagedCluster, Cloud: "azure", Body: []byte(`{"properties":{"agentPoolProfiles":[{"name":"p","count":2}]}}`)})
	az.registries.put(&registry{ResourceID: "/sub/acr1", Name: "acr1", Container: "acr1", Port: 5001})
	f.FailRun = errors.New("no space left on device")
	if err := az.scaleCluster(context.Background(), "/sub/aks3"); err == nil || !strings.Contains(err.Error(), "no space") {
		t.Fatalf("the scale: %v", err)
	}
	if !strings.Contains(strings.Join(f.AllCalls(), "\n"), "certs.d") {
		t.Error("the cluster was never pointed at the registry")
	}
	// One that never came up has nothing to be pointed at.
	cl.Kubeconfig = nil
	az.k3s.Put(cl)
	before := len(f.AllCalls())
	_ = az.scaleCluster(context.Background(), "/sub/aks3")
	if strings.Contains(strings.Join(f.AllCalls()[before:], "\n"), "certs.d") {
		t.Error("a cluster that is not up had files written in it")
	}
}
