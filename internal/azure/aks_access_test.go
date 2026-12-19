package azure

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// AKS in-cluster authorization: each cluster's own token-review and
// authorize webhooks, deciding with Azure RBAC's data actions the way
// Azure's own webhook (guard) does. See aks_access.go.

const (
	aksRG        = "/resourceGroups/rg-aks"
	aksClusterID = "/subscriptions/" + DefaultSubscriptionID + aksRG +
		"/providers/Microsoft.ContainerService/managedClusters/demo"

	aksAdmin    = "aaaaaaaa-0000-0000-0000-000000000001" // RBAC Cluster Admin at the cluster
	aksReader   = "aaaaaaaa-0000-0000-0000-000000000002" // RBAC Reader at the cluster
	aksNSWriter = "aaaaaaaa-0000-0000-0000-000000000003" // RBAC Writer at namespaces/team-a
	aksNobody   = "aaaaaaaa-0000-0000-0000-000000000004" // nothing at all
	aksCredOnly = "aaaaaaaa-0000-0000-0000-000000000005" // Cluster Admin Role: ARM only
	aksRBACAdm  = "aaaaaaaa-0000-0000-0000-000000000006" // RBAC Admin at the cluster

	roleRBACClusterAdmin = "b1ff04bb-8a4e-4dc4-8eb5-8693973ce19b"
	roleRBACAdmin        = "3498e952-d568-435e-9b2c-8d77e338d7f7"
	roleRBACReader       = "7f6c6a51-bcf8-42ba-9220-52d62157d7db"
	roleRBACWriter       = "a7ffa36f-339b-4b5c-8bdf-e2c188b2c0eb"
	roleClusterAdminRole = "0ab0b1a8-8aac-4efd-b8c2-3ee1fb270be8"
	roleClusterUserRole  = "4abbcc35-e782-43d8-92c5-2d3f1bd2253f"
)

// newAKSAccessServer is an enforcing server with a data directory and a CA
// file (the webhook kubeconfigs embed it), a Fake Docker, and one cluster.
func newAKSAccessServer(t *testing.T, enforce bool) (*httptest.Server, *Server, *docker.Fake) {
	t.Helper()
	ca := filepath.Join(t.TempDir(), "nimbus-ca.pem")
	if err := os.WriteFile(ca, []byte(fakeCA), 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	srv, _ := newTestServerWith(t, func(c *Config) {
		c.EnforceIAM = enforce
		c.DataDir = dataDir
		c.CAFile = ca
		c.ClusterTimeout = 2 * time.Second
	})
	az := serverOf(t, srv)
	f := docker.NewFakeFor(t)
	f.Images[az.cfg.K3sImage] = true
	f.ExecOutput["cat "+k3s.AdminCertPath] = []byte(fakeCert)
	f.ExecOutput["cat "+k3s.AdminKeyPath] = []byte(fakeKey)
	f.ExecOutput["cat "+k3s.ServerCAPath] = []byte(fakeCA)
	f.ExecOutput["cat /var/lib/rancher/k3s/server/node-token"] = []byte("K10::node-token\n")
	az.useDocker(f)

	do(t, srv, http.MethodPut, sub+aksRG, map[string]any{"location": "eastus"})
	if code, body := do(t, srv, http.MethodPut, aksClusterID, aksBody(1)); code >= 300 {
		t.Fatalf("creating the cluster: %d %v", code, body)
	}
	return srv, az, f
}

// aksHookPath is the cluster's own webhook path.
func aksHookPath(az *Server, kind string) string {
	return aksWebhookPrefix + aksWebhookStem(aksClusterID) + "/" + kind
}

// aksToken asks the token endpoint for a token, as az does.
func aksToken(t *testing.T, srv *httptest.Server, clientID, scope string) string {
	t.Helper()
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID},
		"client_secret": {"nimbus"}, "scope": {scope}}
	res, err := srv.Client().PostForm(srv.URL+"/"+DefaultTenantID+"/oauth2/v2.0/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	tok, _ := out["access_token"].(string)
	if tok == "" {
		t.Fatalf("no token: %v", out)
	}
	return tok
}

func aksScope() string { return aksServerID + "/.default" }

