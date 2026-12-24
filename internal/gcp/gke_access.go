package gcp

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Asere231/nimbus/internal/authz"
)

// Who may do what inside a GKE cluster.
//
// Until this file a GKE cluster answered `system:masters` for every token,
// so a service account holding only `roles/container.viewer` could exec
// into pods and read secrets -- measured with gcloud-minted tokens. Now
// each cluster has its own two webhooks, the shape EKS access entries
// already have:
//
//   - TOKEN REVIEW: who the bearer token is. A `ya29.` token Nimbus minted
//     is its service account, a member string is that member, and anything
//     else -- `nimbus-gke-token`, which is what `nimbus gcp kubeconfig`
//     writes -- is still the unrestricted default identity, `system:masters`.
//     A member must hold `container.clusters.get` to be authenticated at
//     all, which is GKE's own rule.
//   - AUTHORIZE: what IAM lets that member do, through the same evaluator
//     every GCP API call goes through. See gke_access_map.go for the
//     mapping. RBAC runs FIRST, so a RoleBinding naming the member's email
//     grants on its own; the webhook only ever adds.
//
// None of it applies without --enforce-iam, like every GCP decision: then
// every token is `system:masters`, exactly as before.

// gkeWebhookPrefix is where a cluster's own webhooks live:
// /_nimbus/gke/{location}/{cluster}/token-review and .../authorize.
// The shared TokenReviewPath, without a location or a cluster, is kept for
// clusters started before this existed; their containers still name it.
const gkeWebhookPrefix = "/_nimbus/gke/"

// gkeWebhookDirInContainer is where every cluster's webhook kubeconfigs
// are mounted: one directory for the engine, a pair of files per cluster.
const gkeWebhookDirInContainer = "/etc/rancher/k3s/nimbus-gke-webhooks"

// gkeWebhookFiles names a cluster's two files. A cluster's name is unique
// only within its location, so the location is part of the name.
func gkeWebhookFiles(location, cluster string) (authn, authz string) {
	stem := location + "-" + cluster
	return stem + "-token-review.yaml", stem + "-authorize.yaml"
}

// gkeAccessWebhookArgs are the k3s arguments that point a cluster at its
// own two files. The caches are one second, not kube-apiserver's minutes:
// a binding removed from the project is meant to stop working, and a
// cached "yes" would keep it working long after the policy said no.
func gkeAccessWebhookArgs(location, cluster string) []string {
	authn, authz := gkeWebhookFiles(location, cluster)
	return []string{
		"--kube-apiserver-arg=--authentication-token-webhook-config-file=" + gkeWebhookDirInContainer + "/" + authn,
		"--kube-apiserver-arg=--authentication-token-webhook-version=v1",
		"--kube-apiserver-arg=--authentication-token-webhook-cache-ttl=1s",
		"--kube-apiserver-arg=--authorization-mode=Node,RBAC,Webhook",
		"--kube-apiserver-arg=--authorization-webhook-config-file=" + gkeWebhookDirInContainer + "/" + authz,
		"--kube-apiserver-arg=--authorization-webhook-version=v1",
		"--kube-apiserver-arg=--authorization-webhook-cache-authorized-ttl=1s",
		"--kube-apiserver-arg=--authorization-webhook-cache-unauthorized-ttl=1s",
	}
}

// prepareGKEWebhooks creates the directory clusters' webhook kubeconfigs
// go in and returns it. Beside the rest of the state with a data
// directory, in a temporary one without: a bind mount needs a real host
// directory either way. Absolute, because Docker refuses a relative
// mount source.
func (s *Server) prepareGKEWebhooks(cfg Config) (string, error) {
	endpoint := cfg.PublicURL
	if endpoint == "" {
		endpoint = "http://host.docker.internal:4703"
	}
	s.gkeWebhookEndpoint = strings.TrimRight(containerReachable(endpoint), "/")

	dir, err := s.filesDir() // this server's own; see core/scratch.go
	if err != nil {
		return "", err
	}
	dir, err = filepath.Abs(filepath.Join(dir, "gke-webhooks"))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	s.gkeWebhookDir = dir
	return dir, nil
}

// writeGKEWebhooks writes a cluster's two kubeconfigs. Called from the
// CREATE handler, synchronously: k3s reads them at startup, and a file
// written by a goroutine nobody waits for can land in a directory that is
// already being removed -- the EKS lesson, measured on CI.
func (s *Server) writeGKEWebhooks(location, cluster string) error {
	if s.gkeWebhookDir == "" {
		return fmt.Errorf("the GKE webhook directory could not be created")
	}
	authn, authz := gkeWebhookFiles(location, cluster)
	base := s.gkeWebhookEndpoint + gkeWebhookPrefix + location + "/" + cluster
	if err := os.WriteFile(filepath.Join(s.gkeWebhookDir, authn),
		[]byte(webhookServerKubeconfig(base+"/token-review")), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.gkeWebhookDir, authz),
		[]byte(webhookServerKubeconfig(base+"/authorize")), 0o644)
}

