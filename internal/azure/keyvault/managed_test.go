package keyvault

import (
	"strings"
	"testing"
)

// A key that backs a certificate is MANAGED, and the bundle says so.
//
// Real Key Vault reports "managed": true on the key it creates for a
// certificate (the key is the certificate's private half and is managed
// through the certificate) and false on a key created on its own. Measured
// with az 2.90.0 against a scratch server before this was fixed: `az keyvault
// key show -n cert1 --query managed` answered false for a certificate's key,
// exactly as for a plain key, and so did `key list` and `key list-versions`,
// so a client could not tell the two apart.
//
// The rule is per VERSION and derived, not stored: a key version is managed
// when a certificate version -- live or in the recycle bin -- names it as the
// key that signed it (CertVersion.KeyVersion). That field has been persisted
// since certificates existed, so a store written before this fix needs no
// migration.

func managedOf(t *testing.T, doc map[string]any) bool {
	t.Helper()
	m, ok := doc["managed"].(bool)
	if !ok {
		t.Fatalf("no boolean managed field in %v", doc)
	}
	return m
}

func keyListEntries(t *testing.T, out map[string]any) map[string]bool {
	t.Helper()
	got := map[string]bool{}
	items, _ := out["value"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		kid, _ := m["kid"].(string)
		got[kid] = managedOf(t, m)
	}
	return got
}

func TestAPlainKeyIsNotManaged(t *testing.T) {
	srv, _ := newTestVault(t)
	created := mustCreateKey(t, srv, "plain", `{"kty":"RSA","key_size":2048}`)
	if managedOf(t, created) {
		t.Error("a plain key's create answered managed: true")
	}
	_, got, _ := call(t, srv, "GET", "/keys/plain?api-version=7.4", "")
	if managedOf(t, got) {
		t.Error("a plain key reads managed: true")
	}
	_, list, _ := call(t, srv, "GET", "/keys?api-version=7.4", "")
	for kid, m := range keyListEntries(t, list) {
		if m {
			t.Errorf("list entry %s reads managed: true", kid)
		}
	}
}

func TestACertificatesKeyIsManaged(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateKey(t, srv, "plain", `{"kty":"RSA","key_size":2048}`)
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))

	_, key, _ := call(t, srv, "GET", "/keys/cert1?api-version=7.4", "")
	if !managedOf(t, key) {
		t.Error("a certificate's key reads managed: false")
	}
	kid, _ := key["key"].(map[string]any)["kid"].(string)
	ver := lastSegment(kid)
	if _, byVersion, _ := call(t, srv, "GET", "/keys/cert1/"+ver+"?api-version=7.4", ""); !managedOf(t, byVersion) {
		t.Error("a certificate's key read by version reads managed: false")
	}

	_, list, _ := call(t, srv, "GET", "/keys?api-version=7.4", "")
	entries := keyListEntries(t, list)
	for kid, m := range entries {
		want := strings.Contains(kid, "/keys/cert1/")
		if m != want {
			t.Errorf("list entry %s reads managed: %v, want %v", kid, m, want)
		}
	}
	_, versions, _ := call(t, srv, "GET", "/keys/cert1/versions?api-version=7.4", "")
	for kid, m := range keyListEntries(t, versions) {
		if !m {
			t.Errorf("version entry %s of a certificate's key reads managed: false", kid)
		}
	}

	// In the recycle bin with its certificate, it is still the certificate's.
	if code, body, _ := call(t, srv, "DELETE", "/certificates/cert1?api-version=7.4", ""); code != 200 {
		t.Fatalf("delete certificate = %d %v", code, body)
	}
	code, deleted, _ := call(t, srv, "GET", "/deletedkeys/cert1?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("deleted key read = %d %v", code, deleted)
	}
	if !managedOf(t, deleted) {
		t.Error("a deleted certificate's key reads managed: false")
	}
}

// The rule is per version. A version no certificate names is not managed,
// while the certificate's own version still is.
//
// The parenthesis that used to be here -- "whether real Key Vault allows that
// create at all was not checked; Nimbus does" -- has been settled: the
// standalone create is refused now, because the secret half of the same
// anomaly shadowed the certificate's PKCS#12 bundle. See
// TestACertificatesNameIsHeldAgainstAKeyOrSecret. The per-version property is
// unchanged, so the unmanaged version is arranged through the store, the only
// route that can still make one.
func TestOnlyTheVersionsACertificateNamesAreManaged(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))
	_, cert, _ := call(t, srv, "GET", "/certificates/cert1?api-version=7.4", "")
	certKid, _ := cert["kid"].(string)

	if _, err := h.store.Vault("kv-nimbus").CreateKey(
		"cert1", "RSA", "", 2048, []string{"sign"}, nil, Attributes{}); err != nil {
		t.Fatal(err)
	}
	if _, latest, _ := call(t, srv, "GET", "/keys/cert1?api-version=7.4", ""); managedOf(t, latest) {
		t.Error("the latest, plain version reads managed: true")
	}
	if _, v, _ := call(t, srv, "GET", "/keys/cert1/"+lastSegment(certKid)+"?api-version=7.4", ""); !managedOf(t, v) {
		t.Error("the certificate's own key version stopped reading managed: true")
	}
}

// A store written before this fix holds exactly what one written after it
// does -- nothing new is stored -- so a reload must read the certificate's
// key as managed and the plain key as not.
func TestManagedIsRightAfterARestart(t *testing.T) {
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
	mustCreateKey(t, srv, "plain", `{"kty":"RSA","key_size":2048}`)
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h2 := NewHandler(reloaded)
	h2.Login, h2.BaseURI = h.Login, h.BaseURI
	srv2 := serverFor(t, h2)
	if _, k, _ := call(t, srv2, "GET", "/keys/cert1?api-version=7.4", ""); !managedOf(t, k) {
		t.Error("after a restart a certificate's key reads managed: false")
	}
	if _, k, _ := call(t, srv2, "GET", "/keys/plain?api-version=7.4", ""); managedOf(t, k) {
		t.Error("after a restart a plain key reads managed: true")
	}
}
