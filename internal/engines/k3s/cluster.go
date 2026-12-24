package k3s

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A Cluster is one emulated cluster: a k3s server container, any agent
// containers, and the credentials that reach them.
//
// k3s is a full Kubernetes distribution in a single binary, so one privileged
// container really is a working cluster -- `kubectl get nodes` talks to the
// real API server, not to anything Nimbus wrote.
type Cluster struct {
	ResourceID string
	Name       string
	Container  string
	Network    string
	Port       int

	// Kubeconfig is generated once when the cluster becomes ready and then
	// returned byte-for-byte on every credential call.
	//
	// This HAS to be stable. azurerm calls listClusterUserCredential on every
	// refresh and writes the result into state, so a kubeconfig that differed
	// between reads would show as a permanent diff -- the same shape of bug as
	// M2's Content-MD5, where inventing a value per request made the plan
	// never settle.
	Kubeconfig []byte
	// The PEM material behind that kubeconfig, kept so Nimbus can talk to the
	// cluster API itself without re-parsing what it generated.
	CA   []byte
	Cert []byte
	Key  []byte

	Agents []string // agent container names, in pool order

	// ServerArgs are extra k3s server arguments for THIS cluster, on top
	// of the engine's own. Per cluster rather than per engine because
	// EKS's OIDC issuer is per cluster: each has its own issuer URL, and
	// `--service-account-issuer` has to be the one a token's `iss` will
	// name or every verification fails. Set before Start; they are
	// start-time flags, so a reattached container keeps whatever it was
	// started with.
	ServerArgs []string
}

// registry is the in-memory set of clusters this engine started.
type registry struct {
	mu sync.Mutex
	m  map[string]*Cluster // keyed by lower-cased resource id
}

func newRegistry() *registry { return &registry{m: map[string]*Cluster{}} }

// A registry of mutable things hands out COPIES, on the way in and on the
// way out. Six data races in this project have been the same shape, and
// this registry was the widest of them: `Engine.Get` returned the stored
// pointer to five call sites across all three clouds while a provisioning
// goroutine wrote Port, the PEM material, the kubeconfig and Agents into
// the very same object.
//
// Copying costs nothing at this scale -- a handful of clusters, read when
// a client asks about one -- and it is the only discipline that does not
// depend on remembering which fields are safe to touch.

// clone is a copy deep enough to share nothing. The struct copy alone is
// NOT enough: Agents and the four PEM fields are slices, so two copies
// would still share a backing array.
func (cl *Cluster) clone() *Cluster {
	if cl == nil {
		return nil
	}
	out := *cl
	out.Agents = append([]string(nil), cl.Agents...)
	out.Kubeconfig = append([]byte(nil), cl.Kubeconfig...)
	out.CA = append([]byte(nil), cl.CA...)
	out.Cert = append([]byte(nil), cl.Cert...)
	out.Key = append([]byte(nil), cl.Key...)
	out.ServerArgs = append([]string(nil), cl.ServerArgs...)
	return &out
}

func (r *registry) get(id string) *Cluster {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m[strings.ToLower(id)].clone()
}

func (r *registry) put(cl *Cluster) {
	stored := cl.clone()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[strings.ToLower(cl.ResourceID)] = stored
}

// update changes a registered cluster under the registry's lock: read,
// change and write in one step.
//
// The same shape `core.Store.Update` has, for the same reason. Now that
// `get` hands out a copy, a caller that read, changed and `put` it back
// would lose whatever another goroutine wrote in between -- and this
// engine has two writers by design, a provisioning goroutine and whatever
// scales a cluster. Reports whether the cluster was there.
func (r *registry) update(id string, change func(*Cluster)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cl, ok := r.m[strings.ToLower(id)]
	if !ok {
		return false
	}
	change(cl)
	return true
}

// register gives a new cluster an API port and registers it, in ONE step
// under the registry's lock, or returns the cluster already registered for
// that resource.
//
// docker.FreePort alone asks the OS whether a port is free, and the port
// of a cluster whose container is still starting has not been bound yet.
// Measured with az 2.90.0 against a scratch server: two AKS clusters PUT
// 100 ms apart were both handed 6443, and the second failed with "listen
// tcp4 127.0.0.1:6443: bind: address already in use". A registered
// cluster's port is therefore skipped, and since the cluster is registered
// the moment it is given one, the registration IS the reservation -- held
// until Remove, with nothing to release. There is no retry on another port:
// a GKE create reports the endpoint, port included, before the container
// runs (the provider reads it once and never again), so moving it
// afterwards would contradict what the client was already told.
func (r *registry) register(cl *Cluster, base int) (*Cluster, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing := r.m[strings.ToLower(cl.ResourceID)]; existing != nil {
		return existing.clone(), nil
	}
	taken := map[int]bool{}
	for _, c := range r.m {
		taken[c.Port] = true
	}
	for port := base; port < base+500; port++ {
		if taken[port] || !docker.PortFree(port) {
			continue
		}
		cl.Port = port
		r.m[strings.ToLower(cl.ResourceID)] = cl.clone()
		return cl, nil
	}
	return nil, fmt.Errorf("no free port found between %d and %d", base, base+500)
}

