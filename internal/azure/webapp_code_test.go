package azure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// Code-runtime web apps run (2026-12-12): PYTHON|, NODE| and DOTNETCORE|.
//
// Measured before this with az 2.90.0 and azurerm 4.81.0: a create of each
// succeeded and planned clean, nothing ran, the hostname was a 404, and a
// deploy was a 404 from the deployment site on both /api/publish and
// /api/zipdeploy.

// newCodeSiteServer is a server whose containers answer, so a start ends.
func newCodeSiteServer(t *testing.T) (*Server, *docker.Fake) {
	t.Helper()
	dir := t.TempDir()
	f := docker.NewFakeFor(t)
	f.Answer, f.ExitOnRun = true, onlySteps
	for _, image := range codeImages {
		f.Images[image] = true
	}
	f.Images[pythonFunctionImage] = true
	f.Images["nginx:alpine"] = true
	s := codeSiteServerOn(t, f, dir)
	putResource(t, s, "/subscriptions/"+DefaultSubscriptionID+"/resourceGroups/rgweb", `{"location":"eastus"}`)
	t.Cleanup(f.Shut)
	return s, f
}

// codeSiteServerOn is one Nimbus process over a data directory.
func codeSiteServerOn(t *testing.T, f *docker.Fake, dir string) *Server {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, dir)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: "https://localhost:4701", DataDir: dir, ClusterTimeout: 30 * time.Second}, store, bus)
	s.useDocker(f)
	t.Cleanup(s.waitForProvisions)
	return s
}

func codeSite(t *testing.T, s *Server, name, fx, more string) string {
	t.Helper()
	id := webRunSite + name
	putResource(t, s, id, `{"location":"eastus","kind":"app,linux","properties":{"siteConfig":{"linuxFxVersion":"`+fx+`"`+more+`}}}`)
	s.waitForProvisions()
	return id
}

// attempts counts how often a start has got as far as docker.
func attempts(f *docker.Fake) (n int) {
	for _, c := range f.AllCalls() {
		if c == "available" {
			n++
		}
	}
	return n
}

// toHost sends a request to one of a site's hostnames.
func toHost(s *Server, method, host, path string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Host = host
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func siteProps(t *testing.T, s *Server, id string) map[string]any {
	t.Helper()
	p, _ := siteBody(t, s, id)["properties"].(map[string]any)
	return p
}

// appEnds makes every container that is not placing code end as it starts, with
// this code.
func appEnds(code int) func(docker.RunOptions) (int, bool) {
	return func(o docker.RunOptions) (int, bool) {
		if isStep(o) {
			return 0, true
		}
		return code, true
	}
}

// isStep reports the container that puts a site's code in its volume.
func isStep(o docker.RunOptions) bool { return o.Labels[docker.LabelRole] == run.RoleStep }

func onlySteps(o docker.RunOptions) (int, bool) { return 0, isStep(o) }

// stepsFor are the containers that have placed code for a site, oldest first.
func stepsFor(f *docker.Fake, id string) (steps []docker.RunOptions) {
	for _, o := range f.AllRuns() {
		if isStep(o) && o.Labels[docker.LabelResource] == id {
			steps = append(steps, o)
		}
	}
	return steps
}

// startsOf counts the containers started that were not placing code.
func startsOf(f *docker.Fake) (n int) {
	for _, o := range f.AllRuns() {
		if !isStep(o) {
			n++
		}
	}
	return n
}

// placedCode is the directory whose code a site was last given.
func placedCode(t *testing.T, f *docker.Fake, id string) string {
	t.Helper()
	steps := stepsFor(f, id)
	if len(steps) == 0 {
		t.Fatal("the site was given no code")
	}
	for host, in := range steps[len(steps)-1].VolumesRO {
		if in == stepCode {
			return host
		}
	}
	t.Fatal("the step has no code")
	return ""
}

// With no code deployed a site runs Microsoft's own image, which answers with
// its welcome page. The ports are the images' own (EXPOSE and ENV PORT).
func TestACodeWebAppRunsItsRuntimesImage(t *testing.T) {
	s, f := newCodeSiteServer(t)
	for _, c := range []struct{ name, fx, image, port string }{
		{"py", "PYTHON|3.11", "mcr.microsoft.com/appsvc/python:3.11_", "8000"},
		{"nd", "NODE|22-lts", "mcr.microsoft.com/appsvc/node:22-lts_", "8080"},
		{"dn", "DOTNETCORE|8.0", "mcr.microsoft.com/appsvc/dotnetcore:8.0_", "8080"},
	} {
		id := codeSite(t, s, c.name, c.fx, `,"appSettings":[{"name":"GREETING","value":"hi"}]`)
		opts, _ := runFor(t, f, id)
		if !strings.HasPrefix(opts.Image, c.image) || f.BuildCount() != 0 {
			t.Errorf("%s runs %s, want %s as it is", c.fx, opts.Image, c.image)
		}
		if len(stepsFor(f, id)) != 0 {
			t.Errorf("%s: an undeployed site was given code", c.fx)
		}
		for _, p := range opts.Ports {
			if p != c.port {
				t.Errorf("%s listens on %s, want %s", c.fx, p, c.port)
			}
		}
		if opts.Env["GREETING"] != "hi" || opts.Env["WEBSITE_SITE_NAME"] != c.name {
			t.Errorf("%s: environment %v", c.fx, opts.Env)
		}
		// The image reports to Microsoft otherwise.
		if opts.Env["ORYX_DISABLE_TELEMETRY"] != "true" || opts.Env["WEBSITE_USE_DIAGNOSTIC_SERVER"] != "false" {
			t.Errorf("%s: the image may phone home: %v", c.fx, opts.Env)
		}
		if opts.Restart != "unless-stopped" || len(opts.Args) != 0 {
			t.Errorf("%s: restart %q, args %v", c.fx, opts.Restart, opts.Args)
		}
		if got := toHost(s, "GET", c.name+"."+s.functionsSuffix(), "/", nil).Code; got != 200 {
			t.Errorf("%s: its hostname answered %d", c.fx, got)
		}
		if st := str(siteProps(t, s, id)["provisioningState"]); st != "Succeeded" {
			t.Errorf("%s: state %s", c.fx, st)
		}
	}
}

// Every runtime `az webapp create` is offered has an image here.
func TestEveryListedWebRuntimeHasAnImage(t *testing.T) {
	for _, r := range webAppRuntimes {
		for _, v := range r.versions {
			if codeImages[strings.ToLower(v)] == "" {
				t.Errorf("%s is listed and has no image", v)
			}
		}
	}
	if len(codeImages) != 7 {
		t.Errorf("%d images, want Python 3.10 to 3.13, Node 20 and 22, .NET 8", len(codeImages))
	}
}

func TestACodeWebAppsPortAndStartupCommand(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "cmd", "PYTHON|3.11",
		`,"appCommandLine":"gunicorn --bind=0.0.0.0:9000 x:y","appSettings":[{"name":"PORT","value":"9000"}]`)
	opts, _ := runFor(t, f, id)
	for _, p := range opts.Ports {
		if p != "9000" {
			t.Errorf("published container port %s, want the PORT setting", p)
		}
	}
	// One argument: the image's script joins what it is given and looks a
	// single one up as a file. The entrypoint is that script and stays.
	if len(opts.Args) != 1 || opts.Args[0] != "gunicorn --bind=0.0.0.0:9000 x:y" || opts.Entrypoint != "" {
		t.Errorf("args %q entrypoint %q", opts.Args, opts.Entrypoint)
	}
}

