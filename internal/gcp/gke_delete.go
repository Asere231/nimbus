package gcp

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Deleting a GKE cluster, across the request, the containers and a restart.
//
// The delete is answered once the containers are gone. Until 2026-12-11 it
// answered DONE at once, and Terraform, which then goes straight on to the
// network, was let past a cluster still stopping. The network's delete took
// the cluster's record with it, so a --persist Nimbus stopped at that moment
// left two k3s containers that no restart could account for. Holding the
// answer was measured through a proxy at 2 to 8 s for the whole destroy;
// answering RUNNING at once made it 16 s, because the provider polls an
// operation every ten.
//
// The record goes last, so whatever interrupts this leaves the cluster
// STOPPING for a restart to finish.

// clusterDeleteWait is how long a delete holds its answer. Past it the
// client gets a RUNNING operation to poll, which terraform and gcloud both
// do: a start still in flight can hold the containers for minutes. A
// variable so a test need not wait it out.
var clusterDeleteWait = 20 * time.Second

// clusterStopping is a cluster whose delete has been accepted.
const clusterStopping = "STOPPING"

// settleCluster records how a start ended, unless the cluster has been
// deleted meanwhile. The delete waits for the start before it stops the
// containers; with RUNNING written over STOPPING in that gap, a restart
// would adopt the cluster instead of finishing its delete.
func settleCluster(status string, change func(body map[string]any)) func(map[string]any) error {
	return func(body map[string]any) error {
		if body["status"] == clusterStopping {
			return nil
		}
		body["status"] = status
		change(body)
		return nil
	}
}

func (s *Server) deleteCluster(w http.ResponseWriter, location, name string) *apiError {
	id := s.clusterLink(location, name)
	if _, aerr := s.loadCluster(location, name); aerr != nil {
		return aerr
	}
	s.markClusterStopping(location, name)

	op := s.newRunningGKEOperation(location, "DELETE_CLUSTER", id)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
		defer cancel()
		s.finishClusterDelete(ctx, location, name)
		s.operations.finish(op.SelfLink, nil)
	}()
	select {
	case <-done:
		// Re-read, for the finished copy.
		if finished := s.operations.get(op.SelfLink); finished != nil {
			op = finished
		}
	case <-time.After(clusterDeleteWait):
	}
	writeJSON(w, http.StatusOK, op)
	return nil
}

// markClusterStopping accepts a cluster's delete, and calls off its start.
func (s *Server) markClusterStopping(location, name string) {
	id := s.clusterLink(location, name)
	_ = s.store.Update(id, func(body map[string]any) error {
		body["status"] = clusterStopping
		return nil
	})
	// The webhook files go NOW, not after the container: k3s read them when
	// it started and never again. Measured when the delete still answered
	// at once: a destroy followed by a SIGTERM left the pair behind.
	s.removeGKEWebhooks(location, name)

	s.clusterStarts.cancel(id)
}

// clusterStarts is the starts in flight, by cluster, so a delete can cancel
// one rather than wait for it. The delete removes the webhook files k3s reads
// as it starts, so the start it would wait for can only time out: measured,
// four minutes.
type clusterStarts struct {
	mu sync.Mutex
	m  map[string]context.CancelFunc
}

func (c *clusterStarts) begin(ctx context.Context, id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]context.CancelFunc{}
	}
	c.m[id] = cancel
	return ctx, func() {
		cancel()
		c.mu.Lock()
		delete(c.m, id)
		c.mu.Unlock()
	}
}

// cancel must come after the cluster is marked STOPPING: a start that begins
// later sees the mark, and one that began earlier is in the map.
func (c *clusterStarts) cancel(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if stop := c.m[id]; stop != nil {
		stop()
	}
}

// finishClusterDelete removes a STOPPING cluster's containers and then its
// record. Any other cluster is left alone: a client that gave up waiting
// deletes twice, and by the time the second gets here the name may belong to
// a new one.
//
// Under gkeMu, which a start holds. A scale does not: the engine's delete
// calls it off, waits for it, and refuses any that comes later.
func (s *Server) finishClusterDelete(ctx context.Context, location, name string) {
	s.gkeMu.Lock()
	defer s.gkeMu.Unlock()
	id := s.clusterLink(location, name)
	if !s.clusterIsStopping(id) {
		return
	}
	// An error means Docker is down. A live delete goes ahead regardless,
	// or a cluster that failed BECAUSE Docker was down could not be deleted.
	_ = s.k3s.Delete(ctx, id, name)
	_, _ = s.store.Delete(id)
}

// finishInterruptedClusterDeletes finishes what a --persist stop cut short.
func (s *Server) finishInterruptedClusterDeletes(ctx context.Context) {
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "gcp" && r.Type == TypeGKECluster
	}) {
		if !s.clusterIsStopping(res.ID) {
			continue
		}
		s.gkeMu.Lock()
		// Here the record stays when Docker is down: the containers may
		// come back with it, and this is all that says whose they are. A
		// later restart, or another delete, finishes the job.
		if err := s.k3s.Delete(ctx, res.ID, res.Name); err != nil {
			log.Printf("nimbus: cluster %s was being deleted when Nimbus stopped, and cannot be finished: %v", res.Name, err)
		} else {
			_, _ = s.store.Delete(res.ID)
		}
		s.gkeMu.Unlock()
	}
}

// clusterIsStopping reports whether a cluster's delete has been accepted.
func (s *Server) clusterIsStopping(id string) bool {
	res, err := s.store.Get(id)
	if err != nil || res.Type != TypeGKECluster {
		return false
	}
	var body struct {
		Status string `json:"status"`
	}
	return json.Unmarshal(res.Body, &body) == nil && body.Status == clusterStopping
}
