package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// /home is one volume per site.

func homeOf(o docker.RunOptions) (volume, at string) {
	for v, p := range o.Volumes {
		return v, p
	}
	return "", ""
}

func TestWhichSitesKeepTheirHome(t *testing.T) {
	s, f := newCodeSiteServer(t)
	for _, c := range []struct{ name, kind, fx, setting, at string }{
		{"code", "app,linux", "PYTHON|3.11", "", "/home"},
		{"codeoff", "app,linux", "PYTHON|3.11", "false", "/home"},
		{"cont", "app,linux,container", "DOCKER|nginx:alpine", "", ""},
		{"contoff", "app,linux,container", "DOCKER|nginx:alpine", "false", ""},
		{"conton", "app,linux,container", "DOCKER|nginx:alpine", "true", "/home:nocopy"},
		{"cont1", "app,linux,container", "DOCKER|nginx:alpine", "1", "/home:nocopy"},
		{"fn", "functionapp,linux", "PYTHON|3.11", "true", ""},
	} {
		id := webRunSite + c.name
		set := ""
		if c.setting != "" {
			set = `{"name":"WEBSITES_ENABLE_APP_SERVICE_STORAGE","value":"` + c.setting + `"}`
		}
		putResource(t, s, id, `{"location":"eastus","kind":"`+c.kind+`","properties":{"siteConfig":{"linuxFxVersion":"`+c.fx+`","appSettings":[`+set+`]}}}`)
		s.waitForProvisions()
		opts, ok := runFor(t, f, id)
		if !ok {
			t.Fatalf("%s runs nothing", c.name)
		}
		volume, at := homeOf(opts)
		if at != c.at || (at != "") != (volume == homeVolume(id)) {
			t.Errorf("%s has %q at %q, want it at %q", c.name, volume, at, c.at)
		}
	}
}

func TestAHomeIsKeptUntilTheSiteGoes(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := webRunSite + "kept"
	// Left by a killed Nimbus, from another site of this name.
	f.Volumes[homeVolume(id)] = map[string]bool{}
	removed := func() (n int) {
		for _, c := range f.AllCalls() {
			if c == "volume-rm "+homeVolume(id) {
				n++
			}
		}
		return n
	}
	codeSite(t, s, "kept", "PYTHON|3.11", "")
	if removed() != 1 {
		t.Error("it started with what another site left")
	}
	first, _ := runFor(t, f, id)
	toHost(s, "POST", "kept."+s.scmSuffix(), "/api/publish?type=zip", zipOf(t, map[string]string{"app.py": "x"}))
	if step := stepsFor(f, id)[0]; step.Volumes[homeVolume(id)] != stepHome || step.Network != "none" {
		t.Errorf("the code was placed with %+v", step)
	}
	for _, verb := range []string{"restart", "stop", "start"} {
		doReq(t, s, http.MethodPost, id+"/"+verb, "")
		s.waitForProvisions()
	}
	codeSite(t, s, "kept", "PYTHON|3.12", "")
	if last, _ := runFor(t, f, id); removed() != 1 || last.Volumes[homeVolume(id)] != first.Volumes[homeVolume(id)] {
		t.Errorf("removed %d times; mounted %v", removed(), last.Volumes)
	}
	doReq(t, s, http.MethodDelete, id, "")
	if len(f.Volumes) != 0 {
		t.Errorf("left after the delete: %v", f.Volumes)
	}
}

// Azure keeps what was deployed over anything else, so it is the code that is
// put in place before every start, and a volume that has it is left alone.
func TestEveryStartHasTheCodeInPlace(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "plc", "PYTHON|3.11", "")
	toHost(s, "POST", "plc."+s.scmSuffix(), "/api/publish?type=zip", zipOf(t, map[string]string{"app.py": "x"}))
	doReq(t, s, http.MethodPost, id+"/restart", "")
	s.waitForProvisions()
	steps := stepsFor(f, id)
	code := str(siteBody(t, s, id)[siteCode])
	if len(steps) != 2 {
		t.Fatalf("%d steps", len(steps))
	}
	for _, st := range steps {
		if st.Args[len(st.Args)-1] != code || code == "" {
			t.Errorf("the step is for %q, want %q", st.Args[len(st.Args)-1], code)
		}
	}
}

