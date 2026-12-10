package keyvault

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// Key and secret backup, and the restore that accepts what it produced.
//
// # The wire shape, from the SDK rather than the docs
//
// azure-keyvault-secrets inside az 2.90.0 declares both ends with the wire
// key `value` and `"type": "base64"` -- `BackupSecretResult.value` and
// `SecretRestoreParameters.secret_bundle_backup`, whose attribute map keys
// it to `value`. And `_serialization.py`'s serialize_base64 is
// `b64encode(attr).strip("=").replace("+","-").replace("/","_")`: base64url
// WITHOUT padding, which is Go's RawURLEncoding. Its deserializer re-pads,
// so it tolerates padding inbound, but what it SENDS is unpadded -- so the
// value has to round-trip through its own deserializer byte for byte.
//
// # The semantics, from az's own help text
//
// `az keyvault key restore --help` states them: backup covers "all versions
// of the secret"; "Individual versions of a key cannot be restored. The key
// is restored in its entirety with the same key name as it had when it was
// backed up"; "If the key name is not available in the target Key Vault, the
// RESTORE operation will be rejected"; "Restore will restore all versions
// and preserve version identifiers"; "the final key identifier will change
// if the key is restored to a different Vault"; and "The target Vault must
// be owned by the same Microsoft Azure Subscription as the source."
//
// # Why the blob is sealed, and why that makes it non-portable
//
// An unsealed blob would hand the client the private key in base64, which is
// the one thing Key Vault never does -- and
// TestNoResponseEverCarriesPrivateKeyMaterial would NOT catch it, because it
// searches for the JWK member NAMES at any depth and a base64 string has no
// members. So sealing is required to keep "the private half never leaves",
// there is no secret shared between two Nimbus installs to seal with, and
// the only per-install secret is the signing key -- so non-portability falls
// out of the correct design rather than being chosen, and it happens to
// reproduce Azure's own subscription boundary.

// backupValue reads the `value` out of a backup response and decodes it the
// way the SDK does.
func backupValue(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	raw, ok := doc["value"].(string)
	if !ok || raw == "" {
		t.Fatalf("backup returned no value: %v", doc)
	}
	// Unpadded base64url is what serialize_base64 emits, so it is what a
	// client's own deserializer expects to be handed back.
	if strings.ContainsAny(raw, "+/=") {
		t.Errorf("the blob is %q, which is not unpadded base64url", raw)
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("the blob is not unpadded base64url: %v", err)
	}
	return b
}

func TestAKeyRoundTripsThroughBackupAndRestore(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateKey(t, srv, "k1", `{"kty":"RSA","key_size":2048,"key_ops":["sign","verify"]}`)
	// A SECOND version, because backup covers all of them and restore
	// must preserve their identifiers -- az's help says so in those words.
	mustCreateKey(t, srv, "k1", `{"kty":"RSA","key_size":2048,"key_ops":["sign","verify"]}`)

	before := h.Store().Vault("kv-nimbus").Key("k1")
	if before == nil || len(before.Versions) != 2 {
		t.Fatalf("expected two versions before the backup, got %v", before)
	}
	wantVersions := []string{before.Versions[0].Version, before.Versions[1].Version}

	code, doc, _ := call(t, srv, "POST", "/keys/k1/backup?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("backup = %d: %v", code, doc)
	}
	blob := backupValue(t, doc)

	// Delete and purge, so the restore has to rebuild it rather than
	// finding it already there.
	if code, doc, _ := call(t, srv, "DELETE", "/keys/k1?api-version=7.4", ""); code != 200 {
		t.Fatalf("delete = %d: %v", code, doc)
	}
	if code, doc, _ := call(t, srv, "DELETE", "/deletedkeys/k1?api-version=7.4", ""); code != 204 {
		t.Fatalf("purge = %d: %v", code, doc)
	}
	if h.Store().Vault("kv-nimbus").Key("k1") != nil {
		t.Fatal("the key survived the purge")
	}

	enc := base64.RawURLEncoding.EncodeToString(blob)
	code, doc, _ = call(t, srv, "POST", "/keys/restore?api-version=7.4", `{"value":"`+enc+`"}`)
	if code != 200 {
		t.Fatalf("restore = %d: %v", code, doc)
	}
	// The response is a key BUNDLE, which is what a client reads.
	if doc["key"] == nil {
		t.Errorf("restore answered no key bundle: %v", doc)
	}

	after := h.Store().Vault("kv-nimbus").Key("k1")
	if after == nil {
		t.Fatal("the key was not restored")
	}
	if len(after.Versions) != 2 {
		t.Fatalf("restored %d versions, want 2: backup covers all of them", len(after.Versions))
	}
	for i, want := range wantVersions {
		if after.Versions[i].Version != want {
			t.Errorf("version %d came back as %q, want %q: az says restore "+
				"preserves version identifiers", i, after.Versions[i].Version, want)
		}
	}
	// The private half really came back, which is the whole point: a
	// restored key must be able to sign.
	if after.Versions[1].RSA == nil {
		t.Error("the restored key has no private half, so it cannot sign")
	}
	if before.Versions[1].RSA != nil && after.Versions[1].RSA != nil &&
		before.Versions[1].RSA.N.Cmp(after.Versions[1].RSA.N) != 0 {
		t.Error("the restored key is a different key")
	}
	// And the id is rebuilt from the TARGET vault, as az says it is.
	code, doc, _ = call(t, srv, "GET", "/keys/k1?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("reading the restored key = %d: %v", code, doc)
	}
	key, _ := doc["key"].(map[string]any)
	if kid, _ := key["kid"].(string); !strings.Contains(kid, "kv-nimbus") {
		t.Errorf("kid %q is not addressed in the target vault", kid)
	}
}

