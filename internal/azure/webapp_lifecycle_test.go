package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// doReqQuery is doReq with extra query parameters. doReq appends its own
// `?api-version=`, so a path carrying a query would arrive with two `?`
// and the parameter's value would swallow the api-version -- which is how
// the first version of the soft-restart test below "failed": the server
// was right and the request was malformed.
func doReqQuery(t *testing.T, s *Server, method, path, query string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(method, path+"?api-version=2025-05-01&"+query, nil))
	return rec
}

// Stop, start and restart act on a FUNCTION APP, as they already do on a
// code site and a container one.
//
// Measured with az 2.90.0 on 2026-12-15, against the azure-functions
// example running its real container: `az functionapp stop` exited 0, the
// site still read Running, the container was still Up, and the hostname
// still answered 200 -- while the same verb on a container site and on a
// code site left each Stopped with a 403 and no container. So the verb was
// accepted and did nothing, which is the state this project keeps finding
// to be worse than a refusal: the configuration says the app is off and
// the app is serving.
//
// The only thing excluding them was one bail-out in siteLifecycleAction.
// siteRuns already answered yes for a function app, reprovisionSite
// already goes through the shared Microsoft.Web/sites hook, and a stopped
// site's state already survives a --persist restart -- measured on a
// container site, Stopped before and Stopped after, 403, no container.
func TestStopStartRestartAFunctionApp(t *testing.T) {
	s, f := newWebRunServer(t)
	f.Images[pythonFunctionImage] = true
	id := webRunSite + "fnlife"
	putResource(t, s, id, `{"location":"eastus","kind":"functionapp,linux","properties":{}}`)
	s.waitForProvisions()
	if containersFor(f, id) == 0 {
		t.Fatal("no container to stop")
	}

	if rec := doReq(t, s, http.MethodPost, id+"/stop", ""); rec.Code != 200 {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body)
	}
	s.waitForProvisions()
	if n := containersFor(f, id); n != 0 {
		t.Errorf("after stop %d containers remain", n)
	}
	props, _ := siteBody(t, s, id)["properties"].(map[string]any)
	if str(props["state"]) != "Stopped" {
		t.Errorf("state after stop = %q, want Stopped", props["state"])
	}

	// The hostname answers 403 SiteStopped, the same as a code or
	// container site. Microsoft's stop page says NOTHING about what a
	// stopped app serves (read 2026-12-15), so the status and the code
	// are Nimbus's own choice -- and answering a function app
	// differently from the other two kinds would be a second choice
	// with nothing behind it.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://fnlife."+s.functionsSuffix()+"/api/hello", nil)
	req.Host = "fnlife." + s.functionsSuffix()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("a stopped function app's hostname answered %d, want 403: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "SiteStopped") {
		t.Errorf("the refusal does not say SiteStopped: %s", rec.Body)
	}
	// The message names the command for THIS kind of site. Until
	// 2026-12-15 a stopped function app was told to run `az webapp
	// start`, which is not what a person with a function app reaches
	// for -- and the message is the whole of the diagnosis.
	if !strings.Contains(rec.Body.String(), "az functionapp start") {
		t.Errorf("a stopped function app is not told how to start one: %s", rec.Body)
	}

	// An update must not bring a stopped function app back.
	putResource(t, s, id, `{"location":"eastus","kind":"functionapp,linux","properties":{"siteConfig":{"appSettings":[{"name":"X","value":"1"}]}}}`)
	s.waitForProvisions()
	if n := containersFor(f, id); n != 0 {
		t.Errorf("an update started a stopped function app (%d containers)", n)
	}

	if rec := doReq(t, s, http.MethodPost, id+"/start", ""); rec.Code != 200 {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	s.waitForProvisions()
	if containersFor(f, id) == 0 {
		t.Error("start did not run the container again")
	}
	props, _ = siteBody(t, s, id)["properties"].(map[string]any)
	if str(props["state"]) != "Running" {
		t.Errorf("state after start = %q, want Running", props["state"])
	}

	before := len(f.Calls)
	if rec := doReq(t, s, http.MethodPost, id+"/restart", ""); rec.Code != 200 {
		t.Fatalf("restart = %d %s", rec.Code, rec.Body)
	}
	s.waitForProvisions()
	ran := false
	for _, c := range f.Calls[before:] {
		if strings.HasPrefix(c, "run ") {
			ran = true
		}
	}
	if !ran {
		t.Errorf("restart ran no container: %v", f.Calls[before:])
	}
}

