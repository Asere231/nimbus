package azure

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	id := acct + "/fileServices/default/shares/sh1"
	for field, v := range map[string]any{"enabledProtocols": "NFS", "rootSquash": "RootSquash", "provisionedIops": 3000,
		"provisionedBandwidthMibps": 100, "fileSharePaidBursting": map[string]any{"paidBurstingEnabled": true},
		"shareQuota": 102401, "accessTier": "Premium"} {
		code, out := do(t, srv, "PUT", id, map[string]any{"properties": map[string]any{field: v}})
		e, _ := out["error"].(map[string]any)
		if code != 400 || !strings.Contains(str(e["message"]), field) {
			t.Errorf("%s = %d %v", field, code, out)
		}
	}
	if s.storage.Store().Account("stshares").Share("sh1") != nil {
		t.Error("a refused share was made")
	}
	for _, name := range []string{"ab", "Upper", "a--b"} {
		if code, _ := do(t, srv, "PUT", acct+"/fileServices/default/shares/"+name, map[string]any{"properties": map[string]any{}}); code != 400 {
			t.Errorf("a share called %s = %d", name, code)
		}
	}
	// What a client sends that changes nothing.
	if code, out := do(t, srv, "PUT", id, map[string]any{"properties": map[string]any{"rootSquash": "NoRootSquash",
		"fileSharePaidBursting": map[string]any{"paidBurstingEnabled": false}}}); code != 201 {
		t.Errorf("defaults = %d %v", code, out)
	}
	for _, action := range []string{"lease"} {
		if code, _ := do(t, srv, "POST", id+"/"+action, map[string]any{}); code != 400 {
			t.Errorf("%s = %d", action, code)
		}
	}
}

func TestShareSnapshotsAndUsageThroughARM(t *testing.T) {
	srv, s, acct := shareLab(t)
	shares := acct + "/fileServices/default/shares"
	do(t, srv, "PUT", shares+"/sh1", map[string]any{"properties": map[string]any{"shareQuota": 7}})
	code, out := armShare(t, srv, "PUT", shares+"/sh1", "&$expand=snapshots")
	props, _ := out["properties"].(map[string]any)
	at := str(props["snapshotTime"])
	if code != 201 || at == "" {
		t.Fatalf("snapshot = %d %v", code, out)
	}
	do(t, srv, "PATCH", shares+"/sh1", map[string]any{"properties": map[string]any{"shareQuota": 9}})
	code, out = armShare(t, srv, "GET", shares+"/sh1", "", "x-ms-snapshot", at)
	if props, _ = out["properties"].(map[string]any); code != 200 || props["shareQuota"] != 7.0 || props["snapshotTime"] != at {
		t.Errorf("read = %d %v", code, out)
	}
	if _, out = armShare(t, srv, "GET", shares, "&$expand=snapshots"); len(out["value"].([]any)) != 2 {
		t.Errorf("list with snapshots = %v", out)
	}
	if _, out = armShare(t, srv, "GET", shares, ""); len(out["value"].([]any)) != 1 {
		t.Errorf("list = %v", out)
	}
	_, out = armShare(t, srv, "GET", shares+"/sh1", "&$expand=stats")
	if props, _ = out["properties"].(map[string]any); props["shareUsageBytes"] != 0.0 {
		t.Errorf("stats = %v", out)
	}
	if code, _ = armShare(t, srv, "DELETE", shares+"/sh1", "&$include=none"); code != 409 {
		t.Errorf("delete of a share with a snapshot, $include=none = %d", code)
	}
	if code, _ = armShare(t, srv, "DELETE", shares+"/sh1", "", "x-ms-snapshot", at); code != 200 || len(s.storage.Store().Account("stshares").ShareSnapshots("sh1")) != 0 {
		t.Errorf("delete snapshot = %d", code)
	}
	if code, _ = armShare(t, srv, "GET", shares+"/sh1", "", "x-ms-snapshot", at); code != 404 {
		t.Errorf("read of it afterwards = %d", code)
	}
	if code, _ = armShare(t, srv, "GET", shares+"/sh1", ""); code != 200 {
		t.Errorf("the share after its snapshot went = %d", code)
	}
}

// Every way a share's data goes when ARM deletes what is above it.
func TestDeletingTheAccountDeletesItsShares(t *testing.T) {
	srv, s, acct := shareLab(t)
	do(t, srv, "PUT", acct+"/fileServices/default/shares/sh1", map[string]any{"properties": map[string]any{}})
	do(t, srv, "DELETE", acct, nil)
	if s.storage.Store().Account("stshares") != nil {
		t.Error("the account is still on the data plane")
	}
	if s.store.Exists(acct + "/fileServices/default/shares/sh1") {
		t.Error("the share is still in ARM")
	}
}

// A share stored by a Nimbus without the File service is only in ARM.
func TestAnOlderShareGetsItsDataPlane(t *testing.T) {
	srv, s, acct := shareLab(t)
	do(t, srv, "PUT", acct+"/fileServices/default/shares/old", map[string]any{"properties": map[string]any{"shareQuota": 6}})
	a := s.storage.Store().Account("stshares")
	s.storage.RemoveShare(a, "old")
	s.adoptShares()
	if set, ok := a.ShareSettings("old"); !ok || set.Quota != 6 {
		t.Errorf("= %v %+v", ok, set)
	}
}

