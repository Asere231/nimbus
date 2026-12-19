package azure

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// Who may do what inside an AKS cluster.
//
// Until this file every AKS credential was k3s's own admin certificate, so
// a principal holding only the Cluster User Role -- whose whole purpose is
// to fetch a kubeconfig -- was `system:masters` inside, and could read every
// secret. Measured on 2026-12-05: listClusterUserCredential and
// listClusterAdminCredential returned the SAME certificate.
//
// With --enforce-iam each cluster now gets its own two webhooks, the shape
// GKE and EKS already have:
//
//   - TOKEN REVIEW: who an Entra ID access token is. A token Nimbus issued
//     for the AKS server application (6dae42f8-..., the audience every
//     kubelogin mode asks for) and for this tenant is its `oid`. An ARM
//     token, a token for another tenant, or something that is not a JWT is
//     not anybody the cluster knows: 401. The default identity, which ARM
//     treats as unrestricted, is `system:masters` here too.
//   - AUTHORIZE: what Azure RBAC lets that principal do, as DATA actions
//     -- the axis Key Vault's data plane already uses -- mapped from the
//     Kubernetes request exactly as Azure's own webhook, guard, maps it
//     (kubeguard/guard, authz/providers/azure/rbac/checkaccessreqhelper.go):
//     `Microsoft.ContainerService/managedClusters/{group/}{resource}/{verb}`,
//     evaluated at the cluster, or at {cluster}/namespaces/{ns} for a
//     namespaced request.
//
// RBAC runs FIRST (--authorization-mode=Node,RBAC,Webhook) and the webhook
// never answers `denied`, so a RoleBinding still grants on its own. guard
// itself answers `denied: true`, and Microsoft's documentation does not say
// which authorizer AKS consults first -- only that AKS authorizes with "one
// (or both)" of the two models. Letting either grant is NIMBUS's choice,
// made so a cluster's own RoleBindings keep working, and docs/ROADMAP.md
// says so.
//
// The token is NOT verified, exactly as the ARM enforcement point does not
// verify it: Nimbus's Entra tokens are unsigned claims, and the question
// being answered is "would these role assignments work", not "is this
// caller genuine". What IS checked is everything Entra would refuse a
// genuine token for: its audience and its tenant.

const (
	// aksWebhookPrefix is where a cluster's webhooks live:
	// /_nimbus/aks/{stem}/token-review and .../authorize.
	aksWebhookPrefix = "/_nimbus/aks/"
	// aksWebhookDirInContainer is where every cluster's webhook kubeconfigs
	// are mounted: one directory for the engine, a pair of files per cluster.
	aksWebhookDirInContainer = "/etc/rancher/k3s/nimbus-aks-webhooks"
	// aksServerID is the AKS server application: Microsoft's documented
	// token audience "for all supported kubelogin authentication methods
	// when accessing AKS" (learn.microsoft.com/azure/aks/kubelogin-
	// authentication).
	aksServerID = "6dae42f8-4368-4678-94ff-3960e28e3630"
	// aksDataActionPrefix is what every in-cluster data action starts with.
	aksDataActionPrefix = "Microsoft.ContainerService/managedClusters"
)

// aksWebhookStem names a cluster's files and its webhook path. Derived from
// the resource id, lower-cased because ARM resolves ids without regard to
// case, so two clusters of one name in different groups never share it.
func aksWebhookStem(clusterID string) string {
	id := strings.ToLower(strings.TrimRight(clusterID, "/"))
	name := id[strings.LastIndex(id, "/")+1:]
	return docker.SanitiseName(name) + "-" + k3s.StableHex(id, 4)
}

func aksWebhookFiles(stem string) (authn, authz string) {
	return stem + "-token-review.yaml", stem + "-authorize.yaml"
}

