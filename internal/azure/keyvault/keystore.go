package keyvault

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"fmt"
	"sort"
	"strings"
	"time"
)

// A vault's KEYS, kept apart from store.go because the two together ran past
// this project's 500-line limit -- and because a key is a different kind of
// thing from a secret despite sharing its shape: a secret is a value you get
// back, a key is material that stays here and is USED on your behalf.

// Key is a vault key, and the shape mirrors Secret deliberately: Key Vault
// never overwrites either of them, so both are a name with an ordered list of
// versions and the same soft-delete fields. Reusing the shape means the
// recycle-bin machinery proven for secrets works here unchanged.
type Key struct {
	Name     string
	Versions []*KeyVersion
	// Deleted is set when the key is in the vault's recycle bin.
	Deleted      time.Time
	RecoveryID   string
	ScheduledFor time.Time
	// Policy is the key's rotation policy, or nil when none was ever set
	// (rotation.go). It belongs to the KEY, not a version, so it moves to
	// the recycle bin and back with the key.
	Policy *RotationPolicy
}

// KeyVersion is one version of a key.
//
// The PRIVATE half lives here and is the one thing in this package that must
// never reach a response. It is held as a crypto key rather than bytes so that
// nothing has to re-parse it per operation, and so that the type system makes
// the RSA and EC cases distinct instead of leaving a tagged blob to be
// interpreted.
type KeyVersion struct {
	Version string
	Kty     string   // "RSA" or "EC"
	Curve   string   // EC only: "P-256", "P-384", "P-521"
	Ops     []string // key_ops, as the client declared them

	RSA *rsa.PrivateKey
	EC  *ecdsa.PrivateKey

	Tags      map[string]string
	Enabled   bool
	NotBefore *time.Time
	Expires   *time.Time
	Created   time.Time
	Updated   time.Time
}

// Public returns the public half, which is all a response may carry.
func (k *KeyVersion) Public() crypto.PublicKey {
	switch {
	case k.RSA != nil:
		return &k.RSA.PublicKey
	case k.EC != nil:
		return &k.EC.PublicKey
	}
	return nil
}

// Latest returns the newest version of a key, or nil.
func (k *Key) Latest() *KeyVersion {
	if len(k.Versions) == 0 {
		return nil
	}
	return k.Versions[len(k.Versions)-1]
}

// Version returns one version of a key by id, or nil.
func (k *Key) Version(id string) *KeyVersion {
	if id == "" {
		return k.Latest()
	}
	for _, v := range k.Versions {
		if strings.EqualFold(v.Version, id) {
			return v
		}
	}
	return nil
}

// CreateKey generates a new version of a key.
//
// The key material is GENERATED here and stored, never recomputed. That is
// not a breach of "derive, do not generate": that rule is about a value a
// client COMPARES between reads, and a stored key agrees with itself. What
// matters is that the JWK comes back byte-identical every time, which it does
// because the same key is serialised each read -- regenerating per read would
// make every plan want a change.
func (v *Vault) CreateKey(name, kty, curve string, size int, ops []string, tags map[string]string, attrs Attributes) (*KeyVersion, error) {
	ver, err := newKeyVersion(kty, curve, size, ops, tags, attrs)
	if err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.addKeyVersion(name, ver)
	return ver.snapshot(), nil
}

// newKeyVersion generates a version and stores it nowhere. A certificate
// needs that: it is signed with a key that may not be stored until all three
// of its objects can be.
func newKeyVersion(kty, curve string, size int, ops []string, tags map[string]string, attrs Attributes) (*KeyVersion, error) {
	ver := &KeyVersion{
		Version: newVersion(),
		Kty:     kty,
		Curve:   curve,
		Ops:     ops,
		Tags:    tags,
		Enabled: true,
		Created: time.Now().UTC(),
		Updated: time.Now().UTC(),
	}
	if err := generateMaterial(ver, size); err != nil {
		return nil, err
	}
	applyAttrs(ver, attrs)
	return ver, nil
}

// generateMaterial makes a version's private key from its Kty and Curve.
// Shared by create and rotate, so a rotated version is made exactly the way
// the first one was.
func generateMaterial(ver *KeyVersion, size int) error {
	switch ver.Kty {
	case "RSA":
		k, err := rsa.GenerateKey(rand.Reader, size)
		if err != nil {
			return err
		}
		ver.RSA = k
	case "EC":
		c, err := curveFor(ver.Curve)
		if err != nil {
			return err
		}
		k, err := ecdsa.GenerateKey(c, rand.Reader)
		if err != nil {
			return err
		}
		ver.EC = k
	}
	return nil
}

// AddKeyVersion stores a ready-made version, making the key if needed. Import
// needs this: the material comes from the client rather than from
// generateMaterial, so there is nothing for CreateKey to generate.
func (v *Vault) AddKeyVersion(name string, ver *KeyVersion) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.addKeyVersion(name, ver)
}

