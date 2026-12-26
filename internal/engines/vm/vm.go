// Package vm runs compute instances as containers, for real.
//
// An instance here is one long-lived container that boots, runs whatever
// user data it was given, and then stays up. That is the part of a virtual
// machine a local emulator can honestly provide: a process tree you can get
// a shell on, with your own script having really run in it.
//
// What it is NOT is a virtual machine. There is no kernel of its own, no
// block device, no BIOS and no SSH daemon inside -- no vendor-official base
// image ships sshd. SSH is served from the host instead (ssh.go), and
// `nimbus ssh` is `docker exec` underneath. Anything that
// depends on a real kernel (modules, mounts, systemd) will not work, and
// saying so is better than half-emulating it.
//
// Nothing here knows what cloud it is serving. The caller supplies the
// image, the user data, the keys and the metadata handler; what an instance
// id looks like, which states it moves through and what its metadata
// document contains are the plugin's business.
package vm

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"net"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/sshd"
)

const (
	DefaultStartTimeout = 3 * time.Minute

	// envUserData and envSSHKeys carry base64 into the container, where the
	// bootstrap decodes them. See boot.go for why they are not arguments.
	envUserData = "NIMBUS_USER_DATA"
	envSSHKeys  = "NIMBUS_SSH_KEYS"

	// hostFromContainer is how a container reaches the machine Nimbus runs
	// on. Inside a container localhost is the container; this name is
	// mapped on every container Nimbus starts (see docker.runArgs).
	hostFromContainer = "host.docker.internal"
)

// Config is how a cloud sets the engine up.
type Config struct {
	// NamePrefix starts every container name, so one cloud's instances are
	// recognisable and another cloud's are left alone.
	NamePrefix string
	// StartTimeout bounds how long starting an instance may take. It
	// includes pulling the image, which on a first run is most of it.
	StartTimeout time.Duration
	// KeepRunning leaves containers up when Nimbus stops.
	KeepRunning bool
	// SSH, when set, serves SSH for every instance; see ssh.go.
	SSH *SSHConfig
	// Metadata, when set, is what lets an instance keep its metadata
	// listener across a restart or a stop: the handler and the port both
	// belong to the cloud, and reattach builds its own Instance, so it has
	// nowhere else to get them.
	Metadata *MetadataConfig
}

// MetadataConfig is how a cloud lends the engine what it needs to serve an
// instance's metadata again. The same shape as SSHConfig, and for the same
// reason -- except that the port here is not merely convenient: the
// address is baked into the container's environment when the container
// starts, so a listener anywhere else is no use to it.
type MetadataConfig struct {
	// Handler returns this instance's metadata handler, or nil. Asked per
	// instance, because metadata is per instance: it answers "which
	// machine am I".
	Handler func(resourceID string) http.Handler
	// Port returns the port this instance's metadata served on before, or
	// 0.
	Port func(resourceID string) int
	// Record is told the port once metadata is listening.
	Record func(resourceID string, port int)
}

func (c Config) withDefaults() Config {
	if c.NamePrefix == "" {
		c.NamePrefix = "nimbus-vm"
	}
	if c.StartTimeout == 0 {
		c.StartTimeout = DefaultStartTimeout
	}
	return c
}

// Instance is one machine. The caller owns the fields above Container; the
// engine fills in the ones below it.
type Instance struct {
	// ResourceID is the caller's identifier -- the key the registry uses.
	ResourceID string
	Name       string
	Image      string
	// UserData is the script to run at boot, verbatim as the client sent
	// it. It is never parsed here.
	UserData string
	// PublicKeys are written to /root/.ssh/authorized_keys, so an
	// instance looks the way its configuration says it does. SSH does not
	// read that file: the server is on the host (ssh.go) and asks the
	// cloud, which knows the keys and which user each belongs to.
	PublicKeys []string
	// Env is extra environment for the container.
	Env map[string]string
	// Network is a Docker network to join, so instances that share one
	// virtual network can reach each other by container name.
	Network string

	// Metadata is served to this instance alone, on its own port. Nil
	// means no metadata service.
	Metadata http.Handler
	// MetadataEnv names the environment variables that tell this instance
	// where its metadata service is. AWS and GCP disagree about both the
	// name and whether the value carries a scheme, so the plugin decides:
	// endpoint is "http://host:port", hostPort is "host:port".
	MetadataEnv func(endpoint, hostPort string) map[string]string

	Container string
	// MetadataPort is the host port this instance's metadata is served on.
	MetadataPort int
	// SSHPort is the host port this instance answers SSH on, on
	// 127.0.0.1; 0 when the engine serves no SSH.
	SSHPort int
	Started time.Time

	// metadata is the listener's server, kept so Delete can close it.
	metadata *http.Server
	listener net.Listener
	ssh      *sshd.Server
	sshLn    net.Listener
}

