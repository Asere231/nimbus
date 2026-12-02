// Package pkcs12 encodes a certificate and its private key as a PFX.
//
// # Why this exists
//
// A Key Vault certificate's SECRET is the whole certificate including
// the private key, and `azurerm_key_vault_certificate`'s policy asks for
// `application/x-pkcs12`. Nimbus answered a PEM bundle and SAID
// `application/x-pem-file` -- honest, and a stated divergence rather
// than a hidden one, because the alternative was claiming a format it
// was not producing. This closes it.
//
// # Why the standard library has no encoder, and why that did not matter
//
// It has no PKCS#12 package at all, in either direction. The note in
// CLAUDE.md said every primitive was present and named `crypto/pbkdf2`
// among them -- true of Go 1.24 and wrong for THIS project, whose go.mod
// floor is 1.22 and whose CI has a job pinned to it. So PBKDF2 is
// written here rather than imported, which is a short loop over
// `crypto/hmac` and removes the version constraint entirely.
//
// Everything else really is in the standard library: `encoding/asn1`,
// `crypto/x509` for the PKCS#8 marshalling, `crypto/aes`,
// `crypto/sha256` and `crypto/hmac`.
//
// # The shape, settled against openssl rather than read from the RFC
//
// Measured against OpenSSL 4.1.0, which is both the oracle and the thing
// most likely to read what Nimbus produces. The MAC's digest is
// **SHA-256**, not the SHA-1 every tutorial shows: openssl 4 writes
// sha256 and so does this. Its key comes from the PKCS#12 KDF of
// RFC 7292 Appendix B.2, which is a different derivation from PBKDF2 and
// is needed whatever the digest.
//
// # What is encrypted and what is not
//
// The certificate bag is plaintext, as it is in every PFX -- a
// certificate is public. The private key is a **pkcs8ShroudedKeyBag**
// encrypted with PBES2: PBKDF2-HMAC-SHA256 then AES-256-CBC, which is
// what openssl 4 defaults to and which avoids 3DES entirely, so no DES
// implementation is needed.
//
// An EMPTY password is the normal case here, because that is what Key
// Vault hands out. It is still a real encryption with a real derivation:
// the password being empty is the client's business, not a reason to
// skip the structure.
package pkcs12

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
)

// The object identifiers, each written out rather than built from a
// shared prefix: a typo in a prefix would be wrong in several places at
// once, and the resulting file is refused with no clue which one.
var (
	oidDataContentType = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidCertBag         = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 3}
	oidShroudedKeyBag  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 2}
	oidLocalKeyID      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 21}
	oidX509Certificate = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 22, 1}
	oidPBES2           = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}
	oidHMACWithSHA256  = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 9}
	oidAES256CBC       = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}
	oidSHA256          = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
)

// iterations is the work factor for both derivations. openssl 4 defaults
// to 2048 for a PFX, and matching it keeps a file Nimbus writes
// indistinguishable from one openssl wrote in the place a reader looks.
const iterations = 2048

// --- the ASN.1 shapes ----------------------------------------------------

type pfx struct {
	Version  int
	AuthSafe contentInfo
	MacData  macData
}

type contentInfo struct {
	ContentType asn1.ObjectIdentifier
	// The [0] EXPLICIT wrapper is built by `explicit0` rather than
	// declared with an `asn1:"tag:0,explicit"` struct tag. See the
	// comment on that function: a RawValue carrying FullBytes is written
	// VERBATIM and the struct tag is silently ignored, which produced a
	// PFX whose content was a bare OCTET STRING where openssl wanted a
	// `cont [0]` around one.
	Content asn1.RawValue
}

type macData struct {
	Mac        digestInfo
	MacSalt    []byte
	Iterations int
}

type digestInfo struct {
	Algorithm pkix.AlgorithmIdentifier
	Digest    []byte
}

type safeBag struct {
	ID    asn1.ObjectIdentifier
	Value asn1.RawValue
	// Attributes is a SET OF attributes, and it is OPTIONAL -- a bag
	// without one is legal and was what this package wrote at first.
	// It carries localKeyId, which is what PAIRS the certificate with
	// its key; see localKeyIDAttr.
	Attributes []pkcs12Attribute `asn1:"set,optional"`
}

type pkcs12Attribute struct {
	ID     asn1.ObjectIdentifier
	Values asn1.RawValue `asn1:"set"`
}

