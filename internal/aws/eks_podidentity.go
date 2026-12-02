package aws

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// The EKS Pod Identity Webhook: the convenience half of IRSA.
//
// IRSA works without this. A pod that declares the projected-token volume
// and the environment variables itself gets credentials -- that is what
// `examples/terraform/aws-irsa` did before this file existed, and it
// still works unchanged. What real EKS adds is that you do NOT have to:
// you annotate the SERVICE ACCOUNT with
//
//	eks.amazonaws.com/role-arn: arn:aws:iam::...:role/...
//
// and a mutating admission webhook injects the volume, the mount and the
// environment into every pod that uses it. Copying a real IRSA module
// verbatim needs that, which is why it is here.
//
// # Three ways this differs from the token-review webhook next door
//
// 1. **It must be HTTPS.** Kubernetes refuses a `clientConfig.url` with
//    any other scheme for an admission webhook, where a token webhook's
//    kubeconfig is happily plain HTTP. So it is served on the SECOND AWS
//    listener -- the TLS one that exists for the EKS OIDC issuer -- and
//    the `caBundle` is the Nimbus CA, which the API server is handed in
//    the configuration rather than having to trust beforehand.
//
// 2. **It is registered as an OBJECT IN the cluster**, not as a server
//    argument. A `MutatingWebhookConfiguration` is POSTed through the
//    cluster's own API once it is ready, so unlike the token webhook
//    there is no bind-mounted file and no start-time ordering problem.
//
// 3. **It has to read a resource the request does not carry.** An
//    AdmissionReview carries the POD; the annotation that decides
//    everything is on the SERVICE ACCOUNT. So the handler calls back
//    into the cluster to fetch it -- which is why the cluster's name is
//    in the webhook's URL. One shared path could not know which cluster
//    was asking, and there is nothing in an AdmissionReview that says.

// podIdentityPrefix is the webhook's path. The cluster name follows it.
const podIdentityPrefix = "/_nimbus/eks/pod-identity/"

// Where the projected token is mounted, and what the SDKs read. These are
// real EKS's values, not ours: an SDK looks for the file at exactly this
// path because the webhook has always put it there.
const (
	podIdentityVolume    = "aws-iam-token"
	podIdentityMountPath = "/var/run/secrets/eks.amazonaws.com/serviceaccount"
	podIdentityTokenFile = podIdentityMountPath + "/token"
	// STSAudience is the audience a projected token must carry for
	// sts:AssumeRoleWithWebIdentity to accept it.
	stsAudience = "sts.amazonaws.com"
	// defaultTokenExpiration is 24 hours, as real EKS uses. A pod may ask
	// for less with the token-expiration annotation.
	defaultTokenExpiration = 86400
)

// The annotations real EKS reads off the service account.
const (
	roleARNAnnotation         = "eks.amazonaws.com/role-arn"
	tokenExpirationAnnotation = "eks.amazonaws.com/token-expiration"
	audienceAnnotation        = "eks.amazonaws.com/audience"
)

// admissionReview is the slice of the object that matters. As with
// TokenReview, the apiVersion and kind are echoed back exactly as sent,
// and the request's UID MUST be echoed or the API server discards the
// response without saying why.
type admissionReview struct {
	APIVersion string             `json:"apiVersion"`
	Kind       string             `json:"kind"`
	Request    *admissionRequest  `json:"request,omitempty"`
	Response   *admissionResponse `json:"response,omitempty"`
}

type admissionRequest struct {
	UID       string          `json:"uid"`
	Namespace string          `json:"namespace"`
	Operation string          `json:"operation"`
	Object    json.RawMessage `json:"object"`
}

type admissionResponse struct {
	UID       string `json:"uid"`
	Allowed   bool   `json:"allowed"`
	PatchType string `json:"patchType,omitempty"`
	Patch     []byte `json:"patch,omitempty"`
}

// pod is only as much of a Pod as the patch needs: which containers there
// are, what they already declare, and whether there are volumes to append
// to or a list to create.
type pod struct {
	Spec struct {
		ServiceAccountName string         `json:"serviceAccountName"`
		Volumes            []podVolume    `json:"volumes"`
		Containers         []podContainer `json:"containers"`
		InitContainers     []podContainer `json:"initContainers"`
	} `json:"spec"`
}

