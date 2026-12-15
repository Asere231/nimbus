package keyvault

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http/httptest"
	"strings"
	"testing"
)

// IMPORT. `PUT /keys/{name}` carries the key material and Nimbus refused it
// until 2026-12-15, under a comment saying importing meant parsing PEM and
// PKCS#12. That reason was WRONG: measured with az 2.90.0, the CLI parses the
// PEM ITSELF (`command_modules/keyvault/custom.py` `import_key` calls
// `load_pem_private_key` and then `_private_rsa_key_to_jwk` /
// `_private_ec_key_to_jwk`) and sends a plain JWK. So Nimbus never sees a PEM,
// and the work is decoding base64url integers the standard library already
// knows how to assemble.

// b64u encodes a big-endian integer the way a JWK carries one.
func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// rsaJWK renders a private RSA key as the JWK az sends: n, e, d, p, q, dp,
// dq, qi, every one a base64url big-endian integer.
func rsaJWK(k *rsa.PrivateKey) map[string]any {
	return map[string]any{
		"kty": "RSA",
		"n":   b64u(k.N.Bytes()),
		"e":   b64u(big.NewInt(int64(k.E)).Bytes()),
		"d":   b64u(k.D.Bytes()),
		"p":   b64u(k.Primes[0].Bytes()),
		"q":   b64u(k.Primes[1].Bytes()),
		"dp":  b64u(k.Precomputed.Dp.Bytes()),
		"dq":  b64u(k.Precomputed.Dq.Bytes()),
		"qi":  b64u(k.Precomputed.Qinv.Bytes()),
	}
}

// ecJWK renders a private EC key as az sends it: crv, x, y, d.
func ecJWK(k *ecdsa.PrivateKey, crv string) map[string]any {
	return map[string]any{
		"kty": "EC",
		"crv": crv,
		"x":   b64u(k.X.Bytes()),
		"y":   b64u(k.Y.Bytes()),
		"d":   b64u(k.D.Bytes()),
	}
}