// aksAccessWebhookArgs point a cluster at its own two files. The caches are
// one second, not kube-apiserver's minutes: a role assignment removed is
// meant to stop working, and a cached "yes" would keep it working. Azure
// itself documents up to five minutes of propagation; Nimbus is prompter,
// which is the direction a test can rely on.
func aksAccessWebhookArgs(stem string) []string {
	authn, authz := aksWebhookFiles(stem)
	return []string{
		"--kube-apiserver-arg=--authentication-token-webhook-config-file=" + aksWebhookDirInContainer + "/" + authn,
		"--kube-apiserver-arg=--authentication-token-webhook-version=v1",
		"--kube-apiserver-arg=--authentication-token-webhook-cache-ttl=1s",
		"--kube-apiserver-arg=--authorization-mode=Node,RBAC,Webhook",
		"--kube-apiserver-arg=--authorization-webhook-config-file=" + aksWebhookDirInContainer + "/" + authz,
		"--kube-apiserver-arg=--authorization-webhook-version=v1",
		"--kube-apiserver-arg=--authorization-webhook-cache-authorized-ttl=1s",
		"--kube-apiserver-arg=--authorization-webhook-cache-unauthorized-ttl=1s",
	}
}

// containerReachableURL is the address a cluster's API server, INSIDE its
// container, uses to reach Nimbus: localhost there is the container.
// host.docker.internal resolves on every Docker (Nimbus passes
// --add-host host.docker.internal:host-gateway to every container) and has
// been in the Nimbus certificate's SANs since Milestone 2, so TLS still
// verifies.
func containerReachableURL(u string) string {
	u = strings.Replace(u, "://localhost", "://host.docker.internal", 1)
	return strings.Replace(u, "://127.0.0.1", "://host.docker.internal", 1)
}

// prepareAKSWebhooks creates the directory clusters' webhook kubeconfigs go
// in and reads the CA they embed. Beside the rest of the state with a data
// directory, in a temporary one without: a bind mount needs a real host
// directory either way, and Docker refuses a relative one.
func (s *Server) prepareAKSWebhooks() error {
	// The CA is only NAMED here and read when a cluster is created: the
	// certificates are issued after the clouds are constructed (their DNS
	// names come from here), so on a fresh home the file does not exist yet
	// -- the same reason AWS's pod identity webhook reads its caBundle late.
	if s.cfg.CAFile == "" {
		return fmt.Errorf("no CA file is configured, so a cluster's API server could not verify Nimbus")
	}
	// Without --persist, this server's own scratch directory: a fixed name
	// under the system temp directory was shared by every Nimbus on the
	// machine, so a cluster deleted in one removed the kubeconfigs another's
	// same-named cluster had mounted. See core/scratch.go. Made here rather
	// than in New, the only place that needs it, so a server without
	// --enforce-iam leaves no directory behind.
	dir := s.cfg.DataDir
	if dir == "" {
		scratch, err := core.ScratchDir("azure")
		if err != nil {
			return err
		}
		s.scratch, dir = scratch, scratch
	}
	dir, err := filepath.Abs(filepath.Join(dir, "aks-webhooks"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	s.aksWebhookDir = dir
	return nil
}

// writeAKSWebhooks writes a cluster's two kubeconfigs. Called from the
// CREATE, synchronously: k3s reads them at startup, and a file written by a
// goroutine nobody waits for can land in a directory that is already being
// removed -- the EKS lesson, measured on CI.
func (s *Server) writeAKSWebhooks(clusterID string) error {
	if s.aksWebhookDir == "" {
		return fmt.Errorf("the AKS webhook directory is not available: %v", s.aksWebhookErr)
	}
	ca, err := os.ReadFile(s.cfg.CAFile)
	if err != nil {
		return fmt.Errorf("reading the Nimbus CA: %w", err)
	}
	stem := aksWebhookStem(clusterID)
	authn, authz := aksWebhookFiles(stem)
	base := containerReachableURL(s.cfg.PublicURL) + aksWebhookPrefix + stem
	if err := os.WriteFile(filepath.Join(s.aksWebhookDir, authn),
		[]byte(aksWebhookKubeconfig(base+"/token-review", ca)), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.aksWebhookDir, authz),
		[]byte(aksWebhookKubeconfig(base+"/authorize", ca)), 0o644)
}

// aksHasWebhooks reports whether a cluster was created with its own pair --
// with --enforce-iam, after this existed. A cluster without them is started
// exactly as before.
func (s *Server) aksHasWebhooks(clusterID string) bool {
	if s.aksWebhookDir == "" {
		return false
	}
	authn, _ := aksWebhookFiles(aksWebhookStem(clusterID))
	_, err := os.Stat(filepath.Join(s.aksWebhookDir, authn))
	return err == nil
}

// removeAKSWebhooks deletes a cluster's files once it is gone, so a later
// cluster of the same name is not started with a stale pair.
func (s *Server) removeAKSWebhooks(clusterID string) {
	if s.aksWebhookDir == "" {
		return
	}
	authn, authz := aksWebhookFiles(aksWebhookStem(clusterID))
	_ = os.Remove(filepath.Join(s.aksWebhookDir, authn))
	_ = os.Remove(filepath.Join(s.aksWebhookDir, authz))
}

// aksWebhookKubeconfig is the file k3s reads to find a webhook. Over TLS,
// with the Nimbus CA embedded, so the API server verifies who it is asking.
func aksWebhookKubeconfig(server string, ca []byte) string {
	return `apiVersion: v1
kind: Config
clusters:
  - name: nimbus
    cluster:
      server: ` + server + `
      certificate-authority-data: ` + base64.StdEncoding.EncodeToString(ca) + `
users:
  - name: nimbus
current-context: nimbus
contexts:
  - name: nimbus
    context:
      cluster: nimbus
      user: nimbus
`
}

// --- serving ---------------------------------------------------------------

// serveAKSWebhook answers a cluster's own token review or authorization
// request. Routed BEFORE the ARM enforcement point: the caller is the
// cluster's API server, which carries no Entra token.
func (s *Server) serveAKSWebhook(w http.ResponseWriter, r *http.Request) string {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, aksWebhookPrefix), "/")
	clusterID := ""
	if len(parts) == 2 && r.Method == http.MethodPost {
		clusterID = s.aksClusterForStem(parts[0])
	}
	if clusterID == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "no such AKS webhook"})
		return "AKS webhook: not found"
	}
	switch parts[1] {
	case "token-review":
		return s.serveAKSTokenReview(w, r)
	case "authorize":
		return s.serveAKSAuthorize(w, r, clusterID)
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"message": "no such AKS webhook"})
	return "AKS webhook: not found"
}

