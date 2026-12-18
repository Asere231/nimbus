package keyvault

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Certificate backup and restore.
//
// What az 2.90.0 sends, measured 2026-12-13 against a Nimbus that answered
// both with 405: `POST /certificates/{name}/backup` with no body, and
// `POST /certificates/restore` with {"value": "<unpadded base64url>"}.
// azurerm 4.81.0 has no backup or restore anywhere in its schema.
//
// A certificate is three objects under one name, and these tests are mostly
// about that: the key and the secret have to travel with it, come back at the
// versions the certificate names, and never come back without it.

func backupCert(t *testing.T, srv *httptest.Server, name string) string {
	t.Helper()
	code, doc, _ := call(t, srv, "POST", "/certificates/"+name+"/backup?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("certificate backup = %d: %v", code, doc)
	}
	backupValue(t, doc)
	return doc["value"].(string)
}

func restoreCert(t *testing.T, srv *httptest.Server, blob string) (int, map[string]any) {
	t.Helper()
	code, doc, _ := call(t, srv, "POST", "/certificates/restore?api-version=7.4", `{"value":"`+blob+`"}`)
	return code, doc
}

// removeFor deletes one object and purges it from the recycle bin.
func removeFor(t *testing.T, srv *httptest.Server, kind, name string) {
	t.Helper()
	if code, doc, _ := call(t, srv, "DELETE", "/"+kind+"/"+name+"?api-version=7.4", ""); code != 200 {
		t.Fatalf("delete %s %s = %d: %v", kind, name, code, doc)
	}
	if code, doc, _ := call(t, srv, "DELETE", "/deleted"+kind+"/"+name+"?api-version=7.4", ""); code != 204 {
		t.Fatalf("purge %s %s = %d: %v", kind, name, code, doc)
	}
}

// Every read of the three objects, as a client sees them.
var webReads = []string{
	"/certificates/web?api-version=7.4",
	"/certificates/web/versions?api-version=7.4",
	"/certificates/web/policy?api-version=7.4",
	"/certificates/web/pending?api-version=7.4",
	"/keys/web?api-version=7.4",
	"/keys/web/versions?api-version=7.4",
	"/secrets/web?api-version=7.4",
	"/secrets/web/versions?api-version=7.4",
}

func TestACertificateRoundTripsThroughBackupAndRestore(t *testing.T) {
	srv, _ := newTestVault(t)
	// Two versions with different subjects and tags, so that restoring one
	// of them, or both in the wrong order, reads differently.
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=old.nimbus.localhost"))
	mustCreateCert(t, srv, "web", strings.Replace(
		selfSignedPolicy("CN=new.nimbus.localhost"), `"tags":{}`, `"tags":{"team":"edge"}`, 1))

	before := map[string]string{}
	for _, path := range webReads {
		code, doc, _ := call(t, srv, "GET", path, "")
		if code != 200 {
			t.Fatalf("GET %s = %d: %v", path, code, doc)
		}
		before[path] = mustJSON(doc)
	}
	if n := strings.Count(before[webReads[1]], `"x5t"`); n != 2 {
		t.Fatalf("expected two certificate versions, got %d", n)
	}

	blob := backupCert(t, srv, "web")
	removeFor(t, srv, "certificates", "web")
	for _, path := range []string{webReads[0], webReads[4], webReads[6]} {
		if code, _, _ := call(t, srv, "GET", path, ""); code != 404 {
			t.Fatalf("GET %s after the purge = %d, want 404, or the restore proves nothing", path, code)
		}
	}

	code, doc := restoreCert(t, srv, blob)
	if code != 200 {
		t.Fatalf("restore = %d: %v", code, doc)
	}
	// The answer is the certificate bundle, which is what
	// restore_certificate_backup parses.
	if got := mustJSON(doc); got != before[webReads[0]] {
		t.Errorf("restore answered\n  %s\nwant the certificate's bundle\n  %s", got, before[webReads[0]])
	}
	// Identical in every read: both versions with their identifiers, the
	// policy, the tags, the operation, and a key and secret that are still
	// the certificate's own (managed, and the secret's kid).
	for _, path := range webReads {
		_, doc, _ := call(t, srv, "GET", path, "")
		if got := mustJSON(doc); got != before[path] {
			t.Errorf("GET %s changed:\n  before %.300s\n  after  %.300s", path, before[path], got)
		}
	}

	// And the key signs. The reads above show only public halves.
	digest := "47DEQpj8HBSa-_TImW-5JCeuQeRkm5NMpJWZG3hSuFU"
	code, sig, _ := call(t, srv, "POST", "/keys/web/sign?api-version=7.4", `{"alg":"RS256","value":"`+digest+`"}`)
	if code != 200 {
		t.Fatalf("signing with the restored key = %d: %v", code, sig)
	}
	code, ok, _ := call(t, srv, "POST", "/keys/web/verify?api-version=7.4",
		`{"alg":"RS256","digest":"`+digest+`","value":"`+sig["value"].(string)+`"}`)
	if code != 200 || ok["value"] != true {
		t.Errorf("the restored key's signature does not verify: %d %v", code, ok)
	}
}

