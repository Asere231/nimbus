package gcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

const (
	wiPool = "nimbus-local.svc.id.goog"
	wiRoot = "//iam.googleapis.com/projects/100000000001/locations/global/workloadIdentityPools/" + wiPool
)

// identityCluster is a running cluster with a workload pool, IAM enforced.
func identityCluster(t *testing.T, config string) (*Server, *docker.Fake, *k3stest.API) {
	t.Helper()
	s, f, store := interruptedServer(t)
	key, err := core.EnsureSigningKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.signing, s.cfg.EnforceIAM = key, true
	id := s.clusterLink("us-central1-a", "c")
	store.Put(&core.Resource{ID: id, Cloud: "gcp", Type: TypeGKECluster, Name: "c", Location: "us-central1-a",
		Body: []byte(`{"name":"c","id":"uid1","status":"RUNNING","nodePools":[{"name":"p","nodeCount":1,"status":"RUNNING","config":` + config + `}],
			"workloadIdentityConfig":{"workloadPool":"` + wiPool + `"}}`)})
	api := k3stest.New(t, f)
	api.Run("nimbus-gke", id, "c")
	s.reattach(t.Context())
	s.waitForStarts()
	t.Cleanup(func() { s.identities.keep(nil) })
	return s, f, api
}

func hasPods(api *k3stest.API, pods ...string) {
	var items []string
	for i, p := range pods {
		ns, ksa, _ := strings.Cut(p, "/")
		items = append(items, fmt.Sprintf(`{"metadata":{"namespace":%q},"spec":{"serviceAccountName":%q},"status":{"phase":"Running","podIP":"10.42.0.%d"}}`, ns, ksa, i+1))
	}
	api.Objects.Store("/api/v1/pods", `{"items":[`+strings.Join(items, ",")+`]}`)
}

func hasAccount(api *k3stest.API, namespace, name, annotations string) {
	api.Objects.Store("/api/v1/namespaces/"+namespace+"/serviceaccounts/"+name, `{"metadata":{"uid":"u-`+name+`","annotations":{`+annotations+`}}}`)
}

var route = regexp.MustCompile(`-s (10\.42\.0\.\d+)/32 .*IP:(\d+)`)

// routes is where the last script a node ran sends each pod.
func routes(f *docker.Fake) map[string]string {
	calls := f.AllCalls()
	for i := len(calls) - 1; i >= 0; i-- {
		if _, rules, ok := strings.Cut(calls[i], "-F NIMBUS-METADATA"); ok {
			out := map[string]string{}
			for _, m := range route.FindAllStringSubmatch(rules, -1) {
				out[m[1]] = m[2]
			}
			return out
		}
	}
	return nil
}

func podAsks(t *testing.T, port, path string) (int, string) {
	t.Helper()
	res, err := http.Get("http://127.0.0.1:" + port + "/computeMetadata/v1/" + path)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.Header.Get("Metadata-Flavor") != "Google" {
		t.Errorf("%s did not say it is Google's", path)
	}
	return res.StatusCode, string(raw)
}

func tokenAt(t *testing.T, port string) string {
	t.Helper()
	code, out := podAsks(t, port, "instance/service-accounts/default/token")
	var doc struct {
		AccessToken string `json:"access_token"`
	}
	if code != 200 || json.Unmarshal([]byte(out), &doc) != nil || doc.AccessToken == "" {
		t.Fatalf("token: %d %s", code, out)
	}
	return doc.AccessToken
}

