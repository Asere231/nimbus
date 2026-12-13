package keyvault

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// A certificate holds its name against a standalone key or secret.
//
// A certificate is three objects under one name: creating it also creates an
// addressable key and secret with that name, which Key Vault MANAGES. So the
// name is already in use, and a plain `secret set` or `key create` under it
// is not a new object -- it adds an UNMANAGED version to a managed one.
//
// Measured against Nimbus with az 2.90.0 on 2026-12-09, before this guard,
// and the harm is worse than a collision:
//
//	az keyvault secret set -n cert1 --value hijacked   -> 200, managed: false
//	az keyvault secret show -n cert1                   -> value: "hijacked",
//	                                                      contentType: null
//
// The PKCS#12 bundle disappeared from the UNVERSIONED read, which is how a
// client loads a certificate's private key -- so the vault handed back
// arbitrary data where a TLS certificate was expected, with nothing failing.
// `key create -n cert1` likewise added an unmanaged key version. The damage
// is bounded, which is what makes this a targeted guard rather than a broad
// change: the certificate itself, its kid and sid, and `az keyvault
// certificate download` were all intact, so a client following sid was fine.
//
// BOTH THE REFUSAL AND ITS CODE ARE NIMBUS'S CHOICES. No Microsoft page
// states either. Checked 2026-12-09: about-certificates and
// about-keys-secrets-certificates say an "addressable key and secret are also
// created with the same name" and that an object-name "must be unique within
// a key vault" -- unqualified by object type -- but neither says a standalone
// create under a certificate's name is refused. The common-error-codes page
// documents ten codes with NO HTTP statuses and nothing about managed objects
// or name clashes (its ConflictError is about concurrent operations on one
// item). 409 Conflict is chosen because the key create path ALREADY answers
// 409 Conflict for its neighbouring case, a name held by a soft-deleted key,
// so this is consistent with Nimbus's own vocabulary rather than freshly
// invented. Refusing is also the safe direction: if real Azure permits this,
// Nimbus refuses something that works there, where the reverse would be
// works-locally-fails-in-production.
func TestACertificatesNameIsHeldAgainstAKeyOrSecret(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web.nimbus.localhost"))

	for _, tc := range []struct{ what, method, path, body string }{
		{"secret set", "PUT", "/secrets/web?api-version=7.4", `{"value":"hijacked"}`},
		{"key create", "POST", "/keys/web/create?api-version=7.4", `{"kty":"RSA","key_size":2048}`},
	} {
		code, out, _ := call(t, srv, tc.method, tc.path, tc.body)
		if code != 409 {
			t.Errorf("%s on a certificate's name = %d, want 409: %v", tc.what, code, out)
			continue
		}
		if got := codeOf(out); got != "Conflict" {
			t.Errorf("%s refused with code %q, want Conflict", tc.what, got)
		}
		// The message has to name the certificate, or somebody reads it as a
		// complaint about the key or secret they were creating.
		if msg := errMessage(out); !strings.Contains(strings.ToLower(msg), "certificate") {
			t.Errorf("%s refusal does not mention a certificate: %q", tc.what, msg)
		}
	}
}

// The harm the guard exists to prevent: the certificate's secret still
// returns the PKCS#12 bundle afterwards.
func TestACertificatesSecretCannotBeShadowed(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web.nimbus.localhost"))

	before := secretValue(t, srv, "web")
	if code, out, _ := call(t, srv, "PUT", "/secrets/web?api-version=7.4", `{"value":"hijacked"}`); code != 409 {
		t.Fatalf("the shadowing write was allowed: %d %v", code, out)
	}
	after := secretValue(t, srv, "web")
	if after != before {
		t.Errorf("the certificate's secret changed:\n before %.40q\n after  %.40q", before, after)
	}
	if after == "hijacked" {
		t.Error("the certificate's secret was replaced by the plain value")
	}
}

// A certificate's own create still makes its managed key and secret.
func TestTheGuardDoesNotBlockACertificatesOwnKeyAndSecret(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web.nimbus.localhost"))

	for _, path := range []string{"/keys/web?api-version=7.4", "/secrets/web?api-version=7.4"} {
		code, out, _ := call(t, srv, "GET", path, "")
		if code != 200 {
			t.Errorf("GET %s after creating the certificate = %d: %v", path, code, out)
		}
		if out["managed"] != true {
			t.Errorf("GET %s: managed = %v, want true", path, out["managed"])
		}
	}
}

