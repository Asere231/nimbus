// Package gcp emulates the Google Cloud APIs on one endpoint, on top of the
// same store, event bus and visualizer the other two clouds use.
//
// After Azure's one protocol and AWS's four, GCP is the straightforward
// one: REST-JSON everywhere, and the PATH says which service and which
// resource. No signature has to be parsed to find out what was asked --
// `/compute/v1/projects/{p}/global/networks/{n}` says it.
//
// Three things are different enough to be worth stating up front, all of
// them measured against the google provider 6.x rather than read in the
// documentation:
//
//   - **The provider makes NO startup calls.** azurerm probes, the aws
//     provider reads three VPC attributes nobody asked about; google goes
//     straight to the resource it was told to create. A whole apply of five
//     resources is fifteen requests.
//
//   - **An operation that is already DONE is never polled.** Compute writes
//     answer with an Operation object; the provider reads its `status`, and
//     when that says DONE on the spot it never fetches the operation URL at
//     all. The endpoint still exists, because a client that does poll must
//     find it, but the fast path needs nothing.
//
//   - **Identity is a self link**, a full URL, which is what goes in the
//     store as the resource ID -- as core.Resource's own comment has said
//     since Milestone 1.
//
// Plain HTTP, like AWS. The provider's *_custom_endpoint settings and
// gcloud's api_endpoint_overrides both take any URL, buckets are addressed
// by path (/storage/v1/b/{bucket}) so no name needs a certificate, and
// nothing has to be trusted on the machine.
package gcp

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/batch"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/inflight"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/run"
	"github.com/Asere231/nimbus/internal/engines/vm"
)

// DefaultProjectID is the project everything belongs to when a client does
// not say. Not a real project id, which is the point.
const DefaultProjectID = "nimbus-local"

// DefaultProjectNumber is the numeric id GCP gives a project. It comes back
// as a STRING in most APIs and as a number in a few, which is a trap of its
// own; see numberString.
const DefaultProjectNumber = "100000000001"

// DefaultRegion and DefaultZone are what a client gets when it does not say.
const (
	DefaultRegion = "us-central1"
	DefaultZone   = "us-central1-a"
)

// Config is how cmd/nimbus sets the server up.
type Config struct {
	// PublicURL is how clients reach this server, e.g. http://localhost:4703.
	// Every self link Nimbus hands out is built from it, so a client that
	// follows one comes back here.
	PublicURL string
	// ProjectID, Region and Zone default to the constants above.
	ProjectID string
	Region    string
	Zone      string
	// DataDir, when set, is where Cloud Storage keeps object bytes so they
	// survive a restart. Empty = memory.
	DataDir string

	// K3sImage and KubernetesVersion are what GKE clusters run and report.
	K3sImage          string
	KubernetesVersion string
	// ClusterPortBase is the first host port tried for a cluster's API
	// server. Above AWS's 6600, so three clouds' clusters never race for
	// the same port in one process.
	ClusterPortBase int
	// FunctionPortBase is the first host port tried for a Cloud Function.
	// Separate from ServicePortBase so the two engines never search the
	// same range at the same time.
	FunctionPortBase int
	// ServicePortBase is the first host port tried for a Cloud Run
	// container, clear of Lambda's range for the same reason.
	ServicePortBase int
	// ClusterTimeout bounds how long a cluster may take to become ready.
	ClusterTimeout time.Duration
	// KeepClusters leaves containers running when Nimbus stops.
	KeepClusters bool

	// EnforceIAM turns IAM evaluation on. With it off nothing is ever
	// refused, which is how this cloud behaved before Milestone 14 and is
	// still the default.
	EnforceIAM bool
	// Principal is the member a request with no member-shaped token is
	// taken to be. Empty means the default identity, which holds no
	// bindings and is unrestricted -- see principal.go.
	Principal string

	// SigningKey signs the ID tokens the OAuth endpoint issues, and its
	// public half is served as the JWKS.
	//
	// Configuration rather than a setter, for the reason M25 learned the
	// hard way on the AWS side: a key supplied after New() would arrive
	// after everything that reads it has already been built.
	SigningKey *core.SigningKey
	// CAFile is Nimbus's CA certificate, which an identity provider on this
	// machine may have its certificate from.
	CAFile string
	// SSHHostKey, when set, makes every instance answer SSH on a port of
	// its own (instance_ssh.go). Nil serves none.
	SSHHostKey ed25519.PrivateKey
}

