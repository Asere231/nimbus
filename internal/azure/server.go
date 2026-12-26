// Package azure emulates the Azure Resource Manager (ARM) control plane plus
// the small identity surface that SDKs and Terraform need to get a token.
package azure

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/azure/eventhubs"
	"github.com/Asere231/nimbus/internal/azure/keyvault"
	"github.com/Asere231/nimbus/internal/azure/relay"
	"github.com/Asere231/nimbus/internal/azure/servicebus"
	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/batch"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/inflight"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/run"
	"github.com/Asere231/nimbus/internal/engines/vm"
	"github.com/Asere231/nimbus/internal/mqtt"
)

// Config for the Azure emulator.
type Config struct {
	// PublicURL is how clients reach this server, e.g. https://localhost:4701.
	// It is returned as the login and Resource Manager endpoint in metadata.
	PublicURL string
	TenantID  string
	ClientID  string
	// DataDir, when set, is where the data planes keep their state so it
	// survives a restart: blob content under {DataDir}/storage, vault secrets
	// under {DataDir}/keyvault. Empty = memory only.
	DataDir string

	// PackagesDir holds the packages a web app's build may install, under
	// pip/, npm/ and nuget/: what somebody downloaded while online. Empty
	// means there are none.
	PackagesDir string

	// AMQPPort is where Service Bus and Event Hubs are served while a
	// namespace of either exists. 0 is 5671, the port their clients use.
	AMQPPort int
	// MQTTPort is where Event Grid's MQTT brokers are served while a namespace
	// has one. Zero is 8883.
	MQTTPort int

	// K3sImage is the image AKS clusters run. Pinned rather than :latest so a
	// machine that pre-pulled it stays offline-capable, and so the Kubernetes
	// version matches what kubectl expects.
	K3sImage string
	// KubernetesVersion is reported to clients; it should track K3sImage.
	KubernetesVersion string
	// ClusterPortBase is the first host port tried for a cluster's API.
	ClusterPortBase int
	// RegistryImage is the image container registries run.
	RegistryImage string
	// RegistryPortBase is the first host port tried for a registry.
	RegistryPortBase int
	// ClusterTimeout bounds how long a cluster may take to become ready.
	ClusterTimeout time.Duration
	// KeepClusters leaves k3s containers running when Nimbus stops, so a
	// restart reattaches instead of waiting for a fresh boot. Set with
	// --persist; without it clusters are torn down on exit.
	KeepClusters bool

	// EnforceIAM turns RBAC evaluation on. With it off nothing is ever
	// refused, which is how this cloud behaved before Milestone 14 and is
	// still the default: existing examples must apply unchanged.
	EnforceIAM bool
	// CAFile is the Nimbus CA certificate. An AKS cluster's webhook
	// kubeconfigs embed it, so the cluster's API server can verify Nimbus
	// when it asks who a token is and what it may do.
	CAFile string
	// Principal is the object id a request with no bearer token is taken
	// to be. Empty means the default identity, which holds no assignments
	// and is treated as unrestricted -- see principal.go.
	Principal string

	// SigningKey signs the bearer tokens the container registry verifies.
	// Shared with AWS and GCP, because it is Nimbus's own identity rather
	// than a cloud's -- see core.EnsureSigningKey.
	//
	// Settled here rather than through a setter, for the reason the AWS
	// side learned the expensive way: acr.go builds the registry
	// container's arguments, and a key supplied after New would reach no
	// container at all -- every registry would run open, with nothing
	// erroring.
	SigningKey *core.SigningKey
	// SSHHostKey, when set, makes every VM answer SSH on a port of its own
	// (vm_ssh.go). Nil serves none.
	SSHHostKey ed25519.PrivateKey
	// RegistryTokenURL is the PLAIN HTTP base a registry tells its clients
	// to fetch tokens from. Empty switches registry authentication off,
	// which is what a Nimbus with no signing key falls back to.
	//
	// It must name a host the Docker daemon can reach, which on macOS and
	// Windows is not `localhost` -- see acr_token.go, where that was
	// measured.
	RegistryTokenURL string
}

// Defaults for the AKS engine.
const (
	DefaultK3sImage          = "rancher/k3s:v1.34.12-k3s1"
	DefaultKubernetesVersion = "1.34.12"
	DefaultClusterPortBase   = 6443
	DefaultClusterTimeout    = 5 * time.Minute
)

