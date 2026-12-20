package azure

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
)

// File shares, as ARM sees them.
//
// A share can be made in two places: through ARM (azurerm_storage_share with
// storage_account_id, `az storage share-rm`) and on the data plane (the SDKs,
// `az storage share`, azurerm with storage_account_name). It is one share
// either way, so what is written in one place shows in the other, as a blob
// container's is.

const typeStorageShare = "Microsoft.Storage/storageAccounts/fileServices/shares"

func registerShareHooks(s *Server) {
	s.registerHook(typeStorageShare, Hook{
		Backing:      "real",
		DeleteStatus: 200, // synchronous, as a container's is
		BeforePut:    beforeSharePut,
		AfterPut: func(s *Server, t target, body map[string]any) {
			a := s.storage.Store().Account(accountFromContainerID(t.ID))
			if a == nil {
				return
			}
			props, _ := body["properties"].(map[string]any)
			a.PutShare(t.Name, shareSettingsFrom(props))
			s.storage.Store().SaveShares(a)
		},
		AfterDelete: func(s *Server, t target, body map[string]any) {
			if a := s.storage.Store().Account(accountFromContainerID(t.ID)); a != nil && s.storage.RemoveShare(a, t.Name) {
				s.storage.Store().SaveShares(a)
			}
		},
	})
}

// beforeSharePut fills in what ARM answers for what a client left out, and
// refuses what nothing here would act on.
func beforeSharePut(s *Server, t target, body, existing map[string]any) *armError {
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		body["properties"] = props
	}
	refuse := func(field, why string) *armError {
		return &armError{400, "FeatureNotImplementedByNimbus", "properties." + field + " is not implemented: " + why +
			" It is refused rather than accepted and ignored."}
	}
	if existing == nil && !storage.GoodShareName(t.Name) {
		return &armError{400, "InvalidResourceName", "The share name " + t.Name + " is not valid: 3 to 63 lower-case " +
			"letters, digits and single hyphens, starting and ending with a letter or digit."}
	}
	if p := str(props["enabledProtocols"]); p != "" && !eq(p, "SMB") {
		return refuse("enabledProtocols", "Nimbus has no NFS server.")
	}
	if p := str(props["rootSquash"]); p != "" && !eq(p, "NoRootSquash") {
		return refuse("rootSquash", "it is a setting of NFS shares, and Nimbus has no NFS server.")
	}
	for _, f := range []string{"provisionedIops", "provisionedBandwidthMibps"} {
		if props[f] != nil {
			return refuse(f, "Nimbus has no provisioned hardware.")
		}
	}
	if b, _ := props["fileSharePaidBursting"].(map[string]any); b["paidBurstingEnabled"] == true {
		return refuse("fileSharePaidBursting", "Nimbus has no provisioned hardware.")
	}
	account := accountFromContainerID(t.ID)
	premium := s.storageAccountSettings(account).Premium
	if raw := str(props["accessTier"]); raw != "" {
		tier, ok := storage.ShareTier(raw, premium)
		if !ok {
			return &armError{400, "InvalidAccessTier", "accessTier " + raw +
				" is not one this share can have: TransactionOptimized, Hot or Cool, and only Premium on a premium account."}
		}
		props["accessTier"] = tier
	} else {
		props["accessTier"] = "TransactionOptimized"
		if premium {
			props["accessTier"] = "Premium"
		}
	}
	if props["shareQuota"] == nil {
		props["shareQuota"] = storage.DefaultShareQuota
	}
	if q := shareSettingsFrom(props).Quota; q < 1 || q > storage.MaxShareQuota {
		return &armError{400, "InvalidShareQuota", "shareQuota must be 1 to 102400 GiB."}
	}
	setDefault(props, "enabledProtocols", "SMB")
	return nil
}

func shareSettingsFrom(props map[string]any) storage.ShareSettings {
	var p struct {
		ShareQuota        float64
		AccessTier        string
		Metadata          map[string]string
		SignedIdentifiers []struct {
			ID           string
			AccessPolicy struct{ StartTime, ExpiryTime, Permission string }
		}
	}
	raw, _ := json.Marshal(props)
	_ = json.Unmarshal(raw, &p)
	set := storage.ShareSettings{Quota: int64(p.ShareQuota), Tier: p.AccessTier, Metadata: map[string]string{}}
	for k, v := range p.Metadata {
		set.Metadata[strings.ToLower(k)] = v
	}
	if _, sent := props["signedIdentifiers"]; sent {
		set.Policies = []storage.AccessPolicy{}
		for _, si := range p.SignedIdentifiers {
			set.Policies = append(set.Policies, storage.AccessPolicy{ID: si.ID, Start: si.AccessPolicy.StartTime,
				Expiry: si.AccessPolicy.ExpiryTime, Permission: si.AccessPolicy.Permission})
		}
	}
	return set
}

