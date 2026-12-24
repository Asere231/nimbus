package gcp

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"
)

// The keys an object is encrypted with: one the client sends with each request
// (docs.cloud.google.com/storage/docs/encryption/customer-supplied-keys), or
// one in Cloud KMS that Cloud Storage's own agent uses
// (.../encryption/customer-managed-keys), both read 2026-12-24.
//
// What a client can see is who can read the object, and that is what is kept
// here. The bytes themselves lie in Nimbus's data directory as they came.

// objectSeal is what an object is encrypted with. Both empty is Google's own
// default.
type objectSeal struct {
	csek string // the base64 SHA-256 of the client's key
	kms  string // the version of a Cloud KMS key
}

func sealOf(meta map[string]any) objectSeal {
	return objectSeal{csek: str(mapOf(meta["customerEncryption"])["keySha256"]), kms: str(meta["kmsKeyName"])}
}

func (o objectSeal) onto(doc map[string]any) {
	if o.csek != "" {
		doc["customerEncryption"] = map[string]any{"encryptionAlgorithm": "AES256", "keySha256": o.csek}
	}
	if o.kms != "" {
		doc["kmsKeyName"] = o.kms
	}
}

// Which of the three ways a bucket refuses, and the names of its settings.
var enforcementConfigs = []string{"googleManagedEncryptionEnforcementConfig", "customerManagedEncryptionEnforcementConfig", "customerSuppliedEncryptionEnforcementConfig"}

func (o objectSeal) config() string {
	switch {
	case o.csek != "":
		return enforcementConfigs[2]
	case o.kms != "":
		return enforcementConfigs[1]
	}
	return enforcementConfigs[0]
}

// allowedIn refuses a kind of encryption the bucket's settings rule out.
func (o objectSeal) allowedIn(b bucketRules) *apiError {
	if str(mapOf(b.encryption[o.config()])["restrictionMode"]) == "FullyRestricted" {
		return preconditionFailed("The bucket %s does not allow new objects with this encryption: its %s is FullyRestricted", b.name, o.config())
	}
	return nil
}

const (
	csekHeaders       = "X-Goog-Encryption-"
	csekSourceHeaders = "X-Goog-Copy-Source-Encryption-"
)

// suppliedKey is the hash of the key a request carries, or "" for none.
func suppliedKey(r *http.Request, headers string) (string, *apiError) {
	algorithm, key, sum := r.Header.Get(headers+"Algorithm"), r.Header.Get(headers+"Key"), r.Header.Get(headers+"Key-Sha256")
	if algorithm == "" && key == "" && sum == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	hash := sha256.Sum256(raw)
	if algorithm != "AES256" || err != nil || len(raw) != 32 {
		return "", badRequest("A customer-supplied key is a base64 AES-256 key with the algorithm AES256")
	}
	if sum != base64.StdEncoding.EncodeToString(hash[:]) {
		return "", badRequest("The provided encryption key does not match its SHA-256 hash")
	}
	return sum, nil
}

// sealWith decides what a new object is encrypted with: the key the request
// carries, the Cloud KMS key it names, or the bucket's own.
func (s *Server) sealWith(r *http.Request, b *bucketRules, kmsKey string) *apiError {
	csek, aerr := suppliedKey(r, csekHeaders)
	if aerr != nil {
		return aerr
	}
	if csek != "" && kmsKey != "" {
		return badRequest("An object is encrypted with a customer-supplied key or a Cloud KMS key, and not both")
	}
	b.seal = objectSeal{csek: csek}
	if csek == "" {
		if kmsKey == "" {
			kmsKey = str(b.encryption["defaultKmsKeyName"])
		}
		if kmsKey != "" {
			if b.seal.kms, aerr = s.sealingVersion(kmsKey, b.location, storageAgent()); aerr != nil {
				return aerr
			}
		}
	}
	return b.seal.allowedIn(*b)
}

