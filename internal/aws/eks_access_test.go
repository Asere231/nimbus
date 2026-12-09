package aws

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// EKS access entries: who may reach a cluster, and what they may do there.
//
// The two webhooks are tested through ServeHTTP on their real paths, with
// the documents the API server really sends, and the tokens are built the
// way `aws eks get-token` builds them -- a presigned STS URL, base64url,
// behind `k8s-aws-v1.` -- so nothing here asks a helper what it thinks.

const (
	policyClusterAdmin = "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy"
	policyAdmin        = "arn:aws:eks::aws:cluster-access-policy/AmazonEKSAdminPolicy"
	policyEdit         = "arn:aws:eks::aws:cluster-access-policy/AmazonEKSEditPolicy"
	policyView         = "arn:aws:eks::aws:cluster-access-policy/AmazonEKSViewPolicy"
)

func roleARN(name string) string { return "arn:aws:iam::" + DefaultAccountID + ":role/" + name }

// eksAs is a REST-JSON EKS call signed with a given access key, which is
// how a caller claims an identity here.
func eksAs(t *testing.T, s *Server, key, method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization",
		"AWS4-HMAC-SHA256 Credential="+key+"/20261203/us-east-1/eks/aws4_request, "+
			"SignedHeaders=content-type;host;x-amz-date, Signature=140c73865eeb6a69a400e8")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	var doc map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("response is not JSON: %v\n%s", err, rec.Body.String())
		}
	}
	return rec, doc
}

// makeAccessCluster creates a cluster as the caller `key`, with the given
// accessConfig JSON (empty for none, which is what the aws provider sends
// when the block is left out).
func makeAccessCluster(t *testing.T, s *Server, key, name, accessConfig string) {
	t.Helper()
	body := `{"name":"` + name + `","roleArn":"` + roleARN("eks") + `",
		"resourcesVpcConfig":{"subnetIds":["subnet-1"]}`
	if accessConfig != "" {
		body += `,"accessConfig":` + accessConfig
	}
	body += `}`
	if rec, _ := eksAs(t, s, key, http.MethodPost, "/clusters", body); rec.Code != 200 {
		t.Fatalf("creating %s: %d %s", name, rec.Code, rec.Body)
	}
}

func makeEntry(t *testing.T, s *Server, cluster, principal, extra string) map[string]any {
	t.Helper()
	body := `{"principalArn":"` + principal + `"` + extra + `}`
	rec, doc := eksAs(t, s, "nimbus", http.MethodPost, "/clusters/"+cluster+"/access-entries", body)
	if rec.Code != 200 {
		t.Fatalf("creating an access entry: %d %s", rec.Code, rec.Body)
	}
	entry, _ := doc["accessEntry"].(map[string]any)
	return entry
}

func associate(t *testing.T, s *Server, cluster, principal, policy, scope string) {
	t.Helper()
	rec, _ := eksAs(t, s, "nimbus", http.MethodPost,
		"/clusters/"+cluster+"/access-entries/"+url.PathEscape(principal)+"/access-policies",
		`{"policyArn":"`+policy+`","accessScope":`+scope+`}`)
	if rec.Code != 200 {
		t.Fatalf("associating %s: %d %s", policy, rec.Code, rec.Body)
	}
}

// eksToken builds what `aws eks get-token` prints, signed by `key` at `at`.
// Measured from aws-cli 1.40.33: the URL is exactly this shape, with
// X-Amz-Expires=60 even though kubectl then caches the token for 14
// minutes.
func eksToken(key string, at time.Time) string {
	q := url.Values{}
	q.Set("Action", "GetCallerIdentity")
	q.Set("Version", "2011-06-15")
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", key+"/"+at.UTC().Format("20060102")+"/us-east-1/sts/aws4_request")
	q.Set("X-Amz-Date", at.UTC().Format("20060102T150405Z"))
	q.Set("X-Amz-Expires", "60")
	q.Set("X-Amz-SignedHeaders", "host;x-k8s-aws-id")
	q.Set("X-Amz-Signature", "8a7ac07190ac3fd7d21d3a30bb3a40b5abea35ff5e313b14f73091fbe7f5102c")
	u := "https://sts.amazonaws.com/?" + q.Encode()
	return "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(u))
}

// reviewToken posts a TokenReview to a cluster's own webhook path.
func reviewToken(t *testing.T, s *Server, cluster, token string) tokenReviewStatus {
	t.Helper()
	path := eksWebhookPrefix + cluster + "/token-review"
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(marshalTokenReview(token))))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("token review: status %d %s", rec.Code, rec.Body)
	}
	var got tokenReview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.APIVersion != "authentication.k8s.io/v1" || got.Kind != "TokenReview" {
		t.Errorf("echoed %q/%q; the API server rejects any other", got.APIVersion, got.Kind)
	}
	if got.Status == nil {
		t.Fatalf("no status: %s", rec.Body)
	}
	return *got.Status
}

// access is the slice of a SubjectAccessReview a test varies.
type access struct {
	verb, group, resource, subresource, namespace, path string
}

