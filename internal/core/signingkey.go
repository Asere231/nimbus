package core

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// The service-account signing key: the one key in Nimbus whose signature
// genuinely decides something.
//
// Every other credential here is taken on faith -- `internal/aws/sigv4.go`
// says so plainly: "the signature is the routing table", because a local
// emulator rejecting a SigV4 signature could only ever be reporting a
// clock skew. A service-account token is different. IRSA's whole claim is
// that a pod's identity cannot be forged, and the only thing standing
// behind that is this key: k3s signs projected tokens with the private
// half, Nimbus publishes the public half as a JWKS, and
// AssumeRoleWithWebIdentity verifies against it.
//
// RSA rather than the P-256 the certificates use. JWKS and the JOSE
// `RS256` algorithm are what every Kubernetes OIDC consumer expects, and
// an EC key would mean `ES256` and a JWK shape fewer things read. The
// Key Vault work in Milestone 23 already proved both shapes in this
// codebase; this picks the one the ecosystem assumes.

// SigningKey is the key pair, and where its halves live on disk.
type SigningKey struct {
	// Private is a PKCS#8 PEM file. k3s is given this path with
	// --service-account-signing-key-file, which it reads AT STARTUP --
	// so it has to exist before the container does, the same rule the
	// token webhook's kubeconfig taught.
	Private string
	// Public is a PKIX PEM file, for --service-account-key-file.
	Public string

	key *rsa.PrivateKey
}