// What the script does, with a real daemon: one is needed for a volume.
func TestARealStepPlacesCode(t *testing.T) {
	if os.Getenv("NIMBUS_DOCKER_TESTS") != "1" {
		t.Skip("set NIMBUS_DOCKER_TESTS=1 to run tests that need a real Docker daemon")
	}
	ctx := context.Background()
	d := docker.NewCLI()
	if err := d.Available(ctx); err != nil {
		t.Skip(err)
	}
	volume := fmt.Sprintf("nimbus-test-home-%d", os.Getpid())
	defer d.RemoveVolume(ctx, volume)
	e := run.New(run.Config{NamePrefix: "nimbus-test-place"}, d)
	step := func(script string, args ...string) (string, error) {
		st := run.Step{ResourceID: "/test/" + volume, Name: "t", Image: "debian:12",
			Command: append([]string{"bash", "-c", script, "place"}, args...), Volumes: map[string]string{volume: stepHome}}
		if len(args) > 0 {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, args[0]+".txt"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(filepath.Join(dir, ".hidden"), nil, 0o644)
			st.VolumesRO = map[string]string{dir: stepCode}
		}
		err := e.RunStep(ctx, st)
		var failed *run.StepFailed
		if errors.As(err, &failed) {
			return failed.Output, err
		}
		return "", err
	}
	look := func() string { // a step's output is told only when it fails
		out, _ := step("cd " + stepHome + "; find . -type f | sort; cat site/.nimbus-deployment; exit 1")
		return strings.Join(strings.Fields(out), " ")
	}
	place := func(id, build, want string) {
		t.Helper()
		if _, err := step(placeScript(build), id); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if got := look(); got != want {
			t.Errorf("after %s:\n%s\nwant\n%s", id, got, want)
		}
	}
	place("v1", "", "./site/.nimbus-deployment ./site/wwwroot/.hidden ./site/wwwroot/v1.txt v1")
	// What the app wrote: in wwwroot it goes with the next deploy, beside it
	// stays.
	_, _ = step("cd " + stepHome + "; echo 1 > mine; echo 1 > site/wwwroot/log")
	place("v2", "echo 1 > built", "./mine ./site/.nimbus-deployment ./site/wwwroot/.hidden ./site/wwwroot/built ./site/wwwroot/v2.txt v2")
	// There already: not even the build is run again.
	if _, err := step(placeScript("exit 3"), "v2"); err != nil {
		t.Errorf("the same deployment again: %v", err)
	}
	before := look()
	if out, err := step(placeScript("echo no such package; exit 3"), "v3"); err == nil || out != "no such package" {
		t.Errorf("a build that fails: %q %v", out, err)
	}
	// And one with a command that fails before others that do not.
	if _, err := step(placeScript("false\necho 1 > built"), "v3"); err == nil {
		t.Error("a build went on past a command that failed")
	}
	if got := look(); got != before {
		t.Errorf("a build that failed changed the site:\n%s", got)
	}
	// Killed between taking the old one away and putting the new one there.
	_, _ = step("cd " + stepHome + "/site; mkdir .new; echo half > .new/half; mv wwwroot .old")
	place("v4", "", "./mine ./site/.nimbus-deployment ./site/wwwroot/.hidden ./site/wwwroot/v4.txt v4")
}

// A site's settings are text to the app, whatever JSON a client sends:
// `az webapp up` sends true.
func TestAppSettingsAreText(t *testing.T) {
	const list = `"appSettings":[{"name":"A","value":true},{"name":"B","value":1500000},{"name":"C","value":"x"},{"name":"D","value":0.5}]`
	want := map[string]string{"A": "true", "B": "1500000", "C": "x", "D": "0.5"}
	// Saved by a Nimbus that kept them as they came.
	for who, read := range map[string]func(map[string]any) map[string]string{"a web app": containerSiteEnv, "a function app": functionAppEnv} {
		var body map[string]any
		if err := json.Unmarshal([]byte(`{"properties":{"siteConfig":{`+list+`}}}`), &body); err != nil {
			t.Fatal(err)
		}
		for k, v := range want {
			if got := read(body)[k]; got != v {
				t.Errorf("%s reads a saved %s as %q, want %q", who, k, got, v)
			}
		}
	}
	s, f := newCodeSiteServer(t)
	for name, c := range map[string]struct{ kind, fx string }{
		"tcode": {"app,linux", "PYTHON|3.11"}, "tcont": {"app,linux,container", "DOCKER|nginx:alpine"}, "tfn": {"functionapp,linux", "PYTHON|3.11"},
	} {
		id := webRunSite + name
		check := func(how string) {
			t.Helper()
			s.waitForProvisions()
			opts, _ := runFor(t, f, id)
			read := string(doReq(t, s, "POST", id+"/config/appsettings/list", "").Body.Bytes())
			for k, v := range want {
				if opts.Env[k] != v {
					t.Errorf("%s by %s: %s is %q, want %q", name, how, k, opts.Env[k], v)
				}
				if !strings.Contains(read, `"`+k+`":"`+v+`"`) {
					t.Errorf("%s by %s reads back %s", name, how, read)
				}
			}
		}
		put := func(settings string) {
			putResource(t, s, id, `{"location":"eastus","kind":"`+c.kind+`","properties":{"siteConfig":{"linuxFxVersion":"`+c.fx+`"`+settings+`}}}`)
		}
		put("," + list)
		check("the site")
		put("")
		doReq(t, s, "PUT", id+"/config/appsettings", `{"properties":{"A":true,"B":1500000,"C":"x","D":0.5}}`)
		check("config/appsettings")
		put("")
		doReq(t, s, "PATCH", id+"/config/web", `{"properties":{`+list+`}}`)
		check("config/web")
	}
}