// removeGKEWebhooks deletes a cluster's files once it is gone, so a later
// cluster of the same name is not started with a stale pair.
func (s *Server) removeGKEWebhooks(location, cluster string) {
	if s.gkeWebhookDir == "" {
		return
	}
	authn, authz := gkeWebhookFiles(location, cluster)
	_ = os.Remove(filepath.Join(s.gkeWebhookDir, authn))
	_ = os.Remove(filepath.Join(s.gkeWebhookDir, authz))
}

// --- serving ---------------------------------------------------------------

// serveGKEWebhook answers a cluster's own token review or authorization
// request. Routed before authorization, like the shared token review: the
// caller is the cluster's API server, which signs nothing.
func (s *Server) serveGKEWebhook(w http.ResponseWriter, r *http.Request) string {
	rest := strings.TrimPrefix(r.URL.Path, gkeWebhookPrefix)
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || r.Method != http.MethodPost {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "no such GKE webhook"})
		return "GKE webhook: not found"
	}
	location, cluster := parts[0], parts[1]
	switch parts[2] {
	case "token-review":
		return s.serveGKETokenReview(w, r, location, cluster)
	case "authorize":
		return s.serveGKEAuthorize(w, r, location, cluster)
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"message": "no such GKE webhook"})
	return "GKE webhook: not found"
}

// clusterResource is what an in-cluster permission is evaluated against:
// the cluster. A project binding covers it, and nothing narrower can,
// because IAM has no notion of a namespace.
func (s *Server) clusterResource(location, cluster string) string {
	return s.clusterLink(location, cluster)
}

func (s *Server) serveGKETokenReview(w http.ResponseWriter, r *http.Request, location, cluster string) string {
	var req tokenReview
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return "token review: bad request"
	}
	if req.APIVersion == "" {
		req.APIVersion = "authentication.k8s.io/v1"
	}
	if req.Kind == "" {
		req.Kind = "TokenReview"
	}
	token := req.Spec.Token
	req.Spec.Token = "" // never echo the token back

	status, why := s.reviewGKEToken(token, location, cluster)
	req.Status = status
	writeJSON(w, http.StatusOK, req)
	return why
}

// reviewGKEToken decides who a token is in this cluster. The second
// result is what the activity feed says about a refusal.
func (s *Server) reviewGKEToken(token, location, cluster string) (*tokenReviewStatus, string) {
	masters := &tokenReviewStatus{
		Authenticated: true,
		User: tokenReviewUser{
			Username: "nimbus", UID: "nimbus",
			Groups: []string{"system:masters", "system:authenticated"},
		},
	}
	if !s.cfg.EnforceIAM {
		return masters, ""
	}
	p := s.principalForToken(token)
	if p.Unrestricted {
		return masters, ""
	}
	refuse := func(why string) (*tokenReviewStatus, string) {
		// No user at all: an empty username in an authenticated review
		// would be an identity, and this is the absence of one.
		return &tokenReviewStatus{Authenticated: false}, "token review refused: " + why
	}
	if p.ID == unknownTokenID {
		return refuse("an access token this Nimbus did not issue (expired, from before a restart, or made up)")
	}
	// GKE's own rule: a member needs container.clusters.get to reach the
	// cluster at all. Without it the API server answers 401, not 403,
	// because the caller is not anybody the cluster knows.
	d := authz.Evaluate(authz.Request{
		Principal: p, Action: "container.clusters.get",
		Resource: s.clusterResource(location, cluster),
	}, s.rulesFor(p.ID))
	if !d.Allowed {
		return refuse(shownCaller(p.ID) + " lacks container.clusters.get on cluster " + cluster + ": " + d.Reason)
	}
	return &tokenReviewStatus{
		Authenticated: true,
		User: tokenReviewUser{
			// The member's EMAIL is its Kubernetes username, which is what
			// a RoleBinding names (`kind: User, name: app@...`), as on
			// real GKE. The full member string rides in the uid, which a
			// SubjectAccessReview carries back to the authorize webhook.
			Username: p.Name,
			UID:      p.ID,
			Groups:   []string{"system:authenticated"},
		},
	}, ""
}

// gkeSAR is the part of a SubjectAccessReview the decision reads.
type gkeSAR struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		ResourceAttributes    *gkeSARResource `json:"resourceAttributes,omitempty"`
		NonResourceAttributes *struct {
			Path string `json:"path"`
			Verb string `json:"verb"`
		} `json:"nonResourceAttributes,omitempty"`
		User   string   `json:"user"`
		UID    string   `json:"uid"`
		Groups []string `json:"groups"`
	} `json:"spec"`
	Status *gkeSARStatus `json:"status,omitempty"`
}

