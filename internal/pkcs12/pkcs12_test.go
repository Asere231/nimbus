package pkcs12

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"testing"
)

// There is no PKCS#12 DECODER in the standard library, in either
// direction, so no Go test can round-trip a PFX through a real reader.
// What these tests can do is decode the structure with `encoding/asn1`
// and verify the MAC and the encryption the same way a reader would --
// which is every step except trusting somebody else's parser.
//
// The proof that a REAL reader accepts it is openssl, run by hand and
// recorded in CLAUDE.md with the version; `TestWriteFixturesForOpenSSL`
// is how to repeat it.

func mustEncode(t *testing.T, password string) ([]byte, []byte, any) {
	t.Helper()
	key, pub := rsaPair(t)
	certDER := selfSigned(t, key, pub)
	out, err := Encode(certDER, key, password)
	if err != nil {
		t.Fatal(err)
	}
	return out, certDER, key
}

// The outer shape, decoded rather than eyeballed: version 3, a
// pkcs7-data authSafe, and a MacData using SHA-256.
func TestThePFXShape(t *testing.T) {
	out, _, _ := mustEncode(t, "")

	var got pfx
	rest, err := asn1.Unmarshal(out, &got)
	if err != nil {
		t.Fatalf("the PFX does not decode: %v", err)
	}
	if len(rest) != 0 {
		t.Errorf("%d trailing bytes after the PFX", len(rest))
	}
	if got.Version != 3 {
		t.Errorf("version = %d, want 3", got.Version)
	}
	if !got.AuthSafe.ContentType.Equal(oidDataContentType) {
		t.Errorf("authSafe content type = %v", got.AuthSafe.ContentType)
	}
	// SHA-256, not the SHA-1 every tutorial shows -- openssl 4 writes
	// sha256 and so does this.
	if !got.MacData.Mac.Algorithm.Algorithm.Equal(oidSHA256) {
		t.Errorf("the MAC digest is %v, want sha256", got.MacData.Mac.Algorithm.Algorithm)
	}
	if len(got.MacData.Mac.Digest) != sha256.Size {
		t.Errorf("the MAC is %d bytes, want %d", len(got.MacData.Mac.Digest), sha256.Size)
	}
	if got.MacData.Iterations != iterations {
		t.Errorf("iterations = %d, want %d", got.MacData.Iterations, iterations)
	}
}

// The content of an explicit [0] field must be WRAPPED. The first
// version set `asn1.RawValue{FullBytes: ...}` on a field tagged
// `asn1:"tag:0,explicit"`, and FullBytes is written verbatim with the
// struct tag silently ignored -- so the wrapper never appeared and
// openssl refused the file with `wrong tag ... Field=d.data,
// Type=PKCS7`, naming the PKCS#7 field rather than the missing tag.
func TestTheExplicitTagIsReallyThere(t *testing.T) {
	out, _, _ := mustEncode(t, "")
	var got pfx
	if _, err := asn1.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	c := got.AuthSafe.Content
	if c.Class != asn1.ClassContextSpecific || c.Tag != 0 || !c.IsCompound {
		t.Fatalf("authSafe content is class=%d tag=%d compound=%v, want a [0] EXPLICIT",
			c.Class, c.Tag, c.IsCompound)
	}
	// And inside it, an OCTET STRING -- which is what the [0] wraps.
	var octets []byte
	if _, err := asn1.Unmarshal(c.Bytes, &octets); err != nil {
		t.Fatalf("the [0] does not contain an OCTET STRING: %v", err)
	}
	if len(octets) == 0 {
		t.Error("the authenticated safe is empty")
	}
}