func (r *registry) remove(id string) *Cluster {
	r.mu.Lock()
	defer r.mu.Unlock()
	cl := r.m[strings.ToLower(id)]
	delete(r.m, strings.ToLower(id))
	return cl
}

func (r *registry) all() []*Cluster {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Cluster, 0, len(r.m))
	for _, cl := range r.m {
		out = append(out, cl)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ResourceID < out[j].ResourceID })
	return out
}

// StableHex returns the first n bytes of a SHA-256 of s, hex-encoded. For
// names and ids that must be unique, readable, and identical across
// restarts.
func StableHex(s string, n int) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:n])
}

// --- naming and ports -------------------------------------------------------

// --- provisioning -----------------------------------------------------------

// k3s writes its certificates here. These paths are stable across k3s
// releases; if one is missing, the error names it so the cause is obvious
// rather than showing up later as a TLS failure.
// Exported so a cloud's tests can stub what reading them returns.
const (
	AdminCertPath = "/var/lib/rancher/k3s/server/tls/client-admin.crt"
	AdminKeyPath  = "/var/lib/rancher/k3s/server/tls/client-admin.key"
	ServerCAPath  = "/var/lib/rancher/k3s/server/tls/server-ca.crt"
)

// Start brings up the k3s server container and waits until the API answers
// through the published port. Once Shutdown has begun it refuses, or removes
// what it had made. A delete of the cluster cancels it, and removes what it
// had made.
func (e *Engine) Start(ctx context.Context, cl *Cluster) error {
	ctx, end, err := e.begin(ctx, cl.ResourceID)
	if err != nil {
		return err
	}
	defer end()
	sctx, stop := e.untilClosing(ctx)
	defer stop()
	err = e.start(sctx, cl)
	if !e.isClosing() {
		return err
	}
	// A context of its own: the caller unregisters a cluster that failed to
	// start, so nothing after this would find the container.
	rctx, cancel := context.WithTimeout(context.Background(), discardTimeout)
	defer cancel()
	e.Stop(rctx, cl)
	return errShuttingDown
}