// Port bases, each above the cloud before it.
const (
	DefaultClusterPortBase  = 6700
	DefaultServicePortBase  = 9300
	DefaultFunctionPortBase = 9400
)

// Server is the GCP emulator.
type Server struct {
	cfg Config
	// gkeWebhookDir holds each GKE cluster's two webhook kubeconfigs, and
	// gkeWebhookEndpoint is the address a cluster reaches them on from
	// inside Docker. See gke_access.go.
	gkeWebhookDir string
	// scratch is this server's own directory for the files it needs on disk
	// when it has no data directory (core.ScratchDir), removed at Shutdown.
	scratch            string
	gkeWebhookEndpoint string
	store              *core.Store
	// deletes gives each resource's deletes their turn; see delete.go.
	deletes inflight.Group
	bus     *core.Bus
	objects *objectStore
	// tokens are the access tokens minted at the OAuth endpoint. In
	// memory on purpose -- see tokens.go: the authority lives in the
	// service-account key, which persists, so a restart costs a client
	// one refresh rather than its identity.
	tokens *tokenRegistry
	// signing signs ID tokens, and publishes its public half as the JWKS.
	// Nil when Nimbus has no key, and then a target_audience request is
	// refused by name rather than answered with something unsigned.
	signing *core.SigningKey
	// kmsSecret is what Cloud KMS key material is worked out from, and kmsMu
	// keeps two creates of one name apart.
	kmsSecret []byte

	// identities is the metadata servers of pods; see gke_identity.go.
	identities *podIdentities
	kmsMu      sync.Mutex
	// operations are kept here rather than in the store; see
	// operations.go for why. lros are the other kind -- see lro.go.
	operations *operations
	lros       *lros
	// messages holds Pub/Sub's, beside the store rather than in it: a
	// topic is a resource, the messages on it are data.
	messages *messageStore
	// k3s runs the GKE clusters, services the Cloud Run containers. Both
	// engines are shared with the other clouds and know about none of them.
	k3s      *k3s.Engine
	services *run.Engine
	// jobs runs the executions of Cloud Run jobs, and jobMu makes one at a
	// time; see run_executions.go.
	jobs  *batch.Engine
	jobMu sync.Mutex
	// functions is a SECOND instance of the run engine, with its own role
	// label. Sharing one instance with Cloud Run would make each adopt the
	// other's containers on a restart -- measured in Azure, where the
	// container-app engine took the function app's container and every
	// request answered "not running" while the container sat plainly Up.
	functions *run.Engine
	// vms runs the Compute instances, on the engine every cloud's
	// instances use.
	vms *vm.Engine
	// gkeMu serialises everything that starts or stops a cluster's
	// containers, scales aside. See finishClusterDelete in gke_delete.go.
	gkeMu sync.Mutex
	// clusterStarts cancels the start of a cluster being deleted.
	clusterStarts clusterStarts
	// starts counts background work still running; see background.
	starts sync.WaitGroup
	// vmMu does the same for an instance: a boot or a stop that overtakes
	// a delete leaves a container running after a destroy reported
	// success.
	vmMu sync.Mutex
	// verbs numbers each instance's stop, start and reset as they are
	// asked for, so that their background work, which may run in any
	// order, carries out only the newest. See instance_verbs.go.
	verbs instanceVerbs
	// instanceWork runs a verb's background work. Nil is s.background; a
	// test sets it to hold the work and run it in an order of its choosing.
	instanceWork func(func())
	// pubsubMu keeps a subscription's create and its topic's delete apart.
	pubsubMu sync.Mutex
	poolMu   sync.Mutex // makes a pool or a provider once
	// publishMu keeps messages in one order on every subscription.
	publishMu sync.Mutex
	// The workers that send push subscriptions their messages, by
	// subscription, and what ends them.
	pushMu   sync.Mutex
	pushers  map[string]chan struct{}
	pushing  sync.WaitGroup
	pushCtx  context.Context
	pushStop context.CancelFunc
	// rollouts holds one lock per Cloud Run service; see rolloutLock.
	rollouts sync.Map
	// runWrites keeps two writes of a Cloud Run service apart, and instances
	// is what is known about the containers behind each URL.
	runWrites sync.Mutex
	instances instanceStates
	// internalCaller marks Nimbus's own requests to a service; see mayEnter.
	internalCaller string
}