// The same clash from the other side. Measured with az 2.90.0 on 2026-12-13:
// `certificate create` over a plain secret's name, and over a plain key's,
// both answered "completed". The plain key and secret then had two versions
// each, the newest the certificate's, so an unversioned read of somebody's
// secret returned a PFX and their key had lost four of its six operations.
func TestACertificateIsNotCreatedOverAPlainKeyOrSecret(t *testing.T) {
	const key, secret = `{"kty":"RSA","key_size":2048}`, `{"value":"mine"}`
	for _, tc := range []struct {
		name, method, path, body string
		deleted                  bool
		kind, says               string
	}{
		{"a live key", "POST", "/keys/web/create", key, false, "keys", "a key of that name already exists"},
		{"a deleted key", "POST", "/keys/web/create", key, true, "keys", "a key of that name is deleted"},
		{"a live secret", "PUT", "/secrets/web", secret, false, "secrets", "a secret of that name already exists"},
		{"a deleted secret", "PUT", "/secrets/web", secret, true, "secrets", "a secret of that name is deleted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, h := newTestVault(t)
			if code, out, _ := call(t, srv, tc.method, tc.path+"?api-version=7.4", tc.body); code != 200 {
				t.Fatalf("create = %d: %v", code, out)
			}
			read := "/" + tc.kind + "/web?api-version=7.4"
			if tc.deleted {
				if code, out, _ := call(t, srv, "DELETE", read, ""); code != 200 {
					t.Fatalf("delete = %d: %v", code, out)
				}
				read = "/deleted" + tc.kind + "/web?api-version=7.4"
			}
			_, before, _ := call(t, srv, "GET", read, "")

			code, out, _ := call(t, srv, "POST", "/certificates/web/create?api-version=7.4",
				selfSignedPolicy("CN=web"))
			if code != 409 || codeOf(out) != "Conflict" || !strings.Contains(errMessage(out), tc.says) {
				t.Fatalf("certificate over %s = %d %v, want 409 Conflict saying %q", tc.name, code, out, tc.says)
			}
			// Nothing was made, and nothing that was there changed.
			_, after, _ := call(t, srv, "GET", read, "")
			if mustJSON(after) != mustJSON(before) {
				t.Errorf("it changed:\n  before %s\n  after  %s", mustJSON(before), mustJSON(after))
			}
			v := h.Store().Vault("kv-nimbus")
			if n := len(v.Certs) + len(v.Keys) + len(v.Secrets) + len(v.DeletedKeys) + len(v.Deleted); n != 1 {
				t.Errorf("the vault holds %d objects after the refusal, want the 1 it had", n)
			}
		})
	}
}

// A live certificate takes a new version, which is the case the guard must
// let through -- unless one of its halves is in the recycle bin, where the
// new version would start a second key under a name a recover puts back.
func TestANewCertificateVersionNeedsBothHalvesLive(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=one"))
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=two"))
	v := h.Store().Vault("kv-nimbus")
	if n := len(v.Certificate("web").Versions); n != 2 {
		t.Fatalf("a second create left %d versions, want 2", n)
	}
	for _, kind := range []string{"keys", "secrets"} {
		call(t, srv, "DELETE", "/"+kind+"/web?api-version=7.4", "")
		code, out, _ := call(t, srv, "POST", "/certificates/web/create?api-version=7.4", selfSignedPolicy("CN=three"))
		if want := "a " + strings.TrimSuffix(kind, "s") + " of that name is deleted"; code != 409 || !strings.Contains(errMessage(out), want) {
			t.Errorf("create with the certificate's %s deleted = %d %v, want 409 saying %q", kind, code, out, want)
		}
		call(t, srv, "POST", "/deleted"+kind+"/web/recover?api-version=7.4", "")
	}
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=three"))
}

// Two first creates of one name race, and both are the certificate's: neither
// may take the other's half-made key for somebody's plain one.
func TestConcurrentCreatesOfOneCertificateBothSucceed(t *testing.T) {
	srv, h := newTestVault(t)
	// With a directory, because saving a vault reads it too.
	if err := h.Store().Persist(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	const n = 8
	codes := make(chan int, n)
	for i := 0; i < n; i++ {
		go func() {
			code, _, _ := call(t, srv, "POST", "/certificates/web/create?api-version=7.4", selfSignedPolicy("CN=web"))
			call(t, srv, "GET", "/certificates?api-version=7.4", "")
			codes <- code
		}()
	}
	for i := 0; i < n; i++ {
		if code := <-codes; code != 202 {
			t.Errorf("a concurrent create = %d, want 202", code)
		}
	}
	v := h.Store().Vault("kv-nimbus")
	if c, k, s := len(v.Certificate("web").Versions), len(v.Key("web").Versions), len(v.Secret("web").Versions); c != n || k != n || s != n {
		t.Errorf("%d certificate, %d key and %d secret versions, want %d of each", c, k, s, n)
	}
}

// A free name is unaffected, which is the control: without it the guard
// could refuse everything and the refusal tests would still pass.
func TestAFreeNameIsStillUsableForAKeyAndASecret(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web.nimbus.localhost"))

	mustCreateKey(t, srv, "other", `{"kty":"RSA","key_size":2048}`)
	if code, out, _ := call(t, srv, "PUT", "/secrets/elsewhere?api-version=7.4", `{"value":"v"}`); code != 200 {
		t.Errorf("setting a secret under a free name = %d: %v", code, out)
	}
}

// secretValue reads a secret's unversioned value, which is the read a client
// uses to load a certificate's private key.
func secretValue(t *testing.T, srv *httptest.Server, name string) string {
	t.Helper()
	code, out, _ := call(t, srv, "GET", "/secrets/"+name+"?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("GET secret %s = %d: %v", name, code, out)
	}
	v, _ := out["value"].(string)
	return v
}

func codeOf(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}
