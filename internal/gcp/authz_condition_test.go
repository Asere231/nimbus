package gcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/core"
)

// conditional is a binding for the app, with a condition unless expr is "".
func conditional(role, expr string) string {
	b := `{"role":"` + role + `","members":["` + appMember + `"]`
	if expr != "" {
		text, _ := json.Marshal(expr)
		b += `,"condition":{"title":"t","expression":` + string(text) + `}`
	}
	return b + "}"
}

func setProject(t *testing.T, s *Server, bindings ...string) {
	t.Helper()
	body := `{"policy":{"version":3,"bindings":[` + strings.Join(bindings, ",") + `]}}`
	if code, out := gcpAs(t, s, "", "POST", "/v1/projects/nimbus-local:setIamPolicy", body); code != 200 {
		t.Fatalf("setting the project policy: %d %s", code, out)
	}
}

const uniform = `"iamConfiguration":{"uniformBucketLevelAccess":{"enabled":true}}`

// A binding's condition was stored, read back and ignored: one that had
// expired a year earlier still granted, on a bucket and on the project
// (measured 2026-12-19).
func TestAnExpiredBindingDoesNotGrant(t *testing.T) {
	const role = "roles/storage.objectViewer"
	const expired, valid = `request.time < timestamp("2020-01-01T00:00:00Z")`, `request.time < timestamp("2120-01-01T00:00:00Z")`
	for _, where := range []string{"bucket", "project"} {
		s := newEnforcingServer(t, "")
		bucket(t, s, uniform)
		set := func(bindings ...string) {
			if where == "project" {
				setProject(t, s, bindings...)
				return
			}
			must(t, s, "PUT", "/storage/v1/b/b/iam", `{"version":3,"bindings":[`+strings.Join(bindings, ",")+`]}`)
		}
		for i, c := range []struct {
			bindings []string
			want     int
		}{
			{[]string{conditional(role, expired)}, 403},
			{[]string{conditional(role, valid)}, 200},
			{[]string{conditional(role, expired), conditional(role, "")}, 200},
		} {
			set(c.bindings...)
			code, raw := gcpAs(t, s, appMember, "GET", "/storage/v1/b/b/o", "")
			if code != c.want || code == 403 && !strings.Contains(raw, "2020-01-01") {
				t.Errorf("%s %d: %d %s", where, i, code, raw)
			}
		}
	}
}

