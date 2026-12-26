// Package aws emulates the AWS APIs on one endpoint, on top of the same
// store, event bus and visualizer the Azure plugin uses.
//
// The shape of the problem is different from Azure's. There, one protocol
// (ARM over HTTPS) serves every service and the URL says what you want.
// Here, one endpoint serves several protocols -- Query/XML for EC2, IAM
// and STS, REST-XML for S3 -- and the URL frequently says nothing at all:
// every Query request is a POST to "/". The service comes out of the SigV4
// credential scope instead; see sigv4.go.
//
// Plain HTTP, not HTTPS. No AWS client refuses it the way the Azure SDKs
// refuse to talk to anything but TLS, S3 is addressed path-style so no
// bucket hostname needs a certificate, and `aws --endpoint-url
// http://localhost:4702` then works on any machine with nothing trusted.
package aws

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/funcs"
	"github.com/Asere231/nimbus/internal/engines/inflight"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/vm"
)

// DefaultAccountID is the account every emulated resource belongs to. The
// all-zeroes account is not a real one, which is the point: an ARN from
// Nimbus can never be mistaken for an ARN from AWS.
const DefaultAccountID = "000000000000"

// DefaultRegion is what a client gets when it does not say.
const DefaultRegion = "us-east-1"

// Config is how cmd/nimbus sets the server up.
type Config struct {
	// PublicURL is how clients reach this server, e.g. http://localhost:4702.
	PublicURL string
	// TLSURL is the HTTPS address of the second AWS listener, which exists
	// for the EKS OIDC issuer: `data.tls_certificate` refuses an http://
	// URL, so the issuer cannot live on PublicURL. Empty means no TLS
	// listener, and a cluster then reports no identity rather than
	// advertising a URL that refuses. See eks_oidc.go.
	TLSURL string

	// CAFile is the path to the Nimbus CA certificate, which the EKS Pod
	// Identity Webhook needs as a `caBundle`: an admission webhook must be
	// HTTPS, and the API server is handed the CA in the configuration
	// rather than having to trust it beforehand. Empty means that webhook
	// is not registered, and IRSA then works only for a pod spec that
	// declares the token volume itself. See eks_podidentity.go.
	CAFile string

	// SigningKey is the key a cluster's API server signs projected
	// service-account tokens with, and whose public half the OIDC issuer
	// publishes as a JWKS.
	//
	// Configuration rather than a setter, and that is not a style
	// preference: the k3s engine's arguments are built in New() and are
	// read by the container at start, so a key supplied afterwards would
	// never reach a cluster -- every token would be signed with k3s's own
	// key and verify against nothing, with no error anywhere. It was a
	// setter first, and that is exactly what happened.
	SigningKey *core.SigningKey
	// SSHHostKey, when set, makes every instance answer SSH on a port of
	// its own (ec2_ssh.go). Nil serves none.
	SSHHostKey ed25519.PrivateKey
	// AccountID and Region default to the constants above.
	AccountID string
	Region    string
	// DataDir, when set, is where data planes keep their bytes so they
	// survive a restart: S3 objects under {DataDir}/s3. Empty = memory.
	DataDir string

	// K3sImage and KubernetesVersion are what EKS clusters run and report.
	K3sImage          string
	KubernetesVersion string
	// ClusterPortBase is the first host port tried for a cluster's API.
	// Deliberately above Azure's, so the two clouds' clusters never race
	// for the same port.
	ClusterPortBase int
	// ClusterTimeout bounds how long a cluster may take to become ready.
	ClusterTimeout time.Duration
	// KeepClusters leaves containers running when Nimbus stops.
	KeepClusters bool
	// FunctionPortBase is the first host port tried for a Lambda
	// container's runtime emulator.
	FunctionPortBase int

	// EnforceIAM turns authorization on. With it off nothing is ever
	// refused, which is how every cloud here behaved before Milestone 13
	// and is still the default: existing examples must apply unchanged.
	EnforceIAM bool
	// Principal is who an unsigned or unmapped request is taken to be.
	// Empty means the account root, which is allowed everything -- see
	// principal.go for why that is the faithful answer and not a fudge.
	Principal string
}

