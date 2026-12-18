package keyvault

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"
)

// IMPORT: `PUT /keys/{name}`, which carries the key material in the body.
//
// Nimbus refused this until 2026-12-15 under a comment saying importing meant
// parsing PEM and PKCS#12, "and the latter is not comfortably stdlib-only".
// That reason was wrong, and reading one file settled it: `az keyvault key
// import` parses the PEM ITSELF. azure-cli 2.90.0's
// `command_modules/keyvault/custom.py` `import_key` calls
// `load_pem_private_key` and then `_private_rsa_key_to_jwk` or
// `_private_ec_key_to_jwk`, so what reaches the vault is a plain JWK of
// base64url big-endian integers -- RSA n, e, d, p, q, dp, dq, qi, or EC crv,
// x, y, d. Nimbus never sees a PEM. The standard library assembles both.
//
// Microsoft's Import Key reference (read 2026-12-15) gives the body as `key`
// (required) with optional `Hsm`, `attributes`, `release_policy` and `tags`,
// and success as 200 -- NOT the 201 a create-shaped guess would use. The
// permission is `Microsoft.KeyVault/vaults/keys/import/action`, a DataAction,
// which `DataActions` has returned for this path since before it was served.
//
// The reference states no error code or status for a key type the vault
// cannot hold, so every refusal here is Nimbus's choice. They are all 400
// `BadParameter`, which is what the create path already answers for the same
// questions -- and they reuse `normaliseKeyType` and `curveFor` so the two
// paths cannot drift about which types and curves exist.

// importedJWK is the JsonWebKey as a client sends it on an import. Only the
// fields Nimbus acts on are named; `kid`, `key_hsm` and the rest are read
// where they decide something and otherwise ignored.
type importedJWK struct {
	Kty    string   `json:"kty"`
	Crv    string   `json:"crv"`
	KeyOps []string `json:"key_ops"`

	// RSA
	N  string `json:"n"`
	E  string `json:"e"`
	D  string `json:"d"`
	P  string `json:"p"`
	Q  string `json:"q"`
	DP string `json:"dp"`
	DQ string `json:"dq"`
	QI string `json:"qi"`

	// EC
	X string `json:"x"`
	Y string `json:"y"`

	// Symmetric, and the BYOK blob. Neither can be held here; both are
	// refused by name rather than ignored, because a body carrying one has
	// asked for something Nimbus cannot do.
	K      string `json:"k"`
	KeyHSM string `json:"key_hsm"`
}

