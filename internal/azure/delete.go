package azure

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Deleting something that runs, across the request, the containers and a
// restart.
//
// One rule for every type with a Teardown, and for the resource group around
// one: the resource is marked as being deleted, what it runs is removed, the
// record goes last, and the answer waits for that. So whatever interrupts a
// delete leaves a record a restart can finish from.
//
// AKS clusters have worked this way since 2026-12-12; the audit the same day
// found the rest did not. The record went first and the container behind a
// 202, so with --persist a Nimbus killed 0.05 s after the request left a
// registry's, a container app's or a web app's container running, and 0.2 s
// after it a function app's image of some 3 GB, all with a 404 for the
// resource. Deleting their resource group did the same.
//
// Holding the answer, measured for a cluster against answering at once:
// azurerm 4.x takes 11 s rather than 10, because it ignores the operation
// and reads the resource every ten seconds until a 404. `az aks delete`
// takes 1.2 s rather than 0.5, with the containers gone when it returns.
// Answering with a running operation made az wait 31 s.

// deleteWait is how long a delete holds its answer. Past it the client gets
// an operation that is still running, which az polls; azurerm reads the
// resource either way. A variable so a test need not wait it out.
var deleteWait = 20 * time.Second

// deleteTimeout bounds the work behind one delete.
const deleteTimeout = 3 * time.Minute

// stateCreating is a resource whose last accepted write is still being carried
// out, a create and an update alike.
const stateCreating = "Creating"

// stateDeleting is a resource whose delete has been accepted.
const stateDeleting = "Deleting"

// runningUnder is every resource with something to tear down that a delete of
// id would take with it, id itself included.
func (s *Server) runningUnder(id string) []*core.Resource {
	prefix := strings.ToLower(id) + "/"
	return s.store.List(func(r *core.Resource) bool {
		return s.hookFor(r.Type).Teardown != nil && strings.HasPrefix(strings.ToLower(r.ID)+"/", prefix)
	})
}

// deleteRunning deletes t, which runs something or is the resource group
// around things that do.
func (s *Server) deleteRunning(w http.ResponseWriter, t target, running []*core.Resource) {
	// The request itself is counted too, so that a Shutdown waits for all of
	// it. One still removing a container when Nimbus stopped left it: measured
	// 2026-12-12 with a SIGTERM 0.1 s after the request.
	_, end, _ := s.deletes.Begin(context.Background(), "request for "+t.ID)
	s.store.MarkDeleting(t.ID)
	for _, r := range running {
		s.setProvisioningState(r.ID, stateDeleting)
	}
	s.setProvisioningState(t.ID, stateDeleting)
	op := s.ops.start(t.ID)
	done := make(chan struct{})
	go func() {
		defer end()
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
		defer cancel()
		// An error means Docker is down. A live delete goes ahead
		// regardless, or a resource that failed BECAUSE Docker was down
		// could not be deleted.
		_ = s.finishDelete(ctx, t.ID, true)
		s.ops.finish(op.ID, nil)
	}()
	if status := s.hookFor(t.Type).DeleteStatus; status != 0 {
		// A type whose delete is synchronous has no operation to hand out.
		<-done
		w.WriteHeader(status)
		return
	}
	select {
	case <-done:
	case <-time.After(deleteWait):
	}
	s.markAsyncOperation(w, t, op)
	w.WriteHeader(202)
}

// finishDelete removes what runs under a resource being deleted, and then the
// records.
//
// force drops a record even when Docker could not be asked to remove what it
// runs; without it the resource stays Deleting and the error says why.
func (s *Server) finishDelete(ctx context.Context, id string, force bool) error {
	running := s.runningUnder(id)
	errs := make([]error, len(running))
	var wg sync.WaitGroup
	for i, r := range running {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.teardown(ctx, r, force)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	_, end, err := s.deletes.Begin(ctx, id)
	defer end()
	if err == nil && s.isDeleting(id) {
		s.removeResource(id)
	}
	return err
}

// teardown removes what one resource being deleted runs, and its record. Any
// other resource is left alone: a client that gave up waiting deletes twice,
// and by the time the second gets its turn the name may belong to a new one.
func (s *Server) teardown(ctx context.Context, r *core.Resource, force bool) error {
	ctx, end, err := s.deletes.Begin(ctx, r.ID)
	defer end()
	if err != nil || !s.isDeleting(r.ID) {
		return err
	}
	t, ok := parseTarget(r.ID)
	if !ok {
		t = target{Kind: "resource", ID: r.ID, Type: r.Type, Name: r.Name, ParentID: r.ParentID}
	}
	if err := s.hookFor(r.Type).Teardown(ctx, s, t); err != nil && !force {
		return err
	}
	s.removeResource(r.ID)
	return nil
}

// removeResource drops a resource and everything beneath it, and runs what
// their types do about that. It reports whether there was one.
func (s *Server) removeResource(id string) ([]*core.Resource, bool) {
	deleted, err := s.store.Delete(id)
	if err != nil {
		return nil, false
	}
	s.runDeleteHooks(deleted)
	return deleted, true
}

// finishInterruptedDeletes finishes what a --persist stop cut short.
func (s *Server) finishInterruptedDeletes(ctx context.Context) {
	for _, r := range s.store.List(func(r *core.Resource) bool { return r.Cloud == "azure" && beingDeleted(r) }) {
		if s.isDeleting(r.ParentID) {
			continue // its parent's turn takes it
		}
		if isPool(r) {
			continue // after its cluster is adopted: finishUnfinished
		}
		// The record stays when Docker is down: the containers may come
		// back with it, and this is all that says whose they are. A later
		// restart, or another delete, finishes the job.
		if err := s.finishDelete(ctx, r.ID, false); err != nil {
			log.Printf("nimbus: %s was being deleted when Nimbus stopped, and has to wait: %v", r.Name, err)
		}
	}
}

// isDeleting reports whether a resource's delete has been accepted.
func (s *Server) isDeleting(id string) bool {
	r, err := s.store.Get(id)
	return err == nil && beingDeleted(r)
}

// beingDeleted also accepts the state alone, which is all that says so for a
// cluster whose delete was cut short by a Nimbus from before the mark.
func beingDeleted(r *core.Resource) bool {
	if r.Deleting {
		return true
	}
	var body struct {
		Properties struct {
			ProvisioningState string `json:"provisioningState"`
		} `json:"properties"`
	}
	return json.Unmarshal(r.Body, &body) == nil && body.Properties.ProvisioningState == stateDeleting
}

// refuseWhileDeleting keeps a write from bringing back a resource that is on
// its way out, or from adding to a resource group that is. The code and
// status are Nimbus's choice, and unmeasured against Azure.
func (s *Server) refuseWhileDeleting(t target) *armError {
	for _, id := range []string{t.ID, t.ParentID} {
		if id != "" && s.isDeleting(id) {
			return &armError{Status: 409, Code: "OperationNotAllowed",
				Message: "The resource '" + id + "' is being deleted. Try again once it is gone (Nimbus's wording)."}
		}
	}
	return nil
}
