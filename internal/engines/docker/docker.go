// Package docker runs containers for the resource types Nimbus backs with a
// real local engine — k3s for AKS, and later a registry for ACR.
//
// It drives the `docker` CLI with exec.Command rather than the Engine API.
// The CLI is the same on macOS, Windows and Linux, it already knows where the
// daemon socket is (a named pipe on Windows, a socket path that differs
// between Docker Desktop, Colima and OrbStack on macOS), and it keeps the main
// module stdlib-only as CLAUDE.md requires — the Engine API would mean either
// a third-party client or hand-rolling the socket transport per platform.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Client is the slice of Docker that Nimbus needs. It is an interface so tests
// can drive a Fake and run without a daemon.
type Client interface {
	// Available reports whether a usable daemon is reachable.
	Available(ctx context.Context) error
	// Build builds an image from a directory holding a Dockerfile.
	//
	// Only the Azure Functions host needs this: its own base image
	// reports zero functions when the code is bind-mounted and loads them
	// when the same tree is baked in with a COPY. Measured, not assumed.
	Build(ctx context.Context, contextDir, tag string) error
	// RemoveImage removes an image, ignoring one that is already gone.
	// Only a built image is ever removed: a pulled one is shared.
	RemoveImage(ctx context.Context, tag string) error
	// Run starts a detached container and returns its ID.
	Run(ctx context.Context, opts RunOptions) (string, error)
	// Stop stops a container, ignoring one that is already stopped.
	Stop(ctx context.Context, name string) error
	// Start runs a stopped container again, keeping its filesystem. A
	// machine that is stopped and started is still the same machine, so
	// Remove-then-Run is not the same thing: it would discard the root
	// disk. Unlike Stop and Remove, a container that does not exist is an
	// error here -- there is no desired end state to be idempotent about.
	Start(ctx context.Context, name string) error
	// SetRestart changes a container's restart policy.
	SetRestart(ctx context.Context, name, policy string) error
	// Remove force-removes a container, ignoring one that is already gone.
	Remove(ctx context.Context, name string) error
	// Exec runs a command inside a container and returns its stdout.
	Exec(ctx context.Context, name string, cmd ...string) ([]byte, error)
	// ReadFile reads one file out of a container without running anything
	// in it.
	ReadFile(ctx context.Context, name, path string) ([]byte, error)
	// ExecStream runs a command inside a container with its standard
	// streams connected, and returns its exit status. It is what an SSH
	// session runs on: `docker exec -i`, never -t, because a TTY needs a
	// terminal on this side and an SSH session has none to give it.
	ExecStream(ctx context.Context, name string, stdin io.Reader, stdout, stderr io.Writer, cmd ...string) (int, error)
	// Logs returns a container's output since a moment, stdout and stderr
	// together. Anything a Lambda handler prints goes to stdout inside its
	// container, which is where CloudWatch Logs gets its lines from.
	Logs(ctx context.Context, name string, since time.Time) ([]byte, error)
	// Inspect returns what Nimbus needs to know about one container.
	Inspect(ctx context.Context, name string) (Container, error)
	// Stats is a running container's CPU and memory use now: what a
	// Container Apps cpu or memory scale rule reads.
	Stats(ctx context.Context, name string) (Stats, error)
	// List returns containers carrying the given label, running or not.
	List(ctx context.Context, label string) ([]Container, error)
	// EnsureNetwork creates a user-defined network if it does not exist.
	EnsureNetwork(ctx context.Context, name string) error
	// ConnectNetwork attaches a container to a network, ignoring one it is
	// already on.
	ConnectNetwork(ctx context.Context, network, container string) error
	// RemoveNetwork deletes a network, ignoring one that is already gone.
	RemoveNetwork(ctx context.Context, name string) error
	// RemoveVolume deletes a named volume, ignoring one that is not there.
	// One a container still has is an error.
	RemoveVolume(ctx context.Context, name string) error
	// ImagePresent reports whether an image is already pulled.
	ImagePresent(ctx context.Context, image string) (bool, error)
	// Pull fetches an image.
	Pull(ctx context.Context, image string) error
}

