package keyvault

import (
	"strings"
	"testing"
)

// A secret BUNDLE carries kid when the secret backs a certificate; a secret
// ITEM never does.
//
// The SDK settles this exactly, with no inference. azure-keyvault-secrets
// inside az 2.90.0, _generated_models.py, read 2026-12-09:
//
//	SecretBundle        -- value, id, content_type, attributes, tags, KID, managed
//	DeletedSecretBundle(SecretBundle)  -- inherits kid
//	SecretItem          -- id, attributes, tags, content_type, managed  (NO kid)
//	DeletedSecretItem(SecretItem)      -- inherits, so no kid
//
// and the meaning, quoted verbatim from SecretBundle's docstring:
//
//	":ivar kid: If this is a secret backing a KV certificate, then this field
//	 specifies the corresponding key backing the KV certificate."
//
// So kid points at the certificate's KEY, not at the secret, and it belongs
// only on the bundle responses. That split matters here because Nimbus builds
// a bundle by starting from the item builder, so adding kid in the wrong
// place would put it on the two LIST paths as well. Measured before this:
// a certificate's secret read managed: true with no kid at all.
func TestACertificatesSecretBundleCarriesTheCertificatesKid(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))

	_, cert, _ := call(t, srv, "GET", "/certificates/cert1?api-version=7.4", "")
	certKid, _ := cert["kid"].(string)
	if certKid == "" {
		t.Fatal("the certificate reported no kid")
	}

	// The unversioned bundle, which is how a client loads a certificate.
	_, bundle, _ := call(t, srv, "GET", "/secrets/cert1?api-version=7.4", "")
	if got, _ := bundle["kid"].(string); got != certKid {
		t.Errorf("secret bundle kid = %q, want the certificate's key %q", got, certKid)
	}
	// And the versioned read of that same secret version.
	sid, _ := cert["sid"].(string)
	_, versioned, _ := call(t, srv, "GET", "/secrets/cert1/"+lastSegment(sid)+"?api-version=7.4", "")
	if got, _ := versioned["kid"].(string); got != certKid {
		t.Errorf("versioned secret bundle kid = %q, want %q", got, certKid)
	}
}

// A plain secret backs no certificate, so it carries no kid. This was already
// true and must stay so: an invented kid would point a client at a key that
// does not exist.
func TestAPlainSecretBundleCarriesNoKid(t *testing.T) {
	srv, _ := newTestVault(t)
	if code, out, _ := call(t, srv, "PUT", "/secrets/plain?api-version=7.4", `{"value":"v"}`); code != 200 {
		t.Fatalf("set secret = %d %v", code, out)
	}
	_, bundle, _ := call(t, srv, "GET", "/secrets/plain?api-version=7.4", "")
	if _, present := bundle["kid"]; present {
		t.Errorf("a plain secret's bundle carries kid = %v", bundle["kid"])
	}
}

// A LIST entry is a SecretItem, which has no kid field at all -- not even for
// a certificate's secret. This is the assertion that fails if kid is added to
// the shared item builder instead of to the bundle.
func TestASecretListEntryNeverCarriesKid(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))

	for _, path := range []string{
		"/secrets?api-version=7.4",
		"/secrets/cert1/versions?api-version=7.4",
	} {
		_, list, _ := call(t, srv, "GET", path, "")
		items, _ := list["value"].([]any)
		if len(items) == 0 {
			t.Fatalf("GET %s returned no entries", path)
		}
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			if _, present := item["kid"]; present {
				t.Errorf("GET %s: list entry %v carries kid", path, item["id"])
			}
		}
	}
}

// A DeletedSecretBundle extends SecretBundle, so it carries kid; the deleted
// LIST is DeletedSecretItem, which does not.
func TestADeletedCertificatesSecretBundleCarriesKid(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))
	_, cert, _ := call(t, srv, "GET", "/certificates/cert1?api-version=7.4", "")
	certKid, _ := cert["kid"].(string)

	if code, out, _ := call(t, srv, "DELETE", "/secrets/cert1?api-version=7.4", ""); code != 200 {
		t.Fatalf("delete secret = %d %v", code, out)
	}
	_, deleted, _ := call(t, srv, "GET", "/deletedsecrets/cert1?api-version=7.4", "")
	if got, _ := deleted["kid"].(string); got != certKid {
		t.Errorf("deleted secret bundle kid = %q, want %q", got, certKid)
	}
	_, list, _ := call(t, srv, "GET", "/deletedsecrets?api-version=7.4", "")
	items, _ := list["value"].([]any)
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if _, present := item["kid"]; present {
			t.Errorf("a deleted list entry carries kid: %v", item["id"])
		}
	}
}

// Per VERSION, like managed. A version no certificate names carries no kid
// even though a sibling version does, so the field cannot be decided by the
// secret's NAME. Arranged through the store, since the handler refuses a
// standalone set under a certificate's name.
func TestKidIsDecidedPerVersionNotPerName(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateCert(t, srv, "cert1", selfSignedPolicy("CN=cert1"))
	_, cert, _ := call(t, srv, "GET", "/certificates/cert1?api-version=7.4", "")
	certKid, _ := cert["kid"].(string)

	ver := h.store.Vault("kv-nimbus").SetSecret("cert1", "plain", "", nil, Attributes{})
	_, plain, _ := call(t, srv, "GET", "/secrets/cert1/"+ver.Version+"?api-version=7.4", "")
	if _, present := plain["kid"]; present {
		t.Errorf("a version no certificate names carries kid = %v", plain["kid"])
	}
	if !strings.Contains(certKid, "/keys/cert1/") {
		t.Errorf("the certificate's kid is not a key id: %q", certKid)
	}
}