// What a request's resource is called, asked through whole requests.
func TestAConditionSeesTheResource(t *testing.T) {
	const compute = "/compute/v1/projects/nimbus-local"
	is := func(kind string) string { return `resource.type == "` + kind + `"` }
	name := func(prefix string) string { return `resource.name.startsWith("` + prefix + `")` }
	const buckets = "projects/_/buckets/"
	for _, c := range []struct {
		role, expr, method, path, body string
		allowed                        bool
	}{
		{"storage.admin", name(buckets + "b/objects/logs/"), "GET", "/storage/v1/b/b/o/logs%2Fa", "", true},
		{"storage.admin", name(buckets + "b/objects/logs/"), "GET", "/storage/v1/b/b/o/other", "", false},
		{"storage.admin", name(buckets + "b/objects/logs/"), "POST", up + "logs/new", "x", true},
		{"storage.admin", name(buckets + "b/objects/logs/"), "POST", up + "new", "x", false},
		// A list is asked of the bucket, so an object's name cannot narrow it.
		{"storage.admin", name(buckets + "b/objects/logs/"), "GET", "/storage/v1/b/b/o?prefix=logs/", "", false},
		{"storage.admin", `resource.name == "` + buckets + `b"`, "GET", "/storage/v1/b/b/o", "", true},
		{"storage.admin", is("storage.googleapis.com/Object"), "GET", "/storage/v1/b/b/o/other", "", true},
		{"storage.admin", is("storage.googleapis.com/Object"), "GET", "/storage/v1/b/b", "", false},
		{"storage.admin", is("storage.googleapis.com/Bucket"), "GET", "/storage/v1/b/b", "", true},
		{"storage.admin", is("cloudresourcemanager.googleapis.com/Project"), "GET", "/storage/v1/b", "", true},
		{"storage.admin", is("cloudresourcemanager.googleapis.com/Project"), "POST", "/storage/v1/b", `{"name":"new"}`, true},
		{"storage.admin", is("storage.googleapis.com/Bucket"), "POST", "/storage/v1/b", `{"name":"new"}`, false},
		{"storage.admin", `resource.service == "storage.googleapis.com"`, "GET", "/storage/v1/b/b/o/other", "", true},
		{"storage.admin", `resource.service == "compute.googleapis.com"`, "GET", "/storage/v1/b/b/o/other", "", false},

		{"compute.admin", name("projects/nimbus-local/zones/us-central1-a/instances/dev-"), "GET", compute + "/zones/us-central1-a/instances/dev-1", "", true},
		{"compute.admin", name("projects/nimbus-local/zones/us-central1-a/instances/dev-"), "POST", compute + "/zones/us-central1-a/instances/dev-1/stop", "", true},
		{"compute.admin", name("projects/nimbus-local/zones/us-central1-a/instances/dev-"), "GET", compute + "/zones/us-central1-a/instances/prod-1", "", false},
		{"compute.admin", name("projects/nimbus-local/zones/us-central1-a/instances/dev-"), "POST", compute + "/zones/us-central1-a/instances", `{"name":"dev-9"}`, true},
		{"compute.admin", name("projects/nimbus-local/zones/us-central1-a/instances/dev-"), "POST", compute + "/zones/us-central1-a/instances", `{"name":"prod-9"}`, false},
		{"compute.admin", name("projects/nimbus-local/zones/us-central1-a/instances/dev-"), "POST", compute + "/zones/us-central1-a/instances", `{}`, false},
		{"compute.admin", name("projects/nimbus-local/global/firewalls/a"), "GET", compute + "/global/firewalls/a1", "", true},
		{"compute.admin", is("cloudresourcemanager.googleapis.com/Project"), "GET", compute + "/global/firewalls", "", true},
		{"compute.admin", is("compute.googleapis.com/Network"), "GET", compute + "/global/networks/n", "", true},
		// A network has no resource.name, so a condition on it settles
		// nothing, and one that first says what it is about does.
		{"compute.admin", name("projects/"), "GET", compute + "/global/networks/n", "", false},
		{"compute.admin", `!resource.name.startsWith("x")`, "GET", compute + "/global/networks/n", "", false},
		{"compute.admin", `resource.type != "compute.googleapis.com/Instance" || resource.name.endsWith("dev")`, "GET", compute + "/global/networks/n", "", true},

		{"container.admin", `resource.name == "projects/nimbus-local/zones/us-central1-a/clusters/c"`, "GET", "/v1/projects/nimbus-local/locations/us-central1-a/clusters/c", "", true},
		{"container.admin", `resource.name == "projects/nimbus-local/locations/us-central1/clusters/c"`, "GET", "/v1/projects/nimbus-local/locations/us-central1/clusters/c", "", true},
		{"container.admin", `resource.name.endsWith("/clusters/c")`, "GET", "/v1/projects/nimbus-local/locations/us-central1/clusters/c/nodePools/p", "", true},
		{"container.admin", `resource.name.endsWith("/clusters/c")`, "POST", "/v1/projects/nimbus-local/locations/us-central1/clusters", `{"cluster":{"name":"d"}}`, false},

		// Pub/Sub and Cloud Run have none of these attributes, and time.
		{"pubsub.admin", `resource.type != "x"`, "GET", "/v1/projects/nimbus-local/topics/t", "", false},
		{"pubsub.admin", `request.time.getFullYear() > 2020`, "GET", "/v1/projects/nimbus-local/topics/t", "", true},
	} {
		s := newEnforcingServer(t, "")
		bucket(t, s, uniform)
		setProject(t, s, conditional("roles/"+c.role, c.expr))
		code, raw := gcpAs(t, s, appMember, c.method, c.path, c.body)
		if (code != 403) != c.allowed {
			t.Errorf("%s %s %s under %s: %d %s", c.method, c.path, c.body, c.expr, code, raw)
		}
	}
}

