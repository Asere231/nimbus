package azure

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// A container's public access level is ONE setting, and it is reached two
// ways: ARM's properties.publicAccess (azurerm_storage_container, `az storage
// container-rm`) and the data plane's x-ms-blob-public-access (Set Container
// ACL, `az storage container set-permission`). A change through either must
// be what the other reports.
//
// Measured with az 2.90.0 before this was fixed, in both directions:
//
//   - `container-rm update --public-access blob` answered blob and ARM read
//     back blob, while `az storage container show` reported no public access
//     at all: the ARM hook only CREATES a data-plane container, and does
//     nothing to one that exists.
//   - `container set-permission --public-access container` made the data
//     plane say container while `container-rm show` still said None: nothing
//     carried a data-plane ACL change back into ARM.

func storageAccessServer(t *testing.T, dataDir string) (*httptest.Server, *Server, string) {
	t.Helper()
	srv, _ := newTestServerWith(t, func(c *Config) { c.DataDir = dataDir })
	az := serverOf(t, srv)
	rg := rgPath("rg-access")
	do(t, srv, http.MethodPut, rg, map[string]any{"location": "eastus"})
	acct := rg + "/providers/Microsoft.Storage/storageAccounts/stnimbusaccess"
	if code, body := do(t, srv, http.MethodPut, acct, map[string]any{"location": "eastus", "kind": "StorageV2",
		"sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{"allowBlobPublicAccess": true}}); code >= 300 {
		t.Fatalf("creating the account: %d %v", code, body)
	}
	return srv, az, acct
}

// dataPlaneAccess is what a Shared Key client is told by Get Container
// Properties, the call `az storage container show` makes.
func dataPlaneAccess(t *testing.T, srv *httptest.Server, az *Server, container string) string {
	t.Helper()
	res := signedBlobRequest(t, srv, az, http.MethodGet, "/"+container+"?restype=container", nil)
	if res.StatusCode != 200 {
		t.Fatalf("get container properties %s: %d", container, res.StatusCode)
	}
	return res.Header.Get("x-ms-blob-public-access")
}

func signedBlobRequest(t *testing.T, srv *httptest.Server, az *Server, method, pathAndQuery string, headers map[string]string) *http.Response {
	t.Helper()
	const account = "stnimbusaccess"
	req, _ := http.NewRequest(method, srv.URL+pathAndQuery, nil)
	req.Host = account + ".blob." + az.storageSuffix()
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("x-ms-date", time.Now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", storage.APIVersion)
	a := az.storage.Store().Account(account)
	sig, err := storage.Sign(a.Keys[0], storage.StringToSign(req, account, storage.ServiceBlob, false))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "SharedKey "+account+":"+sig)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

func armAccess(t *testing.T, srv *httptest.Server, id string) string {
	t.Helper()
	code, body := do(t, srv, http.MethodGet, id, nil)
	if code != 200 {
		t.Fatalf("ARM GET %s: %d %v", id, code, body)
	}
	props, _ := body["properties"].(map[string]any)
	s, _ := props["publicAccess"].(string)
	return s
}

func TestAnARMPublicAccessChangeReachesTheDataPlane(t *testing.T) {
	srv, az, acct := storageAccessServer(t, "")
	cid := acct + "/blobServices/default/containers/c2"
	if code, body := do(t, srv, http.MethodPut, cid, map[string]any{"properties": map[string]any{"publicAccess": "None"}}); code >= 300 {
		t.Fatalf("ARM create: %d %v", code, body)
	}
	if got := dataPlaneAccess(t, srv, az, "c2"); got != "" {
		t.Fatalf("a private container reads %q on the data plane", got)
	}
	for _, step := range []struct {
		method, arm, want string
	}{
		{http.MethodPut, "Blob", "blob"},
		{http.MethodPatch, "Container", "container"},
		{http.MethodPut, "None", ""},
	} {
		if code, body := do(t, srv, step.method, cid, map[string]any{"properties": map[string]any{"publicAccess": step.arm}}); code >= 300 {
			t.Fatalf("ARM %s publicAccess %s: %d %v", step.method, step.arm, code, body)
		}
		if got := dataPlaneAccess(t, srv, az, "c2"); got != step.want {
			t.Errorf("after ARM %s publicAccess=%s the data plane reports %q, want %q", step.method, step.arm, got, step.want)
		}
	}
}

func TestADataPlanePublicAccessChangeReachesARM(t *testing.T) {
	srv, az, acct := storageAccessServer(t, "")
	// Created on the data plane, already public: the ARM mirror must say so
	// rather than "None".
	if res := signedBlobRequest(t, srv, az, http.MethodPut, "/c3?restype=container",
		map[string]string{"x-ms-blob-public-access": "blob"}); res.StatusCode != 201 {
		t.Fatalf("data-plane create: %d", res.StatusCode)
	}
	cid := acct + "/blobServices/default/containers/c3"
	if got := armAccess(t, srv, cid); got != "Blob" {
		t.Errorf("a container created public on the data plane reads %q through ARM, want Blob", got)
	}
	for _, step := range []struct{ header, want string }{
		{"container", "Container"},
		{"", "None"},
	} {
		h := map[string]string{}
		if step.header != "" {
			h["x-ms-blob-public-access"] = step.header
		}
		if res := signedBlobRequest(t, srv, az, http.MethodPut, "/c3?restype=container&comp=acl", h); res.StatusCode != 200 {
			t.Fatalf("set container acl %q: %d", step.header, res.StatusCode)
		}
		if got := armAccess(t, srv, cid); got != step.want {
			t.Errorf("after Set Container ACL %q ARM reads %q, want %q", step.header, got, step.want)
		}
	}
}

// What ARM sets on the data plane is saved, so a --persist restart does not
// bring the container back as it was before the ARM call.
func TestAnARMPublicAccessChangeIsSaved(t *testing.T) {
	dir := t.TempDir()
	srv, _, acct := storageAccessServer(t, dir)
	cid := acct + "/blobServices/default/containers/c4"
	do(t, srv, http.MethodPut, cid, map[string]any{"properties": map[string]any{"publicAccess": "None"}})
	if code, body := do(t, srv, http.MethodPut, cid, map[string]any{"properties": map[string]any{"publicAccess": "Container"}}); code >= 300 {
		t.Fatalf("ARM update: %d %v", code, body)
	}
	reloaded := storage.NewStore()
	if err := reloaded.Persist(filepath.Join(dir, "storage")); err != nil {
		t.Fatal(err)
	}
	a := reloaded.Account("stnimbusaccess")
	if a == nil || a.Container("c4") == nil {
		t.Fatal("the ARM-created container was not saved")
	}
	if got := a.Container("c4").PublicAccess; got != "container" {
		t.Errorf("after a restart the container's public access is %q, want container", got)
	}
}