// DefaultClusterPortBase starts above the range AKS uses.
const DefaultClusterPortBase = 6600

// DefaultFunctionPortBase is where Lambda containers start, well clear of
// the cluster range so a busy machine does not interleave them.
const DefaultFunctionPortBase = 9100

// Server is the AWS emulator.
type Server struct {
	// webhookDir is where each EKS cluster's webhook kubeconfigs are
	// written, mounted into every k3s container; webhookEndpoint is the
	// address those kubeconfigs name. See eks_auth.go.
	webhookDir      string
	webhookEndpoint string
	// scratch is this server's own directory for the files it needs on disk
	// when it has no data directory (core.ScratchDir), removed at Shutdown.
	scratch string

	// starts counts EKS clusters' background starts still running.
	// Nothing in production waits on it -- Shutdown is unchanged, since a
	// real start may take minutes -- it exists so a test can wait for a
	// start to finish, including the save that follows its last status
	// change. See waitForStarts.
	starts sync.WaitGroup

	// deletes gives each function's deletes their turn; see lambda_delete.go.
	deletes inflight.Group
	// eksDeleteMu serialises finishing cluster deletes; see eks_delete.go.
	eksDeleteMu sync.Mutex

	cfg     Config
	store   *core.Store
	bus     *core.Bus
	objects *objectStore
	// uploads holds multipart uploads in flight. Beside the object store
	// rather than in it: an upload is not an object until it completes.
	uploads *multipartStore
	// access holds the server access log lines not delivered yet; sequencer
	// numbers S3's events; replicating is held from an object's write to the
	// end of its copying, so that two of one key arrive in order.
	access      accessLog
	sequencerMu sync.Mutex
	sequencer   int64
	replicating sync.Mutex
	// items holds DynamoDB's rows, beside the tables themselves in the
	// store -- a table is a resource, its items are data.
	items *itemStore
	// esm holds the running stream pollers, one per event source mapping.
	// The MAPPING lives in the store and survives a restart; the goroutine
	// does not, so reattachPollers starts them again -- the log-group
	// index's lesson, one subsystem over.
	esm *pollers
	// streams is the change log a stream-enabled table keeps. In memory
	// only, for the reason CloudWatch log events are: nothing persists
	// them, and an empty stream reads as "nothing has been written yet".
	streams *streamStore
	// sessionSecretOnce guards the secret a session token's deadline is
	// MAC'd with. Derived lazily rather than in New, because it needs the
	// signing key, which `useSigningKey` may set after New -- the
	// "configuration settled after the thing that reads it" trap, avoided
	// by not reading it until a token is actually minted. See
	// sessiontoken.go.
	sessionSecretOnce  sync.Once
	sessionSecretValue []byte

	// signing is the key k3s signs projected service-account tokens with
	// and whose public half the JWKS publishes. nil when no cluster has
	// needed one.
	signing *core.SigningKey
	// queues holds SQS's messages, and events Lambda's waiting ones.
	queues, events *messageStore
	versionStarts  sync.Map // version ARN to the lock its start holds
	asyncOnce      sync.Once
	asyncBusy      sync.Map       // the functions whose events are being run
	asyncWork      sync.WaitGroup // events being run, and mappings' pollers
	// life ends when Nimbus begins to stop, which is what a request that
	// waits, and work that runs behind one, look at.
	life    context.Context
	endLife context.CancelFunc
	// lambda runs the functions, and logs holds what they printed.
	lambda *funcs.Engine
	logs   *logStore
	// k3s runs the EKS clusters. The same engine Azure's AKS uses, which
	// knows about neither -- see internal/engines/k3s.
	k3s *k3s.Engine

	// awsAuthReader reads a cluster's aws-auth ConfigMap. Unexported and
	// nil in production, where awsAuth() calls readAWSAuth; a test sets
	// it to stand in for the cluster's API server, because the token
	// webhook's CONFIG_MAP decision is otherwise only reachable with a
	// real k3s running. See eks_awsauth.go.
	awsAuthReader func(context.Context, string) (awsAuthMappings, error)
	// vms runs the EC2 instances, on the engine every cloud's instances
	// use. vmMu is held across check-and-act on one: a boot or a stop that
	// overtakes a terminate leaves a container running after a destroy
	// reported success, which is the lost update at engine level.
	vms  *vm.Engine
	vmMu sync.Mutex

	// netMu is held by whatever changes a part of a VPC (ec2_network.go).
	// vmMu may be held when it is taken, never the other way round.
	netMu sync.Mutex
	// verbs numbers each instance's stop, start, reboot and terminate as
	// they are asked for, so that their background work, which may run in
	// any order, carries out only the newest. See ec2_verbs.go.
	verbs instanceVerbs
	// instanceWork runs a verb's background work. Nil is s.background; a
	// test sets it to hold the work and run it in an order of its choosing.
	instanceWork func(func())
	// inflight counts the invocations running right now, per function,
	// which is what makes reserved concurrency a real ceiling rather
	// than a stored number. Deliberately NOT persisted: it describes
	// this instant, and after a restart genuinely nothing is running --
	// the opposite of the CloudWatch log-group index, which had to be
	// reattached precisely because it described persisted state.
	inflight *inFlight
	// layerMu is held across allocating a layer's next version number.
	// The number is derived from what the store already holds, so two
	// concurrent publishes would otherwise both see the same highest one
	// and the second would overwrite the first -- the lost update this
	// project has a rule about, here on a counter rather than a body.
	layerMu sync.Mutex
	// policies compiles IAM documents once per distinct document set.
	// Keyed by the documents themselves, so there is no invalidation to
	// get wrong -- see authz_iam.go.
	policies *policyCache
}

