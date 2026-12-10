package keyvault

import (
	"strings"
	"testing"
)

// A secret that holds a certificate is MANAGED, and every response says so.
//
// The key half of this was fixed first (managed_test.go); this is the
// secret half. Measured with az 2.90.0 against a scratch server before the
// fix: after `az keyvault certificate create -n cert1`, `az keyvault secret
// show -n cert1 --query managed` printed nothing, `az keyvault secret list`
// listed cert1 with managed None beside a plain secret -- so az, which drops
// every managed secret from a plain list unless --include-managed is given,
// showed it -- and `show-deleted` and `list-deleted` said None as well after
// the certificate was deleted.
//
// The rule is the key's: per VERSION and derived, not stored. A secret
// version is managed when a certificate version, live or in the recycle
// bin, names it as the secret holding its bundle (CertVersion.SecretVersion,
// persisted since certificates existed), so a store written before this fix
// reads correctly with no migration.

func secretEntries(t *testing.T, out map[string]any) map[string]bool {
	t.Helper()
	got := map[string]bool{}
	items, _ := out["value"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		id, _ := m["id"].(string)
		got[id] = managedOf(t, m)
	}
	return got
}

func TestAPlainSecretIsNotManaged(t *testing.T) {
	srv, _ := newTestVault(t)
	code, set, _ := call(t, srv, "PUT", "/secrets/plain1?api-version=7.4", `{"value":"hello"}`)
	if code != 200 {
		t.Fatalf("set secret = %d %v", code, set)
	}
	if managedOf(t, set) {
		t.Error("a plain secret's set answered managed: true")
	}
	if _, got, _ := call(t, srv, "GET", "/secrets/plain1?api-version=7.4", ""); managedOf(t, got) {
		t.Error("a plain secret reads managed: true")
	}
	_, list, _ := call(t, srv, "GET", "/secrets?api-version=7.4", "")
	for id, m := range secretEntries(t, list) {
		if m {
			t.Errorf("list entry %s reads managed: true", id)
		}
	}
	if code, body, _ := call(t, srv, "DELETE", "/secrets/plain1?api-version=7.4", ""); code != 200 {
		t.Fatalf("delete secret = %d %v", code, body)
	}
	if _, deleted, _ := call(t, srv, "GET", "/deletedsecrets/plain1?api-version=7.4", ""); managedOf(t, deleted) {
		t.Error("a deleted plain secret reads managed: true")
	}
}

func TestACertificatesSecretIsManaged(t *testing.T) {
	srv, _ := newTestVault(t)
	if code, body, _ := call(t, srv, "PUT", "/secrets/plain1?api-version=7.4", `{"value":"hello"}`); code != 200 {
		t.Fatalf("set secret = %d %v", code, body)
	}
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))

	_, sec, _ := call(t, srv, "GET", "/secrets/cert1?api-version=7.4", "")
	if !managedOf(t, sec) {
		t.Error("a certificate's secret reads managed: false")
	}
	_, cert, _ := call(t, srv, "GET", "/certificates/cert1?api-version=7.4", "")
	sid, _ := cert["sid"].(string)
	if _, byVersion, _ := call(t, srv, "GET", "/secrets/cert1/"+lastSegment(sid)+"?api-version=7.4", ""); !managedOf(t, byVersion) {
		t.Error("a certificate's secret read by version reads managed: false")
	}

	_, list, _ := call(t, srv, "GET", "/secrets?api-version=7.4", "")
	entries := secretEntries(t, list)
	if len(entries) != 2 {
		t.Fatalf("list = %v, want the plain secret and the certificate's", entries)
	}
	for id, m := range entries {
		if want := strings.HasSuffix(id, "/secrets/cert1"); m != want {
			t.Errorf("list entry %s reads managed: %v, want %v", id, m, want)
		}
	}
	_, versions, _ := call(t, srv, "GET", "/secrets/cert1/versions?api-version=7.4", "")
	for id, m := range secretEntries(t, versions) {
		if !m {
			t.Errorf("version entry %s of a certificate's secret reads managed: false", id)
		}
	}

	// In the recycle bin with its certificate, it is still the certificate's.
	if code, body, _ := call(t, srv, "DELETE", "/certificates/cert1?api-version=7.4", ""); code != 200 {
		t.Fatalf("delete certificate = %d %v", code, body)
	}
	code, deleted, _ := call(t, srv, "GET", "/deletedsecrets/cert1?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("deleted secret read = %d %v", code, deleted)
	}
	if !managedOf(t, deleted) {
		t.Error("a deleted certificate's secret reads managed: false")
	}
	_, deletedList, _ := call(t, srv, "GET", "/deletedsecrets?api-version=7.4", "")
	for id, m := range secretEntries(t, deletedList) {
		if want := strings.HasSuffix(id, "/secrets/cert1") || strings.Contains(id, "/secrets/cert1/"); m != want {
			t.Errorf("deleted list entry %s reads managed: %v, want %v", id, m, want)
		}
	}
}

// Per version. A version no certificate names is not managed, while the
// certificate's own version still is.
//
// This used to be arranged with a plain PUT on the certificate's name, under
// a comment saying "Nimbus allows that set; whether real Key Vault does was
// not checked". It has been checked since: the set SHADOWED the certificate,
// so `secret show` returned the plain value where the PKCS#12 bundle had
// been, and that route is refused now -- see
// TestACertificatesNameIsHeldAgainstAKeyOrSecret. The property here is
// unchanged and still worth pinning, so the unmanaged version is arranged
// through the store, which is the only thing that can make one now and is
// also how a certificate makes its own.
func TestOnlyTheSecretVersionsACertificateNamesAreManaged(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))
	_, cert, _ := call(t, srv, "GET", "/certificates/cert1?api-version=7.4", "")
	sid, _ := cert["sid"].(string)

	h.store.Vault("kv-nimbus").SetSecret("cert1", "overwrite", "", nil, Attributes{})
	if _, latest, _ := call(t, srv, "GET", "/secrets/cert1?api-version=7.4", ""); managedOf(t, latest) {
		t.Error("the latest, plain version reads managed: true")
	}
	if _, v, _ := call(t, srv, "GET", "/secrets/cert1/"+lastSegment(sid)+"?api-version=7.4", ""); !managedOf(t, v) {
		t.Error("the certificate's own secret version stopped reading managed: true")
	}
}

// A store written before this fix holds exactly what one written after it
// does -- nothing new is stored -- so a reload reads the certificate's
// secret as managed and the plain secret as not.
func TestAManagedSecretIsRightAfterARestart(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(store)
	h.Login = "https://localhost:4701/00000000-0000-0000-0000-000000000001"
	h.BaseURI = func(name string) string { return "https://" + strings.ToLower(name) + ".vault.nimbus.localhost:4701/" }
	store.CreateVault("kv-nimbus")
	srv := serverFor(t, h)
	if code, body, _ := call(t, srv, "PUT", "/secrets/plain1?api-version=7.4", `{"value":"hello"}`); code != 200 {
		t.Fatalf("set secret = %d %v", code, body)
	}
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h2 := NewHandler(reloaded)
	h2.Login, h2.BaseURI = h.Login, h.BaseURI
	srv2 := serverFor(t, h2)
	if _, s, _ := call(t, srv2, "GET", "/secrets/cert1?api-version=7.4", ""); !managedOf(t, s) {
		t.Error("after a restart a certificate's secret reads managed: false")
	}
	if _, s, _ := call(t, srv2, "GET", "/secrets/plain1?api-version=7.4", ""); managedOf(t, s) {
		t.Error("after a restart a plain secret reads managed: true")
	}
}
