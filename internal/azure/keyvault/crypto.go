package keyvault

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"hash"
	"math/big"
	"net/http"
	"strings"
)

// The operations that make a key a key.
//
// Everything else in this package moves data about; this is the part where
// the vault DOES something with material it will not hand over. The private
// half is used here and never serialised, which is the property the whole
// service exists to provide.
//
// The full RSA set is implemented rather than just sign/verify, and the
// reason is a client-facing one: azurerm's azurerm_key_vault_key takes
// key_opts = ["sign","verify","wrapKey","unwrapKey","encrypt","decrypt"],
// which Nimbus stores and returns in the JWK's key_ops. A vault that
// advertises six capabilities and refuses four of them lies about itself --
// the same fault as a curated role that cannot do what its own description
// says. EC keys get sign and verify only, because elliptic curves do not
// encrypt; that is arithmetic, not a gap.
//
// An algorithm Nimbus cannot perform is REFUSED BY NAME. Quietly falling back
// to a default would produce a signature or ciphertext the client believes is
// something it is not, which is the worst outcome available here.

// capableKeyOps is what a key of this type can actually DO, and it is the
// default stored when a client creates a key without naming key_ops.
//
// It lives here, beside the operations themselves, because the set Nimbus
// ADVERTISES and the set it can PERFORM must not drift -- the comment above
// says a vault that advertises six capabilities and refuses four of them lies
// about itself, and two separate lists would eventually say different things.
// A test drives every operation this function names against the real crypto
// endpoints for both key types, so the two cannot disagree silently.
//
// WHY a default is needed at all is settled by a real client rather than by
// Microsoft's documentation. azure-keyvault-keys (inside az 2.90.0),
// crypto/_providers/local_provider.py, read 2026-12-09:
//
//	self._allowed_ops = frozenset(key.key_ops or [])
//	if operation not in self._allowed_ops:
//	    raise AzureError(f'This key does not allow the "{operation}" operation')
//
// An ABSENT key_ops becomes an empty set, which permits nothing -- so a key
// carrying none is unusable for every operation that client performs locally,
// whatever server it is talking to. Real Azure must therefore return a
// non-empty set for a key created without one, or `az keyvault key create`
// followed by `az keyvault key verify` would be broken for everybody.
// Measured against Nimbus with az 2.90.0 on 2026-12-09: with no --ops, sign
// succeeded (it needs the private half, so it goes to the server) and verify
// failed in the client with that exact error, while the same key created with
// `--ops sign verify` verified. So the symptom hides in the locally-performed
// operations and sign looks healthy.
//
// WHICH operations the default names is NIMBUS'S CHOICE, and nothing here
// should be read as Azure's documented behaviour. Checked 2026-12-09: the
// Create Key reference leaves key_ops' Required cell empty and states no
// default value, about-keys-details says only that operations "can" be
// restricted with key_ops, and no page gives a per-key-type table of
// permitted operations. The choice is "everything this key type can perform",
// which is the only set derivable from something checkable. As
// CORROBORATION rather than proof, it is also what azurerm's own
// azurerm_key_vault_key sends for an RSA key -- see createKey's measured
// body, which names exactly these six.
func capableKeyOps(kty string) []string {
	// Spelled as JWK spells them: camelCase wrapKey/unwrapKey, which is also
	// how JsonWebKeyOperation writes them (the crypto PATHS are lower case).
	switch strings.ToUpper(kty) {
	case "RSA", "RSA-HSM":
		return []string{"encrypt", "decrypt", "sign", "verify", "wrapKey", "unwrapKey"}
	case "EC", "EC-HSM":
		// Elliptic curves do not encrypt; that is arithmetic, not a gap.
		return []string{"sign", "verify"}
	}
	return nil
}

// isCryptoOp reports whether a trailing path segment is one of the verbs.
func isCryptoOp(op string) bool {
	switch op {
	case "sign", "verify", "encrypt", "decrypt", "wrapkey", "unwrapkey":
		return true
	}
	return false
}

