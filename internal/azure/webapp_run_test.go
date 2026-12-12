package azure

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A container web app RUNS (2026-12-11).
//
// Measured before this: a site whose linuxFxVersion is DOCKER|image, made
// with `az webapp create --container-image-name nginx:alpine` or with
// azurerm_linux_web_app's application_stack.docker_image_name, started no
// container at all, and its defaultHostName answered 404
// FunctionAppNotFound -- every engine step was gated on isFunctionApp.
//
// Microsoft's "Configure a custom container" page (learn.microsoft.com,
// azure/app-service/configure-custom-container, read 2026-12-11) is the
// spec for what runs: "By default, App Service assumes your custom
// container listens on port 80. If your container listens to a different
// port, set the WEBSITES_PORT app setting"; "the App Service app settings
// are automatically injected into the process as environment variables";
// and DOCKER_REGISTRY_SERVER_URL, _USERNAME and _PASSWORD are "reserved
// variable names" that are "not exposed to the application".

const webRunSite = "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rgweb/providers/Microsoft.Web/sites/"

// newWebRunServer is a server against the Fake whose readiness probe gives
// up quickly: it is a real HTTP GET and can never succeed against the
// Fake, and the container is run before the probe, which is what these
// tests assert about.
func newWebRunServer(t *testing.T) (*Server, *docker.Fake) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: "https://localhost:4701", DataDir: t.TempDir(),
		ClusterTimeout: 100 * time.Millisecond}, store, bus)
	f := docker.NewFake()
	for _, img := range []string{"index.docker.io/nginx:alpine", "nginx:alpine", "httpd:alpine"} {
		f.Images[img] = true
	}
	s.useDocker(f)
	putResource(t, s, "/subscriptions/"+DefaultSubscriptionID+"/resourceGroups/rgweb", `{"location":"eastus"}`)
	return s, f
}

// runFor is the run options of the newest container carrying id's label.
func runFor(t *testing.T, f *docker.Fake, id string) (docker.RunOptions, bool) {
	t.Helper()
	for _, c := range f.Containers() {
		if c.Labels[docker.LabelResource] == id {
			return f.LastRunOptionsFor(c.Name)
		}
	}
	return docker.RunOptions{}, false
}

func containersFor(f *docker.Fake, id string) int {
	n := 0
	for _, c := range f.Containers() {
		if c.Labels[docker.LabelResource] == id {
			n++
		}
	}
	return n
}

