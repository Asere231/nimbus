package aws

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Making `aws eks update-kubeconfig` produce a kubeconfig that works, and
// making the cluster then decide who may do what.
//
// update-kubeconfig writes a kubeconfig whose user runs `aws eks
// get-token`, and that command builds its own bearer token entirely
// client-side: `k8s-aws-v1.` and the base64url of a presigned STS
// GetCallerIdentity URL. Nimbus never sees it being made, so a static
// token file in k3s can never match, and an API server given a bearer
// token it cannot authenticate answers 401 rather than falling back to
// anonymous.
//
// Real EKS solves this with a token authentication webhook -- that is what
// aws-iam-authenticator is -- and so does Nimbus. Each cluster's k3s is
// started pointing at ITS OWN path here, because nothing in the token says
// which cluster it is for: the cluster name rides in the signed
// `x-k8s-aws-id` header, whose value a presigned URL does not carry.
//
// Authentication reads the access key out of the presigned URL's
// X-Amz-Credential and maps it to a principal exactly as every other AWS
// call here is mapped (principal.go) -- the signature is not verified, as
// nowhere else in AWS here, but the token must be shaped like get-token's
// and not stale. The principal then needs an ACCESS ENTRY on the cluster,
// or, on a CONFIG_MAP cluster, has to be the cluster's creator; anyone
// else is refused.
//
// Authorization is a second webhook, after Node and RBAC, as EKS's own
// access-policy authorizer is. RBAC still grants what in-cluster roles
// bind to an entry's kubernetesGroups; the webhook adds what the entry's
// access policies grant (eks_access_policies.go) and never answers an
// explicit deny, so the two are a union, as AWS documents.

// eksWebhookPrefix is where a cluster's webhooks live:
// {prefix}{cluster}/token-review and {prefix}{cluster}/authorize. Not an
// AWS API, so it sits outside the service routing.
const eksWebhookPrefix = "/_nimbus/eks/"

// TokenReviewPath is the SHARED path every cluster used to call before
// access entries existed. A cluster started then (and kept by --persist)
// still calls it, and cannot be told apart from any other cluster there,
// so it is refused with a reason rather than answered as system:masters.
const TokenReviewPath = eksWebhookPrefix + "token-review"

// tokenReview is the slice of the TokenReview object that matters. The
// apiVersion and kind have to be echoed back exactly as sent: the API
// server rejects a response whose apiVersion differs from its request's,
// and the message it logs does not say so.
type tokenReview struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Token string `json:"token"`
	} `json:"spec"`
	Status *tokenReviewStatus `json:"status,omitempty"`
}

type tokenReviewStatus struct {
	Authenticated bool            `json:"authenticated"`
	User          tokenReviewUser `json:"user"`
	Audiences     []string        `json:"audiences,omitempty"`
	Error         string          `json:"error,omitempty"`
}

type tokenReviewUser struct {
	Username string              `json:"username"`
	UID      string              `json:"uid"`
	Groups   []string            `json:"groups"`
	Extra    map[string][]string `json:"extra,omitempty"`
}

// The extra keys aws-iam-authenticator sets. canonicalArn is the IAM
// principal an access entry names, and it is how the authorization webhook
// finds the entry again.
const (
	extraCanonicalArn = "canonicalArn"
	extraArn          = "arn"
	extraAccessKeyID  = "accessKeyId"
)

// tokenMaxAge is how old a get-token token may be. The URL says
// X-Amz-Expires=60, but kubectl caches the ExecCredential for about
// fourteen minutes and keeps sending it; aws-iam-authenticator allows
// fifteen, and so does this.
const tokenMaxAge = 15 * time.Minute

