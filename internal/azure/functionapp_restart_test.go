package azure

import (
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A function app's container is restarted when its host exits.
//
// Measured in Milestone 28, with a queue trigger in the example: Nimbus
// was stopped for about thirty seconds, the queue listener's storage calls
// failed six times ("Network is unreachable"), and the host logged
//
//	An unhandled exception has occurred. Host is shutting down.
//
// then stopped every listener and EXITED 0. That is by design -- App
// Service restarts the worker -- and Nimbus ran the container with no
// restart policy, so after Nimbus came back the function app was gone:
// the HTTP trigger did not answer, the timer never fired again, and
// Terraform read the site back clean. Accepted, and then quietly nothing.
//
// Driven through provisionFunctionApp rather than by asserting a builder's
// return value, because the wiring is the thing that can be forgotten.
func TestAFunctionAppIsRestartedWhenItsHostExits(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	// The readiness probe is a real HTTP GET and cannot succeed against
	// the Fake, so it is bounded tightly; the container is started before
	// the probe runs, which is all this asserts about.
	s := New(Config{PublicURL: "https://localhost:4701", DataDir: t.TempDir(),
		ClusterTimeout: 200 * time.Millisecond}, store, bus)
	f := docker.NewFakeFor(t)
	f.Images[pythonFunctionImage] = true
	s.useDocker(f)

	const siteID = "/subscriptions/0/resourceGroups/rg/providers/Microsoft.Web/sites/fnr"
	tg := target{Kind: "resource", ID: siteID, Name: "fnr", Type: typeFunctionApp}
	body := map[string]any{"kind": "functionapp,linux"}
	store.Put(&core.Resource{Cloud: "azure", ID: siteID, Body: []byte(`{}`)})
	_ = provisionFunctionApp(s, tg, body)

	started := 0
	for _, c := range f.Containers() {
		if c.Labels[docker.LabelResource] != siteID {
			continue
		}
		started++
		opts, _ := f.LastRunOptionsFor(c.Name)
		if opts.Restart != "unless-stopped" {
			t.Errorf("the function app's container %s has restart policy %q; a host that "+
				"shuts itself down after a storage outage would stay down for ever", c.Name, opts.Restart)
		}
	}
	if started == 0 {
		t.Fatal("no function app container was started, so nothing was checked")
	}
}