type podVolume struct {
	Name string `json:"name"`
}

type podContainer struct {
	Name         string     `json:"name"`
	Env          []podEnv   `json:"env"`
	VolumeMounts []podMount `json:"volumeMounts"`
}

type podEnv struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type podMount struct {
	Name      string `json:"name"`
	MountPath string `json:"mountPath"`
}

// serviceAccount is read back from the cluster for its annotations alone.
type serviceAccount struct {
	Metadata struct {
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
}

// jsonPatchOp is one RFC 6902 operation.
type jsonPatchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// servePodIdentity answers a mutating admission request.
//
// Every failure answers ALLOWED. An admission webhook that refuses stops
// a pod being created, and nothing this webhook does is worth that: the
// injection is a convenience, so a pod that does not get it still runs
// and still works if it declares the variables itself. The registration
// sets failurePolicy: Ignore for the same reason, which covers Nimbus
// being down rather than being confused.
func (s *Server) servePodIdentity(w http.ResponseWriter, r *http.Request) string {
	cluster := strings.TrimPrefix(r.URL.Path, podIdentityPrefix)
	var rev admissionReview
	if err := readJSON(r, &rev); err != nil || rev.Request == nil {
		// No UID to echo, so there is nothing a response could be matched
		// to. 400 is the honest answer and failurePolicy: Ignore makes it
		// harmless.
		writeJSON(w, 400, map[string]string{"message": "not an AdmissionReview"})
		return "pod identity: bad request"
	}
	if rev.APIVersion == "" {
		rev.APIVersion = "admission.k8s.io/v1"
	}
	if rev.Kind == "" {
		rev.Kind = "AdmissionReview"
	}
	uid := rev.Request.UID
	allow := func(note string, patch []byte) string {
		res := &admissionResponse{UID: uid, Allowed: true}
		if len(patch) > 0 {
			res.PatchType = "JSONPatch"
			res.Patch = patch
		}
		writeJSON(w, 200, admissionReview{
			APIVersion: rev.APIVersion, Kind: rev.Kind, Response: res,
		})
		return note
	}

	var p pod
	if err := json.Unmarshal(rev.Request.Object, &p); err != nil {
		return allow("pod identity: unreadable pod", nil)
	}
	sa := p.Spec.ServiceAccountName
	if sa == "" {
		sa = "default"
	}
	ann, err := s.serviceAccountAnnotations(r.Context(), cluster, rev.Request.Namespace, sa)
	if err != nil {
		return allow("pod identity: "+err.Error(), nil)
	}
	role := ann[roleARNAnnotation]
	if role == "" {
		// The ordinary case for most pods, and not a problem: a service
		// account with no annotation is a service account that wants no
		// credentials.
		return allow("", nil)
	}

	ops := podIdentityPatch(&p, role, s.cfg.Region, ann)
	if len(ops) == 0 {
		// Every container already declares what the webhook would have
		// injected, which is what a hand-written IRSA pod spec looks like.
		return allow("pod identity: "+sa+" already configured", nil)
	}
	patch, err := json.Marshal(ops)
	if err != nil {
		return allow("pod identity: "+err.Error(), nil)
	}
	return allow(fmt.Sprintf("pod identity: injected %s for %s/%s", role, rev.Request.Namespace, sa), patch)
}

// podIdentityPatch builds the operations that add the token volume, its
// mount and the environment the SDKs read.
//
// A container that ALREADY declares AWS_ROLE_ARN or
// AWS_WEB_IDENTITY_TOKEN_FILE is skipped, exactly as real EKS skips it.
// That is not defensive tidying: it is the case this repo's own
// aws-irsa example produces, since that pod spec was written before this
// webhook existed and declares both itself. Injecting anyway would give
// it two env vars of the same name, where the one that wins is a detail
// of ordering nobody should have to know.
func podIdentityPatch(p *pod, role, region string, ann map[string]string) []jsonPatchOp {
	audience := stsAudience
	if a := ann[audienceAnnotation]; a != "" {
		audience = a
	}
	expiry := defaultTokenExpiration
	if e := ann[tokenExpirationAnnotation]; e != "" {
		if n, err := strconv.Atoi(e); err == nil && n > 0 {
			expiry = n
		}
	}

	var ops []jsonPatchOp
	// Which containers want it. Done first, because if none do there is no
	// reason to add the volume either -- a volume nothing mounts is a
	// change to a pod spec for no purpose.
	type target struct {
		list string
		i    int
		c    podContainer
	}
	var targets []target
	for i, c := range p.Spec.Containers {
		if containerHasIdentity(c) {
			continue
		}
		targets = append(targets, target{"containers", i, c})
	}
	for i, c := range p.Spec.InitContainers {
		if containerHasIdentity(c) {
			continue
		}
		targets = append(targets, target{"initContainers", i, c})
	}
	if len(targets) == 0 {
		return nil
	}

	// The volume. A JSON Patch "add" to a path that does not exist fails
	// the whole patch, so an absent list has to be CREATED with the one
	// element rather than appended to with "/-".
	vol := map[string]any{
		"name": podIdentityVolume,
		"projected": map[string]any{
			"defaultMode": 420,
			"sources": []any{map[string]any{
				"serviceAccountToken": map[string]any{
					"audience":          audience,
					"expirationSeconds": expiry,
					"path":              "token",
				},
			}},
		},
	}
	if hasVolume(p.Spec.Volumes, podIdentityVolume) {
		// Nothing to add; a pod that already projects this volume is one
		// somebody wrote by hand.
	} else if len(p.Spec.Volumes) == 0 {
		ops = append(ops, jsonPatchOp{Op: "add", Path: "/spec/volumes", Value: []any{vol}})
	} else {
		ops = append(ops, jsonPatchOp{Op: "add", Path: "/spec/volumes/-", Value: vol})
	}

	env := []any{
		map[string]string{"name": "AWS_STS_REGIONAL_ENDPOINTS", "value": "regional"},
		map[string]string{"name": "AWS_DEFAULT_REGION", "value": region},
		map[string]string{"name": "AWS_REGION", "value": region},
		map[string]string{"name": "AWS_ROLE_ARN", "value": role},
		map[string]string{"name": "AWS_WEB_IDENTITY_TOKEN_FILE", "value": podIdentityTokenFile},
	}
	mount := map[string]any{
		"name":      podIdentityVolume,
		"mountPath": podIdentityMountPath,
		"readOnly":  true,
	}
	for _, t := range targets {
		base := fmt.Sprintf("/spec/%s/%d", t.list, t.i)
		if len(t.c.Env) == 0 {
			ops = append(ops, jsonPatchOp{Op: "add", Path: base + "/env", Value: env})
		} else {
			for _, e := range env {
				ops = append(ops, jsonPatchOp{Op: "add", Path: base + "/env/-", Value: e})
			}
		}
		if hasMount(t.c.VolumeMounts, podIdentityVolume) {
			continue
		}
		if len(t.c.VolumeMounts) == 0 {
			ops = append(ops, jsonPatchOp{Op: "add", Path: base + "/volumeMounts", Value: []any{mount}})
		} else {
			ops = append(ops, jsonPatchOp{Op: "add", Path: base + "/volumeMounts/-", Value: mount})
		}
	}
	return ops
}

// containerHasIdentity says whether a container already carries what the
// webhook would inject. Either variable is enough: a pod that names one
// and not the other was written by hand and is not ours to complete.
func containerHasIdentity(c podContainer) bool {
	for _, e := range c.Env {
		if e.Name == "AWS_ROLE_ARN" || e.Name == "AWS_WEB_IDENTITY_TOKEN_FILE" {
			return true
		}
	}
	return false
}

func hasVolume(vs []podVolume, name string) bool {
	for _, v := range vs {
		if v.Name == name {
			return true
		}
	}
	return false
}

func hasMount(ms []podMount, name string) bool {
	for _, m := range ms {
		if m.Name == name {
			return true
		}
	}
	return false
}

// serviceAccountAnnotations reads a service account out of the cluster the
// request came from.
func (s *Server) serviceAccountAnnotations(ctx context.Context, cluster, namespace, name string) (map[string]string, error) {
	if namespace == "" {
		namespace = "default"
	}
	cl := s.clusterByName(cluster)
	if cl == nil {
		return nil, fmt.Errorf("no cluster %q", cluster)
	}
	client := s.k3s.APIClient(cl)
	if client == nil {
		return nil, fmt.Errorf("cluster %q is not ready", cluster)
	}
	url := fmt.Sprintf("https://127.0.0.1:%d/api/v1/namespaces/%s/serviceaccounts/%s", cl.Port, namespace, name)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("service account %s/%s: %s", namespace, name, res.Status)
	}
	var sa serviceAccount
	if err := json.NewDecoder(res.Body).Decode(&sa); err != nil {
		return nil, err
	}
	return sa.Metadata.Annotations, nil
}