func (h *Handler) importKey(w http.ResponseWriter, r *http.Request, v *Vault, name string) string {
	if !validSecretName(name) {
		WriteError(w, 400, "BadParameter",
			"The key name %q is invalid: 1 to 127 characters, letters, digits and dashes only.", name)
		return ""
	}
	var req struct {
		Key        *importedJWK      `json:"key"`
		Tags       map[string]string `json:"tags"`
		Attributes *struct {
			Enabled *bool  `json:"enabled"`
			NBF     *int64 `json:"nbf"`
			Exp     *int64 `json:"exp"`
		} `json:"attributes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		WriteError(w, 400, "BadParameter", "The request body is not a valid key import: %v", err)
		return ""
	}
	if req.Key == nil {
		WriteError(w, 400, "BadParameter",
			"An import needs a `key` object carrying the JSON web key; this body has none.")
		return "key import with no key"
	}

	// The same guards a create has. A certificate's name has one owner,
	// checked from both sides, and the other verb must not reach past them.
	if v.DeletedKey(name) != nil {
		WriteError(w, 409, "Conflict",
			"Key %s is currently in a deleted but recoverable state; recover or purge it first.", name)
		return "name held by a deleted key: " + name
	}
	if h.certificateHoldsName(w, v, "key", name) {
		return "name held by a certificate: " + name
	}

	ver, ref := keyFromJWK(req.Key)
	if ref != "" {
		WriteError(w, 400, "BadParameter", "%s", ref)
		return "unsupported key import: " + ref
	}

	// Absent key_ops gets the type's capabilities and an explicit `[]` gets
	// none: absent is "I did not say" and `[]` is "no operations", the
	// unset/zero distinction the create path already keeps.
	ver.Ops = req.Key.KeyOps
	if ver.Ops == nil {
		ver.Ops = capableKeyOps(ver.Kty)
	}
	ver.Tags = req.Tags
	ver.Version = newVersion()
	ver.Enabled = true
	ver.Created = time.Now().UTC()
	ver.Updated = ver.Created
	if req.Attributes != nil {
		applyAttrs(ver, Attributes{
			Enabled:   req.Attributes.Enabled,
			NotBefore: unixPtr(req.Attributes.NBF),
			Expires:   unixPtr(req.Attributes.Exp),
		})
	}

	v.AddKeyVersion(name, ver)
	h.store.Save(v)
	h.store.keyVersionEvent(v, name, ver)
	writeJSON(w, 200, h.keyBundleJSON(v, v.Key(name), ver))
	return "imported key " + name
}

// keyFromJWK rebuilds a private key from the JWK a client sent, or returns
// the reason it cannot. The version it returns carries only the material and
// its type; the caller fills in everything else.
func keyFromJWK(j *importedJWK) (*KeyVersion, string) {
	if j.KeyHSM != "" {
		return nil, "This import carries a `key_hsm` blob, which is BYOK: a key wrapped for a " +
			"Managed HSM to unwrap. Nimbus holds no HSM and cannot unwrap it. Import a PEM " +
			"private key instead (`az keyvault key import --pem-file`)."
	}
	if j.K != "" {
		return nil, "This import carries a symmetric key (`k`). A standard vault holds no " +
			"symmetric keys; `oct` needs a Managed HSM, which Nimbus does not emulate."
	}

	// normaliseKeyType decides which types and curves exist, so import and
	// create cannot disagree about them. The size comes from the modulus the
	// client sent rather than from the request, so it is passed in.
	size := 0
	if strings.EqualFold(j.Kty, "RSA") {
		n, err := jwkInt(j.N)
		if err != nil {
			return nil, "The RSA modulus `n` is not a base64url integer: " + err.Error()
		}
		size = n.BitLen()
	}
	kty, curve, _, ref := normaliseKeyType(j.Kty, j.Crv, size)
	if ref != "" {
		return nil, ref
	}

	switch kty {
	case "RSA":
		return rsaFromImportedJWK(j)
	case "EC":
		return ecFromImportedJWK(j, curve)
	}
	return nil, "Unknown key type " + j.Kty + "."
}

func rsaFromImportedJWK(j *importedJWK) (*KeyVersion, string) {
	n, err := jwkInt(j.N)
	if err != nil {
		return nil, "The RSA modulus `n` is not a base64url integer: " + err.Error()
	}
	e, err := jwkInt(j.E)
	if err != nil {
		return nil, "The RSA exponent `e` is not a base64url integer: " + err.Error()
	}
	d, err := jwkInt(j.D)
	if err != nil {
		return nil, "The RSA private exponent `d` is not a base64url integer: " + err.Error()
	}
	p, err := jwkInt(j.P)
	if err != nil {
		return nil, "The RSA prime `p` is not a base64url integer: " + err.Error()
	}
	q, err := jwkInt(j.Q)
	if err != nil {
		return nil, "The RSA prime `q` is not a base64url integer: " + err.Error()
	}
	if n.Sign() == 0 || e.Sign() == 0 || d.Sign() == 0 || p.Sign() == 0 || q.Sign() == 0 {
		return nil, "An RSA import needs `n`, `e`, `d`, `p` and `q`; this key is missing at least one."
	}
	if !e.IsInt64() || e.Int64() > 1<<31 {
		return nil, "The RSA exponent `e` is too large to be a public exponent."
	}

	k := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: n, E: int(e.Int64())},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	// Precompute fills dp, dq and qi. The client sends them too, and they
	// are DERIVED rather than trusted: a client whose precomputed values
	// disagree with its own primes would otherwise produce signatures that
	// verify nowhere, with nothing failing at the import.
	k.Precompute()
	if err := k.Validate(); err != nil {
		return nil, "The imported RSA key is not self-consistent (`d`, `p` and `q` do not " +
			"belong to `n`): " + err.Error()
	}
	return &KeyVersion{Kty: "RSA", RSA: k}, ""
}

func ecFromImportedJWK(j *importedJWK, curve string) (*KeyVersion, string) {
	c, err := curveFor(curve)
	if err != nil {
		return nil, err.Error()
	}
	d, err := jwkInt(j.D)
	if err != nil {
		return nil, "The EC private value `d` is not a base64url integer: " + err.Error()
	}
	if d.Sign() == 0 {
		return nil, "An EC import needs a private value `d`; this key has none."
	}
	if d.Cmp(c.Params().N) >= 0 {
		return nil, "The EC private value `d` is not on curve " + curve + "."
	}

	// The public point is COMPUTED from the private value rather than taken
	// from `x` and `y`. A client that sent a point belonging to a different
	// key would otherwise have the vault publish one public key and sign with
	// another, which no client could detect until a signature failed.
	x, y := c.ScalarBaseMult(d.Bytes())
	k := &ecdsa.PrivateKey{PublicKey: ecdsa.PublicKey{Curve: c, X: x, Y: y}, D: d}
	if sent, ok := ecPointSent(j); ok && (sent.X.Cmp(x) != 0 || sent.Y.Cmp(y) != 0) {
		return nil, "The imported EC key is not self-consistent: `x` and `y` are not the public " +
			"point of `d` on curve " + curve + "."
	}
	return &KeyVersion{Kty: "EC", Curve: curve, EC: k}, ""
}

// ecPointSent reads x and y when both are present, so they can be checked
// against the point d really has. A client may legitimately send neither.
func ecPointSent(j *importedJWK) (*ecdsa.PublicKey, bool) {
	if j.X == "" || j.Y == "" {
		return nil, false
	}
	x, errX := jwkInt(j.X)
	y, errY := jwkInt(j.Y)
	if errX != nil || errY != nil {
		return nil, false
	}
	return &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, true
}

// jwkInt decodes one base64url big-endian integer. The SDK writes these
// UNPADDED (its `serialize_base64` strips `=`), and its own deserializer
// re-pads on the way in, so padding is tolerated here for the same reason a
// backup blob tolerates it: what a client sends and what it accepts differ.
func jwkInt(s string) (*big.Int, error) {
	if s == "" {
		return new(big.Int), nil
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		return nil, fmt.Errorf("%q is not base64url", s)
	}
	return new(big.Int).SetBytes(b), nil
}
