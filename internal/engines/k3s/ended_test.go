package k3s_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// endedEngine is an engine whose timeout is far longer than the test may
// take, so an error that comes in time came from looking at the container.
func endedEngine(t *testing.T) (*k3s.Engine, *docker.Fake) {
	t.Helper()
	store, err := core.NewStore(core.NewBus(10), "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFakeFor(t)
	f.Images["k3s"] = true
	return k3s.New(k3s.Config{Image: "k3s", Timeout: time.Minute, PortBase: docker.FreeLoopbackPort(),
		NamePrefix: "nimbus-ended"}, f, store, "azure"), f
}

func failsFast(t *testing.T, what string, run func() error, want ...string) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case err := <-done:
		for _, w := range want {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("%s: the error does not say %q: %v", what, w, err)
			}
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: still waiting for a container that has ended", what)
	}
}

func TestAServerThatDiesBeforeItsCertificatesFailsAtOnce(t *testing.T) {
	e, f := endedEngine(t)
	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 1, true })
	f.LogOnRun = func(string) string { return "level=fatal msg=\"missing controllers: cpu\"" }
	cl, err := e.NewCluster("/sub/c1", "c1")
	if err != nil {
		t.Fatal(err)
	}
	failsFast(t, "the certificates", func() error { return e.Start(context.Background(), cl) },
		"exit code 1", "missing controllers: cpu", cl.Container)
}

func TestAServerThatDiesBeforeItsAPIAnswersFailsAtOnce(t *testing.T) {
	e, f := endedEngine(t)
	k3stest.New(t, f) // gives the Fake readable certificates; nothing listens on the cluster's port
	cl, err := e.NewCluster("/sub/c2", "c2")
	if err != nil {
		t.Fatal(err)
	}
	failsFast(t, "the API", func() error {
		go func() {
			for len(f.Containers()) == 0 {
				time.Sleep(time.Millisecond)
			}
			// After the certificates have been read.
			for !strings.Contains(strings.Join(f.AllCalls(), "\n"), "cp "+cl.Container+":"+k3s.ServerCAPath) {
				time.Sleep(time.Millisecond)
			}
			f.Exit(cl.Container, 2)
		}()
		return e.Start(context.Background(), cl)
	}, "exit code 2", cl.Container)
}

func TestWaitingForNodesNoticesADeadServerAndADeadAgent(t *testing.T) {
	for _, dead := range []string{"server", "agent"} {
		e, f := endedEngine(t)
		a := k3stest.New(t, f)
		a.Nodes.Store(1)
		id := "/sub/" + dead
		a.Run("nimbus-ended", id, "c", 1)
		found := e.Reattach(context.Background(), nil)
		if len(found) != 1 || !found[0].Ready {
			t.Fatalf("the cluster was not adopted: %+v", found)
		}
		cl := found[0].Cluster
		name := cl.Container
		if dead == "agent" {
			name = cl.Agents[0]
		}
		f.AppendLog(name, "level=fatal msg=\"the "+dead+" gave up\"\n")
		f.Exit(name, 1)
		failsFast(t, dead, func() error { return e.WaitForNodes(context.Background(), cl, 2) },
			"exit code 1", "the "+dead+" gave up", name)
	}
}

// Nothing may run inside a k3s container that is starting.
func TestAStartRunsNothingInsideTheContainer(t *testing.T) {
	e, f := endedEngine(t)
	k3stest.New(t, f)
	cl, err := e.NewCluster("/sub/c3", "c3")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_ = e.Start(ctx, cl) // the API never answers here
	if len(e.Get("/sub/c3").Kubeconfig) == 0 {
		t.Fatal("the certificates were never read")
	}
	for _, c := range f.AllCalls() {
		if strings.HasPrefix(c, "exec") {
			t.Errorf("a start ran %q in the container", c)
		}
	}
}
