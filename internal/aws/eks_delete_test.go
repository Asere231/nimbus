package aws

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// EKS deletes a --persist stop cut short, and ones that meet a start.
//
// Measured 2026-12-12: a cluster whose delete was answered 0.1 or 0.2 s
// before a kill came back ACTIVE, or FAILED, or read DELETING for ever; a
// node group read DELETING for ever, with terraform destroy waiting on it.

func seedEKS(t *testing.T, status string) (*Server, *docker.Fake) {
	t.Helper()
	s := newEKSTestServer(t)
	f := docker.NewFake()
	f.ExecAny = true
	s.UseDocker(f)
	if aerr := s.saveEKSCluster(&eksCluster{Name: "c", Arn: s.eksClusterARN("c"), Status: status}); aerr != nil {
		t.Fatal(aerr.Message)
	}
	for name, role := range map[string]string{"x-server": "server", "x-agent-1": "agent"} {
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: name, Image: "k3s", Labels: map[string]string{
			docker.LabelResource: s.eksClusterARN("c"), docker.LabelCluster: "c", docker.LabelRole: role}}); err != nil {
			t.Fatal(err)
		}
	}
	return s, f
}

func seedNodegroup(t *testing.T, s *Server, name, status string) {
	t.Helper()
	if aerr := s.saveNodegroup(&eksNodegroup{NodegroupName: name, NodegroupArn: s.eksNodegroupARN("c", name),
		ClusterName: "c", Status: status}); aerr != nil {
		t.Fatal(aerr.Message)
	}
}

func eksStatus(s *Server) string {
	c, aerr := s.loadEKSCluster("c")
	if aerr != nil {
		return "404"
	}
	return c.Status
}

