package gcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// GKE in-cluster authorization: each cluster's own token-review and
// authorize webhooks, deciding with Google IAM. See gke_access.go.

const gkeCluster = "nimbus-gke"

func gkeHookPath(kind string) string {
	return gkeWebhookPrefix + gkeLocation + "/" + gkeCluster + "/" + kind
}

// newGKEAccessServer is a server with a data directory (the webhook files
// go there, never into a shared temp directory) and one cluster.
func newGKEAccessServer(t *testing.T) *Server {
	t.Helper()
	s := newGKETestServer(t)
	must(t, s, http.MethodPost, clusterPath, clusterBody)
	return s
}

// setPolicy replaces the project's IAM policy with these role->members
// bindings, as the unrestricted default identity.
func setPolicy(t *testing.T, s *Server, bindings map[string][]string) {
	t.Helper()
	var list []map[string]any
	for role, members := range bindings {
		list = append(list, map[string]any{"role": role, "members": members})
	}
	body, _ := json.Marshal(map[string]any{"policy": map[string]any{"bindings": list}})
	rec := asMember(t, s, "", http.MethodPost,
		"/v1/projects/"+s.cfg.ProjectID+":setIamPolicy", string(body))
	if rec.Code != 200 {
		t.Fatalf("setting the policy: %d %s", rec.Code, rec.Body)
	}
}

