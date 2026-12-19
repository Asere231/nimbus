package gcp

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// A cluster's delete, from the request to the last container.
//
// Measured 2026-12-11 on examples/terraform/gcp-gke, before: the delete
// answered DONE at once and the containers stopped behind it. Terraform then
// deleted the network, whose cascade took the cluster's record, and a
// --persist Nimbus stopped at that moment left two k3s containers no restart
// could account for. A `terraform apply` straight after the destroy also
// failed once, on a 404 for the cluster it had just created.

// deleteClusterPending deletes a cluster whose containers cannot be stopped
// yet, and requires the operation to say so.
func deleteClusterPending(t *testing.T, s *Server, name string) map[string]any {
	t.Helper()
	old := clusterDeleteWait
	clusterDeleteWait = 20 * time.Millisecond
	defer func() { clusterDeleteWait = old }()
	op := must(t, s, http.MethodDelete, clusterPath+"/"+name, "")
	if op["status"] != "RUNNING" {
		t.Fatalf("operation %v, want RUNNING: the containers are still there", op["status"])
	}
	if c := must(t, s, http.MethodGet, clusterPath+"/"+name, ""); c["status"] != clusterStopping {
		t.Fatalf("cluster %v, want STOPPING", c["status"])
	}
	return op
}

func clusterContainer(id, name, role string) docker.RunOptions {
	return docker.RunOptions{Name: name, Image: "k3s", Labels: map[string]string{
		docker.LabelResource: id, docker.LabelCluster: "c", docker.LabelRole: role}}
}

// failedClusterServer has a cluster "c" whose start is over, having failed,
// on a Docker Fake that works from here on.
func failedClusterServer(t *testing.T) (*Server, *docker.Fake) {
	t.Helper()
	s := newGKETestServer(t)
	f := docker.NewFakeFor(t)
	f.Images["rancher/k3s:v1.34.12-k3s1"] = true
	f.FailRunNext = []error{errors.New("no")}
	s.UseDocker(f)
	makeCluster(t, s, "c", "default", "")
	if !waitFor(func() bool { return must(t, s, http.MethodGet, clusterPath+"/c", "")["status"] == "ERROR" }) {
		t.Fatal("the start never failed")
	}
	s.gkeMu.Lock() // and its goroutine has let go
	defer s.gkeMu.Unlock()
	return s, f
}

func TestAClusterDeleteAnswersOnceItsContainersAreGone(t *testing.T) {
	s, f := failedClusterServer(t)
	id := s.clusterLink("us-central1-a", "c")
	for name, role := range map[string]string{"x-server": "server", "x-agent-1": "agent"} {
		if _, err := f.Run(context.Background(), clusterContainer(id, name, role)); err != nil {
			t.Fatal(err)
		}
	}

	op := must(t, s, http.MethodDelete, clusterPath+"/c", "")
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("the delete answered with %d containers left: %v", len(left), left)
	}
	if rec, _ := call(t, s, http.MethodGet, clusterPath+"/c", ""); rec.Code != http.StatusNotFound {
		t.Errorf("the cluster answers %d after its delete, want 404", rec.Code)
	}
	if op["status"] != "DONE" || op["endTime"] == nil || op["operationType"] != "DELETE_CLUSTER" {
		t.Errorf("operation %v", op)
	}
}

// Past the wait the client is told the delete is still running and polls,
// which terraform and gcloud were both measured to do.
func TestASlowClusterDeleteIsPolledToDone(t *testing.T) {
	s := newGKETestServer(t)
	s.gkeMu.Lock()
	makeCluster(t, s, "c", "default", "")
	op := deleteClusterPending(t, s, "c")
	if op["endTime"] != nil {
		t.Errorf("an unfinished operation has endTime %v", op["endTime"])
	}
	path := "/v1/projects/nimbus-local/locations/us-central1-a/operations/" + op["name"].(string)
	if got := must(t, s, http.MethodGet, path, ""); got["status"] != "RUNNING" {
		t.Errorf("a poll says %v, want RUNNING", got["status"])
	}
	s.gkeMu.Unlock()
	var got map[string]any
	if !waitFor(func() bool { got = must(t, s, http.MethodGet, path, ""); return got["status"] == "DONE" }) {
		t.Fatalf("the operation never finished: %v", got)
	}
	// The container API's progress is an object; Compute's number would not
	// decode in either client.
	if p, ok := got["progress"]; ok {
		t.Errorf("a finished container operation carries progress %v", p)
	}
	if got["endTime"] == nil {
		t.Error("a finished operation has no endTime")
	}
	if rec, _ := call(t, s, http.MethodGet, clusterPath+"/c", ""); rec.Code != http.StatusNotFound {
		t.Errorf("the operation is DONE and the cluster answers %d", rec.Code)
	}
}

