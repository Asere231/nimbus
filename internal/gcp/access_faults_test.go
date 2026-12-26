package gcp

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// A policy hangs where it was set, says what it can say, and is told apart
// from the one before it.

const proj = "/v1/projects/nimbus-local"

func saPath(id string) string {
	return proj + "/serviceAccounts/" + id + "@nimbus-local.iam.gserviceaccount.com"
}

func makeSA(t *testing.T, s *Server, id string) string {
	t.Helper()
	if code, body := gcpAs(t, s, "", "POST", proj+"/serviceAccounts", `{"accountId":"`+id+`"}`); code != 200 {
		t.Fatalf("creating %s: %d %s", id, code, body)
	}
	return id + "@nimbus-local.iam.gserviceaccount.com"
}

// A role on one service account used to replace the policy of the project,
// and so gave the role on everything.
func TestAServiceAccountsPolicyIsItsOwn(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeSA(t, s, "one")
	makeSA(t, s, "two")
	setBinding(t, s, "roles/viewer", "user:a@example.com")
	grant := `{"policy":{"bindings":[{"role":"roles/iam.serviceAccountKeyAdmin","members":["` + appMember + `"]}]}}`
	if code, body := gcpAs(t, s, "", "POST", saPath("one")+":setIamPolicy", grant); code != 200 {
		t.Fatalf("setting the policy: %d %s", code, body)
	}
	if _, body := gcpAs(t, s, "", "POST", proj+":getIamPolicy", `{}`); !strings.Contains(body, "a@example.com") || strings.Contains(body, "KeyAdmin") {
		t.Errorf("the project's policy is now %s", body)
	}
	if _, body := gcpAs(t, s, "", "POST", saPath("one")+":getIamPolicy", `{}`); !strings.Contains(body, "KeyAdmin") {
		t.Errorf("the account's policy reads %s", body)
	}
	if code, body := gcpAs(t, s, appMember, "GET", saPath("one"), ""); code != 200 {
		t.Errorf("the grant does not work on its own account: %d %s", code, body)
	}
	if code, _ := gcpAs(t, s, appMember, "GET", saPath("two"), ""); code != 403 {
		t.Errorf("the grant on one reaches two: %d", code)
	}
	if code, body := gcpAs(t, s, "", "POST", saPath("gone")+":setIamPolicy", grant); code != 404 {
		t.Errorf("a policy on an account that is not there: %d %s", code, body)
	}
	if _, body := gcpAs(t, s, "", "GET", proj+"/serviceAccounts", ""); strings.Contains(body, "nimbus-iam") || strings.Contains(body, "nimbusKeys") {
		t.Errorf("the listing shows what is kept beside the account: %s", body)
	}
}

func TestChangingAnAccountKeepsItsKeysAndPolicy(t *testing.T) {
	s := newTestServer(t)
	kf := makeKey(t, s, "keeper")
	gcpAs(t, s, "", "POST", saPath("keeper")+":setIamPolicy", `{"policy":{"bindings":[{"role":"roles/viewer","members":["user:a@x.com"]}]}}`)
	for _, step := range []struct{ method, path, body string }{
		{"PATCH", saPath("keeper"), `{"serviceAccount":{"displayName":"new"},"updateMask":"displayName"}`},
		{"POST", saPath("keeper") + ":disable", `{}`},
		{"POST", saPath("keeper") + ":enable", `{}`},
	} {
		if code, body := gcpAs(t, s, "", step.method, step.path, step.body); code != 200 {
			t.Fatalf("%s %s: %d %s", step.method, step.path, code, body)
		}
		if _, body := gcpAs(t, s, "", "GET", saPath("keeper")+"/keys", ""); !strings.Contains(body, kf.PrivateKeyID) {
			t.Errorf("after %s %s the key is gone: %s", step.method, step.path, body)
		}
		if _, body := gcpAs(t, s, "", "POST", saPath("keeper")+":getIamPolicy", `{}`); !strings.Contains(body, "a@x.com") {
			t.Errorf("after %s %s the policy is gone: %s", step.method, step.path, body)
		}
	}
	if _, body := gcpAs(t, s, "", "GET", saPath("keeper"), ""); !strings.Contains(body, `"displayName":"new"`) {
		t.Errorf("the name was not changed: %s", body)
	}
}