// addKeyVersion stores a version, making the key if needed. The caller holds
// the vault's lock.
func (v *Vault) addKeyVersion(name string, ver *KeyVersion) {
	k := v.Keys[strings.ToLower(name)]
	if k == nil {
		k = &Key{Name: name}
		v.Keys[strings.ToLower(name)] = k
	}
	k.Versions = append(k.Versions, ver)
}

func applyAttrs(ver *KeyVersion, attrs Attributes) {
	if attrs.Enabled != nil {
		ver.Enabled = *attrs.Enabled
	}
	ver.NotBefore, ver.Expires = attrs.NotBefore, attrs.Expires
}

// snapshot copies a key, so that a reader is not looking at one a write is
// changing. Every accessor below hands one out.
//
// This copies ONE LEVEL DEEPER than a certificate's snapshot, and the
// difference is not an inconsistency. A certificate's versions are immutable
// once stored -- its PATCH handler is inert -- so sharing them is safe there.
// A KEY's are not: UpdateKey mutates a stored version's Ops, Tags and
// attributes in place, which is exactly the race this exists for. Measured
// 2026-12-17, eleven data races from eight readers marshalling versions while
// eight writers ran UpdateKey; the gap had been recorded as read-in-the-code
// and not reproduced, because the earlier attempt marshalled the KEY, where
// the mutation lands on the VERSION.
//
// The Policy pointer is copied as a pointer, not cloned: SetRotationPolicy
// REPLACES k.Policy rather than mutating what is there, so a reader holding
// the old one is reading a policy that was real when it was read. nil stays
// nil.
func (k *Key) snapshot() *Key {
	if k == nil {
		return nil
	}
	out := *k
	out.Versions = make([]*KeyVersion, len(k.Versions))
	for i, ver := range k.Versions {
		out.Versions[i] = ver.snapshot()
	}
	return &out
}

// snapshot copies one key version. The private half is copied as the
// interface value it is -- a crypto key is not mutated in place anywhere --
// and Ops and Tags get their own copies, because UpdateKey replaces both and
// a reader must not see half of a replacement.
func (ver *KeyVersion) snapshot() *KeyVersion {
	if ver == nil {
		return nil
	}
	out := *ver
	out.Ops = append([]string(nil), ver.Ops...)
	if ver.Tags != nil {
		out.Tags = make(map[string]string, len(ver.Tags))
		for k, v := range ver.Tags {
			out.Tags[k] = v
		}
	}
	return &out
}

// Key returns a live key, or nil.
func (v *Vault) Key(name string) *Key {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.Keys[strings.ToLower(name)].snapshot()
}

// DeletedKey returns a key from the recycle bin, or nil.
func (v *Vault) DeletedKey(name string) *Key {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.DeletedKeys[strings.ToLower(name)].snapshot()
}

// ListKeys returns the live keys, by name.
func (v *Vault) ListKeys() []*Key {
	v.mu.Lock()
	defer v.mu.Unlock()
	return sortedKeys(v.Keys)
}

// ListDeletedKeys returns the recycle bin, by name.
func (v *Vault) ListDeletedKeys() []*Key {
	v.mu.Lock()
	defer v.mu.Unlock()
	return sortedKeys(v.DeletedKeys)
}

