package azure

import (
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// A cluster of two pools of 2, adopted, with one of the pools in the state
// given.
func twoPools(t *testing.T, cluster, second string, marked bool) (*Server, *docker.Fake, func(method, path string) int) {
	t.Helper()
	srv, s, f := newAKSTestServer(t)
	s.store.Put(&core.Resource{Cloud: "azure", ID: delRG, Type: "Microsoft.Resources/resourceGroups", Name: "rg", ParentID: sub, Body: []byte(`{}`)})
	s.store.Put(&core.Resource{Cloud: "azure", ID: delCluster, Type: typeManagedCluster, Name: "c", ParentID: delRG, Body: []byte(
		`{"properties":{"provisioningState":"` + cluster + `","agentPoolProfiles":[{"name":"one","count":2},{"name":"two","count":2}]}}`)})
	for name, state := range map[string]string{"one": "Succeeded", "two": second} {
		s.store.Put(&core.Resource{Cloud: "azure", ID: delCluster + "/agentPools/" + name, Type: typeAgentPool, Name: name, ParentID: delCluster,
			Deleting: marked && name == "two",
			Body:     []byte(`{"properties":{"provisioningState":"` + state + `","count":2}}`)})
	}
	k3stest.New(t, f).Run("nimbus-aks", delCluster, "c", 1, 2, 3)
	s.reattach(t.Context())
	s.waitForProvisions()
	return s, f, func(method, path string) int {
		code, _ := do(t, srv, method, path, nil)
		return code
	}
}

func checkOnePoolLeft(t *testing.T, when string, s *Server, f *docker.Fake) {
	t.Helper()
	if got := len(f.Containers()); got != 2 {
		t.Errorf("%s: %d nodes, want 2", when, got)
	}
	if s.store.Exists(delCluster + "/agentPools/two") {
		t.Errorf("%s: the pool is still there", when)
	}
	r, _ := s.store.Get(delCluster)
	if strings.Contains(string(r.Body), `"two"`) {
		t.Errorf("%s: the cluster still lists it: %s", when, r.Body)
	}
	if state, _ := stateOf(t, s, delCluster); state != "Succeeded" {
		t.Errorf("%s: the cluster reads %s", when, state)
	}
}

// Until 2026-12-12 a deleted pool's nodes stayed, and stayed across a restart.
func TestDeletingANodePoolRemovesItsNodes(t *testing.T) {
	s, f, call := twoPools(t, "Succeeded", "Succeeded", false)
	f.OnRemove = func(docker.Container) {
		if !s.store.Exists(delCluster + "/agentPools/two") {
			t.Error("the record went before the nodes")
		}
	}
	if code := call("DELETE", delCluster+"/agentPools/two"); code != 202 {
		t.Errorf("the delete answered %d", code)
	}
	checkOnePoolLeft(t, "deleted", s, f)
}

// One cut short is finished once its cluster is there to be scaled.
func TestARestartFinishesTheDeleteOfANodePool(t *testing.T) {
	for _, cluster := range []string{"Succeeded", stateCreating} {
		s, f, _ := twoPools(t, cluster, stateDeleting, true)
		checkOnePoolLeft(t, "cluster "+cluster, s, f)
	}
}

// A cluster's delete takes its pools and every node.
func TestDeletingAClusterTakesItsPools(t *testing.T) {
	s, f, call := twoPools(t, "Succeeded", "Succeeded", false)
	call("DELETE", delCluster)
	if len(f.Containers()) != 0 || s.store.Exists(delCluster) || s.store.Exists(delCluster+"/agentPools/one") {
		t.Errorf("left %v", f.Containers())
	}
}