// The body a condition was decided on is still there for the handler.
func TestADecidedRequestKeepsItsBody(t *testing.T) {
	s := newEnforcingServer(t, "")
	setProject(t, s, conditional("roles/compute.admin", `resource.name.endsWith("/firewalls/dev")`), conditional("roles/compute.networkAdmin", ""))
	must(t, s, "POST", "/compute/v1/projects/nimbus-local/global/networks", `{"name":"n","autoCreateSubnetworks":false}`)
	if code, raw := gcpAs(t, s, appMember, "POST", "/compute/v1/projects/nimbus-local/global/firewalls", `{"name":"dev","network":"global/networks/n","allowed":[{"IPProtocol":"tcp"}]}`); code != 200 {
		t.Fatalf("creating: %d %s", code, raw)
	}
	if fw := must(t, s, "GET", "/compute/v1/projects/nimbus-local/global/firewalls/dev", ""); !strings.HasSuffix(str(fw["network"]), "/networks/n") {
		t.Errorf("the firewall is %v", fw)
	}
}

// An administrator who may hand out some roles and not others.
func TestALimitOnGrantingRoles(t *testing.T) {
	const limit = `api.getAttribute("iam.googleapis.com/modifiedGrantsByRole", []).hasOnly(["roles/storage.objectViewer"])`
	admin := conditional("roles/resourcemanager.projectIamAdmin", limit)
	user := func(role string) string { return `{"role":"` + role + `","members":["user:a@example.com"]}` }
	s := newEnforcingServer(t, "")
	setProject(t, s, admin, user("roles/pubsub.viewer"))
	set := func(bindings ...string) int {
		code, _ := gcpAs(t, s, appMember, "POST", "/v1/projects/nimbus-local:setIamPolicy", `{"policy":{"version":3,"bindings":[`+strings.Join(bindings, ",")+`]}}`)
		return code
	}
	if code, raw := gcpAs(t, s, appMember, "POST", "/v1/projects/nimbus-local:getIamPolicy", ""); code != 200 {
		t.Errorf("reading the policy is not granting: %d %s", code, raw)
	}
	if code := set(admin, user("roles/pubsub.viewer"), user("roles/storage.objectViewer")); code != 200 {
		t.Errorf("the role allowed: %d", code)
	}
	if code := set(admin, user("roles/pubsub.viewer"), user("roles/storage.admin")); code != 403 {
		t.Errorf("another role: %d", code)
	}
	if code := set(admin, user("roles/storage.objectViewer")); code != 403 {
		t.Errorf("revoking another role: %d", code)
	}
	if code := set(conditional("roles/resourcemanager.projectIamAdmin", ""), user("roles/pubsub.viewer"), user("roles/storage.objectViewer")); code != 403 {
		t.Errorf("taking the limit off: %d", code)
	}
	if code := set(admin, user("roles/pubsub.viewer")); code != 200 {
		t.Errorf("revoking the role allowed: %d", code)
	}

	// Pub/Sub does not recognise the attribute, and the request fails;
	// Cloud Storage does.
	bucket(t, s, uniform)
	must(t, s, "PUT", "/storage/v1/b/b/iam", `{}`)
	must(t, s, "POST", "/storage/v1/b", `{"name":"a"}`)
	must(t, s, "PUT", "/storage/v1/b/a/iam", `{"bindings":[`+user("roles/storage.admin")+`]}`)
	must(t, s, "PUT", "/v1/projects/nimbus-local/topics/t", `{}`)
	setProject(t, s, conditional("roles/pubsub.admin", limit), conditional("roles/storage.admin", limit))
	if code, raw := gcpAs(t, s, appMember, "POST", "/v1/projects/nimbus-local/topics/t:setIamPolicy", `{"policy":{"bindings":[`+user("roles/storage.objectViewer")+`]}}`); code != 403 || !strings.Contains(raw, "does not recognise") {
		t.Errorf("on a topic: %d %s", code, raw)
	}
	for role, want := range map[string]int{"roles/storage.objectViewer": 200, "roles/storage.objectAdmin": 403} {
		if code, raw := gcpAs(t, s, appMember, "PUT", "/storage/v1/b/b/iam", `{"bindings":[`+user(role)+`]}`); code != want {
			t.Errorf("%s on a bucket: %d %s", role, code, raw)
		}
	}
}

