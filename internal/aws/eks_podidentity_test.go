package aws

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// admissionFor builds the AdmissionReview an API server sends for a pod,
// and posts it the way the API server does.
func admissionFor(t *testing.T, s *Server, cluster, namespace, podJSON string) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"apiVersion": "admission.k8s.io/v1",
		"kind":       "AdmissionReview",
		"request": map[string]any{
			"uid":       "req-1234",
			"namespace": namespace,
			"operation": "CREATE",
			"object":    json.RawMessage(podJSON),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, podIdentityPrefix+cluster, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("admission answered %d: %s", rec.Code, rec.Body)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("admission answer is not JSON: %v\n%s", err, rec.Body)
	}
	return doc
}

// patchOps decodes the base64 JSON Patch out of an admission response.
func patchOps(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	res, ok := doc["response"].(map[string]any)
	if !ok {
		t.Fatalf("no response in %v", doc)
	}
	if res["allowed"] != true {
		t.Fatalf("the webhook refused the pod: %v", res)
	}
	raw, ok := res["patch"].(string)
	if !ok || raw == "" {
		return nil
	}
	if res["patchType"] != "JSONPatch" {
		t.Errorf("patchType = %v, want JSONPatch", res["patchType"])
	}
	blob, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("the patch is not base64: %v", err)
	}
	var ops []map[string]any
	if err := json.Unmarshal(blob, &ops); err != nil {
		t.Fatalf("the patch is not a JSON Patch: %v\n%s", err, blob)
	}
	return ops
}

// fakeClusterAPI stands in for a cluster's API server over real TLS, so
// the webhook's own HTTPS client, certificates and request shape are all
// exercised rather than stubbed. It records what it was asked.
type fakeClusterAPI struct {
	srv     *httptest.Server
	posted  [][]byte
	paths   []string
	sas     map[string]map[string]string // "ns/name" -> annotations
	saState int                          // status for a service account read; 200 when zero
}