// Server is the Azure plugin.
type Server struct {
	// streamMu guards streamStop, closed by stopStreams when Nimbus begins
	// to stop, which ends every followed container app log stream.
	streamMu       sync.Mutex
	streamStop     chan struct{}
	streamsStopped bool

	// provisions counts background Provision hooks still running. Nothing
	// in production waits on it -- a real provision may take minutes -- it
	// exists so a test can wait for one to finish, including the save that
	// follows its last state change. See waitForProvisions.
	provisions sync.WaitGroup
	// deletes gives each resource's deletes their turn, and registryStarts is
	// the registries coming up, which have no engine to keep track of them;
	// see delete.go and acr.go.
	deletes        inflight.Group
	registryStarts inflight.Group

	cfg   Config
	store *core.Store
	bus   *core.Bus
	hooks map[string]Hook
	// hookTypes maps a lower-cased registered type to the casing its hook
	// was registered under; canonicalType answers a top-level type with it.
	hookTypes map[string]string
	storage   *storage.Handler
	// Event Grid: events waiting for an attempt, one sweep at a time, and
	// the stand-in tests put in front of Nimbus's own HTTPS endpoints.
	egRetry   *egRetryQueue
	egQueues  *egQueues // pull delivery (eventgrid_namespace_queue.go)
	egSweepMu sync.Mutex
	egLocal   func(*http.Request) localReply
	keyvault  *keyvault.Handler
	// policyChanged carries a vault update's access-policy change from
	// its BeforePut to its AfterPut, which reports it (eventgrid_delivery.go).
	policyChanged sync.Map
	ops           *operations
	deploymentOps *deploymentOperations
	vaults        *deletedVaults
	deletedAPIM   *deletedVaults // soft-deleted API Management services; same shape
	docker        docker.Client
	// k3s runs the AKS clusters. The engine is shared with AWS's EKS and
	// knows nothing about either -- see internal/engines/k3s.
	k3s *k3s.Engine
	// aksWebhookDir holds every AKS cluster's two webhook kubeconfigs,
	// with --enforce-iam; empty without. See aks_access.go.
	aksWebhookDir string
	aksWebhookErr error
	// scratch is this server's own directory for the files it needs on disk
	// when it has no data directory (core.ScratchDir), removed at Shutdown.
	scratch    string
	registries *registries
	// signingKey and registryTokenDER sign the registry's bearer tokens
	// and present the signer as a certificate; see acr_token.go.
	signingKey       *core.SigningKey
	callerSecret     []byte // see callerProof
	registryTokenDER []byte
	// registryTokenCert is the PEM on disk, bind-mounted into every
	// registry container as its rootcertbundle.
	registryTokenCert string
	// vms runs the virtual machines, on the engine every cloud's
	// instances use. vmMu is held across check-and-act on one, so a boot
	// cannot overtake the delete that tears it down.
	vms     *vm.Engine
	vmMu    sync.Mutex
	vmVerbs vmVerbs
	vmWork  func(func()) // set by a test, to hold a verb's work and order it
	// apps runs the Container Apps, on the same engine Cloud Run uses --
	// see internal/engines/run, which knows about neither cloud.
	apps *run.Engine
	// funcapps is a SECOND run engine, for function apps.
	//
	// Separate from s.apps rather than shared, because the Log Analytics
	// tailer walks s.apps.All() looking for each app's environment and
	// mixing function apps into that would be muddy. Its own name prefix
	// and port base keep the two sets of containers apart.
	funcapps *run.Engine
	// siteTurns orders the starts of one site; see site_turns.go.
	siteTurns siteTurns
	// funcRoot is where function apps' deploy directories live, created
	// once per process when there is no data directory to put them under.
	funcRoot     string
	funcRootOnce sync.Once
	// funcRootTemp says funcRoot is a temporary directory this process
	// made, and so this process removes it at shutdown.
	funcRootTemp bool
	// jobs runs the executions of Container Apps jobs; see
	// job_executions.go for it and for these three. jobMu is held across
	// check-and-act on a job's history, jobRuns counts the executions this
	// process is carrying out, and jobLog guards what has been read of
	// their logs.
	jobs     *batch.Engine
	jobMu    sync.Mutex
	jobPolls jobPolls
	// appLoads is each container app's requests and scaling, and adopted is
	// closed once a restart has found what is running. Nil for a server
	// that was never Started, which has nothing to find.
	appLoads appLoads
	// tcp is the listeners of container apps with TCP ingress
	// (containerapp_tcp.go).
	tcp       tcpIngresses
	busBroker *servicebus.Broker // Service Bus's messages (servicebus.go)
	hubs      *eventhubs.Hubs    // Event Hubs' events (eventhubs.go)
	relay     *relay.Relay       // Relay's listeners (relay.go)
	amqpLn    tlsPort
	mqttMu    sync.Mutex
	mqtt      map[string]*mqtt.Broker // by namespace (mqtt.go)
	mqttLn    tlsPort
	tlsCfg    *tls.Config // for the ports that are not HTTP (SetTLS)
	systemLog systemLog
	adopted   chan struct{}
	jobRuns   sync.WaitGroup
	jobLog    jobLogCursor
	appLog    jobLogCursor // the same, for container apps
	// logs is what a Log Analytics workspace actually holds. Bounded and
	// in memory, like CloudWatch's -- see logstore.go.
	logs *logStore
}

// New creates the Azure emulator.
// clusterPortBase is where a cluster's API port is looked for when the
// config names none: DefaultClusterPortBase, except in this package's tests,
// whose TestMain gives each test process a range of its own. A k3s start
// does not retry on another port -- the port is already in what the client
// was told -- so test processes searching from one fixed base lost it to
// each other under load (measured 2026-12-18, up to 12 of 1400 runs).
var clusterPortBase = DefaultClusterPortBase