// Measured with gcloud: deleting a cluster still starting took 4 minutes, the
// whole start timeout, because the delete waited for a start that could no
// longer succeed.
func TestDeletingAStartingClusterCancelsTheStart(t *testing.T) {
	for _, held := range []bool{false, true} { // in readiness, or in docker run
		f := docker.NewFakeFor(t)
		f.Images["rancher/k3s:v1.34.12-k3s1"] = true
		ef := enteredFake{Fake: f, entered: make(chan string, 1)}
		if held {
			f.BlockRun = make(chan struct{})
			time.AfterFunc(100*time.Millisecond, func() { close(f.BlockRun) })
		}
		s := newGKETestServer(t)
		s.UseDocker(ef)
		makeCluster(t, s, "c", "default", "")
		<-ef.entered
		began := time.Now()
		op := must(t, s, http.MethodDelete, clusterPath+"/c", "")
		if op["status"] != "DONE" || time.Since(began) > 10*time.Second {
			t.Errorf("held %v: %v after %s", held, op["status"], time.Since(began))
		}
		if left := f.Containers(); len(left) != 0 {
			t.Errorf("held %v: containers left %v", held, left)
		}
	}
}

// The start runs behind the create, so a quick delete can get there first.
func TestAClusterDeletedBeforeItsStartIsNotStarted(t *testing.T) {
	s := newGKETestServer(t)
	f := docker.NewFakeFor(t)
	s.UseDocker(f)
	s.provisionCluster("us-central1-a", "gone")
	id := s.clusterLink("us-central1-a", "c")
	s.store.Put(&core.Resource{Cloud: "gcp", ID: id, Type: TypeGKECluster, Name: "c",
		Body: []byte(`{"name":"c","status":"STOPPING"}`)})
	s.provisionCluster("us-central1-a", "c")
	if len(f.Calls) != 0 {
		t.Errorf("docker was asked to %v", f.Calls)
	}
}

// Deleting twice, as a client does that gave up waiting, must not let the
// second delete take a cluster created under the name since.
func TestASecondDeleteDoesNotTakeTheNextCluster(t *testing.T) {
	s := newGKETestServer(t)
	s.gkeMu.Lock()
	makeCluster(t, s, "c", "default", "")
	first := deleteClusterPending(t, s, "c")
	s.gkeMu.Unlock()
	path := "/v1/projects/nimbus-local/locations/us-central1-a/operations/" + first["name"].(string)
	waitFor(func() bool { return must(t, s, http.MethodGet, path, "")["status"] == "DONE" })
	makeCluster(t, s, "c", "default", "")
	s.finishClusterDelete(context.Background(), "us-central1-a", "c")
	must(t, s, http.MethodGet, clusterPath+"/c", "")
}

// A rescale left over from a pool deleted just before the cluster would only
// hold the cluster's delete up.
func TestARescaleOfAClusterBeingDeletedDoesNothing(t *testing.T) {
	s, f := failedClusterServer(t)
	id := s.clusterLink("us-central1-a", "c")
	if _, err := s.k3s.NewCluster(id, "c"); err != nil {
		t.Fatal(err)
	}
	_ = s.store.Update(id, func(b map[string]any) error { b["status"] = clusterStopping; return nil })
	before := len(f.Calls)
	s.rescale("us-central1-a", "c")
	if after := f.Calls[before:]; len(after) != 0 {
		t.Errorf("the rescale did %v", after)
	}
}