func postHook(t *testing.T, s *Server, path string, doc any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(doc)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("POST %s: %d %s", path, rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// review asks the cluster's token-review webhook about a token.
func review(t *testing.T, s *Server, token string) (authenticated bool, user map[string]any) {
	t.Helper()
	doc := postHook(t, s, gkeHookPath("token-review"), map[string]any{
		"apiVersion": "authentication.k8s.io/v1", "kind": "TokenReview",
		"spec": map[string]any{"token": token},
	})
	if spec, _ := doc["spec"].(map[string]any); spec != nil && spec["token"] != nil && spec["token"] != "" {
		t.Errorf("the token was echoed back: %v", spec["token"])
	}
	status, _ := doc["status"].(map[string]any)
	if status == nil {
		t.Fatalf("no status: %v", doc)
	}
	user, _ = status["user"].(map[string]any)
	return status["authenticated"] == true, user
}

func groupsOf(user map[string]any) []string {
	var out []string
	gs, _ := user["groups"].([]any)
	for _, g := range gs {
		out = append(out, g.(string))
	}
	return out
}

func isMasters(user map[string]any) bool {
	for _, g := range groupsOf(user) {
		if g == "system:masters" {
			return true
		}
	}
	return false
}

// sar is a SubjectAccessReview as the API server sends it, for the user a
// token review produced.
type sar struct {
	user                                          map[string]any
	verb, resource, sub, group, namespace, nonURL string
}

func authorizeGKE(t *testing.T, s *Server, q sar) (allowed bool, reason string) {
	t.Helper()
	spec := map[string]any{
		"user": q.user["username"], "uid": q.user["uid"], "groups": q.user["groups"],
	}
	if q.nonURL != "" {
		spec["nonResourceAttributes"] = map[string]any{"path": q.nonURL, "verb": q.verb}
	} else {
		spec["resourceAttributes"] = map[string]any{
			"namespace": q.namespace, "verb": q.verb, "group": q.group,
			"resource": q.resource, "subresource": q.sub,
		}
	}
	doc := postHook(t, s, gkeHookPath("authorize"), map[string]any{
		"apiVersion": "authorization.k8s.io/v1", "kind": "SubjectAccessReview", "spec": spec,
	})
	if doc["apiVersion"] != "authorization.k8s.io/v1" || doc["kind"] != "SubjectAccessReview" {
		t.Errorf("apiVersion/kind not echoed: %v %v", doc["apiVersion"], doc["kind"])
	}
	status, _ := doc["status"].(map[string]any)
	if status == nil {
		t.Fatalf("no status: %v", doc)
	}
	// denied:true would override RBAC, and GKE documents the two as a
	// union: a RoleBinding must still grant where IAM does not.
	if _, ok := status["denied"]; ok {
		t.Errorf("the webhook said denied (%v); it must only ever say not allowed", status["denied"])
	}
	r, _ := status["reason"].(string)
	return status["allowed"] == true, r
}

const (
	kadmin  = "kadmin"
	kviewer = "kviewer"
	kdev    = "kdev"
	kns     = "kns"
	knone   = "knone"
)

// gkeTokens mints a real token for each role, the way gcloud gets one: a
// key Nimbus issued, exchanged at the OAuth endpoint.
func gkeTokens(t *testing.T, s *Server) map[string]string {
	t.Helper()
	tokens := map[string]string{}
	emails := map[string]string{}
	for _, id := range []string{kadmin, kviewer, kdev, kns, knone} {
		tokens[id], emails[id] = mintedBearer(t, s, id)
	}
	sa := func(id string) []string { return []string{"serviceAccount:" + emails[id]} }
	setPolicy(t, s, map[string][]string{
		"roles/container.admin":         sa(kadmin),
		"roles/container.viewer":        sa(kviewer),
		"roles/container.developer":     sa(kdev),
		"roles/container.clusterViewer": sa(kns),
		// knone holds a role, just none that reaches a cluster.
		"roles/storage.objectViewer": sa(knone),
	})
	return tokens
}

// --- the files and the arguments -----------------------------------------

// The files must exist the INSTANT the create answers -- no poll, which is
// what let the EKS version of this race through -- because k3s reads them
// when its container starts.
func TestAGKEClusterHasItsOwnWebhookFilesTheMomentItIsCreated(t *testing.T) {
	s := newGKEAccessServer(t)
	authn, authz := gkeWebhookFiles(gkeLocation, gkeCluster)
	for file, path := range map[string]string{authn: "/token-review", authz: "/authorize"} {
		b, err := os.ReadFile(filepath.Join(s.gkeWebhookDir, file))
		if err != nil {
			t.Fatalf("%s was not written by the create: %v", file, err)
		}
		want := containerReachable(base) + gkeWebhookPrefix + gkeLocation + "/" + gkeCluster + path
		if !strings.Contains(string(b), "server: "+want) {
			t.Errorf("%s does not point at %s:\n%s", file, want, b)
		}
	}
	if !filepath.IsAbs(s.gkeWebhookDir) {
		t.Errorf("the webhook directory %q is relative; Docker refuses a relative mount", s.gkeWebhookDir)
	}
}

// The wiring, not the function: the arguments must reach the container
// Docker is asked to run, and the directory must be mounted where they say.
func TestAGKEClusterIsStartedWithItsOwnWebhooks(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: base, DataDir: t.TempDir(), ClusterTimeout: 2 * time.Second}, store, bus)
	f := docker.NewFakeFor(t)
	s.UseDocker(f)
	must(t, s, http.MethodPost, clusterPath, clusterBody)

	var opts docker.RunOptions
	found := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !found; {
		// The server is the container started with API-server
		// arguments; an agent has none.
		for _, c := range f.Containers() {
			if o, ok := f.RunOptionsFor(c.Name); ok && strings.Contains(strings.Join(o.Args, " "), "--kube-apiserver-arg") {
				opts, found = o, true
			}
		}
		if !found {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !found {
		t.Fatal("no server container was started")
	}
	args := strings.Join(opts.Args, " ")
	authn, authz := gkeWebhookFiles(gkeLocation, gkeCluster)
	for _, want := range []string{
		"--authorization-mode=Node,RBAC,Webhook",
		"--authentication-token-webhook-config-file=" + gkeWebhookDirInContainer + "/" + authn,
		"--authorization-webhook-config-file=" + gkeWebhookDirInContainer + "/" + authz,
		"--authorization-webhook-cache-authorized-ttl=1s",
		"--authentication-token-webhook-cache-ttl=1s",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("the server was not started with %s:\n%s", want, args)
		}
	}
	if strings.Contains(args, webhookPathInContainer) {
		t.Errorf("a new cluster still names the shared webhook:\n%s", args)
	}
	if opts.Volumes[s.gkeWebhookDir] != gkeWebhookDirInContainer {
		t.Errorf("the webhook directory is not mounted: %v", opts.Volumes)
	}
}

func TestDeletingAGKEClusterRemovesItsWebhookFiles(t *testing.T) {
	s := newGKEAccessServer(t)
	authn, authz := gkeWebhookFiles(gkeLocation, gkeCluster)
	must(t, s, http.MethodDelete, clusterPath+"/"+gkeCluster, "")
	// Gone the moment the delete answers, with no poll: measured, a
	// destroy followed at once by a SIGTERM left them behind while they
	// were removed by the background stop.
	for _, f := range []string{authn, authz} {
		if _, err := os.Stat(filepath.Join(s.gkeWebhookDir, f)); !os.IsNotExist(err) {
			t.Errorf("%s outlived the delete: %v", f, err)
		}
	}
}

// --- token review ----------------------------------------------------------

// Without --enforce-iam nothing changes: every token, of every kind, is a
// cluster administrator, exactly as before.
func TestWithoutEnforcementEveryGKETokenIsStillClusterAdmin(t *testing.T) {
	s := newGKEAccessServer(t)
	tokens := gkeTokens(t, s)
	for _, tok := range []string{tokens[kviewer], tokens[knone], "ya29.made-up",
		"serviceAccount:x@nimbus-local.iam.gserviceaccount.com", NimbusToken} {
		ok, user := review(t, s, tok)
		if !ok || !isMasters(user) {
			t.Errorf("token %.20s... = authenticated %v %v, want system:masters", tok, ok, user)
		}
	}
}

func TestAMintedTokenIsItsServiceAccountInTheCluster(t *testing.T) {
	s := newGKEAccessServer(t)
	tokens := gkeTokens(t, s)
	s.cfg.EnforceIAM = true

	ok, user := review(t, s, tokens[kviewer])
	if !ok {
		t.Fatal("a container.viewer token was refused authentication")
	}
	email := "kviewer@nimbus-local.iam.gserviceaccount.com"
	if user["username"] != email {
		t.Errorf("username = %v, want the email %s -- what a RoleBinding names", user["username"], email)
	}
	if user["uid"] != "serviceAccount:"+email {
		t.Errorf("uid = %v, want the member", user["uid"])
	}
	if got := groupsOf(user); !reflect.DeepEqual(got, []string{"system:authenticated"}) {
		t.Errorf("groups = %v, want only system:authenticated", got)
	}
}

func TestAMemberStringTokenIsThatMemberInTheCluster(t *testing.T) {
	s := newGKEAccessServer(t)
	member := "serviceAccount:ci@nimbus-local.iam.gserviceaccount.com"
	setPolicy(t, s, map[string][]string{"roles/container.viewer": {member}})
	s.cfg.EnforceIAM = true
	ok, user := review(t, s, member)
	if !ok || isMasters(user) || user["uid"] != member {
		t.Errorf("member token = %v %v, want that member, not masters", ok, user)
	}
}

// GKE's rule: a member without container.clusters.get is not anybody the
// cluster knows, so kubectl gets 401.
func TestAMemberWithoutClustersGetIsNotAuthenticated(t *testing.T) {
	s := newGKEAccessServer(t)
	tokens := gkeTokens(t, s)
	s.cfg.EnforceIAM = true
	if ok, user := review(t, s, tokens[knone]); ok {
		t.Errorf("a member with no container role was authenticated as %v", user)
	}
	// And clusterViewer, which holds it, is.
	if ok, _ := review(t, s, tokens[kns]); !ok {
		t.Error("a clusterViewer was refused authentication")
	}
}

// A ya29. token nobody issued must not fall through to the unrestricted
// default -- the GCP twin of the AWS unsigned-request-is-root bug.
func TestAnUnknownMintedTokenIsNotAuthenticatedInTheCluster(t *testing.T) {
	s := newGKEAccessServer(t)
	s.cfg.EnforceIAM = true
	if ok, user := review(t, s, "ya29.never-issued"); ok {
		t.Errorf("an unknown ya29. token was authenticated as %v", user)
	}
}

// What `nimbus gcp kubeconfig` writes stays the admin path.
func TestTheNimbusKubeconfigTokenIsStillClusterAdmin(t *testing.T) {
	s := newGKEAccessServer(t)
	s.cfg.EnforceIAM = true
	ok, user := review(t, s, NimbusToken)
	if !ok || !isMasters(user) {
		t.Errorf("%s = %v %v, want system:masters", NimbusToken, ok, user)
	}
}

// --- authorization ---------------------------------------------------------

func TestInClusterAccessFollowsTheMembersIAMRole(t *testing.T) {
	s := newGKEAccessServer(t)
	tokens := gkeTokens(t, s)
	s.cfg.EnforceIAM = true
	users := map[string]map[string]any{}
	for _, id := range []string{kadmin, kviewer, kdev, kns} {
		ok, u := review(t, s, tokens[id])
		if !ok {
			t.Fatalf("%s was not authenticated", id)
		}
		users[id] = u
	}

	readPods := sar{verb: "get", resource: "pods", namespace: "team-a"}
	listPods := sar{verb: "list", resource: "pods", namespace: "default"}
	watchPods := sar{verb: "watch", resource: "pods", namespace: "default"}
	createCM := sar{verb: "create", resource: "configmaps", namespace: "team-a"}
	execPod := sar{verb: "create", resource: "pods", sub: "exec", namespace: "team-a"}
	readSecret := sar{verb: "get", resource: "secrets", namespace: "team-a"}
	listSecrets := sar{verb: "list", resource: "secrets", namespace: "team-a"}
	logs := sar{verb: "get", resource: "pods", sub: "log", namespace: "team-a"}
	createRole := sar{verb: "create", resource: "rolebindings", group: "rbac.authorization.k8s.io", namespace: "team-a"}
	impersonate := sar{verb: "impersonate", resource: "users"}

	cases := []struct {
		who  string
		q    sar
		want bool
	}{
		// admin: read, write, exec.
		{kadmin, readPods, true}, {kadmin, createCM, true}, {kadmin, execPod, true},
		{kadmin, readSecret, true}, {kadmin, createRole, true}, {kadmin, impersonate, true},
		// viewer: read, and not write, exec, logs or secrets.
		{kviewer, readPods, true}, {kviewer, listPods, true}, {kviewer, watchPods, true},
		{kviewer, createCM, false}, {kviewer, execPod, false}, {kviewer, logs, false},
		{kviewer, readSecret, false}, {kviewer, listSecrets, false}, {kviewer, impersonate, false},
		// developer: workloads and secrets, not RBAC, not impersonation.
		{kdev, createCM, true}, {kdev, execPod, true}, {kdev, readSecret, true}, {kdev, logs, true},
		{kdev, createRole, false}, {kdev, impersonate, false},
		// clusterViewer: nothing in the cluster from IAM -- RBAC grants
		// its namespace, in the API server, before this is asked.
		{kns, readPods, false}, {kns, listPods, false}, {kns, createCM, false},
	}
	for _, c := range cases {
		c.q.user = users[c.who]
		got, reason := authorizeGKE(t, s, c.q)
		if got != c.want {
			t.Errorf("%s %s %s/%s in %q = %v, want %v (%s)",
				c.who, c.q.verb, c.q.resource, c.q.sub, c.q.namespace, got, c.want, reason)
		}
		if reason == "" {
			t.Errorf("%s %s %s: no reason", c.who, c.q.verb, c.q.resource)
		}
	}

	// A refusal names the permission somebody has to grant.
	q := readSecret
	q.user = users[kviewer]
	if _, reason := authorizeGKE(t, s, q); !strings.Contains(reason, "container.secrets.get") {
		t.Errorf("the refusal does not name container.secrets.get: %s", reason)
	}
}

// IAM has no notion of a namespace, so the webhook must answer the same
// thing in every namespace: what scopes a team to one namespace is a
// RoleBinding, which the API server consults FIRST. A webhook that let a
// namespace into the decision would be inventing a grant IAM cannot make.
func TestTheWebhookAnswersAlikeInEveryNamespace(t *testing.T) {
	s := newGKEAccessServer(t)
	tokens := gkeTokens(t, s)
	s.cfg.EnforceIAM = true
	for _, id := range []string{kviewer, kns} {
		_, u := review(t, s, tokens[id])
		for _, verb := range []string{"get", "create"} {
			var first bool
			for i, ns := range []string{"team-a", "default", "kube-system", ""} {
				got, _ := authorizeGKE(t, s, sar{user: u, verb: verb, resource: "pods", namespace: ns})
				if i == 0 {
					first = got
				} else if got != first {
					t.Errorf("%s %s pods: %v in team-a but %v in %q", id, verb, first, got, ns)
				}
			}
		}
	}
}

func TestIAMNeverGrantsANonResourceURL(t *testing.T) {
	s := newGKEAccessServer(t)
	tokens := gkeTokens(t, s)
	s.cfg.EnforceIAM = true
	_, u := review(t, s, tokens[kadmin])
	if got, reason := authorizeGKE(t, s, sar{user: u, verb: "get", nonURL: "/healthz"}); got {
		t.Errorf("IAM granted a non-resource URL: %s", reason)
	}
}

// A caller with no IAM identity -- a user named by hand in kubectl --as, or
// the token review's own masters user -- gets nothing from IAM.
func TestACallerThatIsNotAMemberIsGrantedNothing(t *testing.T) {
	s := newGKEAccessServer(t)
	s.cfg.EnforceIAM = true
	// As a data directory from before such a binding was refused may hold it.
	_ = s.store.Update(s.projectSelfLink(), func(b map[string]any) error {
		b["iamPolicy"] = map[string]any{"bindings": []any{map[string]any{"role": "roles/container.admin", "members": []any{"allUsers"}}}}
		return nil
	})
	for _, u := range []map[string]any{
		{"username": "alice", "uid": "", "groups": []any{"system:authenticated"}},
		{"username": "nimbus", "uid": "nimbus", "groups": []any{"system:masters"}},
	} {
		if got, reason := authorizeGKE(t, s, sar{user: u, verb: "get", resource: "pods"}); got {
			t.Errorf("%v was allowed by IAM: %s", u["username"], reason)
		}
	}
}

func TestWithoutEnforcementTheAuthorizeWebhookGrantsNothingItself(t *testing.T) {
	s := newGKEAccessServer(t)
	tokens := gkeTokens(t, s)
	_, u := review(t, s, tokens[kadmin])
	if got, _ := authorizeGKE(t, s, sar{user: u, verb: "get", resource: "pods"}); got {
		t.Error("with IAM off the webhook granted on its own; every token is masters then")
	}
}

// --- the mapping -------------------------------------------------------------

func TestAKubernetesRequestMapsToGooglesPermission(t *testing.T) {
	for _, c := range []struct {
		verb, resource, sub string
		want                []string
	}{
		{"get", "pods", "", []string{"container.pods.get"}},
		{"list", "configmaps", "", []string{"container.configMaps.list"}},
		{"watch", "pods", "", []string{"container.pods.list"}},
		{"patch", "deployments", "", []string{"container.deployments.update"}},
		{"update", "deployments", "", []string{"container.deployments.update"}},
		{"deletecollection", "pods", "", []string{"container.pods.delete"}},
		{"create", "pods", "exec", []string{"container.pods.exec"}},
		{"get", "pods", "exec", []string{"container.pods.exec"}},
		{"create", "pods", "attach", []string{"container.pods.attach"}},
		{"create", "pods", "portforward", []string{"container.pods.portForward"}},
		{"get", "pods", "log", []string{"container.pods.getLogs"}},
		{"create", "pods", "eviction", []string{"container.pods.evict"}},
		{"get", "pods", "status", []string{"container.pods.getStatus", "container.pods.get"}},
		{"patch", "pods", "status", []string{"container.pods.updateStatus"}},
		{"get", "deployments", "scale", []string{"container.deployments.getScale", "container.deployments.get"}},
		{"update", "deployments", "scale", []string{"container.deployments.updateScale", "container.deployments.update"}},
		{"update", "certificatesigningrequests", "approval", []string{"container.certificateSigningRequests.approve"}},
		{"create", "serviceaccounts", "token", []string{"container.serviceAccounts.createToken"}},
		{"bind", "clusterroles", "", []string{"container.clusterRoles.bind"}},
		{"escalate", "roles", "", []string{"container.roles.escalate"}},
		{"impersonate", "serviceaccounts", "", []string{"container.clusters.impersonate"}},
		{"list", "widgets", "", []string{"container.thirdPartyObjects.list"}},
		// Refused rather than guessed.
		{"bind", "pods", "", nil},
		{"update", "pods", "ephemeralcontainers", nil},
		{"frobnicate", "pods", "", nil},
	} {
		got := gkePermissionsFor(&gkeSARResource{Verb: c.verb, Resource: c.resource, Subresource: c.sub})
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %s/%s = %v, want %v", c.verb, c.resource, c.sub, got, c.want)
		}
	}
}

