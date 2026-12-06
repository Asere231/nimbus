package azure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/foreigntest"
)

func aksRestartID(name string) string {
	return "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rg-ak/providers/Microsoft.ContainerService/managedClusters/" + name
}

func putAKSState(store *core.Store, name, body string) string {
	id := aksRestartID(name)
	store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeManagedCluster, Name: name,
		Backing: "real", Body: []byte(body)})
	return id
}

// A cluster whose creation a --persist restart interrupted BEFORE its
// container existed stays Creating for ever without this: reattach only
// revisits clusters it finds a container for. Measured 2026-12-06 with az
// 2.90.0: `az rest --method put` of a managed cluster, a SIGTERM the
// instant it answered, a restart, and `az aks show` read Creating at every
// read for almost seven minutes -- past the 5-minute cluster timeout --
// with no container at any point (2 of 2 tries). After the restart it is
// Failed, with a reason that says so; a cluster whose container WAS found
// is left to the existing adoption, and anything already settled, or
// another cloud's, is untouched.
func TestAClusterInterruptedBeforeItsContainerFailsAfterARestart(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFake()
	interrupted := putAKSState(store, "aks-interrupted", `{"properties":{"provisioningState":"Creating"}}`)
	succeeded := putAKSState(store, "aks-done", `{"properties":{"provisioningState":"Succeeded"}}`)
	failed := putAKSState(store, "aks-failed", `{"properties":{"provisioningState":"Failed","error":{"code":"ProvisioningFailed","message":"its own reason"}}}`)
	// Creating, with its container: the existing adoption decides it.
	withContainer := foreigntest.Add(t, store, f, "azure", aksRestartID("aks-with-container"), "server",
		`{"properties":{"provisioningState":"Creating"}}`)
	store.Put(&core.Resource{Cloud: "azure", ID: withContainer.ID, Type: typeManagedCluster, Name: "aks-with-container",
		Backing: "real", Body: withContainer.Body})
	// Another cloud's cluster that is still creating is not Azure's to fail.
	eks := "arn:aws:eks:us-east-1:000000000000:cluster/eks1"
	store.Put(&core.Resource{Cloud: "aws", ID: eks, Type: "AWS::EKS::Cluster", Name: "eks1",
		Body: []byte(`{"name":"eks1","status":"CREATING","properties":{"provisioningState":"Creating"}}`)})

	before := map[string][]byte{}
	for _, id := range []string{succeeded, failed, eks} {
		r, _ := store.Get(id)
		before[id] = r.Body
	}

	s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 50 * time.Millisecond, KeepClusters: true}, store, bus)
	s.useDocker(f)
	s.reattach(context.Background())

	state, props := stateOf(t, s, interrupted)
	if state != "Failed" {
		t.Fatalf("a cluster interrupted before its container existed reads %q after the restart, want Failed", state)
	}
	e, _ := props["error"].(map[string]any)
	if code := toStr(e["code"]); code != "ProvisioningInterrupted" {
		t.Errorf("its error code is %q, want ProvisioningInterrupted (%v)", code, e)
	}
	msg := toStr(e["message"])
	for _, want := range []string{"restart", "container", "again"} {
		if !strings.Contains(msg, want) {
			t.Errorf("its error does not say %q: %q", want, msg)
		}
	}

	if _, props := stateOf(t, s, withContainer.ID); props["error"] != nil {
		t.Errorf("a cluster whose container was found got an error from the interrupted rule: %v", props["error"])
	}
	for id, was := range before {
		r, _ := store.Get(id)
		if string(r.Body) != string(was) {
			t.Errorf("%s was changed by the restart:\n was %s\n now %s", id, was, r.Body)
		}
	}
}