// permitsOp reports whether a key version's key_ops allow the operation named
// by a crypto path segment, and it is checked by cryptoOp for all six
// operations in one place so none of them can be left unguarded.
//
// key_ops DECIDES, which it did not until 2026-12-11: measured with az 2.90.0,
// a key created with `--ops verify` answered `az keyvault key sign` with a
// signature, so the field was decorative for everything the server performs.
// Microsoft says the field restricts operations ("You can restrict any of the
// cryptographic operations on a per-key basis by using the key_ops property of
// the JWK object", azure/key-vault/keys/about-keys-details, read 2026-12-11)
// and does not say what the refusal looks like: the Sign, Encrypt and Decrypt
// references document only "Other Status Codes: KeyVaultError", and the
// common-error-codes page lists ten codes with no HTTP statuses and nothing
// about key operations. So the refusal is NIMBUS'S CHOICE: 403 Forbidden,
// the refusal this same function already gives a disabled key. It names the
// operation and the key_ops the key holds, so a client can tell the key's own
// restriction from a missing role.
//
// An EMPTY or ABSENT key_ops permits NOTHING. The two differ at create, where
// absent gets the type's capabilities (capableKeyOps), but not at use: an
// explicit [] is persisted with omitempty and reloads as nil after a --persist
// restart or a backup and restore, and the client's own oracle,
// `frozenset(key.key_ops or [])`, treats absent as the empty set too. Reading
// absent as "everything" would give a key deliberately restricted to nothing
// every operation after a restart. A key created before the defaults existed
// (2026-12-09) has none stored and is refused until its ops are set with
// `az keyvault key set-attributes --ops`.
//
// The path spells wrapkey and unwrapkey in lower case while key_ops is
// camelCase, so the comparison ignores case.
func permitsOp(ops []string, op string) bool {
	for _, o := range ops {
		if strings.EqualFold(o, op) {
			return true
		}
	}
	return false
}

// keyOpsName spells a crypto path segment as key_ops spells it.
func keyOpsName(op string) string {
	switch op {
	case "wrapkey":
		return "wrapKey"
	case "unwrapkey":
		return "unwrapKey"
	}
	return op
}