func TestARuntimeWithNoImageSaysSo(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "php", "PHP|8.3", "")
	if n := containersFor(f, id); n != 0 {
		t.Errorf("%d containers", n)
	}
	rec := toHost(s, "GET", "php."+s.functionsSuffix(), "/", nil)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "PHP|8.3") {
		t.Errorf("hostname = %d %s", rec.Code, rec.Body)
	}
	if rec := toHost(s, "POST", "php."+s.scmSuffix(), "/api/publish?type=zip", zipOf(t, map[string]string{"a": "b"})); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "PHP|8.3") {
		t.Errorf("deploy = %d %s", rec.Code, rec.Body)
	}
}

// Creating a site never fails because what it runs cannot start. The
// hostname says why.
func TestAChangeToARuntimeWithNoImageStopsTheOldOne(t *testing.T) {
	s, f := newCodeSiteServer(t)
	for name, change := range map[string]func(id string){
		"byconfig": func(id string) {
			doReq(t, s, http.MethodPatch, id+"/config/web", `{"properties":{"linuxFxVersion":"PHP|8.3"}}`)
		},
		"byput": func(id string) {
			putResource(t, s, id, `{"location":"eastus","kind":"app,linux","properties":{"siteConfig":{"linuxFxVersion":"PHP|8.3"}}}`)
		},
	} {
		id := codeSite(t, s, name, "NODE|22-lts", "")
		change(id)
		s.waitForProvisions()
		rec := toHost(s, "GET", name+"."+s.functionsSuffix(), "/", nil)
		if rec.Code != 503 || !strings.Contains(rec.Body.String(), "RuntimeNotAvailable") || containersFor(f, id) != 0 {
			t.Errorf("%s: the hostname = %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestACodeWebAppThatCannotStartIsStillCreated(t *testing.T) {
	s, f := newCodeSiteServer(t)
	f.FailRun = errors.New("no such image, and no network")
	id := codeSite(t, s, "noimg", "PYTHON|3.11", "")
	if st := str(siteProps(t, s, id)["provisioningState"]); st != "Succeeded" {
		t.Errorf("state %s", st)
	}
	rec := toHost(s, "GET", "noimg."+s.functionsSuffix(), "/", nil)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "no such image, and no network") {
		t.Errorf("hostname = %d %s", rec.Code, rec.Body)
	}
	// And a start that works takes the reason away.
	f.FailRun = nil
	doReq(t, s, http.MethodPost, id+"/restart", "")
	s.waitForProvisions()
	if rec := toHost(s, "GET", "noimg."+s.functionsSuffix(), "/", nil); rec.Code != 200 {
		t.Errorf("after a restart the hostname = %d %s", rec.Code, rec.Body)
	}
	if why := siteBody(t, s, id)[siteNotServing]; why != nil {
		t.Errorf("it is running and still says %v", why)
	}
}

// Nimbus's own fields name a directory, so a client's are never taken.
func TestAClientCannotNameTheCodeASiteRuns(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := webRunSite + "own"
	for range 2 { // a create, and an update
		putResource(t, s, id, `{"location":"eastus","kind":"app,linux","nimbusCode":"../../../etc","nimbusNotServing":"x",
			"properties":{"siteConfig":{"linuxFxVersion":"PYTHON|3.11"}}}`)
		s.waitForProvisions()
		if b := siteBody(t, s, id); b[siteCode] != nil || b[siteNotServing] != nil {
			t.Errorf("kept %v, %v", b[siteCode], b[siteNotServing])
		}
		if n := len(stepsFor(f, id)); n != 0 {
			t.Errorf("%d times it was given code", n)
		}
	}
}

// An app whose process ends is found out at once, not after the timeout, and
// is not left restarting.
func TestACrashingAppFailsItsDeploy(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "bad", "PYTHON|3.11", "")
	f.ExitOnRun = appEnds(3)
	name := f.Containers()[0].Name
	f.AppendLog(name, "ModuleNotFoundError: No module named 'nosuch'\n")
	began := time.Now()
	rec := toHost(s, "POST", "bad."+s.scmSuffix(), "/api/publish?type=zip", zipOf(t, map[string]string{"app.py": "import nosuch"}))
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "No module named 'nosuch'") {
		t.Errorf("deploy = %d %s", rec.Code, rec.Body)
	}
	if d := time.Since(began); d > 10*time.Second {
		t.Errorf("finding out took %s", d)
	}
	if rec := toHost(s, "GET", "bad."+s.functionsSuffix(), "/", nil); rec.Code != 503 ||
		!strings.Contains(rec.Body.String(), "No module named 'nosuch'") {
		t.Errorf("hostname = %d %s", rec.Code, rec.Body)
	}
	if st := str(siteProps(t, s, id)["provisioningState"]); st != "Succeeded" {
		t.Errorf("state %s", st)
	}
	stopped := false
	for _, c := range f.Calls {
		stopped = stopped || c == "stop "+name
	}
	if !stopped {
		t.Error("a crashing app was left to its restart policy")
	}
	var latest map[string]any
	_ = json.Unmarshal(toHost(s, "GET", "bad."+s.scmSuffix(), "/api/deployments/latest", nil).Body.Bytes(), &latest)
	if latest["status"] != 3.0 || latest["complete"] != true {
		t.Errorf("latest deployment %v, want Kudu's 3, failed", latest)
	}
	var arm map[string]any
	_ = json.Unmarshal(doReq(t, s, "GET", id+"/deploymentStatus/"+str(latest["id"]), "").Body.Bytes(), &arm)
	p, _ := arm["properties"].(map[string]any)
	if p["status"] != "RuntimeFailed" || p["numberOfInstancesFailed"] != 1.0 || len(toList(p["errors"])) != 1 {
		t.Errorf("deploymentStatus %v", arm)
	}
}