func sortedKeys(m map[string]*Key) []*Key {
	out := make([]*Key, 0, len(m))
	for _, k := range m {
		out = append(out, k.snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// DeleteKey moves a key to the recycle bin and returns it, or nil if there
// was no such key.
func (v *Vault) DeleteKey(name, recoveryID string, retention time.Duration) *Key {
	v.mu.Lock()
	defer v.mu.Unlock()
	k := v.Keys[strings.ToLower(name)]
	if k == nil {
		return nil
	}
	delete(v.Keys, strings.ToLower(name))
	k.Deleted = time.Now().UTC()
	k.ScheduledFor = k.Deleted.Add(retention)
	k.RecoveryID = recoveryID
	v.DeletedKeys[strings.ToLower(name)] = k
	return k.snapshot()
}

// RecoverKey brings a key back out of the recycle bin.
func (v *Vault) RecoverKey(name string) *Key {
	v.mu.Lock()
	defer v.mu.Unlock()
	k := v.DeletedKeys[strings.ToLower(name)]
	if k == nil {
		return nil
	}
	delete(v.DeletedKeys, strings.ToLower(name))
	k.Deleted = time.Time{}
	k.ScheduledFor = time.Time{}
	v.Keys[strings.ToLower(name)] = k
	return k.snapshot()
}

// PurgeKey removes a key from the recycle bin for good.
func (v *Vault) PurgeKey(name string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.DeletedKeys[strings.ToLower(name)]; !ok {
		return false
	}
	delete(v.DeletedKeys, strings.ToLower(name))
	return true
}

// UpdateKey changes a version's attributes, ops or tags in place.
func (v *Vault) UpdateKey(name, version string, ops []string, tags map[string]string, attrs Attributes) *KeyVersion {
	v.mu.Lock()
	defer v.mu.Unlock()
	k := v.Keys[strings.ToLower(name)]
	if k == nil {
		return nil
	}
	ver := k.Version(version)
	if ver == nil {
		return nil
	}
	if ops != nil {
		ver.Ops = ops
	}
	if tags != nil {
		ver.Tags = tags
	}
	applyAttrs(ver, attrs)
	ver.Updated = time.Now().UTC()
	return ver.snapshot()
}

// curveFor maps Azure's curve names to the stdlib's curves.
//
// P-256K (secp256k1) is deliberately absent: it is a real Azure curve and the
// Go standard library does not implement it, and the stdlib-only rule is not
// negotiable. Refused by name rather than silently substituted with P-256,
// which would produce signatures nothing could verify.
func curveFor(name string) (elliptic.Curve, error) {
	switch name {
	case "P-256":
		return elliptic.P256(), nil
	case "P-384":
		return elliptic.P384(), nil
	case "P-521":
		return elliptic.P521(), nil
	case "P-256K", "SECP256K1":
		return nil, fmt.Errorf("curve %s is not implemented: the Go standard library has no secp256k1, "+
			"and Nimbus does not add cryptographic dependencies", name)
	}
	return nil, fmt.Errorf("unknown curve %q", name)
}

// persistKey and restoreKey convert a key to and from its on-disk form.
//
// The private half travels as PKCS#8 DER, which crypto/x509 can write and
// read for both RSA and ECDSA -- so one field covers both key types and
// nothing has to branch on kty to serialise. A version whose material cannot
// be parsed back is DROPPED and counted as ignored rather than restored
// without a private half: a key that exists and cannot sign is worse than one
// that is reported missing, because the first fails at the moment it is used
// and the second fails when it is looked for.
func persistKey(k *Key) persistedKey {
	out := persistedKey{
		Name: k.Name, Deleted: k.Deleted,
		RecoveryID: k.RecoveryID, ScheduledFor: k.ScheduledFor,
		Policy: k.Policy,
	}
	for _, ver := range k.Versions {
		var priv any
		switch {
		case ver.RSA != nil:
			priv = ver.RSA
		case ver.EC != nil:
			priv = ver.EC
		default:
			continue
		}
		der, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			continue
		}
		out.Versions = append(out.Versions, persistedKeyVersion{
			Version: ver.Version, Kty: ver.Kty, Curve: ver.Curve, Ops: ver.Ops,
			PKCS8: der, Tags: ver.Tags, Enabled: ver.Enabled,
			NotBefore: ver.NotBefore, Expires: ver.Expires,
			Created: ver.Created, Updated: ver.Updated,
		})
	}
	return out
}

func restoreKey(p persistedKey) *Key {
	k := &Key{
		Name: p.Name, Deleted: p.Deleted,
		RecoveryID: p.RecoveryID, ScheduledFor: p.ScheduledFor,
		Policy: p.Policy,
	}
	for _, pv := range p.Versions {
		priv, err := x509.ParsePKCS8PrivateKey(pv.PKCS8)
		if err != nil {
			continue
		}
		ver := &KeyVersion{
			Version: pv.Version, Kty: pv.Kty, Curve: pv.Curve, Ops: pv.Ops,
			Tags: pv.Tags, Enabled: pv.Enabled,
			NotBefore: pv.NotBefore, Expires: pv.Expires,
			Created: pv.Created, Updated: pv.Updated,
		}
		switch t := priv.(type) {
		case *rsa.PrivateKey:
			ver.RSA = t
		case *ecdsa.PrivateKey:
			ver.EC = t
		default:
			continue
		}
		k.Versions = append(k.Versions, ver)
	}
	if len(k.Versions) == 0 {
		return nil
	}
	return k
}

// KeyNameTaken reports whether a key name is unavailable in this vault, and
// why -- which is the question a RESTORE asks. az's help: "If the key name
// is not available in the target Key Vault, the RESTORE operation will be
// rejected."
//
// A soft-DELETED name is taken too, and that is the half worth stating: a
// deleted key can be recovered, so restoring over its name would leave two
// different keys answering to one name, with a recover putting back the one
// nobody expected.
func (v *Vault) KeyNameTaken(name string) (bool, string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	low := strings.ToLower(name)
	if v.Keys[low] != nil {
		return true, "a key of that name already exists"
	}
	if v.DeletedKeys[low] != nil {
		return true, "a key of that name is deleted but recoverable; recover or purge it first"
	}
	return false, ""
}

// PutRestoredKey installs a key restored from a backup, versions and all.
//
// A whole KEY rather than a version, because that is what a restore is: az's
// help says individual versions cannot be restored and the key comes back
// "in its entirety with the same key name". The caller has already
// established the name is free.
func (v *Vault) PutRestoredKey(k *Key) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.Keys[strings.ToLower(k.Name)] = k
}
