package run

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httputil"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Changing how many replicas a service runs, down to none (2026-12-19).
//
// A registered Service is never changed: a scale registers a new one in its
// place. The proxy and the plugins read what Get hands them without a lock.

// drainTimeout is how long a replica being removed may take to finish the
// requests it has. Kubernetes' and Container Apps' termination grace period
// is 30 seconds when nobody sets one.
const drainTimeout = 30 * time.Second

// settleTime is how long a container that serves no port has to stay up
// before it counts as started. There is nothing to ask it; what can be seen
// is a process that ends at once.
const settleTime = time.Second

// EndedError is a start whose process ended before it was ready.
type EndedError = docker.EndedError

// Count is how many replicas a service runs. None for nil, which is what Get
// answers for a service scaled to zero.
func (svc *Service) Count() int {
	if svc == nil {
		return 0
	}
	return 1 + len(svc.Extra)
}

// Scale changes how many replicas a service runs.
//
// decide is asked once this call's turn has come, with what is running then,
// nil for nothing: a scale waits for the starts and scales before it, and the
// answer may have changed meanwhile. It returns the service as configured and
// how many replicas to run. A nil service leaves everything as it is.
func (e *Engine) Scale(ctx context.Context, id string, decide func(running *Service) (*Service, int)) error {
	if !e.beginStart() {
		return errShuttingDown(&Service{Name: id})
	}
	defer e.endStart()
	ctx, end, err := e.inFlight.Begin(ctx, id)
	defer end()
	if err != nil {
		return err
	}
	if e.cfg.Wanted != nil && !e.cfg.Wanted(id) {
		return errDeleted(&Service{Name: id})
	}
	running := e.Get(id)
	spec, want := decide(running)
	want = min(want, MaxReplicas)
	if spec == nil || want == running.Count() {
		return nil
	}
	if running == nil {
		spec.Replicas = want
		err = e.start(ctx, spec)
	} else if want > running.Count() {
		err = e.addReplicas(ctx, running, spec, want)
	} else {
		e.dropReplicas(ctx, running, spec, want)
	}
	if e.isClosing() {
		e.discard(spec)
		return errShuttingDown(spec)
	}
	return err
}

// numberOf is a replica's number, which its container's name is made from.
func (e *Engine) numberOf(spec *Service, container string) int {
	for i := 0; i < 2*MaxReplicas; i++ {
		if replicaName(e.cfg.NamePrefix, spec, i) == container {
			return i
		}
	}
	return -1
}

func (e *Engine) addReplicas(ctx context.Context, running, spec *Service, want int) error {
	for _, image := range spec.images() {
		if err := e.ensureImage(ctx, image); err != nil {
			return err
		}
	}
	if spec.ContainerPort == 0 {
		spec.ContainerPort = DefaultContainerPort
	}
	var held []int
	defer func() { e.releasePorts(held) }()
	used := map[int]bool{e.numberOf(spec, running.Container): true}
	for _, rep := range running.Extra {
		used[e.numberOf(spec, rep.Container)] = true
	}
	for running.Count() < want {
		n := 1
		for used[n] {
			n++
		}
		used[n] = true
		rep, err := e.startReplica(ctx, spec, n, spec.env(), e.cfg.PortBase, &held)
		if err == nil {
			// It is sent nothing until it answers.
			err = e.waitAnswer(ctx, spec, rep.Container, rep.Port)
		}
		if err != nil {
			e.removeReplica(context.WithoutCancel(ctx), spec, rep.Container, n)
			return err
		}
		running = e.join(spec, rep)
	}
	return nil
}

// join adds a replica that is ready to what is registered now, which may be
// less than there was when it was started: one may have been discarded.
func (e *Engine) join(spec *Service, rep Replica) *Service {
	e.mu.Lock()
	defer e.mu.Unlock()
	var more Service
	if now := e.svcs[spec.ResourceID]; now != nil {
		more = *now
		more.Extra = append(append([]Replica{}, now.Extra...), rep)
	} else {
		more = *spec
		more.Container, more.Port, more.Sidecars, more.Extra = rep.Container, rep.Port, rep.Sidecars, nil
	}
	more.Replicas = more.Count()
	e.svcs[spec.ResourceID] = &more
	return &more
}

// dropReplicas takes replicas away, the last added first, and all of them for
// want 0. What goes is out of the registry before it is waited for, so
// nothing new is sent to it.
func (e *Engine) dropReplicas(ctx context.Context, running, spec *Service, want int) {
	if want <= 0 {
		e.Forget(running.ResourceID)
		e.drain(ctx, running.Container)
		for _, rep := range running.Extra {
			e.drain(ctx, rep.Container)
		}
		e.removeGroup(context.WithoutCancel(ctx), running)
		return
	}
	fewer := *running
	fewer.Extra = append([]Replica{}, running.Extra[:want-1]...)
	fewer.Replicas = want
	e.Put(&fewer)
	for _, rep := range running.Extra[want-1:] {
		e.drain(ctx, rep.Container)
		e.removeReplica(context.WithoutCancel(ctx), spec, rep.Container, e.numberOf(spec, rep.Container))
	}
}