// New builds the server and makes sure the account exists.
// clusterPortBase is where a cluster's API port is looked for when the
// config names none: DefaultClusterPortBase, except in this package's tests,
// whose TestMain gives each test process a range of its own. A k3s start
// does not retry on another port -- the port is already in what the client
// was told -- so test processes searching from one fixed base lost it to
// each other under load (measured 2026-12-18, up to 12 of 1400 runs).
var clusterPortBase = DefaultClusterPortBase

func New(cfg Config, store *core.Store, bus *core.Bus) *Server {
	if cfg.AccountID == "" {
		cfg.AccountID = DefaultAccountID
	}
	if cfg.Region == "" {
		cfg.Region = DefaultRegion
	}
	if cfg.ClusterPortBase == 0 {
		cfg.ClusterPortBase = clusterPortBase
	}
	s := &Server{cfg: cfg, store: store, bus: bus, scratch: scratchFor(cfg.DataDir, "aws"),
		objects: newObjectStore(cfg.DataDir), items: newItemStore(cfg.DataDir),
		streams: newStreamStore(streamsDir(cfg.DataDir)), esm: newPollers(),
		uploads: newMultipartStore(),
		logs:    newLogStore(logsDir(cfg.DataDir)), policies: newPolicyCache(),
		inflight: newInFlight(), queues: newMessageStore(cfg.DataDir, "queues"),
		events: newMessageStore(cfg.DataDir, "lambda-events")}
	s.life, s.endLife = context.WithCancel(context.Background())
	s.lambda = funcs.New(funcs.Config{
		NamePrefix:   "nimbus-lambda",
		PortBase:     orZero(cfg.FunctionPortBase, DefaultFunctionPortBase),
		StartTimeout: cfg.ClusterTimeout,
		Wanted:       store.Wanted,
		Dir:          lambdaDir(cfg.DataDir),
	}, docker.NewCLI())
	s.vms = vm.New(vm.Config{
		NamePrefix:   "nimbus-ec2",
		KeepRunning:  cfg.KeepClusters,
		StartTimeout: cfg.ClusterTimeout,
		SSH:          s.sshConfig(cfg.SSHHostKey),
		Metadata:     s.metadataConfig(),
	}, docker.NewCLI())
	s.signing = cfg.SigningKey
	k3sCfg := k3s.Config{
		Image:       cfg.K3sImage,
		Version:     cfg.KubernetesVersion,
		PortBase:    cfg.ClusterPortBase,
		Timeout:     cfg.ClusterTimeout,
		KeepRunning: cfg.KeepClusters,
		NamePrefix:  "nimbus-eks",
	}
	// The token webhook is what makes `aws eks update-kubeconfig` produce
	// a kubeconfig that works; see eks_auth.go for why nothing simpler
	// does. The file has to be mounted rather than written afterwards:
	// k3s reads its arguments at startup, so there is no moment between
	// the container existing and needing the file.
	//
	// Each cluster has its OWN pair of webhooks (who a token is, what an
	// access entry lets it do), so the arguments are per cluster and are
	// added in eks.go. What is engine-level is the DIRECTORY their
	// kubeconfigs live in, mounted once for every cluster.
	if dir, err := s.prepareWebhooks(cfg); err == nil {
		k3sCfg.ServerVolumes = map[string]string{dir: webhookDirInContainer}
	} else {
		log.Printf("nimbus: EKS webhooks disabled: %v", err)
	}
	// IRSA: make the cluster's API server sign projected tokens with the
	// key Nimbus publishes as a JWKS, so a pod's token verifies against
	// the issuer. The key files are the same for every cluster; the
	// ISSUER is per cluster and is set on the Cluster itself, in eks.go.
	// See eks_irsa.go.
	if s.signing != nil {
		k3sCfg.ServerArgs = append(k3sCfg.ServerArgs, irsaServerArgs()...)
		if k3sCfg.ServerVolumes == nil {
			k3sCfg.ServerVolumes = map[string]string{}
		}
		k3sCfg.ServerVolumes[s.signing.Private] = saSignerKeyInContainer
		k3sCfg.ServerVolumes[s.signing.Public] = saSignerPubInContainer
	}
	s.k3s = k3s.New(k3sCfg, docker.NewCLI(), store, "aws")
	s.objects.load()
	s.items.load()
	s.queues.load(func(name string) bool { return store.Exists(s.queueARN(name)) })
	s.events.load(func(target string) bool { return store.Exists(s.lambdaARN(lambdaName(target))) })
	s.events.release()
	s.ensureAccount()
	s.store.BeforeReset(s.stopForReset)
	s.store.OnReset(func([]*core.Resource) {
		s.emptyForReset()
		s.ensureAccount()
	})
	return s
}