// shareProps writes settings the way ARM spells them. Policies and metadata
// nobody set are left out, as a client would plan to remove them.
func shareProps(set storage.ShareSettings, props map[string]any) {
	props["shareQuota"] = set.Quota
	if set.Tier != "" {
		props["accessTier"] = set.Tier
	}
	delete(props, "metadata")
	if len(set.Metadata) > 0 {
		props["metadata"] = set.Metadata
	}
	delete(props, "signedIdentifiers")
	if len(set.Policies) > 0 {
		ids := []any{}
		for _, p := range set.Policies {
			policy := map[string]any{}
			for k, v := range map[string]string{"startTime": p.Start, "expiryTime": p.Expiry, "permission": p.Permission} {
				if v != "" {
					policy[k] = v
				}
			}
			ids = append(ids, map[string]any{"id": p.ID, "accessPolicy": policy})
		}
		props["signedIdentifiers"] = ids
	}
}

// mirrorDataPlaneShare brings ARM's copy of a share in line with the data
// plane, which has just made, changed or deleted it.
func (s *Server) mirrorDataPlaneShare(account, share, action string) {
	accounts := s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeStorageAccount) && eq(r.Name, account)
	})
	if len(accounts) == 0 {
		return
	}
	parent := accounts[0].ID + "/fileServices/default" // what a list asks under
	id := parent + "/shares/" + share
	if action == "delete" {
		_, _ = s.store.Delete(id)
		return
	}
	a := s.storage.Store().Account(account)
	if a == nil {
		return
	}
	set, ok := a.ShareSettings(share)
	if !ok {
		return
	}
	if s.store.Exists(id) {
		_ = s.store.Update(id, func(body map[string]any) error {
			props, _ := body["properties"].(map[string]any)
			if props == nil {
				props = map[string]any{}
				body["properties"] = props
			}
			shareProps(set, props)
			return nil
		})
		return
	}
	props := map[string]any{"enabledProtocols": "SMB", "accessTier": "TransactionOptimized"}
	if s.storageAccountSettings(account).Premium {
		props["accessTier"] = "Premium"
	}
	shareProps(set, props)
	body, _ := json.Marshal(map[string]any{"id": id, "name": share, "type": typeStorageShare, "properties": props})
	s.store.Put(&core.Resource{
		Cloud: "azure", ID: id, Type: typeStorageShare, Name: share,
		ParentID: parent, Backing: "real", Body: body,
	})
}

// adoptShares makes the data plane's share for each one ARM holds without it,
// which is every share a Nimbus from before the File service stored.
func (s *Server) adoptShares() {
	for _, res := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeStorageShare) }) {
		a := s.storage.Store().Account(accountFromContainerID(res.ID))
		if a == nil || a.Share(res.Name) != nil {
			continue
		}
		var body struct{ Properties map[string]any }
		_ = json.Unmarshal(res.Body, &body)
		a.PutShare(res.Name, shareSettingsFrom(body.Properties))
		s.storage.Store().SaveShares(a)
	}
}

