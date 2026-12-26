package azure

import (
	"context"
	"strings"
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

// emptyForReset drops what is kept beside records that are gone. Each type's
// own delete says what that is, and a few things outlive an ordinary delete: a
// vault and an API Management service are only soft-deleted by one, and a
// workspace's rows stay. A name that is back already is a new resource's.
func (s *Server) emptyForReset(gone []*core.Resource) {
	for _, r := range gone {
		if !s.store.Exists(r.ID) {
			s.runDeleteHooks([]*core.Resource{r}) // no other cloud's type has a hook here
		}
	}
	s.vaults.clear()
	s.deletedAPIM.clear()

	// The records are asked after the data: data is made after its record.
	accounts, vaults := s.storage.Store().Accounts(), s.keyvault.Store().Vaults()
	liveAccounts, liveVaults := s.names(typeStorageAccount), s.names(typeKeyVault)
	for _, a := range accounts {
		if !liveAccounts[strings.ToLower(a.Name)] {
			s.storage.Store().DeleteAccount(a.Name)
		}
	}
	for _, v := range vaults {
		if !liveVaults[strings.ToLower(v.Name)] {
			s.keyvault.Store().DeleteVault(v.Name)
		}
	}
	workspaces := map[string]bool{}
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeLogAnalyticsWorkspace) }) {
		workspaces[str(appProperties(r)["customerId"])] = true
	}
	s.logs.keepOnly(workspaces)
	s.systemLog.keepOnly(s.store.Exists)
	s.egRetry.keepOnly(s.store.Exists)
}

// names are the names there are of one type, in lower case.
func (s *Server) names(typ string) map[string]bool {
	out := map[string]bool{}
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typ) }) {
		out[strings.ToLower(r.Name)] = true
	}
	return out
}
