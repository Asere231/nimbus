package azure

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A build at deploy: SCM_DO_BUILD_DURING_DEPLOYMENT, and what `az webapp up`
// sends, which is that setting as a JSON true.

const buildSetting = `,"appSettings":[{"name":"SCM_DO_BUILD_DURING_DEPLOYMENT","value":true},{"name":"GREETING","value":"hi"}]`

func deployTo(t *testing.T, s *Server, site string, files map[string]string) (int, string) {
	t.Helper()
	rec := toHost(s, "POST", site+"."+s.scmSuffix(), "/api/publish?type=zip", zipOf(t, files))
	return rec.Code, rec.Body.String()
}

// latestStatus is a deployment as az polls it, by both roads.
func latestStatus(t *testing.T, s *Server, id, site string) (kudu float64, arm map[string]any) {
	t.Helper()
	var d, a map[string]any
	_ = json.Unmarshal(toHost(s, "GET", site+"."+s.scmSuffix(), "/api/deployments/latest", nil).Body.Bytes(), &d)
	_ = json.Unmarshal(doReq(t, s, "GET", id+"/deploymentStatus/"+str(d["id"]), "").Body.Bytes(), &a)
	p, _ := a["properties"].(map[string]any)
	k, _ := d["status"].(float64)
	return k, p
}

func TestADeployIsBuiltWhenAskedFor(t *testing.T) {
	s, f := newCodeSiteServer(t)
	s.cfg.PackagesDir = filepath.Join(t.TempDir(), "packages")
	for _, c := range []struct {
		site, fx, image string
		env             map[string]string
		says            []string
	}{
		{"py", "PYTHON|3.11", codeImages["python|3.11"], map[string]string{"PIP_NO_INDEX": "1", "PIP_FIND_LINKS": stepPackages + "/pip"},
			[]string{"venv --copies antenv", "pip install -r requirements.txt", "pip install .", "collectstatic"}},
		{"nd", "NODE|22-lts", codeImages["node|22-lts"], map[string]string{"npm_config_offline": "true"},
			[]string{"npm install", "npm run build --if-present", "npm run build:azure"}},
		{"dn", "DOTNETCORE|8.0", dotnetBuildImage, map[string]string{"DOTNET_CLI_TELEMETRY_OPTOUT": "1"},
			[]string{"dotnet publish", "RestoreSources=" + stepPackages + "/nuget"}},
	} {
		id := codeSite(t, s, c.site, c.fx, buildSetting)
		if code, msg := deployTo(t, s, c.site, map[string]string{"x": "1"}); code != 200 {
			t.Fatalf("%s: %d %s", c.site, code, msg)
		}
		steps := stepsFor(f, id)
		if len(steps) != 1 {
			t.Fatalf("%s: %d steps", c.site, len(steps))
		}
		st := steps[0]
		if st.Image != c.image || st.Network != "none" || st.Env["GREETING"] != "hi" || st.VolumesRO[s.cfg.PackagesDir] != stepPackages {
			t.Errorf("%s is built with %+v", c.site, st)
		}
		for k, v := range c.env {
			if st.Env[k] != v {
				t.Errorf("%s: %s is %q", c.site, k, st.Env[k])
			}
		}
		script := strings.Join(st.Args, "\n")
		for _, want := range append(c.says, "PRE_BUILD_COMMAND", "POST_BUILD_COMMAND", "PRE_BUILD_SCRIPT_PATH") {
			if !strings.Contains(script, want) {
				t.Errorf("%s: no %q in the build", c.site, want)
			}
		}
		if before, after := strings.Index(script, "PRE_BUILD"), strings.Index(script, "POST_BUILD"); strings.Index(script, c.says[0]) < before || strings.Index(script, c.says[0]) > after {
			t.Errorf("%s: the site's own commands are out of order", c.site)
		}
		// The app itself is run in the runtime's image, wherever it was built.
		if opts, _ := runFor(t, f, id); opts.Image != codeImages[strings.ToLower(c.fx)] {
			t.Errorf("%s runs %s", c.site, opts.Image)
		}
	}
	for _, kind := range packageKinds {
		if _, err := os.Stat(filepath.Join(s.cfg.PackagesDir, kind)); err != nil {
			t.Error(err)
		}
	}
}

