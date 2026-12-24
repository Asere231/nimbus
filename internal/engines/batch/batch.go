// Package batch runs containers to completion: work that starts, ends and
// has an outcome, where internal/engines/run serves requests for as long as
// it is wanted. It is behind Azure's Container Apps jobs and Google's Cloud
// Run jobs, and knows nothing about them.
//
// The unit is an Execution: some replicas side by side, each of which has to
// end with every one of its containers exiting 0, and is tried again when it
// does not.
//
// # What a restart finds
//
// With --persist a container outlives the Nimbus that started it. So every
// attempt is carried out by one function that looks first: a container with
// that attempt's name which is running is waited for, one which has exited
// counts with the code it exited with, and only one that is not there is
// started. Going back to an execution a restart found is then the same call
// as running it the first time, with the progress the caller saved.
package batch

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/inflight"
)

// Role is the role label on every container this engine starts.
const Role = "job"

// LabelReplica, LabelAttempt and LabelContainer say which part of an
// execution a container is: the replica and the attempt by number, the
// container by the name its template gives it.
const (
	LabelReplica   = "nimbus.replica"
	LabelAttempt   = "nimbus.attempt"
	LabelContainer = "nimbus.container"
)

// MaxReplicas is the most replicas of one execution Nimbus will run at once,
// for the reason internal/engines/run has the same limit.
const MaxReplicas = 8

// Container is one container of a replica.
type Container struct {
	Name          string
	Image         string
	Command, Args []string // the image's ENTRYPOINT and CMD, replaced
	Env           map[string]string
	WorkDir       string
	HostAliases   []string // names it resolves to this machine
	CPUs          float64  // 0 is no limit, and so for Memory, in bytes
	Memory        int64
	// EmptyDirs are paths with a volume of the attempt's own. VolumesFrom
	// names containers started before this one, whose volumes it has too.
	EmptyDirs, VolumesFrom []string
}

// Replica is how far one replica has got.
type Replica struct {
	Attempt int       `json:"attempt"`        // 0 is the first try
	Started time.Time `json:"started"`        // of the first attempt
	Tried   time.Time `json:"tried,omitzero"` // of the attempt that Attempt says
	Ended   time.Time `json:"ended,omitzero"` // when it was done
	Done    bool      `json:"done"`
	OK      bool      `json:"ok"`
	Reason  string    `json:"reason,omitempty"` // why the last failed attempt failed
	Exit    int       `json:"exit,omitempty"`   // the code that failed it, if one did
}

// Execution is one run of a job.
type Execution struct {
	ID  string // the execution's resource id, unique
	Job string // the job's name, for container names
	// Init containers run one after another, each to its end, before
	// Containers start. Containers share one network namespace.
	Init, Containers []Container
	// Completions is how many replicas have to succeed.
	Completions int
	// Retries is how often a replica is tried again after failing.
	Retries int
	// Timeout is how long a replica may take: its retries included, or each
	// attempt with EachAttempt, and then one out of time is tried again.
	Timeout     time.Duration
	EachAttempt bool
	// Parallel is how many replicas run at once, 0 for all of them.
	Parallel int
	// MainEnds makes the first container the one that decides: when it has
	// exited 0 the attempt has succeeded, and the others are stopped.
	MainEnds bool
	// AttemptEnv is what one attempt's containers have in their environment
	// besides their own. It may be nil.
	AttemptEnv func(replica, attempt int) map[string]string
	// Replicas has one entry per replica to run. The zero value is a replica
	// that has not started; a restart passes what Save was last given.
	Replicas []Replica
	// Save is called with every change to Replicas, before it is acted on.
	Save func([]Replica)
	// Ended is called with each attempt's containers once they have ended,
	// while they are still there to be read. Either may be nil.
	Ended func([]docker.Container)
}

// Result is how an execution ended.
type Result struct {
	OK     bool
	Reason string // why not
}

// Config is what a cloud plugin chooses.
type Config struct {
	NamePrefix string
	// Wanted reports whether an execution is still wanted. It is asked once
	// the run is registered, so a Stop or a Delete that looked for it just
	// before finds it asked for nothing.
	Wanted func(id string) bool
	// Poll is how often a container is asked whether it has ended.
	Poll time.Duration
	// Owned reports whether a container's execution is this Nimbus's, for
	// Shutdown: another one on this machine has the same labels on its own.
	// Nil is yes.
	Owned func(id string) bool
}