// RunOptions describes a container to start.
type RunOptions struct {
	Name  string
	Image string
	Args  []string // command and arguments passed to the image
	// Entrypoint replaces the image's ENTRYPOINT (docker --entrypoint),
	// which also discards the image's CMD. Empty keeps the image's own.
	Entrypoint string
	// WorkDir replaces the image's WORKDIR (docker -w). Empty keeps it.
	WorkDir    string
	Privileged bool              // k3s needs this
	Ports      map[string]string // "127.0.0.1:6443" -> "6443"
	Labels     map[string]string
	Env        map[string]string
	Network    string
	Volumes    map[string]string // host path or volume name -> container path
	// VolumesRO is mounted read-only. A container that cannot write into a
	// bind mount cannot leave root-owned files in it, which on any host
	// that enforces Unix ownership would make the directory unremovable by
	// the ordinary user Nimbus runs as.
	VolumesRO map[string]string
	TmpFS     []string
	// Anonymous are paths that get a volume of the container's own, which
	// goes when it goes. VolumesFrom are containers whose volumes this one
	// has too, at the same paths.
	Anonymous   []string
	VolumesFrom []string
	// CPUs and Memory, in bytes, are what the container may use. 0 is all
	// there is. Past its memory it is killed.
	CPUs   float64
	Memory int64

	// Restart is a docker restart policy ("unless-stopped"), or empty for
	// none. Opt-in, because a policy on a k3s node or a Lambda container
	// would bring back something Nimbus meant to stop. unless-stopped
	// rather than on-failure, because the case that needs it -- the Azure
	// Functions host shutting itself down after a storage outage --
	// exits 0. Nimbus's own stop and remove still win: an explicitly
	// stopped container is not restarted.
	Restart string

	// HostAliases and CAFile are filled by CLI.Run from the process-wide
	// provider (SetHostExtras); a caller does not set them. They are
	// fields rather than a call inside runArgs so that runArgs stays a
	// pure function of its input, which is the only reason the flags can
	// be asserted about at all.
	HostAliases []string
	CAFile      string

	// Platform is filled by CLI.Run from what the pull discovered; a
	// caller does not set it. A container started without it against an
	// emulated image fails with `exec format error`, which names neither
	// the architecture nor the image.
	Platform string
}

// Container is the subset of `docker inspect` Nimbus uses.
type Container struct {
	ID      string
	Name    string
	Image   string
	Running bool
	Status  string
	Labels  map[string]string
	Ports   map[string]string // container port -> host "addr:port"
	// Hostname is the container's own hostname, Docker's default being the
	// first 12 characters of its ID. A k3s node registers under its
	// hostname, so this is how the engine names the Kubernetes Node an
	// agent container became -- and inspect still reports it for a stopped
	// container, which `docker exec hostname` could not.
	Hostname string
	// ExitCode is what the container's process ended with. It means
	// something only when Status is "exited": one that is running, or was
	// made and never started, reads 0 too.
	ExitCode int
}

// ErrUnavailable means no usable Docker daemon. Callers turn this into an ARM
// error so the user sees "start Docker", not a timeout.
var ErrUnavailable = errors.New("docker is not available")

// NotFoundError means the container or network does not exist.
type NotFoundError struct{ Name string }

func (e *NotFoundError) Error() string { return "docker: no such object: " + e.Name }

// CLI is the real Client, backed by the docker binary.
type CLI struct {
	// Binary is the executable to run; defaults to "docker".
	Binary string
	// Timeout bounds any single docker invocation. Without it a daemon that
	// is starting up, or a hung pull, would block an ARM request forever --
	// and a hang is a much worse failure than an error, because Terraform
	// just sits there.
	Timeout time.Duration

	// platforms remembers which images had no build for this machine and
	// had to be emulated. Discovered by Pull, consulted by Build and Run.
	platforms platforms
}

// NewCLI returns a Client using the docker binary on PATH.
func NewCLI() *CLI { return &CLI{Binary: "docker", Timeout: 2 * time.Minute} }

func (c *CLI) binary() string {
	if c.Binary != "" {
		return c.Binary
	}
	return "docker"
}

func (c *CLI) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 2 * time.Minute
}