// Disabling an account stops the tokens it already has as well as new ones.
func TestADisabledAccountCanDoNothing(t *testing.T) {
	s := newEnforcingServer(t, "")
	kf := makeKey(t, s, "off")
	setBinding(t, s, "roles/storage.admin", "serviceAccount:"+kf.ClientEmail)
	_, reply := accessTokenFor(t, s, kf, base+"/token")
	token, _ := reply["access_token"].(string)
	if code, body := gcpAs(t, s, token, "GET", "/storage/v1/b", ""); code != 200 {
		t.Fatalf("before: %d %s", code, body)
	}
	gcpAs(t, s, "", "POST", saPath("off")+":disable", `{}`)
	if code, body := gcpAs(t, s, token, "GET", "/storage/v1/b", ""); code != 403 || !strings.Contains(body, "disabled") {
		t.Errorf("its old token: %d %s", code, body)
	}
	if code, reply := accessTokenFor(t, s, kf, base+"/token"); code != 400 || !strings.Contains(reply["error_description"].(string), "disabled") {
		t.Errorf("a new token: %d %v", code, reply)
	}
	gcpAs(t, s, "", "POST", saPath("off")+":enable", `{}`)
	if code, _ := accessTokenFor(t, s, kf, base+"/token"); code != 200 {
		t.Errorf("enabled again: %d", code)
	}
}

func TestPublicAccessPreventionStopsAPublicBinding(t *testing.T) {
	s := newEnforcingServer(t, "")
	const pap = `"iamConfiguration":{"publicAccessPrevention":"enforced"}`
	gcpAs(t, s, "", "POST", "/storage/v1/b", `{"name":"shut",`+pap+`}`)
	for _, who := range []string{"allUsers", "allAuthenticatedUsers"} {
		body := `{"bindings":[{"role":"roles/storage.objectViewer","members":["` + who + `"]}]}`
		if code, reply := gcpAs(t, s, "", "PUT", "/storage/v1/b/shut/iam", body); code != 412 {
			t.Errorf("%s on an enforced bucket: %d %s", who, code, reply)
		}
	}
	// Enforced after the binding was made: the binding stays and grants nothing.
	gcpAs(t, s, "", "POST", "/storage/v1/b", `{"name":"open"}`)
	gcpAs(t, s, "", "POST", "/upload/storage/v1/b/open/o?uploadType=media&name=a", "x")
	if code, reply := gcpAs(t, s, "", "PUT", "/storage/v1/b/open/iam", `{"bindings":[{"role":"roles/storage.objectViewer","members":["allUsers"]}]}`); code != 200 {
		t.Fatalf("a public binding on an ordinary bucket: %d %s", code, reply)
	}
	if code, _ := gcpAs(t, s, appMember, "GET", "/storage/v1/b/open/o/a?alt=media", ""); code != 200 {
		t.Errorf("allUsers did not grant: %d", code)
	}
	gcpAs(t, s, "", "PATCH", "/storage/v1/b/open", `{`+pap+`}`)
	if code, _ := gcpAs(t, s, appMember, "GET", "/storage/v1/b/open/o/a?alt=media", ""); code != 403 {
		t.Errorf("allUsers still grants once prevention is enforced: %d", code)
	}
}