// Start runs the background workers and returns the function that stops
// them: reattaching clusters a previous Nimbus left running, then watching
// what is inside them.
func (s *Server) Start() func() {
	ctx, cancel := context.WithCancel(context.Background())
	// Before anything is served, so that a create arriving in the first
	// moment is not taken for something a restart found.
	saved := s.savedWork()
	go func() {
		s.restoreIndexes()
		s.adoptWhenDockerAnswers(ctx, saved)
		s.k3s.Watch(ctx)
	}()
	// TTL is a BACKGROUND deletion, not a read-time filter: an expired
	// item is still there until the sweeper takes it, and its removal
	// reaches the table's stream as an ordinary REMOVE -- which is what
	// the pattern people use TTL for depends on. See dynamodb_ttl.go.
	go s.startTTLSweeper(ctx)
	// CloudWatch retention, on the same ticker shape. Nothing fires in a
	// session you are watching -- the smallest retention is a day -- which
	// is why the sweep takes a time rather than reading the clock.
	go s.startRetentionSweeper(ctx)
	// Log events to disk, on a timer rather than on every PutLogEvents: a
	// handler printing steadily would otherwise rewrite a group's whole
	// file per line. Three seconds, the cadence Log Analytics ingestion
	// already uses. See logsdisk.go.
	go s.startLogFlusher(ctx)
	// Stream records, on the same shape and cadence.
	go s.startStreamFlusher(ctx)
	go s.startQueueFlusher(ctx)
	go s.deliverAccessLogsUntil(ctx.Done())
	return func() { s.endLife(); cancel() }
}