// aksClusterForStem finds the cluster a webhook path names.
func (s *Server) aksClusterForStem(stem string) string {
	for _, res := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeManagedCluster) }) {
		if aksWebhookStem(res.ID) == stem {
			return res.ID
		}
	}
	return ""
}

type aksTokenReview struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
	Spec       struct {
		Token     string   `json:"token,omitempty"`
		Audiences []string `json:"audiences,omitempty"`
	} `json:"spec"`
	Status *aksTokenStatus `json:"status,omitempty"`
}

type aksTokenStatus struct {
	Authenticated bool           `json:"authenticated"`
	User          *aksReviewUser `json:"user,omitempty"`
	Error         string         `json:"error,omitempty"`
}

type aksReviewUser struct {
	Username string   `json:"username"`
	UID      string   `json:"uid"`
	Groups   []string `json:"groups"`
}

func (s *Server) serveAKSTokenReview(w http.ResponseWriter, r *http.Request) string {
	var req aksTokenReview
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return "token review: bad request"
	}
	// The API server says nothing useful when these are not echoed.
	if req.APIVersion == "" {
		req.APIVersion = "authentication.k8s.io/v1"
	}
	if req.Kind == "" {
		req.Kind = "TokenReview"
	}
	token := req.Spec.Token
	req.Spec.Token = "" // never echo the token back
	status, why := s.reviewAKSToken(token)
	req.Status = status
	writeJSON(w, http.StatusOK, req)
	return why
}