func TestAConditionThatCannotBeSet(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	must(t, s, "POST", "/storage/v1/b", `{"name":"uniform",`+uniform+`}`)
	must(t, s, "PUT", "/v1/projects/nimbus-local/topics/t", `{}`)
	const role, always = "roles/storage.admin", "true"
	project := func(version, binding string) (int, string) {
		return gcpAs(t, s, "", "POST", "/v1/projects/nimbus-local:setIamPolicy", `{"policy":{`+version+`"bindings":[`+binding+`]}}`)
	}
	public := strings.Replace(conditional(role, always), appMember, "allUsers", 1)
	for _, c := range []struct{ version, binding, says string }{
		{`"version":3,`, conditional(role, `resource.name.matches("x")`), "matches"},
		{`"version":3,`, conditional(role, `resource.matchTag("a", "b")`), "does not evaluate"},
		{`"version":3,`, conditional(role, `resource.name`), "invalid expression"},
		{`"version":3,`, conditional("roles/owner", always), "basic role"},
		{`"version":3,`, conditional("roles/editor", always), "basic role"},
		{`"version":3,`, conditional("roles/viewer", always), "basic role"},
		{`"version":1,`, conditional(role, always), "version"},
		{``, conditional(role, always), "version"},
	} {
		if code, raw := project(c.version, c.binding); code != 400 || !strings.Contains(raw, c.says) {
			t.Errorf("%s%s: %d %s, want it to say %s", c.version, c.binding, code, raw, c.says)
		}
	}
	for _, c := range []struct {
		method, path, binding string
		want                  int
	}{
		{"PUT", "/storage/v1/b/uniform/iam", conditional(role, always), 200},
		{"PUT", "/storage/v1/b/uniform/iam", public, 400},
		{"PUT", "/storage/v1/b/b/iam", conditional(role, always), 400},
		{"POST", "/v1/projects/nimbus-local/topics/t:setIamPolicy", conditional("roles/pubsub.admin", always), 400},
	} {
		body := `{"version":3,"bindings":[` + c.binding + `]}`
		if c.method == "POST" {
			body = `{"policy":` + body + `}`
		}
		if code, raw := gcpAs(t, s, "", c.method, c.path, body); code != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.path, c.binding, code, raw, c.want)
		}
	}
}

// A caller that does not say it knows about conditions is shown that there is
// one, and cannot write over it by accident.
func TestAPolicyVersion(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, uniform)
	const role = "roles/storage.admin"
	setProject(t, s, conditional(role, "true"), conditional("roles/pubsub.admin", ""))
	must(t, s, "PUT", "/storage/v1/b/b/iam", `{"version":3,"bindings":[`+conditional(role, "true")+`]}`)
	first := func(doc map[string]any) (string, bool, any) {
		b := mapOf(doc["bindings"].([]any)[0])
		return str(b["role"]), b["condition"] != nil, doc["version"]
	}
	const get = "/v1/projects/nimbus-local:getIamPolicy"
	for _, c := range []struct {
		method, path, body string
		whole              bool
	}{
		{"POST", get, `{"options":{"requestedPolicyVersion":3}}`, true},
		{"POST", get, `{"options":{"requestedPolicyVersion":1}}`, false},
		{"POST", get, ``, false},
		{"GET", "/storage/v1/b/b/iam?optionsRequestedPolicyVersion=3", ``, true},
		{"GET", "/storage/v1/b/b/iam", ``, false},
	} {
		doc := must(t, s, c.method, c.path, c.body)
		name, shown, version := first(doc)
		if c.whole && (name != role || !shown || version != 3.0) || !c.whole && (!strings.HasPrefix(name, role+"_withcond_") || shown || version != 1.0) {
			t.Errorf("%s %s: %v", c.path, c.body, doc)
		}
	}
	old := must(t, s, "POST", get, "")
	if b := mapOf(old["bindings"].([]any)[1]); b["role"] != "roles/pubsub.admin" {
		t.Errorf("the binding without one reads %v", b)
	}
	// Written back with its etag it would drop the condition.
	send := func(policy map[string]any) int {
		body, _ := json.Marshal(map[string]any{"policy": policy})
		code, _ := gcpAs(t, s, "", "POST", "/v1/projects/nimbus-local:setIamPolicy", string(body))
		return code
	}
	plain := map[string]any{"etag": old["etag"], "bindings": []any{map[string]any{"role": role, "members": []string{appMember}}}}
	if code := send(plain); code != 400 {
		t.Errorf("version 1 over conditions, with the etag: %d", code)
	}
	plain["version"] = 3
	if code := send(plain); code != 200 {
		t.Errorf("version 3 taking them off: %d", code)
	}
	if doc := must(t, s, "POST", get, `{"options":{"requestedPolicyVersion":3}}`); doc["version"] != 1.0 {
		t.Errorf("a policy without conditions says version %v", doc["version"])
	}
	setProject(t, s, conditional(role, "true"))
	delete(plain, "etag")
	delete(plain, "version")
	if code := send(plain); code != 200 {
		t.Errorf("version 1 with no etag writes over them: %d", code)
	}
}

