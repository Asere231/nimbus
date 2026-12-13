package keyvault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Key and secret backup, and the restore that accepts what it produced.
// Certificates are in certbackup.go and share the blob.
//
// # What a backup IS
//
// `POST /keys/{name}/backup` answers an OPAQUE blob that `POST /keys/restore`
// accepts, and the same for secrets. It exists to move a key between vaults
// without the private half ever being readable by whoever carries it -- real
// Key Vault restricts a restore to the same geography and subscription, and
// the blob is sealed by the service with keys the client never sees.
//
// # The wire shape, settled from the SDK rather than the documentation
//
// azure-keyvault-secrets inside az 2.90.0 declares both ends with the wire
// key `value` and `"type": "base64"`. `_serialization.py`'s serialize_base64
// is `b64encode(attr).strip("=").replace("+","-").replace("/","_")`:
// base64url WITHOUT padding, which is Go's RawURLEncoding. Its deserializer
// re-pads, so it tolerates padding on the way IN, but what a client sends is
// unpadded -- so that is what Nimbus emits, and the value round-trips
// through the client's own deserializer byte for byte.
//
// # The semantics, from az's own help text
//
// `az keyvault key restore --help` states them, and they are the whole
// specification of the behaviour here: backup covers "all versions"; the key
// "is restored in its entirety with the same key name as it had when it was
// backed up" and "Individual versions of a key cannot be restored";
// "Restore will restore all versions and preserve version identifiers";
// "If the key name is not available in the target Key Vault, the RESTORE
// operation will be rejected"; and "the final key identifier will change if
// the key is restored to a different Vault".
//
// # Why the blob is sealed, and why it does not travel between installs
//
// The blob is the serialised PERSISTENCE form -- `persistedKey` or
// `persistedSecret`, which already carry every version with its identifier
// and a key's PKCS#8 bytes -- so "restore all versions and preserve version
// identifiers" falls out of reusing what `--persist` already writes rather
// than being implemented twice.
//
// Which means the plaintext contains the private key, so it MUST be sealed:
// an unsealed blob would hand the client the private half in base64, the one
// thing Key Vault never does. And TestNoResponseEverCarriesPrivateKeyMaterial
// would not catch that, because it searches for the JWK member NAMES at any
// depth and a base64 string has no members --
// TestABackupBlobDoesNotCarryReadablePrivateKeyMaterial exists for exactly
// that gap, and decodes the blob to look for the key's own DER.
//
// Sealing needs a secret, there is no secret shared between two Nimbus
// installs, and the only per-install secret available is the signing key. So
// a backup taken from one Nimbus CANNOT be restored into another, and that
// is not a choice made for convenience: it falls out of the only design that
// keeps the private half unreadable, and it happens to reproduce Azure's own
// subscription boundary. Sealing with a constant would make blobs portable
// and is deliberately not done -- it would be both less faithful and weaker.
// The refusal says so.

// SealLabel is the label Key Vault's backup sealing derives its secret
// under. Per-caller, so nothing else deriving from the same signing key
// shares this secret.
const SealLabel = "keyvault/backup"

// backupMagic prefixes a sealed blob. A blob that is not ours can then be
// refused as such rather than as a decryption failure, which are different
// things to be told: one means "this is not a Nimbus backup", the other
// "this one is not from THIS Nimbus, or has been edited".
var backupMagic = []byte("NIMBUSKV1")

// backupDoc is the sealed plaintext.
//
// Kind is inside the seal rather than beside it, so whoever holds a blob
// cannot restore a key as a secret by editing a field: the two are different
// resources with different permissions, and the document authenticates which
// it is.
type backupDoc struct {
	Kind string `json:"kind"` // "key", "secret" or "certificate"
	Name string `json:"name"`
	// A certificate's document fills all three.
	Key         *persistedKey    `json:"key,omitempty"`
	Secret      *persistedSecret `json:"secret,omitempty"`
	Certificate *Certificate     `json:"certificate,omitempty"`
}

// newSealSecret is the fallback when there is no signing key.
//
// Per PROCESS, which is the right lifetime for it: without a signing key
// there is no --home to derive from, and without --persist the vault does
// not survive a restart either, so a backup outliving the process would be a
// blob for a key that is gone.
func newSealSecret() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil
	}
	return b
}

// UseSigningKey derives the seal secret from the process's signing key,
// which is what makes a backup survive a restart: the key lives in --home,
// so the secret is the same in the next process even without --persist.
func (h *Handler) UseSigningKey(k *core.SigningKey) error {
	if k == nil {
		return nil
	}
	secret, err := k.Derive(SealLabel)
	if err != nil {
		return err
	}
	h.SealSecret = secret
	return nil
}

