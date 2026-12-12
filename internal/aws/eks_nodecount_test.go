package aws

import (
	"net/http"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// Node groups add up. Until 2026-12-12 each brought the cluster to its own
// size: groups of 2 and 3 made 3 nodes, deleting the first took every node but
// one while the second read ACTIVE, and making both at once failed one.
func TestNodeGroupsAddUpToTheClustersNodes(t *testing.T) {
	s, f, _ := interruptedServer(t)
	arn := s.eksClusterARN("c")
	s.store.Put(&core.Resource{ID: arn, Cloud: "aws", Type: typeEKSCluster, Name: "c",
		Body: []byte(`{"name":"c","arn":"` + arn + `","status":"ACTIVE"}`)})
	k3stest.New(t, f).Run("nimbus-eks", arn, "c")
	f.Images["rancher/k3s:v1.34.12-k3s1"] = true
	s.reattach(t.Context())
	s.waitForStarts()

	group := func(name string, size string) {
		rec, _ := restJSON(t, s, http.MethodPost, "/clusters/c/node-groups", `{"nodegroupName":"`+name+`",
			"nodeRole":"arn:aws:iam::000000000000:role/n","subnets":["subnet-1"],
			"scalingConfig":{"minSize":1,"maxSize":5,"desiredSize":`+size+`}}`)
		if rec.Code != 200 {
			t.Fatalf("creating %s: %d %s", name, rec.Code, rec.Body)
		}
	}
	check := func(when string, nodes int, active ...string) {
		t.Helper()
		s.waitForStarts()
		if got := len(f.Containers()); got != nodes {
			t.Errorf("%s: %d nodes, want %d", when, got, nodes)
		}
		for _, name := range active {
			if ng, aerr := s.loadNodegroup("c", name); aerr != nil || ng.Status != "ACTIVE" {
				t.Errorf("%s: %s is %+v", when, name, ng)
			}
		}
	}
	// Both at once, so that the second finds the first under way.
	block := make(chan struct{})
	f.BlockRun = block
	group("n1", "2")
	group("n2", "3")
	close(block)
	check("two groups", 5, "n1", "n2")
	restJSON(t, s, http.MethodDelete, "/clusters/c/node-groups/n1", "")
	eventually(t, "n1 is gone", func() bool { return !s.store.Exists(s.eksNodegroupARN("c", "n1")) })
	check("without the first", 3, "n2")
	restJSON(t, s, http.MethodDelete, "/clusters/c/node-groups/n2", "")
	eventually(t, "n2 is gone", func() bool { return !s.store.Exists(s.eksNodegroupARN("c", "n2")) })
	check("without either", 1)
}