func (e *Engine) start(ctx context.Context, cl *Cluster) error {
	d := e.docker

	if err := d.Available(ctx); err != nil {
		return fmt.Errorf("%w\n\nNimbus runs managed Kubernetes clusters as k3s containers, so Docker "+
			"must be running. Start Docker Desktop (or your runtime) and apply again.", err)
	}

	// Pull only if missing, so an offline machine with the image already
	// present still works -- that is the whole point of docs/OFFLINE.md.
	if present, err := d.ImagePresent(ctx, e.cfg.Image); err == nil && !present {
		if err := d.Pull(ctx, e.cfg.Image); err != nil {
			return fmt.Errorf("pulling %s: %w\n\nPre-pull it while online: docker pull %s",
				e.cfg.Image, err, e.cfg.Image)
		}
	}

	if err := d.EnsureNetwork(ctx, cl.Network); err != nil {
		return fmt.Errorf("creating the cluster network: %w", err)
	}

	// Reuse an existing container if one is already there -- a restart with
	// --persist reattaches rather than starting a second copy.
	existing, err := d.Inspect(ctx, cl.Container)
	if err == nil && !existing.Running {
		// Switched back on, with whatever the cluster holds. One that never
		// ran -- its start was cut short -- holds nothing and is made again.
		if serr := d.Start(ctx, cl.Container); serr == nil {
			existing, err = d.Inspect(ctx, cl.Container)
		} else if existing.Status == "created" {
			_ = d.Remove(ctx, cl.Container)
			err = &docker.NotFoundError{Name: cl.Container}
		} else {
			return fmt.Errorf("starting the k3s container again: %w", serr)
		}
	}
	if err == nil {
		if err := e.adoptAgents(ctx, cl); err != nil {
			return err
		}
		// Adopt the port it is ALREADY published on. The one FreePort just
		// chose is where a new container would have gone, and is not where
		// this one listens -- so the readiness probe would wait out the
		// whole timeout against a closed port and report a cluster that is
		// running perfectly well as failed. Measured: a container left
		// behind by a previous Nimbus kept 6600, a second Nimbus allocated
		// 6601 because 6600 was taken, and the apply sat in CREATING until
		// it gave up.
		if port := publishedPort(existing); port != 0 {
			cl.Port = port
			// Written back, because the registry hands out copies: every
			// later "where is this cluster" goes through Engine.Get, and a
			// mutation that only reaches the caller's own object is a lost
			// update. Measured -- the registry kept the port FreePort had
			// guessed while the cluster listened on another.
			e.clusters.update(cl.ResourceID, func(stored *Cluster) { stored.Port = port })
		}
	} else {
		var nf *docker.NotFoundError
		if !errors.As(err, &nf) {
			return err
		}
		// Not ctx, which a shutdown or the cluster's delete cancels: that
		// kills the docker client, and the daemon makes the container
		// anyway, after whoever cancelled has looked for it.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cfg.Timeout)
		defer cancel()
		if _, err := d.Run(rctx, docker.RunOptions{
			Name:       cl.Container,
			Image:      e.cfg.Image,
			Privileged: true, // k3s needs it; inside Docker's VM on macOS and Windows this is contained
			Network:    cl.Network,
			Ports:      map[string]string{fmt.Sprintf("127.0.0.1:%d", cl.Port): "6443"},
			Labels: map[string]string{
				docker.LabelCluster:  cl.Name,
				docker.LabelResource: cl.ResourceID,
				docker.LabelRole:     "server",
			},
			// --disable traefik keeps startup quick; nothing here needs an
			// ingress controller, and it is one less thing to wait for.
			// ServerArgs is how a cloud adds its own: EKS passes the token
			// webhook that makes `aws eks get-token` work.
			Args: append(append([]string{"server", "--tls-san", "127.0.0.1", "--disable", "traefik"},
				e.cfg.ServerArgs...), cl.ServerArgs...),
			Volumes: e.cfg.ServerVolumes,
			TmpFS:   []string{"/run", "/var/run"},
		}); err != nil {
			return fmt.Errorf("starting the k3s container: %w", err)
		}
	}

	return e.waitReady(ctx, cl)
}

// waitReady blocks until the cluster's API answers, then builds the
// kubeconfig.
func (e *Engine) waitReady(ctx context.Context, cl *Cluster) error {
	deadline := time.Now().Add(e.cfg.Timeout)

	// 1. Wait for the certificates to exist inside the container.
	//
	// Copied out, never read with an exec. k3s begins by moving every process
	// out of its container's root cgroup and then enabling the controllers in
	// it, and cgroup v2 refuses that ("device or resource busy") while any
	// process is still there -- which is where `docker exec` puts one.
	// Measured 2026-12-23: with execs running as it started, 13 of 37 starts
	// logged seven such refusals; with none, 0 of 11; with `docker cp`, 0 of
	// 23. The same seven lines are in the log of the CI cluster whose kubelet
	// then gave up with "missing controllers".
	var adminCert, adminKey, serverCA []byte
	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("k3s did not write its certificates within %s; check `docker logs %s`",
				e.cfg.Timeout, cl.Container)
		}
		var err error
		adminCert, err = e.docker.ReadFile(ctx, cl.Container, AdminCertPath)
		if err == nil {
			adminKey, err = e.docker.ReadFile(ctx, cl.Container, AdminKeyPath)
		}
		if err == nil {
			serverCA, err = e.docker.ReadFile(ctx, cl.Container, ServerCAPath)
		}
		if err == nil && len(adminCert) > 0 && len(adminKey) > 0 && len(serverCA) > 0 {
			break
		}
		if errors.Is(err, docker.ErrUnavailable) {
			return err // Docker went away; no point waiting
		}
		if err := e.ended(ctx, cl); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}

	cl.CA, cl.Cert, cl.Key = serverCA, adminCert, adminKey
	cl.Kubeconfig = RenderKubeconfig(cl.Name, cl.Port, serverCA, adminCert, adminKey)
	// And into the registry, which is where a credentials call reads them
	// from. This is the field that matters most: an unwritten kubeconfig
	// makes a cluster that is running perfectly well report
	// ClusterNotReady for ever.
	e.clusters.update(cl.ResourceID, func(stored *Cluster) {
		stored.CA, stored.Cert, stored.Key = serverCA, adminCert, adminKey
		stored.Kubeconfig = cl.Kubeconfig
		stored.Port = cl.Port
	})

	// 2. Wait for the API to answer through the PUBLISHED port, which is the
	// path kubectl will actually take. Checking readiness inside the container
	// would not prove the port mapping works.
	client, err := apiClient(serverCA, adminCert, adminKey)
	if err != nil {
		return fmt.Errorf("building a client for the new cluster: %w", err)
	}
	url := fmt.Sprintf("https://127.0.0.1:%d/readyz", cl.Port)
	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("the cluster API did not become ready within %s; check `docker logs %s`",
				e.cfg.Timeout, cl.Container)
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
		res, err := client.Do(req)
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode == 200 {
				return nil
			}
		}
		if err := e.ended(ctx, cl); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// ended says which of a cluster's containers has died, if one has. Asked by