// startStreamFlusher writes changed stream records to disk until ctx is
// done.
func (s *Server) startStreamFlusher(ctx context.Context) {
	if s.streams.dir == "" {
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
			s.streams.flush()
		}
	}
}

// startLogFlusher writes changed log groups to disk until ctx is done.
func (s *Server) startLogFlusher(ctx context.Context) {
	if s.logs.dir == "" {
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
			s.logs.flush()
		}
	}
}

// reattach adopts everything a previous Nimbus left running.
//
// EVERY engine, which is the point: until this existed only clusters were
// adopted, and the other two were simply forgotten. With --persist their
// containers outlive the process by design, so forgetting them left a
// Lambda whose store entry still said Active, whose every invoke answered
// ResourceNotReadyException, and whose container a destroy could not find
// to remove -- with the thing plainly Up in `docker ps`.
//
// Synchronous, and called from the goroutine rather than being one, so a
// test can put the system in the state it means to assert about instead of
// racing a background adoption.
func (s *Server) reattach(ctx context.Context) {
	s.restoreIndexes()
	s.adopt(ctx, s.savedWork())
}

// restoreIndexes rebuilds what this process keeps beside the store. None of
// it needs Docker.
func (s *Server) restoreIndexes() {
	s.reattachLogGroups()
	// AFTER the index is rebuilt, because a group's events are only
	// restored for a group that still exists -- see logStore.load.
	s.logs.load()
	// Stream records, restored only for tables the store still holds, and
	// seeding the sequence counter from the highest number on disk so no
	// number is ever issued twice. See streamsdisk.go.
	s.streams.load(s.store)
	// A mapping survives a restart in the store; its poller does not. A
	// mapping reading Enabled and delivering nothing is the log-group
	// index's bug in another costume.
	s.reattachPollers()
	s.startAsync() // events accepted before the restart
}

// adopt is the part of a reattach that needs Docker, and does nothing when it
// is not answering: containers that cannot be asked about are not gone.
func (s *Server) adopt(ctx context.Context, w work) {
	// Deletes first, so the adoption does not bring back what is going. With
	// Docker down they say what is waiting.
	s.finishInterruptedEKSClusterDeletes(ctx)
	s.finishInterruptedLambdaDeletes(ctx)
	if s.k3s.Docker().Available(ctx) != nil {
		return
	}
	// Only this cloud's own, here and below: the store and every engine's
	// role label are shared across clouds. A cluster is `server` and a
	// Lambda and a Cloud Function are both `function`, so with Exists each
	// cloud adopted the others' and wrote its own status onto them.
	s.lambda.Reattach(ctx, w.mine)
	s.finishInstances(w, s.vms.Reattach(ctx, w.mine))
	s.finishFunctions(w)
	// Clusters last, because adopting one waits for its API, and one still
	// being created not at all: starting it again adopts what it finds.
	s.finishClusters(w)
	for _, found := range s.k3s.Reattach(ctx, func(id string) bool { return w.mine(id) && !w.clusters[id] }) {
		s.setClusterStatus(found.Cluster.ResourceID, found)
	}
	s.finishInterruptedChildDeletes(ctx)
	s.finishClusterChildren(w)
}