// An older Nimbus stored what this one refuses to take.
func TestAStoredConditionNobodyCanReadGrantsNothing(t *testing.T) {
	for _, expr := range []string{"", "nonsense(", `resource.matchTag("a", "b") || true`} {
		rule := compileBinding("b", "roles/storage.admin", "", map[string]any{"expression": expr})
		ok, err := rule.Applies(request("storage.objects.get", "b/o"))
		if _, unsure := err.(authz.Unsure); ok || !unsure {
			t.Errorf("%q: %v %v", expr, ok, err)
		}
	}
}

// `nimbus can` and the inspector answer what the requests do.
func TestTheExplainerSeesConditions(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, uniform)
	put(t, s, "logs%2Fa", "x")
	setProject(t, s, conditional("roles/storage.objectViewer", `resource.name.startsWith("projects/_/buckets/b/objects/logs/")`),
		conditional("roles/compute.viewer", `resource.name.endsWith("/instances/dev")`))
	for _, c := range []struct {
		action, resource string
		want             bool
	}{
		{"storage.objects.get", "b/logs/a", true}, {"storage.objects.get", "b/other", false}, {"storage.objects.list", "b", false},
		{"storage.objects.get", base + "/storage/v1/b/b/o/logs/a", true}, {"storage.objects.get", base + "/storage/v1/b/b/o/z", false},
		{"compute.instances.get", base + "/compute/v1/projects/nimbus-local/zones/z/instances/dev", true},
		{"compute.instances.get", base + "/compute/v1/projects/nimbus-local/zones/z/instances/prod", false},
	} {
		if got := s.ExplainOne(appMember, c.action, c.resource); got.Allowed != c.want {
			t.Errorf("%s on %s: %v %s", c.action, c.resource, got.Allowed, got.Reason)
		}
	}
	setProject(t, s, conditional("roles/storage.admin", `resource.type == "storage.googleapis.com/Bucket"`))
	allowed := map[string]bool{}
	for _, check := range s.ExplainAccess(appMember, s.bucketLink("b"), TypeBucket).Checks {
		allowed[check.Action] = check.Allowed
	}
	if !allowed["storage.buckets.get"] || allowed["storage.buckets.create"] || !allowed["storage.objects.list"] || allowed["storage.objects.get"] {
		t.Errorf("the inspector shows %v", allowed)
	}
}