// cryptoOp performs one operation with a key.
func (h *Handler) cryptoOp(w http.ResponseWriter, r *http.Request, v *Vault, name, version, op string) string {
	k := v.Key(name)
	if k == nil {
		return h.keyNotFound(w, v, name)
	}
	ver := k.Version(version)
	if ver == nil {
		WriteError(w, 404, "KeyNotFound",
			"A key with (name/id) %s/%s was not found in this key vault.", name, version)
		return ""
	}
	if !ver.Enabled {
		WriteError(w, 403, "Forbidden", "Key %s is disabled.", name)
		return "key is disabled: " + name
	}
	if !permitsOp(ver.Ops, op) {
		WriteError(w, 403, "Forbidden", "Operation %q is not permitted on key %s: its key_ops are [%s].",
			keyOpsName(op), name, strings.Join(ver.Ops, " "))
		return "key_ops of " + name + " do not permit " + keyOpsName(op)
	}

	var req struct {
		Alg    string `json:"alg"`
		Value  string `json:"value"`
		Digest string `json:"digest"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		WriteError(w, 400, "BadParameter", "The request body is not a valid %s request: %v", op, err)
		return ""
	}
	if req.Alg == "" {
		WriteError(w, 400, "BadParameter", "A %s request must name an algorithm (alg).", op)
		return ""
	}

	// Azure's value fields are base64url, and `sign` is given a DIGEST that
	// the client has already computed -- not the message. Hashing it again
	// here would produce a signature that verifies against nothing.
	in, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(req.Value, "="))
	if err != nil {
		WriteError(w, 400, "BadParameter", "The value is not base64url: %v", err)
		return ""
	}
	id := h.keyID(v, k.Name, ver.Version)

	switch op {
	case "sign":
		sig, ref := signWith(ver, req.Alg, in)
		if ref != "" {
			WriteError(w, 400, "BadParameter", "%s", ref)
			return "unsupported sign algorithm: " + req.Alg
		}
		writeJSON(w, 200, map[string]any{"kid": id, "value": b64url(sig)})
		return "signed with key " + name

	case "verify":
		digest, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(req.Digest, "="))
		if err != nil {
			WriteError(w, 400, "BadParameter", "The digest is not base64url: %v", err)
			return ""
		}
		ok, ref := verifyWith(ver, req.Alg, digest, in)
		if ref != "" {
			WriteError(w, 400, "BadParameter", "%s", ref)
			return "unsupported verify algorithm: " + req.Alg
		}
		writeJSON(w, 200, map[string]any{"kid": id, "value": ok})
		return "verified with key " + name

	case "encrypt", "wrapkey":
		out, ref := encryptWith(ver, req.Alg, in)
		if ref != "" {
			WriteError(w, 400, "BadParameter", "%s", ref)
			return "unsupported encrypt algorithm: " + req.Alg
		}
		writeJSON(w, 200, map[string]any{"kid": id, "value": b64url(out)})
		return op + " with key " + name

	case "decrypt", "unwrapkey":
		out, ref := decryptWith(ver, req.Alg, in)
		if ref != "" {
			WriteError(w, 400, "BadParameter", "%s", ref)
			return "unsupported decrypt algorithm: " + req.Alg
		}
		writeJSON(w, 200, map[string]any{"kid": id, "value": b64url(out)})
		return op + " with key " + name
	}
	WriteError(w, 501, "NotSupported", "Nimbus does not implement the %q operation.", op)
	return "unimplemented crypto operation: " + op
}

// hashFor maps the algorithm suffix to its hash. Note there is no SHA-1
// option: Azure's RSNULL and the SHA-1 signing algorithms are deprecated and
// nothing current asks for them.
func hashFor(alg string) (crypto.Hash, hash.Hash, int) {
	switch {
	case strings.HasSuffix(alg, "256"):
		return crypto.SHA256, sha256.New(), sha256.Size
	case strings.HasSuffix(alg, "384"):
		return crypto.SHA384, sha512.New384(), sha512.Size384
	case strings.HasSuffix(alg, "512"):
		return crypto.SHA512, sha512.New(), sha512.Size
	}
	return 0, nil, 0
}

func signWith(ver *KeyVersion, alg string, digest []byte) ([]byte, string) {
	h, _, size := hashFor(alg)
	switch {
	case strings.HasPrefix(alg, "RS") && ver.RSA != nil:
		if h == 0 {
			return nil, "Unsupported signing algorithm " + alg + "."
		}
		if len(digest) != size {
			return nil, digestLenRef(alg, size, len(digest))
		}
		sig, err := rsa.SignPKCS1v15(rand.Reader, ver.RSA, h, digest)
		if err != nil {
			return nil, "Signing failed: " + err.Error()
		}
		return sig, ""

	case strings.HasPrefix(alg, "PS") && ver.RSA != nil:
		if h == 0 {
			return nil, "Unsupported signing algorithm " + alg + "."
		}
		if len(digest) != size {
			return nil, digestLenRef(alg, size, len(digest))
		}
		// JOSE's PS* uses a salt the length of the digest, not the default.
		sig, err := rsa.SignPSS(rand.Reader, ver.RSA, h, digest,
			&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: h})
		if err != nil {
			return nil, "Signing failed: " + err.Error()
		}
		return sig, ""

	case strings.HasPrefix(alg, "ES") && ver.EC != nil:
		if h == 0 {
			return nil, "Unsupported signing algorithm " + alg + "."
		}
		// JOSE wants the raw R||S pair, each padded to the curve width -- NOT
		// the ASN.1 DER that crypto/ecdsa.SignASN1 produces. A DER signature
		// here is the single easiest way to make something that looks right
		// and verifies nowhere.
		r, s, err := ecdsa.Sign(rand.Reader, ver.EC, digest)
		if err != nil {
			return nil, "Signing failed: " + err.Error()
		}
		n := (ver.EC.Curve.Params().BitSize + 7) / 8
		return append(padLeft(r.Bytes(), n), padLeft(s.Bytes(), n)...), ""
	}
	return nil, algMismatchRef(alg, ver, "signing")
}

func verifyWith(ver *KeyVersion, alg string, digest, sig []byte) (bool, string) {
	h, _, _ := hashFor(alg)
	switch {
	case strings.HasPrefix(alg, "RS") && ver.RSA != nil:
		if h == 0 {
			return false, "Unsupported verification algorithm " + alg + "."
		}
		return rsa.VerifyPKCS1v15(&ver.RSA.PublicKey, h, digest, sig) == nil, ""
	case strings.HasPrefix(alg, "PS") && ver.RSA != nil:
		if h == 0 {
			return false, "Unsupported verification algorithm " + alg + "."
		}
		return rsa.VerifyPSS(&ver.RSA.PublicKey, h, digest, sig,
			&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: h}) == nil, ""
	case strings.HasPrefix(alg, "ES") && ver.EC != nil:
		n := (ver.EC.Curve.Params().BitSize + 7) / 8
		if len(sig) != 2*n {
			return false, ""
		}
		r := new(big.Int).SetBytes(sig[:n])
		s := new(big.Int).SetBytes(sig[n:])
		return ecdsa.Verify(&ver.EC.PublicKey, digest, r, s), ""
	}
	return false, algMismatchRef(alg, ver, "verification")
}

func encryptWith(ver *KeyVersion, alg string, in []byte) ([]byte, string) {
	if ver.RSA == nil {
		return nil, algMismatchRef(alg, ver, "encryption")
	}
	switch strings.ToUpper(alg) {
	case "RSA1_5":
		out, err := rsa.EncryptPKCS1v15(rand.Reader, &ver.RSA.PublicKey, in)
		return out, errRef(err)
	case "RSA-OAEP":
		out, err := rsa.EncryptOAEP(sha1.New(), rand.Reader, &ver.RSA.PublicKey, in, nil)
		return out, errRef(err)
	case "RSA-OAEP-256":
		out, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, &ver.RSA.PublicKey, in, nil)
		return out, errRef(err)
	}
	return nil, "Unsupported encryption algorithm " + alg + "; Nimbus implements RSA1_5, RSA-OAEP and RSA-OAEP-256."
}

func decryptWith(ver *KeyVersion, alg string, in []byte) ([]byte, string) {
	if ver.RSA == nil {
		return nil, algMismatchRef(alg, ver, "decryption")
	}
	switch strings.ToUpper(alg) {
	case "RSA1_5":
		out, err := rsa.DecryptPKCS1v15(rand.Reader, ver.RSA, in)
		return out, errRef(err)
	case "RSA-OAEP":
		out, err := rsa.DecryptOAEP(sha1.New(), rand.Reader, ver.RSA, in, nil)
		return out, errRef(err)
	case "RSA-OAEP-256":
		out, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, ver.RSA, in, nil)
		return out, errRef(err)
	}
	return nil, "Unsupported decryption algorithm " + alg + "; Nimbus implements RSA1_5, RSA-OAEP and RSA-OAEP-256."
}

func errRef(err error) string {
	if err == nil {
		return ""
	}
	return "The operation failed: " + err.Error()
}

func digestLenRef(alg string, want, got int) string {
	return "Algorithm " + alg + " expects a " + itoa(want) + "-byte digest and the value is " +
		itoa(got) + " bytes. Note that `sign` takes a DIGEST the client has already computed, " +
		"not the message."
}

func algMismatchRef(alg string, ver *KeyVersion, what string) string {
	if ver.Kty == "EC" {
		return "Algorithm " + alg + " cannot be used for " + what + " with an EC key. Elliptic " +
			"curve keys sign and verify; they do not encrypt."
	}
	return "Algorithm " + alg + " cannot be used for " + what + " with an " + ver.Kty + " key."
}
