package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Fake is an in-memory Client for tests.
//
// It lives beside the real implementation rather than in a _test.go file so
// the azure package can use it too: the whole AKS hook -- provisioning states,
// credential stability, scaling -- is then testable with no daemon, and
// `go test ./...` stays hermetic and fast. The one opt-in integration test
// gated on NIMBUS_DOCKER_TESTS=1 is what exercises real k3s.
type Fake struct {
	mu sync.Mutex

	// stats is what Stats reads for a container, set with SetStats.
	stats map[string]Stats

	// ExecStreamFunc stands in for a command run with its streams
	// connected (an SSH session). Nil makes ExecStream an error.
	ExecStreamFunc func(name string, cmd []string, stdin io.Reader, stdout, stderr io.Writer) int

	// ExecAny makes Exec succeed with empty output for commands that have no
	// canned entry. Callers that WRITE inside a container (the registry
	// mirrors) do not read anything back, so insisting on canned output for
	// them would only pin the exact shell line in a test.
	ExecAny bool

	// Unavailable makes every call fail with ErrUnavailable, for testing the
	// "Docker is not running" path -- which must produce a clear error rather
	// than a hang.
	Unavailable bool
	// FailRun, when set, makes Run return this error.
	FailRun error
	// FailRunCreated, when set, makes Run record the container as CREATED
	// and then return this error -- what the real daemon does when the
	// container is made but its process cannot be executed. Measured with
	// an image that has no shell: `docker run` failed and left the
	// container in `docker ps -a` as `created`. FailRun leaves nothing, so
	// it cannot show a caller forgetting to remove one.
	FailRunCreated error
	// FailBuild, when set, makes Build return this error -- so a test can
	// put a deploy in the state where the image could not be built, which
	// is a real outcome (a bad generated Dockerfile, a missing base
	// image) and has to surface as a failed resource rather than as a
	// container that never appears.
	FailBuild error
	// BlockRun, when set, makes Run wait until it is closed before
	// starting anything. It is how a test holds a resource in the state it
	// wants to assert about -- "still provisioning" -- rather than racing
	// the goroutine that leaves that state. Without it a Fake start is
	// instantaneous, so a create and its completion can land in either
	// order and the test passes or fails by timing.
	//
	// Read outside the lock on purpose: holding it while waiting would
	// deadlock anything else the test does with this Fake.
	BlockRun chan struct{}
	// OnRemove, when set, is told about each container that is there when
	// Remove is called on it, before it goes: what a test needs to say what
	// the record said at that moment. Set it before anything runs.
	OnRemove func(Container)
	// Volumes are the named volumes there are, each with the containers it
	// was ever mounted in.
	Volumes map[string]map[string]bool
	// ExitOnRun, when set, is asked about each container as it is started:
	// true means its process has already ended, with that code, by the time
	// Run returns. It stands in for a command that runs and finishes.
	ExitOnRun func(opts RunOptions) (code int, exited bool)
	// LogOnRun, when set, is what a container has printed as it starts.
	LogOnRun func(name string) string
	// Answer, when set, makes every container answer HTTP on the ports it
	// publishes for as long as it runs, so an engine's readiness probe
	// succeeds and a start can be driven to its end.
	Answer bool
	// Handler, when set, is what a container that answers says instead of
	// its own name.
	Handler func(container string) http.Handler
	// Serving names host addresses a TEST serves itself, playing a
	// container: a stand-in API server for a cluster, say. A container
	// publishing one of them is taken to be that server, so its port is not
	// bound a second time.
	Serving map[string]bool
	servers map[string][]fakeServer
	made    int // containers, ever
	// FailRunNext makes the next Runs fail, one error per call, in order,
	// and then Run behaves normally again. It is how a test puts the
	// daemon in the state where a port Nimbus judged free was taken
	// before `docker run` reached it -- a window too narrow to hit on
	// purpose any other way.
	FailRunNext []error
	// ExecOutput maps a command (joined by spaces) to its stdout, so a test
	// can stand in for reading certificates out of a container.
	ExecOutput map[string][]byte
	// ExecErr maps a command (joined by spaces) to the error Exec returns
	// for it, with ExecOutput's entry, if any, as its output -- how a test
	// stands in for a command that ran and failed, such as a `kubectl
	// drain` whose timeout expired.
	ExecErr map[string]error
	// Files maps a path to what ReadFile returns for it, in any container.
	Files map[string][]byte
	// Images that ImagePresent reports as already pulled.
	Images map[string]bool
	// LogOutput maps a container name to what Logs returns for it.
	LogOutput map[string][]byte

	containers map[string]*Container
	networks   map[string]bool
	// Calls records every method invoked, in order, for assertions about what
	// was actually done.
	Calls []string
	// Runs records the full options of every container started, for the
	// assertions Calls cannot carry -- the environment a container was
	// given, and which ports were published.
	//
	// Read it DIRECTLY only when nothing else can be running: it is
	// appended to under the mutex, so a test that polls it while a
	// provisioning goroutine is still starting containers is a data race,
	// and the -race leg will say so. Use `RunOptionsFor` (and
	// `Containers` to find the name) in that case.
	Runs []RunOptions
	// Builds records every image built, for the same reason.
	Builds []Built
}

