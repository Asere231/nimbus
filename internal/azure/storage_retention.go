package azure

import (
	"encoding/json"
	"fmt"

	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
)

// What an account keeps of what is deleted is decided by blobServices/default,
// and the data plane asks for it on every request.

// registerBlobServiceHooks judges blobServices/default, whose settings switch
// account-wide features on. One that Nimbus does not have is refused when
// turned ON and accepted off, which is what azurerm sends for a
// blob_properties block that names none: until 2026-12-19 each was stored and
// echoed back, so the apply succeeded, the plan was clean and the deleted
// blob was gone.
//
// The status and code of those refusals are Nimbus's: real Azure accepts them.
func registerBlobServiceHooks(s *Server) {
	s.registerHook(typeStorageAccount+"/blobServices", Hook{
		Backing: "real",
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			props, _ := body["properties"].(map[string]any)
			for _, f := range []struct{ setting, flag, what string }{
				{"isVersioningEnabled", "", "blob versioning"},
				{"containerDeleteRetentionPolicy", "enabled", "container soft delete"},
				{"changeFeed", "enabled", "the blob change feed"},
				{"restorePolicy", "enabled", "point-in-time restore"},
				{"lastAccessTimeTrackingPolicy", "enable", "last access time tracking"},
			} {
				if settingOn(props[f.setting], f.flag) {
					return &armError{400, "FeatureNotImplementedByNimbus",
						"properties." + f.setting + " turns on " + f.what + ", which Nimbus does not implement, " +
							"so it is refused rather than accepted and ignored. Leave it off to use this account in Nimbus."}
				}
			}
			if !settingOn(props["deleteRetentionPolicy"], "enabled") {
				return nil
			}
			if s.storageAccountSettings(accountFromContainerID(t.ID)).HNS {
				return &armError{400, "FeatureNotImplementedByNimbus", hnsSoftDelete}
			}
			return retentionDays(props, "deleteRetentionPolicy")
		},
	})
}

const hnsSoftDelete = "deleteRetentionPolicy turns on blob soft delete, which Nimbus does not implement for an account with a " +
	"hierarchical namespace, so it is refused rather than accepted and ignored."

// settingOn reads a setting that is a boolean, or an object with one in flag.
func settingOn(v any, flag string) bool {
	if m, ok := v.(map[string]any); ok && flag != "" {
		v = m[flag]
	}
	on, _ := v.(bool)
	return on
}

// retentionDays refuses a policy that is on for other than 1 to 365 days,
// which is Microsoft's range.
func retentionDays(props map[string]any, policy string) *armError {
	p, _ := props[policy].(map[string]any)
	if n := intOr(p["days"], 0); n < 1 || n > 365 {
		return &armError{400, "InvalidValuesForRequestParameters",
			fmt.Sprintf("properties.%s.days must be from 1 to 365; got %v.", policy, p["days"])}
	}
	return nil
}

// blobServiceSettings adds what blobServices/default says to the account's
// settings.
func (s *Server) blobServiceSettings(accountID string, out *storage.AccountSettings) {
	res, err := s.store.Get(accountID + "/blobServices/default")
	if err != nil {
		return
	}
	var body struct {
		Properties struct {
			DeleteRetentionPolicy struct {
				Enabled, AllowPermanentDelete bool
				Days                          int
			}
		}
	}
	_ = json.Unmarshal(res.Body, &body)
	if p := body.Properties.DeleteRetentionPolicy; p.Enabled {
		out.BlobRetention, out.PermanentDelete = p.Days, p.AllowPermanentDelete
	}
}

// setBlobRetention is the data plane's side of the same setting.
func (s *Server) setBlobRetention(account string, days int, permanent bool) string {
	if days > 0 && s.storageAccountSettings(account).HNS {
		return hnsSoftDelete
	}
	for _, res := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeStorageAccount) && eq(r.Name, account) }) {
		_ = s.store.Update(res.ID+"/blobServices/default", func(body map[string]any) error {
			props, _ := body["properties"].(map[string]any)
			if props == nil {
				props = map[string]any{}
				body["properties"] = props
			}
			p := map[string]any{"enabled": days > 0}
			if days > 0 {
				p["days"] = days
				if permanent {
					p["allowPermanentDelete"] = true
				}
			}
			props["deleteRetentionPolicy"] = p
			return nil
		})
	}
	return ""
}