func postAKSHook(t *testing.T, srv *httptest.Server, path string, doc any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(doc)
	res, err := srv.Client().Post(srv.URL+path, "application/json", strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("POST %s: %d", path, res.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// reviewAKS asks the cluster's token-review webhook about a token.
func reviewAKS(t *testing.T, srv *httptest.Server, az *Server, token string) (bool, map[string]any) {
	t.Helper()
	doc := postAKSHook(t, srv, aksHookPath(az, "token-review"), map[string]any{
		"apiVersion": "authentication.k8s.io/v1", "kind": "TokenReview",
		"spec": map[string]any{"token": token},
	})
	if doc["apiVersion"] != "authentication.k8s.io/v1" || doc["kind"] != "TokenReview" {
		t.Errorf("the review did not echo apiVersion and kind: %v", doc)
	}
	if spec, _ := doc["spec"].(map[string]any); spec != nil && spec["token"] != nil && spec["token"] != "" {
		t.Errorf("the token was echoed back: %v", spec["token"])
	}
	status, _ := doc["status"].(map[string]any)
	if status == nil {
		t.Fatalf("no status: %v", doc)
	}
	user, _ := status["user"].(map[string]any)
	return status["authenticated"] == true, user
}

func aksGroups(user map[string]any) []string {
	var out []string
	gs, _ := user["groups"].([]any)
	for _, g := range gs {
		out = append(out, g.(string))
	}
	return out
}

// aksSAR is a SubjectAccessReview as k3s's API server sends it.
type aksSAR struct {
	user, uid                                          string
	verb, group, resource, sub, namespace, nonResource string
}

func authorizeAKS(t *testing.T, srv *httptest.Server, az *Server, q aksSAR) (bool, string) {
	t.Helper()
	spec := map[string]any{"user": q.user, "uid": q.uid, "groups": []string{"system:authenticated"}}
	if q.nonResource != "" {
		spec["nonResourceAttributes"] = map[string]any{"path": q.nonResource, "verb": q.verb}
	} else {
		spec["resourceAttributes"] = map[string]any{
			"verb": q.verb, "group": q.group, "resource": q.resource,
			"subresource": q.sub, "namespace": q.namespace,
		}
	}
	doc := postAKSHook(t, srv, aksHookPath(az, "authorize"), map[string]any{
		"apiVersion": "authorization.k8s.io/v1", "kind": "SubjectAccessReview", "spec": spec,
	})
	if doc["apiVersion"] != "authorization.k8s.io/v1" || doc["kind"] != "SubjectAccessReview" {
		t.Errorf("the review did not echo apiVersion and kind: %v", doc)
	}
	status, _ := doc["status"].(map[string]any)
	if status == nil {
		t.Fatalf("no status: %v", doc)
	}
	// Never `denied`: that would override a RoleBinding, and RBAC is
	// meant to be able to grant on its own.
	if _, has := status["denied"]; has {
		t.Errorf("the webhook answered `denied`, which overrides RBAC: %v", status)
	}
	reason, _ := status["reason"].(string)
	return status["allowed"] == true, reason
}

// user is what the token review answered for a principal's token, as a SAR
// would carry it.
func aksUser(t *testing.T, srv *httptest.Server, az *Server, oid string) aksSAR {
	t.Helper()
	ok, u := reviewAKS(t, srv, az, aksToken(t, srv, oid, aksScope()))
	if !ok {
		t.Fatalf("%s was not authenticated", oid)
	}
	return aksSAR{user: u["username"].(string), uid: str(u["uid"])}
}

func grantAKS(t *testing.T, srv *httptest.Server) {
	t.Helper()
	assign(t, srv, aksClusterID, roleRBACClusterAdmin, aksAdmin)
	assign(t, srv, aksClusterID, roleRBACReader, aksReader)
	assign(t, srv, aksClusterID+"/namespaces/team-a", roleRBACWriter, aksNSWriter)
	assign(t, srv, aksClusterID, roleClusterAdminRole, aksCredOnly)
	assign(t, srv, aksClusterID, roleRBACAdmin, aksRBACAdm)
}

// --- the role catalogue -----------------------------------------------------

// Transcribed from Microsoft's built-in roles reference (MicrosoftDocs
// azure-docs, articles/role-based-access-control/built-in-roles/
// containers.md, commit 56b41e87, 2026-11-26), the JSON block of each role.
// The data actions are what decides inside a cluster, so they are pinned
// in full: an entry that drifts grants something Azure does not.
func TestTheAKSRolesMatchMicrosoftsDefinitions(t *testing.T) {
	type perms struct{ actions, notActions, dataActions, notDataActions []string }
	mc := "Microsoft.ContainerService/managedClusters/"
	rbacActions := []string{
		"Microsoft.Authorization/*/read",
		"Microsoft.Resources/subscriptions/operationresults/read",
		"Microsoft.Resources/subscriptions/read",
		"Microsoft.Resources/subscriptions/resourceGroups/read",
	}
	want := map[string]perms{
		roleClusterAdminRole: {actions: []string{
			mc + "listClusterAdminCredential/action",
			mc + "accessProfiles/listCredential/action",
			mc + "read",
			mc + "runcommand/action",
		}},
		roleClusterUserRole: {actions: []string{
			mc + "listClusterUserCredential/action",
			mc + "read",
		}},
		roleRBACClusterAdmin: {
			actions:     append(append([]string{}, rbacActions...), mc+"listClusterUserCredential/action"),
			dataActions: []string{"Microsoft.ContainerService/managedClusters/*"},
		},
		roleRBACAdmin: {
			actions:     append(append([]string{}, rbacActions...), mc+"listClusterUserCredential/action"),
			dataActions: []string{"Microsoft.ContainerService/managedClusters/*"},
			notDataActions: []string{
				mc + "resourcequotas/write",
				mc + "resourcequotas/delete",
				mc + "namespaces/write",
				mc + "namespaces/delete",
			},
		},
		roleRBACReader: {actions: rbacActions, dataActions: prefixAll(mc, []string{
			"apps/controllerrevisions/read", "apps/daemonsets/read", "apps/deployments/read",
			"apps/replicasets/read", "apps/statefulsets/read",
			"autoscaling/horizontalpodautoscalers/read", "batch/cronjobs/read", "batch/jobs/read",
			"configmaps/read", "discovery.k8s.io/endpointslices/read", "endpoints/read",
			"events.k8s.io/events/read", "events/read", "extensions/daemonsets/read",
			"extensions/deployments/read", "extensions/ingresses/read",
			"extensions/networkpolicies/read", "extensions/replicasets/read", "limitranges/read",
			"metrics.k8s.io/pods/read", "metrics.k8s.io/nodes/read", "namespaces/read",
			"networking.k8s.io/ingresses/read", "networking.k8s.io/networkpolicies/read",
			"persistentvolumeclaims/read", "pods/read", "policy/poddisruptionbudgets/read",
			"replicationcontrollers/read", "resourcequotas/read", "serviceaccounts/read",
			"services/read",
		})},
		roleRBACWriter: {actions: rbacActions, dataActions: prefixAll(mc, []string{
			"apps/controllerrevisions/read", "apps/daemonsets/*", "apps/deployments/*",
			"apps/replicasets/*", "apps/statefulsets/*", "autoscaling/horizontalpodautoscalers/*",
			"batch/cronjobs/*", "coordination.k8s.io/leases/read",
			"coordination.k8s.io/leases/write", "coordination.k8s.io/leases/delete",
			"discovery.k8s.io/endpointslices/read", "batch/jobs/*", "configmaps/*", "endpoints/*",
			"events.k8s.io/events/read", "events/*", "extensions/daemonsets/*",
			"extensions/deployments/*", "extensions/ingresses/*", "extensions/networkpolicies/*",
			"extensions/replicasets/*", "limitranges/read", "metrics.k8s.io/pods/read",
			"metrics.k8s.io/nodes/read", "namespaces/read", "networking.k8s.io/ingresses/*",
			"networking.k8s.io/networkpolicies/*", "persistentvolumeclaims/*", "pods/*",
			"policy/poddisruptionbudgets/*", "replicationcontrollers/*", "resourcequotas/read",
			"secrets/*", "serviceaccounts/*", "services/*",
		})},
	}
	for guid, w := range want {
		role := roleByGUID(guid)
		if role == nil {
			t.Errorf("role %s is not in the catalogue", guid)
			continue
		}
		// What is SERVED is what is enforced; compare the served document.
		doc := roleDefinitionJSON(*role, "/providers/Microsoft.Authorization/roleDefinitions")
		p := doc["properties"].(map[string]any)["permissions"].([]any)[0].(map[string]any)
		for field, wantList := range map[string][]string{
			"actions": w.actions, "notActions": w.notActions,
			"dataActions": w.dataActions, "notDataActions": w.notDataActions,
		} {
			got := append([]string{}, p[field].([]string)...)
			exp := append([]string{}, wantList...)
			sort.Strings(got)
			sort.Strings(exp)
			if len(got) == 0 && len(exp) == 0 {
				continue
			}
			if !reflect.DeepEqual(got, exp) {
				t.Errorf("%s (%s) %s:\n got %v\nwant %v", role.Name, guid, field, got, exp)
			}
		}
	}
}

func prefixAll(prefix string, in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = prefix + s
	}
	return out
}

// --- namespace scope ---------------------------------------------------------

// ARM accepts a role assignment at {cluster}/namespaces/{ns} -- Microsoft's
// own example -- although no resource lives at that id. It used to 404
// with ParentResourceNotFound.
func TestARoleAssignmentAtAClusterNamespaceIsAccepted(t *testing.T) {
	srv, _, _ := newAKSAccessServer(t, true)
	path := aksClusterID + "/namespaces/team-a/providers/Microsoft.Authorization/roleAssignments/ns-writer"
	body := map[string]any{"properties": map[string]any{
		"roleDefinitionId": "/subscriptions/" + DefaultSubscriptionID +
			"/providers/Microsoft.Authorization/roleDefinitions/" + roleRBACWriter,
		"principalId": aksNSWriter,
	}}
	code, got := do(t, srv, http.MethodPut, path, body)
	if code >= 300 {
		t.Fatalf("a namespace-scoped assignment was refused: %d %v", code, got)
	}
	if s := str(got["properties"].(map[string]any)["scope"]); !strings.EqualFold(s, aksClusterID+"/namespaces/team-a") {
		t.Errorf("the scope is %q", s)
	}
	// A namespace of a cluster that does not exist is still a missing parent.
	missing := strings.Replace(path, "/demo/", "/nope/", 1)
	if code, _ := do(t, srv, http.MethodPut, missing, body); code != 404 {
		t.Errorf("an assignment under a missing cluster answered %d, want 404", code)
	}
	// And the cluster's delete takes it with it.
	do(t, srv, http.MethodDelete, aksClusterID, nil)
	if code, _ := do(t, srv, http.MethodGet, path, nil); code != 404 {
		t.Errorf("the namespace assignment outlived its cluster: %d", code)
	}
}

// --- wiring ------------------------------------------------------------------

func TestAnAKSClusterHasItsOwnWebhookFilesTheMomentItIsCreated(t *testing.T) {
	_, az, _ := newAKSAccessServer(t, true)
	stem := aksWebhookStem(aksClusterID)
	authn, authz := aksWebhookFiles(stem)
	for file, kind := range map[string]string{authn: "/token-review", authz: "/authorize"} {
		b, err := os.ReadFile(filepath.Join(az.aksWebhookDir, file))
		if err != nil {
			t.Fatalf("%s was not written by the create: %v", file, err)
		}
		want := "server: " + containerReachableURL(az.cfg.PublicURL) + aksWebhookPrefix + stem + kind
		if !strings.Contains(string(b), want) {
			t.Errorf("%s does not say %s:\n%s", file, want, b)
		}
		// The API server reaches Nimbus over TLS and must verify it.
		if !strings.Contains(string(b), "certificate-authority-data: "+base64.StdEncoding.EncodeToString([]byte(fakeCA))) {
			t.Errorf("%s does not carry the Nimbus CA:\n%s", file, b)
		}
		if strings.Contains(string(b), "insecure-skip-tls-verify") {
			t.Errorf("%s skips TLS verification:\n%s", file, b)
		}
	}
	if !filepath.IsAbs(az.aksWebhookDir) {
		t.Errorf("the webhook directory %q is relative; Docker refuses a relative mount", az.aksWebhookDir)
	}
}

func TestWithoutEnforcementAnAKSClusterGetsNoWebhooks(t *testing.T) {
	_, az, f := newAKSAccessServer(t, false)
	if az.aksWebhookDir != "" {
		if entries, _ := os.ReadDir(az.aksWebhookDir); len(entries) > 0 {
			t.Errorf("webhook files were written without --enforce-iam: %v", entries)
		}
	}
	opts, ok := aksServerRun(t, f, 2*time.Second)
	if ok && strings.Contains(strings.Join(opts.Args, " "), "authorization-webhook") {
		t.Errorf("a cluster without enforcement was given webhooks:\n%v", opts.Args)
	}
}

// aksServerRun finds the k3s SERVER container a cluster was started with.
func aksServerRun(t *testing.T, f *docker.Fake, wait time.Duration) (docker.RunOptions, bool) {
	t.Helper()
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		for _, c := range f.Containers() {
			if o, ok := f.RunOptionsFor(c.Name); ok && containsArg(o.Args, "server") {
				return o, true
			}
		}
	}
	return docker.RunOptions{}, false
}

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

// The wiring, not the function: the arguments must reach the container
// Docker is asked to run, and the directory must be mounted where they say.
func TestAnAKSClusterIsStartedWithItsOwnWebhooks(t *testing.T) {
	_, az, f := newAKSAccessServer(t, true)
	opts, ok := aksServerRun(t, f, 5*time.Second)
	if !ok {
		t.Fatal("no server container was started")
	}
	args := strings.Join(opts.Args, " ")
	authn, authz := aksWebhookFiles(aksWebhookStem(aksClusterID))
	for _, want := range []string{
		"--authorization-mode=Node,RBAC,Webhook",
		"--authentication-token-webhook-config-file=" + aksWebhookDirInContainer + "/" + authn,
		"--authorization-webhook-config-file=" + aksWebhookDirInContainer + "/" + authz,
		"--authorization-webhook-cache-authorized-ttl=1s",
		"--authorization-webhook-cache-unauthorized-ttl=1s",
		"--authentication-token-webhook-cache-ttl=1s",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("the server was not started with %s:\n%s", want, args)
		}
	}
	if opts.Volumes[az.aksWebhookDir] != aksWebhookDirInContainer {
		t.Errorf("the webhook directory is not mounted: %v", opts.Volumes)
	}
}

