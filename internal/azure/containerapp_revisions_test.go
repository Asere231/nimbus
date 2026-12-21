package azure

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Restart, deactivate and activate a revision. az 2.90.0 (_clients.py) POSTs
// .../revisions/{rev}/{restart|activate|deactivate} and reads the answer as
// JSON. Until 2026-12-20 none was served.
func revisionPath(a *scaledApp, verb string) string {
	return appPath("web") + "/revisions/" + str(a.props()["latestRevisionName"]) + "/" + verb
}

func TestARevisionCanBeDeactivatedActivatedAndRestarted(t *testing.T) {
	a := newScaledApp(t, scaleOf(2, 3), nil)
	code, out := do(t, a.srv, http.MethodPost, revisionPath(a, "deactivate"), nil)
	if code != 200 {
		t.Fatalf("deactivate: %d %v", code, out)
	}
	if p := out["properties"].(map[string]any); p["active"] != false || p["replicas"] != 0.0 {
		t.Errorf("a deactivated revision reads %v", p)
	}
	if got := a.replicas(); got != 0 {
		t.Errorf("deactivated with %d replicas", got)
	}
	if code, body := a.get("/"); code != 404 || !strings.Contains(body, "active revision") {
		t.Errorf("an app with no active revision answers %d %s", code, body)
	}
	a.want(0, "inactive, and minReplicas is 2", 0)
	// What a restart of Nimbus does with an app: provision it again.
	if pt, ok := parseTarget(appPath("web")); ok {
		res, _ := a.s.store.Get(appPath("web"))
		_ = provisionContainerApp(a.s, pt, appBody(res))
	}
	if got := a.replicas(); got != 0 {
		t.Errorf("provisioned again while inactive: %d replicas", got)
	}

	code, out = do(t, a.srv, http.MethodPost, revisionPath(a, "activate"), nil)
	if code != 200 || out["properties"].(map[string]any)["active"] != true {
		t.Fatalf("activate: %d %v", code, out)
	}
	if got := a.replicas(); got != 2 {
		t.Errorf("activated with %d replicas, want 2", got)
	}
	if code, _ := a.get("/"); code != 200 {
		t.Errorf("an active app answers %d", code)
	}

	before := map[string]bool{}
	for _, c := range a.f.Containers() {
		if c.Running && c.Labels[docker.LabelRole] == "service" {
			before[c.ID] = true
		}
	}
	code, out = do(t, a.srv, http.MethodPost, revisionPath(a, "restart"), nil)
	if code != 200 || out["name"] != a.props()["latestRevisionName"] {
		t.Fatalf("restart: %d %v", code, out)
	}
	if got := a.replicas(); got != 2 {
		t.Errorf("restarted with %d replicas, want 2", got)
	}
	a.s.waitForProvisions()
	for _, c := range a.f.Containers() {
		if c.Running && before[c.ID] {
			t.Errorf("a restart left %s running: its replicas were not replaced", c.Name)
		}
	}
	if code, _ := do(t, a.srv, http.MethodPost, appPath("web")+"/revisions/web--nope/restart", nil); code != 404 {
		t.Errorf("an unknown revision: %d", code)
	}
}

// A write is a new revision in Azure, and a new revision is active.
func TestAWriteActivatesTheRevision(t *testing.T) {
	a := newScaledApp(t, scaleOf(1, 3), nil)
	do(t, a.srv, http.MethodPost, revisionPath(a, "deactivate"), nil)
	a.put(scaleOf(1, 3), nil)
	a.s.waitForProvisions()
	if got := a.replicas(); got != 1 {
		t.Errorf("after a write: %d replicas, want 1", got)
	}
}