// sealBackup encrypts a document with AES-256-GCM under the seal secret.
//
// GCM rather than a plain cipher because the blob must be TAMPER-EVIDENT as
// well as unreadable: a restore has to refuse an edited blob rather than
// rebuild a key out of whatever the bytes decrypted to.
func (h *Handler) sealBackup(doc backupDoc) ([]byte, error) {
	if len(h.SealSecret) == 0 {
		return nil, errors.New("no seal secret")
	}
	plain, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(h.SealSecret)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte(nil), backupMagic...)
	out = append(out, nonce...)
	// The magic is authenticated as additional data, so a blob cannot be
	// re-labelled as a different format.
	return gcm.Seal(out, nonce, plain, backupMagic), nil
}

// openBackup is sealBackup's inverse, with the two refusals kept apart.
func (h *Handler) openBackup(blob []byte) (backupDoc, error) {
	var doc backupDoc
	if len(blob) < len(backupMagic) || string(blob[:len(backupMagic)]) != string(backupMagic) {
		return doc, errors.New("not a Nimbus Key Vault backup")
	}
	if len(h.SealSecret) == 0 {
		return doc, errors.New("no seal secret")
	}
	gcm, err := newGCM(h.SealSecret)
	if err != nil {
		return doc, err
	}
	rest := blob[len(backupMagic):]
	if len(rest) < gcm.NonceSize() {
		return doc, errors.New("not a Nimbus Key Vault backup")
	}
	nonce, ct := rest[:gcm.NonceSize()], rest[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ct, backupMagic)
	if err != nil {
		// Indistinguishable, and honestly so: a blob sealed by another
		// Nimbus and a blob that has been edited both fail the tag, and
		// nothing here can tell which. The message names both.
		return doc, errors.New("this backup was made by a different Nimbus, or has been modified " +
			"since: a backup is sealed with a secret derived from this Nimbus's own signing key, " +
			"so it can only be restored into the install that made it")
	}
	if err := json.Unmarshal(plain, &doc); err != nil {
		return doc, errors.New("not a Nimbus Key Vault backup")
	}
	return doc, nil
}

func newGCM(secret []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// writeBackup answers a backup response: `{"value": "<unpadded base64url>"}`.
func (h *Handler) writeBackup(w http.ResponseWriter, doc backupDoc) string {
	blob, err := h.sealBackup(doc)
	if err != nil {
		WriteError(w, 500, "InternalError", "Nimbus could not seal the backup: %v", err)
		return "keyvault: could not seal a backup: " + err.Error()
	}
	writeJSON(w, 200, map[string]any{"value": base64.RawURLEncoding.EncodeToString(blob)})
	return ""
}

// backupKey answers POST /keys/{name}/backup.
func (h *Handler) backupKey(w http.ResponseWriter, r *http.Request, v *Vault, name string) string {
	if r.Method != http.MethodPost {
		return methodNotAllowed(w, r)
	}
	k := v.Key(name)
	if k == nil {
		return h.keyNotFound(w, v, name)
	}
	// Every version, with its identifier: az's help says a backup covers
	// all of them and a restore preserves the identifiers.
	p := persistKey(k)
	return h.writeBackup(w, backupDoc{Kind: "key", Name: k.Name, Key: &p})
}

// backupSecret answers POST /secrets/{name}/backup.
func (h *Handler) backupSecret(w http.ResponseWriter, r *http.Request, v *Vault, name string) string {
	if r.Method != http.MethodPost {
		return methodNotAllowed(w, r)
	}
	sec := v.Secret(name)
	if sec == nil {
		return h.secretNotFound(w, v, name)
	}
	p := persistedSecret{Name: sec.Name, Versions: sec.Versions}
	return h.writeBackup(w, backupDoc{Kind: "secret", Name: sec.Name, Secret: &p})
}

// maxRestoreBody has room for the 500 versions Microsoft allows a backup
// (key-vault/general/backup, read 2026-12-13). A certificate is the largest:
// TestFiveHundredVersionsFitThroughARestore logs the size of one.
const maxRestoreBody = 32 << 20

// readBackupBlob reads the `value` out of a restore request.
func readBackupBlob(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	var body struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRestoreBody)).Decode(&body); err != nil {
		WriteError(w, 400, "BadParameter", "The restore request body is not valid JSON: %v", err)
		return nil, false
	}
	raw := body.Value
	if strings.TrimSpace(raw) == "" {
		WriteError(w, 400, "BadParameter", "The restore request carries no backup blob in \"value\".")
		return nil, false
	}
	// A client sends unpadded base64url, and padding is tolerated because
	// the SDK's own deserializer re-pads before decoding -- so refusing a
	// padded value would refuse something a hand-written client reasonably
	// sends.
	blob, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(raw, "="))
	if err != nil {
		if blob, err = base64.StdEncoding.DecodeString(raw); err != nil {
			WriteError(w, 400, "BadParameter",
				"The backup blob in \"value\" is not base64: %v", err)
			return nil, false
		}
	}
	return blob, true
}