func TestDeletingAnAKSClusterRemovesItsWebhookFiles(t *testing.T) {
	srv, az, _ := newAKSAccessServer(t, true)
	authn, authz := aksWebhookFiles(aksWebhookStem(aksClusterID))
	do(t, srv, http.MethodDelete, aksClusterID, nil)
	// Gone the moment the delete answers, with no poll: the GKE lesson.
	for _, f := range []string{authn, authz} {
		if _, err := os.Stat(filepath.Join(az.aksWebhookDir, f)); !os.IsNotExist(err) {
			t.Errorf("%s outlived the delete: %v", f, err)
		}
	}
}

// --- token review --------------------------------------------------------------

func TestAnAKSAudienceTokenIsItsPrincipalInTheCluster(t *testing.T) {
	srv, az, _ := newAKSAccessServer(t, true)
	for _, scope := range []string{aksScope(), aksServerID} {
		ok, u := reviewAKS(t, srv, az, aksToken(t, srv, aksReader, scope))
		if !ok {
			t.Fatalf("a token for the AKS server (%s) was not authenticated", scope)
		}
		if u["username"] != aksReader || u["uid"] != aksReader {
			t.Errorf("username/uid = %v/%v, want the oid %s", u["username"], u["uid"], aksReader)
		}
		if g := aksGroups(u); !reflect.DeepEqual(g, []string{"system:authenticated"}) {
			t.Errorf("groups = %v, want only system:authenticated", g)
		}
	}
}