// run executes a docker command and returns stdout, mapping the two failures
// callers care about onto typed errors.
func (c *CLI) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()

	cmd := exec.CommandContext(ctx, c.binary(), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}

	msg := strings.TrimSpace(stderr.String())
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return nil, fmt.Errorf("%w: the docker command was not found on PATH", ErrUnavailable)
	case ctx.Err() != nil:
		return nil, fmt.Errorf("%w: docker %s timed out after %s", ErrUnavailable, args[0], c.timeout())
	case isDaemonDown(msg):
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, firstLine(msg))
	case isNotFound(msg):
		return nil, &NotFoundError{Name: lastArg(args)}
	}
	return nil, fmt.Errorf("docker %s: %s", strings.Join(args, " "), firstLine(msg))
}

// runCombined is run() with stderr folded into the output rather than read
// as an error message. `docker logs` writes a container's stderr to its own
// stderr, so the two streams have to be joined here or half the log is lost.
func (c *CLI) runCombined(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()

	cmd := exec.CommandContext(ctx, c.binary(), args...)
	var both bytes.Buffer
	cmd.Stdout, cmd.Stderr = &both, &both
	if err := cmd.Run(); err != nil {
		switch {
		case errors.Is(err, exec.ErrNotFound):
			return nil, fmt.Errorf("%w: the docker command was not found on PATH", ErrUnavailable)
		case ctx.Err() != nil:
			return nil, fmt.Errorf("%w: docker %s timed out", ErrUnavailable, args[0])
		case isDaemonDown(both.String()):
			return nil, fmt.Errorf("%w: %s", ErrUnavailable, firstLine(both.String()))
		case isNotFound(both.String()):
			return nil, &NotFoundError{Name: lastArg(args)}
		}
		// The DIAGNOSIS, not the first line.
		//
		// This is runCOMBINED: its whole reason to exist is that a
		// build's output is unreadable with half of it missing, and
		// keeping only the first line threw away more than half.
		// BuildKit prints the Dockerfile excerpt first and the cause
		// LAST, so every failed build reported `Dockerfile:3` and
		// nothing else -- which also meant Build could not recognise
		// the missing-architecture error it is now written to retry.
		// Measured on Apple Silicon: the retry never fired because the
		// text it matches on had been cut off.
		return nil, fmt.Errorf("docker %s: %s", strings.Join(args, " "), diagnosis(both.String()))
	}
	return both.Bytes(), nil
}

// diagnosis keeps the part of a command's output that explains a
// failure: the last error line if there is one, else the first line.
//
// Bounded, because a build log can be enormous and this ends up inside
// an ARM error that Terraform prints.
func diagnosis(s string) string {
	const limit = 600
	var errLines []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ERROR") || strings.Contains(line, "error:") {
			errLines = append(errLines, line)
		}
	}
	out := firstLine(s)
	if n := len(errLines); n > 0 {
		out = errLines[n-1]
	}
	if len(out) > limit {
		out = out[:limit] + "..."
	}
	return out
}

