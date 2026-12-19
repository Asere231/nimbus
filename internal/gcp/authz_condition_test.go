package gcp

import (
	"net/http"
	"strings"
	"testing"
)

// A binding's condition was stored, read back and ignored: one that had
// expired a year earlier still granted, on a bucket and on the project
// (measured 2026-12-19).
func TestAConditionalBindingDoesNotGrantByItself(t *testing.T) {
	const expired = `request.time < timestamp("2020-01-01T00:00:00Z")`
	binding := func(conditional bool) string {
		b := `{"role":"roles/storage.objectViewer","members":["` + appMember + `"]`
		if conditional {
			b += `,"condition":{"title":"old","expression":"` + strings.ReplaceAll(expired, `"`, `\"`) + `"}`
		}
		return b + "}"
	}
	for _, where := range []string{"bucket", "project"} {
		s := newEnforcingServer(t, "")
		if rec := asMember(t, s, "", http.MethodPost, "/storage/v1/b?project="+s.cfg.ProjectID, `{"name":"reports"}`); rec.Code >= 300 {
			t.Fatalf("creating the bucket: %d %s", rec.Code, rec.Body)
		}
		set := func(bindings string) {
			method, path, body := http.MethodPut, "/storage/v1/b/reports/iam", `{"version":3,"bindings":[`+bindings+`]}`
			if where == "project" {
				method, path = http.MethodPost, "/v1/projects/"+s.cfg.ProjectID+":setIamPolicy"
				body = `{"policy":` + body + `}`
			}
			rec := asMember(t, s, "", method, path, body)
			if rec.Code != 200 {
				t.Fatalf("setting the %s policy: %d %s", where, rec.Code, rec.Body)
			}
		}
		list := func() (int, string) {
			rec := asMember(t, s, appMember, http.MethodGet, "/storage/v1/b/reports/o", "")
			return rec.Code, rec.Body.String()
		}
		set(binding(true))
		if code, raw := list(); code != 403 || !strings.Contains(raw, "does not evaluate IAM conditions") || !strings.Contains(raw, "request.time") {
			t.Errorf("%s: an expired binding: %d %s", where, code, raw)
		}
		set(binding(true) + "," + binding(false))
		if code, raw := list(); code != 200 {
			t.Errorf("%s: a binding without a condition beside it: %d %s", where, code, raw)
		}
	}
}