// EnsureSigningKey loads the key pair from dir, creating it if it is not
// there. Stable across restarts, because a token signed before a restart
// must still verify after one -- and because the OIDC provider resource a
// client created records a thumbprint of what it saw.
func EnsureSigningKey(dir string) (*SigningKey, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &SigningKey{
		Private: filepath.Join(dir, "sa-signer-key.pem"),
		Public:  filepath.Join(dir, "sa-signer.pub.pem"),
	}
	if key, err := loadSigningKey(s.Private); err == nil {
		s.key = key
		return s, nil
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generating the service-account signing key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	// 0600: this is the one file in the data directory that is a secret
	// in the ordinary sense. Anything holding it can mint a pod identity.
	if err := os.WriteFile(s.Private, pem.EncodeToMemory(
		&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return nil, err
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(s.Public, pem.EncodeToMemory(
		&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o644); err != nil {
		return nil, err
	}
	s.key = key
	return s, nil
}

func loadSigningKey(path string) (*rsa.PrivateKey, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(body)
	if block == nil {
		return nil, fmt.Errorf("%s is not a PEM file", path)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s does not hold an RSA key", path)
	}
	return key, nil
}

// Public key material, for the JWKS and for verification.
func (s *SigningKey) RSAPublicKey() *rsa.PublicKey { return &s.key.PublicKey }

// SignRS256 signs data with the private half, the way JOSE's RS256 does:
// SHA-256, then PKCS#1 v1.5.
//
// A method rather than an accessor for the key, so the private half never
// leaves this package. Callers want a signature, not a key -- GCP's ID
// tokens are the first thing Nimbus itself signs with this, where k3s
// signs service-account tokens with the file on disk.
func (s *SigningKey) SignRS256(data []byte) ([]byte, error) {
	sum := sha256.Sum256(data)
	return rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
}

// Derive gives a caller a secret of its own, derived from this key.
//
// A caller that needs a per-install secret -- Key Vault's backup sealing is
// the first -- can have one without the key leaving this package, and
// without inventing a second thing to persist: the signing key already
// lives in --home, so a derived secret is stable across restarts even
// WITHOUT --persist, and two Nimbus installs necessarily derive different
// ones.
//
// It must involve the PRIVATE half, which is the point worth stating:
// JWKS serves RSAPublicKey(), so a derivation from the public key would be
// computable by anybody who fetched the key set. RSA PKCS#1 v1.5 is
// deterministic, so signing a fixed label is a pseudo-random function
// nobody without the key can evaluate; hashing the signature gives 32
// bytes -- an AES-256 key -- and reveals nothing about the key, since a
// signature is public information anyway.
//
// The label separates callers, so two of them deriving from one key do not
// share a secret.
func (s *SigningKey) Derive(label string) ([]byte, error) {
	sig, err := s.SignRS256([]byte("nimbus/derive/" + label))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(sig)
	return sum[:], nil
}

// KeyID is the `kid` the JWKS advertises and a token carries.
//
// DERIVED from the key, not generated: a kid that changed between reads
// would make every already-issued token unverifiable, and a client caches
// a JWKS. The same rule as the AKS kubeconfig and Content-MD5 -- a value
// something else compares between reads must not move.
//
// Kubernetes computes it as the base64url of the SHA-256 of the DER
// public key, which is what a consumer matching tokens to keys expects.
func (s *SigningKey) KeyID() string {
	der, err := x509.MarshalPKIXPublicKey(&s.key.PublicKey)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// JWKS is the public key as the document an OIDC consumer fetches.
//
// `n` and `e` are base64url of the raw big-endian bytes with NO padding,
// which is JOSE's rule for every integer it carries -- the same rule an
// EC key's fixed-width x and y follow in Milestone 23's Key Vault work.
func (s *SigningKey) JWKS() map[string]any {
	pub := &s.key.PublicKey
	return map[string]any{"keys": []any{map[string]any{
		"use": "sig",
		"kty": "RSA",
		"kid": s.KeyID(),
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}}}
}

// EnsureCertificate writes a self-signed certificate over this key's public
// half and returns its path and its DER, creating it once if it is not
// already there.
//
// The registry Nimbus runs for ACR verifies its bearer tokens against a
// `rootcertbundle`: a PEM file it reads AT STARTUP, against which it builds
// a chain from the `x5c` a token carries. So a token's signature alone is
// not enough -- the signer has to be presentable as a certificate, which is
// the one thing a bare JWKS key cannot do.
//
// It must be STABLE across restarts, for a reason that only bites with
// --persist: there the registry container outlives the process and goes on
// holding the bundle it was started with. A certificate regenerated per run
// carries the same KEY and is still a different certificate, so the chain
// no longer verifies against the old pool and every pull fails with an
// authentication error naming nothing. The same rule the signing key itself
// follows, one level up.
// It takes no directory on purpose: it goes BESIDE the private key, whose
// location this type already knows. An explicit directory invites the
// caller to pass the data directory, which is EMPTY without --persist --
// the trap that once made a function app's build context relative and
// committed 157 vendored files into git.
func (s *SigningKey) EnsureCertificate() (path string, der []byte, err error) {
	path = filepath.Join(filepath.Dir(s.Private), "acr-token.crt")
	if body, err := os.ReadFile(path); err == nil {
		if block, _ := pem.Decode(body); block != nil {
			// Only if it really is this key's certificate. A bundle left
			// behind by a different key would be trusted by the registry
			// and verify nothing Nimbus signs.
			if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
				if pub, ok := cert.PublicKey.(*rsa.PublicKey); ok && pub.Equal(&s.key.PublicKey) {
					return path, block.Bytes, nil
				}
			}
		}
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", nil, err
	}
	notBefore := time.Now().UTC().Add(-time.Hour)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "Nimbus Registry Token Signer"},
		NotBefore:    notBefore,
		// A plain duration in UTC, not AddDate: AddDate works in the local
		// zone, so crossing a daylight-saving boundary shifts the span by
		// an hour. The same care the server certificates needed, and the
		// same 397 days, well under Apple's documented 398 -- this one is
		// read by a Linux registry rather than by macOS, but there is no
		// reason for two numbers.
		NotAfter:              notBefore.Add(397 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err = x509.CreateCertificate(rand.Reader, tmpl, tmpl, &s.key.PublicKey, s.key)
	if err != nil {
		return "", nil, fmt.Errorf("issuing the registry token certificate: %w", err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(
		&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return "", nil, err
	}
	return path, der, nil
}