// isDaemonDown spots the daemon being unreachable. The wording differs between
// Docker Desktop, Colima, Podman and Rancher Desktop, so several are matched
// rather than one exact string.
func isDaemonDown(stderr string) bool {
	s := strings.ToLower(stderr)
	for _, marker := range []string{
		"cannot connect to the docker daemon",
		"is the docker daemon running",
		"error during connect",
		"docker daemon is not running",
		"connection refused",
		"no such host",
		"permission denied while trying to connect",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

func isNotFound(stderr string) bool {
	s := strings.ToLower(stderr)
	return strings.Contains(s, "no such container") ||
		strings.Contains(s, "no such object") ||
		strings.Contains(s, "no such network")
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	if s == "" {
		return "unknown docker error"
	}
	return s
}

func lastArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[len(args)-1]
}

// Available checks for a reachable daemon.
func (c *CLI) Available(ctx context.Context) error {
	// `docker version --format {{.Server.Version}}` fails when only the client
	// is present, which is exactly the case we want to catch: a CLI installed
	// but Docker Desktop not started.
	short := &CLI{Binary: c.binary(), Timeout: 10 * time.Second}
	out, err := short.run(ctx, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(out)) == "" {
		return fmt.Errorf("%w: the daemon reported no version", ErrUnavailable)
	}
	return nil
}

// runArgsFor is the command line Run really uses: the process-wide host
// extras resolved onto the caller's options, then runArgs.
//
// It exists as its own step so a test can assert on the line Run passes to
// docker instead of rebuilding it, which would only ever prove the test
// agrees with itself. Resolved here rather than inside runArgs so that
// stays a pure function of its input, and here rather than in each engine
// so that no cloud can forget it.
func (c *CLI) runArgsFor(opts RunOptions) []string {
	extras := hostExtras()
	opts.HostAliases = append(opts.HostAliases, extras.Aliases...)
	if opts.CAFile == "" {
		opts.CAFile = extras.CAFile
	}
	// Filled here, from what the pull discovered, for the same reason
	// the host extras are: a per-caller opt-in is what left --add-host
	// missing from two clouds for three milestones.
	if opts.Platform == "" {
		opts.Platform = c.Platform(opts.Image)
	}
	return runArgs(opts)
}

// How long Run waits for a name another `docker run` is still taking, and how
// long between tries. Variables so a test need not wait.
var (
	nameWait  = 30 * time.Second
	namePause = 200 * time.Millisecond
)

// Run starts a detached container.
func (c *CLI) Run(ctx context.Context, opts RunOptions) (string, error) {
	out, err := c.run(ctx, c.runArgsFor(opts)...)
	// The name is this resource's own, so whatever has it is left over, and
	// a caller that had looked would have removed it. It can appear after
	// the look: a killed Nimbus's `docker run` outlives it, and makes its
	// container while the next Nimbus is starting the same resource.
	//
	// It waits rather than counts: the daemon holds the name while that run
	// is still making its container, with nothing yet to remove.
	for end := time.Now().Add(nameWait); err != nil && time.Now().Before(end) &&
		strings.Contains(err.Error(), "is already in use by container"); {
		if err := c.Remove(ctx, opts.Name); err != nil {
			return "", err
		}
		if out, err = c.run(ctx, c.runArgsFor(opts)...); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(namePause):
		}
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// runArgs builds the `docker run` command line. It is a pure function so the
// flags can be asserted about: a missing one is usually not a failure to start
// but a container that starts and then cannot do its job, which surfaces
// somewhere else entirely.
func runArgs(opts RunOptions) []string {
	args := []string{"run", "-d", "--name", opts.Name}
	if opts.Platform != "" {
		args = append(args, "--platform", opts.Platform)
	}

	// Every container Nimbus starts needs a route back to Nimbus --
	// AWS_ENDPOINT_URL for a Lambda handler, the TokenReview webhook for a
	// k3s API server. Those addresses are written as host.docker.internal,
	// which Docker DESKTOP provides for free and Docker ENGINE does not; on
	// Linux it resolves only with this mapping. Unconditional rather than a
	// field on RunOptions, because a per-cloud opt-in is exactly what was
	// forgotten: the name worked on a Mac and every Linux CI job that
	// depended on it failed. Needs Docker 20.10+ for host-gateway.
	//
	// The one exception is a container that SHARES another's network
	// namespace, which is what a Container Apps sidecar is. Docker refuses
	// the combination -- "conflicting options: custom host-to-IP mapping
	// and the network mode" -- because an --add-host writes into an
	// /etc/hosts this container does not own. It needs no mapping either:
	// it already has the main container's, which was started with one.
	if !sharesNamespace(opts.Network) {
		args = append(args, "--add-host", HostAlias+":host-gateway")
		// The addressable data planes, for the same reason and with the
		// same exclusion: a shared namespace has the main container's
		// /etc/hosts, which was written with all of these.
		for _, name := range opts.HostAliases {
			args = append(args, "--add-host", name+":host-gateway")
		}
	}

	// The CA goes in read-only, and the environment pointing at it is
	// appended BEFORE opts.Env so a caller's own value wins -- docker
	// takes the last -e for a given name.
	if opts.CAFile != "" {
		args = append(args, "-v", opts.CAFile+":"+CAPath+":ro")
		for _, name := range caEnv() {
			args = append(args, "-e", name+"="+CAPath)
		}
	}

	if opts.Privileged {
		args = append(args, "--privileged")
	}
	if opts.Restart != "" {
		args = append(args, "--restart", opts.Restart)
	}
	if opts.Network != "" {
		args = append(args, "--network", opts.Network)
	}
	for host, container := range opts.Ports {
		args = append(args, "-p", host+":"+container)
	}
	for k, v := range opts.Labels {
		args = append(args, "--label", k+"="+v)
	}
	for k, v := range opts.Env {
		args = append(args, "-e", k+"="+v)
	}
	for src, dst := range opts.Volumes {
		args = append(args, "-v", src+":"+dst)
	}
	for src, dst := range opts.VolumesRO {
		args = append(args, "-v", src+":"+dst+":ro")
	}
	for _, t := range opts.TmpFS {
		args = append(args, "--tmpfs", t)
	}
	// The image and its command go last: docker treats everything after the
	// image name as the container's own arguments.
	if opts.Entrypoint != "" {
		args = append(args, "--entrypoint", opts.Entrypoint)
	}
	if opts.WorkDir != "" {
		args = append(args, "-w", opts.WorkDir)
	}
	for _, path := range opts.Anonymous {
		args = append(args, "--mount", "type=volume,dst="+path+",volume-nocopy") // empty, whatever the image has there
	}
	for _, name := range opts.VolumesFrom {
		args = append(args, "--volumes-from", name)
	}
	if opts.CPUs > 0 {
		// A quota, and not --cpus, which docker refuses when it asks for more
		// than the machine has.
		args = append(args, "--cpu-period", "100000", "--cpu-quota", strconv.Itoa(int(opts.CPUs*100000)))
	}
	if opts.Memory > 0 {
		m := strconv.FormatInt(opts.Memory, 10)
		args = append(args, "--memory", m, "--memory-swap", m) // no swap besides
	}
	args = append(args, opts.Image)
	args = append(args, opts.Args...)
	return args
}

// Stop stops a container; one that is already gone is not an error.
func (c *CLI) Stop(ctx context.Context, name string) error {
	_, err := c.run(ctx, "stop", name)
	var nf *NotFoundError
	if errors.As(err, &nf) {
		return nil
	}
	return err
}

// RemoveVolume deletes a named volume. Docker's own -f is what makes one that
// is not there no error.
func (c *CLI) RemoveVolume(ctx context.Context, name string) error {
	_, err := c.run(ctx, "volume", "rm", "-f", name)
	return err
}

// Start runs a stopped container again. A missing container IS an error,
// so a caller resuming an instance whose container was removed behind its
// back finds out rather than reporting success.
func (c *CLI) Start(ctx context.Context, name string) error {
	_, err := c.run(ctx, "start", name)
	return err
}

// Remove force-removes a container; one that is already gone is not an error.
func (c *CLI) Remove(ctx context.Context, name string) error {
	_, err := c.run(ctx, "rm", "-f", "-v", name)
	var nf *NotFoundError
	if errors.As(err, &nf) {
		return nil
	}
	return err
}

// Exec runs a command inside a container.
func (c *CLI) Exec(ctx context.Context, name string, cmd ...string) ([]byte, error) {
	return c.run(ctx, append([]string{"exec", name}, cmd...)...)
}

// ExecStream runs a command with its streams connected.
//
// stdin goes through StdinPipe and a goroutine of our own, NOT cmd.Stdin:
// with a non-file Stdin, Wait waits for the copying goroutine, which blocks
// in Read for as long as the SSH client keeps its stdin open -- so a
// command that had finished would never be reported finished. Wait closes
// the pipe once the process exits, which ends our copy.
//
// No timeout: a session lasts as long as its user wants it to. ctx ends it.
func (c *CLI) ExecStream(ctx context.Context, name string, stdin io.Reader, stdout, stderr io.Writer, cmd ...string) (int, error) {
	x := exec.CommandContext(ctx, c.binary(), append([]string{"exec", "-i", name}, cmd...)...)
	x.Stdout, x.Stderr = stdout, stderr
	in, err := x.StdinPipe()
	if err != nil {
		return -1, err
	}
	if err := x.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return -1, fmt.Errorf("%w: the docker command was not found on PATH", ErrUnavailable)
		}
		return -1, err
	}
	go func() {
		_, _ = io.Copy(in, stdin)
		_ = in.Close()
	}()
	err = x.Wait()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}

