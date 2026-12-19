package aws

import (
	"context"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// An EKS cluster still starting when Nimbus stops leaves nothing. Measured
// 2026-12-11 with aws-cli 1.40.33, no --persist: a stop 0.1 s after
// create-cluster left `nimbus-eks-cs-...` behind, as GKE and AKS did. The
// engine's own tests cover the timings; this is that the cloud calls it.
func TestNoEKSClusterStartsOnceShutdownHasBegun(t *testing.T) {
	s := newEKSTestServer(t)
	f := docker.NewFakeFor(t)
	s.UseDocker(f)
	s.Shutdown(context.Background())
	cl, err := s.K3s().NewCluster("id", "c")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.K3s().Start(context.Background(), cl); err == nil || len(f.Containers()) != 0 {
		t.Errorf("Start = %v, containers %v", err, f.Containers())
	}
}
