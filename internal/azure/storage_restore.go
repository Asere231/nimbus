package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// Point-in-time restore on the ARM side: restorePolicy in blobServices/default,
// POST {account}/restoreBlobRanges, and the account's blobRestoreStatus. The
// restore itself is storage/restore.go.

// restorePolicyAllowed judges restorePolicy against the settings beside it.
// Microsoft's overview page (read 2026-12-22): "You must enable all three
// features before you can turn on point-in-time restore", its days "must be
// set to at least one day less than the soft delete and change feed retention
// periods", and it "supports general-purpose v2 storage accounts in the
// standard performance tier only", without a hierarchical namespace. The SDK's
// model says allowPermanentDelete "cannot be used" with it. It is asked on
// every write, so none of them can be turned off under it. The page prints no
// code; these are Nimbus's.
func restorePolicyAllowed(props map[string]any, set storage.AccountSettings) *armError {
	if !settingOn(props["restorePolicy"], "enabled") {
		return nil
	}
	if set.HNS || set.Premium || set.Kind != "" && !eq(set.Kind, "StorageV2") {
		return &armError{409, "FeatureNotSupportedForAccount", "properties.restorePolicy.enabled cannot be true: point-in-time " +
			"restore needs a standard StorageV2 account without a hierarchical namespace."}
	}
	bad := func(format string, args ...any) *armError {
		return &armError{400, "InvalidValuesForRequestParameters", "properties.restorePolicy.enabled " + fmt.Sprintf(format, args...)}
	}
	policy, _ := props["restorePolicy"].(map[string]any)
	soft, _ := props["deleteRetentionPolicy"].(map[string]any)
	feed, _ := props["changeFeed"].(map[string]any)
	switch days := intOr(policy["days"], 0); {
	case !settingOn(props["deleteRetentionPolicy"], "enabled"):
		return bad("needs deleteRetentionPolicy.enabled.")
	case !settingOn(props["isVersioningEnabled"], ""):
		return bad("needs isVersioningEnabled.")
	case !settingOn(props["changeFeed"], "enabled"):
		return bad("needs changeFeed.enabled.")
	case settingOn(soft["allowPermanentDelete"], ""):
		return bad("cannot be used with deleteRetentionPolicy.allowPermanentDelete.")
	case days < 1 || days >= intOr(soft["days"], 0):
		return bad("needs days from 1 to one less than deleteRetentionPolicy.days, which is %v; got %v.", soft["days"], policy["days"])
	case feed["retentionInDays"] != nil && days >= intOr(feed["retentionInDays"], 0):
		return bad("needs days less than changeFeed.retentionInDays, which is %v; got %v.", feed["retentionInDays"], days)
	}
	return nil
}

// stampRestorePolicy fills the two read-only times. A policy that stays on
// keeps the moment it was turned on, before which nothing can be restored.
func stampRestorePolicy(props, existing map[string]any, now time.Time) {
	policy, _ := props["restorePolicy"].(map[string]any)
	if policy == nil {
		return
	}
	delete(policy, "lastEnabledTime")
	delete(policy, "minRestoreTime")
	if !settingOn(policy, "enabled") {
		return
	}
	since := now.UTC().Format(time.RFC3339Nano)
	was, _ := existing["properties"].(map[string]any)
	if old, _ := was["restorePolicy"].(map[string]any); settingOn(old, "enabled") && str(old["lastEnabledTime"]) != "" {
		since = str(old["lastEnabledTime"])
	}
	policy["lastEnabledTime"], policy["minRestoreTime"] = since, since
}

// restoreBlobRanges answers the action, or is false when it is another. The
// restore is finished when it is answered, which the REST reference has a 200
// for; its enumeration calls that Complete, though its example prints
// Succeeded.
func (s *Server) restoreBlobRanges(w http.ResponseWriter, t target, body map[string]any, now time.Time) bool {
	if !eq(t.Action, "restoreBlobRanges") {
		return false
	}
	res, err := s.store.Get(t.ID)
	if err != nil || !eq(res.Type, typeStorageAccount) {
		return false
	}
	raw, _ := json.Marshal(body)
	var req struct {
		TimeToRestore string
		BlobRanges    []storage.RestoreRange
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, 400, "InvalidRequestContent", "%v", err)
		return true
	}
	at, err := time.Parse(time.RFC3339, req.TimeToRestore)
	if err != nil {
		writeError(w, 400, "InvalidValuesForRequestParameters", "timeToRestore must be a UTC time; got %q.", req.TimeToRestore)
		return true
	}
	ranges, err := storage.ParseRestoreRanges(req.BlobRanges)
	if err != nil {
		writeError(w, 400, "InvalidValuesForRequestParameters", "%v.", err)
		return true
	}

	var svc struct {
		Properties struct {
			RestorePolicy struct {
				Enabled         bool
				Days            int
				LastEnabledTime time.Time
			}
		}
	}
	if b, err := s.store.Get(t.ID + "/blobServices/default"); err == nil {
		_ = json.Unmarshal(b.Body, &svc)
	}
	policy := svc.Properties.RestorePolicy
	if !policy.Enabled {
		writeError(w, 409, "RestorePolicyNotEnabled", "The account %s has no point-in-time restore: turn on restorePolicy in its blobServices/default first (Nimbus's wording).", res.Name)
		return true
	}
	oldest := now.AddDate(0, 0, -policy.Days)
	if policy.LastEnabledTime.After(oldest) {
		oldest = policy.LastEnabledTime
	}
	if at.Before(oldest) || !at.Before(now) {
		writeError(w, 400, "InvalidValuesForRequestParameters", "timeToRestore %s is not between %s, the oldest restore point, and now.",
			req.TimeToRestore, oldest.UTC().Format(time.RFC3339Nano))
		return true
	}

	st := &storage.RestoreStatus{Status: "Complete", Parameters: raw, RestoreID: stableGUID(t.ID + now.String())}
	if why := s.storage.RestoreBlobs(res.Name, at, ranges); why != "" {
		st.Status, st.FailureReason = "Failed", "Nothing was restored: "+why+"."
	}
	s.storage.SetRestoreStatus(res.Name, st)
	writeJSON(w, 200, st)
	return true
}

// withRestoreStatus is a storage account read with $expand=blobRestoreStatus.
func (s *Server) withRestoreStatus(r *http.Request, body map[string]any, account string) bool {
	st := s.storage.LastRestore(account)
	props, _ := body["properties"].(map[string]any)
	if st == nil || props == nil || !strings.Contains(strings.ToLower(r.URL.Query().Get("$expand")), "blobrestorestatus") {
		return false
	}
	props["blobRestoreStatus"] = st
	return true
}