const (
	roleFileReader  = "b8eda974-7b85-4f76-af95-65846b26df6d" // Storage File Data Privileged Reader
	roleFileContrib = "69566ab7-960f-475b-8e7c-b3118f30c6bd" // Storage File Data Privileged Contributor
	roleSMBReader   = "aba4ae5f-2193-4029-9191-0cb91df5e314" // Storage File Data SMB Share Reader
	roleFileSigner  = "765a04e0-5de8-4bb2-9bf6-b2a30bc03e91" // Storage File Delegator
)

func TestRolesDecideWhatATokenDoesToAShare(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, blobHost := makeAccount(t, srv, "stfroles")
	host := strings.Replace(blobHost, ".blob.", ".file.", 1)
	for _, sh := range []string{"one", "two"} {
		if code, body := do(t, srv, "PUT", id+"/fileServices/default/shares/"+sh, map[string]any{"properties": map[string]any{}}); code != 201 {
			t.Fatalf("share: %d %v", code, body)
		}
	}
	const r1, r2, w, smb, owner, signer = "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000002",
		"30000000-0000-0000-0000-000000000003", "40000000-0000-0000-0000-000000000004", "50000000-0000-0000-0000-000000000005",
		"60000000-0000-0000-0000-000000000006"
	assign(t, srv, id+"/fileServices/default/shares/one", roleFileReader, r1)
	assign(t, srv, id+"/fileServices/default/fileshares/One", roleFileReader, r2) // the spelling Microsoft's page uses
	assign(t, srv, id, roleFileContrib, w)
	assign(t, srv, id, roleSMBReader, smb)
	assign(t, srv, id, roleOwner, owner)
	assign(t, srv, id, roleFileSigner, signer)
	if code, _ := asPrincipal(t, srv, DefaultObjectID, "PUT", id+"/fileServices/default/fileshares/none/providers/Microsoft.Authorization/roleAssignments/x",
		map[string]any{"properties": map[string]any{"principalId": r1, "roleDefinitionId": roleFileReader}}); code != 404 {
		t.Errorf("an assignment at a share that does not exist = %d", code)
	}
	for _, c := range []struct {
		what, oid, method, path, refused string
	}{
		{"a contributor makes a file", w, "PUT", "/one/f", ""},
		{"a reader reads it", r1, "GET", "/one/f", ""},
		{"a reader by the other spelling", r2, "GET", "/one/f", ""},
		{"and no other share", r2, "GET", "/two/f", "files/read"},
		{"a reader reads no other share", r1, "GET", "/two?restype=directory&comp=list", "files/read"},
		{"a reader does not write", r1, "PUT", "/one/g", "files/write"},
		{"an SMB role has no backup semantics", smb, "GET", "/one/f", "readFileBackupSemantics/action"},
		{"the account's Owner reads no file", owner, "GET", "/one/f", "files/read"},
		{"the account's Owner lists shares", owner, "GET", "/?comp=list", ""},
		{"a file role lists no shares", w, "GET", "/?comp=list", "shares/read"},
		{"a reader gets no key", r1, "POST", "/?restype=service&comp=userdelegationkey", "fileServices/generateUserDelegationKey/action"},
		{"a delegator reads no file", signer, "GET", "/one/f", "files/read"},
		{"a contributor deletes", w, "DELETE", "/one/f", ""},
	} {
		code, raw, _ := storageCall(t, srv, host, c.method, c.path, map[string]string{"Authorization": storageToken(c.oid, nil),
			"x-ms-file-request-intent": "backup", "x-ms-type": "file", "x-ms-content-length": "0"}, "")
		if c.refused == "" && code >= 300 {
			t.Errorf("%s: refused %d %s", c.what, code, raw)
		}
		if c.refused != "" && (code != 403 || !strings.Contains(raw, "AuthorizationPermissionMismatch") || !strings.Contains(raw, c.refused)) {
			t.Errorf("%s: %d %s, want 403 naming %s", c.what, code, raw, c.refused)
		}
	}
	code, raw, _ := storageCall(t, srv, host, "POST", "/?restype=service&comp=userdelegationkey",
		map[string]string{"Authorization": storageToken(signer, nil)},
		"<KeyInfo><Expiry>"+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+"</Expiry></KeyInfo>")
	if code != 200 || !strings.Contains(raw, "<SignedService>f</SignedService>") {
		t.Errorf("a delegator's key: %d %s", code, raw)
	}
}

// A container made on the data plane was readable through ARM and in no list
// (`az storage container-rm list`), because it was stored under the account.
func TestADataPlaneContainerIsInArmsList(t *testing.T) {
	srv, s, acct := shareLab(t)
	list := func() (names []string) {
		_, body := do(t, srv, "GET", acct+"/blobServices/default/containers", nil)
		for _, v := range toList(body["value"]) {
			names = append(names, str(v.(map[string]any)["name"]))
		}
		return names
	}
	do(t, srv, "PUT", acct+"/blobServices/default/containers/arm1", map[string]any{"properties": map[string]any{}})
	s.mirrorDataPlaneContainer("stshares", "dp1", "create")
	if got := list(); len(got) != 2 {
		t.Errorf("listed %v, want arm1 and dp1", got)
	}
	// One an older Nimbus stored under the account.
	res, err := s.store.Get(acct + "/blobServices/default/containers/dp1")
	if err != nil {
		t.Fatal(err)
	}
	res.ParentID = acct
	s.store.Put(res)
	if got := list(); len(got) != 1 {
		t.Fatalf("the old way listed %v", got)
	}
	s.adoptContainers()
	if got := list(); len(got) != 2 {
		t.Errorf("after a start: %v", got)
	}
	s.mirrorDataPlaneContainer("stshares", "dp1", "delete")
	if got := list(); len(got) != 1 {
		t.Errorf("after its delete: %v", got)
	}
}
