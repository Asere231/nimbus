package azure

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

func TestBlobSoftDeleteIsOneSettingOnBothSides(t *testing.T) {
	srv, s, acct := shareLab(t)
	id := acct + "/blobServices/default"
	set := func(policy map[string]any) (int, map[string]any) {
		return do(t, srv, http.MethodPut, id, map[string]any{"properties": map[string]any{"deleteRetentionPolicy": policy}})
	}
	if code, out := set(map[string]any{"enabled": true, "days": 7, "allowPermanentDelete": true}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if got := s.storageAccountSettings("stshares"); got.BlobRetention != 7 || !got.PermanentDelete {
		t.Errorf("the data plane is told %+v", got)
	}
	const props = "/?restype=service&comp=properties"
	if _, body := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "GET", props, "", nil); !strings.Contains(body, "<Days>7</Days><AllowPermanentDelete>true") {
		t.Errorf("the data plane reads %s", body)
	}
	off := `<StorageServiceProperties><DeleteRetentionPolicy><Enabled>true</Enabled><Days>3</Days></DeleteRetentionPolicy></StorageServiceProperties>`
	if res, body := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", props, off, nil); res.StatusCode != 202 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	_, out := do(t, srv, "GET", id, nil)
	if p := out["properties"].(map[string]any)["deleteRetentionPolicy"].(map[string]any); p["days"] != 3.0 || p["enabled"] != true {
		t.Errorf("ARM reads %v", p)
	}
	for _, days := range []any{0, 366, nil} {
		if code, _ := set(map[string]any{"enabled": true, "days": days}); code != 400 {
			t.Errorf("%v days: %d", days, code)
		}
	}
	// Through the real route: delete, then have it back.
	signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c?restype=container", "", nil)
	signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c/b", "bytes", map[string]string{"x-ms-blob-type": "BlockBlob"})
	signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "DELETE", "/c/b", "", nil)
	if res, _ := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c/b?comp=undelete", "", nil); res.StatusCode != 200 {
		t.Errorf("undelete: %d", res.StatusCode)
	}
	if _, body := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "GET", "/c/b", "", nil); body != "bytes" {
		t.Errorf("came back as %q", body)
	}
}

// Refused until 2026-12-20; built that day (storage/hnssoftdelete_test.go).
func TestBlobSoftDeleteIsTakenOnAHierarchicalNamespace(t *testing.T) {
	srv, s, acct := shareLab(t)
	_, body := do(t, srv, "GET", acct, nil)
	body["properties"].(map[string]any)["isHnsEnabled"] = true
	do(t, srv, "PUT", acct, body)
	if code, out := do(t, srv, "PATCH", acct+"/blobServices/default", map[string]any{"properties": map[string]any{
		"deleteRetentionPolicy": map[string]any{"enabled": true, "days": 7}}}); code != 200 {
		t.Errorf("ARM: %d %v", code, out)
	}
	if got := s.storageAccountSettings("stshares"); got.BlobRetention != 7 || !got.HNS {
		t.Errorf("the data plane is told %+v", got)
	}
	if why := s.setBlobRetention("stshares", 3, false); why != "" {
		t.Errorf("the data plane's own setting: %q", why)
	}
}

// setRetention turns the account's retention settings on through ARM.
func setRetention(t *testing.T, srv *httptest.Server, acct, service, policy string, on bool, days any) (int, map[string]any) {
	t.Helper()
	return do(t, srv, http.MethodPatch, acct+"/"+service+"/default", map[string]any{"properties": map[string]any{
		policy: map[string]any{"enabled": on, "days": days}}})
}

func TestADeletedShareIsRestoredThroughARM(t *testing.T) {
	srv, s, acct := shareLab(t)
	if got := s.storageAccountSettings("stshares"); got.ShareRetention != 7 || got.ContainerRetention != 0 {
		t.Errorf("a new account keeps %+v", got)
	}
	if code, _ := setRetention(t, srv, acct, "fileServices", "shareDeleteRetentionPolicy", true, 400); code != 400 {
		t.Errorf("400 days: %d", code)
	}
	if code, out := setRetention(t, srv, acct, "fileServices", "shareDeleteRetentionPolicy", true, 9); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	shares := acct + "/fileServices/default/shares"
	do(t, srv, "PUT", shares+"/one", map[string]any{"properties": map[string]any{"shareQuota": 7, "metadata": map[string]any{"k": "v"}}})
	if code, _ := do(t, srv, "DELETE", shares+"/one", nil); code != 200 {
		t.Fatal(code)
	}
	_, out := armShare(t, srv, "GET", shares, "&$expand=deleted")
	all := toList(out["value"])
	if len(all) != 1 {
		t.Fatalf("$expand=deleted lists %v", out)
	}
	props := all[0].(map[string]any)["properties"].(map[string]any)
	if props["deleted"] != true || props["remainingRetentionDays"] != 9.0 || props["shareQuota"] != 7.0 || str(props["version"]) == "" {
		t.Errorf("the deleted share: %v", props)
	}
	restore := func(version string) int {
		code, _ := do(t, srv, "POST", shares+"/one/restore", map[string]any{"deletedShareName": "one", "deletedShareVersion": version})
		return code
	}
	if code := restore("0"); code != 404 {
		t.Errorf("no such version: %d", code)
	}
	if code := restore(str(props["version"])); code != 200 {
		t.Fatalf("restore: %d", code)
	}
	code, one := do(t, srv, "GET", shares+"/one", nil)
	if p, _ := one["properties"].(map[string]any); code != 200 || p["shareQuota"] != 7.0 {
		t.Errorf("after it: %d %v", code, one)
	}
	if got := armNames(t, srv, shares); got != "one " {
		t.Errorf("ARM lists %q", got)
	}
}

