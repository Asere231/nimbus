package azure

import (
	"context"
	"sync"

	"github.com/Asere231/nimbus/internal/core"
)

// stopForReset deletes every Azure resource that runs something, the way its
// own delete does (delete.go). The store drops the rest.
//
// Not through Shutdown, which keeps every container under --persist and closes
// the engines for good.
func (s *Server) stopForReset() {
	ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "azure" && s.hookFor(r.Type).Teardown != nil
	}) {
		s.store.MarkDeleting(r.ID)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.teardown(ctx, r, true)
		}()
	}
	wg.Wait()
}