// Into another vault of the same Nimbus, which is what a backup is for. The
// ids are that vault's, and nothing points back at the source.
func TestACertificateRestoresIntoAnotherVault(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web"))
	// Deleted and recovered first: a recovered object keeps the recoveryId
	// it was given, which names the source vault.
	for _, kind := range []string{"keys", "secrets", "certificates"} {
		call(t, srv, "DELETE", "/"+kind+"/web?api-version=7.4", "")
		if code, doc, _ := call(t, srv, "POST", "/deleted"+kind+"/web/recover?api-version=7.4", ""); code != 200 {
			t.Fatalf("recover %s = %d: %v", kind, code, doc)
		}
	}
	if h.Store().Vault("kv-nimbus").Key("web").RecoveryID == "" {
		t.Fatal("the source key has no recovery id, so its absence below proves nothing")
	}
	blob := backupCert(t, srv, "web")

	h.Store().CreateVault("kv-second")
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.Serve(w, r, "kv-second")
	}))
	t.Cleanup(second.Close)

	code, doc := restoreCert(t, second, blob)
	if code != 200 {
		t.Fatalf("restore = %d: %v", code, doc)
	}
	if got := mustJSON(doc); strings.Contains(got, "kv-nimbus") {
		t.Errorf("the restored certificate still names the source vault: %s", got)
	}
	_, source, _ := call(t, srv, "GET", "/certificates/web?api-version=7.4", "")
	for _, id := range []string{"id", "kid", "sid"} {
		if lastSegment(doc[id].(string)) != lastSegment(source[id].(string)) {
			t.Errorf("%s has version %s, want the source's %s", id, doc[id], source[id])
		}
	}
	v := h.Store().Vault("kv-second")
	for what, id := range map[string]string{
		"certificate": v.Certificate("web").RecoveryID,
		"key":         v.Key("web").RecoveryID,
		"secret":      v.Secret("web").RecoveryID,
	} {
		if id != "" {
			t.Errorf("the restored %s carries the recovery id %q", what, id)
		}
	}
	// Independent copies: changing one vault's leaves the other's alone.
	removeFor(t, second, "certificates", "web")
	if code, _, _ := call(t, srv, "GET", "/certificates/web?api-version=7.4", ""); code != 200 {
		t.Error("removing the copy removed the source")
	}
}

func TestARestoredCertificateIsSaved(t *testing.T) {
	srv, h := newTestVault(t)
	dir := t.TempDir()
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web"))
	blob := backupCert(t, srv, "web")
	removeFor(t, srv, "certificates", "web")
	// Persistence starts here, so the restore is the only write it sees.
	if err := h.Store().Persist(dir); err != nil {
		t.Fatal(err)
	}
	if code, doc := restoreCert(t, srv, blob); code != 200 {
		t.Fatalf("restore = %d: %v", code, doc)
	}

	again := NewStore()
	if err := again.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h2 := NewHandler(again)
	h2.Login, h2.BaseURI = h.Login, h.BaseURI
	srv2 := serverFor(t, h2)
	for _, path := range webReads {
		if code, doc, _ := call(t, srv2, "GET", path, ""); code != 200 {
			t.Errorf("GET %s after a restart = %d: %v", path, code, doc)
		}
	}
}