func TestWhenABuildIsAskedFor(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "ask", "PYTHON|3.11", "")
	for v, want := range map[string]bool{`"true"`: true, `"True"`: true, `"1"`: true, `true`: true, `1`: true,
		`"false"`: false, `"0"`: false, `false`: false, `""`: false} {
		doReq(t, s, http.MethodPut, id+"/config/appsettings", `{"properties":{"SCM_DO_BUILD_DURING_DEPLOYMENT":`+v+`}}`)
		s.waitForProvisions()
		if code, msg := deployTo(t, s, "ask", map[string]string{"app.py": v}); code != 200 {
			t.Fatal(msg)
		}
		steps := stepsFor(f, id)
		if got := strings.Contains(strings.Join(steps[len(steps)-1].Args, " "), "pip install"); got != want {
			t.Errorf("with %s built is %v", v, got)
		}
	}
}

// What was deployed is put in place again the way it was made, whatever the
// setting says by then.
func TestAPlainDeployIsNotBuiltLater(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "lat", "PYTHON|3.11", "")
	deployTo(t, s, "lat", map[string]string{"app.py": "1"})
	doReq(t, s, http.MethodPut, id+"/config/appsettings", `{"properties":{"SCM_DO_BUILD_DURING_DEPLOYMENT":"1"}}`)
	s.waitForProvisions()
	steps := stepsFor(f, id)
	if len(steps) != 2 || strings.Contains(strings.Join(steps[1].Args, " "), "pip") {
		t.Errorf("%d steps, the last %v", len(steps), steps[len(steps)-1].Args)
	}
}

func TestAPackageManagerThatIsNotThereIsNamed(t *testing.T) {
	s, f := newCodeSiteServer(t)
	for _, c := range []struct {
		fx    string
		files map[string]string
		says  string
	}{
		{"PYTHON|3.11", map[string]string{"pyproject.toml": "", "uv.lock": ""}, "uv"},
		{"PYTHON|3.11", map[string]string{"pyproject.toml": ""}, "Poetry"},
		{"PYTHON|3.11", map[string]string{"pyproject.toml": "", "poetry.lock": ""}, "Poetry"},
		{"PYTHON|3.11", map[string]string{"pyproject.toml": "", "requirements.txt": ""}, ""},
		{"NODE|22-lts", map[string]string{"package.json": "{}", "yarn.lock": ""}, "Yarn"},
		{"NODE|22-lts", map[string]string{"package.json": "{}"}, ""},
	} {
		id := codeSite(t, s, "pm", c.fx, buildSetting)
		before := len(stepsFor(f, id))
		code, msg := deployTo(t, s, "pm", c.files)
		if c.says == "" {
			if code != 200 {
				t.Errorf("%v: %d %s", c.files, code, msg)
			}
			continue
		}
		if code != 400 || !strings.Contains(msg, "built with "+c.says) || len(stepsFor(f, id)) != before {
			t.Errorf("%v: %d %s", c.files, code, msg)
		}
	}
	// Without a build they are only files.
	codeSite(t, s, "pm2", "NODE|22-lts", "")
	if code, msg := deployTo(t, s, "pm2", map[string]string{"yarn.lock": ""}); code != 200 {
		t.Errorf("not built: %d %s", code, msg)
	}
}

// buildFails makes every step fail that has this deployment's file in it.
func buildFails(f *docker.Fake, file string) {
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) {
		for host, in := range o.VolumesRO {
			if _, err := os.Stat(filepath.Join(host, file)); in == stepCode && err == nil {
				f.LogOutput[o.Name] = []byte("ERROR: No matching distribution found for missingpkg\n")
				return 1, true
			}
		}
		return onlySteps(o)
	}
}

// The site goes on with what it had: still running, and on a restart too.
func TestABuildThatFailsLeavesTheSiteAsItWas(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "bf", "PYTHON|3.11", buildSetting)
	deployTo(t, s, "bf", map[string]string{"good": "1"})
	was := str(siteBody(t, s, id)[siteCode])
	starts := startsOf(f)
	buildFails(f, "bad")
	code, msg := deployTo(t, s, "bf", map[string]string{"bad": "1"})
	if code != 500 || !strings.Contains(msg, "missingpkg") || strings.Contains(msg, "did not start") {
		t.Errorf("the deploy = %d %s", code, msg)
	}
	k, arm := latestStatus(t, s, id, "bf")
	if k != 3 || arm["status"] != "BuildFailed" || !strings.Contains(string(mustJSON(arm["errors"])), "missingpkg") {
		t.Errorf("status %v %v", k, arm)
	}
	b := siteBody(t, s, id)
	if startsOf(f) != starts || str(b[siteCode]) != was || b[siteNotServing] != nil || str(siteProps(t, s, id)["provisioningState"]) != "Succeeded" {
		t.Errorf("%d starts; %v", startsOf(f)-starts, b)
	}
	if c := toHost(s, "GET", "bf."+s.functionsSuffix(), "/", nil).Code; c != 200 {
		t.Errorf("the site answers %d", c)
	}
	if kept, _ := os.ReadDir(s.siteDir(id)); len(kept) != 1 || kept[0].Name() != was {
		t.Errorf("on disk: %v", kept)
	}
	doReq(t, s, http.MethodPost, id+"/restart", "")
	s.waitForProvisions()
	if _, err := os.Stat(filepath.Join(placedCode(t, f, id), "good")); err != nil || startsOf(f) != starts+1 {
		t.Error("a restart did not bring back what it had")
	}
}