// serveEKSWebhook routes the per-cluster webhook paths and the legacy one.
func (s *Server) serveEKSWebhook(w http.ResponseWriter, r *http.Request) string {
	if r.URL.Path == TokenReviewPath {
		return s.answerTokenReview(w, r, func(*tokenReview) (tokenReviewStatus, string) {
			return refusedReview("this cluster was started before Nimbus had EKS access entries, and asks a " +
				"webhook shared by every cluster, which cannot tell which cluster a token is for; " +
				"recreate the cluster to give it its own")
		})
	}
	rest := strings.TrimPrefix(r.URL.Path, eksWebhookPrefix)
	i := strings.LastIndex(rest, "/")
	if i <= 0 {
		writeJSON(w, 404, map[string]string{"message": "no such EKS webhook: " + r.URL.Path})
		return "eks webhook: not found"
	}
	cluster, what := rest[:i], rest[i+1:]
	switch what {
	case "token-review":
		return s.answerTokenReview(w, r, func(req *tokenReview) (tokenReviewStatus, string) {
			return s.reviewEKSToken(r.Context(), cluster, req.Spec.Token)
		})
	case "authorize":
		return s.serveEKSAuthorize(w, r, cluster)
	}
	writeJSON(w, 404, map[string]string{"message": "no such EKS webhook: " + r.URL.Path})
	return "eks webhook: not found"
}

// answerTokenReview reads a TokenReview, lets decide fill its status, and
// echoes the document back.
func (s *Server) answerTokenReview(w http.ResponseWriter, r *http.Request,
	decide func(*tokenReview) (tokenReviewStatus, string)) string {
	var req tokenReview
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"message": err.Error()})
		return "token review: bad request"
	}
	if req.APIVersion == "" {
		req.APIVersion = "authentication.k8s.io/v1"
	}
	if req.Kind == "" {
		req.Kind = "TokenReview"
	}
	status, note := decide(&req)
	req.Status = &status
	req.Spec.Token = "" // never echo the token back
	writeJSON(w, 200, req)
	return note
}

// refusedReview is an unauthenticated answer with its reason, in the
// status's `error`, which is where the API server logs it from.
func refusedReview(reason string) (tokenReviewStatus, string) {
	return tokenReviewStatus{Error: reason}, "token review refused: " + reason
}

// reviewEKSToken decides who a token is, for one cluster.
func (s *Server) reviewEKSToken(ctx context.Context, cluster, token string) (tokenReviewStatus, string) {
	c, aerr := s.loadEKSCluster(cluster)
	if aerr != nil {
		return refusedReview("there is no EKS cluster " + cluster)
	}
	key, session, reason := accessKeyOfEKSToken(token, time.Now())
	if reason != "" {
		return refusedReview(reason)
	}
	principal := s.principalForKey(key, session)

	if c.mode() == authModeConfigMap {
		// Classic EKS: the creator is mapped to system:masters invisibly,
		// and everyone else through the aws-auth ConfigMap, which is read
		// out of the cluster on every review -- see eks_awsauth.go.
		//
		// The creator is checked FIRST, because its mapping is not in the
		// ConfigMap at all: it is implicit, and it is what makes a cluster
		// reachable before anybody has applied one.
		if c.bootstrapsCreator() && principal == c.CreatorArn {
			return tokenReviewStatus{Authenticated: true, User: tokenReviewUser{
				Username: principal, UID: "aws-iam-authenticator:" + key,
				Groups: []string{"system:masters"},
				Extra:  map[string][]string{extraCanonicalArn: {principal}, extraAccessKeyID: {key}},
			}}, ""
		}
		status, note, decided := s.reviewByConfigMap(ctx, cluster, principal, key)
		if decided {
			return status, note
		}
		return refusedReview(principal + " may not reach " + cluster + ": the cluster is in CONFIG_MAP mode, " +
			"and the aws-auth ConfigMap maps neither it nor its account")
	}

	_, e := s.findAccessEntry(c, principal)
	if e == nil {
		if c.mode() == authModeBoth {
			// The whole reason the middle state exists: both mechanisms
			// decide, which is what lets a cluster migrate without an
			// outage. Access entries are consulted FIRST, because AWS
			// documents them as taking precedence over the ConfigMap --
			// so a principal named in both gets its entry's groups.
			status, note, decided := s.reviewByConfigMap(ctx, cluster, principal, key)
			if decided {
				return status, note
			}
			return refusedReview(principal + " may not reach " + cluster +
				": it has no access entry and the aws-auth ConfigMap maps neither it nor its account")
		}
		return refusedReview(principal + " has no access entry on " + cluster)
	}
	user := tokenReviewUser{
		Username: expandUsername(e.Username, key, s.cfg.AccountID),
		UID:      "aws-iam-authenticator:" + key,
		Groups:   append([]string{}, e.KubernetesGroups...),
		Extra: map[string][]string{
			extraCanonicalArn: {principal},
			extraArn:          {sessionARN(principal, key)},
			extraAccessKeyID:  {key},
		},
	}
	return tokenReviewStatus{Authenticated: true, User: user}, ""
}