func TestASecretRoundTripsThroughBackupAndRestore(t *testing.T) {
	srv, h := newTestVault(t)
	for _, v := range []string{"first", "second"} {
		if code, doc, _ := call(t, srv, "PUT", "/secrets/s1?api-version=7.4",
			`{"value":"`+v+`"}`); code != 200 {
			t.Fatalf("set %q = %d: %v", v, code, doc)
		}
	}
	before := h.Store().Vault("kv-nimbus").Secret("s1")
	if before == nil || len(before.Versions) != 2 {
		t.Fatalf("expected two versions, got %v", before)
	}
	wantVersions := []string{before.Versions[0].Version, before.Versions[1].Version}

	code, doc, _ := call(t, srv, "POST", "/secrets/s1/backup?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("backup = %d: %v", code, doc)
	}
	blob := backupValue(t, doc)

	if code, doc, _ := call(t, srv, "DELETE", "/secrets/s1?api-version=7.4", ""); code != 200 {
		t.Fatalf("delete = %d: %v", code, doc)
	}
	if code, doc, _ := call(t, srv, "DELETE", "/deletedsecrets/s1?api-version=7.4", ""); code != 204 {
		t.Fatalf("purge = %d: %v", code, doc)
	}

	enc := base64.RawURLEncoding.EncodeToString(blob)
	code, doc, _ = call(t, srv, "POST", "/secrets/restore?api-version=7.4", `{"value":"`+enc+`"}`)
	if code != 200 {
		t.Fatalf("restore = %d: %v", code, doc)
	}
	after := h.Store().Vault("kv-nimbus").Secret("s1")
	if after == nil || len(after.Versions) != 2 {
		t.Fatalf("restored %v, want two versions", after)
	}
	for i, want := range wantVersions {
		if after.Versions[i].Version != want {
			t.Errorf("version %d came back as %q, want %q", i, after.Versions[i].Version, want)
		}
	}
	// The VALUE round-trips, which a secret's backup exists for.
	if after.Versions[1].Value != "second" {
		t.Errorf("the restored secret's latest value is %q, want \"second\"", after.Versions[1].Value)
	}
}

// A name already in the vault is REJECTED, in az's own words: "If the key
// name is not available in the target Key Vault, the RESTORE operation will
// be rejected." Overwriting instead would silently replace a live key's
// every version with an older set.
func TestRestoringOverAnExistingNameIsRefused(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateKey(t, srv, "k1", `{"kty":"RSA","key_size":2048}`)
	code, doc, _ := call(t, srv, "POST", "/keys/k1/backup?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("backup = %d: %v", code, doc)
	}
	enc := doc["value"].(string)

	code, doc, _ = call(t, srv, "POST", "/keys/restore?api-version=7.4", `{"value":"`+enc+`"}`)
	if code != http.StatusConflict {
		t.Fatalf("restoring over a live key = %d, want 409: %v", code, doc)
	}
	if msg := errMessage(doc); !strings.Contains(msg, "k1") {
		t.Errorf("the refusal %q does not name the key", msg)
	}

	// A soft-DELETED name is taken too: it can be recovered, so restoring
	// over it would make two different keys answer to one name.
	if code, _, _ := call(t, srv, "DELETE", "/keys/k1?api-version=7.4", ""); code != 200 {
		t.Fatal("delete failed")
	}
	code, doc, _ = call(t, srv, "POST", "/keys/restore?api-version=7.4", `{"value":"`+enc+`"}`)
	if code != http.StatusConflict {
		t.Errorf("restoring over a soft-deleted key = %d, want 409: %v", code, doc)
	}
}