func TestAPodIsItsServiceAccount(t *testing.T) {
	s, f, api := identityCluster(t, `{}`)
	hasPods(api, "team/plain", "team/other", "team/named")
	hasAccount(api, "team", "plain", "")
	hasAccount(api, "team", "other", "")
	hasAccount(api, "team", "named", `"iam.gke.io/return-principal-id-as-email":"true"`)
	s.syncIdentities(t.Context())
	to := routes(f)
	if len(to) != 3 || to["10.42.0.1"] == to["10.42.0.2"] {
		t.Fatalf("%v", to)
	}
	for path, want := range map[string]string{
		"instance/service-accounts/":               "default/\n" + wiPool + "/\n",
		"instance/service-accounts/default/email":  wiPool,
		"instance/service-accounts/default/scopes": "https://www.googleapis.com/auth/cloud-platform\n",
		"instance/attributes/cluster-name":         "c",
		"instance/attributes/cluster-location":     "us-central1-a",
		"instance/attributes/cluster-uid":          "uid1",
		"project/project-id":                       "nimbus-local",
		"project/numeric-project-id":               "100000000001",
	} {
		if code, out := podAsks(t, to["10.42.0.1"], path); code != 200 || out != want {
			t.Errorf("%s: %d %q", path, code, out)
		}
	}
	if code, out := podAsks(t, to["10.42.0.3"], "instance/service-accounts/default/email"); out != "principal:"+wiRoot+"/subject/ns/team/sa/named" {
		t.Errorf("%d %s", code, out)
	}
	if code, out := podAsks(t, to["10.42.0.1"], "instance/service-accounts/default/identity?audience=x"); code != 404 || !strings.Contains(out, impersonateAnnotation) {
		t.Errorf("an ID token for no Google account: %d %s", code, out)
	}

	plain, other := tokenAt(t, to["10.42.0.1"]), tokenAt(t, to["10.42.0.2"])
	can := func(token string) bool {
		code, _ := gcpAs(t, s, token, "GET", "/storage/v1/b?project=nimbus-local", "")
		return code == 200
	}
	if can(plain) {
		t.Error("a pod nothing was granted lists buckets")
	}
	for _, c := range []struct {
		member       string
		plain, other bool
	}{
		{"principal:" + wiRoot + "/subject/ns/team/sa/plain", true, false},
		{"serviceAccount:" + wiPool + "[team/plain]", true, false},
		{"principal:" + wiRoot + "/kubernetes.serviceaccount.uid/u-plain", true, false},
		{"principalSet:" + wiRoot + "/namespace/team", true, true},
		{"principalSet:" + wiRoot + "/namespace/tea", false, false},
		{"principalSet:" + wiRoot + "/kubernetes.cluster/https://container.googleapis.com/v1/projects/nimbus-local/locations/us-central1-a/clusters/c", true, true},
		{"principalSet:" + wiRoot + "/kubernetes.cluster/https://container.googleapis.com/v1/projects/nimbus-local/locations/us-central1-a/clusters/d", false, false},
		{"principalSet:" + wiRoot + "/*", true, true},
	} {
		setProject(t, s, `{"role":"roles/storage.admin","members":["`+c.member+`"]}`)
		if can(plain) != c.plain || can(other) != c.other {
			t.Errorf("%s: plain %v, other %v", c.member, can(plain), can(other))
		}
	}
}