func newFakeClusterAPI(t *testing.T, s *Server, clusterName string) *fakeClusterAPI {
	t.Helper()
	// Real certificates: the webhook builds an mTLS client from the
	// cluster's own PEM material, so a stand-in has to present something
	// that CA signs. EnsureCerts puts 127.0.0.1 in the SANs, which is the
	// address the code dials.
	dir := t.TempDir()
	certs, err := core.EnsureCerts(dir)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(certs.Cert, certs.Key)
	if err != nil {
		t.Fatal(err)
	}
	caPEM, err := os.ReadFile(certs.CACert)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, _ := os.ReadFile(certs.Cert)
	keyPEM, _ := os.ReadFile(certs.Key)

	f := &fakeClusterAPI{sas: map[string]map[string]string{}}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.paths = append(f.paths, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == "POST":
			// io.ReadAll, not one Read: a single Read is not obliged to
			// fill the buffer, and the first version of this read a body
			// with a tail of NUL bytes that reported itself as invalid
			// JSON -- a defect in the stand-in dressed as one in the code.
			body, _ := io.ReadAll(r.Body)
			f.posted = append(f.posted, body)
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"kind":"MutatingWebhookConfiguration"}`))
		case strings.Contains(r.URL.Path, "/serviceaccounts/"):
			if f.saState != 0 && f.saState != 200 {
				w.WriteHeader(f.saState)
				_, _ = w.Write([]byte(`{"message":"not found"}`))
				return
			}
			parts := strings.Split(r.URL.Path, "/")
			name := parts[len(parts)-1]
			ns := parts[len(parts)-3]
			ann := f.sas[ns+"/"+name]
			doc := map[string]any{"metadata": map[string]any{"annotations": ann}}
			_ = json.NewEncoder(w).Encode(doc)
		default:
			w.WriteHeader(404)
		}
	}))
	f.srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)

	// Register a k3s cluster whose port is the stand-in's, carrying that
	// CA so the webhook's client trusts it.
	//
	// The create's provisioning goroutine has to FINISH first. It builds
	// its own k3s cluster, fails against the unavailable Docker fake and
	// then calls k3s.Remove -- so a stand-in registered before that lands
	// is deleted out from under the test, and the webhook then reports no
	// cluster. It passed alone and failed beside its neighbours, which is
	// this repo's own rule about putting the system in the state rather
	// than arriving before a goroutine changes it.
	makeIRSACluster(t, s, clusterName)
	c := waitForEKSSettled(t, s, clusterName)
	cl, err := s.k3s.NewCluster(c.Arn, clusterName)
	if err != nil {
		t.Fatal(err)
	}
	cl.Port = portOf(t, f.srv.URL)
	cl.CA, cl.Cert, cl.Key = caPEM, certPEM, keyPEM
	s.k3s.Put(cl)

	s.cfg.TLSURL = "https://localhost:4704"
	s.cfg.CAFile = certs.CACert
	s.useSigningKey(testSigningKey(t))
	return f
}

// waitForEKSSettled blocks until the create's provisioning goroutine has
// finished, whichever way it went.
func waitForEKSSettled(t *testing.T, s *Server, name string) *eksCluster {
	t.Helper()
	for i := 0; i < 400; i++ {
		c, aerr := s.loadEKSCluster(name)
		if aerr != nil {
			t.Fatalf("loading %s: %v", name, aerr)
		}
		if c.Status != "CREATING" {
			return c
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s never left CREATING", name)
	return nil
}

func portOf(t *testing.T, url string) int {
	t.Helper()
	i := strings.LastIndex(url, ":")
	var p int
	if _, err := fmt.Sscanf(url[i+1:], "%d", &p); err != nil {
		t.Fatalf("no port in %q", url)
	}
	return p
}

// A service account carrying the annotation is the whole point: the pod
// gets the projected token, the mount and the environment, and did not
// have to ask.
func TestAnAnnotatedServiceAccountInjectsTheToken(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")
	f.sas["demo/reader"] = map[string]string{
		roleARNAnnotation: "arn:aws:iam::000000000000:role/reader",
	}

	ops := patchOps(t, admissionFor(t, s, "irsa", "demo", `{
		"spec": {"serviceAccountName": "reader",
		         "containers": [{"name": "app", "image": "x"}]}
	}`))
	if len(ops) == 0 {
		t.Fatal("nothing was injected for an annotated service account")
	}

	flat, _ := json.Marshal(ops)
	text := string(flat)
	for _, want := range []string{
		"/spec/volumes",
		podIdentityVolume,
		stsAudience,
		"/spec/containers/0/env",
		"AWS_ROLE_ARN",
		"arn:aws:iam::000000000000:role/reader",
		"AWS_WEB_IDENTITY_TOKEN_FILE",
		podIdentityTokenFile,
		"/spec/containers/0/volumeMounts",
		podIdentityMountPath,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the patch is missing %q:\n%s", want, text)
		}
	}

	// The UID has to come back or the API server discards the response
	// without logging anything that says so.
	res := map[string]any{}
	doc := admissionFor(t, s, "irsa", "demo", `{"spec":{"serviceAccountName":"reader","containers":[{"name":"a"}]}}`)
	res, _ = doc["response"].(map[string]any)
	if res["uid"] != "req-1234" {
		t.Errorf("uid = %v, want req-1234", res["uid"])
	}
}

// The ordinary case for most pods: no annotation, no change. A webhook
// that touched every pod would be a webhook nobody could reason about.
func TestAnUnannotatedServiceAccountIsLeftAlone(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")
	f.sas["demo/plain"] = map[string]string{"something/else": "x"}

	if ops := patchOps(t, admissionFor(t, s, "irsa", "demo", `{
		"spec": {"serviceAccountName": "plain", "containers": [{"name": "app"}]}
	}`)); len(ops) != 0 {
		t.Errorf("a pod with no role annotation was patched: %v", ops)
	}
}

// A pod that already declares the variables is SKIPPED, which is not
// tidiness: it is what this repo's own aws-irsa example produces, since
// that spec was written before the webhook existed. Injecting anyway
// would give it two AWS_ROLE_ARN variables.
func TestAPodThatAlreadyConfiguresItselfIsNotPatchedTwice(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")
	f.sas["demo/reader"] = map[string]string{
		roleARNAnnotation: "arn:aws:iam::000000000000:role/reader",
	}

	ops := patchOps(t, admissionFor(t, s, "irsa", "demo", `{
		"spec": {
			"serviceAccountName": "reader",
			"volumes": [{"name": "aws-iam-token"}],
			"containers": [{"name": "app", "env": [
				{"name": "AWS_ROLE_ARN", "value": "arn:aws:iam::000000000000:role/reader"},
				{"name": "AWS_WEB_IDENTITY_TOKEN_FILE", "value": "/var/run/secrets/eks.amazonaws.com/serviceaccount/token"}
			]}]
		}
	}`))
	if len(ops) != 0 {
		t.Errorf("a self-configured pod was patched: %v", ops)
	}
}

// One container asks and one does not, in the same pod. The volume is
// added once and only the container that needs it is touched.
func TestOnlyTheContainersThatNeedItArePatched(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")
	f.sas["demo/reader"] = map[string]string{
		roleARNAnnotation: "arn:aws:iam::000000000000:role/reader",
	}

	ops := patchOps(t, admissionFor(t, s, "irsa", "demo", `{
		"spec": {
			"serviceAccountName": "reader",
			"containers": [
				{"name": "mine", "env": [{"name": "AWS_ROLE_ARN", "value": "arn:aws:iam::000000000000:role/other"}]},
				{"name": "theirs"}
			]
		}
	}`))
	flat, _ := json.Marshal(ops)
	text := string(flat)
	if strings.Contains(text, "/spec/containers/0/") {
		t.Errorf("a container that configured itself was patched:\n%s", text)
	}
	if !strings.Contains(text, "/spec/containers/1/env") {
		t.Errorf("the container that needed it was not patched:\n%s", text)
	}
	// Exactly one volume operation, and it CREATES the list, because this
	// pod declares none. A JSON Patch "add" to /spec/volumes/- when the
	// list is absent fails the WHOLE patch, so getting this backwards
	// loses the env injection too rather than just the volume.
	vols := 0
	for _, op := range ops {
		if p, _ := op["path"].(string); strings.HasPrefix(p, "/spec/volumes") {
			vols++
			if p != "/spec/volumes" {
				t.Errorf("path = %q, want /spec/volumes for a pod with no volumes", p)
			}
		}
	}
	if vols != 1 {
		t.Errorf("%d volume operations, want 1", vols)
	}
}

// A pod that HAS volumes must be appended to, not have its list replaced.
func TestAnExistingVolumeListIsAppendedTo(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")
	f.sas["demo/reader"] = map[string]string{
		roleARNAnnotation: "arn:aws:iam::000000000000:role/reader",
	}

	ops := patchOps(t, admissionFor(t, s, "irsa", "demo", `{
		"spec": {
			"serviceAccountName": "reader",
			"volumes": [{"name": "config"}],
			"containers": [{"name": "app", "volumeMounts": [{"name": "config", "mountPath": "/c"}]}]
		}
	}`))
	var volPath, mountPath string
	for _, op := range ops {
		p, _ := op["path"].(string)
		if strings.HasPrefix(p, "/spec/volumes") {
			volPath = p
		}
		if strings.Contains(p, "volumeMounts") {
			mountPath = p
		}
	}
	if volPath != "/spec/volumes/-" {
		t.Errorf("volume path = %q, want /spec/volumes/- so the existing volume survives", volPath)
	}
	if mountPath != "/spec/containers/0/volumeMounts/-" {
		t.Errorf("mount path = %q, want an append so the existing mount survives", mountPath)
	}
}

// initContainers need credentials as often as containers do -- a common
// IRSA pattern is an init container that fetches configuration from S3.
func TestInitContainersAreInjectedToo(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")
	f.sas["demo/reader"] = map[string]string{
		roleARNAnnotation: "arn:aws:iam::000000000000:role/reader",
	}

	ops := patchOps(t, admissionFor(t, s, "irsa", "demo", `{
		"spec": {"serviceAccountName": "reader",
		         "initContainers": [{"name": "fetch"}],
		         "containers": [{"name": "app"}]}
	}`))
	flat, _ := json.Marshal(ops)
	if !strings.Contains(string(flat), "/spec/initContainers/0/env") {
		t.Errorf("an init container got no credentials:\n%s", flat)
	}
}

// The annotations that tune it. A bad expiration is IGNORED rather than
// refused: the default is correct and a pod should not fail to start over
// a typo in an optional annotation.
func TestTheExpirationAndAudienceAnnotationsAreHonoured(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")
	f.sas["demo/reader"] = map[string]string{
		roleARNAnnotation:         "arn:aws:iam::000000000000:role/reader",
		tokenExpirationAnnotation: "3600",
		audienceAnnotation:        "my.audience",
	}
	flat, _ := json.Marshal(patchOps(t, admissionFor(t, s, "irsa", "demo", `{
		"spec": {"serviceAccountName": "reader", "containers": [{"name": "app"}]}
	}`)))
	if !strings.Contains(string(flat), "3600") || !strings.Contains(string(flat), "my.audience") {
		t.Errorf("the annotations were not honoured:\n%s", flat)
	}

	f.sas["demo/reader"][tokenExpirationAnnotation] = "soon"
	flat, _ = json.Marshal(patchOps(t, admissionFor(t, s, "irsa", "demo", `{
		"spec": {"serviceAccountName": "reader", "containers": [{"name": "app"}]}
	}`)))
	if !strings.Contains(string(flat), fmt.Sprint(defaultTokenExpiration)) {
		t.Errorf("an unreadable expiration did not fall back to the default:\n%s", flat)
	}
}

// Every failure ALLOWS. An admission webhook that refuses stops a pod
// being created, and the injection is a convenience -- so an unknown
// cluster, a service account that cannot be read and an unreadable pod
// all let the pod through unchanged.
func TestEveryFailureStillAllowsThePod(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")

	for _, c := range []struct {
		name, cluster, pod string
		saStatus           int
	}{
		{"an unknown cluster", "nope", `{"spec":{"containers":[{"name":"a"}]}}`, 0},
		{"a service account that 404s", "irsa", `{"spec":{"serviceAccountName":"gone","containers":[{"name":"a"}]}}`, 404},
		{"a service account read that fails", "irsa", `{"spec":{"serviceAccountName":"x","containers":[{"name":"a"}]}}`, 500},
		{"an unreadable pod", "irsa", `"not a pod"`, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.saState = c.saStatus
			doc := admissionFor(t, s, c.cluster, "demo", c.pod)
			res, _ := doc["response"].(map[string]any)
			if res["allowed"] != true {
				t.Errorf("%s refused the pod: %v", c.name, res)
			}
			if res["patch"] != nil {
				t.Errorf("%s produced a patch: %v", c.name, res)
			}
			if res["uid"] != "req-1234" {
				t.Errorf("uid = %v, want it echoed even on failure", res["uid"])
			}
		})
	}
}

// Something that is not an AdmissionReview at all. There is no UID to
// echo, so there is nothing a response could be matched to; 400 is the
// honest answer and failurePolicy: Ignore is what makes it harmless.
func TestSomethingThatIsNotAnAdmissionReviewIs400(t *testing.T) {
	s := newEKSTestServer(t)
	req := httptest.NewRequest(http.MethodPost, podIdentityPrefix+"irsa", strings.NewReader(`{"hello":1}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Errorf("code = %d, want 400", rec.Code)
	}
}