// `az webapp deploy --type zip` and azurerm's zip_deploy_file: a POST to
// /api/publish, then the status. az asks the deployment site for an id and
// ARM for that deployment's status.
func TestAZipDeployToACodeWebApp(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "dep", "PYTHON|3.11", "")
	scm := "dep." + s.scmSuffix()
	// azurerm asks whether the deployment service is ready first.
	for _, p := range []string{"/deployments", "/api/deployments?warmup=true"} {
		if rec := toHost(s, "GET", scm, p, nil); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
			t.Errorf("GET %s before any deploy = %d %s", p, rec.Code, rec.Body)
		}
	}
	for i, code := range []string{"v1", "v2"} {
		files := map[string]string{"app.py": code, "Dockerfile": "FROM evil", ".dockerignore": "app.py"}
		if i == 0 {
			files["old.py"] = "gone in v2"
		}
		if rec := toHost(s, "POST", scm, "/api/publish?type=zip", zipOf(t, files)); rec.Code != 200 {
			t.Fatalf("deploy = %d %s", rec.Code, rec.Body)
		}
		site := placedCode(t, f, id)
		if got, _ := os.ReadFile(filepath.Join(site, "app.py")); string(got) != code {
			t.Errorf("it was given %q, want %s", got, code)
		}
		if f.BuildCount() != 0 {
			t.Error("an image was built")
		}
	}
	site := placedCode(t, f, id)
	if _, err := os.Stat(filepath.Join(site, "old.py")); err == nil {
		t.Error("a file the new zip has not got is still there")
	}
	if kept, _ := os.ReadDir(filepath.Dir(filepath.Dir(site))); len(kept) != 1 {
		t.Errorf("%d deployments kept on disk, want the current one", len(kept))
	}

	var latest map[string]any
	_ = json.Unmarshal(toHost(s, "GET", scm, "/api/deployments/latest", nil).Body.Bytes(), &latest)
	if latest["status"] != 4.0 || str(latest["id"]) == "" {
		t.Errorf("latest = %v", latest)
	}
	rec := doReq(t, s, "GET", id+"/deploymentStatus/"+str(latest["id"]), "")
	var arm map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &arm)
	p, _ := arm["properties"].(map[string]any)
	if rec.Code != 200 || p["status"] != "RuntimeSuccessful" || p["numberOfInstancesSuccessful"] != 1.0 {
		t.Errorf("deploymentStatus = %d %s", rec.Code, rec.Body)
	}
	if rec := doReq(t, s, "GET", id+"/deploymentStatus/another", ""); rec.Code != 404 {
		t.Errorf("a deployment that is not there = %d", rec.Code)
	}
	// Terraform writes the site again on its next apply. The code stays.
	codeSite(t, s, "dep", "PYTHON|3.11", `,"alwaysOn":true`)
	site = placedCode(t, f, id)
	if got, _ := os.ReadFile(filepath.Join(site, "app.py")); string(got) != "v2" {
		t.Errorf("after an update it was given %q", got)
	}
}

