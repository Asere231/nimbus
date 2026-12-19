package k3s

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Fake PEM blobs, enough for the certificate-reading half of waitReady.
const (
	fakeCA   = "-----BEGIN CERTIFICATE-----\nca\n-----END CERTIFICATE-----\n"
	fakeCert = "-----BEGIN CERTIFICATE-----\ncert\n-----END CERTIFICATE-----\n"
	fakeKey  = "-----BEGIN EC PRIVATE KEY-----\nkey\n-----END EC PRIVATE KEY-----\n"
)

// A container that outlived the store is adopted on the port it is already
// published on.
//
// This happens whenever a cluster's container survives a Nimbus that did not
// persist its state: the next apply recreates the resource, finds the
// container, and must talk to it where it actually listens. FreePort would
// have chosen a different port -- the old one is taken, by this very
// container -- and probing that one waits out the whole timeout and then
// calls a healthy cluster failed.
func TestAnExistingContainerIsAdoptedOnItsOwnPort(t *testing.T) {
	bus := core.NewBus(10)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFakeFor(t)
	f.Images["rancher/k3s:test"] = true
	// A free base, not a fixed one: the Fake publishes as Docker does, so a
	// number another test process holds would be a refused run.
	base := docker.FreeLoopbackPort()
	e := New(Config{Image: "rancher/k3s:test", Timeout: 50 * time.Millisecond,
		PortBase: base, NamePrefix: "nimbus-test"}, f, store, "aws")

	cl, err := e.NewCluster("arn:aws:eks:us-east-1:0:cluster/nimbus", "nimbus")
	if err != nil {
		t.Fatal(err)
	}
	// Stand in for the container a previous run left behind, on the base.
	if _, err := f.Run(context.Background(), docker.RunOptions{
		Name:  cl.Container,
		Image: "rancher/k3s:test",
		Ports: map[string]string{fmt.Sprintf("127.0.0.1:%d", base): "6443"},
	}); err != nil {
		t.Fatal(err)
	}
	// What FreePort would hand out, the base being taken by the container
	// above. Registered too, because that is the state a restart really
	// leaves behind -- and because asserting against the registry below is
	// meaningless if the registry already holds the right answer by
	// coincidence. It did: FreePort ran before the container existed and
	// returned the base, so the first version of that assertion passed without
	// the write-back it exists to check.
	cl.Port = base + 1
	e.Put(cl)

	_ = e.Start(context.Background(), cl) // the probe still times out here
	if cl.Port != base {
		t.Errorf("port = %d; the cluster must be addressed where it listens", cl.Port)
	}
	// And the REGISTRY has to see it, not just the caller's own object.
	// Everything that later asks "where is this cluster" goes through
	// Engine.Get -- Azure's credentials call, GCP's node pool, both of
	// AWS's EKS paths -- and the registry hands out copies, so a mutation
	// that is not written back is a lost update. Asserting only `cl.Port`
	// above passed while the registry still held 6801.
	if got := e.Get("arn:aws:eks:us-east-1:0:cluster/nimbus"); got == nil {
		t.Error("the cluster is not registered")
	} else if got.Port != base {
		t.Errorf("the registry has port %d, the cluster listens on %d -- the adoption was lost", got.Port, base)
	}

	// And no second container was started for it.
	if n := len(f.Containers()); n != 1 {
		t.Errorf("containers = %d, want the one that was already there", n)
	}
}

// A cloud's own k3s arguments have to reach the container, and so do the
// files they name.
//
// This is what makes EKS authentication work: the token webhook is passed as
// a --kube-apiserver-arg and its kubeconfig is bind-mounted, because k3s
// reads its arguments at startup and there is no moment between the
// container existing and needing the file. An argument that silently went
// nowhere would show up much later as `kubectl` getting a 401 it cannot
// explain.
func TestAServerArgAndItsFileReachTheContainer(t *testing.T) {
	bus := core.NewBus(10)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFakeFor(t)
	f.Images["rancher/k3s:test"] = true
	f.ExecOutput["cat "+AdminCertPath] = []byte(fakeCert)
	f.ExecOutput["cat "+AdminKeyPath] = []byte(fakeKey)
	f.ExecOutput["cat "+ServerCAPath] = []byte(fakeCA)

	e := New(Config{
		Image:   "rancher/k3s:test",
		Version: "1.34",
		// The readiness probe talks to a real port, which no fake can
		// provide, so this run is expected to time out. What is under test
		// is the container it asked Docker for.
		Timeout:       50 * time.Millisecond,
		PortBase:      6700,
		NamePrefix:    "nimbus-test",
		ServerArgs:    []string{"--kube-apiserver-arg=--authentication-token-webhook-config-file=/etc/rancher/k3s/w.yaml"},
		ServerVolumes: map[string]string{"/host/w.yaml": "/etc/rancher/k3s/w.yaml"},
	}, f, store, "aws")

	cl, err := e.NewCluster("arn:aws:eks:us-east-1:000000000000:cluster/nimbus", "nimbus")
	if err != nil {
		t.Fatal(err)
	}
	_ = e.Start(context.Background(), cl) // times out on the probe, by design

	calls := strings.Join(f.Calls, "\n")
	if !strings.Contains(calls, "authentication-token-webhook-config-file=/etc/rancher/k3s/w.yaml") {
		t.Errorf("the server argument never reached Docker:\n%s", calls)
	}
	if !strings.Contains(calls, "/host/w.yaml:/etc/rancher/k3s/w.yaml") {
		t.Errorf("the file the argument names was not mounted:\n%s", calls)
	}
	// The arguments a cluster always needs must still be there.
	for _, want := range []string{"server", "--tls-san", "--disable"} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing the base argument %q:\n%s", want, calls)
		}
	}
}