func TestATokenThatIsNotForAKSIsNotAuthenticated(t *testing.T) {
	srv, az, _ := newAKSAccessServer(t, true)
	cases := map[string]string{
		"an ARM token": aksToken(t, srv, aksAdmin, "https://management.azure.com/.default"),
		"not a jwt":    "nimbus-made-up-token",
		"another tenant": fakeJWT(map[string]any{"oid": aksAdmin, "tid": "99999999-0000-0000-0000-000000000000",
			"aud": aksServerID}),
		"no oid": fakeJWT(map[string]any{"tid": DefaultTenantID, "aud": aksServerID}),
	}
	for name, tok := range cases {
		if ok, u := reviewAKS(t, srv, az, tok); ok {
			t.Errorf("%s was authenticated as %v", name, u)
		}
	}
}

// The default identity is unrestricted in ARM, so it is in the cluster too.
func TestTheDefaultIdentityIsClusterAdminInAKS(t *testing.T) {
	srv, az, _ := newAKSAccessServer(t, true)
	ok, u := reviewAKS(t, srv, az, aksToken(t, srv, DefaultClientID, aksScope()))
	if !ok || !containsArg(aksGroups(u), "system:masters") {
		t.Errorf("the default identity is not system:masters: %v %v", ok, u)
	}
}

