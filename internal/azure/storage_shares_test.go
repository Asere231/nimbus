package azure

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// shareLab is a server with one storage account, and the ids of both.
func shareLab(t *testing.T) (srv *httptest.Server, s *Server, acct string) {
	t.Helper()
	srv, _ = newTestServer(t)
	rg := sub + "/resourceGroups/rg-share"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	acct = rg + "/providers/Microsoft.Storage/storageAccounts/stshares"
	do(t, srv, "PUT", acct, map[string]any{"location": "eastus", "kind": "StorageV2",
		"sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{}})
	return srv, serverOf(t, srv), acct
}

// armShare sends a request with a query string and headers of its own, as az
// does for a share's snapshots.
func armShare(t *testing.T, srv *httptest.Server, method, path, query string, kv ...string) (int, map[string]any) {
	t.Helper()
	body := ""
	if method == "PUT" {
		body = `{"properties":{}}`
	}
	req, _ := http.NewRequest(method, srv.URL+path+"?api-version=2025-01-01"+query, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestAShareIsOneShareThroughARMAndTheDataPlane(t *testing.T) {
	srv, s, acct := shareLab(t)
	shares := acct + "/fileServices/default/shares"
	code, out := do(t, srv, "PUT", shares+"/one", map[string]any{"properties": map[string]any{
		"shareQuota": 7, "accessTier": "hot", "enabledProtocols": "SMB", "metadata": map[string]any{"Team": "a"},
		"signedIdentifiers": []any{map[string]any{"id": "p", "accessPolicy": map[string]any{"permission": "r"}}}}})
	if props := out["properties"].(map[string]any); code != 201 || props["accessTier"] != "Hot" {
		t.Fatalf("create = %d %v", code, out)
	}
	a := s.storage.Store().Account("stshares")
	set, ok := a.ShareSettings("one")
	if !ok || set.Quota != 7 || set.Tier != "Hot" || set.Metadata["team"] != "a" || len(set.Policies) != 1 || set.Policies[0].Permission != "r" {
		t.Errorf("on the data plane = %v %+v", ok, set)
	}
	// What ARM answers for what a client leaves out.
	_, out = do(t, srv, "PUT", shares+"/two", map[string]any{"properties": map[string]any{}})
	props := out["properties"].(map[string]any)
	if props["shareQuota"] != 5120.0 || props["accessTier"] != "TransactionOptimized" || props["enabledProtocols"] != "SMB" {
		t.Errorf("defaults = %v", props)
	}
	if props["metadata"] != nil || props["signedIdentifiers"] != nil {
		t.Errorf("what nobody sent came back: %v", props)
	}
	do(t, srv, "PATCH", shares+"/one", map[string]any{"properties": map[string]any{"shareQuota": 9}})
	if set, _ = a.ShareSettings("one"); set.Quota != 9 || set.Tier != "Hot" || set.Metadata["team"] != "a" {
		t.Errorf("after a PATCH = %+v", set)
	}

	// The other way round.
	a.PutShare("three", storage.ShareSettings{Quota: 3, Metadata: map[string]string{}})
	s.mirrorDataPlaneShare("stshares", "three", "create")
	a.PutShare("three", storage.ShareSettings{Quota: 4, Tier: "Cool", Metadata: map[string]string{"k": "v"}})
	s.mirrorDataPlaneShare("stshares", "three", "update")
	code, out = do(t, srv, "GET", shares+"/three", nil)
	if props = out["properties"].(map[string]any); code != 200 || props["shareQuota"] != 4.0 || props["accessTier"] != "Cool" ||
		props["metadata"].(map[string]any)["k"] != "v" {
		t.Errorf("in ARM = %d %v", code, out)
	}
	if _, out = do(t, srv, "GET", shares, nil); len(out["value"].([]any)) != 3 {
		t.Errorf("list = %v", out)
	}
	s.mirrorDataPlaneShare("stshares", "three", "delete")
	if code, _ = do(t, srv, "GET", shares+"/three", nil); code != 404 {
		t.Errorf("deleted on the data plane, in ARM = %d", code)
	}
	if code, _ = do(t, srv, "DELETE", shares+"/one", nil); code != 200 || a.Share("one") != nil {
		t.Errorf("delete = %d, left %v", code, a.Share("one"))
	}
}

func TestWhatNimbusCannotDoWithAShareIsRefusedByName(t *testing.T) {
	srv, s, acct := shareLab(t)
	id := acct + "/fileServices/default/shares/s1"
	for field, v := range map[string]any{"enabledProtocols": "NFS", "rootSquash": "RootSquash", "provisionedIops": 3000,
		"provisionedBandwidthMibps": 100, "fileSharePaidBursting": map[string]any{"paidBurstingEnabled": true},
		"shareQuota": 102401, "accessTier": "Premium"} {
		code, out := do(t, srv, "PUT", id, map[string]any{"properties": map[string]any{field: v}})
		e, _ := out["error"].(map[string]any)
		if code != 400 || !strings.Contains(str(e["message"]), field) {
			t.Errorf("%s = %d %v", field, code, out)
		}
	}
	if s.storage.Store().Account("stshares").Share("s1") != nil {
		t.Error("a refused share was made")
	}
	// What a client sends that changes nothing.
	if code, out := do(t, srv, "PUT", id, map[string]any{"properties": map[string]any{"rootSquash": "NoRootSquash",
		"fileSharePaidBursting": map[string]any{"paidBurstingEnabled": false}}}); code != 201 {
		t.Errorf("defaults = %d %v", code, out)
	}
	for _, action := range []string{"lease", "restore"} {
		if code, _ := do(t, srv, "POST", id+"/"+action, map[string]any{}); code != 400 {
			t.Errorf("%s = %d", action, code)
		}
	}
}

func TestShareSnapshotsAndUsageThroughARM(t *testing.T) {
	srv, s, acct := shareLab(t)
	shares := acct + "/fileServices/default/shares"
	do(t, srv, "PUT", shares+"/s1", map[string]any{"properties": map[string]any{"shareQuota": 7}})
	code, out := armShare(t, srv, "PUT", shares+"/s1", "&$expand=snapshots")
	props, _ := out["properties"].(map[string]any)
	at := str(props["snapshotTime"])
	if code != 201 || at == "" {
		t.Fatalf("snapshot = %d %v", code, out)
	}
	do(t, srv, "PATCH", shares+"/s1", map[string]any{"properties": map[string]any{"shareQuota": 9}})
	code, out = armShare(t, srv, "GET", shares+"/s1", "", "x-ms-snapshot", at)
	if props, _ = out["properties"].(map[string]any); code != 200 || props["shareQuota"] != 7.0 || props["snapshotTime"] != at {
		t.Errorf("read = %d %v", code, out)
	}
	if _, out = armShare(t, srv, "GET", shares, "&$expand=snapshots"); len(out["value"].([]any)) != 2 {
		t.Errorf("list with snapshots = %v", out)
	}
	if _, out = armShare(t, srv, "GET", shares, ""); len(out["value"].([]any)) != 1 {
		t.Errorf("list = %v", out)
	}
	_, out = armShare(t, srv, "GET", shares+"/s1", "&$expand=stats")
	if props, _ = out["properties"].(map[string]any); props["shareUsageBytes"] != 0.0 {
		t.Errorf("stats = %v", out)
	}
	if code, _ = armShare(t, srv, "DELETE", shares+"/s1", "&$include=none"); code != 409 {
		t.Errorf("delete of a share with a snapshot, $include=none = %d", code)
	}
	if code, _ = armShare(t, srv, "DELETE", shares+"/s1", "", "x-ms-snapshot", at); code != 200 || len(s.storage.Store().Account("stshares").ShareSnapshots("s1")) != 0 {
		t.Errorf("delete snapshot = %d", code)
	}
	if code, _ = armShare(t, srv, "GET", shares+"/s1", "", "x-ms-snapshot", at); code != 404 {
		t.Errorf("read of it afterwards = %d", code)
	}
	if code, _ = armShare(t, srv, "GET", shares+"/s1", ""); code != 200 {
		t.Errorf("the share after its snapshot went = %d", code)
	}
}

// Every way a share's data goes when ARM deletes what is above it.
func TestDeletingTheAccountDeletesItsShares(t *testing.T) {
	srv, s, acct := shareLab(t)
	do(t, srv, "PUT", acct+"/fileServices/default/shares/s1", map[string]any{"properties": map[string]any{}})
	do(t, srv, "DELETE", acct, nil)
	if s.storage.Store().Account("stshares") != nil {
		t.Error("the account is still on the data plane")
	}
	if s.store.Exists(acct + "/fileServices/default/shares/s1") {
		t.Error("the share is still in ARM")
	}
}

// A share stored by a Nimbus without the File service is only in ARM.
func TestAnOlderShareGetsItsDataPlane(t *testing.T) {
	srv, s, acct := shareLab(t)
	do(t, srv, "PUT", acct+"/fileServices/default/shares/old", map[string]any{"properties": map[string]any{"shareQuota": 6}})
	a := s.storage.Store().Account("stshares")
	a.DeleteShare("old")
	s.adoptShares()
	if set, ok := a.ShareSettings("old"); !ok || set.Quota != 6 {
		t.Errorf("= %v %+v", ok, set)
	}
}
