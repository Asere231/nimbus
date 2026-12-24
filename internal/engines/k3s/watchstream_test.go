package k3s

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// The watch stream, driven through the REAL protocol.
//
// A stand-in API server rather than a seam on the engine: the thing worth
// testing is that Nimbus asks for `?watch=1&resourceVersion=...` and
// understands one-JSON-object-per-line, and a hook that handed events
// straight to `mirror` would prove the mirroring and not the client --
// this repo's signature trap, named in CLAUDE.md about
// `vm.Engine.Reattach`.
//
// The server speaks TLS on 127.0.0.1 with a self-signed certificate used
// as its own CA, which is exactly the shape a real cluster's credentials
// have, so `APIClient` and `watchClient` are the genuine ones.

// fakeAPIServer is a stand-in Kubernetes API.
type fakeAPIServer struct {
	t    *testing.T
	port int

	mu sync.Mutex
	// list is what a LIST returns, by path.
	list map[string][]string
	// version is the resourceVersion a list reports.
	version string
	// events are written to any open watch, in order.
	events chan string
	// asked records every watch query string, so a test can assert what
	// the client actually sent.
	asked []string
	// listStatus, when set, is returned by the next list.
	listStatus int
	// watchStatus, when set, is returned by the next watch.
	watchStatus int
	// idle is how long a watch connection is held with nothing to send.
	// Configurable because a test about PROMPTNESS has to make a re-list
	// impossible: otherwise the re-list's sweep removes the object and
	// the assertion passes without the DELETED handler ever running.
	idle time.Duration
}

