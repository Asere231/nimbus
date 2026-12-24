package gcp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Cloud KMS, as much of it as encrypts something: key rings, symmetric keys
// kept in software, their versions, encrypt and decrypt
// (docs.cloud.google.com/kms/docs/reference/rest/v1, read 2026-12-24).
// Asymmetric, MAC, raw, imported, HSM and external keys are refused by name.
//
// A version's key material is never stored. It is worked out from a random
// salt on the version and a secret that only this Nimbus has, so state.json
// does not decrypt anything by itself, and destroying a version is throwing
// its salt away.

const (
	TypeKeyRing   = "cloudkms.googleapis.com/KeyRing"
	TypeCryptoKey = "cloudkms.googleapis.com/CryptoKey"

	symmetricAlgorithm = "GOOGLE_SYMMETRIC_ENCRYPTION"
	kmsVersionsField   = "nimbusVersions"
	kmsMaxPlain        = 64 << 10

	kmsEnabled, kmsDisabled           = "ENABLED", "DISABLED"
	kmsDestroyScheduled, kmsDestroyed = "DESTROY_SCHEDULED", "DESTROYED"
)

var kmsID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,63}$`)

// kmsPath is an address under keyRings, with "" for what it does not name.
type kmsPath struct {
	collection string // keyRings, cryptoKeys or cryptoKeyVersions
	parent     string // the resource the collection belongs to
	id         string // empty for the collection itself
	location   string
	verb       string // after the colon
}

func (p kmsPath) name() string { return p.parent + "/" + p.collection + "/" + p.id }

// kmsPathOf reads /v1/projects/{p}/locations/{l}/keyRings...
func kmsPathOf(parts []string) (kmsPath, bool) {
	parts = append([]string{}, versioned(parts)...)
	n := len(parts)
	if n < 6 || parts[3] != "locations" || strings.TrimSuffix(parts[5], ":") != "keyRings" {
		return kmsPath{}, false
	}
	p := kmsPath{location: parts[4]}
	parts[n-1], p.verb = trimVerb(parts[n-1])
	want := []string{"keyRings", "cryptoKeys", "cryptoKeyVersions"}
	i := (n - 6) / 2
	if i >= len(want) {
		return kmsPath{}, false
	}
	for j := 0; j <= i; j++ {
		if parts[5+2*j] != want[j] {
			return kmsPath{}, false
		}
	}
	p.collection = want[i]
	p.parent = strings.Join(parts[1:5+2*i], "/")
	if n%2 == 1 {
		p.id = parts[n-1]
	}
	return p, true
}

// kmsPermission is what each method's own page asks for.
func kmsPermission(r *http.Request, p kmsPath) (permission, resource string) {
	collection, verb := p.collection, p.verb
	switch {
	case verb == "encrypt":
		collection, verb = "cryptoKeyVersions", "useToEncrypt"
	case verb == "decrypt":
		collection, verb = "cryptoKeyVersions", "useToDecrypt"
	case verb == "updatePrimaryVersion":
		verb = "update"
	case verb == "":
		verb = verbFor(r, p.id != "", "")
	}
	resource = p.name()
	if p.id == "" {
		resource = p.parent
		if p.collection == "keyRings" {
			resource = "the project"
		}
	}
	return "cloudkms." + collection + "." + verb, resource
}

func (s *Server) serveKMS(w http.ResponseWriter, r *http.Request, parts []string) string {
	p, ok := kmsPathOf(parts)
	aerr := notFound("Nimbus does not serve %s: of Cloud KMS it has key rings, symmetric keys and their versions", r.URL.Path)
	if ok {
		aerr = s.kmsRequest(w, r, p)
	}
	if aerr != nil {
		writeError(w, aerr)
		return "kms: " + aerr.Message
	}
	return ""
}

func (s *Server) kmsRequest(w http.ResponseWriter, r *http.Request, p kmsPath) *apiError {
	method := r.Method
	if p.verb != "" && p.id != "" {
		if p.collection != "cryptoKeyVersions" {
			if _, aerr := s.loadKMS(p.name()); aerr != nil {
				return aerr
			}
			if aerr, ok := s.serveIAMVerb(w, r, resourcePolicyPlace(p.name()), p.name(), p.verb); ok {
				return aerr
			}
		}
		if method == http.MethodPost {
			switch p.collection + ":" + p.verb {
			case "cryptoKeys:encrypt", "cryptoKeyVersions:encrypt":
				return s.kmsEncrypt(w, r, p)
			case "cryptoKeys:decrypt":
				return s.kmsDecrypt(w, r, p.name())
			case "cryptoKeys:updatePrimaryVersion":
				return s.kmsSetPrimary(w, r, p.name())
			case "cryptoKeyVersions:destroy":
				return s.kmsDestroy(w, p)
			case "cryptoKeyVersions:restore":
				return s.kmsRestore(w, p)
			}
		}
		return notFound("Nimbus does not serve :%s of Cloud KMS", p.verb)
	}
	switch {
	case p.id == "" && method == http.MethodGet:
		return s.kmsList(w, r, p)
	case p.id == "" && method == http.MethodPost:
		return s.kmsCreate(w, r, p)
	case p.id != "" && method == http.MethodGet:
		doc, aerr := s.kmsDoc(p)
		if aerr == nil {
			writeJSON(w, http.StatusOK, doc)
		}
		return aerr
	case p.id != "" && method == http.MethodPatch && p.collection != "keyRings":
		return s.kmsPatch(w, r, p)
	}
	return errorf(http.StatusMethodNotAllowed, "methodNotAllowed", "INVALID_ARGUMENT", "Nimbus does not serve %s on Cloud KMS %s", method, p.collection)
}

// loadKMS is a key ring or a key as it is stored.
func (s *Server) loadKMS(name string) (map[string]any, *apiError) {
	res, err := s.store.Get(name)
	var body map[string]any
	if err != nil || json.Unmarshal(res.Body, &body) != nil {
		return nil, notFound("%s not found.", name)
	}
	return body, nil
}

// kmsDoc is one resource as a client reads it.
func (s *Server) kmsDoc(p kmsPath) (map[string]any, *apiError) {
	if p.collection != "cryptoKeyVersions" {
		body, aerr := s.loadKMS(p.name())
		if aerr != nil {
			return nil, aerr
		}
		return shownKey(body), nil
	}
	key, aerr := s.loadKMS(p.parent)
	if aerr != nil {
		return nil, aerr
	}
	if v := versionOf(key, p.id); v != nil {
		return shownVersion(key, v), nil
	}
	return nil, notFound("%s not found.", p.name())
}

func versionsOf(key map[string]any) []map[string]any {
	list, _ := key[kmsVersionsField].([]any)
	out := make([]map[string]any, 0, len(list))
	for _, v := range list {
		out = append(out, mapOf(v))
	}
	return out
}

func versionOf(key map[string]any, id string) map[string]any {
	for _, v := range versionsOf(key) {
		if str(v["id"]) == id {
			return v
		}
	}
	return nil
}

func shownVersion(key, v map[string]any) map[string]any {
	out := cloneMap(v)
	delete(out, "id")
	delete(out, "salt")
	out["name"] = str(key["name"]) + "/cryptoKeyVersions/" + str(v["id"])
	out["protectionLevel"], out["algorithm"] = "SOFTWARE", symmetricAlgorithm
	return out
}

func shownKey(body map[string]any) map[string]any {
	out := cloneMap(body)
	if v := versionOf(body, str(body["nimbusPrimary"])); v != nil {
		out["primary"] = shownVersion(body, v)
	}
	return dropPrivate(out)
}

func (s *Server) kmsList(w http.ResponseWriter, r *http.Request, p kmsPath) *apiError {
	q := r.URL.Query()
	if q.Get("filter") != "" || q.Get("orderBy") != "" {
		return badRequest("Nimbus does not serve filter and orderBy on a Cloud KMS list")
	}
	var entries []listEntry
	switch p.collection {
	case "cryptoKeyVersions":
		key, aerr := s.loadKMS(p.parent)
		if aerr != nil {
			return aerr
		}
		for _, v := range versionsOf(key) {
			entries = append(entries, listEntry{generation: decimalOf(v["id"]), meta: shownVersion(key, v)})
		}
	default:
		kind := TypeKeyRing
		if p.collection == "cryptoKeys" {
			kind = TypeCryptoKey
			if _, aerr := s.loadKMS(p.parent); aerr != nil {
				return aerr
			}
		}
		for _, res := range s.store.List(func(r *core.Resource) bool {
			return r.Type == kind && strings.HasPrefix(r.ID, p.parent+"/"+p.collection+"/")
		}) {
			var body map[string]any
			if json.Unmarshal(res.Body, &body) == nil {
				entries = append(entries, listEntry{key: res.Name, meta: shownKey(body)})
			}
		}
	}
	total := len(entries)
	page, next, aerr := objectPage(entries, q.Get("pageSize"), q.Get("pageToken"))
	if aerr != nil {
		return aerr
	}
	out := map[string]any{"totalSize": total}
	items := []any{}
	for _, e := range page {
		items = append(items, e.meta)
	}
	if len(items) > 0 {
		out[p.collection] = items
	}
	if next != "" {
		out["nextPageToken"] = next
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) kmsCreate(w http.ResponseWriter, r *http.Request, p kmsPath) *apiError {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	if p.collection == "cryptoKeyVersions" {
		return s.kmsNewVersion(w, p.parent, body)
	}
	q := r.URL.Query()
	kind, parent := TypeKeyRing, s.projectSelfLink()
	p.id = q.Get("keyRingId")
	doc := map[string]any{"createTime": timestamp()}
	if p.collection == "cryptoKeys" {
		kind, parent, p.id = TypeCryptoKey, p.parent, q.Get("cryptoKeyId")
		if _, aerr := s.loadKMS(p.parent); aerr != nil {
			return aerr
		}
		for _, field := range []string{"purpose", "labels", "versionTemplate", "rotationPeriod", "nextRotationTime", "destroyScheduledDuration"} {
			if body[field] != nil {
				doc[field] = body[field]
			}
		}
		if aerr := settleKey(body, doc); aerr != nil {
			return aerr
		}
		if q.Get("skipInitialVersionCreation") != "true" {
			doc[kmsVersionsField] = []any{newKeyVersion("1", kmsEnabled)}
			doc["nimbusPrimary"] = "1"
		}
	}
	if !kmsID.MatchString(p.id) {
		return badRequest("The id %q does not match [a-zA-Z0-9_-]{1,63}", p.id)
	}
	doc["name"] = p.name()
	raw, err := json.Marshal(doc)
	if err != nil {
		return internalError(err)
	}
	s.kmsMu.Lock()
	defer s.kmsMu.Unlock()
	if s.store.Exists(p.name()) {
		return errorf(http.StatusConflict, "alreadyExists", "ALREADY_EXISTS", "%s %s already exists.", lastSegment(kind), p.name())
	}
	s.store.Put(&core.Resource{Cloud: "gcp", ID: p.name(), Type: kind, Name: p.id, ParentID: parent, Backing: "real", Body: raw})
	writeJSON(w, http.StatusOK, shownKey(doc))
	return nil
}

// settleKey refuses a key Nimbus could not honour, and fills in the rest.
func settleKey(asked, doc map[string]any) *apiError {
	for _, field := range []string{"importOnly", "cryptoKeyBackend", "keyAccessJustificationsPolicy"} {
		if asked[field] != nil && asked[field] != false {
			return badRequest("Nimbus does not serve %s on a key", field)
		}
	}
	switch purpose := str(doc["purpose"]); purpose {
	case "ENCRYPT_DECRYPT":
	case "":
		return badRequest("CryptoKey.purpose is required")
	default:
		return badRequest("Nimbus serves keys with the purpose ENCRYPT_DECRYPT, and not %s", purpose)
	}
	template := mapOf(doc["versionTemplate"])
	level := orDefaultString(str(template["protectionLevel"]), "SOFTWARE")
	algorithm := orDefaultString(str(template["algorithm"]), symmetricAlgorithm)
	if level != "SOFTWARE" || algorithm != symmetricAlgorithm {
		return badRequest("Nimbus serves SOFTWARE keys with the algorithm %s, and not %s with %s", symmetricAlgorithm, level, algorithm)
	}
	doc["versionTemplate"] = map[string]any{"protectionLevel": level, "algorithm": algorithm}
	doc["destroyScheduledDuration"] = orDefaultString(str(doc["destroyScheduledDuration"]), "2592000s")
	if d, ok := secondsOf(doc["destroyScheduledDuration"]); !ok || d < 0 {
		return badRequest("Invalid destroyScheduledDuration %s", str(doc["destroyScheduledDuration"]))
	}
	if doc["nextRotationTime"] != nil {
		if _, ok := parsedTime(doc["nextRotationTime"]); !ok {
			return badRequest("Invalid nextRotationTime %s", str(doc["nextRotationTime"]))
		}
	}
	if doc["rotationPeriod"] != nil {
		d, ok := secondsOf(doc["rotationPeriod"])
		if !ok || d < 24*time.Hour || d > 876000*time.Hour {
			return badRequest("rotationPeriod is at least 24 hours and at most 876,000 hours")
		}
		if doc["nextRotationTime"] == nil {
			return badRequest("A key with a rotationPeriod needs a nextRotationTime")
		}
	}
	return nil
}

// secondsOf reads a protobuf duration: "86400s", "3.5s".
func secondsOf(v any) (time.Duration, bool) {
	number, ok := strings.CutSuffix(str(v), "s")
	f, err := strconv.ParseFloat(number, 64)
	if !ok || err != nil {
		return 0, false
	}
	return time.Duration(f * float64(time.Second)), true
}

func newKeyVersion(id, state string) map[string]any {
	salt := make([]byte, 32)
	_, _ = rand.Read(salt)
	now := timestamp()
	return map[string]any{"id": id, "state": state, "createTime": now, "generateTime": now, "salt": base64.StdEncoding.EncodeToString(salt)}
}

// addVersion gives a key its next version.
func addVersion(key map[string]any, state string) map[string]any {
	list, _ := key[kmsVersionsField].([]any)
	v := newKeyVersion(strconv.Itoa(len(list)+1), state)
	key[kmsVersionsField] = append(list, v)
	return v
}

// changeKey changes a key in one step.
func (s *Server) changeKey(name string, change func(key map[string]any) *apiError) *apiError {
	var refused *apiError
	err := s.store.Update(name, func(key map[string]any) error {
		if refused = change(key); refused != nil {
			return errNoChange
		}
		return nil
	})
	switch {
	case refused != nil:
		return refused
	case errors.Is(err, core.ErrNotFound):
		return notFound("%s not found.", name)
	case err != nil:
		return internalError(err)
	}
	return nil
}

func (s *Server) kmsNewVersion(w http.ResponseWriter, name string, body map[string]any) *apiError {
	state := orDefaultString(str(body["state"]), kmsEnabled)
	if state != kmsEnabled && state != kmsDisabled {
		return badRequest("A new version is %s or %s", kmsEnabled, kmsDisabled)
	}
	var out map[string]any
	if aerr := s.changeKey(name, func(key map[string]any) *apiError {
		out = shownVersion(key, addVersion(key, state))
		return nil
	}); aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// changeVersion changes one version of a key and answers it.
func (s *Server) changeVersion(w http.ResponseWriter, p kmsPath, change func(key, v map[string]any) *apiError) *apiError {
	var out map[string]any
	if aerr := s.changeKey(p.parent, func(key map[string]any) *apiError {
		v := versionOf(key, p.id)
		if v == nil {
			return notFound("%s not found.", p.name())
		}
		if aerr := change(key, v); aerr != nil {
			return aerr
		}
		out = shownVersion(key, v)
		return nil
	}); aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func notInState(name, state string, wanted ...string) *apiError {
	return errorf(http.StatusBadRequest, "failedPrecondition", "FAILED_PRECONDITION",
		"%s is not %s, current state is: %s.", name, strings.ToLower(strings.Join(wanted, " or ")), state)
}

func (s *Server) kmsPatch(w http.ResponseWriter, r *http.Request, p kmsPath) *apiError {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	mask := r.URL.Query().Get("updateMask")
	if mask == "" {
		return badRequest("updateMask is required")
	}
	fields := strings.Split(mask, ",")
	if p.collection == "cryptoKeyVersions" {
		state := str(body["state"])
		if len(fields) != 1 || fields[0] != "state" || state != kmsEnabled && state != kmsDisabled {
			return badRequest("Of a version only the state changes, to %s or %s", kmsEnabled, kmsDisabled)
		}
		return s.changeVersion(w, p, func(_, v map[string]any) *apiError {
			if now := str(v["state"]); now != kmsEnabled && now != kmsDisabled {
				return notInState(p.name(), now, kmsEnabled, kmsDisabled)
			}
			v["state"] = state
			return nil
		})
	}
	var out map[string]any
	if aerr := s.changeKey(p.name(), func(key map[string]any) *apiError {
		for _, field := range fields {
			switch field = strings.TrimSpace(field); field {
			case "labels", "rotationPeriod", "nextRotationTime", "versionTemplate":
				delete(key, field)
				if body[field] != nil {
					key[field] = body[field]
				}
			default:
				if top, _, _ := strings.Cut(field, "."); top != "versionTemplate" {
					return badRequest("The field %s of a key cannot be changed", field)
				}
				key["versionTemplate"] = body["versionTemplate"]
			}
		}
		if aerr := settleKey(nil, key); aerr != nil {
			return aerr
		}
		out = shownKey(key)
		return nil
	}); aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) kmsSetPrimary(w http.ResponseWriter, r *http.Request, name string) *apiError {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	id := str(body["cryptoKeyVersionId"])
	var out map[string]any
	if aerr := s.changeKey(name, func(key map[string]any) *apiError {
		v := versionOf(key, id)
		if v == nil {
			return notFound("%s/cryptoKeyVersions/%s not found.", name, id)
		}
		if state := str(v["state"]); state != kmsEnabled {
			return notInState(name+"/cryptoKeyVersions/"+id, state, kmsEnabled)
		}
		key["nimbusPrimary"] = id
		out = shownKey(key)
		return nil
	}); aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) kmsDestroy(w http.ResponseWriter, p kmsPath) *apiError {
	return s.changeVersion(w, p, func(key, v map[string]any) *apiError {
		if now := str(v["state"]); now != kmsEnabled && now != kmsDisabled {
			return notInState(p.name(), now, kmsEnabled, kmsDisabled)
		}
		wait, _ := secondsOf(key["destroyScheduledDuration"])
		v["state"] = kmsDestroyScheduled
		v["destroyTime"] = time.Now().Add(wait).UTC().Format("2006-01-02T15:04:05.000Z")
		return nil
	})
}

func (s *Server) kmsRestore(w http.ResponseWriter, p kmsPath) *apiError {
	return s.changeVersion(w, p, func(_, v map[string]any) *apiError {
		if now := str(v["state"]); now != kmsDestroyScheduled {
			return notInState(p.name(), now, kmsDestroyScheduled)
		}
		v["state"] = kmsDisabled
		delete(v, "destroyTime")
		return nil
	})
}

// sweepKMS rotates the keys that are due and destroys the versions whose time
// has come.
func (s *Server) sweepKMS(now time.Time) {
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == TypeCryptoKey }) {
		var key map[string]any
		if json.Unmarshal(res.Body, &key) != nil || !ageKey(key, now) {
			continue
		}
		_ = s.store.Update(res.ID, func(key map[string]any) error {
			if !ageKey(key, now) {
				return errNoChange
			}
			return nil
		})
	}
}

func ageKey(key map[string]any, now time.Time) (changed bool) {
	for _, v := range versionsOf(key) {
		if at, ok := parsedTime(v["destroyTime"]); ok && str(v["state"]) == kmsDestroyScheduled && !now.Before(at) {
			v["state"], v["destroyEventTime"] = kmsDestroyed, v["destroyTime"]
			delete(v, "destroyTime")
			delete(v, "salt")
			changed = true
		}
	}
	due, ok := parsedTime(key["nextRotationTime"])
	if !ok || now.Before(due) {
		return changed
	}
	key["nimbusPrimary"] = addVersion(key, kmsEnabled)["id"]
	delete(key, "nextRotationTime")
	if period, ok := secondsOf(key["rotationPeriod"]); ok {
		// One new version, however many periods Nimbus was not running for.
		next := due.Add(period * (now.Sub(due)/period + 1))
		key["nextRotationTime"] = next.UTC().Format(time.RFC3339Nano)
	}
	return true
}

// --- encrypt and decrypt ----------------------------------------------------

// kmsCipher is the cipher of one version.
func (s *Server) kmsCipher(name string, v map[string]any) (cipher.AEAD, error) {
	salt, err := base64.StdEncoding.DecodeString(str(v["salt"]))
	if err != nil || len(salt) == 0 {
		return nil, fmt.Errorf("the key material of %s is gone", name)
	}
	mac := hmac.New(sha256.New, s.kmsSecret)
	mac.Write([]byte(name))
	mac.Write(salt)
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// kmsSecretFrom is what key material is worked out from. Without a signing key
// it lasts as long as the process.
func kmsSecretFrom(signing *core.SigningKey) []byte {
	if signing != nil {
		if secret, err := signing.Derive("gcp/kms"); err == nil {
			return secret
		}
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	return secret
}

// usableVersion is a version that may encrypt or decrypt now.
func usableVersion(key map[string]any, id string) (map[string]any, *apiError) {
	name := str(key["name"])
	if id == "" {
		return nil, errorf(http.StatusBadRequest, "failedPrecondition", "FAILED_PRECONDITION", "%s has no primary version.", name)
	}
	v := versionOf(key, id)
	if v == nil {
		return nil, notFound("%s/cryptoKeyVersions/%s not found.", name, id)
	}
	if state := str(v["state"]); state != kmsEnabled {
		return nil, notInState(name+"/cryptoKeyVersions/"+id, state, kmsEnabled)
	}
	return v, nil
}

// kmsBytes reads a base64 field and checks it against the checksum beside it.
func kmsBytes(body map[string]any, field string, limit int) (data []byte, verified bool, aerr *apiError) {
	data, err := base64.StdEncoding.DecodeString(str(body[field]))
	if err != nil {
		if data, err = base64.URLEncoding.DecodeString(str(body[field])); err != nil {
			return nil, false, badRequest("%s is not base64", field)
		}
	}
	if len(data) > limit {
		return nil, false, badRequest("%s must be no larger than %d bytes", field, limit)
	}
	if sum := asDecimal(body[field+"Crc32c"]); sum != "" {
		if sum != kmsChecksum(data) {
			return nil, false, badRequest("The checksum in field %sCrc32c did not match the data in field %s.", field, field)
		}
		return data, true, nil
	}
	return data, false, nil
}

func kmsChecksum(data []byte) string {
	return strconv.FormatUint(uint64(crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli))), 10)
}

const additional = "additionalAuthenticatedData"

func (s *Server) kmsEncrypt(w http.ResponseWriter, r *http.Request, p kmsPath) *apiError {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	plain, plainOK, aerr := kmsBytes(body, "plaintext", kmsMaxPlain)
	if aerr != nil {
		return aerr
	}
	aad, aadOK, aerr := kmsBytes(body, additional, kmsMaxPlain)
	if aerr != nil {
		return aerr
	}
	name, id := p.name(), ""
	if p.collection == "cryptoKeyVersions" {
		name, id = p.parent, p.id
	}
	key, aerr := s.loadKMS(name)
	if aerr != nil {
		return aerr
	}
	if id == "" {
		id = str(key["nimbusPrimary"])
	}
	v, aerr := usableVersion(key, id)
	if aerr != nil {
		return aerr
	}
	version := name + "/cryptoKeyVersions/" + id
	gcm, err := s.kmsCipher(version, v)
	if err != nil {
		return internalError(err)
	}
	// The version travels in front, because decrypt names only the key.
	nonce := make([]byte, gcm.NonceSize())
	_, _ = rand.Read(nonce)
	sealed := append([]byte("nimbus:"+id+":"), nonce...)
	sealed = gcm.Seal(sealed, nonce, plain, aad)
	out := map[string]any{"name": version, "ciphertext": base64.StdEncoding.EncodeToString(sealed),
		"ciphertextCrc32c": kmsChecksum(sealed), "protectionLevel": "SOFTWARE"}
	if plainOK {
		out["verifiedPlaintextCrc32c"] = true
	}
	if aadOK {
		out["verifiedAdditionalAuthenticatedDataCrc32c"] = true
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) kmsDecrypt(w http.ResponseWriter, r *http.Request, name string) *apiError {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	sealed, _, aerr := kmsBytes(body, "ciphertext", 2*kmsMaxPlain)
	if aerr != nil {
		return aerr
	}
	aad, _, aerr := kmsBytes(body, additional, kmsMaxPlain)
	if aerr != nil {
		return aerr
	}
	key, aerr := s.loadKMS(name)
	if aerr != nil {
		return aerr
	}
	invalid := badRequest("Decryption failed: the ciphertext is invalid.")
	rest, ok := strings.CutPrefix(string(sealed), "nimbus:")
	id, rest, found := strings.Cut(rest, ":")
	if !ok || !found || versionOf(key, id) == nil {
		return invalid
	}
	v, aerr := usableVersion(key, id)
	if aerr != nil {
		return aerr
	}
	gcm, err := s.kmsCipher(name+"/cryptoKeyVersions/"+id, v)
	if err != nil {
		return internalError(err)
	}
	if len(rest) < gcm.NonceSize() {
		return invalid
	}
	plain, err := gcm.Open(nil, []byte(rest[:gcm.NonceSize()]), []byte(rest[gcm.NonceSize():]), aad)
	if err != nil {
		return invalid
	}
	writeJSON(w, http.StatusOK, map[string]any{"plaintext": base64.StdEncoding.EncodeToString(plain), "plaintextCrc32c": kmsChecksum(plain),
		"usedPrimary": id == str(key["nimbusPrimary"]), "protectionLevel": "SOFTWARE"})
	return nil
}