// principalForKey is the IAM principal behind an access key, by the same
// rules every other AWS call uses -- an unmapped key is the account root.
//
// The session token says whose key it is when the session has policies of its
// own. They limit what it may do through the AWS API and not who it is, so
// the cluster sees the role.
func (s *Server) principalForKey(key, session string) string {
	if c, ok := s.callerForCredential(key, session); ok {
		return c.ID
	}
	return s.accountARN()
}

// reviewByConfigMap decides a principal from the cluster's aws-auth
// ConfigMap. `decided` is false when the ConfigMap simply does not name
// it, so the caller can say so in the words of its own mode -- a refusal
// naming CONFIG_MAP mode would be wrong in API_AND_CONFIG_MAP, where the
// access entries were consulted too.
//
// A read FAILURE is decided here and refused, rather than falling through
// as "not named": a cluster that cannot be read must not read as a
// cluster that mapped nobody.
func (s *Server) reviewByConfigMap(ctx context.Context, cluster, principal, key string) (tokenReviewStatus, string, bool) {
	mappings, err := s.awsAuth(ctx, cluster)
	if err != nil {
		status, note := refusedReview(principal + " may not reach " + cluster +
			": its aws-auth ConfigMap could not be read: " + err.Error())
		return status, note, true
	}
	m, ok := mappings.lookup(principal)
	if !ok {
		return tokenReviewStatus{}, "", false
	}
	return tokenReviewStatus{Authenticated: true, User: tokenReviewUser{
		Username: expandUsername(m.Username, key, s.cfg.AccountID),
		UID:      "aws-iam-authenticator:" + key,
		Groups:   append([]string{}, m.Groups...),
		Extra:    map[string][]string{extraCanonicalArn: {principal}, extraAccessKeyID: {key}},
	}}, "", true
}

// expandUsername fills the templates an access entry's username may carry.
// Nimbus keeps no session name -- AssumeRole's key is derived from the role
// alone -- so {{SessionName}} is the access key the token was signed with.
func expandUsername(username, key, account string) string {
	username = strings.ReplaceAll(username, "{{SessionName}}", key)
	username = strings.ReplaceAll(username, "{{AccessKeyID}}", key)
	return strings.ReplaceAll(username, "{{AccountID}}", account)
}

// sessionARN is the identity STS would report: an assumed-role ARN for a
// role, the principal itself otherwise.
func sessionARN(principal, key string) string {
	if m := principalARNPattern.FindStringSubmatch(principal); m != nil && m[2] == "role" {
		return defaultUsernameWith(principal, key)
	}
	return principal
}

func defaultUsernameWith(principal, session string) string {
	return strings.ReplaceAll(defaultUsername(principal), "{{SessionName}}", session)
}

// accessKeyOfEKSToken reads the signer's access key out of a get-token
// token, or says why it is not one.
func accessKeyOfEKSToken(token string, now time.Time) (key, session, reason string) {
	const prefix = "k8s-aws-v1."
	if !strings.HasPrefix(token, prefix) {
		return "", "", "the token is not an EKS token: it does not start with " + prefix
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimPrefix(token, prefix), "="))
	if err != nil {
		return "", "", "the token is not base64url: " + err.Error()
	}
	u, err := url.Parse(string(raw))
	if err != nil {
		return "", "", "the token does not hold a URL: " + err.Error()
	}
	host := strings.ToLower(u.Hostname())
	if host != "sts.amazonaws.com" && !(strings.HasPrefix(host, "sts.") && strings.HasSuffix(host, ".amazonaws.com")) {
		return "", "", "the token's URL is not STS: " + host
	}
	q := u.Query()
	if q.Get("Action") != "GetCallerIdentity" {
		return "", "", "the token presigns " + q.Get("Action") + ", not GetCallerIdentity"
	}
	signed := ";" + strings.ToLower(q.Get("X-Amz-SignedHeaders")) + ";"
	if !strings.Contains(signed, ";x-k8s-aws-id;") {
		return "", "", "the token does not sign x-k8s-aws-id, so it names no cluster"
	}
	date, err := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	if err != nil {
		return "", "", "the token's X-Amz-Date is unreadable: " + q.Get("X-Amz-Date")
	}
	if age := now.Sub(date); age > tokenMaxAge || age < -tokenMaxAge {
		return "", "", "the token was signed at " + date.Format(time.RFC3339) + ", outside the 15 minutes it is good for"
	}
	cred := q.Get("X-Amz-Credential")
	key, _, _ = strings.Cut(cred, "/")
	if key == "" {
		return "", "", "the token carries no X-Amz-Credential"
	}
	return key, q.Get("X-Amz-Security-Token"), ""
}