// --- authorize -------------------------------------------------------------------

func TestInClusterAccessFollowsTheAzureRole(t *testing.T) {
	srv, az, _ := newAKSAccessServer(t, true)
	grantAKS(t, srv)
	users := map[string]aksSAR{}
	for _, oid := range []string{aksAdmin, aksReader, aksNSWriter, aksNobody, aksCredOnly, aksRBACAdm} {
		users[oid] = aksUser(t, srv, az, oid)
	}
	type q = aksSAR
	cases := []struct {
		who  string
		req  q
		want bool
	}{
		// RBAC Cluster Admin: everything.
		{aksAdmin, q{verb: "list", resource: "pods", namespace: "default"}, true},
		{aksAdmin, q{verb: "create", resource: "configmaps", namespace: "default"}, true},
		{aksAdmin, q{verb: "get", resource: "secrets", namespace: "kube-system"}, true},
		{aksAdmin, q{verb: "create", resource: "pods", sub: "exec", namespace: "default"}, true},
		{aksAdmin, q{verb: "create", group: "rbac.authorization.k8s.io", resource: "clusterroles"}, true},
		{aksAdmin, q{verb: "create", resource: "namespaces"}, true},
		// RBAC Reader: reads, and nothing else.
		{aksReader, q{verb: "list", resource: "pods", namespace: "default"}, true},
		{aksReader, q{verb: "get", group: "apps", resource: "deployments", namespace: "default"}, true},
		{aksReader, q{verb: "list", resource: "secrets", namespace: "default"}, false},
		{aksReader, q{verb: "create", resource: "configmaps", namespace: "default"}, false},
		{aksReader, q{verb: "create", resource: "pods", sub: "exec", namespace: "default"}, false},
		{aksReader, q{verb: "delete", resource: "pods", namespace: "default"}, false},
		// guard keeps only exec's subresource, so a log is pods/read.
		{aksReader, q{verb: "get", resource: "pods", sub: "log", namespace: "default"}, true},
		// RBAC Writer at team-a: there, and nowhere else.
		{aksNSWriter, q{verb: "create", resource: "configmaps", namespace: "team-a"}, true},
		{aksNSWriter, q{verb: "get", resource: "secrets", namespace: "team-a"}, true},
		{aksNSWriter, q{verb: "create", resource: "pods", sub: "exec", namespace: "team-a"}, true},
		{aksNSWriter, q{verb: "create", resource: "configmaps", namespace: "default"}, false},
		{aksNSWriter, q{verb: "list", resource: "pods", namespace: "team-ab"}, false},
		{aksNSWriter, q{verb: "list", resource: "pods"}, false},
		// RBAC Admin: all but namespaces and quotas.
		{aksRBACAdm, q{verb: "create", resource: "secrets", namespace: "default"}, true},
		{aksRBACAdm, q{verb: "create", resource: "namespaces"}, false},
		{aksRBACAdm, q{verb: "get", resource: "namespaces"}, true},
		// Cluster Admin Role is an ARM role: it fetches a kubeconfig and
		// grants nothing inside.
		{aksCredOnly, q{verb: "list", resource: "pods", namespace: "default"}, false},
		// No role at all.
		{aksNobody, q{verb: "list", resource: "pods", namespace: "default"}, false},
		{aksNobody, q{verb: "get", nonResource: "/healthz"}, false},
	}
	for _, c := range cases {
		r := c.req
		r.user, r.uid = users[c.who].user, users[c.who].uid
		got, reason := authorizeAKS(t, srv, az, r)
		if got != c.want {
			t.Errorf("%s %s %s%s/%s in %q: allowed=%v want %v (%s)",
				c.who, r.verb, r.group, r.resource, r.sub, r.namespace, got, c.want, reason)
		}
	}
}