// Engine runs executions.
type Engine struct {
	cfg      Config
	docker   docker.Client
	inFlight inflight.Group
}

func New(cfg Config, d docker.Client) *Engine {
	if cfg.Poll == 0 {
		cfg.Poll = 500 * time.Millisecond
	}
	return &Engine{cfg: cfg, docker: d}
}

// SetDocker swaps the Docker client, which tests use to supply the Fake.
func (e *Engine) SetDocker(d docker.Client) { e.docker = d }

// Available reports whether Docker answers.
func (e *Engine) Available(ctx context.Context) error { return e.docker.Available(ctx) }

// ErrStopped is what Run returns when it was called off, by Stop, Delete or
// Shutdown, rather than ending by itself.
var ErrStopped = errors.New("the execution was stopped")

// Run carries an execution out and returns when it has ended. Every replica
// is let finish, whatever the others do.
func (e *Engine) Run(ctx context.Context, x Execution) (Result, error) {
	ctx, end, err := e.inFlight.Begin(ctx, x.ID)
	defer end()
	if err != nil || e.cfg.Wanted != nil && !e.cfg.Wanted(x.ID) {
		return Result{}, ErrStopped
	}

	var mu sync.Mutex
	state := append([]Replica(nil), x.Replicas...)
	save := func(i int, r Replica) {
		mu.Lock()
		defer mu.Unlock()
		state[i] = r
		if x.Save != nil {
			x.Save(append([]Replica(nil), state...))
		}
	}
	var wg sync.WaitGroup
	parallel := x.Parallel
	if parallel <= 0 {
		parallel = max(1, len(state))
	}
	turns := make(chan struct{}, parallel)
	for i := range state {
		if state[i].Done {
			continue
		}
		select {
		case turns <- struct{}{}:
		case <-ctx.Done():
			continue
		}
		wg.Add(1)
		go func(r Replica) {
			defer func() { <-turns; wg.Done() }()
			e.runReplica(ctx, x, i, r, func(r Replica) { save(i, r) })
		}(state[i])
	}
	wg.Wait()
	if ctx.Err() != nil {
		return Result{}, ErrStopped
	}

	ok, reason := 0, ""
	for i, r := range state {
		if r.OK {
			ok++
		} else if reason == "" {
			reason = r.Reason
			if len(state) > 1 {
				reason = fmt.Sprintf("replica %d: %s", i, reason)
			}
		}
	}
	if ok >= x.Completions {
		return Result{OK: true}, nil
	}
	return Result{Reason: reason}, nil
}

// runReplica tries one replica until it succeeds, has used its retries, or is
// out of time.
func (e *Engine) runReplica(ctx context.Context, x Execution, i int, r Replica, save func(Replica)) {
	if r.Started.IsZero() {
		r.Started = time.Now().UTC()
		r.Tried = r.Started
		save(r)
	}
	for {
		deadline := r.Started.Add(x.Timeout)
		if x.EachAttempt {
			deadline = r.Tried.Add(x.Timeout)
		}
		err := e.attempt(ctx, x, i, r.Attempt, deadline)
		if ctx.Err() != nil {
			return // called off: no outcome to save
		}
		if err == nil {
			r.Done, r.OK, r.Ended = true, true, time.Now().UTC()
			save(r)
			return
		}
		r.Reason, r.Exit = err.Error(), 0
		var code *exitError
		if errors.As(err, &code) {
			r.Exit = code.code
		}
		late := !x.EachAttempt && (errors.Is(err, errTimeout) || !time.Now().Before(deadline))
		if late || r.Attempt >= x.Retries {
			r.Done, r.Ended = true, time.Now().UTC()
			save(r)
			return
		}
		r.Attempt++
		r.Tried = time.Now().UTC()
		save(r)
	}
}

var errTimeout = errors.New("ran out of time")

// exitError is a container that ended badly.
type exitError struct {
	container string
	code      int
}

func (e *exitError) Error() string {
	return fmt.Sprintf("container %s exited with code %d", e.container, e.code)
}

