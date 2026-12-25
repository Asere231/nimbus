package azure

import (
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Reset emptied the store and stopped nothing: measured 2026-12-24, a Cloud
// Run container stayed up with no resource behind it until Nimbus stopped.

func TestAResetStopsWhatAzureRuns(t *testing.T) {
	_, s, f := newAKSTestServer(t)
	s.cfg.KeepClusters = true // --persist is about stopping, not about deleting
	for _, d := range deletables {
		d.seed(t, s, f)
	}
	seedCluster(t, s, f, "Succeeded")
	f.OnRemove = func(c docker.Container) {
		if id := c.Labels[docker.LabelResource]; !s.store.Exists(id) || s.store.Wanted(id) {
			t.Errorf("%s went with the record not saying so", c.Name)
		}
	}
	s.store.Reset()
	for _, d := range deletables {
		nothingLeft(t, d.name, s, f, d)
	}
	if s.store.Exists(delCluster) || !s.store.Exists(sub) {
		t.Error("the cluster's record is left, or the subscription is not back")
	}
}

// A cluster and its pools are deleted at once, and the pools' scaling is
// called off by the cluster's delete.
func TestAResetTakesAClusterWithItsPools(t *testing.T) {
	s, f, _ := twoPools(t, "Succeeded", "Succeeded", false)
	s.store.Reset()
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
	if s.store.Exists(delCluster) || s.store.Exists(delCluster+"/agentPools/one") {
		t.Error("a record is left")
	}
}