// The MAC verifies, computed the way a reader computes it: the PKCS#12
// KDF (not PBKDF2) over the password, then HMAC-SHA256 over the
// authenticated safe.
func TestTheMACVerifies(t *testing.T) {
	for _, password := range []string{"", "s3cret"} {
		out, _, _ := mustEncode(t, password)
		var got pfx
		if _, err := asn1.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		var authSafe []byte
		if _, err := asn1.Unmarshal(got.AuthSafe.Content.Bytes, &authSafe); err != nil {
			t.Fatal(err)
		}
		key := pkcs12KDF(password, got.MacData.MacSalt, got.MacData.Iterations, sha256.Size, 3)
		h := hmac.New(sha256.New, key)
		h.Write(authSafe)
		if !hmac.Equal(h.Sum(nil), got.MacData.Mac.Digest) {
			t.Errorf("password %q: the MAC does not verify", password)
		}
		// Using PBKDF2 for the MAC key -- the other derivation in this
		// same file -- must NOT verify. That is the mistake worth
		// pinning, because both take a password, a salt and an
		// iteration count, and openssl's answer is "mac verify
		// failure", which names the MAC and not the derivation.
		wrong := pbkdf2SHA256([]byte(password), got.MacData.MacSalt,
			got.MacData.Iterations, sha256.Size)
		h2 := hmac.New(sha256.New, wrong)
		h2.Write(authSafe)
		if hmac.Equal(h2.Sum(nil), got.MacData.Mac.Digest) {
			t.Errorf("password %q: PBKDF2 and the PKCS#12 KDF agree, so one of them is wrong",
				password)
		}
	}
}

// The key bag decrypts to the PKCS#8 key that went in, and the
// certificate bag holds the certificate byte for byte.
func TestTheBagsHoldWhatWentIn(t *testing.T) {
	const password = "s3cret"
	out, certDER, key := mustEncode(t, password)
	wantKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	bags := decodeBags(t, out)
	if len(bags) != 2 {
		t.Fatalf("%d bags, want a certificate and a key", len(bags))
	}

	var gotCert, gotKey []byte
	for _, bag := range bags {
		switch {
		case bag.ID.Equal(oidCertBag):
			var cb certBagValue
			if _, err := asn1.Unmarshal(bag.Value.Bytes, &cb); err != nil {
				t.Fatalf("the certificate bag does not decode: %v", err)
			}
			if !cb.ID.Equal(oidX509Certificate) {
				t.Errorf("certificate bag type = %v", cb.ID)
			}
			if _, err := asn1.Unmarshal(cb.Value.Bytes, &gotCert); err != nil {
				t.Fatalf("the certificate does not decode: %v", err)
			}
		case bag.ID.Equal(oidShroudedKeyBag):
			gotKey = decryptKeyBag(t, bag.Value.Bytes, password)
		default:
			t.Errorf("unexpected bag %v", bag.ID)
		}
	}
	if !bytes.Equal(gotCert, certDER) {
		t.Error("the certificate bag does not hold the certificate that went in")
	}
	if !bytes.Equal(gotKey, wantKey) {
		t.Error("the key bag does not decrypt to the key that went in")
	}
}

// Both key kinds Nimbus issues encode. An ECDSA key is the one most
// likely to be forgotten, because the RSA path is what gets tested by
// hand.
func TestBothKeyKindsEncode(t *testing.T) {
	for name, pair := range map[string]func(*testing.T) (any, any){
		"rsa": rsaPair, "ecdsa": ecPair,
	} {
		key, pub := pair(t)
		out, err := Encode(selfSigned(t, key, pub), key, "")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(decodeBags(t, out)) != 2 {
			t.Errorf("%s: wrong number of bags", name)
		}
	}
}

func TestEncodeRefusesNothingToEncode(t *testing.T) {
	key, _ := rsaPair(t)
	if _, err := Encode(nil, key, ""); err == nil {
		t.Error("an empty certificate was accepted")
	}
	if _, err := Encode([]byte{0x30}, "not a key", ""); err == nil {
		t.Error("something that is not a key was accepted")
	}
}

// --- the derivations -----------------------------------------------------