// The name must be free for all three objects, live or in the recycle bin.
// The refusal names what holds it, and nothing already there is touched.
func TestACertificateIsNotRestoredOverATakenName(t *testing.T) {
	key := func(t *testing.T, srv *httptest.Server) {
		mustCreateKey(t, srv, "web", `{"kty":"RSA","key_size":2048}`)
	}
	secret := func(t *testing.T, srv *httptest.Server) {
		if code, doc, _ := call(t, srv, "PUT", "/secrets/web?api-version=7.4", `{"value":"mine"}`); code != 200 {
			t.Fatalf("set secret = %d: %v", code, doc)
		}
	}
	del := func(kind string) func(*testing.T, *httptest.Server) {
		return func(t *testing.T, srv *httptest.Server) {
			if code, doc, _ := call(t, srv, "DELETE", "/"+kind+"/web?api-version=7.4", ""); code != 200 {
				t.Fatalf("delete = %d: %v", code, doc)
			}
		}
	}
	cert := func(t *testing.T, srv *httptest.Server) {
		mustCreateCert(t, srv, "web", selfSignedPolicy("CN=other"))
	}
	type step = func(*testing.T, *httptest.Server)
	for _, tc := range []struct {
		name  string
		steps []step
		// says is what the message must name, path what must still read.
		says []string
		path string
	}{
		{"a live certificate", []step{cert}, []string{"a certificate of that name already exists"}, "/certificates/web"},
		{"a deleted certificate", []step{cert, del("certificates")}, []string{"a certificate of that name is deleted"}, "/deletedcertificates/web"},
		{"a live key", []step{key}, []string{"a key of that name already exists"}, "/keys/web"},
		{"a deleted key", []step{key, del("keys")}, []string{"a key of that name is deleted"}, "/deletedkeys/web"},
		{"a live secret", []step{secret}, []string{"a secret of that name already exists"}, "/secrets/web"},
		{"a deleted secret", []step{secret, del("secrets")}, []string{"a secret of that name is deleted"}, "/deletedsecrets/web"},
		{"a key and a secret", []step{key, secret}, []string{"a key of that name", "a secret of that name"}, "/keys/web"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, h := newTestVault(t)
			mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web"))
			blob := backupCert(t, srv, "web")
			removeFor(t, srv, "certificates", "web")
			for _, s := range tc.steps {
				s(t, srv)
			}
			count := func() string {
				v := h.Store().Vault("kv-nimbus")
				return fmt.Sprint(len(v.Certs), len(v.DeletedCerts), len(v.Keys), len(v.DeletedKeys),
					len(v.Secrets), len(v.Deleted))
			}
			_, held, _ := call(t, srv, "GET", tc.path+"?api-version=7.4", "")
			before := count()

			code, doc := restoreCert(t, srv, blob)
			if code != 409 || codeOf(doc) != "CertificateNameUnavailable" {
				t.Fatalf("restore over %s = %d %v, want 409 CertificateNameUnavailable", tc.name, code, doc)
			}
			for _, want := range append(tc.says, "web") {
				if !strings.Contains(errMessage(doc), want) {
					t.Errorf("the refusal %q does not say %q", errMessage(doc), want)
				}
			}
			// All or nothing: none of the three arrived, and what held the
			// name reads as it did.
			if after := count(); after != before {
				t.Errorf("the refused restore changed the vault: %s -> %s", before, after)
			}
			code, after, _ := call(t, srv, "GET", tc.path+"?api-version=7.4", "")
			if code != 200 || mustJSON(after) != mustJSON(held) {
				t.Errorf("GET %s changed: %d\n  before %s\n  after  %s", tc.path, code, mustJSON(held), mustJSON(after))
			}
		})
	}
}

// az can delete a certificate's key or secret on its own. A backup without
// one would restore a certificate that cannot be used, so it is refused, and
// says which half is gone.
func TestACertificateWithAMissingHalfIsNotBackedUp(t *testing.T) {
	for _, tc := range []struct{ kind, says, not string }{
		{"keys", "key", "secret"}, {"secrets", "secret", "key"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			srv, _ := newTestVault(t)
			mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web"))
			if code, doc, _ := call(t, srv, "DELETE", "/"+tc.kind+"/web?api-version=7.4", ""); code != 200 {
				t.Fatalf("delete = %d: %v", code, doc)
			}
			code, doc, _ := call(t, srv, "POST", "/certificates/web/backup?api-version=7.4", "")
			if code != 409 {
				t.Fatalf("backup without its %s = %d, want 409: %v", tc.says, code, doc)
			}
			if msg := errMessage(doc); !strings.Contains(msg, "its "+tc.says) || strings.Contains(msg, "its "+tc.not) {
				t.Errorf("the refusal %q does not name the %s alone", msg, tc.says)
			}
			// Recovered, it backs up: the refusal is about the missing half.
			if code, doc, _ := call(t, srv, "POST", "/deleted"+tc.kind+"/web/recover?api-version=7.4", ""); code != 200 {
				t.Fatalf("recover = %d: %v", code, doc)
			}
			backupCert(t, srv, "web")
		})
	}
}