func TestAPodUsesTheGoogleAccountItIsLinkedTo(t *testing.T) {
	s, f, api := identityCluster(t, `{}`)
	const app = "app@nimbus-local.iam.gserviceaccount.com"
	must(t, s, "POST", "/v1/projects/nimbus-local/serviceAccounts", `{"accountId":"app"}`)
	hasPods(api, "team/linked", "team/lost")
	hasAccount(api, "team", "linked", `"iam.gke.io/gcp-service-account":"`+app+`"`)
	hasAccount(api, "team", "lost", `"iam.gke.io/gcp-service-account":"gone@nimbus-local.iam.gserviceaccount.com"`)
	s.syncIdentities(t.Context())
	at := routes(f)["10.42.0.1"]
	if _, out := podAsks(t, at, "instance/service-accounts/default/email"); out != app {
		t.Errorf("email %s", out)
	}
	const token, identity = "instance/service-accounts/default/token", "instance/service-accounts/default/identity?audience=me"
	for path, permission := range map[string]string{token: "iam.serviceAccounts.getAccessToken", identity: "iam.serviceAccounts.getOpenIdToken"} {
		if code, out := podAsks(t, at, path); code != 403 || !strings.Contains(out, permission) {
			t.Errorf("%s with no binding: %d %s", path, code, out)
		}
	}
	allow := func(member string) {
		must(t, s, "POST", "/v1/projects/nimbus-local/serviceAccounts/"+app+":setIamPolicy",
			`{"policy":{"bindings":[{"role":"roles/iam.workloadIdentityUser","members":["`+member+`"]}]}}`)
	}
	allow("serviceAccount:" + wiPool + "[team/someone]")
	if code, _ := podAsks(t, at, token); code != 403 {
		t.Errorf("somebody else's binding: %d", code)
	}
	allow("serviceAccount:" + wiPool + "[team/linked]")
	setProject(t, s, `{"role":"roles/storage.admin","members":["serviceAccount:`+app+`"]}`)
	if code, out := gcpAs(t, s, tokenAt(t, at), "GET", "/storage/v1/b?project=nimbus-local", ""); code != 200 {
		t.Errorf("as %s: %d %s", app, code, out)
	}
	if code, out := podAsks(t, at, identity); code != 200 || strings.Count(out, ".") != 2 {
		t.Errorf("identity: %d %s", code, out)
	}
	if code, out := podAsks(t, routes(f)["10.42.0.2"], token); code != 404 || !strings.Contains(out, "gone@") {
		t.Errorf("an account that is not there: %d %s", code, out)
	}
	// Without IAM enforced nothing is refused.
	allow("serviceAccount:" + wiPool + "[team/someone]")
	s.cfg.EnforceIAM = false
	if code, out := podAsks(t, at, token); code != 200 {
		t.Errorf("%d %s", code, out)
	}
}

func TestRoutesFollowThePods(t *testing.T) {
	s, f, api := identityCluster(t, `{}`)
	hasPods(api, "a/x", "a/x", "b/x")
	hasAccount(api, "a", "x", "")
	s.syncIdentities(t.Context())
	first := routes(f)
	if first["10.42.0.1"] != first["10.42.0.2"] || first["10.42.0.1"] == first["10.42.0.3"] {
		t.Errorf("%v", first)
	}
	if node := f.Containers()[0].Name; true {
		if labels, _ := api.Node(node); labels[metadataNodeLabel] != "true" {
			t.Errorf("labels %v", labels)
		}
	}
	sent := len(api.Sent())
	s.syncIdentities(t.Context())
	if len(api.Sent()) != sent {
		t.Errorf("told again: %+v", api.Sent()[sent:])
	}

	// A cluster that does not answer keeps what it has.
	api.Down.Store(true)
	s.syncIdentities(t.Context())
	api.Down.Store(false)
	if code, _ := podAsks(t, first["10.42.0.1"], "project/project-id"); code != 200 {
		t.Errorf("after a pass that failed: %d", code)
	}

	hasPods(api, "a/x")
	s.syncIdentities(t.Context())
	if got := routes(f); len(got) != 1 || got["10.42.0.1"] != first["10.42.0.1"] {
		t.Errorf("%v, was %v", got, first)
	}
	if code, _ := podAsks(t, first["10.42.0.3"], "project/project-id"); code != 0 {
		t.Errorf("a server for no pod answers %d", code)
	}

	// Turned off.
	must(t, s, "PUT", countPath, `{"update":{"desiredWorkloadIdentityConfig":{"workloadPool":""}}}`)
	if _, set := must(t, s, "GET", countPath, "")["workloadIdentityConfig"]; set {
		t.Error("turned off, and the cluster still has the block")
	}
	s.syncIdentities(t.Context())
	if got := routes(f); len(got) != 0 {
		t.Errorf("off: %v", got)
	}
	if code, _ := podAsks(t, first["10.42.0.1"], "project/project-id"); code != 0 {
		t.Errorf("off, and it answers %d", code)
	}
	calls := len(f.AllCalls())
	s.syncIdentities(t.Context())
	if len(f.AllCalls()) != calls {
		t.Error("turned off twice")
	}
}

