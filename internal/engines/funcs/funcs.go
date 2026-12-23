// Package funcs runs serverless handlers for real, in containers.
//
// A function is a directory of code bind-mounted into a runtime image, with
// one long-lived container per function answering invocations over HTTP.
// That is exactly how AWS's own base images work locally: every
// public.ecr.aws/lambda/<runtime> image ships the Runtime Interface
// Emulator, which listens on 8080 and takes an invocation at
//
//	POST /2015-03-31/functions/function/invocations
//
// So Nimbus does not interpret anything. The handler is executed by the
// same runtime interface client that runs it in production, and a Python
// traceback here is the traceback you would get there.
//
// Nothing in this package knows what cloud it is serving. The caller
// supplies the image, the command, the environment and the directory; the
// runtime-to-image mapping is AWS's business and lives in the plugin, so
// Azure Functions could use this engine with a different table.
package funcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/inflight"
)

// The path the Runtime Interface Emulator serves. The literal "function" in
// the middle is not a placeholder: RIE always uses that name, whatever the
// function is really called.
const invokePath = "/2015-03-31/functions/function/invocations"

// Config is how a cloud sets the engine up.
type Config struct {
	// Wanted reports whether a resource should still be running: it exists
	// and is not being deleted. Asked once a start is under way, so a delete
	// that came first is seen; one that comes later cancels the start. Nil
	// means always.
	Wanted func(resourceID string) bool
	// NamePrefix starts every container name, so one cloud's containers are
	// recognisable and another cloud's are left alone.
	NamePrefix string
	// PortBase is the first host port tried for a function's RIE.
	PortBase int
	// StartTimeout bounds how long a container may take to answer.
	StartTimeout time.Duration
	// Dir is where unpacked function code is kept. Required: a bind mount
	// needs a real directory on the host.
	Dir string
}

const (
	DefaultPortBase     = 9100
	DefaultStartTimeout = 2 * time.Minute
)

func (c Config) withDefaults() Config {
	if c.NamePrefix == "" {
		c.NamePrefix = "nimbus-fn"
	}
	if c.PortBase == 0 {
		c.PortBase = DefaultPortBase
	}
	if c.StartTimeout == 0 {
		c.StartTimeout = DefaultStartTimeout
	}
	return c
}

// Function is one running handler.
type Function struct {
	// ResourceID is the caller's identifier for it -- an ARN -- which is
	// what the engine's registry is keyed on.
	ResourceID string
	Name       string
	Image      string
	// Command is what the image is given: for an AWS base image this is the
	// handler, "app.handler".
	Command []string
	// Entrypoint and WorkDir replace the image's ENTRYPOINT and WORKDIR
	// when set: a container-image function's ImageConfig. Empty keeps the
	// image's own.
	Entrypoint string
	WorkDir    string
	Env        map[string]string
	// Dir is the unpacked code, mounted at /var/task.
	Dir string
	// LayerDir is the merged layer tree, mounted at /opt when it is set.
	// ONE directory for every layer, not one mount per layer: /opt is a
	// single path and Docker cannot overlay two bind mounts there, so the
	// caller unpacks them into one tree in order. Empty when the function
	// has no layers, and then nothing is mounted at /opt at all -- the
	// base image has its own /opt, and shadowing it with an empty
	// directory would be a change nobody asked for.
	LayerDir  string
	Container string
	Port      int
	// Started is when the container came up, so a log read can ask for
	// everything since then.
	Started time.Time
}

// Engine starts, invokes and stops functions for one cloud.
type Engine struct {
	inFlight inflight.Group // starts a delete can call off
	cfg      Config
	docker   docker.Client

	mu    sync.Mutex
	funcs map[string]*Function
	// busy holds one slot per container: see turn.
	busy map[string]chan struct{}
	// closing and starting are the shutdown gate; see shutdown.go.
	closing  bool
	starting int
	// reserved holds the host ports promised to a Start still in flight;
	// see allocPort.
	reserved map[int]bool
}

func New(cfg Config, d docker.Client) *Engine {
	return &Engine{cfg: cfg.withDefaults(), docker: d, funcs: map[string]*Function{},
		reserved: map[int]bool{}}
}

// SetDocker swaps the Docker client, for tests.
func (e *Engine) SetDocker(d docker.Client) { e.docker = d }

// Docker exposes the client for the few things a plugin does itself.
func (e *Engine) Docker() docker.Client { return e.docker }