// localKeyIDAttr is the attribute that links a certificate bag to the key
// bag beside it, and WITHOUT IT the PFX reads as working while its one real
// use fails.
//
// Measured against openssl 4.1.0 on a PFX this package served through Key
// Vault: `openssl pkcs12 -info` printed the MAC, the certificate bag and the
// shrouded key bag, and `-clcerts` -- the canonical "give me the cert and
// key for TLS" -- answered "Could not find or decode certificate", while
// `-cacerts` produced the certificate. openssl classifies a certificate as
// the CLIENT certificate only when its localKeyId matches a key's, so with
// no attributes at all the leaf is filed as a CA certificate and the pair is
// never assembled. Every library that loads a PFX for TLS pairs them the
// same way.
//
// The value is the SHA-1 of the public key, which is what openssl and
// Windows both write. SHA-1 is not being relied on for security here -- it
// is an opaque label whose only job is to be equal in two places, and
// anything else would work equally well; matching what the tools write
// costs nothing and makes a Nimbus PFX indistinguishable from theirs.
func localKeyIDAttr(certDER []byte) (pkcs12Attribute, error) {
	sum := sha1.Sum(certDER)
	id, err := asn1.Marshal(sum[:])
	if err != nil {
		return pkcs12Attribute{}, err
	}
	return pkcs12Attribute{
		ID: oidLocalKeyID,
		Values: asn1.RawValue{
			Class:      asn1.ClassUniversal,
			Tag:        asn1.TagSet,
			IsCompound: true,
			Bytes:      id,
		},
	}, nil
}

type certBagValue struct {
	ID    asn1.ObjectIdentifier
	Value asn1.RawValue
}

type encryptedPrivateKeyInfo struct {
	Algorithm pkix.AlgorithmIdentifier
	Data      []byte
}

type pbes2Params struct {
	KDF     pkix.AlgorithmIdentifier
	Encrypt pkix.AlgorithmIdentifier
}

type pbkdf2Params struct {
	Salt       []byte
	Iterations int
	PRF        pkix.AlgorithmIdentifier
}

// --- the encoder ---------------------------------------------------------

// Encode returns a PFX holding one certificate and its private key.
//
// `certDER` is the certificate as `crypto/x509` produced it, and `key`
// is anything `x509.MarshalPKCS8PrivateKey` accepts -- an RSA or an
// ECDSA key, which is both of the kinds Nimbus issues.
func Encode(certDER []byte, key any, password string) ([]byte, error) {
	if len(certDER) == 0 {
		return nil, errors.New("pkcs12: no certificate to encode")
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("pkcs12: marshalling the private key: %w", err)
	}

	certBag, err := buildCertBag(certDER)
	if err != nil {
		return nil, err
	}
	keyBag, err := buildShroudedKeyBag(keyDER, password)
	if err != nil {
		return nil, err
	}
	// The SAME localKeyId on both bags, which is the whole mechanism: it
	// is not an identifier of either one, it is the statement that they
	// belong together.
	attr, err := localKeyIDAttr(certDER)
	if err != nil {
		return nil, fmt.Errorf("pkcs12: encoding the localKeyId: %w", err)
	}
	certBag.Attributes = []pkcs12Attribute{attr}
	keyBag.Attributes = []pkcs12Attribute{attr}

	// One SafeContents holding both bags. openssl writes two
	// ContentInfos -- an encryptedData for the certificate and a data
	// for the key -- and a single plaintext SafeContents is equally
	// valid and simpler: the certificate needs no encryption, so the
	// encryptedData wrapper around it buys nothing.
	safeContents, err := asn1.Marshal([]safeBag{certBag, keyBag})
	if err != nil {
		return nil, fmt.Errorf("pkcs12: encoding the safe contents: %w", err)
	}
	authSafe, err := asn1.Marshal([]contentInfo{dataContentInfo(safeContents)})
	if err != nil {
		return nil, fmt.Errorf("pkcs12: encoding the authenticated safe: %w", err)
	}

	mac, salt, err := macOver(authSafe, password)
	if err != nil {
		return nil, err
	}
	out, err := asn1.Marshal(pfx{
		Version:  3,
		AuthSafe: dataContentInfo(authSafe),
		MacData: macData{
			Mac: digestInfo{
				Algorithm: pkix.AlgorithmIdentifier{
					Algorithm:  oidSHA256,
					Parameters: asn1.NullRawValue,
				},
				Digest: mac,
			},
			MacSalt:    salt,
			Iterations: iterations,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("pkcs12: encoding the PFX: %w", err)
	}
	return out, nil
}

// dataContentInfo wraps DER bytes as a pkcs7-data ContentInfo, whose
// content is an OCTET STRING.
func dataContentInfo(der []byte) contentInfo {
	octets, _ := asn1.Marshal(der) // an OCTET STRING of der
	return contentInfo{
		ContentType: oidDataContentType,
		Content:     explicit0(octets),
	}
}

func buildCertBag(certDER []byte) (safeBag, error) {
	octets, err := asn1.Marshal(certDER)
	if err != nil {
		return safeBag{}, fmt.Errorf("pkcs12: encoding the certificate: %w", err)
	}
	value, err := asn1.Marshal(certBagValue{
		ID:    oidX509Certificate,
		Value: explicit0(octets),
	})
	if err != nil {
		return safeBag{}, fmt.Errorf("pkcs12: encoding the certificate bag: %w", err)
	}
	return safeBag{ID: oidCertBag, Value: explicit0(value)}, nil
}

// buildShroudedKeyBag encrypts the PKCS#8 key with PBES2.
func buildShroudedKeyBag(keyDER []byte, password string) (safeBag, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return safeBag{}, err
	}
	iv := make([]byte, aes.BlockSize)
	if _, err := rand.Read(iv); err != nil {
		return safeBag{}, err
	}

	// AES-256 needs 32 bytes, derived with PBKDF2-HMAC-SHA256.
	dk := pbkdf2SHA256([]byte(password), salt, iterations, 32)
	block, err := aes.NewCipher(dk)
	if err != nil {
		return safeBag{}, err
	}
	padded := pkcs7Pad(keyDER, aes.BlockSize)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)

	kdfParams, err := asn1.Marshal(pbkdf2Params{
		Salt:       salt,
		Iterations: iterations,
		PRF: pkix.AlgorithmIdentifier{
			Algorithm:  oidHMACWithSHA256,
			Parameters: asn1.NullRawValue,
		},
	})
	if err != nil {
		return safeBag{}, err
	}
	ivParams, err := asn1.Marshal(iv)
	if err != nil {
		return safeBag{}, err
	}
	schemeParams, err := asn1.Marshal(pbes2Params{
		KDF: pkix.AlgorithmIdentifier{
			Algorithm:  oidPBKDF2,
			Parameters: asn1.RawValue{FullBytes: kdfParams},
		},
		Encrypt: pkix.AlgorithmIdentifier{
			Algorithm:  oidAES256CBC,
			Parameters: asn1.RawValue{FullBytes: ivParams},
		},
	})
	if err != nil {
		return safeBag{}, err
	}
	value, err := asn1.Marshal(encryptedPrivateKeyInfo{
		Algorithm: pkix.AlgorithmIdentifier{
			Algorithm:  oidPBES2,
			Parameters: asn1.RawValue{FullBytes: schemeParams},
		},
		Data: out,
	})
	if err != nil {
		return safeBag{}, err
	}
	return safeBag{ID: oidShroudedKeyBag, Value: explicit0(value)}, nil
}