func TestAContainerWebAppRunsItsImage(t *testing.T) {
	s, f := newWebRunServer(t)
	id := webRunSite + "web1"
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{
		"linuxFxVersion":"DOCKER|index.docker.io/nginx:alpine",
		"appSettings":[
			{"name":"GREETING","value":"hi"},
			{"name":"WEBSITES_PORT","value":"8000"},
			{"name":"DOCKER_REGISTRY_SERVER_URL","value":"https://index.docker.io"},
			{"name":"DOCKER_REGISTRY_SERVER_PASSWORD","value":"secret"}]}}}`)
	s.waitForProvisions()

	opts, ok := runFor(t, f, id)
	if !ok {
		t.Fatal("no container was run for a DOCKER| site")
	}
	if opts.Image != "index.docker.io/nginx:alpine" {
		t.Errorf("image = %q, want the one linuxFxVersion names", opts.Image)
	}
	if opts.Env["GREETING"] != "hi" || opts.Env["WEBSITES_PORT"] != "8000" {
		t.Errorf("app settings are not the environment: %v", opts.Env)
	}
	for k := range opts.Env {
		if strings.HasPrefix(k, "DOCKER_REGISTRY_SERVER_") {
			t.Errorf("reserved setting %s was exposed to the application", k)
		}
	}
	published := false
	for _, cport := range opts.Ports {
		if cport == "8000" {
			published = true
		}
	}
	if !published {
		t.Errorf("WEBSITES_PORT=8000 was not the container port: %v", opts.Ports)
	}
	if opts.Restart != "unless-stopped" {
		t.Errorf("restart policy = %q; App Service restarts a container that exits", opts.Restart)
	}
}

func TestAContainerWebAppDefaultsToPort80(t *testing.T) {
	s, f := newWebRunServer(t)
	id := webRunSite + "web80"
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{
		"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)
	s.waitForProvisions()
	opts, ok := runFor(t, f, id)
	if !ok {
		t.Fatal("no container was run")
	}
	for _, cport := range opts.Ports {
		if cport != "80" {
			t.Errorf("container port %q, want 80 with no WEBSITES_PORT", cport)
		}
	}
	if len(opts.Ports) == 0 {
		t.Error("nothing was published")
	}
}

// The control: a code-runtime site still starts nothing. Running Python,
// Node or .NET needs App Service base images and a build step, which is
// its own job, and this one must not quietly claim it.
func TestACodeRuntimeWebAppStillStartsNothing(t *testing.T) {
	s, f := newWebRunServer(t)
	id := webRunSite + "py1"
	putResource(t, s, id, `{"location":"eastus","kind":"app,linux","properties":{"siteConfig":{
		"linuxFxVersion":"PYTHON|3.11"}}}`)
	s.waitForProvisions()
	if n := containersFor(f, id); n != 0 {
		t.Errorf("a PYTHON|3.11 site started %d containers", n)
	}
}

func doReq(t *testing.T, s *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(method, path+"?api-version=2025-05-01", strings.NewReader(body)))
	return rec
}

func siteBody(t *testing.T, s *Server, id string) map[string]any {
	t.Helper()
	res, err := s.store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	var b map[string]any
	if err := json.Unmarshal(res.Body, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

// az updates a site through its config CHILDREN, not the site: measured
// with az 2.90.0, `az webapp config container set` sends PATCH
// .../config/web and `az webapp config appsettings set` sends PUT
// .../config/appsettings. Both answered 200 and the site kept its old
// image and settings -- the update was silently lost, for function apps
// as well. They fold into the site now, for EVERY site.
func TestConfigWritesFoldIntoTheSite(t *testing.T) {
	s, _ := newWebRunServer(t)
	for _, c := range []struct{ name, body string }{
		{"webf", `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine",
			"appSettings":[{"name":"OLD","value":"1"}]}}}`},
		{"fnf", `{"location":"eastus","kind":"functionapp,linux","properties":{"siteConfig":{"linuxFxVersion":"PYTHON|3.11",
			"appSettings":[{"name":"OLD","value":"1"}]}}}`},
	} {
		id := webRunSite + c.name
		putResource(t, s, id, c.body)
		s.waitForProvisions()

		if rec := doReq(t, s, http.MethodPatch, id+"/config/web",
			`{"properties":{"linuxFxVersion":"DOCKER|httpd:alpine","alwaysOn":true}}`); rec.Code != 200 {
			t.Fatalf("%s: PATCH config/web = %d %s", c.name, rec.Code, rec.Body)
		}
		if rec := doReq(t, s, http.MethodPut, id+"/config/appsettings",
			`{"properties":{"NEW":"2"}}`); rec.Code != 200 {
			t.Fatalf("%s: PUT config/appsettings = %d %s", c.name, rec.Code, rec.Body)
		}
		s.waitForProvisions()

		b := siteBody(t, s, id)
		props, _ := b["properties"].(map[string]any)
		cfg, _ := props["siteConfig"].(map[string]any)
		if got := str(cfg["linuxFxVersion"]); got != "DOCKER|httpd:alpine" {
			t.Errorf("%s: linuxFxVersion after PATCH config/web = %q", c.name, got)
		}
		if cfg["alwaysOn"] != true {
			t.Errorf("%s: alwaysOn was not merged: %v", c.name, cfg["alwaysOn"])
		}
		settings := map[string]string{}
		for _, raw := range toList(cfg["appSettings"]) {
			e, _ := raw.(map[string]any)
			settings[str(e["name"])] = str(e["value"])
		}
		if settings["NEW"] != "2" || settings["OLD"] != "" {
			t.Errorf("%s: appSettings after PUT config/appsettings = %v, want exactly NEW=2", c.name, settings)
		}
	}
}

// And for a container site the fold RE-RUNS it, so the update changes
// what answers.
func TestAConfigUpdateReRunsAContainerWebApp(t *testing.T) {
	s, f := newWebRunServer(t)
	id := webRunSite + "webu"
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)
	s.waitForProvisions()
	if rec := doReq(t, s, http.MethodPatch, id+"/config/web",
		`{"properties":{"linuxFxVersion":"DOCKER|httpd:alpine"}}`); rec.Code != 200 {
		t.Fatalf("PATCH config/web = %d %s", rec.Code, rec.Body)
	}
	s.waitForProvisions()
	opts, ok := runFor(t, f, id)
	if !ok || opts.Image != "httpd:alpine" {
		t.Errorf("after the image update the container runs %q (found %v), want httpd:alpine", opts.Image, ok)
	}
}

// stop, start and restart are POST actions that answered 200 and did
// nothing: measured, `az webapp stop` left state Running. On a container
// site they now act. A stopped site's hostname answers 403 in Nimbus's own
// wording: real Azure shows a "stopped" page whose status no source gives.
func TestStopStartRestartAContainerWebApp(t *testing.T) {
	s, f := newWebRunServer(t)
	id := webRunSite + "webs"
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)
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
		t.Errorf("state after stop = %q", props["state"])
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://webs."+s.functionsSuffix()+"/", nil)
	req.Host = "webs." + s.functionsSuffix()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("a stopped site's hostname answered %d, want 403: %s", rec.Code, rec.Body)
	}

	// An update must not bring a stopped site back.
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|httpd:alpine"}}}`)
	s.waitForProvisions()
	if n := containersFor(f, id); n != 0 {
		t.Errorf("an update started a stopped site (%d containers)", n)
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
		t.Errorf("state after start = %q", props["state"])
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

// Deleting a container site removes its container.
func TestDeletingAContainerWebAppRemovesItsContainer(t *testing.T) {
	s, f := newWebRunServer(t)
	id := webRunSite + "webd"
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)
	s.waitForProvisions()
	if containersFor(f, id) == 0 {
		t.Fatal("no container to delete")
	}
	if rec := doReq(t, s, http.MethodDelete, id, ""); rec.Code >= 300 {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if n := containersFor(f, id); n != 0 {
		t.Errorf("after delete %d containers remain", n)
	}
}

// A stop is saved before the container goes, so a Nimbus killed in between
// leaves a Stopped site running. Measured 2026-12-12 with a kill -9 at 0.05 s:
// the restart adopted the container and kept it.
func TestARestartStopsAStoppedSitesContainer(t *testing.T) {
	s, f := newWebRunServer(t)
	for _, name := range []string{"webs", "webr"} {
		putResource(t, s, webRunSite+name, `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)
	}
	s.waitForProvisions()
	err := s.store.Update(webRunSite+"webs", func(b map[string]any) error {
		b["properties"].(map[string]any)["state"] = "Stopped"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.reattach(context.Background())
	if n := containersFor(f, webRunSite+"webs"); n != 0 {
		t.Errorf("the stopped site has %d containers after a restart", n)
	}
	if containersFor(f, webRunSite+"webr") != 1 {
		t.Error("the running site lost its container")
	}
}

// What a site is to run and that it is unfinished go in one write: killed
// between two, an accepted change or start would read finished.
func TestASiteChangeIsSavedUnfinishedInOneWrite(t *testing.T) {
	s, _ := newWebRunServer(t)
	id := webRunSite + "webo"
	putResource(t, s, id, `{"location":"eastus","properties":{"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)
	s.waitForProvisions()
	updates := func(f func()) int {
		count := func() (n int) {
			for _, e := range s.bus.History() {
				if e.Kind == "resource" && e.Action == "update" && e.Note == "" && e.ResourceID == id {
					n++
				}
			}
			return n
		}
		before := count()
		f()
		s.waitForProvisions()
		return count() - before
	}
	// The change, and then how it ended.
	if n := updates(func() {
		doReq(t, s, http.MethodPatch, id+"/config/web", `{"properties":{"linuxFxVersion":"DOCKER|httpd:alpine"}}`)
	}); n != 2 {
		t.Errorf("a config change took %d writes, want 2", n)
	}
	doReq(t, s, http.MethodPost, id+"/stop", "")
	if n := updates(func() { doReq(t, s, http.MethodPost, id+"/start", "") }); n != 2 {
		t.Errorf("a start took %d writes, want 2", n)
	}
}