// New builds the server and makes sure the project exists.
// clusterPortBase is where a cluster's API port is looked for when the
// config names none: DefaultClusterPortBase, except in this package's tests,
// whose TestMain gives each test process a range of its own. A k3s start
// does not retry on another port -- the port is already in what the client
// was told -- so test processes searching from one fixed base lost it to
// each other under load (measured 2026-12-18, up to 12 of 1400 runs).
var clusterPortBase = DefaultClusterPortBase

func New(cfg Config, store *core.Store, bus *core.Bus) *Server {
	if cfg.ProjectID == "" {
		cfg.ProjectID = DefaultProjectID
	}
	if cfg.Region == "" {
		cfg.Region = DefaultRegion
	}
	if cfg.Zone == "" {
		cfg.Zone = DefaultZone
	}
	if cfg.ClusterPortBase == 0 {
		cfg.ClusterPortBase = clusterPortBase
	}
	if cfg.FunctionPortBase == 0 {
		cfg.FunctionPortBase = DefaultFunctionPortBase
	}
	if cfg.ServicePortBase == 0 {
		cfg.ServicePortBase = DefaultServicePortBase
	}
	s := &Server{cfg: cfg, store: store, bus: bus, scratch: scratchFor(cfg.DataDir, "gcp"),
		objects: newObjectStore(cfg.DataDir), operations: newOperations(),
		lros: newLROs(), messages: newMessageStore(pubsubDir(cfg.DataDir)),
		tokens: newTokenRegistry(), signing: cfg.SigningKey, kmsSecret: kmsSecretFrom(cfg.SigningKey),
		internalCaller: hexID(32), identities: newPodIdentities()}

	k3sCfg := k3s.Config{
		Image:       cfg.K3sImage,
		Version:     cfg.KubernetesVersion,
		PortBase:    cfg.ClusterPortBase,
		Timeout:     cfg.ClusterTimeout,
		KeepRunning: cfg.KeepClusters,
		NamePrefix:  "nimbus-gke",
	}
	// The same token webhook EKS uses, for the same reason: a bearer token
	// a client builds for itself can never be predicted here, so the only
	// mechanism that works is the one real GKE and real EKS both use.
	// See gke_auth.go.
	//
	// Each cluster has its OWN pair of webhooks (who a token is, what IAM
	// lets it do), so the arguments are per cluster and are added in
	// gke.go; what is engine-level is the directory their kubeconfigs live
	// in, mounted once. The shared file is still written and mounted for
	// clusters started before per-cluster webhooks existed: a --persist
	// restart adopts their containers, which still name it. See
	// gke_access.go.
	k3sCfg.ServerVolumes = map[string]string{}
	if path, err := s.writeTokenWebhookConfig(cfg); err == nil {
		k3sCfg.ServerVolumes[path] = webhookPathInContainer
	} else {
		log.Printf("nimbus: GKE shared token webhook disabled: %v", err)
	}
	if dir, err := s.prepareGKEWebhooks(cfg); err == nil {
		k3sCfg.ServerVolumes[dir] = gkeWebhookDirInContainer
	} else {
		log.Printf("nimbus: GKE webhooks disabled: %v", err)
	}
	s.k3s = k3s.New(k3sCfg, docker.NewCLI(), store, "gcp")
	s.services = run.New(run.Config{
		NamePrefix:   "nimbus-run",
		PortBase:     cfg.ServicePortBase,
		StartTimeout: cfg.ClusterTimeout,
		Wanted:       store.Wanted,
	}, docker.NewCLI())

	s.jobs = batch.New(batch.Config{NamePrefix: "nimbus-runjob", Wanted: s.executionWanted, Owned: store.OwnedBy("gcp")}, docker.NewCLI())

	s.functions = run.New(run.Config{
		NamePrefix: "nimbus-gcf",
		// A base of its own, not shared with Cloud Run's. FreePort asks the
		// OS whether a port is free and a container that has just taken one
		// has not necessarily bound it yet -- so two engines searching from
		// the same base can hand out the same port, which against the Docker
		// Fake they always would.
		PortBase:     cfg.FunctionPortBase,
		StartTimeout: cfg.ClusterTimeout,
		Role:         "function",
		Wanted:       store.Wanted,
	}, docker.NewCLI())

	s.vms = vm.New(vm.Config{
		NamePrefix:   "nimbus-gce",
		KeepRunning:  cfg.KeepClusters,
		StartTimeout: cfg.ClusterTimeout,
		SSH:          s.sshConfig(cfg.SSHHostKey),
		Metadata:     s.metadataConfig(),
	}, docker.NewCLI())

	s.objects.load()
	// Backlogs are restored only for subscriptions the store still holds,
	// so this reads the store -- which core.NewStore has already loaded by
	// the time a cloud is built. See messageStore.load.
	s.messages.load(store)
	s.pushers = map[string]chan struct{}{}
	s.pushCtx, s.pushStop = context.WithCancel(context.Background())
	s.ensureProject()
	s.store.BeforeReset(s.stopForReset)
	s.store.OnReset(func([]*core.Resource) {
		s.emptyForReset()
		s.ensureProject()
	})
	s.objects.notify = s.notifyObject
	return s
}

