package azure

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// allowSharedKeyAccess and allowBlobPublicAccess were stored, read back and
// decided nothing: measured 2026-12-19, the account key worked on an account
// that forbids it, and a container of an account that forbids public access
// was made public and read by anybody.

func setAccountProps(t *testing.T, f func(method, path string, body any) (int, map[string]any), id string, props map[string]any) {
	t.Helper()
	if code, body := f(http.MethodPatch, id, map[string]any{"properties": props}); code >= 300 {
		t.Fatalf("patching the account: %d %v", code, body)
	}
}

// serviceSAS signs a container-scoped SAS with the account's key, in the
// sixteen-field layout sv=2020-12-06 and later use.
func serviceSAS(t *testing.T, a *storage.Account, container, perms string) string {
	t.Helper()
	se := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	sig, err := storage.Sign(a.Keys[0], strings.Join([]string{perms, "", se, "/blob/" + a.Name + "/" + container,
		"", "", "", "2022-11-02", "c", "", "", "", "", "", "", ""}, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return url.Values{"sv": {"2022-11-02"}, "sp": {perms}, "se": {se}, "sr": {"c"}, "sig": {sig}}.Encode()
}

func TestSharedKeyCanBeDisallowed(t *testing.T) {
	srv, az, id := storageAccessServer(t, "")
	arm := func(m, p string, b any) (int, map[string]any) { return do(t, srv, m, p, b) }
	a := az.storage.Store().Account("stnimbusaccess")
	a.CreateContainer("docs", nil, "")
	a.Container("docs").PutBlob(&storage.Blob{Name: "hello.txt", Content: []byte("HELLO")})
	host := "stnimbusaccess.blob." + az.storageSuffix()
	_, _, k := mintAs(t, srv, host, appPrincipal)
	delegated := udToken(t, k, "stnimbusaccess", "r")
	service := serviceSAS(t, a, "docs", "r")

	read := func(what string) (key, sas, ud, bearer int, why string) {
		res := signedBlobRequest(t, srv, az, "GET", "/docs/hello.txt", nil)
		sas, why = blobReq(t, srv, host, "GET", "/docs/hello.txt?"+service, "", "")
		ud, _ = blobReq(t, srv, host, "GET", "/docs/hello.txt?"+delegated, "", "")
		bearer, _ = blobReq(t, srv, host, "GET", "/docs/hello.txt", storageToken(appPrincipal, nil), "")
		return res.StatusCode, sas, ud, bearer, why
	}
	if key, sas, ud, bearer, why := read("allowed"); key != 200 || sas != 200 || ud != 200 || bearer != 200 {
		t.Fatalf("before: key %d, service SAS %d, delegation SAS %d, bearer %d: %s", key, sas, ud, bearer, why)
	}
	setAccountProps(t, arm, id, map[string]any{"allowSharedKeyAccess": false})
	key, sas, ud, bearer, why := read("disallowed")
	if key != 403 || sas != 403 || ud != 200 || bearer != 200 {
		t.Errorf("key %d, service SAS %d, delegation SAS %d, bearer %d, want 403 403 200 200", key, sas, ud, bearer)
	}
	if !strings.Contains(why, "KeyBasedAuthenticationNotPermitted") || !strings.Contains(why, "allowSharedKeyAccess") {
		t.Errorf("the refusal does not name the setting: %s", why)
	}
	setAccountProps(t, arm, id, map[string]any{"allowSharedKeyAccess": true})
	if key, sas, _, _, _ := read("allowed again"); key != 200 || sas != 200 {
		t.Errorf("allowed again: key %d, SAS %d", key, sas)
	}
}

func TestPublicAccessCanBeDisallowed(t *testing.T) {
	srv, az, id := storageAccessServer(t, "")
	arm := func(m, p string, b any) (int, map[string]any) { return do(t, srv, m, p, b) }
	host := "stnimbusaccess.blob." + az.storageSuffix()
	public := map[string]string{"x-ms-blob-public-access": "blob"}
	if res := signedBlobRequest(t, srv, az, "PUT", "/docs?restype=container", public); res.StatusCode != 201 {
		t.Fatalf("a public container on an account that allows one: %d", res.StatusCode)
	}
	a := az.storage.Store().Account("stnimbusaccess")
	a.Container("docs").PutBlob(&storage.Blob{Name: "hello.txt", Content: []byte("HELLO")})
	anon := func() (int, string) { return blobReq(t, srv, host, "GET", "/docs/hello.txt", "", "") }
	if code, raw := anon(); code != 200 {
		t.Fatalf("before: %d %s", code, raw)
	}

	setAccountProps(t, arm, id, map[string]any{"allowBlobPublicAccess": false})
	if code, raw := anon(); code != 409 || !strings.Contains(raw, "PublicAccessNotPermitted") || !strings.Contains(raw, "allowBlobPublicAccess") {
		t.Errorf("an anonymous read: %d %s, want 409 naming the setting", code, raw)
	}
	if res := signedBlobRequest(t, srv, az, "GET", "/docs/hello.txt", nil); res.StatusCode != 200 {
		t.Errorf("the key stopped reading too: %d", res.StatusCode)
	}
	// Neither door makes a container public, and a private one still can be made.
	for path, hdr := range map[string]map[string]string{"/new?restype=container": public, "/docs?restype=container&comp=acl": public} {
		if res := signedBlobRequest(t, srv, az, "PUT", path, hdr); res.StatusCode != 409 {
			t.Errorf("PUT %s public: %d, want 409", path, res.StatusCode)
		}
	}
	if a.Container("new") != nil {
		t.Error("the refused container exists")
	}
	if res := signedBlobRequest(t, srv, az, "PUT", "/new?restype=container", nil); res.StatusCode != 201 {
		t.Errorf("a private container: %d", res.StatusCode)
	}
	armID := id + "/blobServices/default/containers/armc"
	if code, body := arm(http.MethodPut, armID, map[string]any{"properties": map[string]any{"publicAccess": "Blob"}}); code != 409 {
		t.Errorf("a public container through ARM: %d %v", code, body)
	}
	if code, body := arm(http.MethodPut, armID, map[string]any{"properties": map[string]any{"publicAccess": "None"}}); code >= 300 {
		t.Errorf("a private container through ARM: %d %v", code, body)
	}
}