// reviewAKSToken decides who a token is inside a cluster. The second
// result is what the activity feed says about a refusal.
func (s *Server) reviewAKSToken(token string) (*aksTokenStatus, string) {
	masters := &aksTokenStatus{Authenticated: true, User: &aksReviewUser{
		Username: "nimbus", UID: DefaultObjectID,
		Groups: []string{"system:masters", "system:authenticated"},
	}}
	if !s.cfg.EnforceIAM {
		return masters, ""
	}
	refuse := func(why string) (*aksTokenStatus, string) {
		// No user at all: an empty username in an authenticated review
		// would be an identity, and this is the absence of one.
		return &aksTokenStatus{Authenticated: false, Error: why}, "AKS token review refused: " + why
	}
	claims := jwtClaims(token)
	if claims == nil {
		return refuse("the bearer token is not an Entra ID access token")
	}
	if tid := str(claims["tid"]); !eq(tid, s.cfg.TenantID) {
		return refuse(fmt.Sprintf("the token is for tenant %q, not this cluster's tenant %s", tid, s.cfg.TenantID))
	}
	// Entra's audience check. A v2 token for scope `{app}/.default` has
	// the app id as its audience, which is what the token endpoint issues.
	// Until 2026-12-05 it issued `{app}/`, and az caches a token for up to
	// an hour, so the slashed spelling is still the AKS server.
	if aud := str(claims["aud"]); !eq(strings.TrimSuffix(aud, "/"), aksServerID) {
		return refuse(fmt.Sprintf("the token's audience is %q, not the AKS server application %s "+
			"(ask for one with: az account get-access-token --resource %s)", aud, aksServerID, aksServerID))
	}
	oid := strings.ToLower(str(claims["oid"]))
	if oid == "" {
		return refuse("the token carries no oid")
	}
	if s.isDefaultIdentity(oid) {
		return masters, ""
	}
	return &aksTokenStatus{Authenticated: true, User: &aksReviewUser{
		// The oid is both the username and the uid. A RoleBinding names
		// a principal by it, and the uid travels back to the authorize
		// webhook in the SubjectAccessReview.
		Username: oid, UID: oid, Groups: []string{"system:authenticated"},
	}}, ""
}

// isDefaultIdentity is resolvePrincipal's rule for the unrestricted
// credential, for an oid already in hand.
func (s *Server) isDefaultIdentity(oid string) bool {
	return eq(oid, DefaultObjectID) || eq(oid, principalFromClientID(s.cfg.ClientID))
}

// sarResource is a SubjectAccessReview's resourceAttributes.
type sarResource struct {
	Namespace   string `json:"namespace"`
	Verb        string `json:"verb"`
	Group       string `json:"group"`
	Resource    string `json:"resource"`
	Subresource string `json:"subresource"`
	Name        string `json:"name"`
}

type aksSARDoc struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
	Spec       struct {
		ResourceAttributes    *sarResource `json:"resourceAttributes,omitempty"`
		NonResourceAttributes *struct {
			Path string `json:"path"`
			Verb string `json:"verb"`
		} `json:"nonResourceAttributes,omitempty"`
		User   string              `json:"user"`
		UID    string              `json:"uid"`
		Groups []string            `json:"groups"`
		Extra  map[string][]string `json:"extra,omitempty"`
	} `json:"spec"`
	Status *aksSARStatus `json:"status,omitempty"`
}

// aksSARStatus has no `denied` field on purpose: `denied: true` would
// override a RoleBinding. See the top of this file.
type aksSARStatus struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

func (s *Server) serveAKSAuthorize(w http.ResponseWriter, r *http.Request, clusterID string) string {
	var req aksSARDoc
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return "authorize: bad request"
	}
	if req.APIVersion == "" {
		req.APIVersion = "authorization.k8s.io/v1"
	}
	if req.Kind == "" {
		req.Kind = "SubjectAccessReview"
	}
	status, principal := s.decideAKS(&req, clusterID)
	req.Status = &status
	writeJSON(w, http.StatusOK, req)
	// Only a refusal of an Azure PRINCIPAL is news. The cluster's own
	// components reach this webhook whenever RBAC does not already cover
	// a request, and a red line for each would bury the refusals somebody
	// is looking for -- the GKE measurement.
	if status.Allowed || principal == "" {
		return ""
	}
	return "in-cluster authorization: not allowed by Azure RBAC: " + status.Reason
}