// PBKDF2 against RFC 6070's published vectors, which is the only way to
// know a hand-written derivation is the real one rather than merely
// self-consistent. RFC 6070 publishes SHA-1 vectors; these are the
// widely-used SHA-256 equivalents for the same inputs.
func TestPBKDF2MatchesPublishedVectors(t *testing.T) {
	for _, c := range []struct {
		password, salt string
		iter, length   int
		want           string
	}{
		{"password", "salt", 1, 32,
			"120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"},
		{"password", "salt", 2, 32,
			"ae4d0c95af6b46d32d0adff928f06dd02a303f8ef3c251dfd6e2d85a95474c43"},
		{"password", "salt", 4096, 32,
			"c5e478d59288c841aa530db6845c4c8d962893a001ce4e11a4963873aa98134a"},
		// A key LONGER than one hash, which is the only case that
		// exercises the block counter -- and the counter is big-endian,
		// which an implementation can get silently wrong because
		// AES-256 needs exactly one SHA-256 block.
		{"passwordPASSWORDpassword",
			"saltSALTsaltSALTsaltSALTsaltSALTsalt", 4096, 40,
			"348c89dbcbd32b2f32d814b8116e84cf2b17347ebc1800181c4e2a1fb8dd53e1" +
				"c635518c7dac47e9"},
	} {
		got := pbkdf2SHA256([]byte(c.password), []byte(c.salt), c.iter, c.length)
		if hex.EncodeToString(got) != c.want {
			t.Errorf("pbkdf2(%q, %q, %d, %d) = %s, want %s",
				c.password, c.salt, c.iter, c.length,
				hex.EncodeToString(got), c.want)
		}
	}
}

// An EMPTY password is two NUL bytes in the PKCS#12 KDF, not nothing --
// and the empty password is the case Nimbus actually uses, because that
// is what Key Vault hands out. Treating it as zero bytes produces a MAC
// that fails to verify, with openssl blaming the MAC.
func TestAnEmptyPasswordIsTwoNULBytes(t *testing.T) {
	if got := bmpString(""); !bytes.Equal(got, []byte{0, 0}) {
		t.Errorf("bmpString(\"\") = %v, want two NUL bytes", got)
	}
	// UTF-16 BIG-endian, so ASCII is two bytes per character with the
	// high byte first.
	if got := bmpString("ab"); !bytes.Equal(got, []byte{0, 'a', 0, 'b', 0, 0}) {
		t.Errorf("bmpString(\"ab\") = %v", got)
	}
	// The two derivations must not agree, which is the whole reason
	// there are two.
	salt := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	a := pkcs12KDF("", salt, 100, 32, 3)
	b := pbkdf2SHA256([]byte(""), salt, 100, 32)
	if bytes.Equal(a, b) {
		t.Error("the PKCS#12 KDF and PBKDF2 produced the same bytes")
	}
	// And the id distinguishes a MAC key from an encryption key.
	if bytes.Equal(pkcs12KDF("", salt, 100, 32, 1), pkcs12KDF("", salt, 100, 32, 3)) {
		t.Error("the KDF's id does not change the output")
	}
}

// --- helpers -------------------------------------------------------------

// decodeBags walks a PFX down to its SafeBags the way a reader does.
func decodeBags(t *testing.T, out []byte) []safeBag {
	t.Helper()
	var got pfx
	if _, err := asn1.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	var authSafe []byte
	if _, err := asn1.Unmarshal(got.AuthSafe.Content.Bytes, &authSafe); err != nil {
		t.Fatal(err)
	}
	var infos []contentInfo
	if _, err := asn1.Unmarshal(authSafe, &infos); err != nil {
		t.Fatalf("the authenticated safe does not decode: %v", err)
	}
	if len(infos) != 1 {
		t.Fatalf("%d content infos, want 1", len(infos))
	}
	var safeContents []byte
	if _, err := asn1.Unmarshal(infos[0].Content.Bytes, &safeContents); err != nil {
		t.Fatal(err)
	}
	var bags []safeBag
	if _, err := asn1.Unmarshal(safeContents, &bags); err != nil {
		t.Fatalf("the safe contents do not decode: %v", err)
	}
	return bags
}