// A refusal names the data action and the scope it was evaluated at.
func TestAnAKSRefusalNamesTheDataActionAndScope(t *testing.T) {
	srv, az, _ := newAKSAccessServer(t, true)
	grantAKS(t, srv)
	u := aksUser(t, srv, az, aksReader)
	u.verb, u.resource, u.namespace = "list", "secrets", "default"
	_, reason := authorizeAKS(t, srv, az, u)
	for _, want := range []string{"Microsoft.ContainerService/managedClusters/secrets/read",
		aksClusterID + "/namespaces/default"} {
		if !strings.Contains(strings.ToLower(reason), strings.ToLower(want)) {
			t.Errorf("the reason does not name %s: %q", want, reason)
		}
	}
}

// guard's mapping, from kubeguard/guard checkaccessreqhelper.go.
func TestAKubernetesRequestMapsToGuardsDataAction(t *testing.T) {
	mc := "Microsoft.ContainerService/managedClusters/"
	cases := []struct {
		r    sarResource
		want string
	}{
		{sarResource{Verb: "get", Resource: "pods"}, mc + "pods/read"},
		{sarResource{Verb: "list", Resource: "pods"}, mc + "pods/read"},
		{sarResource{Verb: "watch", Resource: "pods"}, mc + "pods/read"},
		{sarResource{Verb: "create", Resource: "configmaps"}, mc + "configmaps/write"},
		{sarResource{Verb: "patch", Group: "apps", Resource: "deployments"}, mc + "apps/deployments/write"},
		{sarResource{Verb: "update", Group: "apps", Resource: "deployments", Subresource: "scale"}, mc + "apps/deployments/write"},
		{sarResource{Verb: "deletecollection", Resource: "pods"}, mc + "pods/delete"},
		{sarResource{Verb: "create", Resource: "pods", Subresource: "exec"}, mc + "pods/exec/action"},
		{sarResource{Verb: "get", Resource: "pods", Subresource: "exec"}, mc + "pods/exec/action"},
		{sarResource{Verb: "get", Resource: "pods", Subresource: "log"}, mc + "pods/read"},
		{sarResource{Verb: "create", Resource: "pods", Subresource: "portforward"}, mc + "pods/write"},
		{sarResource{Verb: "bind", Group: "rbac.authorization.k8s.io", Resource: "clusterroles"}, mc + "rbac.authorization.k8s.io/clusterroles/bind/action"},
		{sarResource{Verb: "escalate", Group: "rbac.authorization.k8s.io", Resource: "roles"}, mc + "rbac.authorization.k8s.io/roles/escalate/action"},
		{sarResource{Verb: "impersonate", Resource: "users"}, mc + "users/impersonate/action"},
		{sarResource{Verb: "use", Group: "policy", Resource: "podsecuritypolicies"}, mc + "policy/podsecuritypolicies/use/action"},
	}
	for _, c := range cases {
		got, ok := aksDataAction(&c.r)
		if !ok || got != c.want {
			t.Errorf("%+v -> %q (%v), want %q", c.r, got, ok, c.want)
		}
	}
	if got := aksNonResourceAction("/healthz", "get"); got != mc+"healthz/read" {
		t.Errorf("/healthz get -> %q", got)
	}
	// A verb guard does not know, or a wildcard, maps to nothing.
	for _, r := range []sarResource{{Verb: "frobnicate", Resource: "pods"}, {Verb: "*", Resource: "pods"}, {Verb: "get", Resource: "*"}} {
		if got, ok := aksDataAction(&r); ok {
			t.Errorf("%+v mapped to %q; it should map to nothing", r, got)
		}
	}
}