// clusterByName finds the k3s cluster behind an EKS cluster name.
func (s *Server) clusterByName(name string) *k3s.Cluster {
	if name == "" {
		return nil
	}
	c, aerr := s.loadEKSCluster(name)
	if aerr != nil {
		return nil
	}
	return s.k3s.Get(c.Arn)
}

// registerPodIdentityWebhook POSTs the MutatingWebhookConfiguration into a
// cluster that has just become ready.
//
// Gated on the signing key, because without one there is no OIDC issuer:
// the projected token the webhook asks for would be signed by k3s's own
// key and verify against nothing, so injecting the variables would point
// an SDK at a credential exchange that cannot succeed. Better to inject
// nothing and have the pod run without credentials than to configure a
// failure.
func (s *Server) registerPodIdentityWebhook(ctx context.Context, cl *k3s.Cluster, name string) error {
	if s.signing == nil || s.cfg.TLSURL == "" || s.cfg.CAFile == "" {
		return nil
	}
	ca, err := os.ReadFile(s.cfg.CAFile)
	if err != nil {
		return fmt.Errorf("reading the CA for the pod identity webhook: %w", err)
	}
	client := s.k3s.APIClient(cl)
	if client == nil {
		return fmt.Errorf("cluster %q is not ready", name)
	}

	// The API server reaches Nimbus from inside Docker, where localhost is
	// the container. host.docker.internal is the host, and every container
	// gets it as an --add-host.
	endpoint := strings.Replace(s.cfg.TLSURL, "localhost", "host.docker.internal", 1)
	endpoint = strings.Replace(endpoint, "127.0.0.1", "host.docker.internal", 1)

	body, err := json.Marshal(map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1",
		"kind":       "MutatingWebhookConfiguration",
		"metadata":   map[string]any{"name": podIdentityWebhookName},
		"webhooks": []any{map[string]any{
			// The name has to be a qualified domain name; the API server
			// refuses the object otherwise, naming the field.
			"name":                    "pod-identity.eks.nimbus.localhost",
			"admissionReviewVersions": []string{"v1"},
			"sideEffects":             "None",
			// Ignore is what real EKS uses and it is load-bearing here: a
			// Nimbus that is restarting must not stop a cluster scheduling
			// pods. With Fail, every pod in the cluster would block on an
			// emulator being up.
			"failurePolicy": "Ignore",
			"clientConfig": map[string]any{
				"url":      endpoint + podIdentityPrefix + name,
				"caBundle": base64.StdEncoding.EncodeToString(ca),
			},
			"rules": []any{map[string]any{
				"operations":  []string{"CREATE"},
				"apiGroups":   []string{""},
				"apiVersions": []string{"v1"},
				"resources":   []string{"pods"},
			}},
			// The system namespaces are left alone, as the k3s watcher
			// already leaves them out of the graph. A webhook that can
			// block kube-system is a webhook that can stop a cluster
			// recovering.
			"namespaceSelector": map[string]any{
				"matchExpressions": []any{map[string]any{
					"key":      "kubernetes.io/metadata.name",
					"operator": "NotIn",
					"values":   []string{"kube-system", "kube-public", "kube-node-lease"},
				}},
			},
		}},
	})
	if err != nil {
		return err
	}
	url := fmt.Sprintf("https://127.0.0.1:%d/apis/admissionregistration.k8s.io/v1/mutatingwebhookconfigurations", cl.Port)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	// 409 is the configuration already being there, which a reattached
	// cluster gives and which is success.
	if res.StatusCode != 200 && res.StatusCode != 201 && res.StatusCode != 409 {
		msg, _ := io.ReadAll(res.Body)
		return fmt.Errorf("registering the pod identity webhook: %s: %s", res.Status, msg)
	}
	return nil
}

// podIdentityWebhookName is what real EKS calls it, so anything looking
// for it by name in a cluster finds what it expects.
const podIdentityWebhookName = "pod-identity-webhook"
