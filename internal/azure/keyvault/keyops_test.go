package keyvault

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

// A key created with NO key_ops must come back with the operations its type
// can actually perform, because an ABSENT key_ops allows NOTHING in the real
// client.
//
// The oracle is azure-keyvault-keys (inside az 2.90.0),
// crypto/_providers/local_provider.py, read 2026-12-09:
//
//	self._allowed_ops = frozenset(key.key_ops or [])
//	...
//	if operation not in self._allowed_ops:
//	    raise AzureError(f'This key does not allow the "{operation}" operation')
//
// `key.key_ops or []` makes an absent list an EMPTY set, which permits
// nothing -- so a key carrying no key_ops cannot be used for any operation
// the client performs locally, against any server. Measured against Nimbus
// with az 2.90.0 on 2026-12-09, with a control:
//
//	create with no --ops   -> sign OK (remote, needs the private half)
//	                       -> verify FAILS: AzureError: This key does not
//	                          allow the "KeyOperation.verify" operation
//	create --ops sign verify -> sign OK, verify OK (true)
//
// Note which half fails: sign needs the private key so it goes to the server,
// while verify only needs the public half and is done IN the client, where
// the gate is. So the symptom is confined to the locally-performed operations
// (verify, encrypt, wrapKey) and sign looks fine, which is what made this
// easy to miss.
//
// What the defaults ARE is Nimbus's choice and is labelled as such: no
// Microsoft page states a default for an omitted key_ops. Checked on
// 2026-12-09: the Create Key reference (rest/api/keyvault/keys/create-key)
// leaves key_ops' Required cell empty and gives no default value, and
// azure/key-vault/keys/about-keys-details says only that operations "can" be
// restricted with key_ops. There is no per-key-type table of permitted
// operations anywhere in those pages.
func TestAKeyCreatedWithNoOpsGetsItsTypesCapabilities(t *testing.T) {
	srv, _ := newTestVault(t)

	for _, tc := range []struct {
		name string
		body string
		want []string
	}{
		{"rsa", `{"kty":"RSA","key_size":2048}`,
			[]string{"decrypt", "encrypt", "sign", "unwrapKey", "verify", "wrapKey"}},
		{"ec", `{"kty":"EC","crv":"P-256"}`,
			[]string{"sign", "verify"}},
	} {
		bundle := mustCreateKey(t, srv, tc.name, tc.body)
		got := opsOf(t, bundle)
		if mustJSON(got) != mustJSON(tc.want) {
			t.Errorf("%s key created with no key_ops: key_ops = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// An EXPLICIT key_ops is never widened. A client that names two operations
// has restricted the key on purpose, which is the whole point of the field.
func TestAnExplicitKeyOpsIsNotWidened(t *testing.T) {
	srv, _ := newTestVault(t)
	bundle := mustCreateKey(t, srv, "narrow",
		`{"kty":"RSA","key_size":2048,"key_ops":["sign","verify"]}`)
	if got := opsOf(t, bundle); mustJSON(got) != mustJSON([]string{"sign", "verify"}) {
		t.Errorf("explicit key_ops came back as %v, want [sign verify]", got)
	}
}

// An explicitly EMPTY key_ops is honoured as empty, not defaulted.
//
// Absent and empty are different statements: absent is "I did not say", which
// is what `az keyvault key create` sends with no --ops, and `[]` is "no
// operations", which is what `--ops` with no values after it sends (its
// nargs='*' yields an empty list). Defaulting the explicit empty case would
// overrule a client that said what it wanted -- the same distinction a
// Lambda's reserved concurrency needs between unset and zero.
func TestAnExplicitlyEmptyKeyOpsIsHonoured(t *testing.T) {
	srv, _ := newTestVault(t)
	bundle := mustCreateKey(t, srv, "none", `{"kty":"RSA","key_size":2048,"key_ops":[]}`)
	key, _ := bundle["key"].(map[string]any)
	if _, present := key["key_ops"]; present {
		t.Errorf("an explicitly empty key_ops was defaulted to %v", key["key_ops"])
	}
}

// The advertised set must be exactly the PERFORMABLE set, which is what makes
// sharing one capability function with crypto.go load-bearing rather than
// tidy: crypto.go's own comment says a vault that advertises six capabilities
// and refuses four of them lies about itself. So every operation the default
// names is driven against the real crypto endpoints here, and an operation
// the key type cannot do must not be named.
func TestTheDefaultOpsAreExactlyWhatTheKeyCanPerform(t *testing.T) {
	srv, _ := newTestVault(t)

	// alg per operation, for each key type that can do it.
	algs := map[string]map[string]string{
		"rsa": {
			"sign": "RS256", "verify": "RS256",
			"encrypt": "RSA-OAEP-256", "decrypt": "RSA-OAEP-256",
			"wrapKey": "RSA-OAEP-256", "unwrapKey": "RSA-OAEP-256",
		},
		"ec": {"sign": "ES256", "verify": "ES256"},
	}

	for _, tc := range []struct{ name, body string }{
		{"rsa", `{"kty":"RSA","key_size":2048}`},
		{"ec", `{"kty":"EC","crv":"P-256"}`},
	} {
		bundle := mustCreateKey(t, srv, tc.name, tc.body)
		ops := opsOf(t, bundle)
		if len(ops) == 0 {
			t.Fatalf("%s: no default key_ops to check", tc.name)
		}
		for _, op := range ops {
			alg, known := algs[tc.name][op]
			if !known {
				t.Errorf("%s key advertises %q, which this key type cannot perform", tc.name, op)
				continue
			}
			if code, out := performOp(t, srv, tc.name, op, alg); code != 200 {
				t.Errorf("%s key advertises %q but performing it answered %d: %v",
					tc.name, op, code, out)
			}
		}
	}
}

// performOp drives one crypto endpoint with a value that suits it.
func performOp(t *testing.T, srv *httptest.Server, name, op, alg string) (int, map[string]any) {
	t.Helper()
	digest := sha256.Sum256([]byte("nimbus"))
	value := base64.RawURLEncoding.EncodeToString(digest[:])
	body := fmt.Sprintf(`{"alg":%q,"value":%q}`, alg, value)
	switch op {
	case "verify":
		// Verify needs a real signature over the digest, so sign first.
		code, out := callOp(t, srv, name, "sign", body)
		if code != 200 {
			t.Fatalf("signing before verify: %d %v", code, out)
		}
		sig, _ := out["value"].(string)
		body = fmt.Sprintf(`{"alg":%q,"digest":%q,"value":%q}`, alg, value, sig)
	case "decrypt", "unwrapKey":
		// And decrypting needs real ciphertext, for the same reason: handing
		// these a digest tests nothing but rsa's own error path.
		wrap := "encrypt"
		if op == "unwrapKey" {
			wrap = "wrapKey"
		}
		code, out := callOp(t, srv, name, wrap, body)
		if code != 200 {
			t.Fatalf("%s before %s: %d %v", wrap, op, code, out)
		}
		ct, _ := out["value"].(string)
		body = fmt.Sprintf(`{"alg":%q,"value":%q}`, alg, ct)
	}
	return callOp(t, srv, name, op, body)
}

// callOp posts to a key's crypto endpoint. Azure spells the path in lower
// case (wrapkey, not wrapKey) while the key_ops value is camelCase.
func callOp(t *testing.T, srv *httptest.Server, name, op, body string) (int, map[string]any) {
	t.Helper()
	code, out, _ := call(t, srv, "POST",
		"/keys/"+name+"/"+strings.ToLower(op)+"?api-version=7.4", body)
	return code, out
}

func opsOf(t *testing.T, bundle map[string]any) []string {
	t.Helper()
	key, ok := bundle["key"].(map[string]any)
	if !ok {
		t.Fatalf("bundle has no key object: %v", bundle)
	}
	raw, _ := key["key_ops"].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, _ := v.(string)
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
