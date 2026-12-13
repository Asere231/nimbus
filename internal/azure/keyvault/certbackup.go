package keyvault

import (
	"net/http"
	"strings"
	"time"
)

// Certificate backup and restore. backup.go has the blob's wire shape and why
// it is sealed; this is what a certificate adds, which is that it is three
// objects under one name.
//
// # What Microsoft says, and what it does not (read 2026-12-13)
//
// The REST reference: a backup downloads "All versions of the certificate",
// and a restore brings back the certificate "and all its versions".
// azure-keyvault-certificates inside az 2.90.0: "If the certificate's name is
// already in use, restoring it will fail."
//
// No page says the key and the secret travel with it. That is inferred: the
// certificate holds only the public half, so without them a restore would
// give back something no TLS server can use, with a kid and a sid that name
// nothing. No page says either that a certificate's version identifiers are
// kept; az's help says it of keys, and kid and sid are versioned, so Nimbus
// keeps all three kinds.
//
// The vault's certificate CONTACTS are not in the blob: they belong to the
// vault and not to any one certificate.

// missingHalf says which of the objects a certificate needs is not there: a
// key and a secret that hold every version its own versions name. "" if it is
// whole.
func missingHalf(c *Certificate, hasKey, hasSecret func(version string) bool) string {
	var key, secret bool
	for _, cv := range c.Versions {
		key = key || !hasKey(cv.KeyVersion)
		secret = secret || !hasSecret(cv.SecretVersion)
	}
	switch {
	case key && secret:
		return "its key and its secret"
	case key:
		return "its key"
	case secret:
		return "its secret"
	}
	return ""
}

// certificateBackup copies a certificate, its key and its secret as they are
// at one moment, or says what is missing. ok is false if there is no such
// certificate.
//
// The versions are copied because the caller serialises them after the lock
// is released, and an update changes a secret's version in place.
func (v *Vault) certificateBackup(name string) (doc backupDoc, missing string, ok bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	low := strings.ToLower(name)
	c, k, s := v.Certs[low], v.Keys[low], v.Secrets[low]
	if c == nil {
		return doc, "", false
	}
	missing = missingHalf(c,
		func(id string) bool { return k != nil && k.Version(id) != nil },
		func(id string) bool { return s != nil && s.Version(id) != nil })
	if missing != "" {
		return doc, missing, true
	}

	// Fields named one by one, so the recycle-bin ones are left behind: a
	// recovered object still carries a recovery id, which names this vault.
	cert := &Certificate{Name: c.Name, RequestID: c.RequestID}
	for _, cv := range c.Versions {
		one := *cv
		cert.Versions = append(cert.Versions, &one)
	}
	secret := persistedSecret{Name: s.Name}
	for _, sv := range s.Versions {
		one := *sv
		secret.Versions = append(secret.Versions, &one)
	}
	key := persistKey(k)
	key.Deleted, key.ScheduledFor, key.RecoveryID = time.Time{}, time.Time{}, ""
	return backupDoc{Kind: "certificate", Name: c.Name, Certificate: cert, Key: &key, Secret: &secret}, "", true
}

// putRestoredCertificate stores all three objects, or none of them and says
// what holds the name. One lock over the check and the writes, so nothing can
// take the name between them and no refusal leaves a half behind.
func (v *Vault) putRestoredCertificate(c *Certificate, k *Key, s *Secret) (blocked string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	low := strings.ToLower(c.Name)
	if blocked := v.certificateNameBlocker(low, false); blocked != "" {
		return blocked
	}
	v.Certs[low], v.Keys[low], v.Secrets[low] = c, k, s
	return ""
}

// backupCertificate answers POST /certificates/{name}/backup.
func (h *Handler) backupCertificate(w http.ResponseWriter, r *http.Request, v *Vault, name string) string {
	if r.Method != http.MethodPost {
		return methodNotAllowed(w, r)
	}
	doc, missing, ok := v.certificateBackup(name)
	if !ok {
		return h.certNotFound(w, v, name)
	}
	if missing != "" {
		// Nimbus's choice, as the status is: no page covers it. A backup
		// that cannot be restored to a working certificate is found out on
		// the day it is needed.
		WriteError(w, http.StatusConflict, "Conflict",
			"Certificate %s cannot be backed up: %s of the same name is missing from this vault, or lacks a "+
				"version the certificate uses. Recover it first; without it the backup would restore a "+
				"certificate nobody can use.", name, missing)
		return "keyvault: backup of certificate " + name + " without " + missing
	}
	return h.writeBackup(w, doc)
}

// restoreCertificate answers POST /certificates/restore.
func (h *Handler) restoreCertificate(w http.ResponseWriter, r *http.Request, v *Vault) string {
	blob, ok := readBackupBlob(w, r)
	if !ok {
		return "keyvault: unreadable restore request"
	}
	doc, err := h.openBackup(blob)
	if err != nil {
		WriteError(w, 400, "BadParameter", "%s", err.Error())
		return "keyvault: " + err.Error()
	}
	if doc.Kind != "certificate" || doc.Certificate == nil {
		WriteError(w, 400, "BadParameter",
			"That backup is of a %s, not a certificate.", describeKind(doc.Kind))
		return "keyvault: restore of a " + doc.Kind + " blob as a certificate"
	}
	var k *Key
	if doc.Key != nil {
		k = restoreKey(*doc.Key)
	}
	s := &Secret{Name: doc.Name}
	if doc.Secret != nil {
		s.Versions = doc.Secret.Versions
	}
	c := doc.Certificate
	missing := missingHalf(c,
		func(id string) bool { return k != nil && k.Version(id) != nil },
		func(id string) bool { return s.Version(id) != nil })
	if len(c.Versions) == 0 {
		missing = "every version"
	}
	if missing != "" {
		WriteError(w, 400, "BadParameter",
			"That backup does not hold a whole certificate: %s could not be read back.", missing)
		return "keyvault: restore of an incomplete certificate backup"
	}
	if blocked := v.putRestoredCertificate(c, k, s); blocked != "" {
		// The status and the code are Nimbus's, as KeyNameUnavailable is.
		WriteError(w, http.StatusConflict, "CertificateNameUnavailable",
			"The certificate name %s is not available in this vault: %s. A certificate is restored with its "+
				"key and its secret under the same name, and a restore does not overwrite.", c.Name, blocked)
		return "keyvault: restore over a taken name: " + c.Name
	}
	h.store.Save(v)
	writeJSON(w, 200, h.certBundleJSON(v, c, c.Latest()))
	return "restored certificate " + c.Name
}