func newFakeAPI(t *testing.T) (*fakeAPIServer, *Cluster) {
	t.Helper()
	certPEM, keyPEM := selfSigned(t)

	f := &fakeAPIServer{
		t: t, list: map[string][]string{}, version: "100",
		events: make(chan string, 64), idle: 5 * time.Second,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.port = ln.Addr().(*net.TCPAddr).Port

	srv := &http.Server{Handler: f}
	go func() {
		// The same PEM is the server's certificate and the CA the client
		// trusts, which is what makes a self-signed pair usable here.
		_ = srv.ServeTLS(ln, certFile(t, certPEM), keyFile(t, keyPEM))
	}()
	t.Cleanup(func() { _ = srv.Close() })

	cl := &Cluster{
		ResourceID: "/clusters/c1", Port: f.port,
		CA: certPEM, Cert: certPEM, Key: keyPEM,
	}
	return f, cl
}

func (f *fakeAPIServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("watch") != "1" {
		f.serveList(w, r)
		return
	}
	f.serveWatch(w, r)
}

func (f *fakeAPIServer) serveList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	status, version := f.listStatus, f.version
	items := f.list[r.URL.Path]
	f.listStatus = 0
	f.mu.Unlock()

	if status != 0 {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"metadata":{"resourceVersion":%q},"items":[%s]}`,
		version, strings.Join(items, ","))
}

func (f *fakeAPIServer) serveWatch(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.asked = append(f.asked, r.URL.RawQuery)
	status := f.watchStatus
	f.watchStatus = 0
	f.mu.Unlock()

	if status != 0 {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	flusher, _ := w.(http.Flusher)
	for {
		select {
		case <-r.Context().Done():
			return
		case line := <-f.events:
			fmt.Fprintln(w, line)
			if flusher != nil {
				flusher.Flush()
			}
		case <-time.After(f.idleFor()):
			return
		}
	}
}

func (f *fakeAPIServer) send(line string) { f.events <- line }

func (f *fakeAPIServer) idleFor() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.idle
}

func (f *fakeAPIServer) setIdle(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idle = d
}

func (f *fakeAPIServer) queries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.asked...)
}

func (f *fakeAPIServer) setList(path string, items ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list[path] = items
}

// --- certificates -------------------------------------------------------

func selfSigned(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "fake-api"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		// 127.0.0.1, because the engine builds the URL from the port and
		// always dials loopback.
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

func certFile(t *testing.T, pemBytes []byte) string { return writeTemp(t, "cert.pem", pemBytes) }
func keyFile(t *testing.T, pemBytes []byte) string  { return writeTemp(t, "key.pem", pemBytes) }

func writeTemp(t *testing.T, name string, body []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// --- the engine ---------------------------------------------------------

func watchEngine(t *testing.T) (*Engine, *core.Store) {
	t.Helper()
	bus := core.NewBus(200)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	return New(Config{NamePrefix: "aks"}, nil, store, "azure"), store
}

func podJSON(name, phase string) string {
	return fmt.Sprintf(`{"metadata":{"name":%q,"namespace":"demo"},`+
		`"spec":{"nodeName":"n1"},"status":{"phase":%q}}`, name, phase)
}

func eventJSON(kind, name, phase string) string {
	return fmt.Sprintf(`{"type":%q,"object":%s}`, kind, podJSON(name, phase))
}

// waitFor polls a condition, because the watch runs in a goroutine.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func podID(name string) string {
	return "/clusters/c1/kubernetes/pods/demo/" + name
}

// --- the tests ----------------------------------------------------------

// LIST then WATCH, in that order, and the watch starts from the version
// the LIST reported. A watch with no resourceVersion starts from NOW, so
// anything already in the cluster would never be reported -- the two
// together are what leave no gap.
func TestTheWatchStartsFromTheVersionTheListReported(t *testing.T) {
	e, store := watchEngine(t)
	api, cl := newFakeAPI(t)
	api.setList("/api/v1/pods", podJSON("already-here", "Running"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.watchCollection(ctx, cl, collection{"/api/v1/pods", typeK8sPod})

	// The LIST's contents reach the store.
	waitFor(t, "the listed pod", func() bool {
		_, err := store.Get(podID("already-here"))
		return err == nil
	})

	// And the watch asked for that version.
	waitFor(t, "the watch request", func() bool { return len(api.queries()) > 0 })
	q := api.queries()[0]
	if !strings.Contains(q, "resourceVersion=100") {
		t.Errorf("the watch did not resume from the list's version: %q", q)
	}
	if !strings.Contains(q, "watch=1") {
		t.Errorf("the request is not a watch: %q", q)
	}
}

// Every event the stream carries reaches the store, which is the whole
// point: a three-second poll observed two states of a pod's life where
// the watch reports four.
func TestEveryStreamedEventReachesTheStore(t *testing.T) {
	e, store := watchEngine(t)
	api, cl := newFakeAPI(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.watchCollection(ctx, cl, collection{"/api/v1/pods", typeK8sPod})
	waitFor(t, "the watch to open", func() bool { return len(api.queries()) > 0 })

	// The lifecycle the poll could not see.
	api.send(eventJSON("ADDED", "web", "Pending"))
	waitFor(t, "the added pod", func() bool {
		_, err := store.Get(podID("web"))
		return err == nil
	})
	// `status` is what the body calls a pod's phase -- the one word the
	// visualizer colours by.
	phase := func() string {
		res, err := store.Get(podID("web"))
		if err != nil {
			return ""
		}
		var body map[string]any
		_ = json.Unmarshal(res.Body, &body)
		props, _ := body["properties"].(map[string]any)
		return fmt.Sprint(props["status"])
	}
	if phase() != "Pending" {
		t.Errorf("the ADDED event stored status %q, want Pending", phase())
	}

	api.send(eventJSON("MODIFIED", "web", "Running"))
	waitFor(t, "the modified pod", func() bool { return phase() == "Running" })

	// DELETED removes it PROMPTLY, and promptness is the whole of what
	// this handler buys. Correctness does not depend on it: the next
	// re-list would sweep the pod anyway, which is why an injection
	// deleting the handler broke nothing at first -- the same shape as
	// the `stopPoller` case already recorded. But `watchTimeout` is five
	// MINUTES in production, so without the handler a deleted pod sits
	// in the graph for up to five minutes.
	//
	// The fake is told never to idle out, so a re-list cannot be the
	// thing that removes it.
	api.setIdle(10 * time.Minute)
	api.send(eventJSON("DELETED", "web", "Running"))
	waitFor(t, "the deleted pod to go without waiting for a re-list", func() bool {
		_, err := store.Get(podID("web"))
		return err != nil
	})
}

// A BOOKMARK is evidence of life and nothing else. Treating it as an
// object would store a resource with no name.
func TestABookmarkStoresNothing(t *testing.T) {
	e, store := watchEngine(t)
	api, cl := newFakeAPI(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.watchCollection(ctx, cl, collection{"/api/v1/pods", typeK8sPod})
	waitFor(t, "the watch to open", func() bool { return len(api.queries()) > 0 })

	api.send(`{"type":"BOOKMARK","object":{"metadata":{"resourceVersion":"200"}}}`)
	api.send(eventJSON("ADDED", "after", "Running"))
	waitFor(t, "the pod after the bookmark", func() bool {
		_, err := store.Get(podID("after"))
		return err == nil
	})

	// Nothing else was stored. A bookmark carries no name, so a resource
	// from one would be named "".
	for _, res := range store.List(func(r *core.Resource) bool { return r.Type == typeK8sPod }) {
		if res.Name == "" {
			t.Errorf("a bookmark was stored as a resource: %s", res.ID)
		}
	}
	if n := len(store.List(func(r *core.Resource) bool { return r.Type == typeK8sPod })); n != 1 {
		t.Errorf("%d pods were stored, want 1", n)
	}
	// And the watch asked for bookmarks, which is how a silently dead
	// connection is told from an idle cluster.
	if !strings.Contains(api.queries()[0], "allowWatchBookmarks=true") {
		t.Errorf("the watch did not ask for bookmarks: %q", api.queries()[0])
	}
}

// A 410 Gone means the resourceVersion is too old to resume from: the
// only correct answer is to LIST again. Retrying the same version would
// loop for ever.
func TestAnExpiredVersionReListsRatherThanRetrying(t *testing.T) {
	e, store := watchEngine(t)
	api, cl := newFakeAPI(t)
	api.setList("/api/v1/pods", podJSON("first", "Running"))

	api.mu.Lock()
	api.watchStatus = http.StatusGone
	api.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.watchCollection(ctx, cl, collection{"/api/v1/pods", typeK8sPod})

	// The first watch is refused with 410, so it lists again -- and the
	// SECOND list is what proves the re-sync happened rather than the
	// loop giving up.
	waitFor(t, "a second watch attempt after the 410", func() bool {
		return len(api.queries()) >= 2
	})
	// The re-list picks up whatever is there now.
	api.setList("/api/v1/pods", podJSON("first", "Running"), podJSON("second", "Running"))
	waitFor(t, "the pod added while reconnecting", func() bool {
		_, err := store.Get(podID("second"))
		return err == nil
	})
}

// A re-LIST removes what vanished while nothing was listening. No
// DELETED event can report that, because there was no connection to
// carry it -- which is why the list sweeps and the stream does not.
func TestTheReListSweepsWhatWentWhileDisconnected(t *testing.T) {
	e, store := watchEngine(t)
	api, cl := newFakeAPI(t)
	api.setList("/api/v1/pods", podJSON("ghost", "Running"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.watchCollection(ctx, cl, collection{"/api/v1/pods", typeK8sPod})
	waitFor(t, "the listed pod", func() bool {
		_, err := store.Get(podID("ghost"))
		return err == nil
	})

	// It is gone from the cluster, and the connection drops.
	api.setList("/api/v1/pods")
	api.mu.Lock()
	api.watchStatus = http.StatusGone
	api.mu.Unlock()

	waitFor(t, "the ghost to be swept", func() bool {
		_, err := store.Get(podID("ghost"))
		return err != nil
	})
}

// The sweep is scoped to the collection's OWN type. The old poll listed
// all five kinds in one pass and swept across every type at once; one
// goroutine per collection cannot do that -- a list of pods says nothing
// about services, so an unscoped sweep would delete every service every
// time the pod watch reconnected.
func TestTheSweepDoesNotTouchAnotherCollection(t *testing.T) {
	e, store := watchEngine(t)
	api, cl := newFakeAPI(t)
	api.setList("/api/v1/pods", podJSON("pod-a", "Running"))

	// A service mirrored by its own collection, which the pod watch must
	// leave alone.
	svcID := "/clusters/c1/kubernetes/services/demo/svc-a"
	store.Put(&core.Resource{
		Cloud: "azure", ID: svcID, Type: typeK8sService, Name: "svc-a",
		ParentID: cl.ResourceID, Body: []byte(`{}`),
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.watchCollection(ctx, cl, collection{"/api/v1/pods", typeK8sPod})
	waitFor(t, "the listed pod", func() bool {
		_, err := store.Get(podID("pod-a"))
		return err == nil
	})
	// Force a re-list, which is when the sweep runs.
	api.mu.Lock()
	api.watchStatus = http.StatusGone
	api.mu.Unlock()
	waitFor(t, "a re-list", func() bool { return len(api.queries()) >= 2 })

	if _, err := store.Get(svcID); err != nil {
		t.Error("the pod collection's sweep deleted a service")
	}
}

// A system namespace is marked, on the STREAM as well as the list. k3s runs
// about ten pods of its own, and it is the mark that keeps them out of the
// graph, the feed and the counts.
func TestSystemNamespacesAreMarkedOnTheStreamAndTheList(t *testing.T) {
	e, store := watchEngine(t)
	api, cl := newFakeAPI(t)
	api.setList("/api/v1/pods", `{"metadata":{"name":"listed","namespace":"kube-system"},"status":{"phase":"Running"}}`)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.watchCollection(ctx, cl, collection{"/api/v1/pods", typeK8sPod})
	waitFor(t, "the watch to open", func() bool { return len(api.queries()) > 0 })

	api.send(`{"type":"ADDED","object":{"metadata":{"name":"coredns","namespace":"kube-system"},` +
		`"status":{"phase":"Running"}}}`)
	api.send(eventJSON("ADDED", "mine", "Running"))
	waitFor(t, "my own pod", func() bool {
		_, err := store.Get(podID("mine"))
		return err == nil
	})

	want := map[string]bool{"listed": true, "coredns": true, "mine": false}
	for _, res := range store.List(func(r *core.Resource) bool { return r.Type == typeK8sPod }) {
		if system, ok := want[res.Name]; !ok || res.System != system {
			t.Errorf("%s: system = %v, want %v", res.Name, res.System, system)
		}
		delete(want, res.Name)
	}
	if len(want) > 0 {
		t.Errorf("never mirrored: %v", want)
	}

	// One that goes is removed like any other.
	api.send(`{"type":"DELETED","object":{"metadata":{"name":"coredns","namespace":"kube-system"}}}`)
	waitFor(t, "coredns to go", func() bool {
		return len(store.List(func(r *core.Resource) bool { return r.Name == "coredns" })) == 0
	})
}

// The watch client must have NO overall timeout. `http.Client.Timeout`
// covers reading the BODY, and a watch's body is never finished -- so
// the ordinary ten-second client would cut every stream off and send it
// back to re-list, which is strictly worse than the polling this
// replaced: the same request rate plus a reconnect each time.
func TestTheWatchClientHasNoOverallTimeout(t *testing.T) {
	certPEM, keyPEM := selfSigned(t)
	cl := &Cluster{CA: certPEM, Cert: certPEM, Key: keyPEM}
	e, _ := watchEngine(t)

	if c := e.APIClient(cl); c == nil || c.Timeout == 0 {
		t.Error("the ordinary API client should keep its timeout")
	}
	c := e.watchClient(cl)
	if c == nil {
		t.Fatal("no watch client")
	}
	if c.Timeout != 0 {
		t.Errorf("the watch client has a %s overall timeout, which would cut every stream off",
			c.Timeout)
	}
	// A dead server is still detected: the headers arrive promptly or
	// not at all, and only the body may take as long as it likes.
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.ResponseHeaderTimeout == 0 {
		t.Error("the watch client has no ResponseHeaderTimeout, so a dead server would hang it")
	}
}