func TestADeletedContainerIsListedAndRestoredOnBothSides(t *testing.T) {
	srv, s, acct := shareLab(t)
	if code, _ := setRetention(t, srv, acct, "blobServices", "containerDeleteRetentionPolicy", true, 0); code != 400 {
		t.Errorf("0 days: %d", code)
	}
	if code, out := setRetention(t, srv, acct, "blobServices", "containerDeleteRetentionPolicy", true, 5); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	list := acct + "/blobServices/default/containers"
	do(t, srv, "PUT", list+"/one", map[string]any{"properties": map[string]any{}})
	signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/one/b", "bytes", map[string]string{"x-ms-blob-type": "BlockBlob"})
	if code, _ := do(t, srv, "DELETE", list+"/one", nil); code != 200 {
		t.Fatal(code)
	}
	if got := armNames(t, srv, list); got != "" {
		t.Errorf("ARM lists %q", got)
	}
	_, out := armShare(t, srv, "GET", list, "&$include=deleted")
	all := toList(out["value"])
	if len(all) != 1 {
		t.Fatalf("$include=deleted lists %v", out)
	}
	props := all[0].(map[string]any)["properties"].(map[string]any)
	res, body := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/one?restype=container&comp=undelete", "",
		map[string]string{"x-ms-deleted-container-name": "one", "x-ms-deleted-container-version": str(props["version"])})
	if res.StatusCode != 201 {
		t.Fatalf("restore: %d %s", res.StatusCode, body)
	}
	if got := armNames(t, srv, list); got != "one " {
		t.Errorf("after the restore ARM lists %q", got)
	}
	if _, body := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "GET", "/one/b", "", nil); body != "bytes" {
		t.Errorf("came back with %q", body)
	}
}

func TestVersioningIsTurnedOnThroughARM(t *testing.T) {
	srv, s, acct := shareLab(t)
	id := acct + "/blobServices/default"
	on := map[string]any{"properties": map[string]any{"isVersioningEnabled": true}}
	if code, out := do(t, srv, "PATCH", id, on); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c?restype=container", "", nil)
	for _, body := range []string{"one", "two"} {
		if res, _ := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c/b", body, map[string]string{"x-ms-blob-type": "BlockBlob"}); res.Header.Get("x-ms-version-id") == "" {
			t.Error("the write made no version")
		}
	}
	_, acctBody := do(t, srv, "GET", acct, nil)
	acctBody["properties"].(map[string]any)["isHnsEnabled"] = true
	do(t, srv, "PUT", acct, acctBody)
	if code, _ := do(t, srv, "PATCH", id, on); code != 409 {
		t.Errorf("on a hierarchical namespace: %d", code)
	}
}

func TestLastAccessTrackingIsTurnedOnThroughARM(t *testing.T) {
	srv, s, acct := shareLab(t)
	id := acct + "/blobServices/default"
	code, out := do(t, srv, "PATCH", id, map[string]any{"properties": map[string]any{"lastAccessTimeTrackingPolicy": map[string]any{"enable": true}}})
	p, _ := out["properties"].(map[string]any)["lastAccessTimeTrackingPolicy"].(map[string]any)
	if code != 200 || p["name"] != "AccessTimeTracking" || fmt.Sprint(p["trackingGranularityInDays"], p["blobType"]) != "1 [blockBlob]" {
		t.Fatalf("%d %v", code, out)
	}
	if !s.storageAccountSettings("stshares").LastAccess {
		t.Error("the data plane is not told")
	}
}

// azurerm 4.81.0 sends each SMB setting it was not given as "". Echoed back,
// every plan after a share_properties block wanted to remove an smb block.
func TestEmptySMBSettingsAreNotEchoed(t *testing.T) {
	srv, _, acct := shareLab(t)
	_, out := do(t, srv, "PUT", acct+"/fileServices/default", map[string]any{"properties": map[string]any{
		"protocolSettings": map[string]any{"smb": map[string]any{"versions": "", "channelEncryption": "", "authenticationMethods": "NTLMv2;"}}}})
	if got := fmt.Sprint(out["properties"].(map[string]any)["protocolSettings"]); got != "map[smb:map[authenticationMethods:NTLMv2;]]" {
		t.Errorf("%s", got)
	}
}