func importBody(jwk map[string]any, extra map[string]any) string {
	body := map[string]any{"key": jwk}
	for k, v := range extra {
		body[k] = v
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

// The decisive test: a signature the vault makes with the IMPORTED key
// verifies against the public half of the key that was sent. A fresh key
// generated in its place -- the failure the old refusal's comment feared --
// would not verify, and neither would material rebuilt from mis-decoded
// integers.
func TestAnImportedRSAKeyIsTheKeyThatWasSent(t *testing.T) {
	srv, _ := newTestVault(t)
	orig, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	code, out, _ := call(t, srv, "PUT", "/keys/imported?api-version=7.4",
		importBody(rsaJWK(orig), nil))
	if code != 200 {
		t.Fatalf("import = %d: %v", code, out)
	}

	// The bundle's published modulus is the one that was sent.
	pub := rsaFromJWK(t, out)
	if pub.N.Cmp(orig.N) != 0 || pub.E != orig.E {
		t.Fatal("the published public key is not the key that was imported")
	}

	// And the vault really holds the private half: it signs, and the
	// signature verifies against the ORIGINAL public key.
	digest := sha256.Sum256([]byte("imported key signs"))
	kid, _ := out["key"].(map[string]any)["kid"].(string)
	code, sig, _ := call(t, srv, "POST", "/keys/imported/"+lastSegment(kid)+"/sign?api-version=7.4",
		`{"alg":"RS256","value":"`+b64u(digest[:])+`"}`)
	if code != 200 {
		t.Fatalf("sign with the imported key = %d: %v", code, sig)
	}
	raw, _ := sig["value"].(string)
	if err := rsa.VerifyPKCS1v15(&orig.PublicKey, cryptoSHA256, digest[:], decodeB64(t, raw)); err != nil {
		t.Errorf("the vault's signature does not verify against the imported key: %v", err)
	}
}

func TestAnImportedECKeyIsTheKeyThatWasSent(t *testing.T) {
	srv, _ := newTestVault(t)
	orig, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	code, out, _ := call(t, srv, "PUT", "/keys/ecimported?api-version=7.4",
		importBody(ecJWK(orig, "P-256"), nil))
	if code != 200 {
		t.Fatalf("import = %d: %v", code, out)
	}
	pub := ecFromJWK(t, out)
	if pub.X.Cmp(orig.X) != 0 || pub.Y.Cmp(orig.Y) != 0 {
		t.Fatal("the published public point is not the key that was imported")
	}

	digest := sha256.Sum256([]byte("ec imported"))
	kid, _ := out["key"].(map[string]any)["kid"].(string)
	code, sig, _ := call(t, srv, "POST", "/keys/ecimported/"+lastSegment(kid)+"/sign?api-version=7.4",
		`{"alg":"ES256","value":"`+b64u(digest[:])+`"}`)
	if code != 200 {
		t.Fatalf("sign = %d: %v", code, sig)
	}
	// ES256 is the raw r||s pair, each padded to the curve width.
	raw := decodeB64(t, sig["value"].(string))
	if len(raw) != 64 {
		t.Fatalf("ES256 signature is %d bytes, want 64", len(raw))
	}
	r := new(big.Int).SetBytes(raw[:32])
	s := new(big.Int).SetBytes(raw[32:])
	if !ecdsa.Verify(&orig.PublicKey, digest[:], r, s) {
		t.Error("the vault's signature does not verify against the imported EC key")
	}
}

// Import answers 200, which is what Microsoft's Import Key reference gives
// ("The request has succeeded"), not the 201 a create-shaped guess would use.
func TestImportAnswersTwoHundred(t *testing.T) {
	srv, _ := newTestVault(t)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	code, _, _ := call(t, srv, "PUT", "/keys/k200?api-version=7.4", importBody(rsaJWK(k), nil))
	if code != 200 {
		t.Errorf("import status = %d, want 200", code)
	}
}

// "If the key does not exist, the first version is created with the imported
// material. Otherwise, a new version is created with the imported material."
// -- Microsoft's own description of keys/import/action.
func TestImportingOverAnExistingKeyAddsAVersion(t *testing.T) {
	srv, h := newTestVault(t)
	first, _ := rsa.GenerateKey(rand.Reader, 2048)
	second, _ := rsa.GenerateKey(rand.Reader, 2048)

	code, out1, _ := call(t, srv, "PUT", "/keys/twice?api-version=7.4", importBody(rsaJWK(first), nil))
	if code != 200 {
		t.Fatalf("first import = %d: %v", code, out1)
	}
	code, out2, _ := call(t, srv, "PUT", "/keys/twice?api-version=7.4", importBody(rsaJWK(second), nil))
	if code != 200 {
		t.Fatalf("second import = %d: %v", code, out2)
	}

	v := h.Store().Vault("kv-nimbus")
	if got := len(v.Key("twice").Versions); got != 2 {
		t.Fatalf("versions after two imports = %d, want 2", got)
	}
	// The LATEST version is the second key, and the first is untouched.
	if pub := rsaFromJWK(t, out2); pub.N.Cmp(second.N) != 0 {
		t.Error("the second import did not become the current version")
	}
	if v.Key("twice").Versions[0].RSA.N.Cmp(first.N) != 0 {
		t.Error("the first version's material changed")
	}
	id1, _ := out1["key"].(map[string]any)["kid"].(string)
	id2, _ := out2["key"].(map[string]any)["kid"].(string)
	if id1 == id2 {
		t.Error("both imports share a version id")
	}
}

// An imported key can be created over by `create`, and a created key imported
// over: they are two ways of adding a version to one key.
func TestImportAndCreateShareOneKey(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateKey(t, srv, "mixed", `{"kty":"RSA","key_size":2048}`)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	code, _, _ := call(t, srv, "PUT", "/keys/mixed?api-version=7.4", importBody(rsaJWK(k), nil))
	if code != 200 {
		t.Fatalf("import over a created key = %d", code)
	}
	if got := len(h.Store().Vault("kv-nimbus").Key("mixed").Versions); got != 2 {
		t.Errorf("versions = %d, want 2", got)
	}
}

// Refused BY NAME rather than approximated, which is this package's rule for
// every key type it cannot honestly hold: a key that claimed to be HSM-backed
// and was not would misrepresent where its private half lives.
func TestAnUnsupportedImportedKeyTypeIsRefusedByName(t *testing.T) {
	srv, _ := newTestVault(t)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	for _, kty := range []string{"RSA-HSM", "EC-HSM", "oct", "oct-HSM"} {
		jwk := rsaJWK(k)
		jwk["kty"] = kty
		code, out, _ := call(t, srv, "PUT", "/keys/bad?api-version=7.4", importBody(jwk, nil))
		if code != 400 {
			t.Errorf("import %s = %d, want 400", kty, code)
			continue
		}
		if msg := mustJSON(out); !strings.Contains(msg, kty) {
			t.Errorf("import %s: the refusal does not name the type: %s", kty, msg)
		}
	}
}

// BYOK is a wrapped blob for an HSM to unwrap. az sends it as `key_hsm` with
// a `-HSM` key type, so the type check catches it -- but a body carrying
// key_hsm with a software type must be refused too rather than silently
// imported as though the blob were not there.
func TestABYOKImportIsRefused(t *testing.T) {
	srv, _ := newTestVault(t)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	jwk := rsaJWK(k)
	jwk["key_hsm"] = b64u([]byte("a wrapped key blob"))
	code, out, _ := call(t, srv, "PUT", "/keys/byok?api-version=7.4", importBody(jwk, nil))
	if code != 400 {
		t.Fatalf("BYOK import = %d: %v", code, out)
	}
	if msg := mustJSON(out); !strings.Contains(strings.ToLower(msg), "byok") {
		t.Errorf("the refusal does not name BYOK: %s", msg)
	}
}

func TestImportingAnUnsupportedCurveIsRefused(t *testing.T) {
	srv, _ := newTestVault(t)
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	for _, crv := range []string{"P-256K", "SECP256K1"} {
		jwk := ecJWK(k, crv)
		code, out, _ := call(t, srv, "PUT", "/keys/curve?api-version=7.4", importBody(jwk, nil))
		if code != 400 {
			t.Errorf("import %s = %d, want 400", crv, code)
			continue
		}
		if msg := mustJSON(out); !strings.Contains(msg, crv) {
			t.Errorf("import %s: the refusal does not name the curve: %s", crv, msg)
		}
	}
}

// An RSA key whose size is not one Nimbus will create is refused on import
// too. The Import Key reference states NO error for an unsupported key, so
// this is Nimbus's choice, and it errs toward refusing: accepting a 1024-bit
// key here when Azure may not would be works-locally-fails-in-production,
// which is the one direction this emulator must not fail in.
func TestImportingAnUnsupportedRSASizeIsRefused(t *testing.T) {
	srv, _ := newTestVault(t)
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	code, out, _ := call(t, srv, "PUT", "/keys/small?api-version=7.4", importBody(rsaJWK(small), nil))
	if code != 400 {
		t.Fatalf("1024-bit import = %d: %v", code, out)
	}
	if msg := mustJSON(out); !strings.Contains(msg, "1024") {
		t.Errorf("the refusal does not name the size: %s", msg)
	}
}

// A body that is not an import at all. Each is refused for its OWN reason,
// because "invalid request" for all of them is how somebody spends an
// afternoon on what turns out to be a missing field.
func TestAnIllegibleImportIsRefusedByName(t *testing.T) {
	srv, _ := newTestVault(t)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	noD := rsaJWK(k)
	delete(noD, "d")
	noN := rsaJWK(k)
	delete(noN, "n")
	badB64 := rsaJWK(k)
	badB64["n"] = "not base64url!!"
	ecNoD := ecJWK(mustEC(t), "P-256")
	delete(ecNoD, "d")
	// Another key's public point beside this key's private value. The point
	// is COMPUTED from `d`, so this is caught rather than published: a vault
	// that published one public key and signed with another could not be
	// found out until a signature failed.
	ecWrongPoint := ecJWK(mustEC(t), "P-256")
	other := ecJWK(mustEC(t), "P-256")
	ecWrongPoint["x"], ecWrongPoint["y"] = other["x"], other["y"]

	cases := []struct {
		name string
		body string
		says string
		// notSays separates a MISSING FIELD from an INCONSISTENT KEY. Both
		// are 400 and both mention `d`, so without this the missing-field
		// guard is untested -- removing it leaves rsa.Validate to refuse the
		// same bodies with a different reason, and an injection proved the
		// first version of this test could not tell.
		notSays string
	}{
		{"no key at all", `{"attributes":{"enabled":true}}`, "key", ""},
		{"no private exponent", importBody(noD, nil), "needs `n`, `e`, `d`, `p` and `q`", "self-consistent"},
		{"no modulus", importBody(noN, nil), "needs `n`, `e`, `d`, `p` and `q`", "self-consistent"},
		{"modulus is not base64url", importBody(badB64, nil), "n", ""},
		{"EC with no private value", importBody(ecNoD, nil), "d", ""},
		{"EC point belongs to another key", importBody(ecWrongPoint, nil), "self-consistent", ""},
		{"not json", `{`, "body", ""},
	}
	for _, c := range cases {
		code, out, _ := call(t, srv, "PUT", "/keys/illegible?api-version=7.4", c.body)
		if code != 400 {
			t.Errorf("%s = %d, want 400 (%v)", c.name, code, out)
			continue
		}
		msg := mustJSON(out)
		if !strings.Contains(msg, c.says) {
			t.Errorf("%s: the refusal does not mention %q: %s", c.name, c.says, msg)
		}
		if c.notSays != "" && strings.Contains(msg, c.notSays) {
			t.Errorf("%s: the refusal blames %q instead of the missing field: %s", c.name, c.notSays, msg)
		}
	}
}

func mustEC(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// An RSA key whose d does not belong to its n is refused. Rebuilding one
// blindly gives a key that signs nothing anybody can verify, and the failure
// would surface at the first signature rather than at the import.
func TestAnInconsistentImportedKeyIsRefused(t *testing.T) {
	srv, _ := newTestVault(t)
	a, _ := rsa.GenerateKey(rand.Reader, 2048)
	b, _ := rsa.GenerateKey(rand.Reader, 2048)
	jwk := rsaJWK(a)
	jwk["d"] = b64u(b.D.Bytes()) // another key's private exponent
	code, out, _ := call(t, srv, "PUT", "/keys/mismatch?api-version=7.4", importBody(jwk, nil))
	if code != 400 {
		t.Fatalf("inconsistent import = %d: %v", code, out)
	}
	if msg := mustJSON(out); !strings.Contains(strings.ToLower(msg), "consistent") {
		t.Errorf("the refusal does not say the key is inconsistent: %s", msg)
	}
}

// key_ops follows the rule create already has: absent means the type's own
// capabilities, and an explicit empty list means none. Absent and `[]` are
// different statements.
func TestAnImportedKeysOpsFollowTheCreateRule(t *testing.T) {
	srv, h := newTestVault(t)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)

	code, _, _ := call(t, srv, "PUT", "/keys/opsabsent?api-version=7.4", importBody(rsaJWK(k), nil))
	if code != 200 {
		t.Fatalf("import = %d", code)
	}
	v := h.Store().Vault("kv-nimbus")
	if got := v.Key("opsabsent").Latest().Ops; len(got) != len(capableKeyOps("RSA")) {
		t.Errorf("absent key_ops gave %v, want the RSA capabilities %v", got, capableKeyOps("RSA"))
	}

	withOps := rsaJWK(k)
	withOps["key_ops"] = []string{}
	code, _, _ = call(t, srv, "PUT", "/keys/opsempty?api-version=7.4", importBody(withOps, nil))
	if code != 200 {
		t.Fatalf("import with [] = %d", code)
	}
	if got := v.Key("opsempty").Latest().Ops; len(got) != 0 {
		t.Errorf("an explicit empty key_ops gave %v, want none", got)
	}
}

// Attributes and tags ride along, exactly as they do on a create.
func TestAnImportCarriesItsAttributesAndTags(t *testing.T) {
	srv, h := newTestVault(t)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	body := importBody(rsaJWK(k), map[string]any{
		"attributes": map[string]any{"enabled": false, "exp": 2000000000},
		"tags":       map[string]string{"owner": "platform"},
	})
	code, out, _ := call(t, srv, "PUT", "/keys/attrs?api-version=7.4", body)
	if code != 200 {
		t.Fatalf("import = %d: %v", code, out)
	}
	ver := h.Store().Vault("kv-nimbus").Key("attrs").Latest()
	if ver.Enabled {
		t.Error("enabled:false was not applied")
	}
	if ver.Expires == nil || ver.Expires.Unix() != 2000000000 {
		t.Errorf("exp = %v, want 2000000000", ver.Expires)
	}
	if ver.Tags["owner"] != "platform" {
		t.Errorf("tags = %v", ver.Tags)
	}
}

// The name guards a create already enforces apply to an import, or a client
// could reach past them with the other verb -- a certificate's name has one
// owner, checked from both sides since 2026-12-13.
func TestImportRespectsTheNameGuards(t *testing.T) {
	srv, _ := newTestVault(t)
	code, out, _ := call(t, srv, "POST", "/certificates/cert1/create?api-version=7.4",
		`{"policy":{"issuer":{"name":"Self"},"x509_props":{"subject":"CN=a"}}}`)
	if code != 202 {
		t.Fatalf("certificate create = %d: %v", code, out)
	}
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	code, out, _ = call(t, srv, "PUT", "/keys/cert1?api-version=7.4", importBody(rsaJWK(k), nil))
	if code != 409 {
		t.Errorf("import over a certificate's name = %d, want 409: %v", code, out)
	}
}

// An imported key survives a reload with its private half intact, which is
// the only thing that makes an imported key worth importing.
func TestAnImportedKeySurvivesAReload(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(store)
	h.BaseURI = func(name string) string { return "https://" + name + ".vault.nimbus.localhost:4701/" }
	store.CreateVault("kv-nimbus")
	orig, _ := rsa.GenerateKey(rand.Reader, 2048)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/keys/persisted?api-version=7.4",
		strings.NewReader(importBody(rsaJWK(orig), nil)))
	req.Header.Set("Authorization", "Bearer t")
	h.Serve(rec, req, "kv-nimbus")
	if rec.Code != 200 {
		t.Fatalf("import = %d %s", rec.Code, rec.Body)
	}

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	ver := reloaded.Vault("kv-nimbus").Key("persisted").Latest()
	if ver == nil || ver.RSA == nil {
		t.Fatal("the imported key did not reload with its private half")
	}
	if ver.RSA.N.Cmp(orig.N) != 0 || ver.RSA.D.Cmp(orig.D) != 0 {
		t.Error("the reloaded key is not the key that was imported")
	}
}
