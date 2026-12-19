package k3s

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// The invariant six races have now taught, asserted directly rather than
// waited for.
//
// `internal/gcp/registries_test.go` records five, all one shape: a
// registry of mutable things hands out its own pointer, a background
// goroutine mutates it, and a reader serialises the struct mid-write. The
// race detector reports it from inside encoding/json, naming neither end,
// and plain `go test` never sees it.
//
// This registry was the sixth, and the widest: `Engine.Get` returned the
// stored `*Cluster` to FIVE call sites across all three clouds -- Azure's
// credentials and node-pool paths, GCP's node pool, AWS's two EKS paths --
// while a provisioning goroutine wrote `Port`, `CA`, `Cert`, `Key`,
// `Kubeconfig` and `Agents` into the very same object. Caught by CI's
// `-race` leg on a commit that touched no Go code in the package, and not
// reproducible on this machine in 36 runs across three `-cpu` settings,
// which is exactly why the property is asserted instead.

func TestTheClusterRegistrySharesNothingWithItsCallers(t *testing.T) {
	r := newRegistry()
	r.put(&Cluster{ResourceID: "id", Name: "demo", Port: 6550})

	// On the way OUT: a reader mutating what it was handed must not reach
	// the registry, and must not be reachable BY it.
	got := r.get("id")
	if got == nil {
		t.Fatal("nothing stored")
	}
	got.Port = 9999
	got.Agents = append(got.Agents, "intruder")
	if again := r.get("id"); again.Port != 6550 || len(again.Agents) != 0 {
		t.Errorf("mutating a returned cluster reached the registry: port %d, %d agents",
			again.Port, len(again.Agents))
	}

	// Two reads must not share, because both may be serialised at once.
	if first, second := r.get("id"), r.get("id"); first == second {
		t.Error("two reads returned the same pointer")
	}

	// On the way IN: the caller's own object must not stay reachable. This
	// is the half that was missed in GCP and the half that matters here,
	// because `NewCluster` hands its cluster to the provisioning goroutine
	// and the goroutine goes on writing to it.
	mine := &Cluster{ResourceID: "in", Name: "mine", Port: 1}
	r.put(mine)
	mine.Port = 2
	mine.Kubeconfig = []byte("written after the put")
	stored := r.get("in")
	if stored.Port != 1 || len(stored.Kubeconfig) != 0 {
		t.Errorf("writing to the caller's cluster after put reached the registry: port %d, kubeconfig %d bytes",
			stored.Port, len(stored.Kubeconfig))
	}

	// A SLICE shares its backing array even when the struct is copied, so
	// the copy has to be deep enough to cover Agents and the PEM fields.
	r.put(&Cluster{ResourceID: "sl", Agents: []string{"a"}, CA: []byte("ca")})
	a, b := r.get("sl"), r.get("sl")
	a.Agents[0] = "changed"
	a.CA[0] = 'X'
	if b.Agents[0] != "a" || string(b.CA) != "ca" {
		t.Errorf("two copies share a backing array: agents %q, ca %q", b.Agents[0], b.CA)
	}
}

// `update` is how a mutation reaches the registry now that copies are
// handed out: read, change and write under one lock, the same shape
// `core.Store.Update` has for the resource store and for the same reason.
// Two concurrent updates must both land.
func TestConcurrentClusterUpdatesBothLand(t *testing.T) {
	r := newRegistry()
	r.put(&Cluster{ResourceID: "id", Name: "demo"})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); r.update("id", func(cl *Cluster) { cl.Port = 6600 }) }()
	go func() {
		defer wg.Done()
		r.update("id", func(cl *Cluster) { cl.Agents = append(cl.Agents, "agent-0") })
	}()
	wg.Wait()

	got := r.get("id")
	if got.Port != 6600 {
		t.Errorf("the port update was lost: %d", got.Port)
	}
	if len(got.Agents) != 1 {
		t.Errorf("the agent update was lost: %v", got.Agents)
	}
}