// Start runs the background workers and returns the function that stops
// them -- reattaching clusters a previous Nimbus left running, then
// watching what is inside them. The same shape the AWS server has.
func (s *Server) Start() func() {
	ctx, cancel := context.WithCancel(context.Background())
	// Before anything is served, so that a create arriving in the first
	// moment is not taken for something a restart found.
	saved := s.savedWork()
	go func() {
		s.adoptWhenDockerAnswers(ctx, saved)
		s.k3s.Watch(ctx)
	}()
	// A subscription's backlog to disk, on a timer rather than on every
	// publish: a busy publisher would otherwise rewrite the whole queue
	// per message. Three seconds, the cadence the other two stores of
	// this kind use. See pubsubdisk.go.
	go s.startBacklogFlusher(ctx)
	go s.sweepObjects(ctx)
	go s.tend(ctx)
	go s.watchIdentities(ctx)
	s.resumePushes()
	return cancel
}

// startBacklogFlusher writes changed subscription backlogs until ctx is
// done.
func (s *Server) startBacklogFlusher(ctx context.Context) {
	if s.messages.dir == "" {
		return
	}
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			// Deliberately NO final flush here. `Shutdown` does it, and
			// it is called just after the cancel that lands us in this
			// branch -- so flushing here RACES it and wins in the worst
			// way: this goroutine takes the dirty set under the lock and
			// then writes outside it, so Shutdown's own flush finds
			// nothing to do and the process exits before the write
			// lands. Measured -- killing Nimbus within a tick of a write
			// left no file at all, while waiting four seconds for a tick
			// wrote one. Nobody waits for this goroutine; the ordered,
			// synchronous flush is the one that can be relied on.
			return
		case <-t.C:
			s.messages.flush()
		}
	}
}

// tend looks after the instances behind each URL.
func (s *Server) tend(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.tendInstances(now)
		}
	}
}

// sweepObjects does what waits for the clock in Cloud Storage.
func (s *Server) sweepObjects(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.objects.purge(now)
			s.sweepLifecycle(now)
			s.sweepKMS(now)
			s.sweepPubSub(now)
			s.sweepPools(now)
		}
	}
}

// Shutdown stops what this cloud started, unless it is meant to outlive us.
func (s *Server) Shutdown(ctx context.Context) {
	// Backlogs first, and ABOVE the --persist return below: --persist is
	// precisely when they are wanted, and this function leaves early for
	// it. That early return is the trap `funcs.Engine.Stop` and
	// `run.Engine.Stop` both fell into -- a check below it never runs in
	// the one mode it was written for.
	s.pushStop()
	s.pushing.Wait()
	s.messages.flush()

	if s.cfg.KeepClusters {
		return
	}
	s.deletes.Wait(ctx)
	s.k3s.Shutdown(ctx)
	// Cloud Functions and Cloud Run services, through the engine's
	// Shutdown, so one still STARTING is waited for and removes what it
	// made -- a function its built image too. Until 2026-12-05 these
	// looped over registered services only, and one still in its
	// readiness probe was left Up after Nimbus exited.
	s.functions.Shutdown(ctx)
	s.services.Shutdown(ctx)
	s.jobs.Shutdown(ctx)
	// And one that failed to start, which is kept for its logs and is in no
	// engine's registry.
	mine := s.store.OwnedBy("gcp")
	s.functions.Leftovers(ctx, mine)
	s.services.Leftovers(ctx, mine)
	// Instances LAST: nothing depends on one, removing one is quick, and
	// the vm engine's wait for boots still in flight then cannot spend the
	// budget the rest needs. Missing until 2026-12-04, so a SIGTERM left
	// every instance container running with nothing to remove it.
	s.vms.Shutdown(ctx)
	// The files a memory-only server kept, now nothing uses them.
	core.RemoveScratch(s.scratch)
}

