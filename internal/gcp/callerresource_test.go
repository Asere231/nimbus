package gcp

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

func callerOnRecord(t *testing.T, s *Server, token string) string {
	t.Helper()
	r := httptest.NewRequest("GET", "/storage/v1/b?project=nimbus-local", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	s.ServeHTTP(httptest.NewRecorder(), r)
	list := s.bus.RecentEvents(50)
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Kind == "request" && list[i].Action == "call" {
			return list[i].CallerID
		}
	}
	return "no record"
}

// Two services with one account: each token says which of them is calling.
func TestTheRecordNamesTheServiceThatCalled(t *testing.T) {
	s, f := jobServer(t, func(o docker.RunOptions) int { return -1 })
	const at = "/v2/projects/nimbus-local/locations/us-central1/services"
	for _, name := range []string{"one", "two"} {
		must(t, s, "POST", at+"?serviceId="+name, `{"template":{"containers":[{"image":"nginx:1","ports":[{"containerPort":80}]}]}}`)
	}
	s.waitForStarts()
	seen := 0
	for _, o := range f.AllRuns() {
		name := o.Env["K_SERVICE"]
		if name == "" {
			continue
		}
		code, out := askHost(s, o.Env["GCE_METADATA_HOST"], "instance/service-accounts/default/token")
		var tok struct {
			AccessToken string `json:"access_token"`
		}
		if code != 200 || json.Unmarshal([]byte(out), &tok) != nil {
			t.Fatalf("%d %s", code, out)
		}
		seen++
		if got := callerOnRecord(t, s, tok.AccessToken); !strings.HasSuffix(got, "/services/"+name) {
			t.Errorf("%s is on record as %q", name, got)
		}
		if _, err := s.store.Get(callerOnRecord(t, s, tok.AccessToken)); err != nil {
			t.Errorf("%s: the caller is not a resource: %v", name, err)
		}
	}
	if seen != 2 {
		t.Fatalf("%d services ran", seen)
	}
	for what, token := range map[string]string{"an account's own token": s.mintAccessToken(defaultRunAccount, scopeEverything), "an unknown one": "ya29.x", "the default": "nimbus"} {
		if got := callerOnRecord(t, s, token); got != "" {
			t.Errorf("%s has the caller %q", what, got)
		}
	}
	// A name from before the owner was in it still answers, for nobody.
	if code, _ := askHost(s, s.metadataName(defaultRunAccount, "us-central1", ""), "instance/service-accounts/default/token"); code != 200 {
		t.Errorf("an older name: %d", code)
	}
}