// attempt carries out one attempt, picking up whatever is there of it. Nil
// means that every container exited 0.
func (e *Engine) attempt(ctx context.Context, x Execution, replica, attempt int, deadline time.Time) error {
	var names []string
	defer func() {
		if ctx.Err() != nil || x.Ended == nil {
			return
		}
		var ended []docker.Container
		for _, name := range names {
			if c, err := e.docker.Inspect(ctx, name); err == nil {
				ended = append(ended, c)
			}
		}
		x.Ended(ended)
	}()
	name := func(part int) string {
		n := fmt.Sprintf("%s-r%d-a%d-%d", docker.Name(e.cfg.NamePrefix, x.ID, x.Job), replica, attempt, part)
		names = append(names, n)
		return n
	}
	labels := func(c Container) map[string]string {
		return map[string]string{
			docker.LabelResource: x.ID, docker.LabelRole: Role, docker.LabelService: x.Job,
			LabelReplica: strconv.Itoa(replica), LabelAttempt: strconv.Itoa(attempt), LabelContainer: c.Name,
		}
	}

	if x.AttemptEnv != nil {
		more := x.AttemptEnv(replica, attempt)
		x.Init, x.Containers = withEnv(x.Init, more), withEnv(x.Containers, more)
	}
	for i, c := range x.Init {
		n := name(i)
		if err := e.ensure(ctx, n, c, labels(c), nil, nil); err != nil {
			return err
		}
		if err := e.wait(ctx, []string{n}, []Container{c}, false, deadline); err != nil {
			return fmt.Errorf("init container: %w", err)
		}
	}

	// The first container last: it is the one a template means as the main
	// one, and Microsoft has the others ready before it. They share a
	// namespace, so each joins whichever of those before it is still running;
	// one that has exited is not listening on localhost any more.
	order := append(append([]Container(nil), x.Containers[1:]...), x.Containers[0])
	group := make([]string, 0, len(order))
	called := map[string]string{}
	for i, c := range order {
		n := name(len(x.Init) + i)
		var from []string
		for _, other := range c.VolumesFrom {
			from = append(from, called[other])
		}
		if err := e.ensure(ctx, n, c, labels(c), group, from); err != nil {
			e.stop(group)
			return err
		}
		group = append(group, n)
		called[c.Name] = n
	}
	return e.wait(ctx, group, order, x.MainEnds, deadline)
}

func withEnv(cs []Container, more map[string]string) []Container {
	out := append([]Container(nil), cs...)
	for i := range out {
		env := map[string]string{}
		for _, m := range []map[string]string{out[i].Env, more} {
			for k, v := range m {
				env[k] = v
			}
		}
		out[i].Env = env
	}
	return out
}

// ensure starts a container, unless it is there already: running, or ended.
func (e *Engine) ensure(ctx context.Context, name string, c Container, labels map[string]string, group, volumesFrom []string) error {
	if have, err := e.docker.Inspect(ctx, name); err == nil {
		if have.Running || have.Status == "exited" {
			return nil
		}
		// Made and never started, by a `docker run` that failed or was cut
		// short.
		_ = e.docker.Remove(ctx, name)
	}
	if present, err := e.docker.ImagePresent(ctx, c.Image); err == nil && !present {
		if err := e.docker.Pull(ctx, c.Image); err != nil {
			return fmt.Errorf("container %s: pulling %s: %w", c.Name, c.Image, err)
		}
	}
	opts := docker.RunOptions{Name: name, Image: c.Image, Env: c.Env, Labels: labels, Args: c.Args,
		WorkDir: c.WorkDir, CPUs: c.CPUs, Memory: c.Memory, Anonymous: c.EmptyDirs, VolumesFrom: volumesFrom, HostAliases: c.HostAliases}
	if len(c.Command) > 0 {
		opts.Entrypoint = c.Command[0]
		opts.Args = append(append([]string(nil), c.Command[1:]...), c.Args...)
	}
	opts.Network = e.namespace(ctx, group)
	// Killing the docker client does not stop the daemon, which would make
	// the container after whoever called this off had looked for it.
	run := func() error {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		_, err := e.docker.Run(rctx, opts)
		return err
	}
	err := run()
	if err != nil && opts.Network != "" && e.namespace(ctx, group) != opts.Network {
		// The container it was to join ended in between.
		_ = e.docker.Remove(ctx, name)
		opts.Network = e.namespace(ctx, group)
		err = run()
	}
	if err != nil {
		_ = e.docker.Remove(context.WithoutCancel(ctx), name)
		return fmt.Errorf("container %s: %w", c.Name, err)
	}
	return nil
}