func New(cfg Config, store *core.Store, bus *core.Bus) *Server {
	if cfg.TenantID == "" {
		cfg.TenantID = DefaultTenantID
	}
	if cfg.ClientID == "" {
		cfg.ClientID = DefaultClientID
	}
	if cfg.K3sImage == "" {
		cfg.K3sImage = DefaultK3sImage
	}
	if cfg.KubernetesVersion == "" {
		cfg.KubernetesVersion = DefaultKubernetesVersion
	}
	if cfg.ClusterPortBase == 0 {
		cfg.ClusterPortBase = clusterPortBase
	}
	if cfg.RegistryImage == "" {
		cfg.RegistryImage = DefaultRegistryImage
	}
	if cfg.RegistryPortBase == 0 {
		cfg.RegistryPortBase = DefaultRegistryPortBase
	}
	if cfg.ClusterTimeout == 0 {
		cfg.ClusterTimeout = DefaultClusterTimeout
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	s := &Server{
		cfg: cfg, store: store, bus: bus,
		hooks:         map[string]Hook{},
		hookTypes:     map[string]string{},
		storage:       storage.NewHandler(storage.NewStore()),
		keyvault:      keyvault.NewHandler(keyvault.NewStore()),
		ops:           newOperations(),
		deploymentOps: newDeploymentOperations(),
		vaults:        newDeletedVaults(),
		deletedAPIM:   newDeletedVaults(),
		docker:        docker.NewCLI(),
		registries:    newRegistries(),
		signingKey:    cfg.SigningKey,
		callerSecret:  callerSecretFrom(cfg.SigningKey),
	}
	// Key Vault BACKUP sealing. Derived from the signing key, which lives
	// in --home, so a backup taken before a restart opens after one even
	// without --persist -- and two Nimbus installs necessarily derive
	// different secrets, which is what makes a sealed backup
	// non-portable between them. With no signing key the handler keeps
	// the per-process secret NewHandler gave it, so backup still works.
	if cfg.SigningKey != nil {
		if err := s.keyvault.UseSigningKey(cfg.SigningKey); err != nil {
			log.Printf("nimbus: could not derive the Key Vault backup secret: %v", err)
		}
	}
	// The certificate the registry verifies tokens against, issued once
	// and read by the container at startup. A failure here switches
	// registry authentication off rather than leaving a registry
	// configured to verify tokens nobody can sign -- which would refuse
	// every pull with an error naming nothing.
	if cfg.SigningKey != nil && cfg.RegistryTokenURL != "" {
		if path, der, err := cfg.SigningKey.EnsureCertificate(); err == nil {
			s.registryTokenDER = der
			s.registryTokenCert = path
		}
	}
	// AKS in-cluster authorization (aks_access.go): every cluster's webhook
	// kubeconfigs live in one directory, mounted for the engine. Only
	// with --enforce-iam; without it a cluster is started exactly as it
	// always was.
	var aksVolumes map[string]string
	if cfg.EnforceIAM {
		// A failure is kept rather than logged: it is reported to the
		// client whose cluster create it refuses, which is the one
		// place it means something.
		if err := s.prepareAKSWebhooks(); err != nil {
			s.aksWebhookErr = err
		} else {
			aksVolumes = map[string]string{s.aksWebhookDir: aksWebhookDirInContainer}
		}
	}
	s.k3s = k3s.New(k3s.Config{
		Image:         cfg.K3sImage,
		Version:       cfg.KubernetesVersion,
		PortBase:      cfg.ClusterPortBase,
		Timeout:       cfg.ClusterTimeout,
		KeepRunning:   cfg.KeepClusters,
		NamePrefix:    "nimbus-aks",
		ServerVolumes: aksVolumes,
	}, s.docker, store, "azure")
	s.vms = vm.New(vm.Config{
		NamePrefix:   "nimbus-vm",
		KeepRunning:  cfg.KeepClusters,
		StartTimeout: cfg.ClusterTimeout,
		SSH:          s.sshConfig(cfg.SSHHostKey),
		Metadata:     s.metadataConfig(),
	}, s.docker)
	// Container Apps, on the engine Cloud Run uses. Its port base sits
	// above GCP's so two clouds' service containers never race for one.
	s.apps = run.New(run.Config{
		NamePrefix:   "nimbus-aca",
		PortBase:     DefaultContainerAppPortBase,
		StartTimeout: cfg.ClusterTimeout,
		Wanted:       s.appWanted,
	}, s.docker)
	s.funcapps = run.New(run.Config{
		NamePrefix:   "nimbus-fnapp",
		PortBase:     DefaultFunctionAppPortBase,
		StartTimeout: cfg.ClusterTimeout,
		// Its own role, so the container-app engine above cannot adopt
		// its containers on a restart and vice versa.
		Role:   roleFunctionApp,
		Wanted: store.Wanted,
	}, s.docker)
	s.jobs = batch.New(batch.Config{NamePrefix: "nimbus-job", Wanted: s.executionWanted, Owned: s.store.Exists}, s.docker)
	s.logs = newLogStore()
	s.logs.live = func(id string) bool { return s.workspaceCustomerIDs()[strings.ToLower(id)] != "" }
	// The challenge a Key Vault client gets points at our own login endpoint,
	// and asks for a token for a resource the vault's host ends with -- see
	// keyVaultAudience for why that has to carry our port.
	s.keyvault.Login = cfg.PublicURL + "/" + cfg.TenantID
	s.keyvault.Audience = s.keyVaultAudience()
	s.keyvault.BaseURI = s.vaultURI
	s.keyvault.Authorize = s.authorizeDataAction
	// An expired bearer is challenged rather than refused on the data
	// plane, so a client that is one token-fetch away from working gets
	// the 401 it knows how to answer. See tokenexpiry.go.
	s.keyvault.Expired = s.bearerUnusableForVault
	s.storage.Authorize = s.authorizeStorage
	s.storage.AccountSettings = s.storageAccountSettings
	// The two fields of a change feed record only the server knows: the
	// account's ARM id, which is the event's topic, and the blob's own URL.
	s.storage.ChangeFeedTopic = s.changeFeedTopic
	s.storage.ChangeFeedURL = s.changeFeedURL
	s.storage.Expired = bearerExpired
	s.storage.Bearer = s.storageBearer
	s.storage.Suffix = s.storageSuffix()
	s.storage.Challenge = "Bearer authorization_uri=" + cfg.PublicURL + "/" + cfg.TenantID +
		"/oauth2/authorize resource_id=" + storageAudience
	if cfg.DataDir != "" {
		if err := s.storage.Store().Persist(filepath.Join(cfg.DataDir, "storage")); err != nil {
			log.Printf("nimbus: storage persistence disabled: %v", err)
		}
		// Hears of a finished copy through the callbacks set below, so the
		// copies a stop cut short wait until New is done with them.
		defer s.storage.ResumeCopies()
		if err := s.keyvault.Store().Persist(filepath.Join(cfg.DataDir, "keyvault")); err != nil {
			log.Printf("nimbus: key vault persistence disabled: %v", err)
		}
		// A workspace's rows, which used not to survive a restart at all.
		// An app's console is the only record of what it did, and losing
		// it did not fail loudly: a query simply returned nothing, which
		// is indistinguishable from a workspace nobody has used.
		if err := s.logs.Persist(filepath.Join(cfg.DataDir, "loganalytics")); err != nil {
			log.Printf("nimbus: log analytics persistence disabled: %v", err)
		}
		s.forgetStrayRows()
		if err := s.systemLog.Persist(filepath.Join(cfg.DataDir, "containerapp-events")); err != nil {
			log.Printf("nimbus: container app system log persistence disabled: %v", err)
		}
	}
	s.storage.OnChange = s.mirrorDataPlaneContainer
	s.storage.OnShareChange = s.mirrorDataPlaneShare
	s.storage.OnNameChange = s.mirrorDataPlaneName
	s.storage.SetBlobRetention = s.setBlobRetention
	registerNetworkHooks(s)
	registerStorageHooks(s)
	registerBlobServiceHooks(s)
	registerFileServiceHooks(s)
	registerContainerHooks(s)
	registerQueueHooks(s)
	registerTableHooks(s)
	registerManagementPolicyHooks(s)
	registerShareHooks(s)
	registerAKSHooks(s)
	registerIdentityHooks(s)
	registerAuthorizationHooks(s)
	registerLockHooks(s)
	registerLogAnalyticsHooks(s)
	registerContainerAppHooks(s)
	registerJobHooks(s)
	s.hideStoredSecrets()
	registerKeyVaultHooks(s)
	s.warnDuplicateVaults()
	s.adoptShares()
	s.adoptContainers()
	s.adoptNames()
	registerManagementGroupHooks(s)
	registerDeploymentHooks(s)
	registerACRHooks(s)
	registerVMHooks(s)
	registerFunctionAppHooks(s)
	registerPostgresHooks(s)
	registerRedisHooks(s)
	registerEventGridHooks(s)
	registerEventGridDelivery(s)
	registerAPIMHooks(s)
	registerTrafficManagerHooks(s)

	// The default subscription exists from the start, rather than appearing
	// the first time something asks for it. `az login` lists subscriptions
	// before anything else happens: finding none, it creates a tenant-level
	// account and then uses the TENANT id as the subscription id, so every
	// resource lands under a subscription that is not the one the examples
	// and the docs name. Terraform never notices, because it is always
	// configured with an explicit subscription_id.
	s.ensureSubscription(DefaultSubscriptionID)
	s.store.BeforeReset(s.stopForReset)
	s.store.OnReset(func(gone []*core.Resource) {
		s.emptyForReset(gone)
		s.ensureSubscription(DefaultSubscriptionID)
	})
	return s
}

// Well-known IDs the emulator hands out. Any values work for clients; these
// are just stable defaults so examples can hard-code them.
const (
	DefaultTenantID       = "00000000-0000-0000-0000-000000000001"
	DefaultClientID       = "00000000-0000-0000-0000-000000000002"
	DefaultSubscriptionID = "00000000-0000-0000-0000-000000000000"
	DefaultObjectID       = "00000000-0000-0000-0000-000000000003"
)

// BlobBrowser returns the data-plane handler, which implements the visualizer's
// blob-browsing interface.
func (s *Server) BlobBrowser() *storage.Handler { return s.storage }

// SecretBrowser returns the Key Vault data-plane handler, which implements the
// visualizer's secret-browsing interface.
func (s *Server) SecretBrowser() *keyvault.Handler { return s.keyvault }

// Start begins background work: adopting clusters left running by a previous
// process, and polling each one so the visualizer sees what is inside it.
// Returns a stop function.
// useDocker swaps the Docker client, for tests.
//
// It has to reach BOTH the server and the k3s engine: the server starts
// registry containers itself while the engine starts clusters, and a test
// that set only one of them would silently talk to the real daemon
// through the other.
// useDocker swaps EVERY engine's client, which is the whole point.
//
// Missing one is a bug this project has now made twice: AWS's missed
// s.vms, so that engine kept the real CLI through every test that called
// it, and Azure's missed s.funcapps when function apps were added. A
// handler that starts a container then leaves it running after the
// package passes -- precisely what the Fake exists to prevent.
//
// TestEveryEngineGetsTheSwappedDockerClient counts the engines by
// reflection and fails if this list is shorter, so the next engine cannot
// be forgotten quietly.
func (s *Server) useDocker(d docker.Client) {
	s.docker = d
	s.k3s.SetDocker(d)
	s.vms.SetDocker(d)
	s.apps.SetDocker(d)
	s.funcapps.SetDocker(d)
	s.jobs.SetDocker(d)
}

func (s *Server) Start() func() {
	ctx, cancel := context.WithCancel(context.Background())
	// Before anything is served, so that a create arriving in the first
	// moment is not taken for something a restart found.
	s.failInterruptedDeployments()
	s.adoptEnvironments()
	saved := s.savedWork()
	s.adopted = make(chan struct{})
	go func() {
		// Adopt first, so a restart with --persist picks up existing
		// containers before the watcher starts asking about them.
		s.adoptWhenDockerAnswers(ctx, saved)
		close(s.adopted)
		// And before any app is scaled: until then every one seems to have
		// no replica.
		go s.runScaling(ctx)
		s.k3s.Watch(ctx)
	}()
	// Container app consoles into their workspaces. Its own goroutine
	// rather than a step in the one above, because k3s.Watch blocks for
	// the life of the process.
	go s.tailContainerApps(ctx)
	go s.tailJobs(ctx)
	s.reportMissedSchedules(time.Now())
	go s.runSchedules(ctx)
	go s.runEvents(ctx)
	go s.tailAKSPods(ctx)
	go s.rotateKeys(ctx)
	go s.runEventGridRetries(ctx)
	return func() {
		cancel()
		s.stopStreams()
	}
}

// Shutdown stops clusters when they are not meant to outlive Nimbus.
//
// With --persist they are deliberately left running, so a restart reattaches
// instead of waiting for a fresh k3s boot. Without it, leaving containers
// behind would be a surprise: nothing on the machine would say where they
// came from.
func (s *Server) Shutdown(ctx context.Context) {
	s.tcp.closeAll()
	s.closeMessaging()
	s.storage.WaitCopies(ctx)
	if s.cfg.KeepClusters {
		return
	}
	s.deletes.Wait(ctx)
	s.k3s.Shutdown(ctx)
	// Container apps too: a container holding a published port outlives
	// the process that started it, and the next run would either collide
	// with it or pick a different port. Through the engine's Shutdown, so
	// an app still STARTING is waited for and removes what it made: until
	// 2026-12-05 this looped over registered apps only, and an app still
	// in its readiness probe was left Up after Nimbus exited.
	s.apps.Shutdown(ctx)
	// And one that failed to start, which is kept for its logs.
	s.apps.Leftovers(ctx, s.store.OwnedBy("azure"))
	s.jobs.Shutdown(ctx)
	// Function apps, with their built images and any still starting.
	// Missing until 2026-12-04: a SIGTERM left a function app's container
	// Up and its 3 GB image behind. Then this run's deploy root, since
	// without --persist the code lives as long as the process does.
	s.funcapps.Shutdown(ctx)
	s.removeSiteLeftovers(ctx)
	s.removeSiteHomes(ctx)
	s.removeFunctionRoot()
	// Registries too. A registry container that outlives Nimbus is worse than
	// an orphaned cluster: it holds the port its login server names, so the
	// next run either collides with it or picks a different port and leaves
	// pushed images unreachable. One still starting is called off first:
	// measured 2026-12-12, a SIGTERM 0.1 s after a create left it Up.
	s.registryStarts.Close(ctx)
	for _, reg := range s.registries.all() {
		_ = s.docker.Stop(ctx, reg.Container)
		_ = s.docker.Remove(ctx, reg.Container)
	}
	// Instances LAST: nothing depends on one, removing one is quick, and
	// the vm engine's wait for boots still in flight then cannot spend the
	// budget the rest needs. Missing until 2026-12-04, so a SIGTERM left
	// every instance container running with nothing to remove it.
	s.vms.Shutdown(ctx)
	// The files a memory-only server kept, now nothing uses them.
	core.RemoveScratch(s.scratch)
}

// storageSuffix is the DNS suffix for the storage data plane, including our
// port. Clients join it as {account}.{service}.{suffix}; see the comment in
// handleMetadata for why the port belongs in it.
func (s *Server) storageSuffix() string { return withPort(StorageSuffix, s.cfg.PublicURL) }

// withPort puts our port on a data-plane suffix.
//
// Every one of Azure's data planes needs this and real Azure needs none of
// them: a client builds `{name}.{suffix}` and connects, and 443 needs root
// to bind. Three suffixes now do it -- storage, Key Vault and Container
// Apps -- which is two more than a copy of the same five lines deserves.
func withPort(suffix, publicURL string) string {
	if u, err := url.Parse(publicURL); err == nil {
		if p := u.Port(); p != "" {
			return suffix + ":" + p
		}
	}
	return suffix
}

// ServeHTTP routes every request and records it on the event bus.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: 200}
	r, trace := core.TrackReached(r)
	core.CalledBy(r, s.callerResource(r))
	note := s.route(rec, r)
	durationMs := float64(time.Since(start).Microseconds()) / 1000
	// The activity log, when a diagnostic setting asks for one. Here
	// because this is the only place that knows the status and the
	// duration -- and because the request event below is published after
	// the resource event, so correlating the two backwards finds the
	// previous call rather than this one.
	s.ingestActivity(r, rec.status, durationMs)
	// Event Grid resource events, for the same reason: only here is the
	// status known. See eventgrid_sources.go.
	s.resourceEvent(r, rec.status)
	s.bus.Publish(core.Event{
		Kind:       "request",
		Action:     "call",
		Cloud:      "azure",
		Method:     r.Method,
		Path:       r.URL.Path,
		ResourceID: trace.Resource,
		CallerID:   trace.Caller,
		Status:     rec.status,
		DurationMs: durationMs,
		Note:       note,
	})
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) (note string) {
	// The storage data plane shares this listener and is told apart by Host:
	// {account}.{service}.storage.nimbus.localhost. ARM requests arrive on the
	// plain host, so this never shadows them.
	//
	// Every hostname names a resource that the path does not, so each branch
	// says which one was reached.
	if t, ok := storage.ParseHost(r.Host, s.storageSuffix()); ok {
		core.Reached(r, s.storageAccountID(t.Account))
		return s.storage.Serve(w, r, t)
	}
	// The same trick for Key Vault: {vault}.vault.nimbus.localhost.
	if name, ok := keyvault.ParseHost(r.Host, s.keyVaultSuffix()); ok {
		if v := s.vaultResource(name); v != nil {
			core.Reached(r, v.ID)
		}
		return s.keyvault.Serve(w, r, name)
	}
	// And an Event Grid custom topic: {topic}.{region}-1.eventgrid...
	// or a namespace, whose hostname has the same shape and whose paths do not.
	if isNamespacePath(r.URL.Path) {
		if ns := s.namespaceForHost(r.Host); ns != nil {
			core.Reached(r, ns.ID)
			return s.serveNamespace(w, r, ns)
		}
	}
	// The namespace's MQTT broker has a hostname of its own.
	if isMQTTHost(r.Host) {
		return s.serveMQTTHost(w, r)
	}
	if res, ok := s.topicForHost(r.Host); ok {
		if res != nil {
			core.Reached(r, res.ID)
		}
		return s.serveTopic(w, r, res)
	}
	// Service Bus, Event Hubs and Relay: {namespace}.servicebus...
	if isMessagingHost(r.Host) {
		return s.serveMessagingHost(w, r)
	}
	// And for a container app: {app}.{envlabel}.{region}.containerapps...,
	// or the one-label {app}.containerapps... an older app was given.
	// Matched on the app's stored fqdn, never on its name alone.
	if s.isContainerAppsHost(r.Host) {
		return s.serveContainerApp(w, r, r.Host)
	}
	// And a function app: {app}.azurewebsites.nimbus.localhost. Same one
	// label, same reason.
	// The deployment site FIRST: its host ends with the functions suffix
	// too, so checking that one first would shadow it.
	if name, ok := parseAppHost(r.Host, s.scmSuffix()); ok {
		return s.serveScm(w, r, name)
	}
	if name, ok := parseAppHost(r.Host, s.functionsSuffix()); ok {
		return s.serveFunctionApp(w, r, name)
	}

	// The registry's token realm, BEFORE authorization, because the Basic
	// credentials in the request are the credential being checked -- there
	// is no caller identity to resolve yet. Same shape as AWS routing
	// AssumeRoleWithWebIdentity ahead of its SigV4 dispatch, and as the
	// token endpoint below.
	if r.URL.Path == registryTokenPath {
		s.serveRegistryToken(w, r)
		return "registry token"
	}

	// An AKS cluster's own webhooks, BEFORE authorization for the same
	// reason: the caller is the cluster's API server, which carries no
	// Entra token. See aks_access.go.
	if strings.HasPrefix(r.URL.Path, aksWebhookPrefix) {
		return s.serveAKSWebhook(w, r)
	}

	// A container app's log stream, BEFORE authorization: its credential
	// is the getAuthToken bearer, not an Entra token. getAuthToken itself
	// is an ARM action and is authorized as one.
	if strings.HasPrefix(r.URL.Path, containerAppStreamPrefix) {
		return s.serveContainerAppStream(w, r)
	}

	// Authorization, in one place in front of ARM.
	//
	// It sits AFTER the data-plane Host checks above, because a Shared Key
	// request carries no principal at all and there is nothing to evaluate
	// it against -- see authorization.go on dataActions. It sits BEFORE
	// the identity paths below, because asking for a token is the
	// bootstrap: there is no principal yet, and refusing it would make
	// the flag unusable. Same shape as AWS's token-webhook exemption.
	// The bearer token's validity window, checked before anything looks
	// at who it names. AUTHENTICATION rather than authorization, so it is
	// enforced whether or not --enforce-iam is on -- the same reasoning a
	// storage SAS's `se` and a presigned URL's deadline already follow,
	// and what real ARM does, which refuses an expired token before any
	// RBAC check runs. The identity endpoints are exempt because asking
	// for a new token is how a stale one is fixed. See tokenexpiry.go.
	if !isIdentityPath(r.URL.Path) {
		if ref := checkBearerWindow(r.Header.Get("Authorization"), time.Now()); ref != nil {
			writeError(w, ref.Status, ref.Code, "%s", ref.Message)
			return ref.Note
		}
		// The audience is per DESTINATION, so the Graph slice gets its own
		// gate rather than ARM's. az asks for a Graph token whose audience
		// is the metadata document's microsoftGraphResourceId, which ARM's
		// list does not hold -- so before this split every Graph call was
		// refused 401 before any path was looked at, which is the real
		// reason `az keyvault create --enable-rbac-authorization false`
		// failed. See graph.go.
		if isGraphPath(r.URL.Path) {
			if ref := s.checkGraphAudience(r.Header.Get("Authorization")); ref != nil {
				graphError(w, ref.Status, ref.Code, "%s", ref.Message)
				return ref.Note
			}
		} else if ref := s.checkARMAudience(r.Header.Get("Authorization")); ref != nil {
			writeError(w, ref.Status, ref.Code, "%s", ref.Message)
			return ref.Note
		}
	}

	if s.cfg.EnforceIAM {
		if denial, note := s.authorize(r); denial != nil {
			writeError(w, denial.Status, denial.Code, "%s", denial.Message)
			return note
		}
	}

	p := r.URL.Path
	switch {
	case p == "/metadata/endpoints":
		s.handleMetadata(w, r)
		return "metadata"
	case p == logIngestPath || p == LogAnalyticsPrefix+strings.TrimPrefix(logIngestPath, "/"):
		// The ingestion data plane. Routed before authorization for the
		// reason the ACR token endpoint is: the shared key in the request
		// IS the thing being checked, so asking whether this caller may
		// ingest would be asking it of a caller who has no ARM identity
		// at all.
		return s.serveLogIngest(w, r)
	case strings.HasPrefix(p, LogAnalyticsPrefix):
		// The query data plane. Reached through the metadata document's
		// logAnalyticsResourceId, which has pointed here since Milestone
		// 5 -- see logquery.go.
		return s.serveLogAnalytics(w, r)
	case strings.HasSuffix(p, "/oauth2/v2.0/token") || strings.HasSuffix(p, "/oauth2/token"):
		s.handleToken(w, r)
		return "token issued"
	case strings.HasSuffix(p, "/.well-known/openid-configuration"):
		s.handleOpenID(w, r)
		return "openid configuration"
	case strings.HasSuffix(p, "/discovery/instance"):
		s.handleInstanceDiscovery(w, r)
		return "instance discovery"
	case isGraphPath(p):
		// The Microsoft Graph slice az needs to find a caller's object id.
		return s.serveGraph(w, r)
	case isOperationPath(p):
		return s.handleOperation(w, r)
	case p == "/" || p == "":
		writeJSON(w, 200, map[string]any{"emulator": "nimbus", "cloud": "azure", "resourceManager": s.cfg.PublicURL})
		return ""
	}
	return s.handleARM(w, r)
}