// reattachLogGroups rebuilds the in-memory index of log groups from the
// store.
//
// A log group's existence lives in two places: the resource in core.Store,
// which persists, and logStore's own map of groups to streams, which is
// memory -- and the latter is what DescribeLogGroups reads. So a restart
// used to leave the store holding a group that nothing could see, and
// Terraform recreated a resource that was right there:
//
//	# aws_cloudwatch_log_group.fn has been deleted
//
// This is the engine-reattach lesson about something that is not an engine.
// An in-memory index over persisted state needs rebuilding exactly as an
// engine's registry does, and for the same reason -- the store survives and
// the index does not.
//
// Only the group is restored, not its events: nothing persists log lines,
// and an empty group reads as "nothing has run yet", which after a restart
// is true of the process doing the reading.
func (s *Server) reattachLogGroups() {
	groups := s.store.List(func(r *core.Resource) bool {
		// The TYPE, not something looser: a Lambda's ARN and its log
		// group's differ by one segment, so anything matching on the id
		// would sooner or later invent a group from a function.
		return r.Cloud == "aws" && r.Type == typeLogGroup && r.Name != ""
	})
	for _, res := range groups {
		s.logs.ensureGroup(res.Name)
	}
}

// setClusterStatus records what reattaching found. A container that is
// gone or unreachable means a FAILED cluster: the resource is what the
// provider reads, so it has to say so rather than claim ACTIVE.
func (s *Server) setClusterStatus(clusterARN string, found k3s.Found) {
	_ = s.store.Update(clusterARN, func(body map[string]any) error {
		if body["status"] == eksDeleting {
			return errEKSDeleting // accepted while the adoption was waiting
		}
		if found.Ready {
			body["status"] = "ACTIVE"
			body["endpoint"] = fmt.Sprintf("https://127.0.0.1:%d", found.Cluster.Port)
			body["certificateAuthority"] = map[string]any{
				"data": base64.StdEncoding.EncodeToString(found.Cluster.CA),
			}
		} else {
			body["status"] = "FAILED"
		}
		return nil
	})
}

// Shutdown stops the clusters this cloud started, unless they are meant to
// outlive Nimbus.
func (s *Server) Shutdown(ctx context.Context) {
	// Log events first, and ABOVE the --persist return below: --persist is
	// precisely when they are wanted, and this function leaves early for
	// it. That early return is the trap `funcs.Engine.Stop` and
	// `run.Engine.Stop` both fell into -- a check below it never runs in
	// the one mode it was written for.
	//
	// But after what still writes them: Lambda's events and the mappings'
	// pollers send to queues and log, and what they left after the files were
	// written was lost. The pollers stop whatever --persist says, being
	// goroutines of this process and not containers that outlive it.
	s.endLife()
	s.stopPollers()
	s.waitAsync(ctx)
	s.deliverAccessLogs(time.Now())
	s.logs.flush()
	s.streams.flush()
	s.queues.flush()
	s.events.flush()

	if s.cfg.KeepClusters {
		return
	}
	s.deletes.Wait(ctx)
	s.k3s.Shutdown(ctx)
	s.shutdownLambdas(ctx)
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

// UseDocker swaps the Docker client, for tests.
func (s *Server) UseDocker(d docker.Client) {
	s.k3s.SetDocker(d)
	s.lambda.SetDocker(d)
	// The vm engine too. It was missed, which meant `s.vms` kept the real
	// CLI through every test that called this -- exactly what the comment
	// in newLambdaTestServer says must never happen, since a handler that
	// starts a container would leave it running after the package passed.
	// Azure and GCP both swap all three; AWS was the odd one out.
	s.vms.SetDocker(d)
}

// K3s exposes the engine, which the EKS tests drive directly.
func (s *Server) K3s() *k3s.Engine { return s.k3s }

// AccountID is the account this server issues ARNs for.
func (s *Server) AccountID() string { return s.cfg.AccountID }

// ServeHTTP routes every request and records it on the event bus, the same
// way the Azure server does, so both clouds fill one activity feed.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: 200}
	r, trace := core.TrackReached(r)
	core.CalledBy(r, s.callerResource(r))
	note := s.route(rec, r)
	s.bus.Publish(core.Event{
		Kind:       "request",
		Action:     "call",
		Cloud:      "aws",
		Method:     r.Method,
		Path:       r.URL.Path,
		ResourceID: trace.Resource,
		CallerID:   trace.Caller,
		Status:     rec.status,
		DurationMs: float64(time.Since(start).Microseconds()) / 1000,
		Note:       note,
	})
}