// decideAKS is the Azure RBAC half of an in-cluster decision. The second
// result is the principal decided about, empty when there was none.
func (s *Server) decideAKS(req *aksSARDoc, clusterID string) (aksSARStatus, string) {
	if !s.cfg.EnforceIAM {
		return aksSARStatus{Reason: "Azure RBAC is not enforced; Kubernetes RBAC alone decides"}, ""
	}
	// guard's own rule: it has no opinion on a system: user.
	if strings.HasPrefix(strings.ToLower(req.Spec.User), "system:") {
		return aksSARStatus{Reason: "Azure does not have opinion for this user."}, ""
	}
	oid := strings.ToLower(req.Spec.UID)
	if !looksLikeGUID(oid) {
		oid = strings.ToLower(req.Spec.User)
	}
	if !looksLikeGUID(oid) {
		return aksSARStatus{Reason: req.Spec.User + " is not an Entra ID principal, so Azure RBAC grants it nothing"}, ""
	}
	if s.isDefaultIdentity(oid) {
		return aksSARStatus{Allowed: true, Reason: "the default identity is unrestricted"}, oid
	}

	var action, what, scope string
	scope = clusterID
	if nr := req.Spec.NonResourceAttributes; nr != nil {
		action = aksNonResourceAction(nr.Path, nr.Verb)
		what = nr.Verb + " " + nr.Path
	} else if a := req.Spec.ResourceAttributes; a != nil {
		var ok bool
		if action, ok = aksDataAction(a); !ok {
			return aksSARStatus{Reason: "no Azure data action covers " + describeAKSSAR(a)}, oid
		}
		what = describeAKSSAR(a)
		if a.Namespace != "" {
			scope = clusterID + "/namespaces/" + a.Namespace
		}
	} else {
		return aksSARStatus{Reason: "the review names nothing to authorize"}, oid
	}

	p := s.principalFor(oid)
	d := authz.Evaluate(authz.Request{
		Principal: p, Action: action, Resource: scope,
		// The DATA axis: an AKS role's in-cluster powers are its
		// dataActions, and a Contributor's Actions ["*"] grants none.
		Context: map[string]string{PlaneKey: DataPlane},
	}, s.rulesFor(oid))
	if d.Allowed {
		return aksSARStatus{Allowed: true, Reason: fmt.Sprintf("allowed by Azure RBAC: %s holds %s at %s for %s",
			oid, action, scope, what)}, oid
	}
	return aksSARStatus{Reason: fmt.Sprintf("%s holds no role assignment granting %s at %s (%s): %s",
		oid, action, scope, what, d.Reason)}, oid
}

// aksVerbAction is guard's getActionName: the last part of a data action.
func aksVerbAction(verb string) string {
	switch verb {
	case "get", "list", "watch":
		return "read"
	case "create", "update", "patch":
		return "write"
	case "delete", "deletecollection":
		return "delete"
	case "bind", "escalate", "use", "impersonate":
		return verb + "/action"
	}
	return ""
}

// aksDataAction is the data action a Kubernetes request needs, as guard
// builds it. Only `pods/exec` keeps its subresource; every other one is
// DROPPED, so reading a pod's log needs `pods/read` and port-forwarding
// needs `pods/write` -- which is why the published RBAC Reader can read
// logs. A wildcard request is one guard answers from an operations catalogue
// Nimbus does not have, so it maps to nothing.
func aksDataAction(a *sarResource) (string, bool) {
	if a == nil || a.Verb == "*" || a.Resource == "*" || a.Group == "*" || a.Resource == "" {
		return "", false
	}
	var last string
	if a.Resource == "pods" && a.Subresource == "exec" {
		last = "pods/exec/action"
	} else {
		v := aksVerbAction(a.Verb)
		if v == "" {
			return "", false
		}
		last = a.Resource + "/" + v
	}
	if a.Group != "" {
		return aksDataActionPrefix + "/" + a.Group + "/" + last, true
	}
	return aksDataActionPrefix + "/" + last, true
}