func TestAPolicyThatCannotBeRightIsRefused(t *testing.T) {
	s := newTestServer(t)
	for name, c := range map[string]struct{ binding, says string }{
		"no service in the role":  {`{"role":"roles/nope","members":["user:a@x.com"]}`, "roles/nope"},
		"not a role":              {`{"role":"viewer","members":["user:a@x.com"]}`, "roles/{service}"},
		"no role":                 {`{"members":["user:a@x.com"]}`, "names a role"},
		"custom role":             {`{"role":"projects/nimbus-local/roles/mine","members":["user:a@x.com"]}`, "custom role"},
		"no type":                 {`{"role":"roles/viewer","members":["banana"]}`, "banana"},
		"unknown type":            {`{"role":"roles/viewer","members":["robot:a@x.com"]}`, "robot is not a type"},
		"no address":              {`{"role":"roles/viewer","members":["user:bob"]}`, "email"},
		"public on the project":   {`{"role":"roles/viewer","members":["allUsers"]}`, "project's policy"},
		"no name":                 {`{"role":"roles/viewer","members":["user:"]}`, "{type}:{identifier}"},
		"not an object":           {`"roles/viewer"`, "not an object"},
		"condition says nothing":  {`{"role":"roles/viewer","members":["user:a@x.com"],"condition":{"title":"t"}}`, "expression"},
		"condition with no title": {`{"role":"roles/viewer","members":["user:a@x.com"],"condition":{"expression":"true"}}`, "title"},
	} {
		code, body := gcpAs(t, s, "", "POST", proj+":setIamPolicy", `{"policy":{"bindings":[`+c.binding+`]}}`)
		if code != 400 || !strings.Contains(body, c.says) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, body := gcpAs(t, s, "", "POST", proj+":setIamPolicy", `{"policy":{"bindings":"all of them"}}`); code != 400 {
		t.Errorf("bindings that are not a list: %d %s", code, body)
	}
	for _, good := range []string{"serviceAccount:nimbus-local.svc.id.goog[ns/ksa]", "group:g@x.com", "domain:x.com",
		"principalSet://iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/p/*", "projectViewer:nimbus-local", "deleted:user:a@x.com?uid=1"} {
		if code, body := gcpAs(t, s, "", "POST", proj+":setIamPolicy", `{"policy":{"bindings":[{"role":"roles/cloudsql.client","members":["`+good+`"]}]}}`); code != 200 {
			t.Errorf("%s: %d %s", good, code, body)
		}
	}
}

func TestAStalePolicyEtagIsRefused(t *testing.T) {
	s := newTestServer(t)
	gcpAs(t, s, "", "POST", "/storage/v1/b", `{"name":"b"}`)
	for _, c := range []struct {
		method, set, get, wrap string
		status                 int
	}{
		{"PUT", "/storage/v1/b/b/iam", "/storage/v1/b/b/iam", "%s", 412},
		{"POST", proj + ":setIamPolicy", proj + ":getIamPolicy", `{"policy":%s}`, 409},
	} {
		read := func() string {
			method := "POST"
			if c.status == 412 {
				method = "GET"
			}
			_, doc := call(t, s, method, c.get, `{}`)
			etag, _ := doc["etag"].(string)
			return etag
		}
		policy := func(who, etag string) string {
			return strings.Replace(c.wrap, "%s", `{"etag":"`+etag+`","bindings":[{"role":"roles/viewer","members":["user:`+who+`@x.com"]}]}`, 1)
		}
		first := read()
		if code, body := gcpAs(t, s, "", c.method, c.set, policy("a", first)); code != 200 {
			t.Fatalf("%s with the current etag: %d %s", c.set, code, body)
		}
		if code, body := gcpAs(t, s, "", c.method, c.set, policy("b", first)); code != c.status {
			t.Errorf("%s with an old etag: %d %s", c.set, code, body)
		}
		if read() == first || read() != read() {
			t.Errorf("%s: the etag does not follow the policy", c.set)
		}
		if code, _ := gcpAs(t, s, "", c.method, c.set, policy("b", "")); code != 200 {
			t.Errorf("%s with no etag: %d", c.set, code)
		}
	}
}

// An empty policy is written as {}, [] or not at all, and reads the same.
func TestAnEmptyPolicyReadsTheSame(t *testing.T) {
	s := newTestServer(t)
	_, first := call(t, s, "POST", proj+":getIamPolicy", `{}`)
	if first["bindings"] == nil || first["version"] == nil {
		t.Errorf("a project's empty policy reads %v", first)
	}
	gcpAs(t, s, "", "PUT", proj+"/topics/t", `{}`)
	_, topic := call(t, s, "POST", proj+"/topics/t:getIamPolicy", `{}`)
	if _, doc := call(t, s, "POST", proj+"/topics/t:setIamPolicy", `{"policy":{"bindings":[]}}`); doc["etag"] != topic["etag"] {
		t.Errorf("no bindings changed the topic's etag: %v, was %v", doc["etag"], topic["etag"])
	}
	for _, policy := range []string{`{}`, `{"bindings":[]}`, `null`} {
		if code, body := gcpAs(t, s, "", "POST", proj+":setIamPolicy", `{"policy":`+policy+`}`); code != 200 {
			t.Fatalf("%s: %d %s", policy, code, body)
		}
		if _, doc := call(t, s, "POST", proj+":getIamPolicy", `{}`); doc["etag"] != first["etag"] {
			t.Errorf("%s changed the etag: %v, was %v", policy, doc["etag"], first["etag"])
		}
	}
}

// Where there is nothing, there is no policy to write; where there is a
// function, its own policy is kept apart from the one on its URL.
func TestPoliciesOnWhatIsThereAndIsNot(t *testing.T) {
	s := newTestServer(t)
	const at = "/v2/projects/nimbus-local/locations/us-central1/"
	s.store.Put(&core.Resource{Cloud: "gcp", ID: s.functionName("us-central1", "fn"), Type: TypeFunction, Name: "fn", Location: "us-central1", Body: []byte(`{}`)})
	policy := func(role string) string {
		return `{"policy":{"bindings":[{"role":"` + role + `","members":["user:a@x.com"]}]}}`
	}
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/storage/v1/b/none/iam", `{}`}, {"POST", at + "services/none:setIamPolicy", policy("roles/run.invoker")},
	} {
		if code, body := gcpAs(t, s, "", c.method, c.path, c.body); code != 404 {
			t.Errorf("%s: %d %s", c.path, code, body)
		}
	}
	must(t, s, "POST", at+"functions/fn:setIamPolicy", policy("roles/cloudfunctions.viewer"))
	must(t, s, "POST", at+"services/fn:setIamPolicy", policy("roles/run.invoker"))
	for path, want := range map[string]string{"functions/fn": "cloudfunctions.viewer", "services/fn": "run.invoker"} {
		if _, body := gcpAs(t, s, "", "GET", at+path+":getIamPolicy", ""); !strings.Contains(body, want) || strings.Count(body, "role\"") != 1 {
			t.Errorf("%s: %s", path, body)
		}
	}
	if _, body := gcpAs(t, s, "", "GET", at+"functions/fn", ""); strings.Contains(body, "x-nimbus") {
		t.Errorf("the function shows its policies: %s", body)
	}
}