// decryptKeyBag undoes PBES2 exactly as a reader would, which is what
// makes this a real check rather than a restatement of the encoder.
func decryptKeyBag(t *testing.T, der []byte, password string) []byte {
	t.Helper()
	var enc encryptedPrivateKeyInfo
	if _, err := asn1.Unmarshal(der, &enc); err != nil {
		t.Fatalf("the key bag does not decode: %v", err)
	}
	if !enc.Algorithm.Algorithm.Equal(oidPBES2) {
		t.Fatalf("the key bag is not PBES2: %v", enc.Algorithm.Algorithm)
	}
	var scheme pbes2Params
	if _, err := asn1.Unmarshal(enc.Algorithm.Parameters.FullBytes, &scheme); err != nil {
		t.Fatalf("the PBES2 parameters do not decode: %v", err)
	}
	if !scheme.KDF.Algorithm.Equal(oidPBKDF2) {
		t.Fatalf("the KDF is %v, want PBKDF2", scheme.KDF.Algorithm)
	}
	if !scheme.Encrypt.Algorithm.Equal(oidAES256CBC) {
		t.Fatalf("the cipher is %v, want AES-256-CBC", scheme.Encrypt.Algorithm)
	}
	var kdf pbkdf2Params
	if _, err := asn1.Unmarshal(scheme.KDF.Parameters.FullBytes, &kdf); err != nil {
		t.Fatalf("the PBKDF2 parameters do not decode: %v", err)
	}
	if !kdf.PRF.Algorithm.Equal(oidHMACWithSHA256) {
		t.Fatalf("the PRF is %v, want hmacWithSHA256", kdf.PRF.Algorithm)
	}
	var iv []byte
	if _, err := asn1.Unmarshal(scheme.Encrypt.Parameters.FullBytes, &iv); err != nil {
		t.Fatalf("the IV does not decode: %v", err)
	}

	block, err := aes.NewCipher(pbkdf2SHA256([]byte(password), kdf.Salt, kdf.Iterations, 32))
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, len(enc.Data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, enc.Data)
	// Strip the PKCS#7 padding, and check it rather than trusting the
	// last byte: a wrong key produces plausible-looking rubbish, and an
	// unchecked strip would turn that into a confusing length error much
	// later.
	n := int(plain[len(plain)-1])
	if n == 0 || n > aes.BlockSize || n > len(plain) {
		t.Fatalf("the padding byte is %d, which cannot be right", n)
	}
	for _, b := range plain[len(plain)-n:] {
		if int(b) != n {
			t.Fatal("the padding is inconsistent, so the key is wrong")
		}
	}
	return plain[:len(plain)-n]
}

// unusedPKIX keeps the import honest if the shapes are ever trimmed.
var _ = pkix.AlgorithmIdentifier{}

// Both bags must carry the SAME localKeyId, because that attribute is what
// pairs them -- and a PFX without it reads as working while its one real use
// fails. Measured against openssl 4.1.0: with no attributes, `-info` printed
// both bags happily and `-clcerts` answered "Could not find or decode
// certificate", filing the leaf under `-cacerts` instead.
func TestBothBagsCarryTheSameLocalKeyID(t *testing.T) {
	out, _, _ := mustEncode(t, "")
	ids := map[string]string{}
	for _, bag := range decodeBags(t, out) {
		if len(bag.Attributes) == 0 {
			t.Fatalf("bag %v carries no attributes, so nothing pairs it", bag.ID)
		}
		var found bool
		for _, attr := range bag.Attributes {
			if !attr.ID.Equal(oidLocalKeyID) {
				continue
			}
			var id []byte
			if _, err := asn1.Unmarshal(attr.Values.Bytes, &id); err != nil {
				t.Fatalf("bag %v: the localKeyId does not decode: %v", bag.ID, err)
			}
			if len(id) == 0 {
				t.Errorf("bag %v: the localKeyId is empty", bag.ID)
			}
			ids[bag.ID.String()] = hex.EncodeToString(id)
			found = true
		}
		if !found {
			t.Errorf("bag %v has no localKeyId", bag.ID)
		}
	}
	if len(ids) != 2 {
		t.Fatalf("got localKeyIds for %d bags, want 2: %v", len(ids), ids)
	}
	cert := ids[oidCertBag.String()]
	key := ids[oidShroudedKeyBag.String()]
	if cert != key {
		t.Errorf("the certificate's localKeyId is %s and the key's is %s, so nothing pairs them",
			cert, key)
	}
}
