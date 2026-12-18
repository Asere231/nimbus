package keyvault

import (
	"encoding/json"
	"io"
	"sort"
	"strings"
	"time"
)

// A vault's CERTIFICATES.
//
// Same shape as keys and secrets -- a name with ordered versions and the
// soft-delete fields -- for the same reason: Key Vault never overwrites, and
// reusing the shape means the recycle bin needs no new machinery.

// Certificate is one certificate and all of its versions, newest last.
type Certificate struct {
	Name     string
	Versions []*CertVersion
	// RequestID is reported by the certificate OPERATION. It is fixed at
	// create rather than regenerated per read, because a client polling the
	// operation compares it.
	RequestID string

	Deleted      time.Time
	RecoveryID   string
	ScheduledFor time.Time
}

// CertVersion is one issued certificate.
type CertVersion struct {
	Version string
	DER     []byte
	// KeyVersion and SecretVersion tie this certificate to the key version
	// that signed it and the secret version that holds its PEM bundle, so
	// the bundle's `kid` and `sid` point at those rather than at whatever
	// the key's or secret's latest version happens to be.
	//
	// Both MUST be versioned in the response. azurerm parses `sid` with a
	// versioned-id parser and fails the apply with "expected a versioned
	// ID" -- an error that names neither the field nor the certificate, and
	// arrives after the certificate has already been created.
	KeyVersion    string
	SecretVersion string
	// Policy is the raw JSON the client sent, echoed back verbatim. See
	// certPolicyJSON for why it is not normalised.
	Policy  json.RawMessage
	Tags    map[string]string
	Enabled bool
	Created time.Time
	Updated time.Time
}

func (c *Certificate) Latest() *CertVersion {
	if len(c.Versions) == 0 {
		return nil
	}
	return c.Versions[len(c.Versions)-1]
}

func (c *Certificate) Version(id string) *CertVersion {
	if id == "" {
		return c.Latest()
	}
	for _, v := range c.Versions {
		if strings.EqualFold(v.Version, id) {
			return v
		}
	}
	return nil
}

// AddCertificate stores a newly issued certificate, its key version and its
// secret version, or stores none of them and says what holds the name.
//
// One step under one lock. Made one at a time, two first creates of the same
// name see each other's key and neither can tell it from a plain one; and a
// certificate that failed to sign would leave a key behind that then held the
// name against the retry.
func (v *Vault) AddCertificate(name string, key *KeyVersion, sec *SecretVersion, ver *CertVersion) (blocked string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	low := strings.ToLower(name)
	if blocked := v.certificateNameBlocker(low, v.Certs[low] != nil); blocked != "" {
		return blocked
	}
	v.addCertVersionLocked(name, key, sec, ver)
	return ""
}

// addCertVersionLocked stamps a certificate version and stores all three
// objects. The caller holds the vault's lock.
//
// Extracted so a RENEWAL adds its version exactly as a create does -- same
// stamping, same three appends, same order. A renewal that built its version
// differently would be a second definition of what a certificate is, and the
// two would drift.
func (v *Vault) addCertVersionLocked(name string, key *KeyVersion, sec *SecretVersion, ver *CertVersion) {
	ver.Version = newVersion()
	ver.KeyVersion, ver.SecretVersion = key.Version, sec.Version
	ver.Enabled = true
	ver.Created = time.Now().UTC()
	ver.Updated = ver.Created

	low := strings.ToLower(name)
	v.addKeyVersion(name, key)
	v.addSecretVersion(name, sec)
	c := v.Certs[low]
	if c == nil {
		c = &Certificate{Name: name, RequestID: newVersion()}
		v.Certs[low] = c
	}
	c.Versions = append(c.Versions, ver)
}

func (v *Vault) Certificate(name string) *Certificate {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.Certs[strings.ToLower(name)].snapshot()
}

// snapshot copies a certificate, so that a reader is not looking at one a
// create is adding a version to. Every accessor below hands one out. The
// versions themselves are shared, because nothing changes one once it is
// stored. nil stays nil.
func (c *Certificate) snapshot() *Certificate {
	if c == nil {
		return nil
	}
	out := *c
	return &out
}

// BacksCertificate reports whether a key version is a certificate's key: a
// certificate of the same name, live or in the recycle bin, has a version
// signed with it. That is what Key Vault's "managed": true means on a key.
// It is decided per VERSION, from CertVersion.KeyVersion, so it needs no
// state of its own and a store written before it existed reads correctly.
func (v *Vault) BacksCertificate(name, keyVersion string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range []*Certificate{v.Certs[strings.ToLower(name)], v.DeletedCerts[strings.ToLower(name)]} {
		if c == nil {
			continue
		}
		for _, cv := range c.Versions {
			if cv.KeyVersion == keyVersion {
				return true
			}
		}
	}
	return false
}