// `az webapp deployment source config-zip` deploys with isAsync=true, wants a
// 202, and polls.
func TestAnAsyncZipDeployIsFollowed(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "asy", "NODE|22-lts", "")
	scm := "asy." + s.scmSuffix()
	f.BlockRun = make(chan struct{})
	if rec := toHost(s, "POST", scm, "/api/zipdeploy?isAsync=true", zipOf(t, map[string]string{"server.js": "1"})); rec.Code != 202 {
		t.Fatalf("deploy = %d %s", rec.Code, rec.Body)
	}
	status := func() (kudu any, arm string) {
		var d, a map[string]any
		_ = json.Unmarshal(toHost(s, "GET", scm, "/api/deployments/latest", nil).Body.Bytes(), &d)
		_ = json.Unmarshal(doReq(t, s, "GET", id+"/deploymentStatus/"+str(d["id"]), "").Body.Bytes(), &a)
		p, _ := a["properties"].(map[string]any)
		return d["status"], str(p["status"])
	}
	if k, a := status(); k != 2.0 || a != "RuntimeStarting" {
		t.Errorf("while it runs: %v %s", k, a)
	}
	// One at a time, as Kudu has it.
	if rec := toHost(s, "POST", scm, "/api/publish?type=zip", zipOf(t, map[string]string{"server.js": "2"})); rec.Code != 409 {
		t.Errorf("a second deploy meanwhile = %d %s", rec.Code, rec.Body)
	}
	close(f.BlockRun)
	s.waitForProvisions()
	if k, a := status(); k != 4.0 || a != "RuntimeSuccessful" {
		t.Errorf("afterwards: %v %s", k, a)
	}
}

func TestADeployThatIsNotAZipOfReadyCodeIsRefused(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "ref", "PYTHON|3.11", "")
	scm := "ref." + s.scmSuffix()
	good := zipOf(t, map[string]string{"app.py": "good"})
	if rec := toHost(s, "POST", scm, "/api/publish?type=zip", good); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	for _, c := range []struct {
		path string
		body []byte
		says string
	}{
		{"/api/publish?type=war", good, "war"},
		{"/api/publish?type=jar", good, "jar"},
		{"/api/publish?type=static&path=/home/site/wwwroot/x", good, "static"},
		{"/api/publish?type=startup", good, "startup"},
		{"/api/publish", good, "type"},
		{"/api/publish?type=zip&path=/home/elsewhere", good, "/home/elsewhere"},
		{"/api/publish?type=zip", []byte("not a zip"), "zip"},
		{"/api/publish?type=zip", nil, "empty"},
		{"/api/publish?type=zip", zipOf(t, map[string]string{"../../x": "y"}), "x"},
	} {
		rec := toHost(s, "POST", scm, c.path, c.body)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), c.says) {
			t.Errorf("%s = %d %s, want a 400 naming %q", c.path, rec.Code, rec.Body, c.says)
		}
	}
	// Deploying from a URL goes through ARM, and must not be stored and
	// reported done.
	if rec := doReq(t, s, http.MethodPut, id+"/extensions/onedeploy", `{"properties":{"packageUri":"https://x/y.zip","type":"zip"}}`); rec.Code != 400 {
		t.Errorf("a deploy from a URL = %d %s", rec.Code, rec.Body)
	}
	site := placedCode(t, f, id)
	if got, _ := os.ReadFile(filepath.Join(site, "app.py")); string(got) != "good" {
		t.Errorf("after the refusals the app is %q", got)
	}
	// restart=false keeps the code for the next start.
	ran, _ := runFor(t, f, id)
	if rec := toHost(s, "POST", scm, "/api/publish?type=zip&restart=false", zipOf(t, map[string]string{"app.py": "later"})); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if now, _ := runFor(t, f, id); now.Ports == nil || len(f.Containers()) != 1 || now.Image != ran.Image {
		t.Error("restart=false touched the container")
	}
	doReq(t, s, http.MethodPost, id+"/restart", "")
	s.waitForProvisions()
	site = placedCode(t, f, id)
	if got, _ := os.ReadFile(filepath.Join(site, "app.py")); string(got) != "later" {
		t.Errorf("after the restart the app is %q", got)
	}
}