// route dispatches on the service in the credential scope, and returns the
// note that goes in the activity feed.
func (s *Server) route(w http.ResponseWriter, r *http.Request) string {
	// The EKS webhooks are Nimbus's own, not AWS APIs, so they are matched
	// before anything looks at a credential scope. The pod identity
	// webhook goes one step further: it is called by a cluster's API server over TLS, and it is the
	// cluster that presents a credential here rather than the other way
	// round. See eks_podidentity.go.
	if name, ok := websiteBucket(r); ok {
		// A bucket's website has a hostname of its own. See s3_website.go.
		return s.serveWebsite(w, r, name)
	}
	if strings.HasPrefix(r.URL.Path, podIdentityPrefix) {
		return s.servePodIdentity(w, r)
	}
	if strings.HasPrefix(r.URL.Path, fargatePrefix) {
		return s.serveFargate(w, r)
	}
	// A cluster's own token-review and authorize webhooks, called by its
	// API server, which signs nothing. AFTER the pod identity webhook,
	// whose prefix sits inside this one. See eks_auth.go.
	if strings.HasPrefix(r.URL.Path, eksWebhookPrefix) {
		return s.serveEKSWebhook(w, r)
	}
	// The OIDC issuer's documents, routed before anything looks at a
	// credential scope for the same reason: they are fetched by clients
	// that sign nothing -- a Terraform data source, a Kubernetes API
	// server, an SDK verifying a token. See eks_oidc.go.
	if strings.HasPrefix(r.URL.Path, oidcPrefix) {
		return s.serveOIDC(w, r)
	}
	// A Lambda function URL, for the same reason: it is called by
	// whatever holds the URL -- a browser, curl, another service -- and
	// `AuthType: NONE` means it carries no credentials at all, so there
	// is no credential scope to route on. See lambda_url.go.
	if strings.HasPrefix(r.URL.Path, lambdaURLPrefix) {
		return s.serveFunctionURL(w, r)
	}
	service := serviceOf(r)
	if service == "s3" && r.Header.Get("Authorization") == "" && r.Method == http.MethodOptions {
		// Asked of the header and not of the query: a browser asks about a
		// presigned URL with the whole of it.
		return s.s3Preflight(w, r)
	}
	if service == "s3" && r.Header.Get("Origin") != "" {
		// Before anything can refuse: a browser hides a refusal without them.
		name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		s.crossOrigin(w, r, name)
	}
	if service == "s3" {
		id := s3RequestID()
		w.Header().Set("x-amz-request-id", id)
		w.Header().Set("x-amz-id-2", s3HostID(id))
		name, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		var done func()
		w, done = s.logged(w, r, name, key, "REST")
		defer done()
	}

	// A presigned URL's deadline, checked before anything else looks at
	// the request. This is AUTHENTICATION rather than authorization -- an
	// expired URL is not a caller whose permissions are in question, it
	// is a credential that has stopped being one -- so it is enforced
	// whether or not --enforce-iam is on, exactly as a storage SAS is on
	// the Azure side. A request carrying no presigned credentials is
	// untouched. See presign.go.
	if e := checkPresign(r, time.Now()); e != nil {
		w.Header().Set(deniedReasonHeader, e.Message)
		s.writeServiceError(w, service, e)
		return "presigned URL refused: " + e.Message
	}

	// A temporary credential's deadline, beside the presigned one and for
	// the same reason: an expired credential is not a caller whose
	// permissions are in question, it is a credential that has stopped
	// being one, so it is refused whether or not --enforce-iam is on. A
	// request carrying no session token, or one with no deadline in it --
	// which is every example here, and a Lambda -- is untouched. See
	// sessiontoken.go.
	if e := s.checkSessionToken(r, time.Now()); e != nil {
		w.Header().Set(deniedReasonHeader, e.Message)
		s.writeServiceError(w, service, e)
		return "expired session credential: " + e.Message
	}

	// Authorization, in one place in front of every service rather than
	// as a call each handler has to remember -- a handler that forgets to
	// ask would be a silent grant. With --enforce-iam off this returns
	// immediately and nothing below can tell the difference.
	//
	// The body is buffered first for everything except S3, because
	// readParams and readJSON consume it and the check needs to see it
	// too; S3's bodies are the large ones and it needs none of it to know
	// what is being asked. See authz_request.go.
	if s.cfg.EnforceIAM {
		var buffered []byte
		if service != "s3" {
			var err error
			if buffered, err = bufferBody(r); err != nil {
				writeError(w, service, errorf(400, "MalformedInput", "reading the request: %v", err))
				return "unreadable request body"
			}
		}
		denial, note := s.authorize(r, service)
		// Put the body back for the handler: working out which permission
		// the request needs reads it to EOF.
		restoreBody(r, buffered)
		if denial != nil {
			// A HEAD response carries NO BODY, by HTTP's own rule, so the
			// error document is discarded and the SDK reports only
			// "Forbidden: Forbidden" -- measured against aws provider
			// 5.100.0, where a denied HeadObject during a refresh says
			// exactly that and nothing about which permission was
			// missing. Real S3 is no better. The reason is in the
			// activity feed, and this header is the only way it can
			// reach a person reading the response itself.
			w.Header().Set(deniedReasonHeader, denial.Message)
			s.writeServiceError(w, service, denial)
			return note
		}
	}

	switch service {
	case "sts":
		return s.serveSTS(w, r)
	case "ec2":
		return s.serveEC2(w, r)
	case "s3":
		return s.serveS3(w, r)
	case "iam":
		return s.serveIAM(w, r)
	case "eks":
		return s.serveEKS(w, r)
	case "dynamodb":
		return s.serveDynamoDB(w, r)
	case "lambda":
		return s.serveLambda(w, r)
	case "logs":
		return s.serveLogs(w, r)
	case "sqs":
		return s.serveSQS(w, r)
	default:
		// A service nobody has built. 400 rather than 501, because
		// measured against aws-cli a 5xx is retried five times with
		// backoff: one legible line in the activity feed instead of five,
		// and the feed stays the to-do list.
		writeError(w, "", errorf(400, "InvalidAction",
			"Nimbus does not emulate the %q service", service))
		return "unrecognised service " + service
	}
}