// --- helpers ---------------------------------------------------------------

const operationsPath = "/providers/Microsoft.Resources/operations/nimbus-"

func isOperationPath(p string) bool {
	return strings.Contains(strings.ToLower(p), strings.ToLower(operationsPath))
}

// markAsync tells the client this was a long-running operation and where to
// poll, registering an operation that has ALREADY finished.
//
// Most writes in Nimbus really do complete before they are answered, so their
// operation is born Succeeded and the client's first poll ends it.
// Retry-After: 1 keeps clients from waiting the SDK default of 10 seconds per
// resource. Types that genuinely take time use markAsyncOperation instead.
func (s *Server) markAsync(w http.ResponseWriter, t target) {
	s.markAsyncOperation(w, t, s.ops.done(t.ID))
}

// markAsyncOperation points the client at a specific operation.
func (s *Server) markAsyncOperation(w http.ResponseWriter, t target, op *operation) {
	url := fmt.Sprintf("%s/subscriptions/%s%s%s?api-version=2020-01-01",
		s.cfg.PublicURL, t.Subscription, operationsPath, op.ID)
	w.Header().Set("Azure-AsyncOperation", url)
	w.Header().Set("Retry-After", "1")
}

// markDelete is markAsyncOperation for a delete.
//
// az's containerapp commands follow the Location header after a 202 and read
// no other: without it `az containerapp delete` and `az containerapp job
// delete` had deleted and then exited 1, "Http response lack of necessary
// header: 'location'" (az 2.90.0, 2026-12-12). It is what Microsoft.App's
// spec declares for them, and only that namespace gets it: no other client
// here has been measured missing it. az reads a 202 as "not yet" and anything
// else as the end, so the same operation answers differently there; see
// handleOperation.
func (s *Server) markDelete(w http.ResponseWriter, t target, op *operation) {
	s.markAsyncOperation(w, t, op)
	if strings.HasPrefix(strings.ToLower(t.Type), "microsoft.app/") {
		w.Header().Set("Location", w.Header().Get("Azure-AsyncOperation")+"&"+operationByStatus+"=true")
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.NewResponseController reach the real writer's Flush,
// which a followed container app log stream needs: without it the
// recorder hides Flush and not even the headers leave until the handler
// returns.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("x-ms-request-id", newUUID())
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

// writeError writes an ARM-shaped error, which SDKs parse into readable messages.
func writeError(w http.ResponseWriter, status int, code, format string, args ...any) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"code": code, "message": fmt.Sprintf(format, args...)},
	})
}

