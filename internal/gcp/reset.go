package gcp

import (
	"context"
	"sync"

	"github.com/Asere231/nimbus/internal/core"
)

// stopForReset deletes every GCP resource that runs something, the way its own
// delete does (delete.go, gke_delete.go). The store drops the rest.
//
// Not through Shutdown, which keeps every container under --persist and closes
// the engines for good.
func (s *Server) stopForReset() {
	ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
	defer cancel()
	runs := s.teardowns()
	var wg sync.WaitGroup
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "gcp" && (runs[r.Type] != nil || r.Type == TypeGKECluster)
	}) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r.Type == TypeGKECluster {
				s.markClusterStopping(r.Location, r.Name)
				s.finishClusterDelete(ctx, r.Location, r.Name)
				return
			}
			s.deleteRunning(r.ID)
		}()
	}
	wg.Wait()
}
