package gcp

import (
	"net/http"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

const countPath = "/v1/projects/nimbus-local/locations/us-central1-a/clusters/c"

// gkeWithNodes is a cluster of one pool of two, with as many agents as given.
func gkeWithNodes(t *testing.T, status string, agents ...int) (*Server, *docker.Fake) {
	t.Helper()
	s, f, store := interruptedServer(t)
	f.Images["rancher/k3s:v1.34.12-k3s1"] = true
	id, pool := s.clusterLink("us-central1-a", "c"), `{"name":"default-pool","nodeCount":2,"status":"PROVISIONING"}`
	store.Put(&core.Resource{ID: id, Cloud: "gcp", Type: TypeGKECluster, Name: "c", Location: "us-central1-a",
		Body: []byte(`{"name":"c","status":"` + status + `","nodePools":[` + pool + `]}`)})
	store.Put(&core.Resource{ID: s.nodePoolLink("us-central1-a", "c", "default-pool"), Cloud: "gcp", Type: TypeGKENodePool,
		Name: "default-pool", Location: "us-central1-a", ParentID: id, Body: []byte(pool)})
	k3stest.New(t, f).Run("nimbus-gke", id, "c", agents...)
	s.reattach(t.Context())
	s.waitForStarts()
	return s, f
}

func checkGKE(t *testing.T, when string, s *Server, f *docker.Fake, nodes int) {
	t.Helper()
	if got := len(f.Containers()); got != nodes {
		t.Errorf("%s: %d nodes, want %d", when, got, nodes)
	}
	cluster := storedBody(t, s.store, s.clusterLink("us-central1-a", "c"))
	copied := mapOf(cluster["nodePools"].([]any)[0])
	pool := storedBody(t, s.store, s.nodePoolLink("us-central1-a", "c", "default-pool"))
	if cluster["status"] != "RUNNING" || copied["status"] != "RUNNING" || pool["status"] != "RUNNING" {
		t.Errorf("%s: cluster %v, its copy of the pool %v, the pool %v", when, cluster["status"], copied["status"], pool["status"])
	}
}

// Until 2026-12-12 a default pool read PROVISIONING for good once its size had
// been changed.
func TestAPoolReadsRunningWhenItHasItsNodes(t *testing.T) {
	s, f := gkeWithNodes(t, "PROVISIONING")
	checkGKE(t, "created", s, f, 2)
	for _, size := range []string{"3", "1"} {
		call(t, s, http.MethodPost, countPath+"/nodePools/default-pool/setSize", `{"nodeCount":`+size+`}`)
		s.waitForStarts()
		checkGKE(t, "resized", s, f, int(size[0]-'0'))
	}
}

// A change of size is saved before it is made, so a restart can tell.
func TestARestartFinishesAChangeOfSize(t *testing.T) {
	for _, agents := range [][]int{{}, {1, 2, 3}} {
		s, f := gkeWithNodes(t, "RUNNING", agents...)
		checkGKE(t, "restarted", s, f, 2)
	}
}