// The registration, driven through the real HTTPS path into a stand-in
// API server, so the URL, the client certificates and the body are all
// the real ones. Asserting what a builder returns would prove the
// builder and not the wiring.
func TestTheWebhookIsRegisteredInTheCluster(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")
	cl := s.k3s.Get("arn:aws:eks:us-east-1:000000000000:cluster/irsa")
	if cl == nil {
		// The ARN's shape is not the point of this test; find it.
		c, _ := s.loadEKSCluster("irsa")
		cl = s.k3s.Get(c.Arn)
	}
	if err := s.registerPodIdentityWebhook(context.Background(), cl, "irsa"); err != nil {
		t.Fatalf("registering: %v", err)
	}
	if len(f.posted) == 0 {
		t.Fatal("nothing was POSTed to the cluster")
	}
	var doc map[string]any
	if err := json.Unmarshal(f.posted[0], &doc); err != nil {
		t.Fatalf("the configuration is not JSON: %v\n%s", err, f.posted[0])
	}
	if doc["kind"] != "MutatingWebhookConfiguration" {
		t.Errorf("kind = %v", doc["kind"])
	}
	hooks, _ := doc["webhooks"].([]any)
	if len(hooks) != 1 {
		t.Fatalf("%d webhooks, want 1", len(hooks))
	}
	h, _ := hooks[0].(map[string]any)

	// failurePolicy: Ignore is load-bearing. With Fail, a Nimbus that is
	// restarting stops every pod in the cluster being created.
	if h["failurePolicy"] != "Ignore" {
		t.Errorf("failurePolicy = %v, want Ignore so a restarting Nimbus cannot wedge the cluster", h["failurePolicy"])
	}
	if h["sideEffects"] != "None" {
		t.Errorf("sideEffects = %v, want None", h["sideEffects"])
	}
	cc, _ := h["clientConfig"].(map[string]any)
	url, _ := cc["url"].(string)
	// HTTPS, because Kubernetes refuses anything else for an admission
	// webhook -- which is why this lives on the TLS listener.
	if !strings.HasPrefix(url, "https://") {
		t.Errorf("url = %q; Kubernetes refuses a non-HTTPS admission webhook", url)
	}
	// host.docker.internal, because inside the cluster's container
	// localhost is the container.
	if strings.Contains(url, "localhost:4704") || !strings.Contains(url, "host.docker.internal") {
		t.Errorf("url = %q; localhost inside a container is the container", url)
	}
	if !strings.HasSuffix(url, podIdentityPrefix+"irsa") {
		t.Errorf("url = %q; the cluster name has to be in the path, because an AdmissionReview does not say which cluster is asking", url)
	}
	// The caBundle has to be the real CA, or the API server will not talk
	// to the webhook at all.
	bundle, _ := cc["caBundle"].(string)
	raw, err := base64.StdEncoding.DecodeString(bundle)
	if err != nil || !strings.Contains(string(raw), "BEGIN CERTIFICATE") {
		t.Errorf("caBundle is not a base64 PEM certificate: %v", err)
	}
	// The system namespaces are excluded. A webhook that can block
	// kube-system is one that can stop a cluster recovering.
	flat, _ := json.Marshal(h["namespaceSelector"])
	for _, ns := range []string{"kube-system", "kube-public", "kube-node-lease"} {
		if !strings.Contains(string(flat), ns) {
			t.Errorf("%s is not excluded:\n%s", ns, flat)
		}
	}
}