// scratchFor is a server's own scratch directory when it has no data
// directory, and nothing when it has one. A failure leaves it empty, and
// what needs a file then says so where it is asked for.
func scratchFor(dataDir, cloud string) string {
	if dataDir != "" {
		return ""
	}
	dir, err := core.ScratchDir(cloud)
	if err != nil {
		log.Printf("nimbus: no scratch directory for %s: %v", cloud, err)
	}
	return dir
}

// filesDir is where this server keeps files: the data directory, or its
// scratch directory without one.
func (s *Server) filesDir() (string, error) {
	if s.cfg.DataDir != "" {
		return s.cfg.DataDir, nil
	}
	if s.scratch == "" {
		return "", fmt.Errorf("no directory to keep files in: neither a data directory nor a scratch directory")
	}
	return s.scratch, nil
}

// UseDocker swaps the Docker client, for tests.
func (s *Server) UseDocker(d docker.Client) {
	s.k3s.SetDocker(d)
	s.services.SetDocker(d)
	s.functions.SetDocker(d)
	s.jobs.SetDocker(d)
	s.vms.SetDocker(d)
}

// K3s exposes the engine, which the GKE tests drive directly.
func (s *Server) K3s() *k3s.Engine { return s.k3s }

// Services exposes the Cloud Run engine, likewise.
func (s *Server) Services() *run.Engine { return s.services }

// Functions is the engine behind Cloud Functions, separate from Services.
func (s *Server) Functions() *run.Engine { return s.functions }

// VMs exposes the instance engine, likewise.
func (s *Server) VMs() *vm.Engine { return s.vms }

// ProjectID is the project this server serves.
func (s *Server) ProjectID() string { return s.cfg.ProjectID }

// ServeHTTP routes every request and records it on the event bus, the same
// way the other two clouds do, so all three fill one activity feed.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: 200}
	r, trace := core.TrackReached(r)
	core.CalledBy(r, s.callerResource(r))
	note := s.route(rec, r)
	s.bus.Publish(core.Event{
		Kind:       "request",
		Action:     "call",
		Cloud:      "gcp",
		Method:     r.Method,
		Path:       r.URL.Path,
		ResourceID: trace.Resource,
		CallerID:   trace.Caller,
		Status:     rec.status,
		DurationMs: float64(time.Since(start).Microseconds()) / 1000,
		Note:       note,
	})
}