func TestThePodsAreWatched(t *testing.T) {
	s, f, api := identityCluster(t, `{}`)
	hasPods(api)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan bool)
	go func() { s.watchIdentities(ctx); close(done) }()
	until(t, "a first pass", func() bool { return routes(f) != nil })
	hasPods(api, "a/x")
	until(t, "a route for the pod", func() bool { return routes(f)["10.42.0.1"] != "" })
	at := routes(f)["10.42.0.1"]
	cancel()
	<-done
	if code, _ := podAsks(t, at, ""); code != 0 {
		t.Error("it answers after Nimbus stopped")
	}
}

func TestAPoolMayKeepItsNodesMetadata(t *testing.T) {
	s, f, api := identityCluster(t, `{"workloadMetadataConfig":{"mode":"GCE_METADATA"}}`)
	hasPods(api, "a/x")
	s.syncIdentities(t.Context())
	if got := routes(f); got != nil {
		t.Errorf("%v", got)
	}
}

func TestWhichPoolAClusterIsIn(t *testing.T) {
	s := newGKETestServer(t)
	const clusters = "/v1/projects/nimbus-local/locations/us-central1-a/clusters"
	if code, doc := askFor(t, s, "POST", clusters, `{"cluster":{"name":"x","workloadIdentityConfig":{"workloadPool":"other.svc.id.goog"}}}`); code != 400 {
		t.Errorf("another project's: %d %v", code, doc)
	}
	must(t, s, "POST", clusters, `{"cluster":{"name":"c"}}`)
	mode := func(pool string) any {
		return mapOf(mapOf(must(t, s, "GET", countPath+"/nodePools/"+pool, "")["config"])["workloadMetadataConfig"])["mode"]
	}
	if got := mode("default-pool"); got != nil {
		t.Errorf("a cluster with none: %v", got)
	}
	set := `{"workloadMetadataConfig":{"mode":"GKE_METADATA"}}`
	if code, _ := askFor(t, s, "PUT", countPath+"/nodePools/default-pool", set); code != 400 {
		t.Errorf("GKE_METADATA without a pool: %d", code)
	}
	if code, _ := askFor(t, s, "PUT", countPath, `{"update":{"desiredWorkloadIdentityConfig":{"workloadPool":"other.svc.id.goog"}}}`); code != 400 {
		t.Errorf("a change to another's: %d", code)
	}
	must(t, s, "PUT", countPath, `{"update":{"desiredWorkloadIdentityConfig":{"workloadPool":"`+wiPool+`"},"desiredReleaseChannel":{"channel":"STABLE"}}}`)
	body := must(t, s, "GET", countPath, "")
	if mapOf(body["workloadIdentityConfig"])["workloadPool"] != wiPool || mapOf(body["releaseChannel"])["channel"] != "STABLE" || body["desiredReleaseChannel"] != nil {
		t.Errorf("%v", body)
	}
	must(t, s, "PUT", countPath+"/nodePools/default-pool", `{"nodePoolId":"default-pool","labels":{"labels":{"a":"b"}},"tags":{"tags":["t"]},"resourceLabels":{"labels":{"c":"d"}},"nodeVersion":"1.9","upgradeSettings":{"maxSurge":2}}`)
	must(t, s, "PUT", countPath+"/nodePools/default-pool", set)
	pool := must(t, s, "GET", countPath+"/nodePools/default-pool", "")
	config, _ := json.Marshal(pool["config"])
	if string(config) != `{"labels":{"a":"b"},"resourceLabels":{"c":"d"},"tags":["t"],"workloadMetadataConfig":{"mode":"GKE_METADATA"}}` ||
		pool["version"] != "1.9" || mapOf(pool["upgradeSettings"])["maxSurge"] != 2.0 || pool["nodePoolId"] != nil {
		t.Errorf("%s %v", config, pool)
	}
	must(t, s, "POST", countPath+"/nodePools", `{"nodePool":{"name":"new","initialNodeCount":1}}`)
	must(t, s, "POST", countPath+"/nodePools", `{"nodePool":{"name":"old","initialNodeCount":1,"config":{"workloadMetadataConfig":{"mode":"GCE_METADATA"}}}}`)
	if mode("new") != "GKE_METADATA" || mode("old") != "GCE_METADATA" {
		t.Errorf("new %v, old %v", mode("new"), mode("old"))
	}
}