// authorizeAs sends the SubjectAccessReview the API server would send for a
// user the token webhook authenticated.
func authorizeAs(t *testing.T, s *Server, cluster string, user tokenReviewUser, a access) (bool, string) {
	t.Helper()
	spec := map[string]any{"user": user.Username, "uid": user.UID, "groups": user.Groups, "extra": user.Extra}
	if a.path != "" {
		spec["nonResourceAttributes"] = map[string]any{"path": a.path, "verb": a.verb}
	} else {
		spec["resourceAttributes"] = map[string]any{"verb": a.verb, "group": a.group, "version": "v1",
			"resource": a.resource, "subresource": a.subresource, "namespace": a.namespace}
	}
	body, _ := json.Marshal(map[string]any{
		"apiVersion": "authorization.k8s.io/v1", "kind": "SubjectAccessReview", "spec": spec,
	})
	req := httptest.NewRequest(http.MethodPost, eksWebhookPrefix+cluster+"/authorize", strings.NewReader(string(body)))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("authorize: status %d %s", rec.Code, rec.Body)
	}
	var got struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Status     struct {
			Allowed bool   `json:"allowed"`
			Denied  bool   `json:"denied"`
			Reason  string `json:"reason"`
		} `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.APIVersion != "authorization.k8s.io/v1" || got.Kind != "SubjectAccessReview" {
		t.Errorf("echoed %q/%q", got.APIVersion, got.Kind)
	}
	// Never an explicit deny: that would override what in-cluster RBAC
	// granted the entry's kubernetesGroups, and AWS documents the two as a
	// union.
	if got.Status.Denied {
		t.Errorf("the webhook answered denied=true, which overrides RBAC: %s", rec.Body)
	}
	return got.Status.Allowed, got.Status.Reason
}

// loggedIn authenticates `key` against `cluster` and fails if it cannot.
func loggedIn(t *testing.T, s *Server, cluster, key string) tokenReviewUser {
	t.Helper()
	st := reviewToken(t, s, cluster, eksToken(key, time.Now()))
	if !st.Authenticated {
		t.Fatalf("%s was not authenticated to %s: %s", key, cluster, st.Error)
	}
	return st.User
}

// --- the API ------------------------------------------------------------

func TestAnAccessEntryRoundTrips(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeRole(t, s, "viewer", `{"Version":"2012-10-17","Statement":[]}`)

	entry := makeEntry(t, s, "c1", roleARN("viewer"), `,"kubernetesGroups":["readers"],"tags":{"team":"a"}`)
	if entry["type"] != "STANDARD" {
		t.Errorf("type = %v; AWS defaults an unspecified type to STANDARD", entry["type"])
	}
	// AWS's documented default for a role, with any path removed.
	if want := "arn:aws:sts::" + DefaultAccountID + ":assumed-role/viewer/{{SessionName}}"; entry["username"] != want {
		t.Errorf("username = %v, want %v", entry["username"], want)
	}
	if !strings.HasPrefix(str(entry["accessEntryArn"]),
		"arn:aws:eks:us-east-1:"+DefaultAccountID+":access-entry/c1/role/"+DefaultAccountID+"/viewer/") {
		t.Errorf("accessEntryArn = %v", entry["accessEntryArn"])
	}

	rec, doc := eksAs(t, s, "nimbus", http.MethodGet, "/clusters/c1/access-entries/"+url.PathEscape(roleARN("viewer")), "")
	if rec.Code != 200 {
		t.Fatalf("describe: %d %s", rec.Code, rec.Body)
	}
	got := doc["accessEntry"].(map[string]any)
	for _, k := range []string{"accessEntryArn", "username", "type", "principalArn", "clusterName"} {
		if got[k] != entry[k] {
			t.Errorf("%s read back as %v, created as %v", k, got[k], entry[k])
		}
	}
	if g, _ := got["kubernetesGroups"].([]any); len(g) != 1 || g[0] != "readers" {
		t.Errorf("kubernetesGroups = %v", got["kubernetesGroups"])
	}

	_, doc = eksAs(t, s, "nimbus", http.MethodGet, "/clusters/c1/access-entries", "")
	if list, _ := doc["accessEntries"].([]any); len(list) != 1 || list[0] != roleARN("viewer") {
		t.Errorf("accessEntries = %v", doc["accessEntries"])
	}

	// The same principal twice is ResourceInUse, as for every other create.
	rec, doc = eksAs(t, s, "nimbus", http.MethodPost, "/clusters/c1/access-entries", `{"principalArn":"`+roleARN("viewer")+`"}`)
	if rec.Code != 409 || doc["__type"] != "ResourceInUseException" {
		t.Errorf("a duplicate entry answered %d %v", rec.Code, doc["__type"])
	}
}

func TestAnAssociationRoundTripsAndFiltersTheList(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	before := makeEntry(t, s, "c1", roleARN("viewer"), "")
	makeEntry(t, s, "c1", roleARN("editor"), "")
	time.Sleep(2 * time.Millisecond)
	associate(t, s, "c1", roleARN("viewer"), policyView, `{"type":"namespace","namespaces":["dev"]}`)

	// An association is not an edit to the entry: the provider stores the
	// entry's modified_at, so it must not move.
	_, doc := eksAs(t, s, "nimbus", http.MethodGet, "/clusters/c1/access-entries/"+url.PathEscape(roleARN("viewer")), "")
	if after := doc["accessEntry"].(map[string]any)["modifiedAt"]; after != before["modifiedAt"] {
		t.Errorf("associating a policy moved the entry's modifiedAt from %v to %v", before["modifiedAt"], after)
	}

	_, doc = eksAs(t, s, "nimbus", http.MethodGet,
		"/clusters/c1/access-entries/"+url.PathEscape(roleARN("viewer"))+"/access-policies", "")
	list, _ := doc["associatedAccessPolicies"].([]any)
	if len(list) != 1 {
		t.Fatalf("associatedAccessPolicies = %v", doc)
	}
	a := list[0].(map[string]any)
	scope := a["accessScope"].(map[string]any)
	if a["policyArn"] != policyView || scope["type"] != "namespace" {
		t.Errorf("association read back as %v", a)
	}
	if ns, _ := scope["namespaces"].([]any); len(ns) != 1 || ns[0] != "dev" {
		t.Errorf("namespaces = %v", scope["namespaces"])
	}

	_, doc = eksAs(t, s, "nimbus", http.MethodGet, "/clusters/c1/access-entries?associatedPolicyArn="+url.QueryEscape(policyView), "")
	if l, _ := doc["accessEntries"].([]any); len(l) != 1 || l[0] != roleARN("viewer") {
		t.Errorf("filtering on a policy answered %v", doc["accessEntries"])
	}

	rec, _ := eksAs(t, s, "nimbus", http.MethodDelete,
		"/clusters/c1/access-entries/"+url.PathEscape(roleARN("viewer"))+"/access-policies/"+url.PathEscape(policyView), "")
	if rec.Code != 200 {
		t.Fatalf("disassociate: %d %s", rec.Code, rec.Body)
	}
	_, doc = eksAs(t, s, "nimbus", http.MethodGet,
		"/clusters/c1/access-entries/"+url.PathEscape(roleARN("viewer"))+"/access-policies", "")
	if l, _ := doc["associatedAccessPolicies"].([]any); len(l) != 0 {
		t.Errorf("after disassociating, %v", l)
	}
}

// What cannot be honoured is refused by name, not stored and ignored.
func TestAnAssociationNimbusCannotEvaluateIsRefused(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeEntry(t, s, "c1", roleARN("viewer"), "")
	path := "/clusters/c1/access-entries/" + url.PathEscape(roleARN("viewer")) + "/access-policies"

	for name, body := range map[string]string{
		// AmazonEKSClusterInsightsPolicy was AmazonEKSAdminViewPolicy here
		// until 2026-12-08, when AdminView's table was transcribed and it
		// became evaluable. Insights is the honest example now: AWS names
		// it and publishes NO permission table for it, so Nimbus cannot
		// say what it grants.
		"an access policy Nimbus does not evaluate": `{"policyArn":"arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterInsightsPolicy","accessScope":{"type":"cluster"}}`,
		"a namespace scope with no namespaces":      `{"policyArn":"` + policyView + `","accessScope":{"type":"namespace"}}`,
		"a scope type that does not exist":          `{"policyArn":"` + policyView + `","accessScope":{"type":"everything"}}`,
	} {
		rec, doc := eksAs(t, s, "nimbus", http.MethodPost, path, body)
		if rec.Code != 400 {
			t.Errorf("%s: answered %d %s", name, rec.Code, rec.Body)
			continue
		}
		if doc["__type"] != "InvalidParameterException" {
			t.Errorf("%s: __type = %v", name, doc["__type"])
		}
	}
}

func TestAReservedGroupOrUsernameIsRefused(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	// A principal of its own per case, so that a refusal cannot come from
	// the previous case having created the entry already.
	for principal, extra := range map[string]string{
		"masters": `,"kubernetesGroups":["system:masters"]`,
		"eksuser": `,"username":"eks:admin"`,
	} {
		name := principal
		rec, _ := eksAs(t, s, "nimbus", http.MethodPost, "/clusters/c1/access-entries",
			`{"principalArn":"`+roleARN(principal)+`"`+extra+`}`)
		if rec.Code != 400 {
			t.Errorf("%s: answered %d %s; an entry that names system:masters would be a back door around the policies", name, rec.Code, rec.Body)
		}
	}
}

// --- authentication mode and the cluster creator ------------------------

// The aws provider sends NO accessConfig when the block is left out
// (measured against 5.100.0), and the EKS API documents CONFIG_MAP as the
// default for the API and SDKs.
func TestAClusterWithNoAccessConfigIsConfigMapAndRefusesEntries(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", "")

	_, doc := eksAs(t, s, "nimbus", http.MethodGet, "/clusters/c1", "")
	cfg, _ := doc["cluster"].(map[string]any)["accessConfig"].(map[string]any)
	if cfg["authenticationMode"] != "CONFIG_MAP" {
		t.Errorf("accessConfig = %v, want authenticationMode CONFIG_MAP", cfg)
	}
	rec, doc := eksAs(t, s, "nimbus", http.MethodPost, "/clusters/c1/access-entries", `{"principalArn":"`+roleARN("viewer")+`"}`)
	if rec.Code != 400 || doc["__type"] != "InvalidRequestException" {
		t.Fatalf("an entry on a CONFIG_MAP cluster answered %d %v", rec.Code, doc["__type"])
	}
	if !strings.Contains(str(doc["message"]), "API_AND_CONFIG_MAP") {
		t.Errorf("the refusal should say which modes allow entries: %v", doc["message"])
	}
}

func TestAConfigMapClusterAdmitsOnlyItsCreator(t *testing.T) {
	s := newEKSTestServer(t)
	makeRole(t, s, "builder", `{"Version":"2012-10-17","Statement":[]}`)
	makeRole(t, s, "stranger", `{"Version":"2012-10-17","Statement":[]}`)
	makeAccessCluster(t, s, "builder", "c1", "")

	creator := loggedIn(t, s, "c1", "builder")
	if !contains(creator.Groups, "system:masters") {
		t.Errorf("the creator of a CONFIG_MAP cluster is its administrator, as on classic EKS: %v", creator.Groups)
	}
	// aws-auth is not read, so nobody else can be mapped in.
	if st := reviewToken(t, s, "c1", eksToken("stranger", time.Now())); st.Authenticated {
		t.Errorf("a principal the cluster has never heard of was authenticated as %+v", st.User)
	}
}

func TestTheCreatorGetsAVisibleAdminEntryInAPIMode(t *testing.T) {
	s := newEKSTestServer(t)
	makeRole(t, s, "builder", `{"Version":"2012-10-17","Statement":[]}`)
	makeAccessCluster(t, s, "builder", "c1", `{"authenticationMode":"API"}`)

	_, doc := eksAs(t, s, "nimbus", http.MethodGet,
		"/clusters/c1/access-entries/"+url.PathEscape(roleARN("builder"))+"/access-policies", "")
	list, _ := doc["associatedAccessPolicies"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["policyArn"] != policyClusterAdmin {
		t.Fatalf("the creator's entry carries %v, want ClusterAdmin", doc)
	}
	user := loggedIn(t, s, "c1", "builder")
	if contains(user.Groups, "system:masters") {
		t.Error("an API-mode creator is admin through its access entry, not system:masters")
	}
	if ok, why := authorizeAs(t, s, "c1", user, access{verb: "delete", resource: "nodes"}); !ok {
		t.Errorf("ClusterAdmin may not delete a node: %s", why)
	}

	// The aws provider sends false explicitly when access_config is set and
	// bootstrap is not, so a cluster made that way starts with no entries.
	makeAccessCluster(t, s, "builder", "c2", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	_, doc = eksAs(t, s, "nimbus", http.MethodGet, "/clusters/c2/access-entries", "")
	if l, _ := doc["accessEntries"].([]any); len(l) != 0 {
		t.Errorf("bootstrap false still made %v", l)
	}
	if st := reviewToken(t, s, "c2", eksToken("builder", time.Now())); st.Authenticated {
		t.Error("with bootstrap off and no entry, the creator must not get in")
	}
}

// --- what an entry lets you do ------------------------------------------

func TestAClusterAdminMayCreateAndDelete(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeRole(t, s, "ops", `{"Version":"2012-10-17","Statement":[]}`)
	makeEntry(t, s, "c1", roleARN("ops"), "")
	associate(t, s, "c1", roleARN("ops"), policyClusterAdmin, `{"type":"cluster"}`)

	user := loggedIn(t, s, "c1", "ops")
	for _, a := range []access{
		{verb: "create", resource: "pods", namespace: "default"},
		{verb: "delete", group: "apps", resource: "deployments", namespace: "default"},
		{verb: "create", resource: "namespaces"},
		{verb: "get", resource: "secrets", namespace: "kube-system"},
		{verb: "get", path: "/healthz"},
	} {
		if ok, why := authorizeAs(t, s, "c1", user, a); !ok {
			t.Errorf("ClusterAdmin refused %+v: %s", a, why)
		}
	}
}

func TestAViewerMayReadButNotWrite(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeRole(t, s, "viewer", `{"Version":"2012-10-17","Statement":[]}`)
	makeEntry(t, s, "c1", roleARN("viewer"), "")
	associate(t, s, "c1", roleARN("viewer"), policyView, `{"type":"cluster"}`)

	user := loggedIn(t, s, "c1", "viewer")
	for _, a := range []access{
		{verb: "list", resource: "pods", namespace: "default"},
		{verb: "get", resource: "pods", namespace: "default"},
		{verb: "list", resource: "pods"}, // -A
		{verb: "watch", group: "apps", resource: "deployments", namespace: "default"},
		{verb: "get", resource: "pods", subresource: "log", namespace: "default"},
	} {
		if ok, why := authorizeAs(t, s, "c1", user, a); !ok {
			t.Errorf("View refused %+v: %s", a, why)
		}
	}
	for _, a := range []access{
		{verb: "create", resource: "pods", namespace: "default"},
		{verb: "delete", resource: "pods", namespace: "default"},
		{verb: "delete", group: "apps", resource: "deployments", namespace: "default"},
		{verb: "patch", group: "apps", resource: "deployments", subresource: "scale", namespace: "default"},
		// View does not include secrets; AWS's table leaves them out.
		{verb: "get", resource: "secrets", namespace: "default"},
		{verb: "create", resource: "pods", subresource: "exec", namespace: "default"},
		// View grants `pods` and not `pods/exec`: a rule naming a resource
		// does not cover its subresources, or every reader could exec.
		{verb: "get", resource: "pods", subresource: "exec", namespace: "default"},
		{verb: "get", path: "/metrics"},
	} {
		if ok, _ := authorizeAs(t, s, "c1", user, a); ok {
			t.Errorf("View allowed %+v", a)
		}
	}
}

// Edit and Admin differ by exactly the RBAC objects, which is the point of
// having both.
func TestEditMayNotTouchRolesAndAdminMay(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	for _, name := range []string{"editor", "admin"} {
		makeRole(t, s, name, `{"Version":"2012-10-17","Statement":[]}`)
		makeEntry(t, s, "c1", roleARN(name), "")
	}
	associate(t, s, "c1", roleARN("editor"), policyEdit, `{"type":"cluster"}`)
	associate(t, s, "c1", roleARN("admin"), policyAdmin, `{"type":"cluster"}`)
	bind := access{verb: "create", group: "rbac.authorization.k8s.io", resource: "rolebindings", namespace: "default"}

	if ok, _ := authorizeAs(t, s, "c1", loggedIn(t, s, "c1", "editor"), bind); ok {
		t.Error("Edit may create a rolebinding")
	}
	if ok, why := authorizeAs(t, s, "c1", loggedIn(t, s, "c1", "editor"),
		access{verb: "create", group: "apps", resource: "deployments", namespace: "default"}); !ok {
		t.Errorf("Edit may not create a deployment: %s", why)
	}
	if ok, why := authorizeAs(t, s, "c1", loggedIn(t, s, "c1", "admin"), bind); !ok {
		t.Errorf("Admin may not create a rolebinding: %s", why)
	}
	// Neither is a cluster administrator.
	if ok, _ := authorizeAs(t, s, "c1", loggedIn(t, s, "c1", "admin"), access{verb: "delete", resource: "nodes"}); ok {
		t.Error("Admin may delete a node")
	}
}

func TestANamespaceScopeGrantsOnlyItsNamespaces(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeRole(t, s, "dev", `{"Version":"2012-10-17","Statement":[]}`)
	makeEntry(t, s, "c1", roleARN("dev"), "")
	// AWS documents wildcards in a namespace scope.
	associate(t, s, "c1", roleARN("dev"), policyEdit, `{"type":"namespace","namespaces":["team-*","sandbox"]}`)
	user := loggedIn(t, s, "c1", "dev")

	for _, ns := range []string{"team-a", "sandbox"} {
		if ok, why := authorizeAs(t, s, "c1", user, access{verb: "create", resource: "pods", namespace: ns}); !ok {
			t.Errorf("refused in %s: %s", ns, why)
		}
	}
	for _, a := range []access{
		{verb: "create", resource: "pods", namespace: "prod"},
		{verb: "create", resource: "pods", namespace: "sandbox-2"},
		// A cluster-wide list is not inside any namespace.
		{verb: "list", resource: "pods"},
	} {
		if ok, _ := authorizeAs(t, s, "c1", user, a); ok {
			t.Errorf("a namespace-scoped Edit allowed %+v", a)
		}
	}
}

// Several associations add up, as AWS documents.
func TestAssociationsAreAUnion(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeRole(t, s, "mixed", `{"Version":"2012-10-17","Statement":[]}`)
	makeEntry(t, s, "c1", roleARN("mixed"), "")
	associate(t, s, "c1", roleARN("mixed"), policyView, `{"type":"cluster"}`)
	associate(t, s, "c1", roleARN("mixed"), policyEdit, `{"type":"namespace","namespaces":["dev"]}`)
	user := loggedIn(t, s, "c1", "mixed")

	if ok, _ := authorizeAs(t, s, "c1", user, access{verb: "list", resource: "pods", namespace: "prod"}); !ok {
		t.Error("the cluster-wide View was lost")
	}
	if ok, _ := authorizeAs(t, s, "c1", user, access{verb: "delete", resource: "pods", namespace: "dev"}); !ok {
		t.Error("the namespaced Edit was lost")
	}
	if ok, _ := authorizeAs(t, s, "c1", user, access{verb: "delete", resource: "pods", namespace: "prod"}); ok {
		t.Error("Edit leaked out of its namespace")
	}
}

// An entry with no policies still authenticates, under its own username
// and groups: what it may do is then up to in-cluster RBAC, which the API
// server consults before the webhook.
func TestAnEntryWithoutPoliciesAuthenticatesAndIsGrantedNothing(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeRole(t, s, "grouped", `{"Version":"2012-10-17","Statement":[]}`)
	makeEntry(t, s, "c1", roleARN("grouped"), `,"kubernetesGroups":["readers"],"username":"alice-{{SessionName}}"`)

	user := loggedIn(t, s, "c1", "grouped")
	if !contains(user.Groups, "readers") {
		t.Errorf("groups = %v", user.Groups)
	}
	if contains(user.Groups, "system:masters") {
		t.Errorf("groups = %v: system:masters for everyone is the bug this replaced", user.Groups)
	}
	if user.Username != "alice-grouped" {
		t.Errorf("username = %q; {{SessionName}} is the key the token was signed with", user.Username)
	}
	if ok, _ := authorizeAs(t, s, "c1", user, access{verb: "get", resource: "pods", namespace: "default"}); ok {
		t.Error("an entry with no access policy was granted something")
	}
}

// --- refusals -------------------------------------------------------------

func TestAPrincipalWithNoEntryIsRefused(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeRole(t, s, "stranger", `{"Version":"2012-10-17","Statement":[]}`)

	st := reviewToken(t, s, "c1", eksToken("stranger", time.Now()))
	if st.Authenticated {
		t.Fatalf("a principal with no access entry was authenticated as %+v", st.User)
	}
	if !strings.Contains(st.Error, roleARN("stranger")) {
		t.Errorf("the refusal should name the principal it looked for: %q", st.Error)
	}
}

func TestDeletingAnEntryRevokesIt(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeRole(t, s, "ops", `{"Version":"2012-10-17","Statement":[]}`)
	makeEntry(t, s, "c1", roleARN("ops"), "")
	associate(t, s, "c1", roleARN("ops"), policyClusterAdmin, `{"type":"cluster"}`)
	user := loggedIn(t, s, "c1", "ops")

	rec, _ := eksAs(t, s, "nimbus", http.MethodDelete, "/clusters/c1/access-entries/"+url.PathEscape(roleARN("ops")), "")
	if rec.Code != 200 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if st := reviewToken(t, s, "c1", eksToken("ops", time.Now())); st.Authenticated {
		t.Error("a deleted entry still authenticates")
	}
	// An API server that cached the identity still asks before acting, and
	// the answer must be no.
	if ok, _ := authorizeAs(t, s, "c1", user, access{verb: "delete", resource: "pods", namespace: "default"}); ok {
		t.Error("a deleted entry is still authorized")
	}
	rec, doc := eksAs(t, s, "nimbus", http.MethodGet, "/clusters/c1/access-entries/"+url.PathEscape(roleARN("ops")), "")
	if rec.Code != 404 || doc["__type"] != "ResourceNotFoundException" {
		t.Errorf("describing a deleted entry answered %d %v", rec.Code, doc["__type"])
	}
}

func TestATokenThatIsNotAGetTokenTokenIsRefused(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", "")
	good := eksToken("nimbus", time.Now())
	if !reviewToken(t, s, "c1", good).Authenticated {
		t.Fatal("the control: a fresh token from the creator must be accepted")
	}

	wrongAction := strings.Replace(mustDecode(t, good), "GetCallerIdentity", "AssumeRole", 1)
	noHeader := strings.Replace(mustDecode(t, good), "x-k8s-aws-id", "x-amz-date", 1)
	for name, tok := range map[string]string{
		"not a token at all":   "anything",
		"no k8s-aws-v1 prefix": strings.TrimPrefix(good, "k8s-aws-v1."),
		"not base64":           "k8s-aws-v1.%%%",
		"stale by 20 minutes":  eksToken("nimbus", time.Now().Add(-20*time.Minute)),
		"from the future":      eksToken("nimbus", time.Now().Add(20*time.Minute)),
		"another STS action":   "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(wrongAction)),
		"cluster not signed":   "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(noHeader)),
	} {
		st := reviewToken(t, s, "c1", tok)
		if st.Authenticated {
			t.Errorf("%s: authenticated as %+v", name, st.User)
		} else if st.Error == "" {
			t.Errorf("%s: refused with no reason", name)
		}
	}
	// kubectl reuses a get-token token for about 14 minutes, although the
	// URL says X-Amz-Expires=60; aws-iam-authenticator allows 15.
	if !reviewToken(t, s, "c1", eksToken("nimbus", time.Now().Add(-13*time.Minute))).Authenticated {
		t.Error("a 13-minute-old token, which kubectl is still using, was refused")
	}
}

func mustDecode(t *testing.T, token string) string {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, "k8s-aws-v1."))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A cluster started before access entries existed asks the old, shared
// path, which cannot tell which cluster is asking. Its tokens are refused
// with a reason rather than waved through as system:masters.
func TestTheSharedLegacyWebhookPathRefusesWithAReason(t *testing.T) {
	s := newEKSTestServer(t)
	req := httptest.NewRequest(http.MethodPost, TokenReviewPath,
		strings.NewReader(string(marshalTokenReview(eksToken("nimbus", time.Now())))))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got tokenReview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status == nil || got.Status.Authenticated {
		t.Fatalf("the shared path authenticated someone: %s", rec.Body)
	}
	if !strings.Contains(got.Status.Error, "recreate") {
		t.Errorf("the refusal should say what to do: %q", got.Status.Error)
	}
}

func TestAWebhookForAClusterThatDoesNotExistRefuses(t *testing.T) {
	s := newEKSTestServer(t)
	if st := reviewToken(t, s, "absent", eksToken("nimbus", time.Now())); st.Authenticated {
		t.Error("a token was authenticated for a cluster that does not exist")
	}
}

// --- persistence -----------------------------------------------------------

func TestAccessEntriesSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	open := func() *Server {
		bus := core.NewBus(100)
		store, err := core.NewStore(bus, dir)
		if err != nil {
			t.Fatal(err)
		}
		s := New(Config{PublicURL: "http://localhost:4702", DataDir: dir}, store, bus)
		f := docker.NewFake()
		f.Unavailable = true
		s.UseDocker(f)
		return s
	}
	s := open()
	makeRole(t, s, "viewer", `{"Version":"2012-10-17","Statement":[]}`)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeEntry(t, s, "c1", roleARN("viewer"), "")
	associate(t, s, "c1", roleARN("viewer"), policyView, `{"type":"cluster"}`)
	// With Docker unavailable the background start fails the cluster and
	// SAVES that into the data directory. Wait for it, or the save lands
	// after the test has returned and t.TempDir's cleanup reports
	// "directory not empty" -- measured on CI's Linux leg. Put the system
	// in the state; do not race the goroutine that changes it.
	waitForEKSStatus(t, s, "c1", "FAILED")
	// FAILED in memory is not the end of the background start: Store.Put
	// makes a change visible BEFORE it writes state.json, and that write
	// queues behind the entry and association handlers' own saves. So
	// the start could still rewrite state.json after the test returned,
	// and t.TempDir's cleanup then reported "directory not empty" --
	// measured at 79 of 800 runs under eight concurrent copies, and seen
	// on CI's Windows and oldest-Go legs. Wait for the goroutine itself.
	s.waitForEKSStarts()
	s.Shutdown(context.Background())

	s = open()
	user := loggedIn(t, s, "c1", "viewer")
	if ok, why := authorizeAs(t, s, "c1", user, access{verb: "list", resource: "pods", namespace: "default"}); !ok {
		t.Errorf("after a restart View may not list pods: %s", why)
	}
	if ok, _ := authorizeAs(t, s, "c1", user, access{verb: "delete", resource: "pods", namespace: "default"}); ok {
		t.Error("after a restart View may delete")
	}
}

// waitForEKSStarts must not return while a cluster's background start is
// still running: it is what makes "the start has settled" exact for a test,
// where polling a status cannot see the save that follows it. The start is
// held inside its container run, so the cluster is provably still CREATING
// when the wait is asked; a wait that does not cover the start returns at
// once and fails here.
func TestWaitingForEKSStartsWaitsForTheBackgroundStart(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: "http://localhost:4702", DataDir: t.TempDir()}, store, bus)
	f := docker.NewFake()
	f.BlockRun = make(chan struct{})
	// Once released, the run fails at once, so the start ends in FAILED
	// rather than waiting on a readiness probe the Fake can never satisfy.
	f.FailRun = errors.New("the held start was released")
	s.UseDocker(f)
	makeAccessCluster(t, s, "nimbus", "held", `{"authenticationMode":"API"}`)

	done := make(chan struct{})
	go func() { s.waitForEKSStarts(); close(done) }()
	select {
	case <-done:
		t.Fatal("waitForEKSStarts returned while the cluster's background start was still running")
	case <-time.After(200 * time.Millisecond):
	}
	if c, aerr := s.loadEKSCluster("held"); aerr != nil || c.Status != "CREATING" {
		t.Fatalf("the start was meant to be held in flight, but the cluster is %v (%v)", c, aerr)
	}

	close(f.BlockRun)
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("waitForEKSStarts never returned after the background start was released")
	}
}

// waitForEKSStatus waits until the background start has settled a cluster.
func waitForEKSStatus(t *testing.T, s *Server, name, want string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		c, aerr := s.loadEKSCluster(name)
		if aerr == nil && c.Status == want {
			return
		}
		if time.Now().After(deadline) {
			got := "<missing>"
			if aerr == nil {
				got = c.Status
			}
			t.Fatalf("cluster %s never reached %s (it is %s)", name, want, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// --- the wiring --------------------------------------------------------------

// The webhooks are useless unless the CONTAINER is told about them, so this
// goes through the real create path and reads what Docker was asked to run,
// as TestAClusterIsStartedSigningWithNimbusKey does for IRSA.
func TestAClusterIsStartedWithItsOwnWebhooks(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := New(Config{
		PublicURL:      "http://localhost:4702",
		DataDir:        dir,
		ClusterTimeout: 200 * time.Millisecond,
	}, store, bus)
	f := docker.NewFake()
	s.UseDocker(f)
	makeAccessCluster(t, s, "nimbus", "wired", "")

	var opts docker.RunOptions
	found := false
	for deadline := time.Now().Add(10 * time.Second); !found && time.Now().Before(deadline); {
		for _, c := range f.Containers() {
			if strings.Contains(c.Name, "wired") {
				if opts, found = f.RunOptionsFor(c.Name); found {
					break
				}
			}
		}
		if !found {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !found {
		t.Fatal("no k3s container was started")
	}
	args := strings.Join(opts.Args, " ")
	authn := webhookDirInContainer + "/wired-token-review.yaml"
	authz := webhookDirInContainer + "/wired-authorize.yaml"
	for _, want := range []string{
		"--authentication-token-webhook-config-file=" + authn,
		"--authorization-webhook-config-file=" + authz,
		"--authorization-mode=Node,RBAC,Webhook",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("the k3s container was not given %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, webhookPathInContainer) {
		t.Errorf("a new cluster still names the shared webhook, which cannot tell clusters apart:\n%s", args)
	}

	// The directory is MOUNTED, and the files in it name this cluster's
	// own paths, reached from inside Docker.
	var hostDir string
	for src, dst := range opts.Volumes {
		if dst == webhookDirInContainer {
			hostDir = src
		}
	}
	if hostDir == "" {
		t.Fatalf("the webhook directory is not mounted: %v", opts.Volumes)
	}
	for file, path := range map[string]string{
		"wired-token-review.yaml": eksWebhookPrefix + "wired/token-review",
		"wired-authorize.yaml":    eksWebhookPrefix + "wired/authorize",
	} {
		body, err := os.ReadFile(filepath.Join(hostDir, file))
		if err != nil {
			t.Fatalf("reading %s: %v", file, err)
		}
		if !strings.Contains(string(body), "host.docker.internal:4702"+path) {
			t.Errorf("%s does not address %s from inside Docker:\n%s", file, path, body)
		}
	}
}

// --- IAM -----------------------------------------------------------------------

// Every access-entry call is an EKS API call, decided by IAM like any
// other: an entry must not be a way around --enforce-iam.
func TestEveryAccessEntryCallCanBeAuthorized(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	entry := makeEntry(t, s, "c1", roleARN("viewer"), "")
	entryARN := str(entry["accessEntryArn"])
	cluster := s.eksClusterARN("c1")
	p := "/clusters/c1/access-entries/" + url.PathEscape(roleARN("viewer"))

	for _, c := range []struct{ method, path, action, resource string }{
		{http.MethodPost, "/clusters/c1/access-entries", "eks:CreateAccessEntry", cluster},
		{http.MethodGet, "/clusters/c1/access-entries", "eks:ListAccessEntries", cluster},
		{http.MethodGet, p, "eks:DescribeAccessEntry", entryARN},
		{http.MethodPost, p, "eks:UpdateAccessEntry", entryARN},
		{http.MethodDelete, p, "eks:DeleteAccessEntry", entryARN},
		{http.MethodPost, p + "/access-policies", "eks:AssociateAccessPolicy", entryARN},
		{http.MethodGet, p + "/access-policies", "eks:ListAssociatedAccessPolicies", entryARN},
		{http.MethodDelete, p + "/access-policies/" + url.PathEscape(policyView), "eks:DisassociateAccessPolicy", entryARN},
		{http.MethodGet, "/access-policies", "eks:ListAccessPolicies", "*"},
	} {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader("{}"))
		got, ok := s.authzTarget(r, "eks")
		if !ok {
			t.Errorf("%s %s cannot be authorized", c.method, c.path)
			continue
		}
		if got.Action != c.action || got.Resource != c.resource {
			t.Errorf("%s %s maps to %s on %s, want %s on %s", c.method, c.path, got.Action, got.Resource, c.action, c.resource)
		}
	}
}

func TestARoleWithoutPermissionCannotCreateAnEntry(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API","bootstrapClusterCreatorAdminPermissions":false}`)
	makeRole(t, s, "reader", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"eks:Describe*","Resource":"*"}]}`)

	rec, doc := eksAs(t, s, "reader", http.MethodPost, "/clusters/c1/access-entries", `{"principalArn":"`+roleARN("reader")+`"}`)
	if rec.Code != 403 {
		t.Fatalf("a role without eks:CreateAccessEntry made itself an entry: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(str(doc["message"]), "eks:CreateAccessEntry") {
		t.Errorf("the denial should name the action: %v", doc["message"])
	}
}

// The policies Nimbus evaluates, listed by the API that lists them.
func TestListAccessPoliciesNamesWhatItEvaluates(t *testing.T) {
	s := newEKSTestServer(t)
	_, doc := eksAs(t, s, "nimbus", http.MethodGet, "/access-policies", "")
	list, _ := doc["accessPolicies"].([]any)
	got := map[string]bool{}
	for _, p := range list {
		got[str(p.(map[string]any)["arn"])] = true
	}
	for _, want := range []string{policyClusterAdmin, policyAdmin, policyEdit, policyView} {
		if !got[want] {
			t.Errorf("%s is missing from %v", want, list)
		}
	}
	// The listing is exactly what Nimbus can EVALUATE, and that is
	// asserted against the table rather than against a count: a count
	// drifts the moment a policy is transcribed, which is what happened
	// on 2026-12-08 when AdminView and Hybrid were added.
	if len(got) != len(eksAccessPolicies) {
		t.Errorf("listed %d policies, but %d are evaluated: the listing is how a client "+
			"discovers the ARNs, so offering one that is refused on association, or "+
			"hiding one that works, are both wrong", len(got), len(eksAccessPolicies))
	}
	for arn := range eksAccessPolicies {
		if !got[arn] {
			t.Errorf("%s is evaluated but not listed", arn)
		}
	}
}

// A deleted cluster's webhook files go with it: they are named after the
// cluster, so leaving them would hand a cluster created later under the
// same name a kubeconfig it did not write, and the directory would grow
// for ever.
func TestDeletingAClusterRemovesItsWebhookFiles(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "gone", "")
	files := []string{
		filepath.Join(s.webhookDir, "gone-token-review.yaml"),
		filepath.Join(s.webhookDir, "gone-authorize.yaml"),
	}
	// Both files must exist the INSTANT CreateCluster answers, written by
	// the handler rather than by the background start: a file a goroutine
	// writes after the response lands in a data directory that may already
	// be going away (CI's Go 1.22 and Windows legs measured it as
	// t.TempDir's "directory not empty"). Asserted immediately, with no
	// poll, because a poll is what let the race through the first time.
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("the webhook file was not written by the create itself: %v", err)
		}
	}
	if rec, _ := eksAs(t, s, "nimbus", http.MethodDelete, "/clusters/gone", ""); rec.Code != 200 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		left := 0
		for _, f := range files {
			if _, err := os.Stat(f); err == nil {
				left++
			}
		}
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d webhook files outlived their cluster", left)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