// A key blob and a secret blob are not interchangeable. The kind is INSIDE
// the sealed document, so it cannot be edited by whoever holds the blob.
func TestABlobCannotBeRestoredAsTheWrongKind(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateKey(t, srv, "k1", `{"kty":"RSA","key_size":2048}`)
	if code, doc, _ := call(t, srv, "PUT", "/secrets/s1?api-version=7.4", `{"value":"v"}`); code != 200 {
		t.Fatalf("set secret = %d: %v", code, doc)
	}
	_, kdoc, _ := call(t, srv, "POST", "/keys/k1/backup?api-version=7.4", "")
	_, sdoc, _ := call(t, srv, "POST", "/secrets/s1/backup?api-version=7.4", "")

	for _, tc := range []struct{ name, path, blob string }{
		{"a key blob restored as a secret", "/secrets/restore", kdoc["value"].(string)},
		{"a secret blob restored as a key", "/keys/restore", sdoc["value"].(string)},
	} {
		code, doc, _ := call(t, srv, "POST", tc.path+"?api-version=7.4", `{"value":"`+tc.blob+`"}`)
		if code != 400 {
			t.Errorf("%s = %d, want 400: %v", tc.name, code, doc)
		}
	}

	// The KIND is what decides, not whichever field happens to be
	// populated -- and that needs a blob where the two disagree, which
	// only an in-package test can build. Without this case the Kind check
	// is decorative: injecting its removal left the two cases above
	// passing, because sealBackup only ever fills one of Key and Secret,
	// so the nil checks beside it already separated them. Found by
	// injecting, not by reading.
	p := persistKey(h.Store().Vault("kv-nimbus").Key("k1"))
	mislabelled, err := h.sealBackup(backupDoc{Kind: "secret", Name: "k1", Key: &p})
	if err != nil {
		t.Fatal(err)
	}
	code, doc, _ := call(t, srv, "POST", "/keys/restore?api-version=7.4",
		`{"value":"`+base64.RawURLEncoding.EncodeToString(mislabelled)+`"}`)
	if code != 400 {
		t.Errorf("a blob labelled secret but carrying a key restored as a key = %d, "+
			"want 400: the authenticated kind governs, not the field that is set", code)
	}
	if msg := errMessage(doc); !strings.Contains(msg, "secret") {
		t.Errorf("the refusal %q does not say what the blob claims to be", msg)
	}
}

// A blob that is not ours, or has been tampered with, is refused -- and the
// refusals are separate, because "this came from another Nimbus" and "this
// has been edited" are different things to be told.
func TestAForeignOrTamperedBlobIsRefused(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateKey(t, srv, "k1", `{"kty":"RSA","key_size":2048}`)
	_, doc, _ := call(t, srv, "POST", "/keys/k1/backup?api-version=7.4", "")
	good := backupValue(t, doc)

	// Tampered: flip the LAST byte of the ciphertext to something it is
	// not. Setting it to a constant would be a no-op whenever it already
	// held that value, which is how a test comes to assert nothing.
	bad := append([]byte(nil), good...)
	bad[len(bad)-1] ^= 0xff
	code, out, _ := call(t, srv, "POST", "/keys/restore?api-version=7.4",
		`{"value":"`+base64.RawURLEncoding.EncodeToString(bad)+`"}`)
	if code != 400 {
		t.Errorf("a tampered blob = %d, want 400: %v", code, out)
	}

	// Not a Nimbus blob at all.
	code, out, _ = call(t, srv, "POST", "/keys/restore?api-version=7.4",
		`{"value":"`+base64.RawURLEncoding.EncodeToString([]byte("hello, not a backup"))+`"}`)
	if code != 400 {
		t.Errorf("a blob that is not ours = %d, want 400: %v", code, out)
	}

	// A blob from ANOTHER install: same format, different seal secret.
	// This is the non-portability, asserted rather than assumed.
	elsewhere := NewHandler(NewStore())
	// Exactly 32 bytes: AES-256, as a derived secret is.
	elsewhere.SealSecret = []byte("another install's 32-byte secret")
	if string(elsewhere.SealSecret) == string(h.SealSecret) {
		t.Fatal("the test's two seal secrets are the same")
	}
	foreign, err := elsewhere.sealBackup(backupDoc{Kind: "key", Name: "k2"})
	if err != nil {
		t.Fatal(err)
	}
	code, out, _ = call(t, srv, "POST", "/keys/restore?api-version=7.4",
		`{"value":"`+base64.RawURLEncoding.EncodeToString(foreign)+`"}`)
	if code != 400 {
		t.Errorf("a blob from another install = %d, want 400: %v", code, out)
	}
	if msg := errMessage(out); !strings.Contains(strings.ToLower(msg), "nimbus") {
		t.Errorf("the refusal %q does not say it came from a different Nimbus", msg)
	}
}