// Engine starts, stops and adopts instances for one cloud.
type Engine struct {
	cfg    Config
	docker docker.Client

	mu   sync.Mutex
	inst map[string]*Instance
	// closing is set by a Shutdown that removes containers, and starting
	// counts boots inside Start; see shutdown.go.
	closing  bool
	starting int
}

func New(cfg Config, d docker.Client) *Engine {
	return &Engine{cfg: cfg.withDefaults(), docker: d, inst: map[string]*Instance{}}
}

// SetDocker swaps the Docker client, which tests use to supply the Fake.
func (e *Engine) SetDocker(d docker.Client) { e.docker = d }

// Docker exposes the client for the few things a plugin does itself.
func (e *Engine) Docker() docker.Client { return e.docker }

// Get returns an instance the engine knows about, or nil.
func (e *Engine) Get(resourceID string) *Instance {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.inst[resourceID]
}

// Put registers an instance without starting anything, which a plugin's
// tests use to stand a container in.
func (e *Engine) Put(i *Instance) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.inst[i.ResourceID] = i
}

// All returns every instance in resource-id order, so a shutdown is
// deterministic.
func (e *Engine) All() []*Instance {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]*Instance, 0, len(e.inst))
	for _, i := range e.inst {
		out = append(out, i)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ResourceID < out[b].ResourceID })
	return out
}

// Start pulls the image if it is missing, serves the instance's metadata and
// runs the container.
func (e *Engine) Start(ctx context.Context, i *Instance) error {
	if !e.beginStart() {
		return errShuttingDown(i)
	}
	defer e.endStart()
	if err := e.docker.Available(ctx); err != nil {
		return fmt.Errorf("%w\n\nNimbus runs instances as containers, so Docker must be "+
			"running. Start Docker Desktop (or your runtime) and try again.", err)
	}
	if present, err := e.docker.ImagePresent(ctx, i.Image); err == nil && !present {
		if err := e.docker.Pull(ctx, i.Image); err != nil {
			return fmt.Errorf("pulling %s: %w\n\nPre-pull it while online: docker pull %s",
				i.Image, err, i.Image)
		}
	}

	// Booting a machine the engine already knows -- an update that
	// re-boots it -- replaces the old Instance: its listeners close here,
	// or they would leak, and its SSH port carries over.
	if prev := e.Get(i.ResourceID); prev != nil && prev != i {
		e.closeMetadata(prev)
		e.closeSSH(prev)
		if i.SSHPort == 0 {
			i.SSHPort = prev.SSHPort
		}
	}

	i.Container = docker.Name(e.cfg.NamePrefix, i.ResourceID, i.Name)
	// A container left from a previous run of this same instance is
	// removed: Start means "boot this machine", and the caller uses Resume
	// when it means "switch it back on".
	_ = e.docker.Remove(ctx, i.Container)

	if i.Network != "" {
		if err := e.docker.EnsureNetwork(ctx, i.Network); err != nil {
			return err
		}
	}

	env := map[string]string{}
	for k, v := range i.Env {
		env[k] = v
	}
	// Both of these are base64 so the bootstrap can decode them inside the
	// container; see boot.go.
	if i.UserData != "" {
		env[envUserData] = base64.StdEncoding.EncodeToString([]byte(i.UserData))
	}
	if keys := authorizedKeys(i.PublicKeys); keys != "" {
		env[envSSHKeys] = base64.StdEncoding.EncodeToString([]byte(keys))
	}

	if err := e.serveMetadata(i, true); err != nil {
		return err
	}
	if i.MetadataPort > 0 && i.MetadataEnv != nil {
		hostPort := fmt.Sprintf("%s:%d", hostFromContainer, i.MetadataPort)
		for k, v := range i.MetadataEnv("http://"+hostPort, hostPort) {
			env[k] = v
		}
	}

	if _, err := e.docker.Run(ctx, docker.RunOptions{
		Name:    i.Container,
		Image:   i.Image,
		Args:    bootCommand(),
		Env:     env,
		Network: i.Network,
		Labels: map[string]string{
			docker.LabelInstance: i.Name,
			docker.LabelResource: i.ResourceID,
			docker.LabelRole:     "instance",
		},
	}); err != nil {
		e.closeMetadata(i)
		// A run that failed can still have CREATED the container -- the
		// daemon makes it, then cannot execute its process. Measured
		// 2026-12-05 with an image that has no shell: it stayed in `docker
		// ps -a` as `created` after the instance was terminated and after
		// Nimbus stopped, because nothing had registered it. It never ran,
		// so there is nothing in it worth keeping.
		_ = e.docker.Remove(ctx, i.Container)
		return fmt.Errorf("starting instance %s: %w", i.Name, err)
	}

	i.Started = time.Now()
	e.Put(i)
	if err := e.serveSSH(i); err != nil {
		return err
	}
	// Shutdown began while this boot was in docker run, and may already
	// have stopped waiting for it: remove what was just started rather
	// than leave a container nothing will ever clean up.
	if e.isClosing() {
		e.discard(i)
		return errShuttingDown(i)
	}
	return nil
}