// The cluster's own components reach the webhook whenever RBAC does not
// cover them; guard has no opinion on a system: user, and neither does
// this. Only a refusal of an Azure principal reaches the activity feed.
func TestOnlyAnAzurePrincipalsRefusalReachesTheActivityFeed(t *testing.T) {
	srv, az, _ := newAKSAccessServer(t, true)
	grantAKS(t, srv)
	u := aksUser(t, srv, az, aksReader)
	feed := func(user, uid string) string {
		b, _ := json.Marshal(map[string]any{"spec": map[string]any{
			"user": user, "uid": uid,
			"resourceAttributes": map[string]any{"verb": "get", "resource": "secrets", "namespace": "default"},
		}})
		req := httptest.NewRequest(http.MethodPost, aksHookPath(az, "authorize"), strings.NewReader(string(b)))
		return az.route(httptest.NewRecorder(), req)
	}
	if got := feed(u.user, u.uid); !strings.Contains(got, "secrets/read") {
		t.Errorf("a refused principal did not reach the feed naming the data action: %q", got)
	}
	if got := feed("system:k3s-controller", ""); got != "" {
		t.Errorf("a cluster component's refusal reached the feed: %q", got)
	}
}

// --- credentials -------------------------------------------------------------------

const aksCredClusterID = "/subscriptions/" + DefaultSubscriptionID + aksRG +
	"/providers/Microsoft.ContainerService/managedClusters/demo-cred"