// A Nimbus stopped mid-delete with --persist leaves the cluster STOPPING.
// The restart finishes it: it used to adopt the container and report the
// cluster RUNNING again.
func TestARestartFinishesAClusterDelete(t *testing.T) {
	for _, tc := range []struct {
		name  string
		roles map[string]string
	}{
		{"everything still up", map[string]string{"x-server": "server", "x-agent-1": "agent"}},
		{"only an agent left", map[string]string{"x-agent-1": "agent"}},
		{"already gone", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newGKETestServer(t)
			f := docker.NewFakeFor(t)
			s.UseDocker(f)
			id := s.clusterLink("us-central1-a", "c")
			other := s.clusterLink("us-central1-a", "other")
			for _, c := range []struct{ id, name, status string }{{id, "c", clusterStopping}, {other, "other", "ERROR"}} {
				s.store.Put(&core.Resource{Cloud: "gcp", ID: c.id, Type: TypeGKECluster, Name: c.name,
					Location: "us-central1-a", Body: []byte(`{"name":"` + c.name + `","status":"` + c.status + `"}`)})
			}
			for name, role := range tc.roles {
				if _, err := f.Run(context.Background(), clusterContainer(id, name, role)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.Run(context.Background(), clusterContainer("someone-elses", "keep", "server")); err != nil {
				t.Fatal(err)
			}
			s.reattach(context.Background())
			if left := f.Containers(); len(left) != 1 || left[0].Name != "keep" {
				t.Errorf("containers left: %v, want only the one that is not this cluster's", left)
			}
			if s.store.Exists(id) {
				t.Error("the cluster is still recorded")
			}
			if !s.store.Exists(other) {
				t.Error("a cluster nobody deleted went too")
			}
		})
	}
}

// Requests are served while a restart is still adopting clusters, so a delete
// can be accepted between the adoption finding one and recording it.
func TestAnAdoptionDoesNotUndoADelete(t *testing.T) {
	s := newGKETestServer(t)
	id := s.clusterLink("us-central1-a", "c")
	for status, want := range map[string][2]string{
		clusterStopping: {clusterStopping, clusterStopping}, "PROVISIONING": {"RUNNING", "ERROR"}} {
		for i, ready := range []bool{true, false} {
			s.store.Put(&core.Resource{Cloud: "gcp", ID: id, Type: TypeGKECluster, Name: "c",
				Body: []byte(`{"name":"c","status":"` + status + `"}`)})
			s.setGKEStatus(k3s.Found{Cluster: &k3s.Cluster{ResourceID: id, Port: 6600}, Ready: ready})
			c := must(t, s, http.MethodGet, clusterPath+"/c", "")
			if c["status"] != want[i] {
				t.Errorf("%s, ready %v: status %v, want %s", status, ready, c["status"], want[i])
			}
			if want[i] == "RUNNING" && c["endpoint"] != "127.0.0.1:6600" {
				t.Errorf("endpoint %v", c["endpoint"])
			}
		}
	}
}

// Compute's operation keeps the number its clients read.
func TestAFinishedComputeOperationIsAllTheWayThere(t *testing.T) {
	o := newOperations()
	o.put(&operation{Kind: "compute#operation", SelfLink: "x", Status: "RUNNING"})
	o.finish("x", nil)
	if op := o.get("x"); op.Progress != 100 || op.Status != "DONE" || op.EndTime == "" {
		t.Errorf("finished as %+v", op)
	}
}

// With Docker down there is nothing to remove yet, and dropping the record
// would strand the containers when it comes back.
func TestARestartWithoutDockerKeepsTheClusterToFinishLater(t *testing.T) {
	s := newGKETestServer(t) // Docker unavailable
	id := s.clusterLink("us-central1-a", "c")
	s.store.Put(&core.Resource{Cloud: "gcp", ID: id, Type: TypeGKECluster, Name: "c",
		Location: "us-central1-a", Body: []byte(`{"name":"c","status":"STOPPING"}`)})
	s.reattach(context.Background())
	if c := must(t, s, http.MethodGet, clusterPath+"/c", ""); c["status"] != clusterStopping {
		t.Errorf("status %v, want STOPPING", c["status"])
	}
}

// A cluster still starting when Nimbus stops leaves nothing, as a Cloud Run
// service already did not. Measured 2026-12-11 on all three clouds without
// --persist: a stop 0.1 s after the create left the container behind.
func TestAClusterStillStartingAtShutdownLeavesNothing(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["rancher/k3s:v1.34.12-k3s1"] = true
	f.BlockRun = make(chan struct{})
	ef := enteredFake{Fake: f, entered: make(chan string, 1)}
	s := newGKETestServer(t)
	s.UseDocker(ef)
	makeCluster(t, s, "c", "default", "")
	<-ef.entered
	time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
	s.Shutdown(context.Background())
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left after shutdown: %v", left)
	}
	s.gkeMu.Lock() // the start's goroutine has finished
	defer s.gkeMu.Unlock()
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left once the start ended: %v", left)
	}
}