// A scale has to reach the registry too, not just the caller's cluster.
//
// Everything that later asks how many nodes a cluster has goes through
// Engine.Get -- GCP's node pool computes a count from it, Azure mirrors a
// pool into its parent -- so an agent list that only grew on the caller's
// own object is a lost update. This was the one write-back with no test:
// removing it left every other test green.
func TestAScaleReachesTheRegistry(t *testing.T) {
	bus := core.NewBus(10)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFakeFor(t)
	f.Images["rancher/k3s:test"] = true
	f.ExecOutput["cat /var/lib/rancher/k3s/server/node-token"] = []byte("K10::node-token\n")
	// A scale-down deletes each removed agent's Node with kubectl in the
	// server container, which answers nothing this test reads.
	f.ExecAny = true
	e := New(Config{Image: "rancher/k3s:test", Timeout: 50 * time.Millisecond,
		PortBase: 6900, NamePrefix: "nimbus-scaletest"}, f, store, "aws")

	const id = "arn:aws:eks:us-east-1:0:cluster/scaled"
	cl, err := e.NewCluster(id, "scaled")
	if err != nil {
		t.Fatal(err)
	}
	// The server container has to exist, because a scale reads the join
	// token out of it with an exec.
	if _, err := f.Run(context.Background(), docker.RunOptions{
		Name: cl.Container, Image: "rancher/k3s:test",
	}); err != nil {
		t.Fatal(err)
	}

	// Three nodes: the server plus two agents.
	if err := e.ScaleAgents(context.Background(), cl, 3); err != nil {
		t.Fatalf("scaling up: %v", err)
	}
	if len(cl.Agents) != 2 {
		t.Fatalf("the caller's cluster has %d agents, want 2", len(cl.Agents))
	}
	got := e.Get(id)
	if got == nil {
		t.Fatal("the cluster is not registered")
	}
	if len(got.Agents) != 2 {
		t.Errorf("the registry has %d agents, want 2 -- the scale was lost", len(got.Agents))
	}

	// And back down.
	if err := e.ScaleAgents(context.Background(), cl, 1); err != nil {
		t.Fatalf("scaling down: %v", err)
	}
	if got := e.Get(id); len(got.Agents) != 0 {
		t.Errorf("after scaling to one node the registry has %d agents, want 0", len(got.Agents))
	}
}

// The kubeconfig has to reach the registry, which is the field that
// matters most: a credentials call reads it from there, and an unwritten
// one makes a cluster that is running perfectly well report
// ClusterNotReady for ever.
//
// Testable against the Fake even though Start cannot succeed -- the
// readiness probe is a real HTTP request to a published port, which a
// Fake container has none of. `waitReady` fills the PEM material and
// renders the kubeconfig BEFORE that probe, so a Start that times out
// has still done the part under test. Removing the write-back left every
// other test in the package green.
func TestTheKubeconfigReachesTheRegistry(t *testing.T) {
	bus := core.NewBus(10)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFakeFor(t)
	f.Images["rancher/k3s:test"] = true
	f.ExecOutput["cat "+AdminCertPath] = []byte("-----BEGIN CERTIFICATE-----\ncert\n-----END CERTIFICATE-----\n")
	f.ExecOutput["cat "+AdminKeyPath] = []byte("-----BEGIN EC PRIVATE KEY-----\nkey\n-----END EC PRIVATE KEY-----\n")
	f.ExecOutput["cat "+ServerCAPath] = []byte("-----BEGIN CERTIFICATE-----\nca\n-----END CERTIFICATE-----\n")
	e := New(Config{Image: "rancher/k3s:test", Timeout: 150 * time.Millisecond,
		PortBase: 6950, NamePrefix: "nimbus-kctest"}, f, store, "aws")

	const id = "arn:aws:eks:us-east-1:0:cluster/kc"
	cl, err := e.NewCluster(id, "kc")
	if err != nil {
		t.Fatal(err)
	}
	// Expected to fail at the probe; what matters is what it wrote first.
	_ = e.Start(context.Background(), cl)

	if len(cl.Kubeconfig) == 0 {
		t.Fatal("the caller's cluster has no kubeconfig, so this test cannot say anything")
	}
	got := e.Get(id)
	if got == nil {
		t.Fatal("the cluster is not registered")
	}
	if len(got.Kubeconfig) == 0 {
		t.Error("the registry has no kubeconfig -- a credentials call would report ClusterNotReady for ever")
	}
	if len(got.CA) == 0 || len(got.Cert) == 0 || len(got.Key) == 0 {
		t.Errorf("the registry is missing PEM material: ca %d, cert %d, key %d",
			len(got.CA), len(got.Cert), len(got.Key))
	}
}