// credCluster puts a READY cluster straight into the store and the k3s
// registry, with or without Azure RBAC turned on. Written directly rather
// than PUT, as TestKubeconfigIsStableAcrossCalls does: a PUT starts
// background provisioning, which registers its own entry and would race
// the stand-in. These tests are about the credential action.
func credCluster(t *testing.T, az *Server, azureRBAC bool) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"id": aksCredClusterID, "name": "demo-cred", "type": typeManagedCluster,
		"properties": map[string]any{
			"provisioningState": "Succeeded",
			"aadProfile": map[string]any{
				"managed": true, "enableAzureRBAC": azureRBAC, "tenantID": DefaultTenantID,
			},
		},
	})
	az.store.Put(&core.Resource{
		Cloud: "azure", ID: aksCredClusterID, Type: typeManagedCluster, Name: "demo-cred",
		ParentID: sub + aksRG, Backing: "real", Body: body,
	})
	az.k3s.Put(&k3s.Cluster{
		ResourceID: aksCredClusterID, Name: "demo-cred", Container: "c", Port: 6443,
		Kubeconfig: k3s.RenderKubeconfig("demo-cred", 6443, []byte(fakeCA), []byte(fakeCert), []byte(fakeKey)),
	})
}

func kubeconfigOf(t *testing.T, srv *httptest.Server, action string) string {
	t.Helper()
	code, body := do(t, srv, http.MethodPost, aksCredClusterID+"/"+action, nil)
	if code != 200 {
		t.Fatalf("%s: %d %v", action, code, body)
	}
	kcs, _ := body["kubeconfigs"].([]any)
	if len(kcs) == 0 {
		t.Fatalf("%s returned no kubeconfig: %v", action, body)
	}
	raw, _ := base64.StdEncoding.DecodeString(str(kcs[0].(map[string]any)["value"]))
	return string(raw)
}

func TestAnAzureRBACClustersUserCredentialIsAKubeloginExecConfig(t *testing.T) {
	srv, az, _ := newAKSAccessServer(t, true)
	credCluster(t, az, true)

	user := kubeconfigOf(t, srv, "listClusterUserCredential")
	for _, want := range []string{"command: kubelogin", "- get-token", "- --server-id",
		"- " + aksServerID, "- --login", "- azurecli", "client.authentication.k8s.io/v1beta1"} {
		if !strings.Contains(user, want) {
			t.Errorf("the user kubeconfig lacks %q:\n%s", want, user)
		}
	}
	if strings.Contains(user, "client-certificate-data") || strings.Contains(user, "client-key-data") {
		t.Errorf("the user kubeconfig carries the admin certificate:\n%s", user)
	}
	// The certificate is Azure's documented backdoor, and stays.
	if admin := kubeconfigOf(t, srv, "listClusterAdminCredential"); !strings.Contains(admin, "client-certificate-data") {
		t.Errorf("the admin credential lost its certificate:\n%s", admin)
	}
}

func TestWithoutBothConditionsTheUserCredentialIsUnchanged(t *testing.T) {
	for _, c := range []struct {
		name          string
		enforce, rbac bool
	}{
		{"no Azure RBAC", true, false},
		{"no enforcement", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, az, _ := newAKSAccessServer(t, c.enforce)
			credCluster(t, az, c.rbac)
			if user := kubeconfigOf(t, srv, "listClusterUserCredential"); !strings.Contains(user, "client-certificate-data") ||
				strings.Contains(user, "kubelogin") {
				t.Errorf("the user credential changed:\n%s", user)
			}
		})
	}
}