// shareRequest answers the requests about shares that are more than a read or a
// write of the stored resource: its size, and its snapshots, which ARM makes,
// reads and deletes on the share's own address. done is false for the rest.
func (s *Server) shareRequest(w http.ResponseWriter, r *http.Request, t target) (note string, done bool) {
	if eq(t.Type, typeStorageShare+"/lease") {
		writeError(w, 400, "FeatureNotImplementedByNimbus",
			"Leasing a share through ARM is not implemented. Use Lease Share on the share itself.")
		return "share action refused", true
	}
	if eq(t.Type, typeStorageShare+"/restore") {
		return s.restoreShare(w, r, t), true
	}
	if eq(t.Type, typeStorageContainer) && t.Kind == "collection" && r.Method == http.MethodGet &&
		eq(r.URL.Query().Get("$include"), "deleted") {
		return s.listDeletedContainers(w, t)
	}
	if !eq(t.Type, typeStorageShare) {
		return "", false
	}
	a := s.storage.Store().Account(accountFromContainerID(t.ID))
	if a == nil {
		return "", false
	}
	q := r.URL.Query()
	expand := strings.ToLower(q.Get("$expand"))
	at := r.Header.Get("x-ms-snapshot")

	if t.Kind == "collection" {
		snapshots, deleted := strings.Contains(expand, "snapshots"), strings.Contains(expand, "deleted")
		if r.Method != http.MethodGet || !snapshots && !deleted {
			return "", false
		}
		out := []any{}
		if deleted {
			for _, d := range s.storage.RemovedShares(a) {
				out = append(out, deletedBody(t.ID+"/"+d.Name, typeStorageShare, d, func(props map[string]any) {
					props["enabledProtocols"] = "SMB"
					shareProps(d.Settings, props)
				}))
			}
		}
		for _, res := range s.store.List(func(r *core.Resource) bool {
			return eq(r.Type, typeStorageShare) && eq(accountFromContainerID(r.ID), a.Name)
		}) {
			if snapshots {
				for _, snap := range a.ShareSnapshots(res.Name) {
					out = append(out, shareSnapshotBody(res.Body, snap))
				}
			}
			out = append(out, shareSnapshotBody(res.Body, storage.ShareSnapshot{}))
		}
		writeJSON(w, 200, map[string]any{"value": out})
		return "", true
	}
	if t.Kind != "resource" {
		return "", false
	}
	res, err := s.store.Get(t.ID)
	if err != nil {
		return "", false
	}
	switch {
	case r.Method == http.MethodGet && expand == "stats":
		body := shareSnapshotBody(res.Body, storage.ShareSnapshot{})
		body["properties"].(map[string]any)["shareUsageBytes"] = a.ShareUsage(t.Name)
		writeJSON(w, 200, body)
		return "", true

	case r.Method == http.MethodPut && expand == "snapshots":
		sent, err := readBody(r)
		if err != nil {
			writeError(w, 400, "InvalidRequestContent", "%v", err)
			return "", true
		}
		props, _ := sent["properties"].(map[string]any)
		snap, why := a.SnapshotShare(t.Name, shareSettingsFrom(props).Metadata)
		if why != "" {
			writeError(w, 409, why, "The share cannot have another snapshot.")
			return "", true
		}
		s.storage.Store().SaveShares(a)
		writeJSON(w, 201, shareSnapshotBody(res.Body, snap))
		return "", true

	case at != "" && (r.Method == http.MethodGet || r.Method == http.MethodDelete):
		for _, snap := range a.ShareSnapshots(t.Name) {
			if !snap.Is(at) {
				continue
			}
			if r.Method == http.MethodGet {
				writeJSON(w, 200, shareSnapshotBody(res.Body, snap))
				return "", true
			}
			if why := a.DeleteShareSnapshot(t.Name, at); why != "" {
				writeError(w, 409, why, "The share snapshot has an active lease.")
				return "", true
			}
			s.storage.Store().SaveShares(a)
			w.WriteHeader(200)
			return "", true
		}
		writeError(w, 404, "ShareSnapshotNotFound", "The specified share snapshot wasn't found.")
		return "", true

	case r.Method == http.MethodDelete:
		// What ARM deletes with the share is asked for with $include, and by
		// default is its snapshots.
		if why := a.ShareDeleteRefusal(t.Name, strings.ToLower(q.Get("$include"))); why != "" {
			writeError(w, 409, why, "The share %s cannot be deleted: it, or a snapshot of it, is leased, or it has snapshots "+
				"and $include is none.", t.Name)
			return "", true
		}
	}
	return "", false
}

// shareSnapshotBody is the share's resource, as it was at a snapshot.
func shareSnapshotBody(raw json.RawMessage, snap storage.ShareSnapshot) map[string]any {
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		body["properties"] = props
	}
	if snap.Time != "" {
		shareProps(snap.ShareSettings, props)
		props["snapshotTime"] = snap.Time
		props["lastModifiedTime"] = snap.Modified.UTC().Format(time.RFC3339)
	}
	return body
}

// shareScope spells a file share's scope one way, in lower case. Microsoft's
// page on assigning share roles scopes them to
// .../fileServices/default/fileshares/{share}, and a share's own ARM id is
// .../fileServices/default/shares/{share}. They are one share.
func shareScope(id string) string {
	return strings.Replace(id, "/fileservices/default/fileshares/", "/fileservices/default/shares/", 1)
}

// isFileShareScope reports a role assignment made at a share by that other
// spelling, which no resource has as its id.
func (s *Server) isFileShareScope(t target) bool {
	parent := strings.ToLower(t.ParentID)
	id := shareScope(parent)
	return eq(t.Type, typeRoleAssignment) && id != parent && s.store.Exists(id)
}