// removeReplica removes one replica and its sidecars, by the names they were
// given: after a restart the registry knows the replica and not its sidecars.
// The sidecars go first, since they live in its network.
func (e *Engine) removeReplica(ctx context.Context, spec *Service, container string, n int) {
	for _, s := range spec.Sidecars {
		_ = e.docker.Remove(ctx, sidecarName(e.cfg.NamePrefix, spec, n, s.Name))
	}
	if container != "" {
		_ = e.docker.Remove(ctx, container)
	}
}

// drain waits for a container to finish the requests it is answering.
func (e *Engine) drain(ctx context.Context, container string) {
	for end := time.Now().Add(drainTimeout); time.Now().Before(end) && ctx.Err() == nil && !e.isClosing(); {
		e.mu.Lock()
		open := e.open[container]
		e.mu.Unlock()
		if open == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// pick chooses the replica of svc that answers the next request, round robin,
// and counts the request in. done counts it out.
func (e *Engine) pick(svc *Service) (container string, port int, done func(), ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.pickLocked(svc)
}

func (e *Engine) pickLocked(svc *Service) (container string, port int, done func(), ok bool) {
	all := make([]Replica, 0, svc.Count())
	if svc.Port != 0 {
		all = append(all, Replica{Container: svc.Container, Port: svc.Port})
	}
	for _, rep := range svc.Extra {
		if rep.Port != 0 {
			all = append(all, rep)
		}
	}
	if len(all) == 0 {
		return "", 0, nil, false
	}
	rep := all[e.next[svc.ResourceID]%len(all)]
	e.next[svc.ResourceID]++
	e.open[rep.Container]++
	return rep.Container, rep.Port, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.open[rep.Container]--; e.open[rep.Container] <= 0 {
			delete(e.open, rep.Container)
		}
	}, true
}

// ProxyRunning forwards a request to a service if it is running, and reports
// whether it was. Choosing the replica and finding the service are one step,
// so a replica a scale has already taken out is never chosen.
func (e *Engine) ProxyRunning(w http.ResponseWriter, r *http.Request, resourceID string) bool {
	e.mu.Lock()
	svc := e.svcs[resourceID]
	if svc == nil {
		e.mu.Unlock()
		return false
	}
	container, port, done, ok := e.pickLocked(svc)
	e.mu.Unlock()
	if !ok {
		return false
	}
	defer done()
	forward(w, r, svc.Name, container, port)
	return true
}

func forward(w http.ResponseWriter, r *http.Request, name, container string, port int) {
	p := proxyTo(port)
	p.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		http.Error(w, fmt.Sprintf("nimbus: service %q did not answer: %v\n\n"+
			"Check `docker logs %s`", name, err, container), http.StatusBadGateway)
	}
	p.ServeHTTP(w, r)
}

func proxyTo(port int) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{Director: func(r *http.Request) {
		r.URL.Scheme = "http"
		r.URL.Host = fmt.Sprintf("127.0.0.1:%d", port)
	}}
}

// env is what the main container of every replica is given.
func (svc *Service) env() map[string]string {
	env := map[string]string{}
	for k, v := range svc.Env {
		env[k] = v
	}
	// PORT is the contract. A container is told where to listen rather
	// than being assumed to have guessed the same number.
	env["PORT"] = fmt.Sprintf("%d", svc.ContainerPort)
	return env
}

// runMain runs a replica's main container, publishing its port unless the
// service serves none, and returns the host port.
func (e *Engine) runMain(ctx context.Context, svc *Service, name string, env map[string]string,
	portBase int, held *[]int) (int, error) {
	opts := func(port int) docker.RunOptions {
		o := docker.RunOptions{
			Name:       name,
			Image:      svc.Image,
			Entrypoint: entrypointOf(svc.Command),
			Args:       commandArgs(svc.Command, svc.Args),
			Env:        env,
			Volumes:    svc.Volumes,
			Restart:    restartPolicy(svc),
			WorkDir:    svc.WorkDir, CPUs: svc.CPUs, Memory: svc.Memory, Anonymous: svc.EmptyDirs, HostAliases: svc.HostAliases,
			Labels: map[string]string{
				docker.LabelService:  svc.Name,
				docker.LabelResource: svc.ResourceID,
				docker.LabelRole:     e.cfg.Role,
			},
		}
		if port != 0 {
			o.Ports = map[string]string{
				fmt.Sprintf("127.0.0.1:%d", port): fmt.Sprintf("%d", svc.ContainerPort),
			}
		}
		return o
	}
	if svc.NoPort {
		ctx, cancel := e.uncancelled(ctx)
		defer cancel()
		_, err := e.docker.Run(ctx, opts(0))
		return 0, err
	}
	return e.runPublished(ctx, portBase, held, opts)
}

// waitUp is the readiness of a service that serves no port: its container has
// stayed up for settleTime.
func (e *Engine) waitUp(ctx context.Context, svc *Service, container string) error {
	for up := time.Now(); ; {
		if e.isClosing() {
			return errShuttingDown(svc)
		}
		if _, err := e.docker.Inspect(ctx, container); err != nil {
			return err // staying up is all there is to see, so it has to be seen
		}
		if err := docker.Ended(ctx, e.docker, container); err != nil {
			return err
		}
		if time.Since(up) >= settleTime {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