// Stop switches an instance off, keeping its filesystem.
func (e *Engine) Stop(ctx context.Context, i *Instance) error {
	if i.Container == "" {
		return nil
	}
	// A stopped machine refuses connections; Resume opens the same port.
	e.closeSSH(i)
	return e.docker.Stop(ctx, i.Container)
}

// Resume switches a stopped instance back on. It is deliberately not Start:
// the container, and therefore the root filesystem, is the same one.
func (e *Engine) Resume(ctx context.Context, i *Instance) error {
	if i.Container == "" {
		return fmt.Errorf("instance %s has no container to start", i.Name)
	}
	if err := e.serveMetadata(i, false); err != nil {
		return err
	}
	if err := e.docker.Start(ctx, i.Container); err != nil {
		return err
	}
	// The boot script is baked into container env at `docker run` and a
	// container's environment cannot be changed, so the bootstrap skips it
	// on any boot after the first (it leaves a marker) and the CURRENT
	// script is run here instead. Without this, a changed script never ran
	// and the original re-ran in its place -- see boot.go.
	//
	// A failure is logged and stepped over, not fatal, for the same reason
	// the bootstrap has no `set -e`: a machine whose boot script failed is
	// still a running machine, and real EC2 does not terminate one either.
	if i.UserData != "" {
		if out, err := e.docker.Exec(ctx, i.Container, rebootCommand(i.UserData)...); err != nil {
			log.Printf("nimbus: running %s's boot script on restart: %v: %s", i.Name, err, out)
		}
	}
	return e.serveSSH(i)
}

// Restart is a stop and a start, which is what a reboot is.
func (e *Engine) Restart(ctx context.Context, i *Instance) error {
	if err := e.Stop(ctx, i); err != nil {
		return err
	}
	return e.Resume(ctx, i)
}

// Delete removes the container and forgets the instance.
func (e *Engine) Delete(ctx context.Context, i *Instance) error {
	e.closeMetadata(i)
	e.closeSSH(i)
	e.mu.Lock()
	delete(e.inst, i.ResourceID)
	e.mu.Unlock()
	if i.Container == "" {
		return nil
	}
	return e.docker.Remove(ctx, i.Container)
}

// DeleteFor is Delete by resource id, for an instance that may not be
// registered: one whose boot failed, or whose container no restart adopted.
// It returns an error only when Docker could not be asked.
func (e *Engine) DeleteFor(ctx context.Context, resourceID, name string) error {
	i := e.Get(resourceID)
	if i == nil {
		i = &Instance{ResourceID: resourceID, Name: name, Container: docker.Name(e.cfg.NamePrefix, resourceID, name)}
	}
	err := e.docker.Available(ctx)
	if rmErr := e.Delete(ctx, i); rmErr != nil && err == nil {
		log.Printf("nimbus: removing instance %s: %v", name, rmErr)
	}
	return err
}