// Built, and its app starting: no longer a build in progress.
func TestABuildThatIsOverReadsAsStarting(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "ov", "PYTHON|3.11", buildSetting)
	var during []any
	f.SetExitOnRun(func(o docker.RunOptions) (int, bool) {
		_, arm := latestStatus(t, s, id, "ov")
		during = append(during, arm["status"])
		return onlySteps(o)
	})
	deployTo(t, s, "ov", map[string]string{"app.py": "1"})
	if len(during) != 2 || during[0] != "BuildInProgress" || during[1] != "RuntimeStarting" {
		t.Errorf("it read %v while it was built and started", during)
	}
}

// A stop, or a newer change, that comes when the code is in place and the app
// not yet started: neither the one nor the other is running then.
func TestAStartIsCalledOffBetweenItsSteps(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "gap", "PYTHON|3.11", "")
	f.Answer = false // a start that goes on waits out its time
	starts, taken := startsOf(f), false
	f.SetExitOnRun(func(o docker.RunOptions) (int, bool) {
		if isStep(o) && !taken {
			taken = true
			s.takeSiteTurn(id)
		}
		return onlySteps(o)
	})
	toHost(s, "POST", "gap."+s.scmSuffix(), "/api/zipdeploy?isAsync=true", zipOf(t, map[string]string{"app.py": "1"}))
	for len(stepsFor(f, id)) == 0 {
		time.Sleep(time.Millisecond)
	}
	began, turn := time.Now(), s.siteTurns.of(id)
	turn.run.Lock() // held until the start is over
	turn.run.Unlock()
	if d := time.Since(began); d > 5*time.Second || startsOf(f) != starts {
		t.Errorf("it went on for %s, with %d starts", d, startsOf(f)-starts)
	}
	doReq(t, s, http.MethodPost, id+"/stop", "")
	s.waitForProvisions()
}

// Docker giving way is not the app's build failing.
func TestABuildThatCannotBeRunIsNotCalledAFailedBuild(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "nr", "PYTHON|3.11", buildSetting)
	f.FailRun = errors.New("no space left on device")
	if code, msg := deployTo(t, s, "nr", map[string]string{"app.py": "1"}); code != 500 || !strings.Contains(msg, "no space left") || strings.Contains(msg, "build failed") {
		t.Errorf("the deploy = %d %s", code, msg)
	}
	if _, arm := latestStatus(t, s, id, "nr"); arm["status"] == "BuildFailed" {
		t.Errorf("the deployment reads %v", arm["status"])
	}
}

// The first deployment of a site: there is nothing to go back to but the
// welcome page, which goes on answering.
func TestAFirstBuildThatFails(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "ff", "PYTHON|3.11", buildSetting)
	buildFails(f, "bad")
	if code, _ := deployTo(t, s, "ff", map[string]string{"bad": "1"}); code != 500 {
		t.Errorf("the deploy = %d", code)
	}
	if b := siteBody(t, s, id); b[siteCode] != nil {
		t.Errorf("it has code %v", b[siteCode])
	}
	if c := toHost(s, "GET", "ff."+s.functionsSuffix(), "/", nil).Code; c != 200 {
		t.Errorf("the site answers %d", c)
	}
}

