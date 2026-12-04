package core

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"sync"
	"time"
)

// Minter issues server certificates at HANDSHAKE time, signed by the Nimbus
// CA, for names that cannot be known when the server certificate is issued.
//
// A TLS wildcard matches exactly one label, so `*.containerapps...` cannot
// cover `web.{env}.{region}.containerapps...`; each Container Apps
// environment needs a wildcard of its own, and an environment is created
// while Nimbus runs. The CA key is already on disk -- EnsureCerts reads it
// to sign the server certificate -- so minting one more leaf from it needs
// no new trust: anything that trusts the CA trusts these.
//
// What a Minter is asked for is decided by its CALLER, which mints only
// for a live environment's domain. A Minter mints whatever it is handed,
// so it must never be wired to a client-chosen name directly.
type Minter struct {
	ca    *x509.Certificate
	key   *ecdsa.PrivateKey
	mu    sync.Mutex
	cache map[string]*tls.Certificate
}

// NewMinter loads the CA a Minter signs with.
func NewMinter(c *Certs) (*Minter, error) {
	ca, err := readCert(c.CACert)
	if err != nil {
		return nil, err
	}
	key, err := readECKey(c.CAKey)
	if err != nil {
		return nil, err
	}
	return &Minter{ca: ca, key: key, cache: map[string]*tls.Certificate{}}, nil
}

// Mint returns a certificate for one DNS name (normally a wildcard), issued
// once and then cached in memory. A cached certificate close to expiry is
// reissued, as the server certificate is.
func (m *Minter) Mint(name string) (*tls.Certificate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if crt := m.cache[name]; crt != nil && !needsReissue(crt.Leaf.NotAfter) {
		return crt, nil
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	// The same span rule as the server certificate, for the same reason:
	// macOS refuses a long span with an error that never mentions dates.
	// A plain duration from NotBefore, in UTC.
	notBefore := time.Now().UTC().Add(-time.Hour)
	tmpl := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: name, Organization: []string{"Nimbus"}},
		NotBefore:    notBefore,
		NotAfter:     notBefore.Add(certValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{name},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, m.ca, &key.PublicKey, m.key)
	if err != nil {
		return nil, fmt.Errorf("minting a certificate for %s: %w", name, err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	crt := &tls.Certificate{
		// Leaf then CA, the same chain the server certificate file holds.
		Certificate: [][]byte{der, m.ca.Raw},
		PrivateKey:  key,
		Leaf:        leaf,
	}
	m.cache[name] = crt
	return crt, nil
}