// The three roles transcribed from Google's lists (docs.cloud.google.com/
// kubernetes-engine/docs/how-to/iam, read 2026-12-04), checked on the
// permissions that decide what a member may do in a cluster.
func TestTheContainerRolesMatchGooglesInClusterLists(t *testing.T) {
	for _, c := range []struct {
		role        string
		has, hasNot []string
	}{
		{"roles/container.viewer",
			[]string{"container.pods.get", "container.pods.list", "container.pods.getStatus",
				"container.clusters.get", "container.clusters.connect", "container.operations.get",
				"container.thirdPartyObjects.list", "container.roles.get"},
			[]string{"container.secrets.get", "container.secrets.list", "container.pods.exec",
				"container.pods.getLogs", "container.configMaps.create", "container.clusters.getCredentials",
				"container.clusters.impersonate"}},
		{"roles/container.clusterViewer",
			[]string{"container.clusters.get", "container.clusters.list", "container.clusters.connect"},
			[]string{"container.pods.get", "container.pods.list", "container.secrets.get"}},
		{"roles/container.developer",
			[]string{"container.secrets.get", "container.secrets.create", "container.pods.exec",
				"container.pods.getLogs", "container.pods.portForward", "container.configMaps.create",
				"container.deployments.rollback", "container.services.proxy", "container.nodes.proxy",
				"container.pods.initialize", "container.roles.get", "container.serviceAccounts.createToken"},
			[]string{"container.roles.create", "container.roleBindings.create", "container.clusterRoles.bind",
				"container.clusters.create", "container.clusters.delete", "container.clusters.getCredentials",
				"container.clusters.impersonate", "container.nodePools.create", "container.operations.get",
				"container.mutatingWebhookConfigurations.create", "container.roles.escalate"}},
		{"roles/container.admin",
			[]string{"container.clusters.impersonate", "container.roles.escalate", "container.secrets.get"},
			nil},
	} {
		for _, p := range c.has {
			if !roleGrants(c.role, p) {
				t.Errorf("%s does not grant %s; Google's list does", c.role, p)
			}
		}
		for _, p := range c.hasNot {
			if roleGrants(c.role, p) {
				t.Errorf("%s grants %s; Google's list does not", c.role, p)
			}
		}
	}
}

// The activity feed hears about a refused IAM member, and not about the
// cluster's own components, which reach the webhook whenever RBAC does not
// already cover them: on a live cluster those were the first lines in it.
func TestOnlyAMembersRefusalReachesTheActivityFeed(t *testing.T) {
	s := newGKEAccessServer(t)
	tokens := gkeTokens(t, s)
	s.cfg.EnforceIAM = true
	_, viewer := review(t, s, tokens[kviewer])
	feed := func(user map[string]any) string {
		body, _ := json.Marshal(map[string]any{"spec": map[string]any{
			"user": user["username"], "uid": user["uid"],
			"resourceAttributes": map[string]any{"verb": "get", "resource": "secrets", "namespace": "default"},
		}})
		req := httptest.NewRequest(http.MethodPost, gkeHookPath("authorize"), strings.NewReader(string(body)))
		return s.serveGKEWebhook(httptest.NewRecorder(), req)
	}
	if got := feed(viewer); !strings.Contains(got, "container.secrets.get") {
		t.Errorf("a refused member did not reach the feed naming the permission: %q", got)
	}
	if got := feed(map[string]any{"username": "system:k3s-controller", "uid": ""}); got != "" {
		t.Errorf("a cluster component's refusal reached the feed: %q", got)
	}
}
