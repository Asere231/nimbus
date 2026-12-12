package azure

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// An AKS cluster's delete, from the request to the last container.
//
// Measured 2026-12-12 with --persist, before: the delete answered 202 with
// the record already gone and the containers still up, and a Nimbus stopped
// 0.1 s later left both of them, and their network, with a 404 for the
// cluster. Deleting the resource group did the same.

const delRG = sub + "/resourceGroups/rg"
const delCluster = delRG + "/providers/Microsoft.ContainerService/managedClusters/c"

// seedCluster stores a cluster in the given state with its containers up.
func seedCluster(t *testing.T, s *Server, f *docker.Fake, state string) {
	t.Helper()
	s.store.Put(&core.Resource{Cloud: "azure", ID: delRG, Type: "Microsoft.Resources/resourceGroups", Name: "rg",
		ParentID: sub, Body: []byte(`{"id":"` + delRG + `","name":"rg","location":"eastus"}`)})
	s.store.Put(&core.Resource{Cloud: "azure", ID: delCluster, Type: typeManagedCluster, Name: "c", ParentID: delRG,
		Body: []byte(`{"id":"` + delCluster + `","name":"c","properties":{"provisioningState":"` + state + `","nodeResourceGroup":"MC_c"}}`)})
	s.store.Put(&core.Resource{Cloud: "azure", ID: sub + "/resourceGroups/MC_c", Type: "Microsoft.Resources/resourceGroups",
		Name: "MC_c", ParentID: sub, Body: []byte(`{"tags":{"nimbus-managed-by":"` + delCluster + `"}}`)})
	for name, role := range map[string]string{"x-server": "server", "x-agent-1": "agent"} {
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: name, Image: "k3s", Labels: map[string]string{
			docker.LabelResource: delCluster, docker.LabelCluster: "c", docker.LabelRole: role}}); err != nil {
			t.Fatal(err)
		}
	}
}

func clusterState(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	code, body := do(t, srv, "GET", delCluster, nil)
	if code == 404 {
		return "404"
	}
	return str(body["properties"].(map[string]any)["provisioningState"])
}

func del(t *testing.T, srv *httptest.Server, path string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodDelete, srv.URL+path+"?api-version=2024-09-01", nil)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

func pollDelete(t *testing.T, srv *httptest.Server, res *http.Response) string {
	t.Helper()
	url := res.Header.Get("Azure-AsyncOperation")
	_, body := do(t, srv, "GET", url[strings.Index(url, "/subscriptions/"):], nil)
	return str(body["status"])
}

func TestAnAKSDeleteAnswersOnceItsContainersAreGone(t *testing.T) {
	for _, path := range []string{delCluster, strings.ToLower(delCluster), delRG} {
		srv, s, f := newAKSTestServer(t)
		seedCluster(t, s, f, "Succeeded")
		res := del(t, srv, path)
		if res.StatusCode != 202 {
			t.Fatalf("DELETE %s = %d", path, res.StatusCode)
		}
		if left := f.Containers(); len(left) != 0 {
			t.Errorf("%s: answered with %d containers left", path, len(left))
		}
		if got := clusterState(t, srv); got != "404" {
			t.Errorf("%s: the cluster reads %s after its delete", path, got)
		}
		if got := pollDelete(t, srv, res); got != "Succeeded" {
			t.Errorf("%s: the operation says %s", path, got)
		}
		if s.store.Exists(sub + "/resourceGroups/MC_c") {
			t.Errorf("%s: the node resource group is left", path)
		}
		if got := s.store.Exists(delRG); got == (path == delRG) {
			t.Errorf("%s: resource group exists = %v", path, got)
		}
	}
}

