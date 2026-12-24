package gcp

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// askHost asks a container's metadata server, as the container's own variables
// name it.
func askHost(s *Server, host, path string) (int, string) {
	r := httptest.NewRequest("GET", "http://"+host+"/computeMetadata/v1/"+path, nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

func TestAContainerHasAMetadataServer(t *testing.T) {
	const app = "app@nimbus-local.iam.gserviceaccount.com"
	s, f := jobServer(t, func(o docker.RunOptions) int {
		if o.Env["K_SERVICE"] == "" {
			return 0
		}
		return -1
	})
	must(t, s, "POST", "/v2/projects/nimbus-local/locations/us-central1/services?serviceId=svc", `{"template":{"serviceAccount":"`+app+`","containers":[
		{"image":"nginx:1","ports":[{"containerPort":80}]},{"name":"side","image":"redis:7","env":[{"name":"GCE_METADATA_HOST","value":"mine"}]}]}}`)
	s.waitForStarts()
	makeJob(t, s, oneTask)
	runOf(t, s, "")
	s.waitForStarts()
	seen := map[string]string{}
	for _, o := range f.AllRuns() {
		host := o.Env["GCE_METADATA_HOST"]
		switch {
		case o.Image == "redis:7":
			if host != "mine" {
				t.Errorf("its own variable was replaced: %s", host)
			}
			continue
		case o.Env["GCE_METADATA_IP"] != host || !strings.HasSuffix(host, ":4703"):
			t.Fatalf("%v", o.Env)
		case len(o.HostAliases) != 1 || o.HostAliases[0]+":4703" != host:
			t.Errorf("%s is not resolved by %v", host, o.HostAliases)
		}
		for _, label := range strings.Split(o.HostAliases[0], ".") {
			if len(label) > 63 {
				t.Errorf("a label of %d", len(label))
			}
		}
		want := defaultRunAccount
		if o.Env["K_SERVICE"] != "" {
			want = app
		}
		code, out := askHost(s, host, "instance/service-accounts/default/email")
		if code != 200 || out != want {
			t.Errorf("%d %s, want %s", code, out, want)
		}
		seen[out] = host
	}
	if len(seen) != 2 {
		t.Fatalf("%v", seen)
	}
	host := seen[app]
	if _, out := askHost(s, host, "instance/region"); out != "projects/100000000001/regions/us-central1" {
		t.Error(out)
	}
	_, out := askHost(s, host, "instance/service-accounts/default/token")
	var doc map[string]any
	_ = json.Unmarshal([]byte(out), &doc)
	if member, ok := s.memberForToken(str(doc["access_token"])); !ok || member != "serviceAccount:"+app {
		t.Errorf("%s is %s", out, member)
	}

	// A name nobody but Nimbus can make.
	other := strings.Replace(host, host[:4], "0000", 1)
	if other == host {
		other = strings.Replace(host, host[:4], "1111", 1)
	}
	mine, theirs := strings.SplitN(host, ".", 2), strings.SplitN(seen[defaultRunAccount], ".", 2)
	for _, name := range []string{other, mine[0] + "." + theirs[1], "x" + metadataHosts, "x.!!" + metadataHosts} {
		if code, out := askHost(s, name, "instance/service-accounts/default/email"); code != 404 || strings.Contains(out, "@") {
			t.Errorf("%s: %d %s", name, code, out)
		}
	}
}