// Get returns a function the engine is running, or nil.
func (e *Engine) Get(resourceID string) *Function {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.funcs[resourceID]
}

// Put registers a function the engine should treat as running. Start does
// this itself; a plugin's tests use it to stand a container in.
func (e *Engine) Put(fn *Function) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.funcs[fn.ResourceID] = fn
}

// All returns every function, in resource-id order so a shutdown is
// deterministic.
func (e *Engine) All() []*Function {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]*Function, 0, len(e.funcs))
	for _, fn := range e.funcs {
		out = append(out, fn)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ResourceID < out[j].ResourceID })
	return out
}

// CodeDir is where a function's unpacked code goes. One directory per
// resource id, hashed, because a function name is not a safe path and an
// ARN certainly is not.
func (e *Engine) CodeDir(resourceID string) string {
	return filepath.Join(e.cfg.Dir, docker.SanitiseName(hashOf(resourceID)))
}

// Stage keeps a deployment package beside the function's code until it has
// been unpacked. The caller stages it before it records the write that brought
// it, so a process that dies between the two has either nothing to finish or
// everything it needs.
func (e *Engine) Stage(resourceID string, archive []byte) error {
	if err := os.MkdirAll(e.cfg.Dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(e.stagedPath(resourceID), archive, 0o600)
}

// UnpackStaged unpacks what Stage kept, if there is anything, replacing the
// code that was there. With nothing staged the code is already unpacked.
func (e *Engine) UnpackStaged(resourceID string) error {
	archive, err := os.ReadFile(e.stagedPath(resourceID))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	err = Unpack(archive, e.CodeDir(resourceID))
	// After the unpack, which starts again from this if it is interrupted.
	// An archive that cannot be unpacked is not worth trying twice.
	_ = os.Remove(e.stagedPath(resourceID))
	return err
}

func (e *Engine) stagedPath(resourceID string) string { return e.CodeDir(resourceID) + ".staged.zip" }

// volumesFor is what the container gets, all of it read-only.
//
// /opt is where Lambda puts a LAYER, and the AWS base images already have
// it on the runtime's search path -- measured against
// public.ecr.aws/lambda/python:3.12, whose `sys.path` begins
// `/var/task`, `/opt/python/lib/python3.12/site-packages`, `/opt/python`.
// So a layer needs nothing but the bytes in the right place: no
// PYTHONPATH, no NODE_PATH, no runtime wiring of any kind. The same
// bargain RIE itself is: the base image already implements the contract.
func volumesFor(fn *Function) map[string]string {
	v := map[string]string{}
	// No Dir is a container-image function, whose code is IN the image:
	// mounting anything over /var/task would hide it.
	if fn.Dir != "" {
		v[fn.Dir] = "/var/task"
	}
	if fn.LayerDir != "" {
		// Read-only for the same reason /var/task is, and more plainly:
		// a layer is immutable in real Lambda -- a published version's
		// content can never change.
		v[fn.LayerDir] = "/opt"
	}
	return v
}

// LayersDir is where a function's MERGED layer tree goes. Keyed on the
// function rather than on a layer, because what is mounted is the merge
// of everything the function asked for -- two functions naming the same
// layers still get a tree each, which costs a little disk and removes
// every question about sharing one directory between containers.
func (e *Engine) LayersDir(resourceID string) string {
	return filepath.Join(e.cfg.Dir, docker.SanitiseName(hashOf(resourceID))+"-layers")
}

// Start unpacks nothing and assumes the directory is already filled: the
// caller writes the code, because only it knows where the zip came from.
// Start runs the container and waits until it answers.
func (e *Engine) Start(ctx context.Context, fn *Function) error {
	if !e.beginStart() {
		return errShuttingDown(fn)
	}
	defer e.endStart()
	ctx, end, err := e.inFlight.Begin(ctx, fn.ResourceID)
	defer end()
	if err != nil {
		return err
	}
	if e.cfg.Wanted != nil && !e.cfg.Wanted(fn.ResourceID) {
		return fmt.Errorf("function %s was not started: it was deleted", fn.Name)
	}
	if err := e.docker.Available(ctx); err != nil {
		return fmt.Errorf("%w\n\nNimbus runs functions as containers, so Docker must be "+
			"running. Start Docker Desktop (or your runtime) and try again.", err)
	}
	if present, err := e.docker.ImagePresent(ctx, fn.Image); err == nil && !present {
		if err := e.docker.Pull(ctx, fn.Image); err != nil {
			return fmt.Errorf("pulling %s: %w\n\nPre-pull it while online: docker pull %s",
				fn.Image, err, fn.Image)
		}
	}

	fn.Container = docker.Name(e.cfg.NamePrefix, fn.ResourceID, fn.Name)

	// A container left over from a previous run is removed rather than
	// reused: its bind mount points at the old code, and the whole point of
	// an update is that the next invocation runs the new code.
	_ = e.docker.Remove(ctx, fn.Container)

	// The port stays reserved until Start returns: on success the
	// registered function holds it from then on, and on failure nothing
	// should keep it.
	var held []int
	defer func() { e.releasePorts(held) }()
	port, err := e.runPublished(ctx, &held, func(port int) docker.RunOptions {
		return docker.RunOptions{
			Name:       fn.Container,
			Image:      fn.Image,
			Args:       fn.Command,
			Entrypoint: fn.Entrypoint,
			WorkDir:    fn.WorkDir,
			Ports:      map[string]string{fmt.Sprintf("127.0.0.1:%d", port): "8080"},
			Env:        fn.Env,
			// READ-ONLY, which is what real Lambda does: /var/task is not
			// writable there and only /tmp is. It is also what stops a handler
			// leaving root-owned files in the code directory -- Python writes
			// __pycache__ on its first import -- which on any host that
			// enforces Unix ownership made the directory unremovable by the
			// ordinary user Nimbus runs as, so the next deploy of that
			// function failed and the destroy before it failed silently.
			// Invisible on Windows and macOS, where Docker Desktop presents a
			// bind mount permissively; the Linux CI never saw it because no job
			// deploys the same function twice.
			VolumesRO: volumesFor(fn),
			Labels: map[string]string{
				docker.LabelFunction: fn.Name,
				docker.LabelResource: fn.ResourceID,
				docker.LabelRole:     "function",
			},
		}
	})
	if err != nil {
		return fmt.Errorf("starting the function container: %w", err)
	}
	fn.Port = port
	fn.Started = time.Now()

	if err := e.waitReady(ctx, fn); err != nil {
		// A container whose start FAILED is kept on purpose, because the
		// error tells you to read `docker logs` on it, and the delete
		// removes it (RemoveFor). A shutdown is the exception: nobody will
		// ever read it, and nothing would be left to remove it.
		if e.isClosing() {
			e.discard(fn)
		}
		return err
	}
	e.mu.Lock()
	e.funcs[fn.ResourceID] = fn
	e.mu.Unlock()
	// Shutdown began while this start was in docker run, and may already
	// have stopped waiting for it: remove what was just started rather
	// than leave a container nothing will ever clean up.
	if e.isClosing() {
		e.discard(fn)
		return errShuttingDown(fn)
	}
	return nil
}

// readyPath is a path the emulator does not serve, used to ask whether it
// is listening. See waitReady for why it is deliberately not the
// invocation path.
const readyPath = "/nimbus-ready"

// waitReady blocks until the emulator is listening.
//
// It asks for a path RIE does not serve and treats ANY HTTP status as
// ready. The first attempt that is not a connection error means the server
// is up, which is all that has to be true: measured against
// public.ecr.aws/lambda/python:3.12, RIE initialises the runtime on the
// first invocation and holds that invocation until the handler is loaded,
// so there is no window in which the port is open and an invocation would
// fail.
//
// The probe used to be a real invocation with an empty payload, on the
// assumption that a connection proved nothing. That assumption was wrong
// AND harmful: measured, a POST here runs the handler, so deploying a
// function with side effects performed them once at deploy time -- the
// aws-serverless example wrote a phantom item into DynamoDB every apply.
// A GET to an unserved path answers 404 as soon as the port is open and
// does not even import the handler's module.
func (e *Engine) waitReady(ctx context.Context, fn *Function) error {
	deadline := time.Now().Add(e.cfg.StartTimeout)
	client := &http.Client{Timeout: 10 * time.Second}
	url := fmt.Sprintf("http://127.0.0.1:%d%s", fn.Port, readyPath)
	var last error
	var looked time.Time
	for time.Now().Before(deadline) {
		if fn.Container != "" && time.Since(looked) > time.Second {
			looked = time.Now()
			if err := docker.Ended(ctx, e.docker, fn.Container); err != nil {
				return err
			}
		}
		// A function that shutdown is about to throw away need not become
		// ready first: without this a container still short of ready held
		// the shutdown for the whole start timeout -- the same thing the
		// run engine's probe needed.
		if e.isClosing() {
			return errShuttingDown(fn)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return nil
		}
		last = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("the function container did not answer within %s: %v\n\n"+
		"Check `docker logs %s`", e.cfg.StartTimeout, last, fn.Container)
}

// Result is one invocation's outcome.
type Result struct {
	// Payload is what the handler returned, or the error document it
	// produced, byte for byte.
	Payload []byte
	// FunctionError is "Unhandled" when the handler raised, empty
	// otherwise. In REAL Lambda it is a HEADER on the response, which is
	// how a client tells a thrown exception from a returned value that
	// happens to describe one -- see functionErrorOf for why that is not
	// enough here.
	FunctionError string
	Logs          string
	Duration      time.Duration
}

// turn waits until nobody else is in a function's container, and returns what
// gives the turn up.
//
// The emulator runs one invocation at a time, as a real execution environment
// does, but it does not refuse a second: it dereferences nil and exits, taking
// the container with it (measured 2026-12-23, three calls at once to
// public.ecr.aws/lambda/python:3.12). Real Lambda starts another environment
// for each; Nimbus has one per function, so the callers take turns.
func (e *Engine) turn(ctx context.Context, container string) (func(), error) {
	e.mu.Lock()
	if e.busy == nil {
		e.busy = map[string]chan struct{}{}
	}
	slot := e.busy[container]
	if slot == nil {
		slot = make(chan struct{}, 1)
		e.busy[container] = slot
	}
	e.mu.Unlock()
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for another invocation to end: %w", ctx.Err())
	}
}

// Invoke runs the handler once, when its turn comes.
//
// A caller that goes away stops waiting, and the handler runs on to its end:
// real Lambda does the same, and calling the emulator again while it still ran
// would crash it.
func (e *Engine) Invoke(ctx context.Context, fn *Function, payload []byte, timeout time.Duration) (*Result, error) {
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	done, err := e.turn(ctx, fn.Container)
	if err != nil {
		return nil, err
	}
	type outcome struct {
		result *Result
		err    error
	}
	ended := make(chan outcome, 1)
	go func() {
		defer done()
		result, err := e.call(context.WithoutCancel(ctx), fn, payload, timeout)
		if err != nil {
			e.revive(fn)
		}
		ended <- outcome{result, err}
	}()
	select {
	case o := <-ended:
		return o.result, o.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (e *Engine) call(ctx context.Context, fn *Function, payload []byte, timeout time.Duration) (*Result, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d%s", fn.Port, invokePath)
	// The emulator ends a run at the function's timeout itself. The moment
	// more is for a container started before Nimbus told it the timeout.
	client := &http.Client{Timeout: timeout + 5*time.Second}

	since := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("invoking %s: %w", fn.Name, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	out := &Result{Payload: body, Duration: time.Since(start)}
	if timedOut(body) {
		out.Payload, out.FunctionError = timeoutDocument(body), "Unhandled"
	} else {
		out.FunctionError = functionErrorOf(resp.Header.Get("X-Amz-Function-Error"), body)
	}
	// Whatever the handler printed went to the container's stdout, which is
	// where the log group's lines come from.
	if logs, err := e.docker.Logs(ctx, fn.Container, since); err == nil {
		out.Logs = string(logs)
	}
	return out, nil
}

// revive restarts a container that did not answer: it exited, or is still
// busy with a run nobody waits for. Real Lambda throws such an environment
// away and starts another. The turn is held meanwhile, so the next caller
// finds it ready.
func (e *Engine) revive(fn *Function) {
	if e.isClosing() || e.Get(fn.ResourceID) == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_ = e.docker.Stop(ctx, fn.Container)
	if e.docker.Start(ctx, fn.Container) == nil {
		_ = e.waitReady(ctx, fn)
	}
}

// Stop removes a function's container, unless it is meant to outlive us.
func (e *Engine) Stop(ctx context.Context, fn *Function) {
	e.mu.Lock()
	delete(e.funcs, fn.ResourceID)
	e.mu.Unlock()
	// The container goes, ALWAYS -- KeepRunning is deliberately not consulted
	// here. It means "leave containers up when NIMBUS stops", which is what
	// --persist asks for; it does not mean "ignore a client that deleted the
	// function". The one caller that really should respect the flag,
	// aws.Server.Shutdown, already returns early on it before reaching this,
	// so the check was redundant there and wrong everywhere else: with
	// --persist, a `terraform destroy` reported success and left the
	// function's container running for ever, and an update-code replaced
	// nothing.
	//
	// vm.Engine.Delete and k3s.Engine.Stop have always removed
	// unconditionally. This engine was the odd one out.
	_ = e.docker.Remove(ctx, fn.Container)
}

// RemoveFor removes every function container labelled with resourceID,
// registered or not.
//
// Stop reaches only a REGISTERED function, and a start registers one only
// once it answers -- so a start that failed after `docker run` (a
// container that exited, or never answered in time) leaves a container
// nothing refers to. It is kept on purpose, because the failure message
// tells you to read `docker logs` on it; this is what removes it when the
// function is deleted. Measured 2026-12-05: a function whose image exited
// at once kept its `exited` container after `aws lambda delete-function`.
// Matched on the resource id AND the function role, so another engine's
// container carrying the same id is never touched.
func (e *Engine) RemoveFor(ctx context.Context, resourceID string) {
	containers, err := e.docker.List(ctx, docker.LabelResource+"="+resourceID)
	if err != nil {
		return
	}
	for _, c := range containers {
		if c.Labels[docker.LabelRole] == "function" {
			_ = e.docker.Remove(ctx, c.Name)
		}
	}
}

// Delete removes whatever a function runs, whether it is registered, still
// starting, or left by a start that failed. It returns an error only when
// Docker could not be asked to remove anything.
func (e *Engine) Delete(ctx context.Context, resourceID string) error {
	e.mu.Lock()
	e.starting++ // so a shutdown waits for this
	e.mu.Unlock()
	defer e.endStart()
	e.inFlight.Cancel(ctx, resourceID)
	err := e.docker.Available(ctx)
	if fn := e.Get(resourceID); fn != nil {
		e.Stop(ctx, fn)
	}
	e.RemoveFor(ctx, resourceID)
	return err
}

// RemoveOwned removes every function container whose resource id owned
// accepts, registered or not.
//
// It is RemoveFor for a whole cloud, for a stop of Nimbus without
// --persist: a start that failed after `docker run` leaves a container the
// registry never heard of, kept for `docker logs` until the function is
// deleted -- and with no --persist, nothing will ever adopt it or delete
// it, so a stop that walked only the registry left it behind for good.
// Measured 2026-12-06: an `exited` container survived a plain stop while a
// clean function's was removed. owned is the store's own answer, because
// a Cloud Function's container carries the same `function` role.
func (e *Engine) RemoveOwned(ctx context.Context, owned func(resourceID string) bool) {
	containers, err := e.docker.List(ctx, docker.LabelRole+"=function")
	if err != nil {
		return
	}
	for _, c := range containers {
		if id := c.Labels[docker.LabelResource]; id != "" && owned(id) {
			_ = e.docker.Remove(ctx, c.Name)
		}
	}
}

// Forget drops a function from the registry without touching its
// container, for a reattach that found it already gone.
func (e *Engine) Forget(resourceID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.funcs, resourceID)
}

// RemoveCode deletes a function's unpacked code.
func (e *Engine) RemoveCode(resourceID string) {
	dir := e.CodeDir(resourceID)
	if dir == "" || dir == e.cfg.Dir {
		return
	}
	// NOT discarded. This used to be `_ = os.RemoveAll(dir)`, and the
	// error it threw away was the one that mattered: a directory holding
	// root-owned files could not be removed, the destroy reported success
	// anyway, and the next apply of that function failed on a directory
	// nothing said was still there.
	_ = os.Remove(e.stagedPath(resourceID))
	if err := os.RemoveAll(dir); err != nil {
		log.Printf("nimbus: could not remove the code for %s: %v", resourceID, err)
	}
	// The merged layer tree goes with it. It is a second directory beside
	// the code, so forgetting it here would leak one per function -- the
	// quiet kind of leak, since nothing in `docker ps` shows a directory.
	if layers := e.LayersDir(resourceID); layers != "" && layers != e.cfg.Dir {
		if err := os.RemoveAll(layers); err != nil {
			log.Printf("nimbus: could not remove the layers for %s: %v", resourceID, err)
		}
	}
}
