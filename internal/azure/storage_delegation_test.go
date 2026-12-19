package azure

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// A user delegation SAS through the whole stack, with real role
// assignments deciding. Minting a key needs generateUserDelegationKey at the
// account (a control-plane Action), and the SAS can then do only what BOTH
// its sp and its principal's DataActions allow. Under --enforce-iam, as
// every identity check here is.

const (
	roleBlobDelegator = "db58b8e5-c6ad-4a2a-8342-4190687cbf4a"
	roleBlobReader    = "2a2b9908-6ea1-4ae2-8e65-a410df84e7d1"
)

// makeAccount creates a storage account through ARM, with a container and
// a blob in it, and returns its ARM id and blob host.
func makeAccount(t *testing.T, srv *httptest.Server, name string) (id, host string) {
	t.Helper()
	az := serverOf(t, srv)
	rg := rgPath("rg-ud")
	do(t, srv, http.MethodPut, rg, map[string]any{"location": "eastus"})
	id = rg + "/providers/Microsoft.Storage/storageAccounts/" + name
	if code, body := do(t, srv, http.MethodPut, id, map[string]any{"location": "eastus", "kind": "StorageV2",
		"sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{}}); code >= 300 {
		t.Fatalf("creating the account: %d %v", code, body)
	}
	a := az.storage.Store().Account(name)
	if a == nil {
		t.Fatal("the account has no data plane")
	}
	// Through ARM, as azurerm does, so the container is an ARM resource a
	// role assignment can be scoped to as well as a data-plane container.
	if code, body := do(t, srv, http.MethodPut, id+"/blobServices/default/containers/docs",
		map[string]any{"properties": map[string]any{}}); code >= 300 {
		t.Fatalf("creating the container: %d %v", code, body)
	}
	a.Container("docs").PutBlob(&storage.Blob{Name: "hello.txt", Content: []byte("HELLO")})
	return id, name + ".blob." + az.storageSuffix()
}

func blobReq(t *testing.T, srv *httptest.Server, host, method, pathAndQuery, auth, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+pathAndQuery, strings.NewReader(body))
	req.Host = host
	req.Header.Set("x-ms-version", "2026-04-06")
	if method == http.MethodPut {
		req.Header.Set("x-ms-blob-type", "BlockBlob")
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

type mintedKey struct {
	OID     string `xml:"SignedOid"`
	TID     string `xml:"SignedTid"`
	Start   string `xml:"SignedStart"`
	Expiry  string `xml:"SignedExpiry"`
	Service string `xml:"SignedService"`
	Version string `xml:"SignedVersion"`
	Value   string `xml:"Value"`
}

func mintAs(t *testing.T, srv *httptest.Server, host, oid string) (int, string, mintedKey) {
	t.Helper()
	body := "<KeyInfo><Expiry>" + time.Now().UTC().Add(2*time.Hour).Format(time.RFC3339) + "</Expiry></KeyInfo>"
	code, raw := blobReq(t, srv, host, http.MethodPost, "/?restype=service&comp=userdelegationkey",
		"Bearer "+fakeJWT(map[string]any{"oid": oid, "tid": DefaultTenantID, "aud": storageAudience}), body)
	var k mintedKey
	_ = xml.Unmarshal([]byte(raw), &k)
	return code, raw, k
}

// udToken signs a container-scoped user delegation SAS in the 28-field
// layout the storage package pins against real clients.
func udToken(t *testing.T, k mintedKey, account, perms string) string {
	t.Helper()
	se := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	sts := strings.Join([]string{perms, "", se, "/blob/" + account + "/docs",
		k.OID, k.TID, k.Start, k.Expiry, k.Service, k.Version,
		"", "", "", "", "", "", "", "2026-04-06", "c", "", "", "", "", "", "", "", "", ""}, "\n")
	sig, err := storage.Sign(k.Value, sts)
	if err != nil {
		t.Fatal(err)
	}
	return url.Values{"sv": {"2026-04-06"}, "sp": {perms}, "se": {se}, "sr": {"c"},
		"skoid": {k.OID}, "sktid": {k.TID}, "skt": {k.Start}, "ske": {k.Expiry},
		"sks": {k.Service}, "skv": {k.Version}, "sig": {sig}}.Encode()
}

func TestMintingAUserDelegationKeyNeedsTheActionUnderEnforcement(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host := makeAccount(t, srv, "studdeleg")

	code, raw, _ := mintAs(t, srv, host, appPrincipal)
	if code != 403 || !strings.Contains(raw, "generateUserDelegationKey") || !strings.Contains(raw, appPrincipal) {
		t.Fatalf("a principal with no role minted a key: %d %s", code, raw)
	}

	assign(t, srv, id, roleBlobDelegator, appPrincipal)
	if code, raw, k := mintAs(t, srv, host, appPrincipal); code != 200 || k.OID != appPrincipal {
		t.Fatalf("Storage Blob Delegator could not mint a key: %d %s", code, raw)
	}
}

// The intersection, both ways round. Storage Blob Delegator can MINT and
// read nothing; Reader at the container can read and not write, whatever
// the token's sp says.
func TestAUserDelegationSASIsTheIntersectionOfSpAndRBAC(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host := makeAccount(t, srv, "studinter")
	assign(t, srv, id, roleBlobDelegator, appPrincipal)
	_, _, k := mintAs(t, srv, host, appPrincipal)
	q := udToken(t, k, "studinter", "rw")

	code, raw := blobReq(t, srv, host, http.MethodGet, "/docs/hello.txt?"+q, "", "")
	if code != 403 || !strings.Contains(raw, "blobs/read") {
		t.Fatalf("a Delegator-only principal read a blob through its SAS: %d %s", code, raw)
	}

	assign(t, srv, id+"/blobServices/default/containers/docs", roleBlobReader, appPrincipal)
	if code, raw := blobReq(t, srv, host, http.MethodGet, "/docs/hello.txt?"+q, "", ""); code != 200 || raw != "HELLO" {
		t.Fatalf("Reader at the container could not read: %d %s", code, raw)
	}
	code, raw = blobReq(t, srv, host, http.MethodPut, "/docs/new.txt?"+q, "", "x")
	if code != 403 || !strings.Contains(raw, "blobs/write") {
		t.Errorf("sp=rw wrote for a principal that may only read: %d %s", code, raw)
	}
}

// Without --enforce-iam no role decides, as everywhere else in Nimbus: the
// key and its SAS still work, and sp still decides.
func TestWithoutEnforcementOnlyTheTokenDecides(t *testing.T) {
	srv, _ := newTestServer(t)
	_, host := makeAccount(t, srv, "studopen")
	code, raw, k := mintAs(t, srv, host, appPrincipal)
	if code != 200 {
		t.Fatalf("minting without enforcement: %d %s", code, raw)
	}
	q := udToken(t, k, "studopen", "r")
	if code, raw := blobReq(t, srv, host, http.MethodGet, "/docs/hello.txt?"+q, "", ""); code != 200 {
		t.Errorf("read: %d %s", code, raw)
	}
	if code, _ := blobReq(t, srv, host, http.MethodPut, "/docs/new.txt?"+q, "", "x"); code != 403 {
		t.Errorf("a read-only token wrote: %d", code)
	}
}

// The storage roles are Microsoft's published definitions, fetched rather
// than recalled: every Storage Blob Data role can mint a delegation key,
// and Storage Blob Delegator can do nothing else.
func TestTheStorageBlobRolesMatchTheirPublishedDefinitions(t *testing.T) {
	const gen = storage.ActionGenerateUserDelegationKey
	for guid, want := range map[string]struct {
		name              string
		actions, dataActs []string
	}{
		"ba92f5b4-2d11-453d-a403-e96b0029c9fe": {"Storage Blob Data Contributor",
			[]string{"Microsoft.Storage/storageAccounts/blobServices/containers/delete",
				"Microsoft.Storage/storageAccounts/blobServices/containers/read",
				"Microsoft.Storage/storageAccounts/blobServices/containers/write", gen},
			[]string{"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/delete",
				"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read",
				"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/write",
				"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/move/action",
				"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/add/action"}},
		"2a2b9908-6ea1-4ae2-8e65-a410df84e7d1": {"Storage Blob Data Reader",
			[]string{"Microsoft.Storage/storageAccounts/blobServices/containers/read", gen},
			[]string{"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read"}},
		"b7e6dc6d-f1e8-4753-8033-0f276bb0955b": {"Storage Blob Data Owner",
			[]string{"Microsoft.Storage/storageAccounts/blobServices/containers/*", gen},
			[]string{"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/*"}},
		roleBlobDelegator: {"Storage Blob Delegator", []string{gen}, nil},
	} {
		r := roleByGUID(guid)
		if r == nil {
			t.Errorf("%s (%s) is not in the catalogue", want.name, guid)
			continue
		}
		if r.Name != want.name || strings.Join(r.Actions, ",") != strings.Join(want.actions, ",") ||
			strings.Join(r.DataActions, ",") != strings.Join(want.dataActs, ",") {
			t.Errorf("%s:\n got  %v / %v\n want %v / %v", want.name, r.Actions, r.DataActions, want.actions, want.dataActs)
		}
	}
}