// A client may not write Nimbus's own fields through an ordinary change.
func TestAPolicyCannotBeWrittenThroughAPatch(t *testing.T) {
	s := newEnforcingServer(t, "")
	sneak := `"x-nimbus-iam":{"bindings":[{"role":"roles/storage.admin","members":["` + appMember + `"]}]}`
	gcpAs(t, s, "", "POST", "/storage/v1/b", `{"name":"b",`+sneak+`}`)
	gcpAs(t, s, "", "PATCH", "/storage/v1/b/b", `{`+sneak+`}`)
	if code, _ := gcpAs(t, s, appMember, "GET", "/storage/v1/b/b", ""); code != 403 {
		t.Errorf("a policy written through the bucket decides: %d", code)
	}
}

// A topic and a subscription may share a name; a role on one is not one on
// the other.
func TestABindingStaysWithItsKindOfResource(t *testing.T) {
	s := newEnforcingServer(t, "")
	gcpAs(t, s, "", "PUT", proj+"/topics/same", `{}`)
	gcpAs(t, s, "", "PUT", proj+"/subscriptions/same", `{"topic":"projects/nimbus-local/topics/same"}`)
	setResourcePolicy(t, s, proj+"/topics/same:setIamPolicy", "roles/pubsub.admin", appMember)
	if code, _ := gcpAs(t, s, appMember, "GET", proj+"/topics/same", ""); code != 200 {
		t.Errorf("the topic: %d", code)
	}
	if code, _ := gcpAs(t, s, appMember, "GET", proj+"/subscriptions/same", ""); code != 403 {
		t.Errorf("the subscription of the same name: %d", code)
	}
}

func TestTheConvenienceMembers(t *testing.T) {
	s := newEnforcingServer(t, "")
	setBinding(t, s, "roles/viewer", "user:v@corp.com")
	for m, want := range map[string]map[string]bool{
		"projectViewer:nimbus-local": {"user:v@corp.com": true, "user:w@corp.com": false, "": false},
		"projectEditor:nimbus-local": {"user:v@corp.com": false},
		"projectViewer:other":        {"user:v@corp.com": false},
		"domain:corp.com":            {"user:w@corp.com": true, "user:w@notcorp.com": false, "serviceAccount:x@corp.com": false},
		"allUsers":                   {"": true, "user:x@y.z": true},
		"allAuthenticatedUsers":      {"": false, "user:x@y.z": true},
	} {
		for who, yes := range want {
			if s.memberMatches(m, who) != yes {
				t.Errorf("%s covers %q: %v", m, who, !yes)
			}
		}
	}
}

