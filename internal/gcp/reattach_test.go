package gcp

import (
	"context"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/foreigntest"
)

// One store and one Docker daemon serve all three clouds, and the k3s and
// run engines' role labels are shared across them: every cluster's server
// is `server`, a Lambda and a Cloud Function are both `function`, and a
// container app and a Cloud Run service are both `service`. A restart must
// adopt only GCP's own. Before this, measured on a three-cloud --persist
// restart, the GKE cluster came back reading `status: ACTIVE` with an
// `https://` endpoint -- EKS's vocabulary, written by the AWS reattach --
// and GCP's own reattach wrote `RUNNING` and a `masterAuth` into the AKS
// and EKS clusters in turn.
func TestAMultiCloudRestartAdoptsOnlyGCPClustersFunctionsAndServices(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: base, ClusterTimeout: 50 * time.Millisecond, KeepClusters: true}, store, bus)
	f := docker.NewFakeFor(t)
	s.UseDocker(f)
	ctx := context.Background()

	own := []foreigntest.Foreign{
		foreigntest.Add(t, store, f, "gcp", base+"/v1/projects/p/locations/us-central1/clusters/mine", "server", `{"status":"RUNNING"}`),
		foreigntest.Add(t, store, f, "gcp", base+"/v2/projects/p/locations/us-central1/services/mine", "service", `{}`),
		foreigntest.Add(t, store, f, "gcp", base+"/v2/projects/p/locations/us-central1/functions/mine", "function", `{}`),
	}
	others := []foreigntest.Foreign{
		foreigntest.Add(t, store, f, "aws", "arn:aws:eks:us-east-1:000000000000:cluster/eks1", "server", `{"name":"eks1","status":"ACTIVE"}`),
		foreigntest.Add(t, store, f, "azure", "/subscriptions/0/resourceGroups/rg/providers/Microsoft.ContainerService/managedClusters/aks1", "server", `{"properties":{"provisioningState":"Succeeded"}}`),
		foreigntest.Add(t, store, f, "aws", "arn:aws:lambda:us-east-1:000000000000:function:fn1", "function", `{"FunctionName":"fn1"}`),
		foreigntest.Add(t, store, f, "azure", "/subscriptions/0/resourceGroups/rg/providers/Microsoft.App/containerApps/web", "service", `{"properties":{}}`),
	}

	s.reattach(ctx)

	if s.k3s.Get(own[0].ID) == nil {
		t.Error("GCP's own GKE cluster was not adopted")
	}
	if s.services.Get(own[1].ID) == nil {
		t.Error("GCP's own Cloud Run service was not adopted")
	}
	if s.functions.Get(own[2].ID) == nil {
		t.Error("GCP's own Cloud Function was not adopted")
	}
	for _, x := range others {
		switch x.Role {
		case "server":
			foreigntest.CheckUntouched(t, store, x, "k3s", s.k3s.Get(x.ID) != nil)
		case "function":
			foreigntest.CheckUntouched(t, store, x, "Cloud Functions", s.functions.Get(x.ID) != nil)
		default:
			foreigntest.CheckUntouched(t, store, x, "Cloud Run", s.services.Get(x.ID) != nil)
		}
	}
}