// Nothing runs in a node that is starting.
func TestRoutesWaitForAChangeOfNodes(t *testing.T) {
	s, f, api := identityCluster(t, `{}`)
	hasPods(api, "a/x")
	s.syncIdentities(t.Context())
	first := routes(f)
	hold := make(chan struct{})
	f.BlockRun = hold
	id := s.clusterLink("us-central1-a", "c")
	done := make(chan error, 1)
	go func() { done <- s.k3s.Scale(t.Context(), id, func() int { return 2 }) }()
	until(t, "the scale to begin", func() bool { return s.k3s.Changing(id) })
	calls := func() (n int) {
		for _, c := range f.AllCalls() {
			if strings.HasPrefix(c, "exec ") {
				n++
			}
		}
		return n
	}
	before := calls()
	hasPods(api, "a/x", "b/x")
	s.syncIdentities(t.Context())
	if calls() != before {
		t.Error("it ran something in a node while they change")
	}
	if code, _ := podAsks(t, first["10.42.0.1"], "project/project-id"); code != 200 {
		t.Errorf("a pod that was served is not: %d", code)
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.syncIdentities(t.Context())
	if len(routes(f)) != 2 {
		t.Errorf("%v", routes(f))
	}
	for _, c := range f.Containers() {
		if labels, _ := api.Node(c.Name); labels[metadataNodeLabel] != "true" {
			t.Errorf("%s: %v", c.Name, labels)
		}
	}
}

func TestWhatAMetadataServerSaysAtItsRoot(t *testing.T) {
	for path, want := range map[string]int{"/": 200, "/computeMetadata/v1": 200, "/computeMetadata/v1/instance/": 200, "/latest/meta-data": 404,
		"/computeMetadata/v1/nothing": 404, "/computeMetadata/v1/instance/service-accounts/default/token": 404} {
		rec := httptest.NewRecorder()
		serveMetadata(rec, httptest.NewRequest("GET", path, nil), map[string]string{"instance/id": "1"}, nil)
		if rec.Code != want || rec.Header().Get("Metadata-Flavor") != "Google" {
			t.Errorf("%s: %d %v", path, rec.Code, rec.Header())
		}
	}
}

// A cluster or a node made again under its old name is told everything again.
func TestAClusterMadeAgainIsToldAgain(t *testing.T) {
	s, f, api := identityCluster(t, `{}`)
	id := s.clusterLink("us-central1-a", "c")
	hasPods(api, "a/x")
	told := func(what string, want bool) {
		t.Helper()
		sent := len(api.Sent())
		s.syncIdentities(t.Context())
		if got := len(api.Sent()) > sent; got != want {
			t.Errorf("%s: told %v", what, got)
		}
	}
	told("at first", true)
	told("again", false)

	cl := s.k3s.Remove(id)
	s.syncIdentities(t.Context())
	s.k3s.Put(cl)
	told("after it was gone", true)
	told("again", false)

	hold := make(chan struct{})
	f.BlockRun = hold
	done := make(chan error, 1)
	go func() { done <- s.k3s.Scale(t.Context(), id, func() int { return 2 }) }()
	until(t, "the scale to begin", func() bool { return s.k3s.Changing(id) })
	s.syncIdentities(t.Context())
	s.identities.mu.Lock()
	if v, ok := s.identities.told[id]; ok {
		t.Errorf("while its nodes change it is remembered as %q", v)
	}
	s.identities.mu.Unlock()
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// It hands out credentials, so a web page may not reach it by a name of its own.
func TestAPodsMetadataServerRefusesAReboundName(t *testing.T) {
	p := newPodIdentities()
	port, err := p.port("k", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "secret") }))
	if err != nil {
		t.Fatal(err)
	}
	defer p.servers["k"].Close()
	for host, want := range map[string]int{"evil.example": 403, "metadata.google.internal": 200, "169.254.169.254": 200} {
		r, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
		r.Host = host
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("%s: %d", host, res.StatusCode)
		}
	}
}
