package azure

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// secretKinds is a container app and a job, each with the secret "pw" and a
// variable that refers to it.
func secretKinds() map[string]func(secrets ...any) map[string]any {
	env := []any{map[string]any{"name": "PW", "secretRef": "pw"}, map[string]any{"name": "X", "value": "1"}}
	return map[string]func(secrets ...any) map[string]any{
		jobID: func(secrets ...any) map[string]any {
			return jobBody(func(cfg, tmpl map[string]any) {
				cfg["secrets"] = secrets
				tmpl["containers"].([]any)[0].(map[string]any)["env"] = env
			})
		},
		appPath("web"): func(secrets ...any) map[string]any {
			b := containerAppBody("nginx:alpine")
			raw, _ := json.Marshal(b)
			_ = json.Unmarshal(raw, &b)
			p := b["properties"].(map[string]any)
			p["configuration"].(map[string]any)["secrets"] = secrets
			p["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)["env"] = env
			return b
		},
	}
}

func secretOf(name string, value any) map[string]any {
	if value == nil {
		return map[string]any{"name": name}
	}
	return map[string]any{"name": name, "value": value}
}

func listSecrets(t *testing.T, srv *httptest.Server, path string) string {
	t.Helper()
	code, out := do(t, srv, "POST", path+"/listSecrets", nil)
	if code != 200 {
		t.Fatalf("listSecrets: %d %v", code, out)
	}
	var got []string
	for _, raw := range out["value"].([]any) {
		m := raw.(map[string]any)
		got = append(got, str(m["name"])+"="+str(m["value"]))
	}
	return strings.Join(got, " ")
}

func TestASecretIsListedAndNeverRead(t *testing.T) {
	for path, body := range secretKinds() {
		srv, s, f := newJobServer(t, nil)
		ends(f, 0)
		noValue := func(what string, out any) {
			t.Helper()
			if raw, _ := json.Marshal(out); strings.Contains(string(raw), "hunter") {
				t.Errorf("%s answers with a secret's value: %s", what, raw)
			}
		}
		code, out := do(t, srv, "PUT", path, body(secretOf("pw", "hunter2"), secretOf("other", "hunter3")))
		if code >= 300 {
			t.Fatalf("PUT %s: %d %v", path, code, out)
		}
		noValue("the PUT", out)
		_, out = do(t, srv, "GET", path, nil)
		noValue("a GET", out)
		if _, list := secretList(out); len(list) != 2 {
			t.Errorf("a read has the secrets %v", list)
		}
		_, out = do(t, srv, "GET", path[:strings.LastIndex(path, "/")], nil)
		noValue("a list", out)
		noValue("an event", s.bus.RecentEvents(100))
		if got := listSecrets(t, srv, path); got != "pw=hunter2 other=hunter3" {
			t.Errorf("listSecrets: %s", got)
		}

		// A read sent back, names and no values, keeps them; one left out
		// goes; a new value replaces.
		mustPut(t, srv, path, body(secretOf("pw", nil), secretOf("other", nil)))
		if got := listSecrets(t, srv, path); got != "pw=hunter2 other=hunter3" {
			t.Errorf("after a PUT with the names alone: %s", got)
		}
		mustPut(t, srv, path, body(secretOf("pw", "hunter4")))
		if got := listSecrets(t, srv, path); got != "pw=hunter4" {
			t.Errorf("after a PUT of one: %s", got)
		}
		// A PATCH that says nothing of them.
		if code, out := do(t, srv, "PATCH", path, map[string]any{"tags": map[string]any{"a": "b"}}); code >= 300 {
			t.Errorf("PATCH: %d %v", code, out)
		}
		if got := listSecrets(t, srv, path); got != "pw=hunter4" {
			t.Errorf("after a PATCH of the tags: %s", got)
		}
		if code, _ := do(t, srv, "PUT", path, body()); code != 400 {
			t.Errorf("a secretRef to a secret taken away: %d", code)
		}
	}
}

// azurerm 4.81.0 sends identity and keyVaultUrl empty, and reads no value out
// of a secret that has a keyVaultUrl at all (FlattenContainerAppSecrets).
func TestAnEmptyKeyVaultReferenceIsNone(t *testing.T) {
	for path, body := range secretKinds() {
		srv, _, _ := newJobServer(t, nil)
		sec := secretOf("pw", "hunter2")
		sec["identity"], sec["keyVaultUrl"] = "", ""
		ref := map[string]any{"name": "ref", "identity": "system", "keyVaultUrl": "https://v/secrets/s"}
		mustPut(t, srv, path, body(sec, ref))
		_, out := do(t, srv, "POST", path+"/listSecrets", nil)
		list := out["value"].([]any)
		if got := list[0].(map[string]any); len(got) != 2 || got["value"] != "hunter2" {
			t.Errorf("listSecrets: %v", got)
		}
		if got := list[1].(map[string]any); got["keyVaultUrl"] != ref["keyVaultUrl"] || got["identity"] != "system" {
			t.Errorf("a real reference: %v", got)
		}
	}
}

func TestASecretRefReachesTheContainer(t *testing.T) {
	kinds := secretKinds()
	srv, s, f := newJobServer(t, nil)
	ends(f, 0)
	mustPut(t, srv, jobID, kinds[jobID](secretOf("pw", "hunter2")))
	startJob(t, srv, nil)
	s.waitForJobs()
	f.ExitOnRun = nil
	mustPut(t, srv, appPath("web"), kinds[appPath("web")](secretOf("pw", "hunter2")))
	poll(t, "the app's container", func() bool { return hasImage(f, "nginx:alpine") })
	for _, o := range f.Runs {
		if o.Env["PW"] != "hunter2" || o.Env["X"] != "1" {
			t.Errorf("%s runs with %v", o.Image, o.Env)
		}
	}
}

func hasImage(f *docker.Fake, image string) bool {
	for _, c := range f.Containers() {
		if c.Image == image {
			return true
		}
	}
	return false
}

// A data directory from before 2026-12-12 has the values in the body.
func TestSecretsSavedInABodyAreTakenOut(t *testing.T) {
	store, _ := core.NewStore(core.NewBus(10), "")
	body := mustJSON(secretKinds()[jobID](secretOf("pw", "hunter2")))
	store.Put(&core.Resource{Cloud: "azure", ID: jobID, Type: typeJob, Name: "j", ParentID: delRG, Body: body})
	New(Config{}, store, core.NewBus(10)).useDocker(docker.NewFakeFor(t))
	r, _ := store.Get(jobID)
	if strings.Contains(string(r.Body), "hunter2") || r.Secrets["pw"] != "hunter2" {
		t.Errorf("body %s, secrets %v", r.Body, r.Secrets)
	}
}