// restoreKey answers POST /keys/restore. The name is INSIDE the blob, which
// is why this is a collection-level route and not a named one.
func (h *Handler) restoreKey(w http.ResponseWriter, r *http.Request, v *Vault) string {
	if r.Method != http.MethodPost {
		return methodNotAllowed(w, r)
	}
	blob, ok := readBackupBlob(w, r)
	if !ok {
		return "keyvault: unreadable restore request"
	}
	doc, err := h.openBackup(blob)
	if err != nil {
		WriteError(w, 400, "BadParameter", "%s", err.Error())
		return "keyvault: " + err.Error()
	}
	if doc.Kind != "key" || doc.Key == nil {
		WriteError(w, 400, "BadParameter",
			"That backup is of a %s, not a key.", describeKind(doc.Kind))
		return "keyvault: restore of a " + doc.Kind + " blob as a key"
	}
	k := restoreKey(*doc.Key)
	if k == nil {
		WriteError(w, 400, "BadParameter",
			"That backup's key material could not be read back.")
		return "keyvault: unreadable key material in a backup"
	}
	// "If the key name is not available in the target Key Vault, the
	// RESTORE operation will be rejected" -- and a soft-DELETED name is
	// not available either, because it can be recovered, so restoring
	// over it would make two different keys answer to one name.
	if taken, why := v.KeyNameTaken(k.Name); taken {
		WriteError(w, http.StatusConflict, "KeyNameUnavailable",
			"The key name %s is not available in this vault: %s. A restore does not "+
				"overwrite, as it would replace every version of a live key with an "+
				"older set.", k.Name, why)
		return "keyvault: restore over the existing key " + k.Name
	}
	v.PutRestoredKey(k)
	h.store.Save(v)
	ver := k.Versions[len(k.Versions)-1]
	writeJSON(w, 200, h.keyBundleJSON(v, k, ver))
	return ""
}

// restoreSecret answers POST /secrets/restore.
func (h *Handler) restoreSecret(w http.ResponseWriter, r *http.Request, v *Vault) string {
	if r.Method != http.MethodPost {
		return methodNotAllowed(w, r)
	}
	blob, ok := readBackupBlob(w, r)
	if !ok {
		return "keyvault: unreadable restore request"
	}
	doc, err := h.openBackup(blob)
	if err != nil {
		WriteError(w, 400, "BadParameter", "%s", err.Error())
		return "keyvault: " + err.Error()
	}
	if doc.Kind != "secret" || doc.Secret == nil {
		WriteError(w, 400, "BadParameter",
			"That backup is of a %s, not a secret.", describeKind(doc.Kind))
		return "keyvault: restore of a " + doc.Kind + " blob as a secret"
	}
	if len(doc.Secret.Versions) == 0 {
		WriteError(w, 400, "BadParameter", "That backup carries no secret versions.")
		return "keyvault: restore of an empty secret backup"
	}
	if taken, why := v.SecretNameTaken(doc.Secret.Name); taken {
		WriteError(w, http.StatusConflict, "SecretNameUnavailable",
			"The secret name %s is not available in this vault: %s. A restore does not "+
				"overwrite, as it would replace every version of a live secret with an "+
				"older set.", doc.Secret.Name, why)
		return "keyvault: restore over the existing secret " + doc.Secret.Name
	}
	sec := &Secret{Name: doc.Secret.Name, Versions: doc.Secret.Versions}
	v.PutRestoredSecret(sec)
	h.store.Save(v)
	ver := sec.Versions[len(sec.Versions)-1]
	writeJSON(w, 200, h.secretBundleJSON(v, sec, ver, true))
	return ""
}

// describeKind names what a blob turned out to hold, for a refusal.
func describeKind(kind string) string {
	switch kind {
	case "key", "secret", "certificate":
		return kind
	default:
		return "something Nimbus does not recognise"
	}
}
