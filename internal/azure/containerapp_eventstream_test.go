package azure

import (
	"net/http"
	"strings"
	"testing"
)

// A container app's eventStreamEndpoint must be ITS OWN.
//
// Measured before this was fixed, with az 2.90.0 against a scratch server:
// an app called "web" in environment env1 (group rg1) and another "web" in
// env2 (group rg2) both reported
// https://localhost:4851/_nimbus/containerapps/web/eventstream -- the URL
// was keyed by the app's name alone, so any two apps sharing a name shared
// it. ARM names a container app uniquely by subscription, group and name,
// and real Azure's endpoint carries exactly those
// (`.../subscriptions/{sub}/resourceGroups/{rg}/containerApps/{name}/eventstream`),
// so Nimbus's does too. Not the FQDN, which the routing fix keys by: an app
// with no ingress has no FQDN and still has an event stream.
//
// Nothing serves the URL -- it answered 404 before this change and still
// does. That is recorded in the roadmap, not fixed here.

func eventStreamOf(t *testing.T, body map[string]any) string {
	t.Helper()
	props, _ := body["properties"].(map[string]any)
	got := str(props["eventStreamEndpoint"])
	if got == "" {
		t.Fatalf("no eventStreamEndpoint in %v", body)
	}
	return got
}

func appIn(group, env string) map[string]any {
	body := containerAppBody("nginx:alpine")
	body["properties"].(map[string]any)["managedEnvironmentId"] = "/subscriptions/" +
		DefaultSubscriptionID + "/resourceGroups/" + group + "/providers/Microsoft.App/managedEnvironments/" + env
	return body
}

func TestSameNamedAppsInTwoEnvironmentsHaveTwoEventStreams(t *testing.T) {
	srv, _ := newAppServer(t)
	streams := map[string]string{}
	for _, g := range []struct{ group, env string }{{"rg1", "env1"}, {"rg2", "env2"}} {
		mustPut(t, srv, rgPath(g.group), map[string]any{"location": "eastus"})
		mustPut(t, srv, "/subscriptions/"+DefaultSubscriptionID+"/resourceGroups/"+g.group+
			"/providers/Microsoft.App/managedEnvironments/"+g.env, map[string]any{"location": "eastus"})
		path := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + g.group +
			"/providers/Microsoft.App/containerApps/web"
		code, body := do(t, srv, http.MethodPut, path, appIn(g.group, g.env))
		if code >= 300 {
			t.Fatalf("creating web in %s: %d %v", g.group, code, body)
		}
		streams[g.group] = eventStreamOf(t, body)
	}
	if streams["rg1"] == streams["rg2"] {
		t.Fatalf("two apps named web in two environments share one event stream: %s", streams["rg1"])
	}
	for group, url := range streams {
		want := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + group +
			"/containerApps/web/eventstream"
		if !strings.HasSuffix(url, want) {
			t.Errorf("event stream for %s is %q, want it to end %q", group, url, want)
		}
		// Under /_nimbus, so no ARM route claims it by accident.
		if !strings.Contains(url, "/_nimbus/containerapps/") {
			t.Errorf("event stream %q is not under /_nimbus/containerapps/", url)
		}
	}
}

// One app on its own keeps a filled, STABLE endpoint: azurerm compares
// read-only fields between reads, so a value that moved would be a diff.
func TestAnAppsEventStreamIsStableAcrossReadsAndUpdates(t *testing.T) {
	srv, _ := newAppServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	_, first := do(t, srv, http.MethodPut, appPath("web"), containerAppBody("nginx:alpine"))
	url := eventStreamOf(t, first)
	_, read := do(t, srv, http.MethodGet, appPath("web"), nil)
	if got := eventStreamOf(t, read); got != url {
		t.Errorf("event stream changed between reads: %q then %q", url, got)
	}
	// An update naming the app in different CASING is the same app, so it
	// keeps the casing it was created with.
	upper := strings.Replace(appPath("web"), "/containerApps/web", "/containerApps/WEB", 1)
	_, updated := do(t, srv, http.MethodPut, upper, containerAppBody("nginx:alpine"))
	if got := eventStreamOf(t, updated); got != url {
		t.Errorf("event stream changed after an update: %q then %q", url, got)
	}
}
