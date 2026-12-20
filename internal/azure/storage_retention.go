package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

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
				{"changeFeed", "enabled", "the blob change feed"},
				{"restorePolicy", "enabled", "point-in-time restore"},
			} {
				if settingOn(props[f.setting], f.flag) {
					return &armError{400, "FeatureNotImplementedByNimbus",
						"properties." + f.setting + " turns on " + f.what + ", which Nimbus does not implement, " +
							"so it is refused rather than accepted and ignored. Leave it off to use this account in Nimbus."}
				}
			}
			if p, ok := props["lastAccessTimeTrackingPolicy"].(map[string]any); ok && settingOn(p, "enable") {
				// The three are read-only in the API, and it answers them.
				p["name"], p["trackingGranularityInDays"], p["blobType"] = "AccessTimeTracking", 1, []any{"blockBlob"}
			}
			if settingOn(props["isVersioningEnabled"], "") && s.storageAccountSettings(accountFromContainerID(t.ID)).HNS {
				// Nor has real Azure: "Storage accounts with a hierarchical
				// namespace enabled ... aren't currently supported." The page
				// gives no code; this one is Nimbus's.
				return &armError{409, "FeatureNotSupportedForAccount",
					"properties.isVersioningEnabled cannot be true: the account has a hierarchical namespace, which blob versioning does not support."}
			}
			if err := retentionDays(props, "containerDeleteRetentionPolicy"); err != nil {
				return err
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
	if !settingOn(props[policy], "enabled") {
		return nil
	}
	p, _ := props[policy].(map[string]any)
	if n := intOr(p["days"], 0); n < 1 || n > 365 {
		return &armError{400, "InvalidValuesForRequestParameters",
			fmt.Sprintf("properties.%s.days must be from 1 to 365; got %v.", policy, p["days"])}
	}
	return nil
}

// registerFileServiceHooks judges fileServices/default. Share soft delete is on
// for a new account, for 7 days, as Azure has it.
func registerFileServiceHooks(s *Server) {
	s.registerHook(typeStorageAccount+"/fileServices", Hook{
		Backing: "real",
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			props, _ := body["properties"].(map[string]any)
			if p, _ := props["protocolSettings"].(map[string]any); p != nil {
				// azurerm sends every SMB setting it was not given as "", and
				// reads one that comes back as an smb block to remove.
				if smb, _ := p["smb"].(map[string]any); smb != nil {
					for k, v := range smb {
						if v == "" || v == nil {
							delete(smb, k)
						}
					}
				}
			}
			return retentionDays(props, "shareDeleteRetentionPolicy")
		},
	})
}

// deletedBody is a soft-deleted container or share in an ARM listing.
func deletedBody(id, typ string, d storage.Removed, more func(map[string]any)) map[string]any {
	props := map[string]any{"deleted": true, "deletedTime": d.At.UTC().Format(time.RFC3339Nano),
		"remainingRetentionDays": d.DaysLeft, "version": d.Version}
	if more != nil {
		more(props)
	}
	return map[string]any{"id": id, "name": d.Name, "type": typ, "properties": props}
}

func (s *Server) listDeletedContainers(w http.ResponseWriter, t target) (note string, done bool) {
	a := s.storage.Store().Account(accountFromContainerID(t.ID))
	if a == nil {
		return "", false
	}
	out := []any{}
	for _, d := range s.storage.RemovedContainers(a) {
		out = append(out, deletedBody(t.ID+"/"+d.Name, typeStorageContainer, d, nil))
	}
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeStorageContainer) && eq(accountFromContainerID(r.ID), a.Name)
	}) {
		var body map[string]any
		_ = json.Unmarshal(res.Body, &body)
		out = append(out, body)
	}
	writeJSON(w, 200, map[string]any{"value": out})
	return "", true
}

// restoreShare is POST .../shares/{name}/restore.
func (s *Server) restoreShare(w http.ResponseWriter, r *http.Request, t target) string {
	share := t.ID[strings.LastIndex(t.ID, "/")+1:]
	a := s.storage.Store().Account(accountFromContainerID(t.ID))
	if a == nil {
		writeError(w, 404, "ResourceNotFound", "The storage account was not found.")
		return "restore share: no account"
	}
	body, err := readBody(r)
	if err != nil {
		writeError(w, 400, "InvalidRequestContent", "%v", err)
		return "restore share: bad body"
	}
	status, code, msg := s.storage.RestoreShare(a, share, str(body["deletedShareName"]), str(body["deletedShareVersion"]))
	if code != "" {
		writeError(w, status, code, "%s", msg)
		return "restore share: " + code
	}
	w.WriteHeader(200)
	return ""
}

// blobServiceSettings adds what blobServices/default and fileServices/default
// say to the account's settings.
func (s *Server) blobServiceSettings(accountID string, out *storage.AccountSettings) {
	res, err := s.store.Get(accountID + "/blobServices/default")
	if err != nil {
		return
	}
	var body struct {
		Properties struct {
			IsVersioningEnabled          bool
			LastAccessTimeTrackingPolicy struct{ Enable bool }
			DeleteRetentionPolicy        struct {
				Enabled, AllowPermanentDelete bool
				Days                          int
			}
			ContainerDeleteRetentionPolicy, ShareDeleteRetentionPolicy struct {
				Enabled bool
				Days    int
			}
		}
	}
	if files, err := s.store.Get(accountID + "/fileServices/default"); err == nil {
		_ = json.Unmarshal(files.Body, &body)
		if p := body.Properties.ShareDeleteRetentionPolicy; p.Enabled {
			out.ShareRetention = p.Days
		}
	}
	_ = json.Unmarshal(res.Body, &body)
	out.Versioning = body.Properties.IsVersioningEnabled
	out.LastAccess = body.Properties.LastAccessTimeTrackingPolicy.Enable
	if p := body.Properties.ContainerDeleteRetentionPolicy; p.Enabled {
		out.ContainerRetention = p.Days
	}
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