func readBody(r *http.Request) (map[string]any, error) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		// The az CLI sends a deployment's template spliced in under an
		// unquoted key; see jsonc.go. Only retried after a strict parse has
		// failed, so a well-formed body is never rewritten.
		if repaired := quoteBareKeys(data); json.Unmarshal(repaired, &m) == nil {
			return m, nil
		}
		return nil, fmt.Errorf("request body is not a JSON object: %w", err)
	}
	if m == nil {
		// A body of `null` decodes to a nil map with no error, and every
		// write path then assigns into it: until 2026-12-18 that panicked
		// the handler and the client saw the connection drop (EOF), naming
		// nothing. It is no body at all, which is the empty object.
		m = map[string]any{}
	}
	return m, nil
}

// reattach adopts everything a previous Nimbus left running.
//
// EVERY engine, which is the point: until this existed only clusters and
// registries were adopted, and VMs and container apps were forgotten. With
// --persist their containers outlive the process by design, so forgetting
// them left a container app still advertising its FQDN in the store and
// serving nothing -- the proxy a request goes through is built from
// svc.Port, and an un-adopted service has no port. The container was up,
// the resource read back perfectly, and the address did not work.
//
// Synchronous, and called from the goroutine rather than being one, so a
// test can put the system in the state it means to assert about instead of
// racing a background adoption.
func (s *Server) reattach(ctx context.Context) {
	// First, and before any engine: nothing an engine does depends on it,
	// and a deployment's state is wrong from the moment the server starts.
	s.failInterruptedDeployments()
	s.adopt(ctx, s.savedWork())
}

