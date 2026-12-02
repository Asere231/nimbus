package pkcs12

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// selfSigned makes a certificate and its key, of either kind Nimbus
// issues.
func selfSigned(t *testing.T, key any, pub any) []byte {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "nimbus-p12"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func rsaPair(t *testing.T) (any, any) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k, &k.PublicKey
}

func ecPair(t *testing.T) (any, any) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k, &k.PublicKey
}

// TestWriteFixturesForOpenSSL writes PFX files for a human to check with
// `openssl pkcs12`, which is the only way to prove this package produces
// something a REAL reader accepts -- there is no PKCS#12 decoder in the
// standard library, so no Go test can round-trip it.
//
// Skipped unless NIMBUS_P12_OUT names a directory, so it costs nothing
// on an ordinary run. The verification it enables is recorded in
// CLAUDE.md with the openssl version it was done against; this test is
// how to repeat it:
//
//	NIMBUS_P12_OUT=/tmp/p12 go test ./internal/pkcs12/ -run Fixtures
//	openssl pkcs12 -in /tmp/p12/rsa-empty.p12 -passin pass: -nodes -info
func TestWriteFixturesForOpenSSL(t *testing.T) {
	dir := os.Getenv("NIMBUS_P12_OUT")
	if dir == "" {
		t.Skip("set NIMBUS_P12_OUT to a directory to write PFX fixtures for openssl")
	}
	cases := []struct {
		name     string
		pair     func(*testing.T) (any, any)
		password string
	}{
		// An EMPTY password is the case Nimbus actually uses, because
		// that is what Key Vault hands out -- and it is the case the
		// PKCS#12 KDF is most easily got wrong on, since an empty
		// password is two NUL bytes rather than none.
		{"rsa-empty", rsaPair, ""},
		{"rsa-pw", rsaPair, "s3cret"},
		{"ec-empty", ecPair, ""},
		{"ec-pw", ecPair, "s3cret"},
	}
	for _, c := range cases {
		key, pub := c.pair(t)
		out, err := Encode(selfSigned(t, key, pub), key, c.password)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		path := filepath.Join(dir, c.name+".p12")
		if err := os.WriteFile(path, out, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%d bytes, password %q)", path, len(out), c.password)
	}
}