// BacksCertificateSecret is BacksCertificate for the secret half: a
// secret version is managed when a certificate of the same name, live or
// in the recycle bin, names it as the secret holding its bundle
// (CertVersion.SecretVersion). Per version, so a plain set under a
// certificate's name is not managed, and derived, so a store written
// before this existed reads correctly with no migration. az hides a
// managed secret from a plain `secret list` unless --include-managed is
// given, as it does a certificate's key.
func (v *Vault) BacksCertificateSecret(name, secretVersion string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range []*Certificate{v.Certs[strings.ToLower(name)], v.DeletedCerts[strings.ToLower(name)]} {
		if c == nil {
			continue
		}
		for _, cv := range c.Versions {
			if cv.SecretVersion == secretVersion {
				return true
			}
		}
	}
	return false
}

// CertificateKeyForSecret returns the KEY version of the certificate that
// this secret version backs, or "" if it backs none.
//
// It is the companion of BacksCertificateSecret and decided the same way,
// per VERSION from CertVersion.SecretVersion, so it needs no state of its own
// and a store written before it existed reads correctly. The pairing is what
// the SecretBundle's kid field means, quoted from azure-keyvault-secrets
// (az 2.90.0, _generated_models.py, read 2026-12-09): "If this is a secret
// backing a KV certificate, then this field specifies the corresponding key
// backing the KV certificate." So the answer is the certificate's KEY, which
// is a different object from the secret being read.
func (v *Vault) CertificateKeyForSecret(name, secretVersion string) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range []*Certificate{v.Certs[strings.ToLower(name)], v.DeletedCerts[strings.ToLower(name)]} {
		if c == nil {
			continue
		}
		for _, cv := range c.Versions {
			if cv.SecretVersion == secretVersion {
				return cv.KeyVersion
			}
		}
	}
	return ""
}

func (v *Vault) DeletedCertificate(name string) *Certificate {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.DeletedCerts[strings.ToLower(name)].snapshot()
}

func (v *Vault) ListCertificates() []*Certificate {
	v.mu.Lock()
	defer v.mu.Unlock()
	return sortedCerts(v.Certs)
}

func (v *Vault) ListDeletedCertificates() []*Certificate {
	v.mu.Lock()
	defer v.mu.Unlock()
	return sortedCerts(v.DeletedCerts)
}

func sortedCerts(m map[string]*Certificate) []*Certificate {
	out := make([]*Certificate, 0, len(m))
	for _, c := range m {
		out = append(out, c.snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func (v *Vault) DeleteCertificate(name, recoveryID string, retention time.Duration) *Certificate {
	v.mu.Lock()
	defer v.mu.Unlock()
	c := v.Certs[strings.ToLower(name)]
	if c == nil {
		return nil
	}
	delete(v.Certs, strings.ToLower(name))
	c.Deleted = time.Now().UTC()
	c.ScheduledFor = c.Deleted.Add(retention)
	c.RecoveryID = recoveryID
	v.DeletedCerts[strings.ToLower(name)] = c
	// The 2026-12-13 snapshot covered the READ accessors and not these two,
	// so a delete still handed out the stored object and the handler then
	// wrote RecoveryID onto it, outside the lock. The id is passed in now.
	return c.snapshot()
}

func (v *Vault) RecoverCertificate(name string) *Certificate {
	v.mu.Lock()
	defer v.mu.Unlock()
	c := v.DeletedCerts[strings.ToLower(name)]
	if c == nil {
		return nil
	}
	delete(v.DeletedCerts, strings.ToLower(name))
	c.Deleted = time.Time{}
	c.ScheduledFor = time.Time{}
	v.Certs[strings.ToLower(name)] = c
	return c.snapshot()
}

func (v *Vault) PurgeCertificate(name string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.DeletedCerts[strings.ToLower(name)]; !ok {
		return false
	}
	delete(v.DeletedCerts, strings.ToLower(name))
	return true
}

// readLimited reads a whole body. Separate from the json decoders used
// elsewhere because a certificate's POLICY has to be kept as RAW JSON to be
// echoed back byte-for-byte, which means reading the body once and unmarshalling
// it twice rather than streaming it.
func readLimited(r io.Reader) ([]byte, error) { return io.ReadAll(r) }
