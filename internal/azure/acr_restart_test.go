package azure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

func acrRestartID(name string) string {
	return "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rg-acr/providers/Microsoft.ContainerRegistry/registries/" + name
}

func putRegistryState(store *core.Store, name, body string) string {
	id := acrRestartID(name)
	store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeRegistry, Name: name,
		Backing: "real", Body: []byte(body)})
	return id
}

// A registry whose creation a --persist restart interrupted BEFORE its
// container existed stays Creating for ever without this, for the AKS
// reason: reattachRegistries only revisits registries it finds a container
// for. Measured 2026-12-06 with az 2.90.0: `az rest --method put` of a
// Basic registry, a SIGTERM the instant it answered, a restart, and `az acr
// show` read Creating at every read for over two minutes with no container
// (1 of 1). SIGTERM 0.3 s in, once `docker run` had been invoked, recovered:
// the container finished and the restart read Succeeded. So a registry
// whose container IS found keeps the existing adoption, and anything
// already settled is untouched.
func TestARegistryInterruptedBeforeItsContainerFailsAfterARestart(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	f := docker.NewFake()
	interrupted := putRegistryState(store, "acrinterrupted", `{"properties":{"provisioningState":"Creating"}}`)
	succeeded := putRegistryState(store, "acrdone", `{"properties":{"provisioningState":"Succeeded"}}`)
	failed := putRegistryState(store, "acrfailed", `{"properties":{"provisioningState":"Failed","error":{"code":"ProvisioningFailed","message":"its own reason"}}}`)
	// Creating, with a running container on the registry port: adopted.
	withContainer := putRegistryState(store, "acrwithcontainer", `{"properties":{"provisioningState":"Creating"}}`)
	if _, err := f.Run(context.Background(), docker.RunOptions{
		Name: "nimbus-acr-acrwithcontainer", Image: "registry:2",
		Ports: map[string]string{"127.0.0.1:45000": "5000"},
		Labels: map[string]string{
			docker.LabelRole: "registry", docker.LabelResource: withContainer,
			docker.LabelRegistry: "acrwithcontainer",
		},
	}); err != nil {
		t.Fatal(err)
	}

	before := map[string][]byte{}
	for _, id := range []string{succeeded, failed} {
		r, _ := store.Get(id)
		before[id] = r.Body
	}

	s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 50 * time.Millisecond, KeepClusters: true}, store, bus)
	s.useDocker(f)
	s.reattach(context.Background())

	state, props := stateOf(t, s, interrupted)
	if state != "Failed" {
		t.Fatalf("a registry interrupted before its container existed reads %q after the restart, want Failed", state)
	}
	e, _ := props["error"].(map[string]any)
	if code := toStr(e["code"]); code != "ProvisioningInterrupted" {
		t.Errorf("its error code is %q, want ProvisioningInterrupted (%v)", code, e)
	}
	msg := toStr(e["message"])
	for _, want := range []string{"restart", "registry", "container", "again"} {
		if !strings.Contains(msg, want) {
			t.Errorf("its error does not say %q: %q", want, msg)
		}
	}

	state, props = stateOf(t, s, withContainer)
	if state != "Succeeded" || props["error"] != nil {
		t.Errorf("a registry whose container was found reads %q with error %v, want Succeeded and no error", state, props["error"])
	}
	for id, was := range before {
		r, _ := store.Get(id)
		if string(r.Body) != string(was) {
			t.Errorf("%s was changed by the restart:\n was %s\n now %s", id, was, r.Body)
		}
	}
}
