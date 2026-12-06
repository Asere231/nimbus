package azure

import (
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// waitForProvisions must not return while a resource's background
// provisioning is still running: it is what makes "provisioning has
// settled" exact for a test, where polling provisioningState cannot see the
// state.json write that follows it (Store.Update makes the change visible
// first). Without it TestAnAppsFQDNSurvivesARestart returned with that write
// still to land in its temp directory: "TempDir RemoveAll cleanup: ...
// directory not empty", 2 in 30 runs under -race on 2026-12-06. The start
// is held inside its container run, so the app is provably still Creating
// when the wait is asked; a wait that does not cover provisioning returns
// at once and fails here.
func TestWaitingForProvisionsWaitsForTheBackgroundProvision(t *testing.T) {
	s, store := fqdnServer(t, "")
	f := s.apps.Docker().(*docker.Fake)
	f.BlockRun = make(chan struct{})
	sput(t, s, "/subscriptions/"+DefaultSubscriptionID+"/resourceGroups/rg-us", map[string]any{"location": "eastus"})
	sput(t, s, fqdnEnvPath("rg-us", "cae"), map[string]any{"location": "eastus"})
	sput(t, s, fqdnAppPath("rg-us", "web"), fqdnAppBody(fqdnEnvPath("rg-us", "cae")))

	done := make(chan struct{})
	go func() { s.waitForProvisions(); close(done) }()
	select {
	case <-done:
		t.Fatal("waitForProvisions returned while the app's provisioning was still running")
	case <-time.After(200 * time.Millisecond):
	}
	if !store.Exists(fqdnAppPath("rg-us", "web")) {
		t.Fatal("the app was not stored")
	}
	app, _ := getResource(t, s, fqdnAppPath("rg-us", "web"))
	if state := str(app["properties"].(map[string]any)["provisioningState"]); state != "Creating" {
		t.Fatalf("the provisioning was meant to be held in flight, but the app is %q", state)
	}

	close(f.BlockRun)
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("waitForProvisions never returned after the held start was released")
	}
}