// --- authorization ------------------------------------------------------

type subjectAccessReview struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		ResourceAttributes    *sarAttributes      `json:"resourceAttributes,omitempty"`
		NonResourceAttributes *sarNonResource     `json:"nonResourceAttributes,omitempty"`
		User                  string              `json:"user"`
		Groups                []string            `json:"groups"`
		Extra                 map[string][]string `json:"extra"`
		UID                   string              `json:"uid"`
	} `json:"spec"`
	Status *sarStatus `json:"status,omitempty"`
}

// sarStatus never sets Denied: an explicit deny would override what RBAC
// granted the entry's groups, and access policies and RBAC are a union.
type sarStatus struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

func (s *Server) serveEKSAuthorize(w http.ResponseWriter, r *http.Request, cluster string) string {
	var req subjectAccessReview
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"message": err.Error()})
		return "authorize: bad request"
	}
	if req.APIVersion == "" {
		req.APIVersion = "authorization.k8s.io/v1"
	}
	if req.Kind == "" {
		req.Kind = "SubjectAccessReview"
	}
	allowed, reason := s.authorizeEKS(cluster, &req)
	req.Status = &sarStatus{Allowed: allowed, Reason: reason}
	writeJSON(w, 200, req)
	if allowed {
		return ""
	}
	return "eks authorize " + cluster + ": " + req.Spec.User + " " + describeSAR(&req) + " refused: " + reason
}

func (s *Server) authorizeEKS(cluster string, req *subjectAccessReview) (bool, string) {
	c, aerr := s.loadEKSCluster(cluster)
	if aerr != nil {
		return false, "there is no EKS cluster " + cluster
	}
	arns := req.Spec.Extra[extraCanonicalArn]
	if len(arns) != 1 {
		return false, "no access entry applies: the user was not authenticated by an access entry"
	}
	if c.mode() == authModeConfigMap {
		return false, "the cluster is in CONFIG_MAP mode, where access policies do not apply"
	}
	_, e := s.findAccessEntry(c, arns[0])
	if e == nil {
		return false, arns[0] + " has no access entry on " + cluster
	}
	return e.decide(req.Spec.ResourceAttributes, req.Spec.NonResourceAttributes)
}

func describeSAR(req *subjectAccessReview) string {
	if n := req.Spec.NonResourceAttributes; n != nil {
		return n.Verb + " " + n.Path
	}
	a := req.Spec.ResourceAttributes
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

// --- the configuration files ---------------------------------------------

// webhookDirInContainer is where every cluster's webhook kubeconfigs are
// mounted: one DIRECTORY, mounted once for the engine, holding a pair of
// files per cluster. k3s reads its arguments at startup, so a cluster's
// files are written before its container starts.
const webhookDirInContainer = "/etc/rancher/k3s/nimbus-webhooks"

// writeAccessWebhooks writes a cluster's two webhook kubeconfigs. It is
// called from the CREATE handler, synchronously, and never from the
// background start: a file written by a goroutine nobody waits for lands
// in the data directory after whatever owns that directory may already be
// removing it -- measured as "directory not empty" from t.TempDir's
// cleanup on CI's Go 1.22 and Windows legs, and the same race on a real
// server would be a write into a directory being torn down.
func (s *Server) writeAccessWebhooks(cluster string) error {
	if s.webhookDir == "" {
		return fmt.Errorf("the webhook directory could not be created")
	}
	authn, authz := webhookFiles(cluster)
	if err := os.WriteFile(filepath.Join(s.webhookDir, authn),
		[]byte(webhookKubeconfig(s.webhookEndpoint+eksWebhookPrefix+cluster+"/token-review")), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.webhookDir, authz),
		[]byte(webhookKubeconfig(s.webhookEndpoint+eksWebhookPrefix+cluster+"/authorize")), 0o644)
}