// pkcs7Pad appends the padding CBC needs. A full block of padding is
// added when the input already fits exactly, which is the rule a
// decrypter relies on to know how much to strip.
func pkcs7Pad(in []byte, size int) []byte {
	n := size - len(in)%size
	out := make([]byte, len(in)+n)
	copy(out, in)
	for i := len(in); i < len(out); i++ {
		out[i] = byte(n)
	}
	return out
}

// --- the MAC -------------------------------------------------------------

// macOver computes the PFX's MAC over the authenticated safe.
//
// The key comes from the PKCS#12 KDF rather than from PBKDF2 -- two
// different derivations in one file, which is the thing about this format
// most likely to be got wrong, since both take a password, a salt and an
// iteration count and produce bytes that look alike.
func macOver(authSafe []byte, password string) (mac, salt []byte, err error) {
	salt = make([]byte, 8)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, err
	}
	key := pkcs12KDF(password, salt, iterations, sha256.Size, macKeyID)
	h := hmac.New(sha256.New, key)
	h.Write(authSafe)
	return h.Sum(nil), salt, nil
}

// explicit0 wraps already-encoded DER in a [0] EXPLICIT context tag.
//
// Doing this by hand rather than with an `asn1:"tag:0,explicit"` struct
// tag, because the two do not compose: a `RawValue` carrying
// **FullBytes** is written VERBATIM and the struct tag is silently
// ignored, so the wrapper simply never appears. Measured -- the first
// PFX this package produced had a bare OCTET STRING where openssl wants
// a `cont [0]` around one, and openssl refused it with
// `asn1_check_tlen:wrong tag ... Field=d.data, Type=PKCS7`, which names
// the PKCS#7 field and not the missing tag. Comparing an
// `openssl asn1parse` of both files side by side is what found it.
//
// Setting Class/Tag/IsCompound with **Bytes** rather than FullBytes
// would also work, and is the same number of lines; a named helper is
// used so the three places that need it cannot drift apart.
func explicit0(der []byte) asn1.RawValue {
	return asn1.RawValue{
		Class:      asn1.ClassContextSpecific,
		Tag:        0,
		IsCompound: true,
		Bytes:      der,
	}
}
