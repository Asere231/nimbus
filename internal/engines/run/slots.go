package run

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Slot is a replica that has taken a request. Done gives it back.
type Slot struct {
	Name, Container string
	Port            int
	Done            func()
}

// Acquire gives a request to a replica that has fewer than limit open, the one
// it asks for if that has room. It answers how many replicas there are and,
// when none has room, no slot.
func (e *Engine) Acquire(resourceID string, limit int, prefer string) (slot *Slot, replicas int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	svc := e.svcs[resourceID]
	if svc == nil {
		return nil, 0
	}
	all := svc.all()
	n := e.next[resourceID]
	for i := range all {
		rep := all[(n+i)%len(all)]
		if e.unready[rep.Container] || e.open[rep.Container] >= limit {
			continue
		}
		if slot == nil || rep.Container == prefer {
			slot = &Slot{Name: svc.Name, Container: rep.Container, Port: rep.Port}
		}
	}
	if slot == nil {
		return nil, len(all)
	}
	e.next[resourceID]++
	e.open[slot.Container]++
	container := slot.Container
	slot.Done = func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.open[container]--; e.open[container] <= 0 {
			delete(e.open, container)
		}
	}
	return slot, len(all)
}

// all is the replicas a service has a port for.
func (svc *Service) all() []Replica {
	out := make([]Replica, 0, svc.Count())
	if svc.Port != 0 {
		out = append(out, Replica{Container: svc.Container, Port: svc.Port})
	}
	for _, rep := range svc.Extra {
		if rep.Port != 0 {
			out = append(out, rep)
		}
	}
	return out
}

// Replicas is a service's containers and their ports, and Open how many
// requests they are answering.
func (e *Engine) Replicas(resourceID string) (all []Replica, open int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if svc := e.svcs[resourceID]; svc != nil {
		all = svc.all()
	}
	for _, rep := range all {
		open += e.open[rep.Container]
	}
	return all, open
}

// SetReady lets a replica have requests, or no more.
func (e *Engine) SetReady(container string, ready bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ready {
		delete(e.unready, container)
		return
	}
	if e.unready == nil {
		e.unready = map[string]bool{}
	}
	e.unready[container] = true
}

// Discard takes one replica out: it gets no more requests, and its containers
// are removed. The service has the others, or none.
func (e *Engine) Discard(ctx context.Context, resourceID, container string) {
	e.mu.Lock()
	svc := e.svcs[resourceID]
	if svc == nil {
		e.mu.Unlock()
		return
	}
	var left []Replica
	found := false
	for _, rep := range append([]Replica{{Container: svc.Container, Port: svc.Port}}, svc.Extra...) {
		if rep.Container == container {
			found = true
			continue
		}
		left = append(left, rep)
	}
	if !found {
		e.mu.Unlock()
		return
	}
	if len(left) == 0 {
		delete(e.svcs, resourceID)
	} else {
		fewer := *svc
		fewer.Container, fewer.Port, fewer.Extra, fewer.Replicas = left[0].Container, left[0].Port, left[1:], len(left)
		e.svcs[resourceID] = &fewer
	}
	delete(e.unready, container)
	e.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	if len(left) == 0 {
		e.removeGroup(ctx, svc)
		return
	}
	if found, err := e.docker.List(ctx, labelOwner+"="+container); err == nil {
		for _, c := range found {
			_ = e.docker.Remove(ctx, strings.TrimPrefix(c.Name, "/"))
		}
	}
	_ = e.docker.Remove(ctx, container)
}

// labelOwner is on a sidecar, and names the replica's main container.
const labelOwner = "nimbus.owner"

// DiscardDead discards the replicas whose container has ended, and says how
// many there were.
func (e *Engine) DiscardDead(ctx context.Context, resourceID string) (dead int) {
	all, _ := e.Replicas(resourceID)
	for _, rep := range all {
		var ended *EndedError
		var gone *docker.NotFoundError
		if err := docker.Ended(ctx, e.docker, rep.Container); errors.As(err, &ended) || errors.As(err, &gone) {
			e.Discard(ctx, resourceID, rep.Container)
			dead++
		}
	}
	return dead
}

// Forward sends one request to a slot's replica. failed is told of an error
// that left it with no answer, and writes one. h2 speaks HTTP/2 to it.
func Forward(w http.ResponseWriter, r *http.Request, slot *Slot, h2 bool, failed func(http.ResponseWriter, error)) {
	p := proxyTo(slot.Port)
	p.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) { failed(w, err) }
	if h2 {
		t := h2c()
		defer t.CloseIdleConnections()
		p.Transport = t
	}
	p.ServeHTTP(w, r)
}