// Whatever else the group held is torn down as before.
func TestAGroupDeletedWithAClusterTakesItsRegistryContainer(t *testing.T) {
	srv, s, f := newAKSTestServer(t)
	seedCluster(t, s, f, "Succeeded")
	id := delRG + "/providers/Microsoft.ContainerRegistry/registries/reg"
	s.store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeRegistry, Name: "reg", ParentID: delRG, Body: []byte(`{}`)})
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: registryContainerName(id, "reg"), Image: "registry"}); err != nil {
		t.Fatal(err)
	}
	del(t, srv, delRG)
	for i := 0; len(f.Containers()) != 0; i++ {
		if i > 200 {
			t.Fatalf("containers left: %v", f.Containers())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Past the wait the client is told the delete is running, and the cluster
// says Deleting throughout, whatever a start or an adoption writes meanwhile.
func TestASlowAKSDeleteIsPolledToSucceeded(t *testing.T) {
	old := aksDeleteWait
	aksDeleteWait = 20 * time.Millisecond
	defer func() { aksDeleteWait = old }()
	for _, path := range []string{delCluster, delRG} {
		srv, s, f := newAKSTestServer(t)
		seedCluster(t, s, f, "Succeeded")
		s.aksDeleteMu.Lock()
		res := del(t, srv, path)
		if got := pollDelete(t, srv, res); res.StatusCode != 202 || got != "InProgress" {
			t.Errorf("%s: %d, operation %s, want 202 and InProgress", path, res.StatusCode, got)
		}
		tgt, _ := parseTarget(delCluster)
		s.setProvisioningState(delCluster, "Succeeded")
		s.failProvision(tgt, s.ops.start(delCluster), &armError{Status: 500, Code: "X"})
		s.failShortCluster(delCluster, 1, 2)
		s.failInterruptedClusters()
		if got := clusterState(t, srv); got != stateDeleting {
			t.Errorf("%s: the cluster reads %s, want Deleting", path, got)
		}
		for _, p := range []string{delCluster, delCluster + "/agentPools/p"} {
			if code, body := do(t, srv, "PUT", p, aksBody(1)); code != 409 {
				t.Errorf("PUT %s while deleting = %d %v, want 409", p, code, body)
			}
		}
		s.aksDeleteMu.Unlock()
		for i := 0; pollDelete(t, srv, res) != "Succeeded"; i++ {
			if i > 200 {
				t.Fatal("the operation never finished")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := clusterState(t, srv); got != "404" || len(f.Containers()) != 0 {
			t.Errorf("%s: cluster %s, containers %v", path, got, f.Containers())
		}
	}
}

// A second delete that gets its turn late must not take a new cluster of
// the same name.
func TestALateAKSDeleteLeavesANewClusterAlone(t *testing.T) {
	_, s, f := newAKSTestServer(t)
	seedCluster(t, s, f, "Creating")
	for _, c := range s.clustersUnder(delCluster) {
		if err := s.finishClusterDelete(context.Background(), c, true); err != nil {
			t.Fatal(err)
		}
	}
	if !s.store.Exists(delCluster) || len(f.Containers()) != 2 {
		t.Errorf("exists %v, containers %v", s.store.Exists(delCluster), f.Containers())
	}
}

// Only clusters at or beneath the id, on a whole segment.
func TestADeleteFindsOnlyTheClustersItWouldTake(t *testing.T) {
	_, s, f := newAKSTestServer(t)
	seedCluster(t, s, f, "Succeeded")
	s.store.Put(&core.Resource{Cloud: "azure", ID: strings.Replace(delCluster, "/rg/", "/rg-two/", 1), Type: typeManagedCluster, Name: "c"})
	for id, want := range map[string]int{delRG: 1, strings.ToUpper(delRG): 1, delCluster: 1, delCluster + "/agentPools/p": 0,
		sub + "/resourceGroups/r": 0, "": 2} {
		if got := len(s.clustersUnder(id)); got != want {
			t.Errorf("clustersUnder(%q) = %d, want %d", id, got, want)
		}
	}
}

func TestARestartFinishesAnAKSDelete(t *testing.T) {
	for _, state := range []string{stateDeleting, "Failed"} {
		_, s, f := newAKSTestServer(t)
		seedCluster(t, s, f, state)
		_ = f.Stop(context.Background(), "x-server") // or the adoption waits for an API
		s.reattach(context.Background())
		finished := state == stateDeleting
		if got := s.store.Exists(delCluster); got == finished {
			t.Errorf("%s: cluster exists = %v after the restart", state, got)
		}
		if got := len(f.Containers()) == 0; got != finished {
			t.Errorf("%s: containers %v", state, f.Containers())
		}
		if got := s.store.Exists(sub + "/resourceGroups/MC_c"); got == finished {
			t.Errorf("%s: node resource group exists = %v", state, got)
		}
		if !s.store.Exists(delRG) {
			t.Errorf("%s: the resource group went too", state)
		}
	}
}

// With Docker down there is nothing to remove yet, and dropping the record
// would strand the containers when it comes back. A live delete goes ahead.
func TestAnAKSDeleteWithDockerDown(t *testing.T) {
	srv, s, f := newAKSTestServer(t)
	seedCluster(t, s, f, stateDeleting)
	f.Unavailable = true
	s.reattach(context.Background())
	if got := clusterState(t, srv); got != stateDeleting {
		t.Errorf("after the restart the cluster reads %s, want Deleting", got)
	}
	do(t, srv, "DELETE", delCluster, nil)
	if got := clusterState(t, srv); got != "404" {
		t.Errorf("after a live delete the cluster reads %s", got)
	}
}

// Measured live: a delete 0.05 s after the create left a Created container.
func TestAnAKSClusterDeletedWhileStartingLeavesNothing(t *testing.T) {
	srv, s, f := newAKSTestServer(t)
	f.BlockRun = make(chan struct{})
	ef := enteredFake{f, make(chan string, 1)}
	s.useDocker(ef)
	do(t, srv, "PUT", delRG, map[string]any{"location": "eastus"})
	do(t, srv, "PUT", delCluster, aksBody(1))
	<-ef.entered
	time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
	do(t, srv, "DELETE", delCluster, nil)
	s.waitForProvisions()
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
	if got := clusterState(t, srv); got != "404" {
		t.Errorf("the cluster reads %s", got)
	}
}

// And one whose start had not begun is not started at all.
func TestAnAKSStartThatFindsItsClusterDeletedDoesNothing(t *testing.T) {
	_, s, f := newAKSTestServer(t)
	tgt, _ := parseTarget(delCluster)
	provision := func() {
		t.Helper()
		if err := s.hookFor(typeManagedCluster).Provision(s, tgt, aksBody(1)); err == nil {
			t.Error("the start succeeded")
		}
		if len(f.Runs) != 0 || s.k3s.Get(delCluster) != nil {
			t.Errorf("%d containers started, registered %v", len(f.Runs), s.k3s.Get(delCluster))
		}
	}
	provision() // gone
	body, _ := json.Marshal(map[string]any{"properties": map[string]any{"provisioningState": stateDeleting}})
	s.store.Put(&core.Resource{Cloud: "azure", ID: delCluster, Type: typeManagedCluster, Name: "c", Body: body})
	provision() // on its way out
}