// aksNonResourceAction is guard's mapping for a URL that names no resource:
// /healthz read becomes Microsoft.ContainerService/managedClusters/healthz/read.
func aksNonResourceAction(p, verb string) string {
	return path.Join(aksDataActionPrefix, p, aksVerbAction(verb))
}

func describeAKSSAR(a *sarResource) string {
	res := a.Resource
	if a.Group != "" {
		res = a.Group + "/" + res
	}
	if a.Subresource != "" {
		res += "/" + a.Subresource
	}
	where := "cluster-wide"
	if a.Namespace != "" {
		where = "in namespace " + a.Namespace
	}
	return a.Verb + " " + res + " " + where
}

// --- the scope a namespace-limited role is assigned at -------------------

// isClusterNamespaceScope reports whether a role assignment is being made
// at {cluster}/namespaces/{ns} of a cluster that exists. That scope names a
// Kubernetes namespace rather than an ARM resource, so nothing is stored
// there and the usual "the parent must exist" rule cannot apply to it.
func (s *Server) isClusterNamespaceScope(t target) bool {
	if !eq(t.Type, typeRoleAssignment) {
		return false
	}
	scope := strings.TrimRight(t.ParentID, "/")
	i := strings.LastIndex(strings.ToLower(scope), "/namespaces/")
	if i < 0 || strings.Contains(scope[i+len("/namespaces/"):], "/") || strings.HasSuffix(scope, "/namespaces") {
		return false
	}
	res, err := s.store.Get(scope[:i])
	return err == nil && eq(res.Type, typeManagedCluster)
}

// --- the user credential -------------------------------------------------

// aksUsesAzureRBAC reports whether a cluster's user credential is the
// Entra ID one: the cluster asks for Azure RBAC, and this Nimbus enforces.
// Both, so nothing changes for a configuration that says nothing about
// either -- azure-aks and every other example keep their certificate.
func (s *Server) aksUsesAzureRBAC(body map[string]any) bool {
	if !s.cfg.EnforceIAM {
		return false
	}
	props, _ := body["properties"].(map[string]any)
	aad, _ := props["aadProfile"].(map[string]any)
	on, _ := aad["enableAzureRBAC"].(bool)
	return on
}

// aksExecKubeconfig is the user credential of an Azure RBAC cluster: no
// client certificate, and an exec plugin that asks kubelogin for a token for
// the AKS server application -- the format AKS has returned since Kubernetes
// 1.24.
//
// `--login azurecli`, not the `devicecode` real AKS writes and
// `kubelogin convert-kubeconfig -l azurecli` then replaces. Device code
// would send whoever runs it to login.microsoftonline.com, and Nimbus never
// points a client at a real cloud endpoint; azurecli asks `az`, which a
// registered Nimbus cloud answers. It is exactly what the documented
// conversion produces, so a person following Microsoft's instructions ends
// up with the same file.
func aksExecKubeconfig(cl *k3s.Cluster, resourceGroup string) []byte {
	user := "clusterUser_" + resourceGroup + "_" + cl.Name
	return []byte(fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: %[1]s
  cluster:
    server: https://127.0.0.1:%[2]d
    certificate-authority-data: %[3]s
contexts:
- name: %[1]s
  context:
    cluster: %[1]s
    user: %[4]s
current-context: %[1]s
users:
- name: %[4]s
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: kubelogin
      args:
      - get-token
      - --login
      - azurecli
      - --server-id
      - %[5]s
      env: null
      interactiveMode: IfAvailable
      provideClusterInfo: false
`, cl.Name, cl.Port, base64.StdEncoding.EncodeToString(cl.CA), user, aksServerID))
}

// jwtClaims decodes the claims of a bearer JWT, nil when it is not one.
// Nothing is verified -- see objectIDFromToken.
func jwtClaims(token string) map[string]any {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims map[string]any
	if json.Unmarshal(payload, &claims) != nil {
		return nil
	}
	return claims
}