// route sends a request to the API that owns it; router.go decides which
// that is, and its table is where the reasoning lives.
//
// Two things are matched before any of that, because neither is a Google
// API and neither carries a path a client's endpoint setting produced: the
// GKE token-review webhook, called by a cluster's own API server, and the
// Cloud Run proxy, called by anything holding a service's URL.
func (s *Server) route(w http.ResponseWriter, r *http.Request) string {
	if note, handled := s.routeNimbusOwn(w, r); handled {
		return note
	}

	// The google provider takes the version off a custom endpoint before it
	// lists a key's versions, and does so for https alone: over http it asks
	// for /v1/v1/projects/... (6.50.0, google_kms_crypto_key's destroy).
	if strings.HasPrefix(r.URL.Path, "/v1/v1/") {
		r.URL.Path, r.URL.RawPath = strings.TrimPrefix(r.URL.Path, "/v1"), strings.TrimPrefix(r.URL.RawPath, "/v1")
	}

	parts := pathParts(r.URL.Path)
	if len(parts) == 0 {
		writeError(w, notFound("the request path is empty"))
		return "empty path"
	}

	// A batch asks for nothing itself. Its parts come back through here one
	// by one, and each is authorized as it does; see compute_batch.go.
	if r.URL.Path == computeBatchPath && r.Method == http.MethodPost {
		return s.serveComputeBatch(w, r)
	}

	// Authorization, in one place in front of every API.
	//
	// After routeNimbusOwn above, because the GKE token-review webhook and
	// the Cloud Run proxy are not Google APIs and carry no principal --
	// the same exemption AWS's webhook has.
	if s.cfg.EnforceIAM {
		if denial, note := s.authorize(r, parts); denial != nil {
			writeError(w, denial)
			return note
		}
	}

	switch apiFor(parts) {
	case apiCompute:
		return s.serveCompute(w, r, parts)
	case apiStorage:
		if parts[0] == "upload" {
			return s.serveStorage(w, r, parts[1:])
		}
		return s.serveStorage(w, r, parts)
	case apiKMS:
		return s.serveKMS(w, r, parts)
	case apiIAM:
		if parts[0] == "iam" {
			return s.serveIAM(w, r, parts[1:])
		}
		return s.serveIAM(w, r, parts)
	case apiResourceManager:
		return s.serveResourceManager(w, r, parts)
	case apiGKE:
		return s.serveGKE(w, r, parts)
	case apiPubSub:
		return s.servePubSub(w, r, parts)
	case apiRun:
		return s.serveRun(w, r, parts)
	case apiFunctions:
		return s.serveFunctions(w, r, parts)
	case apiServiceUsage:
		return s.serveServiceUsage(w, r, parts)
	case apiCloudBuild:
		return s.serveCloudBuild(w, r, parts)
	case apiKnative:
		if parts[1] == "run.googleapis.com" {
			return s.serveKnativeJobs(w, r, parts)
		}
		return s.serveKnative(w, r, parts)
	default:
		// 404 with the path named, so the activity feed reads as the to-do
		// list for the next checkpoint -- the same way AWS's InvalidAction
		// does.
		// One format rather than two. This was fmt.Sprintf into notFound,
		// which Go 1.24's vet flags as a non-constant format string -- and
		// vet is right about the SHAPE and wrong about the behaviour here,
		// because `sprintf` below returns its format verbatim when there
		// are no args. Measured both ways against this handler: a path of
		// `/nosuchapi/v1/100%` came back intact under either spelling. So
		// this is a simplification that satisfies vet, not a bug fix --
		// worth saying, because the obvious assumption is the opposite.
		e := notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
		writeError(w, e)
		return "unrecognised API " + parts[0]
	}
}

// routeNimbusOwn handles the paths that are Nimbus's rather than Google's.
// They are prefixed so they can never collide with a real API path.
func (s *Server) routeNimbusOwn(w http.ResponseWriter, r *http.Request) (string, bool) {
	switch {
	// The OAuth token endpoint, and it HAS to be here: a client fetching
	// a token has no token yet, so it cannot pass an authorization check
	// that asks who it is. The same exemption the token-review webhook
	// below has, for the same reason. Its path is Nimbus's own choice
	// rather than a client setting, because the key file Nimbus issues is
	// what tells a client where to go -- see sakeys.go.
	case r.URL.Path == TokenPath:
		return s.serveToken(w, r), true
	// A container asking who it is, which is not a request of an API.
	case strings.HasSuffix(hostOf(r), metadataHosts):
		return s.serveMetadataHost(w, r), true
	case r.URL.Path == JWKSPath:
		return s.serveJWKS(w, r), true
	// The Security Token Service's caller has no Google credential yet either.
	case r.URL.Path == stsTokenPath || r.URL.Path == stsIntrospectPath:
		return s.serveSTS(w, r), true
	case isCertsPath(r.URL.Path):
		return s.serveCerts(w, r), true
	case r.URL.Path == TokenReviewPath:
		return s.serveTokenReview(w, r), true
	case strings.HasPrefix(r.URL.Path, gkeWebhookPrefix):
		return s.serveGKEWebhook(w, r), true
	// An XML-API signed download. Matched on the SIGNATURE being present,
	// not on the path, because `/{bucket}/{object}` would otherwise
	// shadow an API prefix for a bucket called `v1`. See signedurl.go.
	case s.isXMLRequest(r, pathParts(r.URL.Path)):
		return s.serveXML(w, r), true
	case apiFor(pathParts(r.URL.Path)) == apiStorage && jsonCORS(w, r):
		return "CORS preflight", true
	case strings.HasSuffix(hostOf(r), runHosts):
		return s.serveRunHost(w, r), true
	case strings.HasPrefix(r.URL.Path, RunProxyPrefix):
		return s.serveRunProxy(w, r), true
	case strings.HasPrefix(r.URL.Path, FunctionProxyPrefix):
		return s.serveFunctionProxy(w, r), true
	case strings.HasPrefix(r.URL.Path, FunctionUploadPrefix):
		return s.serveFunctionUpload(w, r), true
	}
	return "", false
}