// The half can be there and still lack the version a certificate names:
// purge the key alone, then restore an older backup of it.
func TestAMissingVersionIsAMissingHalf(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=one"))
	_, old, _ := call(t, srv, "POST", "/keys/web/backup?api-version=7.4", "")
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=two"))
	removeFor(t, srv, "keys", "web")
	if code, doc, _ := call(t, srv, "POST", "/keys/restore?api-version=7.4", `{"value":"`+old["value"].(string)+`"}`); code != 200 {
		t.Fatalf("restoring the key alone = %d: %v", code, doc)
	}
	code, doc, _ := call(t, srv, "POST", "/certificates/web/backup?api-version=7.4", "")
	if code != 409 || !strings.Contains(errMessage(doc), "its key") {
		t.Errorf("backup with a key version missing = %d %v, want 409 naming its key", code, doc)
	}
}

func TestACertificateBlobIsOnlyACertificate(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web"))
	mustCreateKey(t, srv, "k1", `{"kty":"RSA","key_size":2048}`)
	call(t, srv, "PUT", "/secrets/s1?api-version=7.4", `{"value":"v"}`)
	_, k, _ := call(t, srv, "POST", "/keys/k1/backup?api-version=7.4", "")
	_, s, _ := call(t, srv, "POST", "/secrets/s1/backup?api-version=7.4", "")
	c := backupCert(t, srv, "web")
	// Only an in-package test can make the label and the contents disagree.
	p := persistKey(h.Store().Vault("kv-nimbus").Key("web"))
	sec := h.Store().Vault("kv-nimbus").Secret("web")
	halves := backupDoc{Name: "web", Key: &p, Secret: &persistedSecret{Name: "web", Versions: sec.Versions},
		Certificate: h.Store().Vault("kv-nimbus").Certificate("web")}
	sealed := func(doc backupDoc) string {
		b, err := h.sealBackup(doc)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	mislabelled := halves
	mislabelled.Kind = "key"
	noKey := halves
	noKey.Kind, noKey.Key = "certificate", nil

	// Everything is gone first, so a refusal cannot be about the name.
	removeFor(t, srv, "certificates", "web")
	removeFor(t, srv, "keys", "k1")
	removeFor(t, srv, "secrets", "s1")

	for _, tc := range []struct{ name, to, blob, says string }{
		{"a key as a certificate", "certificates", k["value"].(string), "of a key, not a certificate"},
		{"a secret as a certificate", "certificates", s["value"].(string), "of a secret, not a certificate"},
		{"a certificate as a key", "keys", c, "of a certificate, not a key"},
		{"a certificate as a secret", "secrets", c, "of a certificate, not a secret"},
		{"a blob labelled key", "certificates", sealed(mislabelled), "of a key, not a certificate"},
		{"a blob with no key", "certificates", sealed(noKey), "its key"},
	} {
		code, doc, _ := call(t, srv, "POST", "/"+tc.to+"/restore?api-version=7.4", `{"value":"`+tc.blob+`"}`)
		if code != 400 || !strings.Contains(errMessage(doc), tc.says) {
			t.Errorf("restoring %s = %d %v, want 400 saying %q", tc.name, code, doc, tc.says)
		}
	}
}

func TestAForeignOrEditedCertificateBlobIsRefused(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web"))
	blob := backupCert(t, srv, "web")
	removeFor(t, srv, "certificates", "web")

	raw, _ := base64.RawURLEncoding.DecodeString(blob)
	raw[len(raw)-1] ^= 0xff
	other, _ := newTestVault(t) // another handler, so another seal secret
	mustCreateCert(t, other, "web", selfSignedPolicy("CN=web"))

	for name, b := range map[string]string{
		"an edited blob":             base64.RawURLEncoding.EncodeToString(raw),
		"a blob from another Nimbus": backupCert(t, other, "web"),
	} {
		code, doc := restoreCert(t, srv, b)
		if code != 400 || !strings.Contains(errMessage(doc), "different Nimbus") {
			t.Errorf("%s = %d %v, want 400 naming a different Nimbus", name, code, doc)
		}
	}
	// The control: the untouched blob restores.
	if code, doc := restoreCert(t, srv, blob); code != 200 {
		t.Errorf("the good blob = %d: %v", code, doc)
	}
}

// The blob holds the private key TWICE: as the key's PKCS#8, and inside the
// secret's PFX or PEM. TestNoResponseEverCarriesPrivateKeyMaterial cannot see
// either, since it looks for JWK member names.
func TestACertificateBlobDoesNotCarryReadablePrivateKeyMaterial(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web"))
	v := h.Store().Vault("kv-nimbus")
	der, err := x509.MarshalPKCS8PrivateKey(v.Key("web").Versions[0].RSA)
	if err != nil {
		t.Fatal(err)
	}
	pfx64 := v.Secret("web").Versions[0].Value
	pfx, err := base64.StdEncoding.DecodeString(pfx64)
	if err != nil || len(pfx) == 0 {
		t.Fatalf("the secret is not a base64 PFX: %v", err)
	}
	sealed, _ := base64.RawURLEncoding.DecodeString(backupCert(t, srv, "web"))
	for what, secret := range map[string][]byte{
		"the key's DER":                der,
		"the key's DER as JSON has it": []byte(base64.StdEncoding.EncodeToString(der)),
		"the PFX":                      pfx,
		"the PFX as the secret has it": []byte(pfx64),
	} {
		if bytes.Contains(sealed, secret) {
			t.Errorf("the blob carries %s in the clear", what)
		}
	}
}

// Microsoft's limit is 500 versions, so that many have to fit through the
// restore's body limit.
func TestFiveHundredVersionsFitThroughARestore(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web"))
	// One issued version copied, because 500 RSA keys take minutes. Its size
	// is what matters here.
	v := h.Store().Vault("kv-nimbus")
	// All three from the STORED maps, not from the accessors: those hand out
	// a snapshot since 2026-12-17, so appending to one would grow a copy and
	// leave the certificate naming versions the key and secret do not have.
	c, k, s := v.Certs["web"], v.Keys["web"], v.Secrets["web"]
	for len(c.Versions) < 500 {
		cv, kv, sv := *c.Versions[0], *k.Versions[0], *s.Versions[0]
		cv.Version, kv.Version, sv.Version = newVersion(), newVersion(), newVersion()
		cv.KeyVersion, cv.SecretVersion = kv.Version, sv.Version
		c.Versions, k.Versions, s.Versions = append(c.Versions, &cv), append(k.Versions, &kv), append(s.Versions, &sv)
	}
	blob := backupCert(t, srv, "web")
	if len(blob) < 1<<22 {
		t.Fatalf("the blob is %d bytes, under the old 4 MiB limit, so this proves nothing", len(blob))
	}
	t.Logf("500 versions: %d bytes", len(blob))
	removeFor(t, srv, "certificates", "web")
	if code, doc := restoreCert(t, srv, blob); code != 200 {
		t.Fatalf("restore of %d bytes = %d: %v", len(blob), code, doc)
	}
	if n := len(v.Certificate("web").Versions); n != 500 {
		t.Errorf("restored %d versions, want 500", n)
	}
}

func TestCertificateBackupPathsTakeOnlyPOST(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web"))
	if code, doc, _ := call(t, srv, "GET", "/certificates/web/backup?api-version=7.4", ""); code != 405 {
		t.Errorf("GET backup = %d, want 405: %v", code, doc)
	}
	if code, doc, _ := call(t, srv, "POST", "/certificates/nosuch/backup?api-version=7.4", ""); code != 404 {
		t.Errorf("backup of an absent certificate = %d, want 404: %v", code, doc)
	}
	// A certificate may be called "restore", as a key may.
	mustCreateCert(t, srv, "restore", selfSignedPolicy("CN=restore"))
	if code, doc, _ := call(t, srv, "GET", "/certificates/restore?api-version=7.4", ""); code != 200 {
		t.Errorf("a certificate called restore = %d: %v", code, doc)
	}
}