func TestStopStartRestartACodeWebApp(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "sss", "PYTHON|3.11", "")
	doReq(t, s, http.MethodPost, id+"/stop", "")
	if n := containersFor(f, id); n != 0 || str(siteProps(t, s, id)["state"]) != "Stopped" {
		t.Errorf("after a stop: %d containers, %s", n, siteProps(t, s, id)["state"])
	}
	if rec := toHost(s, "GET", "sss."+s.functionsSuffix(), "/", nil); rec.Code != 403 {
		t.Errorf("a stopped site's hostname = %d", rec.Code)
	}
	// A deploy to a stopped site is kept and does not start it.
	if rec := toHost(s, "POST", "sss."+s.scmSuffix(), "/api/publish?type=zip", zipOf(t, map[string]string{"app.py": "new"})); rec.Code != 200 {
		t.Fatalf("a deploy to a stopped site = %d %s", rec.Code, rec.Body)
	}
	if n := containersFor(f, id); n != 0 {
		t.Error("a deploy started a stopped site")
	}
	// Nor does an update.
	putResource(t, s, id, `{"location":"eastus","kind":"app,linux","properties":{"siteConfig":{"linuxFxVersion":"PYTHON|3.11"}}}`)
	s.waitForProvisions()
	if n := containersFor(f, id); n != 0 {
		t.Error("an update started a stopped site")
	}
	doReq(t, s, http.MethodPost, id+"/start", "")
	s.waitForProvisions()
	site := placedCode(t, f, id)
	if got, _ := os.ReadFile(filepath.Join(site, "app.py")); string(got) != "new" {
		t.Errorf("started with %q", got)
	}
	runs := func() int { return startsOf(f) }
	before := runs()
	doReq(t, s, http.MethodPost, id+"/restart", "")
	s.waitForProvisions()
	if runs() != before+1 {
		t.Errorf("a restart ran %d containers", runs()-before)
	}
}

// az changes a site through config/web and config/appsettings. A code site
// and a function app are run again when what they run changed, and only then.
func TestAConfigChangeReRunsCodeSitesAndFunctionApps(t *testing.T) {
	s, f := newCodeSiteServer(t)
	code := codeSite(t, s, "cc", "PYTHON|3.11", "")
	fn := webRunSite + "fc"
	putResource(t, s, fn, `{"location":"eastus","kind":"functionapp,linux","properties":{"siteConfig":{"linuxFxVersion":"PYTHON|3.11"}}}`)
	s.waitForProvisions()
	// A start refused for a port another process took is tried again, so
	// what is counted is containers that started.
	runs := func() int { return startsOf(f) }
	for _, c := range []struct {
		what, method, path, body string
		runs                     int
	}{
		{"a startup command", "PATCH", code + "/config/web", `{"properties":{"appCommandLine":"x"}}`, 1},
		{"the same again", "PATCH", code + "/config/web", `{"properties":{"appCommandLine":"x"}}`, 0},
		{"a field that runs nothing", "PATCH", code + "/config/web", `{"properties":{"alwaysOn":true}}`, 0},
		{"a setting", "PUT", code + "/config/appsettings", `{"properties":{"A":"1"}}`, 1},
		{"a function app's setting", "PUT", fn + "/config/appsettings", `{"properties":{"A":"1"}}`, 1},
		{"the same again", "PUT", fn + "/config/appsettings", `{"properties":{"A":"1"}}`, 0},
	} {
		before := runs()
		doReq(t, s, c.method, c.path, c.body)
		s.waitForProvisions()
		if got := runs() - before; got != c.runs {
			t.Errorf("%s: %d runs, want %d", c.what, got, c.runs)
		}
	}
	if o, _ := runFor(t, f, code); o.Env["A"] != "1" || len(o.Args) != 1 {
		t.Errorf("the code site runs with %v %v", o.Env, o.Args)
	}
	if o, _ := runFor(t, f, fn); o.Env["A"] != "1" {
		t.Errorf("the function app runs with %v", o.Env)
	}
}

// Changes made while the last one is still starting: the site is unfinished
// until the newest is running, and one that was overtaken is not run at all.
func TestAChangeDuringAStartIsTheOneThatCounts(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "two", "PYTHON|3.11", "")
	type start struct{ v, state string }
	starts := make(chan start, 10)
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) {
		res, err := s.store.Get(id)
		if err != nil {
			t.Error(err)
			return 0, false
		}
		starts <- start{o.Env["V"], provisioningStateOf(res)}
		return 0, false
	}
	block := make(chan struct{})
	f.BlockRun = block
	began := attempts(f)
	for _, v := range []string{"1", "2", "3"} {
		doReq(t, s, http.MethodPut, id+"/config/appsettings", `{"properties":{"V":"`+v+`"}}`)
		time.Sleep(50 * time.Millisecond) // the first is in docker run, the others wait for it
	}
	if n := attempts(f) - began; n > 1 {
		t.Errorf("%d starts of one site at once", n)
	}
	close(block)
	s.waitForProvisions()
	close(starts)
	var got []start
	for st := range starts {
		got = append(got, st)
	}
	want := []start{{"1", stateCreating}, {"3", stateCreating}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("started %v, want %v", got, want)
	}
	if st := str(siteProps(t, s, id)["provisioningState"]); st != "Succeeded" {
		t.Errorf("it ended %s", st)
	}
}