// adopt is the part of a reattach that needs Docker, and does nothing when it
// is not answering: containers that cannot be asked about are not gone.
func (s *Server) adopt(ctx context.Context, w work) {
	// Before any adoption, which would otherwise bring back a resource whose
	// delete was cut short. With Docker down this says what is waiting.
	s.finishInterruptedDeletes(ctx)
	if s.docker.Available(ctx) != nil {
		return
	}
	s.reattachRegistries(ctx, w.mine)
	// Only this cloud's own, here and below: the store and every engine's
	// role label are shared across clouds. A cluster is `server` and a
	// container app and a Cloud Run service are both `service`, so with
	// Exists each cloud adopted the others' and wrote its own status onto
	// them.
	s.vms.Reattach(ctx, w.mine)
	s.finishPower(ctx, w.mine)
	s.apps.Reattach(ctx, w.mine)
	// EVERY engine, which this forgot at first: without it a function app
	// came back unregistered, so requests to it 404'd while its container
	// was plainly Up and a delete could not reach it.
	s.funcapps.Reattach(ctx, w.mine)
	s.finishSiteStops(w.mine)
	s.finishExecutions(ctx, w.executions)
	// Everything unfinished is provisioned again, except a pool of a cluster
	// that is finished: that one needs its cluster adopted first. Clusters
	// are adopted last, because each waits for its API, and an unfinished
	// one not at all: provisioning it again adopts what it finds.
	unfinished, pools := map[string]bool{}, map[string][]string{}
	for _, id := range w.unfinished {
		if t, ok := parseTarget(id); ok && eq(t.Type, typeAgentPool) {
			cluster := strings.ToLower(t.ParentID)
			pools[cluster] = append(pools[cluster], id)
			continue
		}
		unfinished[strings.ToLower(id)] = true
	}
	for id := range unfinished {
		s.finishUnfinished(append([]string{id}, pools[id]...)...)
		delete(pools, id)
	}
	for _, found := range s.k3s.Reattach(ctx, func(id string) bool {
		return w.mine(id) && !unfinished[strings.ToLower(id)]
	}) {
		id := found.Cluster.ResourceID
		if !found.Ready {
			s.setProvisioningState(id, "Failed")
			continue
		}
		// An API that answers is not a cluster with its nodes. The server is
		// a node too, so the count is its agents plus one -- RUNNING agents:
		// measured 2026-12-11, an agent stopped with `docker stop` was
		// counted, and the cluster read Succeeded with that node NotReady. A
		// pool still to be finished brings its own nodes.
		have, want := found.RunningAgents+1, s.desiredNodeCount(id)
		if have < want && len(pools[strings.ToLower(id)]) == 0 {
			s.failShortCluster(id, have, want)
			continue
		}
		s.setProvisioningState(id, "Succeeded")
	}
	for _, ids := range pools {
		s.finishUnfinished(ids...)
	}
}
