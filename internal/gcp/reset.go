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

// emptyForReset drops what is kept beside records that are gone: objects and
// messages. A function's code went with its delete. Each store is told the
// names there are at that moment, so what is made meanwhile keeps its data.
func (s *Server) emptyForReset() {
	buckets := map[string]bool{}
	for _, r := range s.store.List(func(r *core.Resource) bool { return r.Type == TypeBucket }) {
		buckets[r.Name] = true
	}
	s.objects.keepOnly(buckets)

	messages := map[string]bool{}
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Type == TypeSubscription || r.Type == TypeTopic || r.Type == TypeSnapshot
	}) {
		messages[r.ID] = true
	}
	s.messages.keepOnly(messages)
}