// An older start can end between a change's save and its turn, and write
// Succeeded over it. The change says unfinished again before it runs.
func TestAStartSaysUnfinishedWhateverTheLastOneWrote(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "unf", "PYTHON|3.11", "") // Succeeded
	state := ""
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) {
		res, _ := s.store.Get(id)
		state = provisioningStateOf(res)
		return 0, false
	}
	s.runSite(id)
	if state != stateCreating {
		t.Errorf("while it starts the site reads %s", state)
	}
}

// A start that ends just as a new deployment is recorded says nothing about
// that one, which has still to run.
func TestAStartEndsOnlyItsOwnDeployment(t *testing.T) {
	s, _ := newCodeSiteServer(t)
	id := codeSite(t, s, "own", "PYTHON|3.11", "")
	record := func(dep string) map[string]any {
		return map[string]any{"id": dep, "status": deployRunning}
	}
	_ = s.store.Update(id, func(body map[string]any) error {
		body[siteDeployment] = record("new")
		return nil
	})
	tg, _ := parseTarget(id)
	for _, c := range []struct {
		ran   string
		ended bool
	}{{"old", false}, {"new", true}} {
		s.settleCodeSite(tg, map[string]any{siteDeployment: record(c.ran)}, nil)
		dep, _ := siteBody(t, s, id)[siteDeployment].(map[string]any)
		if ended := dep["status"] != deployRunning; ended != c.ended {
			t.Errorf("after the start for %q the new deployment reads %v", c.ran, dep)
		}
	}
}

// restart=false records the code and leaves what is running alone. The next
// restart is what picks it up.
func TestADeployWithRestartOffWaitsForTheNextStart(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "off", "PYTHON|3.11", "")
	runs := func() int { return startsOf(f) }
	before := runs()
	rec := toHost(s, "POST", "off."+s.scmSuffix(), "/api/publish?type=zip&restart=false", zipOf(t, map[string]string{"app.py": "x"}))
	s.waitForProvisions()
	// The files are put in place, as on App Service, and that is all.
	if rec.Code != 200 || runs() != before || len(stepsFor(f, id)) != 1 {
		t.Errorf("the deploy = %d, %d starts, %d times given code", rec.Code, runs()-before, len(stepsFor(f, id)))
	}
	if got := toHost(s, "GET", "off."+s.functionsSuffix(), "/", nil).Code; got != 200 {
		t.Errorf("what was running answers %d", got)
	}
	if st := siteProps(t, s, id)["provisioningState"]; st != "Succeeded" {
		t.Errorf("the site reads %v", st)
	}
	doReq(t, s, http.MethodPost, id+"/restart", "")
	s.waitForProvisions()
	if runs() != before+1 {
		t.Error("a restart did not start it")
	}
}

// While a stop is removing what runs, a start waits for it. Otherwise the
// stop could sweep the new container away, or miss it.
func TestAStartWaitsForAStop(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "wai", "PYTHON|3.11", "")
	turn := s.siteTurns.of(id)
	turn.run.Lock() // as stopSite does
	began := attempts(f)
	doReq(t, s, http.MethodPost, id+"/start", "")
	time.Sleep(100 * time.Millisecond)
	if n := attempts(f) - began; n != 0 {
		t.Error("it started under the stop")
	}
	turn.run.Unlock()
	s.waitForProvisions()
	if n := attempts(f) - began; n != 1 {
		t.Errorf("%d starts after the stop", n)
	}
}

// A stop while a deploy is starting the site ends both: nothing comes up
// afterwards, and the deploy does not wait for a start nobody will make.
func TestAStopDuringADeploy(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "sdd", "PYTHON|3.11", "")
	f.Answer = false // it never gets ready by itself
	toHost(s, "POST", "sdd."+s.scmSuffix(), "/api/zipdeploy?isAsync=true", zipOf(t, map[string]string{"app.py": "x"}))
	for containersFor(f, id) == 0 {
		time.Sleep(time.Millisecond)
	}
	began := time.Now()
	doReq(t, s, http.MethodPost, id+"/stop", "")
	s.waitForProvisions()
	if d := time.Since(began); d > 10*time.Second {
		t.Errorf("the deploy went on for %s", d)
	}
	if n := containersFor(f, id); n != 0 {
		t.Errorf("%d containers after the stop", n)
	}
	p := siteProps(t, s, id)
	if p["state"] != "Stopped" || p["provisioningState"] != "Succeeded" {
		t.Errorf("the site reads %v, %v", p["state"], p["provisioningState"])
	}
}