// NewFake returns an empty Fake with a running "daemon".
// NewFakeFor is NewFake for a test: its containers' ports are let go when
// the test ends. A Fake holds real host ports for its running containers, as
// Docker does, and a test that ended with containers running would otherwise
// hold them for the rest of the process.
func NewFakeFor(t interface{ Cleanup(func()) }) *Fake {
	f := NewFake()
	t.Cleanup(f.Shut)
	return f
}

func NewFake() *Fake {
	return &Fake{
		ExecOutput: map[string][]byte{},
		ExecErr:    map[string]error{},
		Files:      map[string][]byte{},
		Images:     map[string]bool{},
		LogOutput:  map[string][]byte{},
		containers: map[string]*Container{},
		networks:   map[string]bool{},
		Volumes:    map[string]map[string]bool{},
	}
}

func (f *Fake) record(format string, args ...any) {
	f.Calls = append(f.Calls, fmt.Sprintf(format, args...))
}

func (f *Fake) check() error {
	if f.Unavailable {
		return fmt.Errorf("%w: fake daemon is stopped", ErrUnavailable)
	}
	return nil
}

// Available reports the fake daemon's state.
func (f *Fake) Available(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("available")
	return f.check()
}

// Run records a container as started.
func (f *Fake) Run(ctx context.Context, opts RunOptions) (string, error) {
	if block := f.BlockRun; block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	// Read-only mounts are recorded too, and distinguishably: the Fake
	// agreeing with the real client is the whole point of it, and a
	// mount it did not mention is one no test could assert about.
	f.record("run %s image=%s args=%v volumes=%v volumes-ro=%v",
		opts.Name, opts.Image, opts.Args, opts.Volumes, opts.VolumesRO)
	if err := f.check(); err != nil {
		return "", err
	}
	if f.FailRun != nil {
		return "", f.FailRun
	}
	if len(f.FailRunNext) > 0 {
		err := f.FailRunNext[0]
		f.FailRunNext = f.FailRunNext[1:]
		return "", err
	}
	if _, exists := f.containers[opts.Name]; exists {
		return "", fmt.Errorf("docker: container %s already exists", opts.Name)
	}
	if f.FailRunCreated != nil {
		f.Runs = append(f.Runs, opts)
		f.containers[opts.Name] = &Container{
			ID: f.newID(), Name: opts.Name, Image: opts.Image,
			Status: "created", Labels: opts.Labels,
		}
		return "", f.FailRunCreated
	}
	ports := map[string]string{}
	for host, container := range opts.Ports {
		ports[container+"/tcp"] = host
	}
	if err := f.listen(opts.Name, ports); err != nil {
		// Docker makes the container and then fails to publish, leaving it
		// CREATED -- which runPublished removes before trying another port.
		f.containers[opts.Name] = &Container{
			ID: f.newID(), Name: opts.Name, Image: opts.Image,
			Status: "created", Labels: opts.Labels, Ports: ports,
		}
		return "", err
	}
	// Runs are containers that started. A publish Docker refused started
	// nothing, as a FailRunNext refusal does not, so a start that a
	// retry rescued counts once.
	f.Runs = append(f.Runs, opts)
	for src := range opts.Volumes {
		if !strings.ContainsAny(src, `/\`) { // a name, and not a host path
			if f.Volumes[src] == nil {
				f.Volumes[src] = map[string]bool{}
			}
			f.Volumes[src][opts.Name] = true
		}
	}
	id := f.newID()
	f.containers[opts.Name] = &Container{
		// Docker's default hostname is the ID's first 12 characters,
		// which a fake ID already is.
		ID: id, Name: opts.Name, Image: opts.Image, Hostname: id,
		Running: true, Status: "running",
		Labels: opts.Labels, Ports: ports,
	}
	if f.LogOnRun != nil {
		f.LogOutput[opts.Name] = []byte(f.LogOnRun(opts.Name))
	}
	if f.ExitOnRun != nil {
		if code, exited := f.ExitOnRun(opts); exited {
			c := f.containers[opts.Name]
			c.Running, c.Status, c.ExitCode = false, "exited", code
			f.hangUp(opts.Name) // a container that has ended publishes nothing
		}
	}
	return id, nil
}

// fakeServer is one port a fake container holds. srv is nil for a container
// that does not answer: its port is held all the same, and a connection to it
// is closed at once, which is what Docker's proxy does for a container with
// nothing listening inside.
type fakeServer struct {
	*http.Server
	l net.Listener
}

// listen holds a container's host ports for as long as it runs, as Docker
// does, answering 200 on them when Answer asks for it. A port somebody else
// holds is refused with Docker's own words, which the engines retry on.
// The caller holds the lock.
//
// Until 2026-12-18 a port was bound only when Answer was set, and one that
// could not be bound was skipped in silence. With fixed port bases, eight
// test processes met on the same ports: a container whose port another
// process held answered nothing, and a container that held no port had its
// readiness probe answered by ANOTHER process's container (0 of 480 runs
// alone, 8 of 160 beside tests that answer). See fake_ports_test.go.
func (f *Fake) listen(name string, ports map[string]string) error {
	var held []fakeServer
	for _, host := range ports {
		if f.Serving[host] {
			continue
		}
		l, err := net.Listen("tcp", host)
		if err != nil && heldByAnotherFake(f, host) {
			// A port an earlier Fake in this process still holds -- a test
			// that ended with its containers running, which nearly all do
			// -- is that test's leftover, not a daemon's: taken over. A
			// clash within one Fake, or with anything else, is still
			// refused below, as Docker refuses it.
			l, err = net.Listen("tcp", host)
		}
		if err != nil {
			for _, h := range held {
				_ = h.l.Close()
			}
			// Windows words it "Only one usage of each socket address".
			if errors.Is(err, syscall.EADDRINUSE) || strings.Contains(err.Error(), "address already in use") ||
				strings.Contains(err.Error(), "Only one usage of each socket address") {
				return fmt.Errorf("docker: Error response from daemon: driver failed programming external connectivity on endpoint %s: Bind for %s failed: port is already allocated", name, host)
			}
			return fmt.Errorf("docker: Error response from daemon: publishing %s: %w", host, err)
		}
		fs := fakeServer{l: l}
		if f.Answer {
			var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, name) })
			if f.Handler != nil {
				h = f.Handler(name)
			}
			fs.Server = &http.Server{Handler: h, Protocols: new(http.Protocols)}
			fs.Protocols.SetHTTP1(true)
			fs.Protocols.SetUnencryptedHTTP2(true)
			go func(srv *http.Server) { _ = srv.Serve(l) }(fs.Server)
		} else {
			go func() {
				for {
					c, err := l.Accept()
					if err != nil {
						return
					}
					_ = c.Close()
				}
			}()
		}
		held = append(held, fs)
		fakePorts.Lock()
		if fakePorts.m == nil {
			fakePorts.m = map[string]fakePort{}
		}
		fakePorts.m[host] = fakePort{owner: f, l: l, srv: fs.Server}
		fakePorts.Unlock()
	}
	if len(held) > 0 {
		if f.servers == nil {
			f.servers = map[string][]fakeServer{}
		}
		f.servers[name] = append(f.servers[name], held...)
	}
	return nil
}

func (f *Fake) hangUp(name string) {
	// The connections too, not the listener alone: one kept alive would go on
	// answering for a container that has gone.
	// And the listener as well as the server: closed before its goroutine has
	// reached Serve, a server lets go of the port only when that goroutine
	// runs, and the container started again could not have it.
	fakePorts.Lock()
	for _, srv := range f.servers[name] {
		if srv.Server != nil {
			_ = srv.Close()
		}
		_ = srv.l.Close()
		if p, ok := fakePorts.m[srv.l.Addr().String()]; ok && p.l == srv.l {
			delete(fakePorts.m, srv.l.Addr().String())
		}
	}
	fakePorts.Unlock()
	delete(f.servers, name)
}

// fakePorts records which Fake holds each address it bound, process-wide.
var fakePorts struct {
	sync.Mutex
	m map[string]fakePort
}

type fakePort struct {
	owner *Fake
	l     net.Listener
	srv   *http.Server
}

// heldByAnotherFake releases host if a Fake other than f holds it, and says
// whether it did. It closes the listener without that Fake's lock: Close is
// safe from any goroutine, and its own hangUp closing it again is harmless.
func heldByAnotherFake(f *Fake, host string) bool {
	fakePorts.Lock()
	defer fakePorts.Unlock()
	p, ok := fakePorts.m[host]
	if !ok || p.owner == f {
		return false
	}
	if p.srv != nil {
		_ = p.srv.Close()
	}
	_ = p.l.Close()
	delete(fakePorts.m, host)
	return true
}

// FreeLoopbackPort is a port on 127.0.0.1 that nothing holds at this moment,
// for a test standing in a container a previous run left behind. A fixed
// number there is one another test process may hold, and now that the Fake
// publishes ports as Docker does, that is a refused run rather than nothing.
func FreeLoopbackPort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// Serve declares that a test serves addr itself, as a container: see Serving.
func (f *Fake) Serve(addr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Serving == nil {
		f.Serving = map[string]bool{}
	}
	f.Serving[addr] = true
}

// Shut closes everything Answer opened, for a test that makes many Fakes.
func (f *Fake) Shut() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for name := range f.servers {
		f.hangUp(name)
	}
}

// Stop marks a container stopped.
func (f *Fake) Stop(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("stop %s", name)
	if err := f.check(); err != nil {
		return err
	}
	if c, ok := f.containers[name]; ok {
		c.Running, c.Status = false, "exited"
		f.hangUp(name)
	}
	return nil // already gone is not an error, as with the real client
}

// SetState sets a container's Running flag and Status directly, for a state
// no verb produces here. Docker reports a container in a restart loop as
// Status "restarting" with Running TRUE (measured on Docker Desktop
// 4.98.0), which is the case a test needs this for.
func (f *Fake) SetState(name string, running bool, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.containers[name]; ok {
		c.Running, c.Status = running, status
	}
}

// Exit ends a container's process with a code, as a command finishing does.
func (f *Fake) Exit(name string, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.containers[name]; ok {
		c.Running, c.Status, c.ExitCode = false, "exited", code
		f.hangUp(name)
	}
}

// SetRestart changes the policy the container was run with.
func (f *Fake) SetRestart(ctx context.Context, name, policy string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("update --restart %s %s", policy, name)
	if err := f.check(); err != nil {
		return err
	}
	for i := len(f.Runs) - 1; i >= 0; i-- {
		if f.Runs[i].Name == name {
			f.Runs[i].Restart = policy
			return nil
		}
	}
	return &NotFoundError{Name: name}
}

// Start runs a stopped container again, keeping it the same container.
func (f *Fake) Start(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("start %s", name)
	if err := f.check(); err != nil {
		return err
	}
	c, ok := f.containers[name]
	if !ok {
		return &NotFoundError{Name: name}
	}
	if err := f.listen(name, c.Ports); err != nil {
		return err // docker start fails the same way, and the container stays as it was
	}
	c.Running, c.Status = true, "running"
	return nil
}

// Remove deletes a container.
func (f *Fake) Remove(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("remove %s", name)
	if err := f.check(); err != nil {
		return err
	}
	if c, ok := f.containers[name]; ok && f.OnRemove != nil {
		f.OnRemove(*c)
	}
	f.hangUp(name)
	delete(f.containers, name)
	return nil
}

// Exec returns canned output for a command.
func (f *Fake) Exec(ctx context.Context, name string, cmd ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	joined := strings.Join(cmd, " ")
	f.record("exec %s %s", name, joined)
	if err := f.check(); err != nil {
		return nil, err
	}
	if _, ok := f.containers[name]; !ok {
		return nil, &NotFoundError{Name: name}
	}
	if err, ok := f.ExecErr[joined]; ok {
		return f.ExecOutput[joined], err
	}
	if out, ok := f.ExecOutput[joined]; ok {
		return out, nil
	}
	if f.ExecAny {
		return nil, nil
	}
	return nil, fmt.Errorf("fake docker: no canned output for %q in %s", joined, name)
}

// ExecStream runs ExecStreamFunc against a container that exists.
func (f *Fake) ExecStream(ctx context.Context, name string, stdin io.Reader, stdout, stderr io.Writer, cmd ...string) (int, error) {
	f.mu.Lock()
	f.record("exec-stream %s %s", name, strings.Join(cmd, " "))
	err := f.check()
	_, exists := f.containers[name]
	fn := f.ExecStreamFunc
	f.mu.Unlock()
	if err != nil {
		return -1, err
	}
	if !exists {
		return -1, &NotFoundError{Name: name}
	}
	if fn == nil {
		return -1, fmt.Errorf("fake docker: no ExecStreamFunc for %s", name)
	}
	return fn(name, cmd, stdin, stdout, stderr), nil
}

// Logs returns canned output for a container, which is how a test stands in
// for what a handler printed.
func (f *Fake) Logs(ctx context.Context, name string, since time.Time) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("logs %s", name)
	if err := f.check(); err != nil {
		return nil, err
	}
	if _, ok := f.containers[name]; !ok {
		return nil, &NotFoundError{Name: name}
	}
	return f.LogOutput[name], nil
}

// AppendLog adds output to a container's log under the Fake's lock, so a
// test can write while something else is reading -- which is what a
// followed log stream does.
func (f *Fake) AppendLog(name, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.LogOutput[name] = append(append([]byte{}, f.LogOutput[name]...), text...)
}

// Inspect returns a container.
func (f *Fake) Inspect(ctx context.Context, name string) (Container, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("inspect %s", name)
	if err := f.check(); err != nil {
		return Container{}, err
	}
	c, ok := f.containers[name]
	if !ok {
		return Container{}, &NotFoundError{Name: name}
	}
	return *c, nil
}

// List returns containers carrying a label, sorted by name so tests are
// deterministic.
func (f *Fake) List(ctx context.Context, label string) ([]Container, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("list %s", label)
	if err := f.check(); err != nil {
		return nil, err
	}
	key, want, exact := strings.Cut(label, "=")
	var out []Container
	for _, c := range f.containers {
		v, ok := c.Labels[key]
		if !ok || (exact && v != want) {
			continue
		}
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// EnsureNetwork records a network.
func (f *Fake) EnsureNetwork(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("ensure-network %s", name)
	if err := f.check(); err != nil {
		return err
	}
	f.networks[name] = true
	return nil
}

// ConnectNetwork records a container joining a network.
func (f *Fake) ConnectNetwork(ctx context.Context, network, container string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("connect-network %s %s", network, container)
	if err := f.check(); err != nil {
		return err
	}
	f.networks[network] = true
	return nil
}

// RemoveNetwork forgets a network.
func (f *Fake) RemoveNetwork(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("remove-network %s", name)
	if err := f.check(); err != nil {
		return err
	}
	delete(f.networks, name)
	return nil
}

// ImagePresent reports whether the fake has the image.
func (f *Fake) ImagePresent(ctx context.Context, image string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("image-present %s", image)
	if err := f.check(); err != nil {
		return false, err
	}
	return f.Images[image], nil
}

// Pull marks an image as present.
func (f *Fake) Pull(ctx context.Context, image string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("pull %s", image)
	if err := f.check(); err != nil {
		return err
	}
	f.Images[image] = true
	return nil
}

// Containers returns a snapshot, for assertions.
func (f *Fake) Containers() []Container {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Container, 0, len(f.containers))
	for _, c := range f.containers {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Networks returns the network names that exist, for assertions.
func (f *Fake) Networks() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.networks))
	for n := range f.networks {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Fake must satisfy Client.
var _ Client = (*Fake)(nil)

// RunOptionsFor returns the options one container was started with.
//
// Runs holds every call in order, which answers "what was started"; this
// answers "how was THIS one started", which is what an assertion about a
// particular container's network or environment needs. Without it a test
// has to scan the slice itself, which is how an assertion ends up checking
// the wrong container and passing.
func (f *Fake) RunOptionsFor(name string) (RunOptions, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, opts := range f.Runs {
		if opts.Name == name {
			return opts, true
		}
	}
	return RunOptions{}, false
}

// newID is an id no container has had: a container made again under its old
// name is another one. The caller holds the lock.
func (f *Fake) newID() string {
	f.made++
	return fmt.Sprintf("fake%08x", f.made)
}

// SetExitOnRun changes ExitOnRun while something may be running.
func (f *Fake) SetExitOnRun(ends func(opts RunOptions) (code int, exited bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ExitOnRun = ends
}

// AllRuns and AllCalls are copies of Runs and Calls, for a test that reads
// them while something is still running.
func (f *Fake) AllRuns() []RunOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]RunOptions(nil), f.Runs...)
}

func (f *Fake) AllCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Calls...)
}

// LastRunOptionsFor returns how a container was started MOST RECENTLY.
//
// The difference from RunOptionsFor matters whenever something restarts a
// container under the same name -- a Lambda whose configuration changed,
// say. Runs holds both calls, so the first-match answer describes the
// container that was replaced, and an assertion about the new one reads
// the old one's options and passes. That is the very trap
// RunOptionsFor's own comment warns about, in another form.
func (f *Fake) LastRunOptionsFor(name string) (RunOptions, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.Runs) - 1; i >= 0; i-- {
		if f.Runs[i].Name == name {
			return f.Runs[i], true
		}
	}
	return RunOptions{}, false
}

// Build records a build and marks the image present.
//
// Marking it present is the half that matters: a caller that builds an
// image and then asks whether to pull it must be told it is already
// there, or every start path would try to PULL something that exists only
// locally and fail against a registry that has never heard of it.
func (f *Fake) Build(ctx context.Context, contextDir, tag string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("build %s from %s", tag, contextDir)
	if err := f.check(); err != nil {
		return err
	}
	if f.FailBuild != nil {
		return f.FailBuild
	}
	f.Builds = append(f.Builds, Built{ContextDir: contextDir, Tag: tag})
	f.Images[tag] = true
	return nil
}

// BuildCount is how many builds were recorded, for a test that asks while
// others may still be building.
func (f *Fake) BuildCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.Builds)
}

// BuiltImage returns the newest recorded build for a tag, for assertions: a
// redeploy builds the same tag again, from somewhere else.
func (f *Fake) BuiltImage(tag string) (contextDir, builtTag string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.Builds) - 1; i >= 0; i-- {
		if b := f.Builds[i]; b.Tag == tag {
			return b.ContextDir, b.Tag, true
		}
	}
	return "", "", false
}

// Built is one recorded image build.
type Built struct {
	ContextDir string
	Tag        string
}

// RemoveVolume deletes a named volume, and like docker refuses one that a
// container has, running or not.
func (f *Fake) RemoveVolume(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("volume-rm %s", name)
	if err := f.check(); err != nil {
		return err
	}
	for user := range f.Volumes[name] {
		if _, there := f.containers[user]; there {
			return fmt.Errorf("docker: volume is in use - [%s]", user)
		}
	}
	delete(f.Volumes, name)
	return nil
}

// RemoveImage forgets an image, ignoring one that is already gone.
func (f *Fake) RemoveImage(ctx context.Context, tag string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("image-rm %s", tag)
	if err := f.check(); err != nil {
		return err
	}
	delete(f.Images, tag)
	return nil
}

// SetStats sets what Stats reads for a container.
func (f *Fake) SetStats(name string, st Stats) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stats == nil {
		f.stats = map[string]Stats{}
	}
	f.stats[name] = st
}

// Stats is a running container's SetStats, zero when none was set.
func (f *Fake) Stats(ctx context.Context, name string) (Stats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Unavailable {
		return Stats{}, ErrUnavailable
	}
	c := f.containers[name]
	if c == nil || !c.Running {
		return Stats{}, fmt.Errorf("Error response from daemon: No such container: %s", name)
	}
	return f.stats[name], nil
}
