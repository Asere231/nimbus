package azure

import (
	"context"
	"testing"
)

// An AKS cluster still starting when Nimbus stops leaves nothing. Measured
// 2026-12-11, no --persist: a stop 0.1 s after the create left
// `nimbus-aks-cs-...` behind, as GKE and EKS did. The engine's own tests
// cover the timings; this is that the cloud calls it.
func TestNoAKSClusterStartsOnceShutdownHasBegun(t *testing.T) {
	_, s, f := newAKSTestServer(t)
	s.Shutdown(context.Background())
	cl, err := s.k3s.NewCluster("id", "c")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.k3s.Start(context.Background(), cl); err == nil || len(f.Containers()) != 0 {
		t.Errorf("Start = %v, containers %v", err, f.Containers())
	}
}
