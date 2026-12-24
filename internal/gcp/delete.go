package gcp

import (
	"context"
	"log"

	"github.com/Asere231/nimbus/internal/core"
)

// Deleting something that runs: marked first, what it runs next, the record
// last, all before the answer. GKE has its own, in gke_delete.go, because a
// cluster can take longer than an answer should wait.
//
// The container went first and nothing recorded that it was going, so a
// --persist Nimbus killed 0.05 to 0.6 s after the request came back with an
// instance RUNNING, a service SUCCEEDED or a function ACTIVE and no container
// (measured 2026-12-12). The mark is what a restart finishes from. Azure's
// delete.go has the same rule.

// teardowns is what each type that runs something does about its delete. It
// returns an error only when Docker could not be asked to remove anything.
func (s *Server) teardowns() map[string]func(ctx context.Context, r *core.Resource) error {
	return map[string]func(ctx context.Context, r *core.Resource) error{
		TypeInstance:     s.teardownInstance,
		TypeRunService:   s.teardownService,
		TypeRunJob:       s.teardownJob,
		TypeRunExecution: s.teardownExecution,
		TypeFunction:     s.teardownFunction,
	}
}

// deleteRunning deletes an instance, a service or a function by store id. It
// reports whether there was one.
func (s *Server) deleteRunning(id string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
	defer cancel()
	r, err := s.store.Get(id)
	if err != nil {
		return false
	}
	s.store.MarkDeleting(id)
	_, end, _ := s.deletes.Begin(ctx, id)
	defer end()
	if !s.store.Exists(id) || s.store.Wanted(id) {
		return true // another delete took it, and it may have been made again
	}
	// With Docker down the delete goes ahead: there is nothing to remove.
	_ = s.teardowns()[r.Type](ctx, r)
	_, _ = s.store.Delete(id)
	return true
}

// finishInterruptedDeletes finishes what a --persist stop cut short. With
// Docker down the record stays, so a later restart can.
func (s *Server) finishInterruptedDeletes(ctx context.Context) {
	for typ, teardown := range s.teardowns() {
		for _, r := range s.store.List(func(r *core.Resource) bool {
			return r.Cloud == "gcp" && r.Type == typ && r.Deleting
		}) {
			if err := teardown(ctx, r); err != nil {
				log.Printf("nimbus: %s was being deleted when Nimbus stopped, and cannot be finished: %v", r.Name, err)
				continue
			}
			_, _ = s.store.Delete(r.ID)
		}
	}
}

// teardownInstance takes s.vmMu, which a boot holds, so a boot either sees
// the mark or is over.
func (s *Server) teardownInstance(ctx context.Context, r *core.Resource) error {
	s.vmMu.Lock()
	defer s.vmMu.Unlock()
	return s.vms.DeleteFor(ctx, r.ID, r.Name)
}

// teardownService stops every revision's container, found in the STORE: a
// traffic split runs one for each serving revision, and after a restart the
// registry knows only what it adopted. The service's own id is the latest
// revision's record under a second name.
func (s *Server) teardownService(ctx context.Context, r *core.Resource) error {
	var failed error
	for _, rev := range s.store.List(func(o *core.Resource) bool {
		return o.Type == TypeRunRevision && o.ParentID == r.ID
	}) {
		if err := s.services.Delete(ctx, rev.ID); err != nil {
			failed = err
		}
	}
	if err := s.services.Delete(ctx, r.ID); err != nil {
		failed = err
	}
	// And any whose revision has no record: an older Nimbus let one that was
	// serving be deleted.
	s.retireRevisions(ctx, r.ID, nil)
	return failed
}

func (s *Server) teardownFunction(ctx context.Context, r *core.Resource) error {
	err := s.functions.Delete(ctx, r.ID)
	// The image, ALWAYS, by its derived tag. The engine removes one it
	// remembers building, and after a restart it remembers nothing: measured,
	// a destroy after a restart left the image, which nothing in `docker ps`
	// shows.
	_ = s.functions.Docker().RemoveImage(ctx, functionImageTag(r.Name, r.ID))
	s.removeFunctionCode(r.ID)
	return err
}