// Logs returns a container's combined output.
//
// --since takes an RFC3339 timestamp, and a zero time means "everything".
// Both streams come back, because a handler's traceback is on stderr and a
// log that omitted it would be useless exactly when it matters.
func (c *CLI) Logs(ctx context.Context, name string, since time.Time) ([]byte, error) {
	args := []string{"logs"}
	if !since.IsZero() {
		args = append(args, "--since", since.UTC().Format(time.RFC3339Nano))
	}
	return c.runCombined(ctx, append(args, name)...)
}

// inspectJSON is the shape of `docker inspect` that Nimbus reads.
type inspectJSON struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	State struct {
		Running  bool   `json:"Running"`
		Status   string `json:"Status"`
		ExitCode int    `json:"ExitCode"`
	} `json:"State"`
	Config struct {
		Image    string            `json:"Image"`
		Labels   map[string]string `json:"Labels"`
		Hostname string            `json:"Hostname"`
	} `json:"Config"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
	} `json:"NetworkSettings"`
}

// Inspect returns one container's details.
func (c *CLI) Inspect(ctx context.Context, name string) (Container, error) {
	out, err := c.run(ctx, "inspect", name)
	if err != nil {
		return Container{}, err
	}
	var list []inspectJSON
	if err := json.Unmarshal(out, &list); err != nil {
		return Container{}, fmt.Errorf("docker inspect %s: %w", name, err)
	}
	if len(list) == 0 {
		return Container{}, &NotFoundError{Name: name}
	}
	return toContainer(list[0]), nil
}

func toContainer(j inspectJSON) Container {
	ports := map[string]string{}
	for port, bindings := range j.NetworkSettings.Ports {
		if len(bindings) > 0 {
			ports[port] = bindings[0].HostIP + ":" + bindings[0].HostPort
		}
	}
	return Container{
		ID:       j.ID,
		Name:     strings.TrimPrefix(j.Name, "/"),
		Image:    j.Config.Image,
		Running:  j.State.Running,
		Status:   j.State.Status,
		ExitCode: j.State.ExitCode,
		Labels:   j.Config.Labels,
		Ports:    ports,
		Hostname: j.Config.Hostname,
	}
}

// SetRestart changes a container's restart policy.
func (c *CLI) SetRestart(ctx context.Context, name, policy string) error {
	_, err := c.run(ctx, "update", "--restart", policy, name)
	return err
}

// List returns containers carrying a label, running or not.
func (c *CLI) List(ctx context.Context, label string) ([]Container, error) {
	out, err := c.run(ctx, "ps", "-a", "--filter", "label="+label, "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	var found []Container
	for _, name := range strings.Fields(string(out)) {
		cont, err := c.Inspect(ctx, name)
		var nf *NotFoundError
		if errors.As(err, &nf) {
			continue // removed between ps and inspect
		}
		if err != nil {
			return nil, err
		}
		found = append(found, cont)
	}
	return found, nil
}

// ConnectNetwork attaches a container to a network.
//
// A registry container joins each cluster's network so the cluster's nodes can
// resolve it by name. Being attached already is success, not an error: this is
// called again whenever a cluster or a registry appears.
func (c *CLI) ConnectNetwork(ctx context.Context, network, container string) error {
	_, err := c.run(ctx, "network", "connect", network, container)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "already exists in network") {
		return nil
	}
	return err
}

// EnsureNetwork creates a network if it is missing.
func (c *CLI) EnsureNetwork(ctx context.Context, name string) error {
	if _, err := c.run(ctx, "network", "inspect", name); err == nil {
		return nil
	} else if errors.Is(err, ErrUnavailable) {
		return err
	}
	_, err := c.run(ctx, "network", "create", name)
	// A concurrent create is a race we can ignore: the network now exists.
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "already exists") {
		return nil
	}
	return err
}

// RemoveNetwork deletes a network; one that is already gone is not an error.
func (c *CLI) RemoveNetwork(ctx context.Context, name string) error {
	_, err := c.run(ctx, "network", "rm", name)
	var nf *NotFoundError
	if errors.As(err, &nf) {
		return nil
	}
	return err
}

// ImagePresent reports whether an image has already been pulled, so an offline
// run can tell "not pulled yet" from "pull failed".
func (c *CLI) ImagePresent(ctx context.Context, image string) (bool, error) {
	out, err := c.run(ctx, "image", "inspect", image, "--format", "{{.Id}}")
	if err != nil {
		var nf *NotFoundError
		if errors.As(err, &nf) {
			return false, nil
		}
		if strings.Contains(strings.ToLower(err.Error()), "no such image") {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(string(out)) != "", nil
}

// Pull fetches an image, falling back to an emulated platform when this
// machine's architecture has no build. See platform.go for why the
// fallback is a retry rather than a registry probe.
func (c *CLI) Pull(ctx context.Context, image string) error {
	_, err := c.run(ctx, pullArgs(image, false)...)
	if !noNativeImage(err) {
		return err
	}
	if _, err2 := c.run(ctx, pullArgs(image, true)...); err2 != nil {
		// The ORIGINAL error is the one worth reporting: it says the
		// image has no build for this machine, which is the real
		// problem. The retry's failure is a consequence.
		return err
	}
	c.platforms.note(image)
	return nil
}

// sharesNamespace reports whether a network mode joins another container's
// network namespace rather than a network of its own.
//
// `--network container:<name>` is how two containers come to share
// localhost, which is what a Container Apps sidecar group is. A named
// network ("k3s-net") or a built-in mode ("host", "none") is not this.
func sharesNamespace(network string) bool {
	return strings.HasPrefix(network, "container:")
}

// NamespaceOf is the network mode that joins a container's namespace.
// Spelled once here so a caller does not compose the string itself.
func NamespaceOf(container string) string { return "container:" + container }

// Stats is one reading of a container's use. CPU is in cores, so a
// container using a whole core and a half reads 1.5 -- what `docker stats`
// prints as 150%.
type Stats struct {
	CPU    float64
	Memory int64 // bytes
}

// Stats runs `docker stats --no-stream`, which takes about a second because
// the daemon samples the CPU twice to say how much is used.
func (c *CLI) Stats(ctx context.Context, name string) (Stats, error) {
	out, err := c.run(ctx, "stats", "--no-stream", "--format", "{{.CPUPerc}}|{{.MemUsage}}", name)
	if err != nil {
		return Stats{}, err
	}
	return parseStats(strings.TrimSpace(string(out)))
}

// parseStats reads "12.34%|45.6MiB / 7.6GiB".
func parseStats(line string) (Stats, error) {
	cpu, mem, ok := strings.Cut(line, "|")
	if !ok {
		return Stats{}, fmt.Errorf("docker stats printed %q", line)
	}
	pct, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(cpu), "%"), 64)
	if err != nil {
		return Stats{}, fmt.Errorf("docker stats printed CPU %q", cpu)
	}
	used, _, _ := strings.Cut(mem, "/")
	bytes, err := parseSize(strings.TrimSpace(used))
	if err != nil {
		return Stats{}, fmt.Errorf("docker stats printed memory %q", mem)
	}
	return Stats{CPU: pct / 100, Memory: bytes}, nil
}

// parseSize reads Docker's sizes: 512B, 45.6MiB, 1.2GiB, and the kB/MB/GB it
// prints for some.
func parseSize(v string) (int64, error) {
	units := []struct {
		suffix string
		mult   float64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40},
		{"kB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}, {"B", 1}}
	for _, u := range units {
		if strings.HasSuffix(v, u.suffix) {
			n, err := strconv.ParseFloat(strings.TrimSuffix(v, u.suffix), 64)
			if err != nil {
				return 0, err
			}
			return int64(n * u.mult), nil
		}
	}
	return 0, fmt.Errorf("no unit in %q", v)
}