func webhookFiles(cluster string) (authn, authz string) {
	return cluster + "-token-review.yaml", cluster + "-authorize.yaml"
}

// accessWebhookArgs returns the k3s arguments that point at a cluster's
// two webhook files, which writeAccessWebhooks has already written.
//
// The cache TTLs are one second, not the defaults of two and five
// minutes: deleting an access entry is meant to revoke it, and a cached
// "yes" would keep a deleted principal in for minutes after the API said
// it was gone. Kubernetes' own defaults would be faithful to nothing --
// real EKS documents no such delay for access entries.
func accessWebhookArgs(cluster string) []string {
	authn, authz := webhookFiles(cluster)
	return []string{
		"--kube-apiserver-arg=--authentication-token-webhook-config-file=" + webhookDirInContainer + "/" + authn,
		"--kube-apiserver-arg=--authentication-token-webhook-version=v1",
		"--kube-apiserver-arg=--authentication-token-webhook-cache-ttl=1s",
		"--kube-apiserver-arg=--authorization-mode=Node,RBAC,Webhook",
		"--kube-apiserver-arg=--authorization-webhook-config-file=" + webhookDirInContainer + "/" + authz,
		"--kube-apiserver-arg=--authorization-webhook-version=v1",
		"--kube-apiserver-arg=--authorization-webhook-cache-authorized-ttl=1s",
		"--kube-apiserver-arg=--authorization-webhook-cache-unauthorized-ttl=1s",
	}
}

// removeAccessWebhooks deletes a cluster's two webhook files once its
// container is gone, so a cluster created later under the same name is
// not handed a kubeconfig it did not write.
func (s *Server) removeAccessWebhooks(cluster string) {
	if s.webhookDir == "" {
		return
	}
	authn, authz := webhookFiles(cluster)
	_ = os.Remove(filepath.Join(s.webhookDir, authn))
	_ = os.Remove(filepath.Join(s.webhookDir, authz))
}

// webhookKubeconfig is the file k3s reads to find a webhook.
//
// It is a kubeconfig, which is how every Kubernetes webhook is
// configured. The server address has to be reachable FROM THE CONTAINER,
// which is why it is host.docker.internal rather than localhost -- and
// why that name has been in the Nimbus certificate's SANs since
// Milestone 2.
func webhookKubeconfig(server string) string {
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

// marshalTokenReview is used by the tests to build a request the way the
// API server does.
func marshalTokenReview(token string) []byte {
	body, _ := json.Marshal(map[string]any{
		"apiVersion": "authentication.k8s.io/v1",
		"kind":       "TokenReview",
		"spec":       map[string]any{"token": token},
	})
	return body
}

// webhookPathInContainer is where clusters started before access
// entries had the shared kubeconfig mounted. Nothing is started with it
// now; the constant stays so a test can say so.
const webhookPathInContainer = "/etc/rancher/k3s/nimbus-token-webhook.yaml"

// prepareWebhooks works out the address clusters reach Nimbus on and
// creates the directory their webhook kubeconfigs go in, returning it.
//
// It goes next to the rest of Nimbus's state when there is a data
// directory, and in a temporary directory otherwise -- a bind mount needs
// a real directory on the host either way, so this is one of the few
// things that exists on disk even without --persist.
func (s *Server) prepareWebhooks(cfg Config) (string, error) {
	endpoint := cfg.PublicURL
	if endpoint == "" {
		endpoint = "http://host.docker.internal:4702"
	}
	// The cluster reaches Nimbus from inside Docker, where localhost is
	// the container itself.
	endpoint = strings.Replace(endpoint, "localhost", "host.docker.internal", 1)
	endpoint = strings.Replace(endpoint, "127.0.0.1", "host.docker.internal", 1)
	s.webhookEndpoint = strings.TrimRight(endpoint, "/")

	// Without --persist, this server's own scratch directory: a fixed name
	// under the system temp directory was shared by every Nimbus on the
	// machine, so a cluster deleted in one removed the kubeconfigs another's
	// same-named cluster had mounted. See core/scratch.go.
	dir := cfg.DataDir
	if dir == "" {
		dir = s.scratch
	}
	if dir == "" {
		return "", fmt.Errorf("no directory to keep the webhook kubeconfigs in")
	}
	dir = filepath.Join(dir, "eks-webhooks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	s.webhookDir = abs
	return abs, nil
}