// Logs is the instance's console output: what its boot script and anything
// it started have printed.
func (e *Engine) Logs(ctx context.Context, i *Instance, since time.Time) ([]byte, error) {
	if i.Container == "" {
		return nil, nil
	}
	return e.docker.Logs(ctx, i.Container, since)
}

// Exec runs a command inside an instance, which is what `nimbus ssh` uses
// for anything non-interactive.
func (e *Engine) Exec(ctx context.Context, i *Instance, cmd ...string) ([]byte, error) {
	if i.Container == "" {
		return nil, fmt.Errorf("instance %s is not running", i.Name)
	}
	return e.docker.Exec(ctx, i.Container, cmd...)
}

// Running reports whether the instance's container is up right now, which
// is the truth a plugin's state field has to agree with.
func (e *Engine) Running(ctx context.Context, i *Instance) bool {
	if i.Container == "" {
		return false
	}
	c, err := e.docker.Inspect(ctx, i.Container)
	return err == nil && c.Running
}

// Shutdown stops what this engine started, unless the caller asked for the
// containers to be left running. Without KeepRunning it first refuses new
// starts and waits, within ctx, for the boots already in flight; see
// shutdown.go.
func (e *Engine) Shutdown(ctx context.Context) {
	if !e.cfg.KeepRunning {
		e.mu.Lock()
		e.closing = true
		e.mu.Unlock()
		e.waitForStarts(ctx)
	}
	rctx, cancel := removalContext(ctx)
	defer cancel()
	for _, i := range e.All() {
		e.closeMetadata(i)
		e.closeSSH(i)
		if e.cfg.KeepRunning {
			continue
		}
		_ = e.docker.Remove(rctx, i.Container)
	}
}

// serveMetadata opens this instance's own listener, if it has a handler and
// is not already serving.
//
// The port comes from asking the OS for one rather than from
// docker.FreePort, which binds a port and closes it again: that is
// unavoidable when the number has to be known BEFORE a container publishes
// it, and a needless race for a listener we open ourselves.
//
// It listens on every interface, not loopback, because the client is inside
// a container and reaches the host through the bridge gateway -- the same
// reason Nimbus itself binds ":port".
// allowAnotherPort says whether any free port will do. It is true for a
// FRESH start, whose container is told where to look afterwards and from
// whatever this opens, and false for a container that already exists --
// an adopted one, or one being switched back on -- whose environment was
// fixed when it first started. For those, a different port is no use at
// all: better no listener, and the honest state that metadata is
// unreachable, than one nothing can reach and a recorded port that moved.
func (e *Engine) serveMetadata(i *Instance, allowAnotherPort bool) error {
	if i.Metadata == nil || i.metadata != nil {
		return nil
	}
	// The port the container was told about: the recorded one, else the
	// one this instance last had.
	want := i.MetadataPort
	if c := e.cfg.Metadata; c != nil && c.Port != nil {
		if p := c.Port(i.ResourceID); p > 0 {
			want = p
		}
	}
	var ln net.Listener
	var err error
	if want > 0 {
		ln, err = net.Listen("tcp", ":"+strconv.Itoa(want))
	}
	if ln == nil && allowAnotherPort {
		ln, err = net.Listen("tcp", ":0")
	}
	if ln == nil {
		if allowAnotherPort && err != nil {
			return fmt.Errorf("serving metadata for instance %s: %w", i.Name, err)
		}
		return nil
	}
	i.listener = ln
	i.MetadataPort = ln.Addr().(*net.TCPAddr).Port
	srv := &http.Server{
		Handler:           core.OnlyHosts(i.Metadata),
		ReadHeaderTimeout: 10 * time.Second,
	}
	i.metadata = srv
	// srv, not i.metadata: the goroutine would otherwise read the field at
	// call time, and a Delete that nils it first panics inside
	// net/http.Serve -- measured, with a stack that mentions neither this
	// package nor the instance. The same shape as every other background
	// goroutine racing the delete that tears its subject down.
	go func() { _ = srv.Serve(ln) }()
	if c := e.cfg.Metadata; c != nil && c.Record != nil {
		c.Record(i.ResourceID, i.MetadataPort)
	}
	return nil
}

func (e *Engine) closeMetadata(i *Instance) {
	if i.metadata == nil {
		return
	}
	_ = i.metadata.Close()
	i.metadata, i.listener, i.MetadataPort = nil, nil, 0
}

func itoa(n int) string { return strconv.Itoa(n) }