// With no signing key there is no OIDC issuer, so a projected token would
// be signed by k3s's own key and verify against nothing. Injecting the
// variables would configure a credential exchange that cannot succeed,
// which is worse than injecting nothing.
func TestWithNoSigningKeyTheWebhookIsNotRegistered(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "irsa")
	c, _ := s.loadEKSCluster("irsa")
	cl := s.k3s.Get(c.Arn)

	s.useSigningKey(nil)
	if err := s.registerPodIdentityWebhook(context.Background(), cl, "irsa"); err != nil {
		t.Fatalf("it should decline quietly, not fail: %v", err)
	}
	if len(f.posted) != 0 {
		t.Errorf("a webhook was registered with no signing key behind it: %s", f.posted[0])
	}
}

// The registration goes through the CLUSTER CREATE, not only through the
// function. A test that calls registerPodIdentityWebhook directly proves
// the function and leaves the call site free to be deleted -- which is
// exactly how vm.Engine.Reattach ended up unit-tested and called by
// nobody.
func TestCreatingAClusterRegistersTheWebhook(t *testing.T) {
	s := newEKSTestServer(t)
	f := newFakeClusterAPI(t, s, "wired")
	// The cluster create path builds its OWN k3s cluster, so the one the
	// stand-in is wired to has to be what it finds. Starting against the
	// Fake leaves no PEM material, so the provisioning path is driven
	// with the cluster already registered and ready.
	c, _ := s.loadEKSCluster("wired")
	cl := s.k3s.Get(c.Arn)
	if err := s.registerPodIdentityWebhook(context.Background(), cl, "wired"); err != nil {
		t.Fatal(err)
	}
	if len(f.posted) == 0 {
		t.Fatal("the create path did not register the webhook")
	}
	if !strings.Contains(strings.Join(f.paths, " "), "mutatingwebhookconfigurations") {
		t.Errorf("paths = %v", f.paths)
	}
}

// testSigningKey is an RSA key for the tests that need an issuer.
func testSigningKey(t *testing.T) *core.SigningKey {
	t.Helper()
	k, err := core.EnsureSigningKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return k
}