// A restart honours softRestart and synchronous, the two query parameters
// Microsoft's Restart page documents (read 2026-12-15):
//
//	softRestart: "Specify true to apply the configuration settings and
//	restarts the app only if necessary. By default, the API always
//	restarts and reprovisions the app."
//	synchronous: "Specify true to block until the app is restarted. By
//	default, it is set to false, and the API responds immediately
//	(asynchronous)."
//
// So a soft restart of a site whose spec has not changed must NOT replace
// the container, where a plain restart always does. Both answer 200;
// neither is an error.
func TestARestartHonoursSoftRestart(t *testing.T) {
	s, f := newWebRunServer(t)
	id := webRunSite + "soft"
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)
	s.waitForProvisions()

	runs := func(from int) int {
		n := 0
		for _, c := range f.Calls[from:] {
			if strings.HasPrefix(c, "run ") {
				n++
			}
		}
		return n
	}

	// softRestart=true on an unchanged site: nothing to apply, so the
	// container is left alone.
	before := len(f.Calls)
	if rec := doReqQuery(t, s, http.MethodPost, id+"/restart", "softRestart=true"); rec.Code != 200 {
		t.Fatalf("soft restart = %d %s", rec.Code, rec.Body)
	}
	s.waitForProvisions()
	if n := runs(before); n != 0 {
		t.Errorf("a soft restart of an unchanged site ran %d containers, want 0: %v", n, f.Calls[before:])
	}
	if containersFor(f, id) == 0 {
		t.Error("a soft restart removed the container")
	}

	// A plain restart always reprovisions.
	before = len(f.Calls)
	if rec := doReq(t, s, http.MethodPost, id+"/restart", ""); rec.Code != 200 {
		t.Fatalf("restart = %d %s", rec.Code, rec.Body)
	}
	s.waitForProvisions()
	if n := runs(before); n == 0 {
		t.Errorf("a plain restart ran no container: %v", f.Calls[before:])
	}

	// synchronous=true is accepted and answers 200. Nimbus's restart is
	// already awaited by its caller, so the parameter changes nothing it
	// can observe -- what matters is that a client sending it is not
	// refused.
	if rec := doReqQuery(t, s, http.MethodPost, id+"/restart", "synchronous=true"); rec.Code != 200 {
		t.Fatalf("synchronous restart = %d %s", rec.Code, rec.Body)
	}
	if rec := doReqQuery(t, s, http.MethodPost, id+"/restart", "softRestart=false&synchronous=false"); rec.Code != 200 {
		t.Fatalf("restart with both false = %d %s", rec.Code, rec.Body)
	}
}

// A soft restart leaves a site alone and the CONFIGURATION still reaches
// it, which is the half that makes the no-op honest: Nimbus applies a
// config change in the write that makes it, so there is nothing for a
// restart to apply afterwards. Without this case the test above is
// satisfied by a soft restart that merely ignores everything.
func TestAConfigChangeReachesASiteWithoutARestart(t *testing.T) {
	s, f := newWebRunServer(t)
	id := webRunSite + "soft2"
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)
	s.waitForProvisions()

	// Change the image through the config child, which folds into the
	// site. That write already re-runs the site, so the container is
	// stopped first to leave the site needing a start.
	if rec := doReq(t, s, http.MethodPost, id+"/stop", ""); rec.Code != 200 {
		t.Fatalf("stop = %d", rec.Code)
	}
	s.waitForProvisions()
	if rec := doReq(t, s, http.MethodPost, id+"/start", ""); rec.Code != 200 {
		t.Fatalf("start = %d", rec.Code)
	}
	s.waitForProvisions()

	before := len(f.Calls)
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|httpd:alpine"}}}`)
	s.waitForProvisions()
	applied := false
	for _, c := range f.Calls[before:] {
		if strings.Contains(c, "httpd:alpine") {
			applied = true
		}
	}
	if !applied {
		t.Errorf("the changed image never reached a container: %v", f.Calls[before:])
	}
}
