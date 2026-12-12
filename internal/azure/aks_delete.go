package azure

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Deleting an AKS cluster, across the request, the containers and a restart.
//
// The delete is answered once the containers are gone, and the record goes
// last. Until 2026-12-12 the record went first and the containers stopped
// behind a 202, so a --persist Nimbus stopped 0.1 s later left two k3s
// containers that no restart could account for. Deleting the resource group
// did the same. Now whatever interrupts a delete leaves the cluster Deleting
// for a restart to finish.
//
// Holding the answer, measured the same day against answering at once:
// azurerm 4.x takes 11 s for the cluster rather than 10, because it ignores
// the operation and reads the cluster every ten seconds until a 404. `az aks
// delete` takes 1.2 s rather than 0.5, with the containers gone when it
// returns. Answering with a running operation made az wait 31 s.

// aksDeleteWait is how long a delete holds its answer. Past it the client
// gets an operation that is still running, which az polls; azurerm reads the
// cluster either way. A variable so a test need not wait it out.
var aksDeleteWait = 20 * time.Second

// stateDeleting is a cluster whose delete has been accepted.
const stateDeleting = "Deleting"

// clustersUnder is every AKS cluster a delete of id would take with it, id
// itself included.
func (s *Server) clustersUnder(id string) []*core.Resource {
	prefix := strings.ToLower(id) + "/"
	return s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeManagedCluster) && strings.HasPrefix(strings.ToLower(r.ID)+"/", prefix)
	})
}

// deleteWithClusters deletes t, which is a cluster or the resource group
// around some.
func (s *Server) deleteWithClusters(w http.ResponseWriter, t target, clusters []*core.Resource) {
	for _, c := range clusters {
		s.setProvisioningState(c.ID, stateDeleting)
	}
	op := s.ops.start(t.ID)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		for _, c := range clusters {
			// An error means Docker is down. A live delete goes ahead
			// regardless, or a cluster that failed BECAUSE Docker was
			// down could not be deleted.
			_ = s.finishClusterDelete(ctx, c, true)
		}
		if !eq(t.Type, typeManagedCluster) {
			s.removeResource(t.ID)
		}
		s.ops.finish(op.ID, nil)
	}()
	select {
	case <-done:
	case <-time.After(aksDeleteWait):
	}
	s.markAsyncOperation(w, t, op)
	w.WriteHeader(202)
}

// finishClusterDelete removes a Deleting cluster's containers and then its
// record. Any other cluster is left alone: a client that gave up waiting
// deletes twice, and by the time the second gets here the name may belong to
// a new one.
//
// force drops the record even when Docker could not be asked to remove the
// containers; without it the cluster stays Deleting and the error says why.
func (s *Server) finishClusterDelete(ctx context.Context, c *core.Resource, force bool) error {
	s.aksDeleteMu.Lock()
	defer s.aksDeleteMu.Unlock()
	if !s.clusterIsDeleting(c.ID) {
		return nil
	}
	if err := s.k3s.Delete(ctx, c.ID, c.Name); err != nil && !force {
		return err
	}
	s.removeResource(c.ID)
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
	s.runDeprovision(deleted)
	return deleted, true
}

// finishInterruptedClusterDeletes finishes what a --persist stop cut short.
//
// Only the cluster: a resource group whose delete was cut short is still
// there with the rest of what it holds, and deleting it again works.
func (s *Server) finishInterruptedClusterDeletes(ctx context.Context) {
	for _, c := range s.clustersUnder("") {
		if !s.clusterIsDeleting(c.ID) {
			continue
		}
		// The record stays when Docker is down: the containers may come
		// back with it, and this is all that says whose they are. A later
		// restart, or another delete, finishes the job.
		if err := s.finishClusterDelete(ctx, c, false); err != nil {
			log.Printf("nimbus: cluster %s was being deleted when Nimbus stopped, and cannot be finished: %v", c.Name, err)
		}
	}
}

// clusterIsDeleting reports whether a cluster's delete has been accepted.
func (s *Server) clusterIsDeleting(id string) bool {
	res, err := s.store.Get(id)
	if err != nil || !eq(res.Type, typeManagedCluster) {
		return false
	}
	var body struct {
		Properties struct {
			ProvisioningState string `json:"provisioningState"`
		} `json:"properties"`
	}
	return json.Unmarshal(res.Body, &body) == nil && body.Properties.ProvisioningState == stateDeleting
}

// refuseWhileDeleting keeps a write from bringing back a cluster that is on
// its way out. The code and status are Nimbus's choice, and unmeasured
// against Azure.
func (s *Server) refuseWhileDeleting(clusterID string) *armError {
	if !s.clusterIsDeleting(clusterID) {
		return nil
	}
	return &armError{Status: 409, Code: "OperationNotAllowed",
		Message: "The cluster is being deleted. Try again once it is gone (Nimbus's wording)."}
}