// --- URLs -------------------------------------------------------------------

func TestASignedURLNeedsItsAccountToMayRead(t *testing.T) {
	s := newEnforcingServerWithKey(t)
	kf := makeKey(t, s, "signer")
	gcpAs(t, s, "", "POST", "/storage/v1/b", `{"name":"b"}`)
	gcpAs(t, s, "", "POST", "/upload/storage/v1/b/b/o?uploadType=media&name=a.txt", "secret")
	get := func() *httptest.ResponseRecorder {
		return getSigned(t, s, "b", "a.txt", signGOOG4(t, kf, "b", "a.txt", "GET", time.Now(), 60, nil))
	}
	if rec := get(); rec.Code != 403 || !strings.Contains(rec.Body.String(), "storage.objects.get") {
		t.Errorf("signed by an account that may not read: %d %s", rec.Code, rec.Body)
	}
	setBinding(t, s, "roles/storage.objectViewer", "serviceAccount:"+kf.ClientEmail)
	if rec := get(); rec.Code != 200 || rec.Body.String() != "secret" {
		t.Errorf("signed by one that may: %d %s", rec.Code, rec.Body)
	}
	gcpAs(t, s, "", "POST", saPath("signer")+":disable", `{}`)
	if rec := get(); rec.Code != 403 || !strings.Contains(rec.Body.String(), "disabled") {
		t.Errorf("signed by a disabled one: %d %s", rec.Code, rec.Body)
	}
	s.cfg.EnforceIAM = false
	if rec := get(); rec.Code != 403 {
		t.Errorf("signed by a disabled one, without --enforce-iam: %d", rec.Code)
	}
}