// A setting changed while a build was running, and the build fails: the site
// has to be started again all the same, for the setting.
func TestASettingChangedDuringABuildThatFails(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "sc", "PYTHON|3.11", buildSetting)
	deployTo(t, s, "sc", map[string]string{"good": "1"})
	buildFails(f, "bad")
	f.BlockRun = make(chan struct{})
	toHost(s, "POST", "sc."+s.scmSuffix(), "/api/zipdeploy?isAsync=true", zipOf(t, map[string]string{"bad": "1"}))
	if k, arm := latestStatus(t, s, id, "sc"); k != 2 || arm["status"] != "BuildInProgress" {
		t.Errorf("while it is built: %v %v", k, arm["status"])
	}
	if c := toHost(s, "GET", "sc."+s.functionsSuffix(), "/", nil).Code; c != 200 {
		t.Errorf("during a build the site answers %d", c)
	}
	doReq(t, s, http.MethodPatch, id+"/config/web", `{"properties":{"appCommandLine":"new"}}`)
	close(f.BlockRun)
	s.waitForProvisions()
	opts, _ := runFor(t, f, id)
	if len(opts.Args) != 1 || opts.Args[0] != "new" {
		t.Errorf("it runs with %v", opts.Args)
	}
	if _, err := os.Stat(filepath.Join(placedCode(t, f, id), "good")); err != nil {
		t.Error("and not with the code it had")
	}
	if _, arm := latestStatus(t, s, id, "sc"); arm["status"] != "BuildFailed" {
		t.Errorf("the deployment reads %v", arm["status"])
	}
}

// A setting changed during a deployment that wanted no restart does want one.
func TestASettingChangedDuringADeployWithoutARestart(t *testing.T) {
	s, f := newCodeSiteServer(t)
	for site, change := range map[string]func(id string){
		"byconfig": func(id string) {
			doReq(t, s, http.MethodPatch, id+"/config/web", `{"properties":{"appCommandLine":"new"}}`)
		},
		"byput": func(id string) {
			putResource(t, s, id, `{"location":"eastus","kind":"app,linux","properties":{"siteConfig":{"linuxFxVersion":"PYTHON|3.11","appCommandLine":"new"}}}`)
		},
	} {
		id := codeSite(t, s, site, "PYTHON|3.11", "")
		block := make(chan struct{})
		f.BlockRun = block
		toHost(s, "POST", site+"."+s.scmSuffix(), "/api/zipdeploy?isAsync=true&restart=false", zipOf(t, map[string]string{"a": "1"}))
		change(id)
		close(block)
		s.waitForProvisions()
		if opts, _ := runFor(t, f, id); len(opts.Args) != 1 || opts.Args[0] != "new" {
			t.Errorf("%s: it runs with %v", site, opts.Args)
		}
	}
}

// A stop during a build ends what runs, and the build is carried out: the
// files are on a stopped site all the same.
func TestAStopDuringABuild(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "sb", "PYTHON|3.11", buildSetting)
	starts := startsOf(f)
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) { return 0, false } // a build that goes on
	toHost(s, "POST", "sb."+s.scmSuffix(), "/api/zipdeploy?isAsync=true", zipOf(t, map[string]string{"a": "1"}))
	for len(stepsFor(f, id)) == 0 {
		time.Sleep(time.Millisecond)
	}
	f.SetExitOnRun(onlySteps)
	doReq(t, s, http.MethodPost, id+"/stop", "")
	s.waitForProvisions()
	if k, _ := latestStatus(t, s, id, "sb"); k != 4 {
		t.Errorf("the deployment reads %v", k)
	}
	if n := containersFor(f, id); n != 0 || startsOf(f) != starts || len(stepsFor(f, id)) != 2 {
		t.Errorf("%d containers, %d starts, %d builds", n, startsOf(f)-starts, len(stepsFor(f, id)))
	}
}

// Killed while it was building: the restart builds it again.
func TestARestartFinishesABuild(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "kb", "PYTHON|3.11", buildSetting)
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) { return 0, false }
	toHost(s, "POST", "kb."+s.scmSuffix(), "/api/zipdeploy?isAsync=true", zipOf(t, map[string]string{"new": "1"}))
	for len(stepsFor(f, id)) == 0 {
		time.Sleep(time.Millisecond)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(s.cfg.DataDir)); err != nil {
		t.Fatal(err)
	}
	f2 := docker.NewFakeFor(t)
	f2.Answer, f2.ExitOnRun = true, onlySteps
	defer f2.Shut()
	s2 := codeSiteServerOn(t, f2, dir)
	s2.reattach(context.Background())
	s2.waitForProvisions()
	if script := strings.Join(stepsFor(f2, id)[0].Args, " "); !strings.Contains(script, "pip install") {
		t.Error("the restart did not build it")
	}
	if k, arm := latestStatus(t, s2, id, "kb"); k != 4 || arm["status"] != "RuntimeSuccessful" {
		t.Errorf("the deployment reads %v %v", k, arm["status"])
	}
	s.siteTurns.of(id).cancel() // the first one, which is still at it
	s.waitForProvisions()
}