// actionOf is the Action parameter, for the feed's benefit. A request whose
// body cannot be read at all still gets a name.
func actionOf(r *http.Request) string {
	if r.Method == http.MethodGet || r.Method == http.MethodPut || r.Method == http.MethodHead {
		// REST services say what they want with the method and the path.
		return r.Method + " " + r.URL.Path
	}
	p, err := readParams(r)
	if err != nil || p.str("Action") == "" {
		return r.Method + " " + r.URL.Path
	}
	return p.str("Action")
}

// ensureAccount puts the account in the store, so the graph has a root to
// hang VPCs and buckets off. Azure does the same with its subscription.
func (s *Server) ensureAccount() {
	id := s.accountARN()
	if s.store.Exists(id) {
		return
	}
	body, _ := json.Marshal(map[string]any{
		"id":        id,
		"accountId": s.cfg.AccountID,
		"name":      "Nimbus Local",
		"region":    s.cfg.Region,
		"arn":       id,
	})
	s.store.Put(&core.Resource{
		Cloud: "aws", ID: id, Type: "AWS::Account",
		Name: s.cfg.AccountID, Backing: "state", Body: body,
	})
}

func (s *Server) accountARN() string {
	return "arn:aws:iam::" + s.cfg.AccountID + ":root"
}

// statusRecorder remembers the status for the activity feed.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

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

// useSigningKey is for tests that build a server and then want an issuer.
// Unexported deliberately: production supplies the key through Config,
// because the k3s arguments are built in New(), so there must be no
// exported way to set it late. See Config.SigningKey.
func (s *Server) useSigningKey(k *core.SigningKey) { s.signing = k }

// SigningKey is what the EKS engine passes to k3s.
func (s *Server) SigningKey() *core.SigningKey { return s.signing }