type gkeSARResource struct {
	Namespace   string `json:"namespace"`
	Verb        string `json:"verb"`
	Group       string `json:"group"`
	Resource    string `json:"resource"`
	Subresource string `json:"subresource"`
	Name        string `json:"name"`
}

// gkeSARStatus has no `denied` field on purpose. `denied: true` would
// override RBAC, and GKE documents the two as a union: a RoleBinding the
// member holds must still grant even where IAM does not.
type gkeSARStatus struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

func (s *Server) serveGKEAuthorize(w http.ResponseWriter, r *http.Request, location, cluster string) string {
	var req gkeSAR
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return "authorize: bad request"
	}
	if req.APIVersion == "" {
		req.APIVersion = "authorization.k8s.io/v1"
	}
	if req.Kind == "" {
		req.Kind = "SubjectAccessReview"
	}
	status := s.decideGKE(&req, location, cluster)
	req.Status = &status
	writeJSON(w, http.StatusOK, req)
	// Only a refusal of an IAM MEMBER is news. The cluster's own
	// components (the k3s controller, the cloud controller manager) reach
	// this webhook whenever RBAC does not already cover a request, and a
	// red line for each would bury the refusals somebody is looking for --
	// measured on a live cluster, where those were the first two lines.
	if status.Allowed || !s.cfg.EnforceIAM || gkeMemberOf(req.Spec.UID, req.Spec.User) == "" {
		return ""
	}
	return "in-cluster authorization: not allowed by IAM: " + status.Reason
}

// decideGKE is the IAM half of an in-cluster decision.
func (s *Server) decideGKE(req *gkeSAR, location, cluster string) gkeSARStatus {
	if !s.cfg.EnforceIAM {
		// Every token is system:masters without the flag, so this is not
		// reached for anyone it could matter to. Saying no keeps the
		// webhook from granting anything by itself.
		return gkeSARStatus{Reason: "IAM is not enforced; RBAC alone decides"}
	}
	member := gkeMemberOf(req.Spec.UID, req.Spec.User)
	if member == "" {
		return gkeSARStatus{Reason: req.Spec.User + " is not a Google IAM member, so IAM grants it nothing"}
	}
	if req.Spec.NonResourceAttributes != nil {
		return gkeSARStatus{Reason: "IAM grants no non-resource URL (" +
			req.Spec.NonResourceAttributes.Path + "); Kubernetes' default RBAC covers those"}
	}
	a := req.Spec.ResourceAttributes
	perms := gkePermissionsFor(a)
	what := describeGKESAR(a)
	if len(perms) == 0 {
		return gkeSARStatus{Reason: "no IAM permission covers " + what}
	}
	kind, name, _ := strings.Cut(member, ":")
	p := authz.Principal{ID: member, Name: name, Kind: kind}
	rules := s.rulesFor(member)
	for _, perm := range perms {
		d := authz.Evaluate(authz.Request{
			Principal: p, Action: perm, Resource: s.clusterResource(location, cluster),
			Context: resourceAttributes("container.clusters.get", "", s.clusterPath(location, cluster)),
		}, rules)
		if d.Allowed {
			return gkeSARStatus{Allowed: true, Reason: member + " holds " + perm + " for " + what}
		}
	}
	return gkeSARStatus{Reason: member + " holds no IAM permission " +
		strings.Join(perms, " or ") + " for " + what}
}

// clusterPath is a cluster as resource.name spells it: a zonal one under
// "zones", a regional one under "locations".
func (s *Server) clusterPath(location, cluster string) string {
	scope := "locations"
	if strings.Count(location, "-") == 2 {
		scope = "zones"
	}
	return "projects/" + s.cfg.ProjectID + "/" + scope + "/" + location + "/clusters/" + cluster
}

// gkeMemberOf recovers the IAM member from a SubjectAccessReview. The token
// review put the member in the uid; a request that came some other way
// (an RBAC username typed by hand, impersonation) only has the email, and a
// service account's email says what it is.
func gkeMemberOf(uid, user string) string {
	if isMember(uid) {
		return uid
	}
	if strings.HasSuffix(user, ".gserviceaccount.com") && strings.Contains(user, "@") {
		return "serviceAccount:" + user
	}
	return ""
}

func describeGKESAR(a *gkeSARResource) string {
	if a == nil {
		return "(nothing)"
	}
	res := a.Resource
	if a.Group != "" {
		res += "." + a.Group
	}
	if a.Subresource != "" {
		res += "/" + a.Subresource
	}
	where := "cluster-wide"
	if a.Namespace != "" {
		where = "in " + a.Namespace
	}
	return a.Verb + " " + res + " " + where
}

// webhookServerKubeconfig is the file k3s reads to find a webhook. The
// address is reached from INSIDE the container, which is why it is
// host.docker.internal; see containerReachable.
func webhookServerKubeconfig(server string) string {
	return `apiVersion: v1
kind: Config
clusters:
  - name: nimbus
    cluster:
      server: ` + server + `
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