// namespace is the network of the first container of group still running, or
// "" for one of its own.
func (e *Engine) namespace(ctx context.Context, group []string) string {
	for _, name := range group {
		if c, err := e.docker.Inspect(ctx, name); err == nil && c.Running {
			return docker.NamespaceOf(name)
		}
	}
	return ""
}

// wait returns once every container has exited 0, or with mainEnds the last,
// or at the first that exited otherwise, or at the deadline; all but the first
// of these stop whatever is still running.
//
// What has exited counts before the deadline does: a container that ended
// while no Nimbus was there to see it is not out of time for that.
func (e *Engine) wait(ctx context.Context, names []string, cs []Container, mainEnds bool, deadline time.Time) error {
	for {
		running := false
		for i, name := range names {
			c, err := e.docker.Inspect(ctx, name)
			var gone *docker.NotFoundError
			switch {
			case errors.As(err, &gone):
				e.stop(names)
				return fmt.Errorf("container %s was removed while it ran", cs[i].Name)
			case err != nil || c.Running:
				running = true // not answering is not an outcome
			case c.ExitCode != 0:
				e.stop(names)
				return &exitError{cs[i].Name, c.ExitCode}
			case mainEnds && i == len(names)-1:
				e.stop(names)
				return nil
			}
		}
		if !running {
			return nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			e.stop(names)
			return errTimeout
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(left, e.cfg.Poll)):
		}
	}
}

// stop stops containers side by side, each of which may take Docker's ten
// seconds to give up on a process that ignores it.
func (e *Engine) stop(names []string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.docker.Stop(ctx, name)
		}()
	}
	wg.Wait()
}

// Containers lists an execution's containers, every attempt's that is still
// there.
func (e *Engine) Containers(ctx context.Context, id string) ([]docker.Container, error) {
	return e.docker.List(ctx, docker.LabelResource+"="+id)
}

// Stop calls an execution off and stops its containers, leaving them to be
// read. Config.Wanted must already say no.
func (e *Engine) Stop(ctx context.Context, id string) error {
	e.inFlight.Cancel(ctx, id)
	cs, err := e.Containers(ctx, id)
	if err != nil {
		return err
	}
	var names []string
	for _, c := range cs {
		if c.Running {
			names = append(names, c.Name)
		}
	}
	e.stop(names)
	return nil
}

// Remove removes the containers of executions that have ended.
func (e *Engine) Remove(ctx context.Context, id string) error {
	cs, err := e.Containers(ctx, id)
	if err != nil {
		return err
	}
	return e.remove(ctx, cs)
}

// DeleteUnder calls off every execution given, and removes every container of
// any execution whose id begins with prefix, so that one with no record left
// goes too. Config.Wanted must already say no.
func (e *Engine) DeleteUnder(ctx context.Context, prefix string, ids []string) error {
	for _, id := range ids {
		e.inFlight.Cancel(ctx, id)
	}
	cs, err := e.docker.List(ctx, docker.LabelRole+"="+Role)
	if err != nil {
		return err
	}
	var mine []docker.Container
	for _, c := range cs {
		if strings.HasPrefix(strings.ToLower(c.Labels[docker.LabelResource]), strings.ToLower(prefix)) {
			mine = append(mine, c)
		}
	}
	return e.remove(ctx, mine)
}

func (e *Engine) remove(ctx context.Context, cs []docker.Container) error {
	errs := make([]error, len(cs))
	var wg sync.WaitGroup
	for i, c := range cs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = e.docker.Remove(ctx, c.Name)
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// Shutdown calls off every execution, refuses any more, and removes every
// container of its own. Only for a Nimbus whose containers must not outlive
// it.
func (e *Engine) Shutdown(ctx context.Context) {
	e.inFlight.Close(ctx)
	cs, err := e.docker.List(ctx, docker.LabelRole+"="+Role)
	if err != nil {
		return
	}
	var mine []docker.Container
	for _, c := range cs {
		if e.cfg.Owned == nil || e.cfg.Owned(c.Labels[docker.LabelResource]) {
			mine = append(mine, c)
		}
	}
	_ = e.remove(ctx, mine)
}