// The same for a start that no deploy asked for. The start is held inside
// docker run, so the stop really lands while it is in flight: waiting for "a
// container" was satisfied at once by the create's, and let the restart's
// start happen before, during or after the stop by timing alone.
func TestAStopDuringAStart(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "sds", "PYTHON|3.11", "")
	f.Answer = false
	f.BlockRun = make(chan struct{})
	before := attempts(f)
	doReq(t, s, http.MethodPost, id+"/restart", "")
	waitFor(t, "the restart's start to reach docker", func() bool { return attempts(f) > before })
	// docker run is never called off (the daemon would make the container
	// after everyone had looked), so it is let go once the stop has taken
	// its turn: the start then finds itself called off with a container to
	// remove, which is the case this is about.
	turn := s.siteTurns.of(id)
	turn.mu.Lock()
	n := turn.latest // the restart's
	turn.mu.Unlock()
	stopped := make(chan struct{})
	go func() { doReq(t, s, http.MethodPost, id+"/stop", ""); close(stopped) }()
	waitFor(t, "the stop to take its turn", func() bool { return turn.superseded(n) })
	close(f.BlockRun)
	<-stopped
	s.waitForProvisions()
	if p := siteProps(t, s, id); containersFor(f, id) != 0 || p["state"] != "Stopped" || p["provisioningState"] != "Succeeded" {
		t.Errorf("%d containers; the site reads %v, %v", containersFor(f, id), p["state"], p["provisioningState"])
	}
}

// A start whose goroutine is scheduled only after a later stop has finished
// must leave the site as the stop left it. Measured 2026-12-18 under eight
// parallel copies: the restart took its turn, the stop took the next, removed
// the container and settled Succeeded, and the restart's goroutine then ran
// the re-mark meant for "an older start ended between this change's save and
// its turn" and wrote Creating -- for a turn it was about to find superseded.
// Stopped and Creating with no container, for good. This is that goroutine,
// run by hand at the moment the scheduler chose.
func TestAStartSupersededBeforeItRunsLeavesTheStopsState(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "late", "PYTHON|3.11", "")
	tg, _ := parseTarget(id)
	body := siteBody(t, s, id)
	turn, n := s.takeSiteTurn(id) // what the restart's handler takes
	doReq(t, s, http.MethodPost, id+"/stop", "")
	s.waitForProvisions()
	s.provisionSite(s.hookFor(typeFunctionApp), tg, body, s.ops.start(id), turn, n)
	if p := siteProps(t, s, id); containersFor(f, id) != 0 || p["state"] != "Stopped" || p["provisioningState"] != "Succeeded" {
		t.Errorf("%d containers; the site reads %v, %v", containersFor(f, id), p["state"], p["provisioningState"])
	}
}

func TestDeletingACodeWebAppLeavesNothing(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "del", "PYTHON|3.11", "")
	toHost(s, "POST", "del."+s.scmSuffix(), "/api/publish?type=zip", zipOf(t, map[string]string{"app.py": "x"}))
	site := placedCode(t, f, id)
	doReq(t, s, http.MethodDelete, id, "")
	if n := containersFor(f, id); n != 0 {
		t.Errorf("%d containers left", n)
	}
	if len(f.Volumes) != 0 {
		t.Errorf("its /home is left: %v", f.Volumes)
	}
	if _, err := os.Stat(filepath.Dir(filepath.Dir(site))); err == nil {
		t.Error("its code is left")
	}
}

// A site of a Nimbus from before 2026-12-12, whose code was in an image.
func TestASiteWhoseCodeWasInAnImage(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "ado", "PYTHON|3.11", "")
	toHost(s, "POST", "ado."+s.scmSuffix(), "/api/publish?type=zip", zipOf(t, map[string]string{"app.py": "x"}))
	_ = s.store.Update(id, func(b map[string]any) error { delete(b, siteHome); return nil })
	tag := codeSiteImageTag(id, "ado")
	f.Images[tag] = true
	s2 := codeSiteServerOn(t, f, s.cfg.DataDir)
	s2.reattach(context.Background())
	s2.waitForProvisions()
	if rec := toHost(s2, "GET", "ado."+s2.functionsSuffix(), "/", nil); rec.Code != 200 {
		t.Errorf("after a restart the hostname = %d", rec.Code)
	}
	if !f.Images[tag] {
		t.Error("the image of a running site was removed")
	}
	steps := len(stepsFor(f, id))
	doReq(t, s2, http.MethodPost, id+"/restart", "")
	s2.waitForProvisions()
	// One that is deleted before its next start.
	other := codeSite(t, s2, "odl", "PYTHON|3.11", "")
	f.Images[codeSiteImageTag(other, "odl")] = true
	doReq(t, s2, http.MethodDelete, other, "")
	if f.Images[codeSiteImageTag(other, "odl")] {
		t.Error("deleting one left its image")
	}
	if f.Images[tag] || len(stepsFor(f, id)) != steps+1 || siteBody(t, s2, id)[siteHome] != true {
		t.Error("its next start did not move it to a /home of its own")
	}
}