// every loop that waits for the cluster.
func (e *Engine) ended(ctx context.Context, cl *Cluster) error {
	if err := docker.Ended(ctx, e.docker, cl.Container); err != nil {
		return fmt.Errorf("the k3s server stopped: %w", err)
	}
	for _, name := range cl.Agents {
		if err := docker.Ended(ctx, e.docker, name); err != nil {
			return fmt.Errorf("node %s stopped: %w", name, err)
		}
	}
	return nil
}

// apiClient builds an HTTPS client that trusts the cluster's CA and presents
// its admin certificate.
//
// This is how Nimbus talks to Kubernetes: plain net/http against the JSON API.
// client-go would be a third-party dependency, which CLAUDE.md rules out, and
// nothing here needs more than GETs of a few collections.
func apiClient(caPEM, certPEM, keyPEM []byte) (*http.Client, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("the cluster CA could not be parsed")
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("the cluster admin certificate could not be parsed: %w", err)
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:      pool,
			Certificates: []tls.Certificate{pair},
			MinVersion:   tls.VersionTLS12,
		}},
	}, nil
}

// watchAPIClient is the same client with NO overall timeout.
//
// `http.Client.Timeout` covers reading the BODY, and a watch's body is
// never finished -- it is a stream held open for minutes. So the
// ordinary client would kill every watch after ten seconds and send it
// back to re-list, which is strictly worse than the polling this
// replaced: the same request rate, plus a reconnect each time.
//
// A dead server is still detected, by `ResponseHeaderTimeout`: the
// headers arrive promptly or not at all, and only the body is allowed to
// take as long as it likes. That is the one timeout a streaming client
// can safely keep.
func watchAPIClient(caPEM, certPEM, keyPEM []byte) (*http.Client, error) {
	client, err := apiClient(caPEM, certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		return nil, errors.New("the API client's transport is not an *http.Transport")
	}
	tr.ResponseHeaderTimeout = 10 * time.Second
	client.Timeout = 0
	return client, nil
}

// renderKubeconfig writes a kubeconfig for the cluster.
//
// Generated with a fixed template rather than a YAML library: emitting YAML is
// string formatting, and parsing it is what the stdlib cannot do. The output
// is deterministic -- no timestamps, no map iteration -- because azurerm
// stores it and compares it on every refresh.
func RenderKubeconfig(name string, port int, caPEM, certPEM, keyPEM []byte) []byte {
	b64 := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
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
    user: clusterUser_%[1]s
current-context: %[1]s
users:
- name: clusterUser_%[1]s
  user:
    client-certificate-data: %[4]s
    client-key-data: %[5]s
`, name, port, b64(caPEM), b64(certPEM), b64(keyPEM)))
}

// --- teardown ---------------------------------------------------------------

// Stop removes the cluster's containers and its network.
//
// Found by label as well as by name. An agent left by an earlier Nimbus is in
// nobody's list: measured, a cluster created again over a stranded pair
// adopted the server container, and its delete left the agent running.
// Agents go first, so a stop cut short leaves the server to be found by.
func (e *Engine) Stop(ctx context.Context, cl *Cluster) {
	agents := append([]string(nil), cl.Agents...)
	servers := []string{cl.Container}
	if cl.ResourceID != "" {
		found, _ := e.docker.List(ctx, docker.LabelResource+"="+cl.ResourceID)
		for _, c := range found {
			switch c.Labels[docker.LabelRole] {
			case "agent":
				agents = append(agents, c.Name)
			case "server":
				servers = append(servers, c.Name)
			}
		}
	}
	done := map[string]bool{"": true}
	for _, name := range append(agents, servers...) {
		if !done[name] {
			done[name] = true
			_ = e.docker.Remove(ctx, name)
			e.forgetRoutes(name)
		}
	}
	// The network only exists for this cluster, so it goes too. Removing one
	// still in use fails harmlessly and is ignored.
	_ = e.docker.RemoveNetwork(ctx, cl.Network)
}
