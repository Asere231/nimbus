package keyvault

import (
	"fmt"
	"strings"
	"testing"
)

// allSixOps is every operation an RSA key can perform, spelled as key_ops
// spells them.
var allSixOps = []string{"encrypt", "decrypt", "sign", "verify", "wrapKey", "unwrapKey"}

var rsaAlgFor = map[string]string{
	"sign": "RS256", "verify": "RS256",
	"encrypt": "RSA-OAEP-256", "decrypt": "RSA-OAEP-256",
	"wrapKey": "RSA-OAEP-256", "unwrapKey": "RSA-OAEP-256",
}

// A key's key_ops must DECIDE what the key can do, on the server, for every
// one of the six operations.
//
// Found during the Key Vault correctness trio (2026-12-09) and measured live
// with az 2.90.0 on 2026-12-11: a key created with `--ops verify` answered
// `az keyvault key sign` with a signature, because cryptoOp never read
// ver.Ops. Microsoft's pages state that key_ops restricts operations
// ("You can restrict any of the cryptographic operations on a per-key basis
// by using the key_ops property of the JWK object", about-keys-details, read
// 2026-12-11) and do not state the refusal, so its shape is Nimbus's choice:
// 403 Forbidden, the refusal the same function already gives a disabled key.
//
// Each case holds a key permitting every operation EXCEPT the one under test,
// so the setup an operation needs (a signature to verify, ciphertext to
// decrypt) is permitted on the same key, and only the operation itself is
// refused. A guard on any five would leave the sixth case red.
func TestEveryCryptoOperationIsRefusedWhenNotInKeyOps(t *testing.T) {
	srv, _ := newTestVault(t)
	for _, op := range allSixOps {
		var allowed []string
		for _, o := range allSixOps {
			if o != op {
				allowed = append(allowed, o)
			}
		}
		name := "no-" + strings.ToLower(op)
		mustCreateKey(t, srv, name,
			fmt.Sprintf(`{"kty":"RSA","key_size":2048,"key_ops":%s}`, mustJSON(allowed)))

		code, out := performOp(t, srv, name, op, rsaAlgFor[op])
		assertKeyOpsRefusal(t, code, out, op, name)
	}
}

// An EMPTY key_ops permits nothing, and so does an ABSENT one.
//
// Absent and empty are different statements at CREATE, where absent gets the
// type's capabilities (keyops_test.go). At USE they are the same thing,
// because an explicit `[]` is persisted with omitempty and comes back nil
// after a --persist restart or a backup and restore -- and the oracle agrees:
// azure-keyvault-keys' local provider computes
// `frozenset(key.key_ops or [])`, so absent permits nothing in the client.
// Treating absent as "everything" would give a key deliberately restricted to
// nothing every operation after a restart.
func TestAKeyWithNoKeyOpsPermitsNothing(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateKey(t, srv, "empty", `{"kty":"RSA","key_size":2048,"key_ops":[]}`)

	// A key with NO key_ops stored at all, as one created before the defaults
	// existed, or an empty list reloaded from disk, would be.
	v := h.Store().Vault("kv-nimbus")
	if _, err := v.CreateKey("absent", "RSA", "", 2048, nil, nil, Attributes{}); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"empty", "absent"} {
		for _, op := range allSixOps {
			body := fmt.Sprintf(`{"alg":%q,"value":"bmltYnVz","digest":"bmltYnVz"}`, rsaAlgFor[op])
			code, out := callOp(t, srv, name, op, body)
			assertKeyOpsRefusal(t, code, out, op, name)
		}
	}
}

func assertKeyOpsRefusal(t *testing.T, code int, out map[string]any, op, name string) {
	t.Helper()
	errObj, _ := out["error"].(map[string]any)
	msg, _ := errObj["message"].(string)
	if code != 403 || errObj["code"] != "Forbidden" {
		t.Errorf("%s on key %s outside its key_ops answered %d %v, want 403 Forbidden", op, name, code, out)
		return
	}
	if !strings.Contains(msg, fmt.Sprintf("%q", op)) || !strings.Contains(msg, "key_ops") {
		t.Errorf("%s on key %s: the refusal must name the operation and key_ops, got %q", op, name, msg)
	}
}