// ensureProject puts the project in the store, so the graph has a root to
// hang networks and buckets off. Azure does the same with its subscription
// and AWS with its account -- and all three have to exist before the first
// request, because a client that lists them and finds nothing invents
// something worse.
func (s *Server) ensureProject() {
	id := s.projectSelfLink()
	if s.store.Exists(id) {
		return
	}
	body, _ := json.Marshal(map[string]any{
		"kind":           "cloudresourcemanager#project",
		"projectId":      s.cfg.ProjectID,
		"projectNumber":  DefaultProjectNumber,
		"name":           "Nimbus Local",
		"lifecycleState": "ACTIVE",
		"createTime":     timestamp(),
		"selfLink":       id,
	})
	s.store.Put(&core.Resource{
		Cloud: "gcp", ID: id, Type: TypeProject, Name: s.cfg.ProjectID,
		Backing: "state", Body: body,
	})
}

// statusRecorder remembers the status for the activity feed.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

// Unwrap lets what a service sends in pieces through to its caller, and a
// WebSocket take the connection over.
func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusRecorder) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func sprintf(format string, args ...any) string {
	if len(args) == 0 {
		return format
	}
	return fmt.Sprintf(format, args...)
}

// timestamp is RFC3339 with milliseconds, which is how GCP stamps
// createTime and creationTimestamp.
func timestamp() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}

// lastSegment is the resource's own name out of a path or a self link.
func lastSegment(s string) string {
	s = strings.TrimSuffix(s, "/")
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return s[i+1:]
	}
	return s
}

// reattach adopts everything a previous Nimbus left running.
//
// EVERY engine, which is the point: until this existed only clusters were
// adopted, and instances and Cloud Run services were forgotten. With
// --persist their containers outlive the process by design, so forgetting
// them left a service still advertising its URL and serving nothing -- the
// proxy is built from svc.Port, and an un-adopted service has none -- and
// an instance whose container a delete could not find to remove.
//
// Synchronous, and called from the goroutine rather than being one, so a
// test can put the system in the state it means to assert about instead of
// racing a background adoption.
func (s *Server) reattach(ctx context.Context) { s.adopt(ctx, s.savedWork()) }

// adopt does nothing when Docker is not answering: containers that cannot be
// asked about are not gone.
func (s *Server) adopt(ctx context.Context, w work) {
	// A delete the last process did not finish is finished first, so the
	// adoption below does not bring its cluster back.
	s.finishInterruptedClusterDeletes(ctx)
	s.finishInterruptedDeletes(ctx)
	if s.k3s.Docker().Available(ctx) != nil {
		return
	}
	// Only this cloud's own, here and below: the store and every engine's
	// role label are shared across clouds. A cluster is `server`, a Cloud
	// Function and a Lambda are both `function`, and a Cloud Run service
	// and a container app are both `service`, so with Exists each cloud
	// adopted the others' and wrote its own status onto them.
	s.finishInstances(w, s.vms.Reattach(ctx, w.mine))
	s.services.Reattach(ctx, w.mine)
	s.functions.Reattach(ctx, w.mine)
	s.finishDeploys(w)
	s.finishExecutions(w.executions)
	// Clusters last, because adopting one waits for its API, and one still
	// being created not at all: starting it again adopts what it finds.
	s.finishClusters(w)
	for _, found := range s.k3s.Reattach(ctx, func(id string) bool { return w.mine(id) && w.clusters[id] == nil }) {
		s.setGKEStatus(found)
		// A pool's change of size is saved before it is carried out, so a
		// count that does not add up is one that was cut short.
		if r, err := s.store.Get(found.Cluster.ResourceID); err == nil && found.Ready &&
			found.RunningAgents+1 != s.wantedNodes(r.ID) {
			s.background(func() { s.rescale(r.Location, r.Name) })
		}
	}
}