// sealingVersion is the version of a Cloud KMS key that encrypts now, if the
// key is where it has to be and the service's agent may use it.
func (s *Server) sealingVersion(name, location, agent string) (string, *apiError) {
	p, ok := kmsPathOf(append([]string{"v1"}, strings.Split(name, "/")...))
	if !ok || p.collection != "cryptoKeys" || p.id == "" || p.verb != "" {
		return "", badRequest("%q is not the name of a Cloud KMS key: projects/{project}/locations/{location}/keyRings/{ring}/cryptoKeys/{key}", name)
	}
	key, aerr := s.loadKMS(name)
	if aerr != nil {
		return "", aerr
	}
	if location != "" && !eqFold(p.location, location) {
		return "", badRequest("The Cloud KMS key %s is in %s and the bucket is in %s; they must be in the same location", name, p.location, strings.ToLower(location))
	}
	if aerr := s.agentMay(agent, "useToEncrypt", name); aerr != nil {
		return "", aerr
	}
	id := str(key["nimbusPrimary"])
	if _, aerr := usableVersion(key, id); aerr != nil {
		return "", aerr
	}
	return name + "/cryptoKeyVersions/" + id, nil
}

// agentMay is whether a service's own agent may use a key.
func (s *Server) agentMay(agent, use, key string) *apiError {
	permission := "cloudkms.cryptoKeyVersions." + use
	if !s.cfg.EnforceIAM {
		return nil
	}
	if denial, _ := s.decide("serviceAccount:"+agent, permission, key, resourceAttributes(permission, key, key)); denial != nil {
		return forbidden("Permission denied on Cloud KMS key. Please ensure that "+agent+" has been authorized to use this key: %s", denial.Message)
	}
	return nil
}

// unseal reports whether a request may read what an object holds. headers says
// where it carries a key of its own.
func (s *Server) unseal(r *http.Request, headers string, meta map[string]any) *apiError {
	given, seal := "", sealOf(meta)
	if r != nil {
		var aerr *apiError
		if given, aerr = suppliedKey(r, headers); aerr != nil {
			return aerr
		}
	}
	switch {
	case seal.csek == "" && given != "":
		return badRequest("The target object is not encrypted by a customer-supplied encryption key.")
	case seal.csek != "" && given == "":
		return badRequest("The target object is encrypted by a customer-supplied encryption key.")
	case seal.csek != given:
		return badRequest("The provided encryption key is incorrect.")
	case seal.kms == "":
		return nil
	}
	name, id, _ := strings.Cut(seal.kms, "/cryptoKeyVersions/")
	key, aerr := s.loadKMS(name)
	if aerr != nil {
		return aerr
	}
	if _, aerr := usableVersion(key, id); aerr != nil {
		return aerr
	}
	return s.agentMay(storageAgent(), "useToDecrypt", name)
}

func withoutHashes(doc map[string]any) {
	if seal := sealOf(doc); seal != (objectSeal{}) {
		delete(doc, "md5Hash")
		delete(doc, "crc32c")
	}
}

// settleEncryption checks a bucket's encryption settings. The key they name is
// checked by mayDefaultTo, outside the store's lock.
func settleEncryption(old, doc map[string]any, now time.Time) *apiError {
	if doc["encryption"] == nil {
		delete(doc, "encryption")
		return nil
	}
	next := map[string]any{}
	given := mapOf(doc["encryption"])
	if key := str(given["defaultKmsKeyName"]); key != "" {
		next["defaultKmsKeyName"] = key
	}
	for _, field := range enforcementConfigs {
		if given[field] == nil {
			continue
		}
		mode, was := str(mapOf(given[field])["restrictionMode"]), mapOf(old[field])
		if mode != "FullyRestricted" && mode != "NotRestricted" {
			return badRequest("The restrictionMode of %s is NotRestricted or FullyRestricted", field)
		}
		cfg := map[string]any{"restrictionMode": mode, "effectiveTime": was["effectiveTime"]}
		if was["restrictionMode"] != mode {
			cfg["effectiveTime"] = now.UTC().Format("2006-01-02T15:04:05.000Z")
		}
		next[field] = cfg
	}
	if doc["encryption"] = next; len(next) == 0 {
		delete(doc, "encryption")
	}
	return nil
}

// mayDefaultTo refuses a bucket default key that no object could be encrypted
// with.
func (s *Server) mayDefaultTo(change map[string]any, location string) *apiError {
	key := str(mapOf(change["encryption"])["defaultKmsKeyName"])
	if key == "" {
		return nil
	}
	_, aerr := s.sealingVersion(key, orDefaultString(location, "US"), storageAgent())
	return aerr
}