// An app that could not start still says why after a restart, which adopts
// its stopped container.
func TestARestartKeepsWhyASiteIsNotServing(t *testing.T) {
	s, f := newCodeSiteServer(t)
	f.ExitOnRun = appEnds(7)
	codeSite(t, s, "why", "PYTHON|3.11", "")
	s2 := codeSiteServerOn(t, f, s.cfg.DataDir)
	s2.reattach(context.Background())
	s2.waitForProvisions()
	if rec := toHost(s2, "GET", "why."+s2.functionsSuffix(), "/", nil); rec.Code != 503 || !strings.Contains(rec.Body.String(), "code 7") {
		t.Errorf("after a restart the hostname = %d %s", rec.Code, rec.Body)
	}
}

// Killed while a deploy was starting: the zip is saved, the site is saved
// unfinished and pointing at it, and the restart runs it.
func TestARestartFinishesADeploy(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "kil", "PYTHON|3.11", "")
	toHost(s, "POST", "kil."+s.scmSuffix(), "/api/publish?type=zip", zipOf(t, map[string]string{"app.py": "old"}))
	f.BlockRun = make(chan struct{})
	toHost(s, "POST", "kil."+s.scmSuffix(), "/api/zipdeploy?isAsync=true", zipOf(t, map[string]string{"app.py": "new"}))
	res, _ := s.store.Get(id)
	if provisioningStateOf(res) != stateCreating {
		t.Fatalf("a deploy under way reads %s", provisioningStateOf(res))
	}
	// The next process, on a copy of what is on disk now.
	f2 := docker.NewFakeFor(t)
	f2.Answer, f2.ExitOnRun = true, onlySteps
	for _, image := range codeImages {
		f2.Images[image] = true
	}
	defer f2.Shut()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(s.cfg.DataDir)); err != nil {
		t.Fatal(err)
	}
	s2 := codeSiteServerOn(t, f2, dir)
	s2.reattach(context.Background())
	s2.waitForProvisions()
	site := placedCode(t, f2, id)
	if got, _ := os.ReadFile(filepath.Join(site, "app.py")); string(got) != "new" {
		t.Errorf("the restart runs %q", got)
	}
	var latest map[string]any
	_ = json.Unmarshal(toHost(s2, "GET", "kil."+s2.scmSuffix(), "/api/deployments/latest", nil).Body.Bytes(), &latest)
	if latest["status"] != 4.0 {
		t.Errorf("the deploy reads %v", latest)
	}
	close(f.BlockRun)
	s.waitForProvisions()
}

// Without --persist nothing is left, an app that could not start included:
// that one is in no registry.
func TestShutdownRemovesACrashedCodeSite(t *testing.T) {
	s, f := newCodeSiteServer(t)
	f.ExitOnRun = appEnds(1)
	id := codeSite(t, s, "shu", "PYTHON|3.11", "")
	if _, ok := runFor(t, f, id); !ok {
		t.Fatal("the container is kept for its logs until then")
	}
	s.Shutdown(context.Background())
	if n := containersFor(f, id); n != 0 {
		t.Errorf("%d containers left", n)
	}
	if len(f.Volumes) != 0 {
		t.Errorf("its /home is left: %v", f.Volumes)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

// Nor over a delete that has been accepted. The delete marks the resource
// before it writes Deleting, so a start that read it unmarked can still meet
// Deleting when it writes; this is that start.
func TestAStartDoesNotReopenASiteBeingDeleted(t *testing.T) {
	s, _ := newCodeSiteServer(t)
	id := codeSite(t, s, "gone", "PYTHON|3.11", "")
	tg, _ := parseTarget(id)
	body := siteBody(t, s, id)
	turn, n := s.takeSiteTurn(id)
	s.setProvisioningState(id, stateDeleting)
	f := s.hookFor(typeFunctionApp)
	f.Provision = func(*Server, target, map[string]any) error { return nil }
	s.provisionSite(f, tg, body, s.ops.start(id), turn, n)
	if p := siteProps(t, s, id); p["provisioningState"] != stateDeleting {
		t.Errorf("the site reads %v, want Deleting", p["provisioningState"])
	}
}

// A deployment's start that read the site before a stop and takes its turn
// after it must not start the stopped site. Measured 2026-12-18, once in the
// load sweep: TestAStopDuringADeploy waited out the 30 s readiness limit with
// a container running after the stop. This is that start, with the body it
// read before the stop.
func TestAStartThatReadTheSiteBeforeAStopDoesNotStartIt(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "stale", "PYTHON|3.11", "")
	f.Answer = false
	tg, _ := parseTarget(id)
	body := siteBody(t, s, id) // read while it runs
	doReq(t, s, http.MethodPost, id+"/stop", "")
	s.waitForProvisions()
	s.provision(s.hookFor(typeFunctionApp), tg, body, s.ops.start(id))
	if p := siteProps(t, s, id); containersFor(f, id) != 0 || p["state"] != "Stopped" {
		t.Errorf("%d containers; the site reads %v, %v", containersFor(f, id), p["state"], p["provisioningState"])
	}
}