// The sealed blob must not contain the private key in a form the holder can
// read. Carried as its own assertion because
// TestNoResponseEverCarriesPrivateKeyMaterial CANNOT catch this: that test
// searches for the JWK member names at any depth, and a base64 string has no
// members -- so an unsealed blob would pass it while plainly handing over
// the key. It decodes the blob and looks for the key's own DER bytes, which
// has teeth against an unsealed blob and is satisfied by a sealed one.
func TestABackupBlobDoesNotCarryReadablePrivateKeyMaterial(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateKey(t, srv, "k1", `{"kty":"RSA","key_size":2048}`)
	ver := h.Store().Vault("kv-nimbus").Key("k1").Versions[0]
	der, err := x509.MarshalPKCS8PrivateKey(ver.RSA)
	if err != nil {
		t.Fatal(err)
	}

	_, doc, _ := call(t, srv, "POST", "/keys/k1/backup?api-version=7.4", "")
	blob := backupValue(t, doc)
	// BOTH encodings, and the second is the one that matters: the blob is
	// the persistence form, whose PKCS8 field is a []byte, and
	// encoding/json marshals a []byte as BASE64 -- so an unsealed blob
	// would not contain the raw DER anywhere and a test looking only for
	// that would pass against it. Found by injecting the unsealed blob
	// and watching this test pass on the key while catching only the
	// secret, whose value happens to be a plain string.
	for _, enc := range []struct {
		how   string
		bytes []byte
	}{
		{"raw", der},
		{"base64, as encoding/json writes a []byte", []byte(base64.StdEncoding.EncodeToString(der))},
		{"the modulus, raw", ver.RSA.N.Bytes()},
	} {
		if bytes.Contains(blob, enc.bytes) {
			t.Errorf("the backup blob carries the key's private material (%s): the holder "+
				"of a backup can read the private key, which Key Vault never permits", enc.how)
		}
	}
	// A secret's VALUE is the same question one type over.
	if code, _, _ := call(t, srv, "PUT", "/secrets/s1?api-version=7.4",
		`{"value":"hunter2-in-the-clear"}`); code != 200 {
		t.Fatal("set secret failed")
	}
	_, sdoc, _ := call(t, srv, "POST", "/secrets/s1/backup?api-version=7.4", "")
	if bytes.Contains(backupValue(t, sdoc), []byte("hunter2-in-the-clear")) {
		t.Error("the backup blob carries the secret's value in the clear")
	}
}

// With a real signing key the seal secret is DERIVED, so a backup taken
// before a restart opens after one -- the case that matters, since the key
// lives in --home and is there without --persist.
func TestTheSealSecretComesFromTheSigningKey(t *testing.T) {
	dir := t.TempDir()
	k, err := core.EnsureSigningKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	want, err := k.Derive(SealLabel)
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(NewStore())
	if string(h.SealSecret) == string(want) {
		t.Fatal("a handler with no signing key already derived the right secret, " +
			"so this test cannot tell the two apart")
	}
	if err := h.UseSigningKey(k); err != nil {
		t.Fatal(err)
	}
	if string(h.SealSecret) != string(want) {
		t.Error("UseSigningKey did not derive the seal secret from the key")
	}

	// A second process reading the same --home derives the same secret,
	// so a blob survives a restart.
	again, err := core.EnsureSigningKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	h2 := NewHandler(NewStore())
	if err := h2.UseSigningKey(again); err != nil {
		t.Fatal(err)
	}
	if string(h2.SealSecret) != string(h.SealSecret) {
		t.Error("the seal secret changed across a restart; every existing backup " +
			"would stop opening")
	}

	// And with NO signing key there is still a secret, so backup works --
	// per-process, which is right because without --persist the vault does
	// not survive a restart either.
	plain := NewHandler(NewStore())
	if len(plain.SealSecret) == 0 {
		t.Error("a handler with no signing key has no seal secret, so backup would refuse")
	}
	other := NewHandler(NewStore())
	if string(other.SealSecret) == string(plain.SealSecret) {
		t.Error("two handlers with no signing key share a seal secret")
	}
}

// errMessage is the message out of a Key Vault error document.
func errMessage(doc map[string]any) string {
	e, _ := doc["error"].(map[string]any)
	msg, _ := e["message"].(string)
	return msg
}
