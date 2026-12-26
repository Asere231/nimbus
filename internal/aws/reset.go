package aws

import (
	"context"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// instanceStopTimeout bounds the removal of one instance. A variable so a test
// need not wait it out.
var instanceStopTimeout = 2 * time.Minute

// stopForReset deletes every AWS resource that runs something. The store drops
// the rest.
//
// Not through Shutdown, which keeps every container under --persist and closes
// the engines for good.
func (s *Server) stopForReset() {
	ctx, cancel := context.WithTimeout(context.Background(), eksDeleteTimeout)
	defer cancel()
	stop := map[string]func(r *core.Resource){
		// Its versions go with it.
		typeLambdaFunction: func(r *core.Resource) { s.deleteLambda(r.ID) },
		// Deletion protection is about a client's delete, not about this.
		typeEKSCluster: func(r *core.Resource) {
			s.setEKSClusterFields(r.ID, map[string]any{"status": eksDeleting})
			_ = s.finishEKSClusterDelete(ctx, r.Name, true)
		},
		// Unlike a terminate, no record is left to say `terminated`.
		typeInstance: func(r *core.Resource) {
			s.verbs.take(r.ID, func() { s.store.MarkDeleting(r.ID) })
			s.vmMu.Lock()
			defer s.vmMu.Unlock()
			// Only now does the time start: a launch holds the lock while it
			// pulls its image.
			ctx, cancel := context.WithTimeout(context.Background(), instanceStopTimeout)
			defer cancel()
			_ = s.vms.DeleteFor(ctx, r.ID, r.Name)
			_, _ = s.store.Delete(r.ID)
		},
	}
	var wg sync.WaitGroup
	for _, r := range s.store.List(func(r *core.Resource) bool { return r.Cloud == "aws" && stop[r.Type] != nil }) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop[r.Type](r)
		}()
	}
	wg.Wait()
}

// emptyForReset drops what is kept beside records that are gone: objects,
// items, messages, events and log lines. A function's code and layers went
// with its delete.
//
// Each store is told the names there are at that moment: clearing a full one
// takes a while, and what is made meanwhile keeps its data.
func (s *Server) emptyForReset() {
	names := func(typ string) map[string]bool {
		out := map[string]bool{}
		for _, r := range s.store.List(func(r *core.Resource) bool { return r.Cloud == "aws" && r.Type == typ }) {
			out[r.Name] = true
		}
		return out
	}
	s.objects.keepOnly(names(typeBucket))
	s.uploads.keepOnly(names(typeBucket))
	s.access.keepOnly(names(typeBucket))
	s.items.keepOnly(names(typeDynamoTable))
	s.streams.keepOnly(names(typeDynamoTable))
	s.logs.keepOnly(names(typeLogGroup))
	queues := names(typeQueue)
	s.queues.keepOnly(func(name string) bool { return queues[name] })
	s.events.keepOnly(func(target string) bool { return s.store.Exists(s.lambdaARN(lambdaName(target))) })
}
