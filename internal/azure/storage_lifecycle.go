package azure

import (
	"encoding/json"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
)

// An account's lifecycle management policy, managementPolicies/default.
//
// azure-mgmt-storage's management policy client (az 2.90.0) takes only 200
// for a create and 200 or 204 for a delete, and azurerm 4.81.0 refused the
// 201 a create used to get: measured 2026-12-19, neither could create one.
// The rules are run by storage/lifecycle.go, from the ticker in keyvault.go.

const typeManagementPolicy = typeStorageAccount + "/managementPolicies"

func registerManagementPolicyHooks(s *Server) {
	s.registerHook(typeManagementPolicy, Hook{
		Backing:      "real",
		CreateStatus: 200,
		DeleteStatus: 200,
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			// "The name of the Storage Account Management Policy. It should
			// always be 'default'" -- the REST reference's path parameter.
			if !eq(t.Name, "default") {
				return &armError{400, "InvalidResourceName",
					"A management policy is always named default; this one is named " + t.Name + "."}
			}
			raw, _ := json.Marshal(body)
			if _, err := storage.ParseLifecycle(raw); err != nil {
				// The code is Nimbus's; the page names none.
				return &armError{400, "InvalidManagementPolicy", err.Error()}
			}
			if props, _ := body["properties"].(map[string]any); props != nil {
				props["lastModifiedTime"] = time.Now().UTC().Format(time.RFC3339Nano)
			}
			return nil
		},
	})
}

// sweepLifecycle runs every account's policy once.
func (s *Server) sweepLifecycle(now time.Time) {
	for _, res := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeManagementPolicy) }) {
		p, err := storage.ParseLifecycle(res.Body)
		if err != nil {
			continue // refused when it was written; one from an older Nimbus
		}
		account := accountFromContainerID(res.ID)
		s.storage.Store().ApplyLifecycle(account, s.storageAccountSettings(account), p, now)
	}
}