func nodegroupStatus(s *Server, name string) string {
	ng, aerr := s.loadNodegroup("c", name)
	if aerr != nil {
		return "404"
	}
	return ng.Status
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; !ok(); i++ {
		if i > 400 {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestARestartFinishesAnEKSClusterDelete(t *testing.T) {
	for status, want := range map[string]string{eksDeleting: "404", "FAILED": "FAILED"} {
		s, f := seedEKS(t, status)
		_ = f.Stop(context.Background(), "x-server") // or the adoption waits for an API
		if err := s.writeAccessWebhooks("c"); err != nil {
			t.Fatal(err)
		}
		s.reattach(context.Background())
		if got := eksStatus(s); got != want {
			t.Errorf("%s: after the restart %s, want %s", status, got, want)
		}
		if gone := len(f.Containers()) == 0; gone != (want == "404") {
			t.Errorf("%s: containers %v", status, f.Containers())
		}
	}
}

// With Docker down there is nothing to remove yet, and dropping the record
// would strand the containers when it comes back. A live delete goes ahead.
func TestAnEKSDeleteWithDockerDown(t *testing.T) {
	s, f := seedEKS(t, eksDeleting)
	seedNodegroup(t, s, "n", eksDeleting)
	f.Unavailable = true
	s.reattach(context.Background())
	s.waitForEKSStarts()
	if c, n := eksStatus(s), nodegroupStatus(s, "n"); c != eksDeleting || n != eksDeleting {
		t.Errorf("after the restart: cluster %s, node group %s, want both DELETING", c, n)
	}
	restJSON(t, s, http.MethodDelete, "/clusters/c", "")
	eventually(t, "the cluster is gone", func() bool { return eksStatus(s) == "404" })
}

// Nothing but the delete itself writes to a cluster on its way out.
func TestNothingIsWrittenOverAnEKSDelete(t *testing.T) {
	s, _ := seedEKS(t, eksDeleting)
	for _, ready := range []bool{true, false} {
		s.setClusterStatus(s.eksClusterARN("c"), k3s.Found{Cluster: &k3s.Cluster{Port: 6600}, Ready: ready})
	}
	s.setEKSClusterFields(s.eksClusterARN("c"), map[string]any{"status": "ACTIVE"})
	if got := eksStatus(s); got != eksDeleting {
		t.Errorf("the cluster reads %s, want DELETING", got)
	}
	seedNodegroup(t, s, "n", eksDeleting)
	s.settleNodegroup(s.eksNodegroupARN("c", "n"), "ACTIVE")
	if got := nodegroupStatus(s, "n"); got != eksDeleting {
		t.Errorf("the node group reads %s, want DELETING", got)
	}
}

// A second delete that gets its turn late must not take a new cluster of the
// same name.
func TestALateEKSDeleteLeavesANewClusterAlone(t *testing.T) {
	s, f := seedEKS(t, "CREATING")
	if err := s.finishEKSClusterDelete(context.Background(), "c", true); err != nil {
		t.Fatal(err)
	}
	if eksStatus(s) != "CREATING" || len(f.Containers()) != 2 {
		t.Errorf("status %s, containers %v", eksStatus(s), f.Containers())
	}
}

func TestARestartFinishesANodegroupDelete(t *testing.T) {
	s, f := seedEKS(t, "ACTIVE")
	seedNodegroup(t, s, "going", eksDeleting)
	seedNodegroup(t, s, "staying", "ACTIVE")
	// Adopted, as the restart's own loop does for one whose API answers.
	s.k3s.Put(&k3s.Cluster{ResourceID: s.eksClusterARN("c"), Name: "c", Container: "x-server", Agents: []string{"x-agent-1"}})
	_ = f.Stop(context.Background(), "x-agent-1") // so there is no drain to wait for
	_ = f.Stop(context.Background(), "x-server")
	s.reattach(context.Background())
	s.waitForEKSStarts()
	if a, b := nodegroupStatus(s, "going"), nodegroupStatus(s, "staying"); a != "404" || b != "ACTIVE" {
		t.Errorf("after the restart: going %s, staying %s", a, b)
	}
	left := f.Containers()
	if len(left) != 1 || left[0].Name != "x-server" {
		t.Errorf("containers left: %v, want the server alone", left)
	}
}

// A node group whose cluster is gone has nothing left to finish.
func TestARestartDropsADeletingNodegroupWithNoCluster(t *testing.T) {
	s, _ := seedEKS(t, "ACTIVE")
	seedNodegroup(t, s, "n", eksDeleting)
	arn := s.eksNodegroupARN("c", "n")
	res, _ := s.store.Get(arn)
	_, _ = s.store.Delete(s.eksClusterARN("c"))
	s.store.Put(res)
	s.finishInterruptedNodegroupDeletes(context.Background())
	if s.store.Exists(arn) {
		t.Error("it is still recorded")
	}
}

// A node group deleted while its nodes are coming up is not put back by the
// create finishing behind it.
func TestANodegroupDeletedWhileCreatingStaysDeleted(t *testing.T) {
	s, _ := seedEKS(t, "ACTIVE")
	s.settleNodegroup(s.eksNodegroupARN("c", "n"), "CREATE_FAILED")
	if got := nodegroupStatus(s, "n"); got != "404" {
		t.Errorf("a settled node group that was never there reads %s", got)
	}
	seedNodegroup(t, s, "n", "CREATING")
	s.provisionNodegroup("c", "n") // no cluster registered, so it fails
	if got := nodegroupStatus(s, "n"); got != "CREATE_FAILED" {
		t.Errorf("a failed create reads %s", got)
	}
}

// enteredFake reports each Run as it is entered, before BlockRun holds it.
type enteredFake struct {
	*docker.Fake
	entered chan string
}

func (e enteredFake) Run(ctx context.Context, opts docker.RunOptions) (string, error) {
	select {
	case e.entered <- opts.Name:
	default:
	}
	return e.Fake.Run(ctx, opts)
}

// Measured live: a delete 0.05 s after the create left a Created container.
func TestAnEKSClusterDeletedWhileStartingLeavesNothing(t *testing.T) {
	s := newEKSTestServer(t)
	f := docker.NewFake()
	f.Images["rancher/k3s:v1.34.12-k3s1"] = true
	f.BlockRun = make(chan struct{})
	ef := enteredFake{f, make(chan string, 1)}
	s.UseDocker(ef)
	restJSON(t, s, http.MethodPost, "/clusters", `{"name":"c","roleArn":"arn:aws:iam::000000000000:role/r"}`)
	<-ef.entered
	restJSON(t, s, http.MethodDelete, "/clusters/c", "")
	time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
	eventually(t, "the cluster is gone", func() bool { return eksStatus(s) == "404" })
	s.waitForEKSStarts()
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
}

// And one whose start had not begun is not started at all.
func TestAnEKSStartThatFindsItsClusterDeletedDoesNothing(t *testing.T) {
	s, f := seedEKS(t, eksDeleting)
	before := len(f.Runs)
	s.provisionEKSCluster("c")
	if len(f.Runs) != before || s.k3s.Get(s.eksClusterARN("c")) != nil {
		t.Errorf("%d containers started, registered %v", len(f.Runs)-before, s.k3s.Get(s.eksClusterARN("c")))
	}
	if got := eksStatus(s); got != eksDeleting {
		t.Errorf("the cluster reads %s", got)
	}
}

// heldRemove is a Docker Fake whose removals wait.
type heldRemove struct {
	*docker.Fake
	release chan struct{}
}

func (h heldRemove) Remove(ctx context.Context, name string) error {
	<-h.release
	return h.Fake.Remove(ctx, name)
}

// The record says DELETING for as long as the nodes are going, which is what
// a restart looks for and what the provider reads.
func TestANodegroupReadsDeletingUntilItsNodesAreGone(t *testing.T) {
	s, f := seedEKS(t, "ACTIVE")
	seedNodegroup(t, s, "n", "ACTIVE")
	h := heldRemove{f, make(chan struct{})}
	s.UseDocker(h)
	s.k3s.Put(&k3s.Cluster{ResourceID: s.eksClusterARN("c"), Name: "c", Container: "x-server", Agents: []string{"x-agent-1"}})
	_, doc := restJSON(t, s, http.MethodDelete, "/clusters/c/node-groups/n", "")
	if got := doc["nodegroup"].(map[string]any)["status"]; got != eksDeleting {
		t.Errorf("the delete answered %v", got)
	}
	if got := nodegroupStatus(s, "n"); got != eksDeleting {
		t.Errorf("while its nodes are going it reads %s", got)
	}
	close(h.release)
	eventually(t, "the node group is gone", func() bool { return nodegroupStatus(s, "n") == "404" })
	if left := f.Containers(); len(left) != 1 {
		t.Errorf("containers left: %v, want the server alone", left)
	}
}