func TestAServicesURLConditions(t *testing.T) {
	s := newEnforcingServer(t, "")
	res := &core.Resource{ID: "svc", Cloud: "gcp", Type: TypeRunService, Name: "svc", Body: json.RawMessage(`{}`)}
	ask := func(host, path string) bool {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+appMember)
		denial, _ := s.mayInvoke(r, res, "/run/svc")
		return denial == nil
	}
	setProject(t, s, conditional("roles/run.invoker", `request.path.startsWith("/admin") && request.host == "localhost"`))
	for i, c := range []struct {
		host, path string
		want       bool
	}{{"localhost:4703", "/run/svc/admin/x", true}, {"localhost:4703", "/run/svc/other", false}, {"elsewhere:4703", "/run/svc/admin", false}} {
		if got := ask(c.host, c.path); got != c.want {
			t.Errorf("%d: %v", i, got)
		}
	}
	setProject(t, s, conditional("roles/run.invoker", `request.path == "/"`))
	if !ask("localhost:4703", "/run/svc") {
		t.Error("the service's own address is /")
	}
}

// Inside a cluster the resource is the cluster.
func TestAConditionInsideACluster(t *testing.T) {
	s := newEnforcingServer(t, "")
	for location, scope := range map[string]string{"us-central1-a": "zones", "us-central1": "locations"} {
		setProject(t, s, conditional("roles/container.developer", fmt.Sprintf(`resource.name == "projects/nimbus-local/%s/%s/clusters/dev"`, scope, location)))
		req := &gkeSAR{}
		req.Spec.UID = appMember
		req.Spec.ResourceAttributes = &gkeSARResource{Verb: "list", Resource: "pods", Namespace: "default"}
		if got := s.decideGKE(req, location, "dev"); !got.Allowed {
			t.Errorf("%s: %s", location, got.Reason)
		}
		if got := s.decideGKE(req, location, "prod"); got.Allowed {
			t.Errorf("%s: another cluster was allowed", location)
		}
	}
}

// The name an upload gives in its metadata is the name a condition is asked
// about, and a session's address is all that its later requests need.
func TestAnUploadIsDecidedOnItsName(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, uniform)
	setProject(t, s, conditional("roles/storage.objectCreator", `resource.name.startsWith("projects/_/buckets/b/objects/logs/")`))
	send := func(member, method, path, contentType, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", contentType)
		if member != "" {
			r.Header.Set("Authorization", "Bearer "+member)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		return rec
	}
	const o = "/upload/storage/v1/b/b/o?uploadType="
	for name, want := range map[string]int{"logs/a": 200, "other": 403} {
		meta := `{"name":"` + name + `"}`
		body := "--x\r\nContent-Type: application/json\r\n\r\n" + meta + "\r\n--x\r\n\r\nhello\r\n--x--\r\n"
		if rec := send(appMember, "POST", o+"multipart", "multipart/related; boundary=x", body); rec.Code != want {
			t.Errorf("multipart %s: %d %s", name, rec.Code, rec.Body)
		}
		if rec := send(appMember, "POST", o+"resumable", "application/json", `{"name":"`+name+`2"}`); rec.Code != want {
			t.Errorf("resumable %s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if got := content(t, s, "logs%2Fa"); got != "hello" {
		t.Errorf("the object is %q", got)
	}
	nobody := "serviceAccount:nobody@nimbus-local.iam.gserviceaccount.com"
	begin := func(name string) string {
		return strings.TrimPrefix(send(appMember, "POST", o+"resumable", "application/json", `{"name":"`+name+`"}`).Header().Get("Location"), "http://example.com")
	}
	if rec := send(nobody, "PUT", begin("logs/b"), "", "bytes"); rec.Code != 200 {
		t.Errorf("continuing with the session alone: %d %s", rec.Code, rec.Body)
	}
	// Who began it may create and not replace, whoever sends the bytes.
	at := begin("logs/c")
	put(t, s, "logs%2Fc", "somebody else's")
	if rec := send("", "PUT", at, "", "mine"); rec.Code != 403 || content(t, s, "logs%2Fc") != "somebody else's" {
		t.Errorf("replacing: %d %s", rec.Code, rec.Body)
	}
	if rec := send(nobody, "POST", o+"media&name=logs/z&upload_id=1", "", "x"); rec.Code != 403 {
		t.Errorf("a new upload with an upload_id on it: %d", rec.Code)
	}
}