func TestAPrivateServicesURLAsksWhoCalls(t *testing.T) {
	s := newEnforcingServerWithKey(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("served")) }))
	defer backend.Close()
	port := portOf(t, backend.URL)
	const svcPath = "/v2/projects/nimbus-local/locations/us-central1/services/web"
	put := func(id, kind, name, body string) {
		s.store.Put(&core.Resource{Cloud: "gcp", ID: id, Type: kind, Name: name, Location: "us-central1", ParentID: s.projectSelfLink(), Body: []byte(body)})
	}
	put(s.serviceName("us-central1", "web"), TypeRunService, "web", `{"name":"`+s.serviceName("us-central1", "web")+`","customAudiences":["my-api"],"trafficStatuses":[{"revision":"web-1","percent":100}]}`)
	put(s.revisionName("us-central1", "web", "web-1"), TypeRunRevision, "web-1", `{"containers":[{"image":"x"}]}`)
	s.services.Put(&run.Service{ResourceID: s.revisionName("us-central1", "web", "web-1"), Name: "web", Port: port})
	put(s.functionName("us-central1", "fn"), TypeFunction, "fn", `{"name":"projects/nimbus-local/locations/us-central1/functions/fn"}`)
	s.functions.Put(&run.Service{ResourceID: s.functionName("us-central1", "fn"), Name: "fn", Port: port})

	email := makeSA(t, s, "caller")
	token := func(aud string) string { return s.mintIDToken(email, aud) }
	for name, path := range map[string]string{"web": RunProxyPrefix + "web", "fn": FunctionProxyPrefix + "fn"} {
		policy := "/v1/projects/nimbus-local/locations/us-central1/services/" + name // gcloud's spelling
		set := func(member string) {
			if code, body := gcpAs(t, s, "", "POST", policy+":setIamPolicy", `{"policy":{"bindings":[{"role":"roles/run.invoker","members":["`+member+`"]}]}}`); code != 200 {
				t.Fatalf("%s: setting the policy: %d %s", name, code, body)
			}
		}
		if code, body := gcpAs(t, s, "", "GET", path+"/", ""); code != 403 {
			t.Errorf("%s: nobody, on a private service: %d %s", name, code, body)
		}
		if code, _ := gcpAs(t, s, token(base+path), "GET", path+"/", ""); code != 403 {
			t.Errorf("%s: a caller with no role: %d", name, code)
		}
		set("serviceAccount:" + email)
		if code, body := gcpAs(t, s, token(base+path), "GET", path+"/", ""); code != 200 || body != "served" {
			t.Errorf("%s: an invoker: %d %s", name, code, body)
		}
		for what, bad := range map[string]string{
			"for another service":  token(base + path + "2"),
			"for another host":     token("https://evil.example" + path),
			"altered":              token(base+path) + "A",
			"an access token":      s.mintAccessToken(email, "https://www.googleapis.com/auth/cloud-platform"),
			"the provider's token": "nimbus",
		} {
			if code, body := gcpAs(t, s, bad, "GET", path+"/", ""); code != 401 {
				t.Errorf("%s: a token %s: %d %s", name, what, code, body)
			}
		}
		if code, _ := gcpAs(t, s, "", "GET", path+"/", ""); code != 403 {
			t.Errorf("%s: nobody, still: %d", name, code)
		}
		set("allAuthenticatedUsers")
		if code, _ := gcpAs(t, s, "", "GET", path+"/", ""); code != 403 {
			t.Errorf("%s: nobody is not authenticated: %d", name, code)
		}
		set("allUsers")
		if code, _ := gcpAs(t, s, "", "GET", path+"/", ""); code != 200 {
			t.Errorf("%s: nobody, on a public one: %d", name, code)
		}
		set("user:someone@else.com")
	}
	if _, why := s.verifyIDToken(expiredIDToken(t, s, email), func(string) bool { return true }); !strings.Contains(why, "expired") {
		t.Errorf("an ID token from yesterday: %q", why)
	}
	if code, body := gcpAs(t, s, "", "POST", "/v2/projects/nimbus-local/locations/us-central1/functions/none:setIamPolicy", `{}`); code != 404 {
		t.Errorf("a policy on a function that is not there: %d %s", code, body)
	}
	if code, _ := gcpAs(t, s, token("my-api"), "GET", RunProxyPrefix+"web/", ""); code != 403 {
		t.Errorf("a custom audience is an audience: %d", code)
	}
	_ = s.store.Update(s.serviceName("us-central1", "web"), func(b map[string]any) error { b["invokerIamDisabled"] = true; return nil })
	if code, _ := gcpAs(t, s, "", "GET", RunProxyPrefix+"web/", ""); code != 200 {
		t.Errorf("with the invoker check switched off: %d", code)
	}
	s.cfg.EnforceIAM = false
	if code, _ := gcpAs(t, s, "", "GET", FunctionProxyPrefix+"fn/", ""); code != 200 {
		t.Errorf("without --enforce-iam: %d", code)
	}
	last := func() string { all := s.bus.History(); return all[len(all)-1].ResourceID }
	if !strings.HasSuffix(last(), "/functions/fn") {
		t.Errorf("the record names %q", last())
	}
	if gcpAs(t, s, "", "GET", RunProxyPrefix+"web/", ""); !strings.HasSuffix(last(), "/services/web") {
		t.Errorf("the record names %q", last())
	}
	if gcpAs(t, s, "", "GET", RunProxyPrefix+"nothere/", ""); last() != "" {
		t.Errorf("a service that is not there was reached: %q", last())
	}
	if code, body := gcpAs(t, s, "", "GET", svcPath, ""); code != 200 || strings.Contains(body, "x-nimbus") {
		t.Errorf("the service reads %d %s", code, body)
	}
}

// newEnforcingServerWithKey can also sign ID tokens.
func newEnforcingServerWithKey(t *testing.T) *Server {
	t.Helper()
	s := newEnforcingServer(t, "")
	key, err := core.EnsureSigningKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.signing = key
	return s
}

func portOf(t *testing.T, raw string) int {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(u.Port())
	return n
}

func expiredIDToken(t *testing.T, s *Server, email string) string {
	t.Helper()
	part := func(v string) string { return base64.RawURLEncoding.EncodeToString([]byte(v)) }
	raw := part(`{"alg":"RS256","kid":"`+s.signing.KeyID()+`"}`) + "." + part(`{"aud":"x","email":"`+email+`","exp":1000}`)
	sig, err := s.signing.SignRS256([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return raw + "." + base64.RawURLEncoding.EncodeToString(sig)
}
