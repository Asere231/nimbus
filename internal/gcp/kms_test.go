package gcp

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

const (
	ring  = "projects/nimbus-local/locations/us/keyRings/r"
	kmsK  = ring + "/cryptoKeys/k"
	agent = "serviceAccount:service-100000000001@gs-project-accounts.iam.gserviceaccount.com"
)

// withKey makes the ring r in us and the key k in it.
func withKey(t *testing.T, s *Server, settings string) map[string]any {
	t.Helper()
	if !s.store.Exists(ring) {
		must(t, s, "POST", "/v1/projects/nimbus-local/locations/us/keyRings?keyRingId=r", `{}`)
	}
	return must(t, s, "POST", "/v1/"+ring+"/cryptoKeys?cryptoKeyId=k", `{"purpose":"ENCRYPT_DECRYPT"`+settings+`}`)
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func encrypted(t *testing.T, s *Server, name, plain string) string {
	t.Helper()
	return str(must(t, s, "POST", "/v1/"+name+":encrypt", `{"plaintext":"`+b64(plain)+`"}`)["ciphertext"])
}

func TestKMSKeysAndVersions(t *testing.T) {
	s := newTestServer(t)
	key := withKey(t, s, `,"labels":{"a":"b"},"rotationPeriod":"86400s","nextRotationTime":"2100-01-01T00:00:00Z","nimbusPrimary":"9"`)
	primary := mapOf(key["primary"])
	if key["name"] != kmsK || primary["name"] != kmsK+"/cryptoKeyVersions/1" || primary["state"] != "ENABLED" || primary["algorithm"] != symmetricAlgorithm || primary["salt"] != nil || primary["id"] != nil ||
		key["destroyScheduledDuration"] != "2592000s" || mapOf(key["versionTemplate"])["protectionLevel"] != "SOFTWARE" || key[kmsVersionsField] != nil || key["nimbusPrimary"] != nil {
		t.Errorf("a new key: %v", key)
	}
	if doc := must(t, s, "GET", "/v1/"+kmsK, ""); mapOf(doc["labels"])["a"] != "b" || doc["rotationPeriod"] != "86400s" || asJSON(t, doc) != asJSON(t, key) {
		t.Errorf("read back: %v", doc)
	}
	if doc := must(t, s, "GET", "/v1/"+ring, ""); doc["name"] != ring || doc["createTime"] == nil {
		t.Errorf("the ring: %v", doc)
	}
	v2 := must(t, s, "POST", "/v1/"+kmsK+"/cryptoKeyVersions", `{}`)
	must(t, s, "POST", "/v1/"+kmsK+"/cryptoKeyVersions", `{"state":"DISABLED"}`)
	if v2["name"] != kmsK+"/cryptoKeyVersions/2" || mapOf(must(t, s, "GET", "/v1/"+kmsK, "")["primary"])["name"] != kmsK+"/cryptoKeyVersions/1" {
		t.Errorf("a second version is not the primary: %v", v2)
	}
	old := encrypted(t, s, kmsK, "x")
	if doc := must(t, s, "POST", "/v1/"+kmsK+":updatePrimaryVersion", `{"cryptoKeyVersionId":"2"}`); mapOf(doc["primary"])["name"] != kmsK+"/cryptoKeyVersions/2" {
		t.Errorf("the new primary: %v", doc)
	}
	if doc := must(t, s, "POST", "/v1/"+kmsK+":decrypt", `{"ciphertext":"`+old+`"}`); doc["plaintext"] != b64("x") || doc["usedPrimary"] != false {
		t.Errorf("an earlier version still decrypts: %v", doc)
	}
	list := must(t, s, "GET", "/v1/"+kmsK+"/cryptoKeyVersions?pageSize=2", "")
	if items, _ := list["cryptoKeyVersions"].([]any); len(items) != 2 || list["totalSize"] != 3.0 || mapOf(items[1])["name"] != v2["name"] {
		t.Errorf("the versions: %v", list)
	}
	if items, _ := must(t, s, "GET", "/v1/"+kmsK+"/cryptoKeyVersions?pageToken="+str(list["nextPageToken"]), "")["cryptoKeyVersions"].([]any); len(items) != 1 || mapOf(items[0])["state"] != "DISABLED" {
		t.Errorf("the next page: %v", items)
	}
	must(t, s, "POST", "/v1/projects/nimbus-local/locations/us/keyRings?keyRingId=r2", `{}`)
	must(t, s, "POST", "/v1/projects/nimbus-local/locations/eu/keyRings?keyRingId=r", `{}`)
	must(t, s, "POST", "/v1/"+ring+"2/cryptoKeys?cryptoKeyId=k&skipInitialVersionCreation=true", `{"purpose":"ENCRYPT_DECRYPT"}`)
	if items, _ := must(t, s, "GET", "/v1/projects/nimbus-local/locations/us/keyRings", "")["keyRings"].([]any); len(items) != 2 {
		t.Errorf("the rings of us: %v", items)
	}
	if items, _ := must(t, s, "GET", "/v1/"+ring+"/cryptoKeys", "")["cryptoKeys"].([]any); len(items) != 1 {
		t.Errorf("the keys of r: %v", items)
	}
	doc := must(t, s, "PATCH", "/v1/"+kmsK+"?updateMask=labels,rotationPeriod,nextRotationTime", `{"labels":{"c":"d"}}`)
	if mapOf(doc["labels"])["c"] != "d" || mapOf(doc["labels"])["a"] != nil || doc["rotationPeriod"] != nil || doc["nextRotationTime"] != nil {
		t.Errorf("patched: %v", doc)
	}

	const v = "/v1/" + kmsK + "/cryptoKeyVersions/"
	for _, c := range []struct {
		method, path, body string
		want               int
		says               string
	}{
		{"POST", "/v1/" + ring + "2/cryptoKeys/k:encrypt", `{}`, 400, "no primary version"},
		{"POST", "/v1/projects/nimbus-local/locations/us/keyRings?keyRingId=r", `{}`, 409, "already exists"}, {"POST", "/v1/projects/nimbus-local/locations/us/keyRings?keyRingId=a.b", `{}`, 400, "does not match"},
		{"POST", "/v1/projects/nimbus-local/locations/us/keyRings", `{}`, 400, "does not match"}, {"POST", "/v1/" + ring + "9/cryptoKeys?cryptoKeyId=k", `{"purpose":"ENCRYPT_DECRYPT"}`, 404, "not found"},
		{"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{}`, 400, "purpose"}, {"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ASYMMETRIC_SIGN"}`, 400, "ASYMMETRIC_SIGN"},
		{"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ENCRYPT_DECRYPT","versionTemplate":{"protectionLevel":"HSM"}}`, 400, "HSM"},
		{"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ENCRYPT_DECRYPT","versionTemplate":{"algorithm":"AES_256_GCM"}}`, 400, "AES_256_GCM"},
		{"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ENCRYPT_DECRYPT","importOnly":true}`, 400, "importOnly"},
		{"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ENCRYPT_DECRYPT","rotationPeriod":"86400s"}`, 400, "nextRotationTime"},
		{"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ENCRYPT_DECRYPT","rotationPeriod":"86399s","nextRotationTime":"2100-01-01T00:00:00Z"}`, 400, "24 hours"},
		{"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ENCRYPT_DECRYPT","rotationPeriod":"1d","nextRotationTime":"2100-01-01T00:00:00Z"}`, 400, "24 hours"},
		{"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ENCRYPT_DECRYPT","nextRotationTime":"soon"}`, 400, "nextRotationTime"},
		{"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ENCRYPT_DECRYPT","destroyScheduledDuration":"x"}`, 400, "destroyScheduledDuration"}, {"POST", "/v1/" + ring + "/cryptoKeys?cryptoKeyId=z", `{"purpose":"ENCRYPT_DECRYPT","destroyScheduledDuration":"-1s"}`, 400, "destroyScheduledDuration"},
		{"PATCH", "/v1/" + kmsK, `{"labels":{}}`, 400, "updateMask"}, {"PATCH", "/v1/" + kmsK + "?updateMask=purpose", `{"purpose":"MAC"}`, 400, "purpose"}, {"PATCH", "/v1/" + kmsK + "?updateMask=versionTemplate.algorithm", `{"versionTemplate":{"algorithm":"X"}}`, 400, "X"},
		{"PATCH", v + "1?updateMask=state", `{"state":"DESTROYED"}`, 400, "ENABLED"}, {"PATCH", v + "1?updateMask=name", `{"state":"ENABLED"}`, 400, "ENABLED"}, {"PATCH", v + "7?updateMask=state", `{"state":"ENABLED"}`, 404, "not found"},
		{"POST", "/v1/" + kmsK + "/cryptoKeyVersions", `{"state":"DESTROYED"}`, 400, "new version"}, {"POST", "/v1/" + kmsK + ":updatePrimaryVersion", `{"cryptoKeyVersionId":"3"}`, 400, "DISABLED"}, {"POST", "/v1/" + kmsK + ":updatePrimaryVersion", `{"cryptoKeyVersionId":"8"}`, 404, "not found"},
		{"POST", v + "1:restore", ``, 400, "ENABLED"}, {"GET", v + "9", ``, 404, "not found"}, {"GET", "/v1/" + ring + "/cryptoKeys/none", ``, 404, "not found"}, {"GET", "/v1/" + ring + "/cryptoKeys/none/cryptoKeyVersions", ``, 404, "not found"}, {"GET", "/v1/" + ring + "/cryptoKeys/none:getIamPolicy", ``, 404, "not found"},
		{"GET", "/v1/" + ring + "9/cryptoKeys", ``, 404, "not found"}, {"GET", "/v1/" + ring + "/cryptoKeys?filter=x", ``, 400, "filter"}, {"GET", "/v1/" + ring + "/cryptoKeys?pageSize=x", ``, 400, "maxResults"},
		{"POST", v + "1:asymmetricSign", `{}`, 404, "asymmetricSign"}, {"POST", v + "1:decrypt", `{}`, 404, "decrypt"}, {"GET", "/v1/" + ring + "/importJobs", ``, 404, "importJobs"}, {"DELETE", "/v1/" + ring, ``, 405, "DELETE"}, {"PATCH", "/v1/" + ring, `{}`, 405, "PATCH"},
	} {
		code, body := gcpAs(t, s, "", c.method, c.path, c.body)
		if code != c.want || !strings.Contains(body, c.says) {
			t.Errorf("%s %s %s: %d %s", c.method, c.path, c.body, code, body)
		}
	}
}

func TestKMSEncryptsAndDecrypts(t *testing.T) {
	s := newTestServer(t)
	withKey(t, s, "")
	sum := kmsChecksum([]byte("hello"))
	doc := must(t, s, "POST", "/v1/"+kmsK+":encrypt", `{"plaintext":"`+b64("hello")+`","additionalAuthenticatedData":"`+b64("ctx")+`","plaintextCrc32c":"`+sum+`","additionalAuthenticatedDataCrc32c":`+kmsChecksum([]byte("ctx"))+`}`)
	sealed := str(doc["ciphertext"])
	raw, _ := base64.StdEncoding.DecodeString(sealed)
	if doc["name"] != kmsK+"/cryptoKeyVersions/1" || doc["verifiedPlaintextCrc32c"] != true || doc["verifiedAdditionalAuthenticatedDataCrc32c"] != true || doc["ciphertextCrc32c"] != kmsChecksum(raw) || strings.Contains(string(raw), "hello") {
		t.Errorf("encrypted: %v", doc)
	}
	plain := must(t, s, "POST", "/v1/"+kmsK+":decrypt", `{"ciphertext":"`+sealed+`","additionalAuthenticatedData":"`+b64("ctx")+`","ciphertextCrc32c":"`+kmsChecksum(raw)+`"}`)
	if plain["plaintext"] != b64("hello") || plain["plaintextCrc32c"] != sum || plain["usedPrimary"] != true {
		t.Errorf("decrypted: %v", plain)
	}
	if encrypted(t, s, kmsK, "hello") == encrypted(t, s, kmsK, "hello") {
		t.Error("the same text twice gives the same ciphertext")
	}
	must(t, s, "POST", "/v1/"+ring+"/cryptoKeys?cryptoKeyId=other", `{"purpose":"ENCRYPT_DECRYPT"}`)
	other := encrypted(t, s, ring+"/cryptoKeys/other", "hello")
	raw[len(raw)-1] ^= 1
	big := base64.StdEncoding.EncodeToString(make([]byte, 65537))
	for _, c := range [][3]string{
		{"decrypt", `{"ciphertext":"` + sealed + `"}`, "ciphertext is invalid"}, {"decrypt", `{"ciphertext":"` + base64.StdEncoding.EncodeToString(raw) + `","additionalAuthenticatedData":"` + b64("ctx") + `"}`, "ciphertext is invalid"},
		{"decrypt", `{"ciphertext":"` + other + `"}`, "ciphertext is invalid"}, {"decrypt", `{"ciphertext":"` + b64("nimbus:1:x") + `"}`, "ciphertext is invalid"}, {"decrypt", `{"ciphertext":"` + b64("x") + `"}`, "ciphertext is invalid"}, {"decrypt", `{"ciphertext":"` + b64("nimbus:7:x") + `"}`, "ciphertext is invalid"},
		{"decrypt", `{"ciphertext":"` + sealed + `","ciphertextCrc32c":"1"}`, "ciphertextCrc32c"}, {"encrypt", `{"plaintext":"` + b64("a") + `","plaintextCrc32c":"1"}`, "plaintextCrc32c"},
		{"encrypt", `{"plaintext":"` + big + `"}`, "no larger"}, {"encrypt", `{"plaintext":"%"}`, "base64"}, {"encrypt", `{"plaintext":"","additionalAuthenticatedData":"%"}`, "base64"}, {"decrypt", `{"ciphertext":"","additionalAuthenticatedData":"%"}`, "base64"},
	} {
		if code, body := gcpAs(t, s, "", "POST", "/v1/"+kmsK+":"+c[0], c[1]); code != 400 || !strings.Contains(body, c[2]) {
			t.Errorf("%s %.80s: %d %s", c[0], c[1], code, body)
		}
	}
	if len(encrypted(t, s, kmsK+"/cryptoKeyVersions/1", "")) == 0 {
		t.Error("encrypting nothing with a version")
	}
	if code, _ := gcpAs(t, s, "", "POST", "/v1/"+kmsK+"/cryptoKeyVersions/5:encrypt", `{}`); code != 404 {
		t.Errorf("a version that is not there: %d", code)
	}
	if code, _ := gcpAs(t, s, "", "POST", "/v1/"+ring+"/cryptoKeys/none:decrypt", `{}`); code != 404 {
		t.Errorf("a key that is not there: %d", code)
	}
}

func TestAKeyVersionsStateDecides(t *testing.T) {
	s := newTestServer(t)
	withKey(t, s, `,"destroyScheduledDuration":"86400s"`)
	const v = "/v1/" + kmsK + "/cryptoKeyVersions/1"
	sealed := encrypted(t, s, kmsK, "x")
	works := func(verb string) bool {
		code, body := gcpAs(t, s, "", "POST", "/v1/"+kmsK+":"+verb, `{"plaintext":"`+b64("x")+`","ciphertext":"`+sealed+`"}`)
		if code != 200 && !strings.Contains(body, "FAILED_PRECONDITION") && !strings.Contains(body, "INVALID") {
			t.Errorf("%s: %d %s", verb, code, body)
		}
		return code == 200
	}
	state := func() string { return str(must(t, s, "GET", v, "")["state"]) }
	must(t, s, "PATCH", v+"?updateMask=state", `{"state":"DISABLED"}`)
	if works("encrypt") || works("decrypt") {
		t.Error("a disabled version works")
	}
	must(t, s, "PATCH", v+"?updateMask=state", `{"state":"ENABLED"}`)
	if !works("encrypt") || !works("decrypt") {
		t.Error("enabled again, and it does not work")
	}
	if doc := must(t, s, "POST", v+":destroy", ""); doc["state"] != "DESTROY_SCHEDULED" || doc["destroyTime"] == nil {
		t.Errorf("destroyed: %v", doc)
	}
	for _, c := range [][3]string{{"POST", v + ":destroy", ""}, {"PATCH", v + "?updateMask=state", `{"state":"ENABLED"}`}} {
		if code, _ := gcpAs(t, s, "", c[0], c[1], c[2]); code != 400 {
			t.Errorf("%s %s while it is scheduled: %d", c[0], c[1], code)
		}
	}
	if works("decrypt") {
		t.Error("a version scheduled for destruction works")
	}
	s.sweepKMS(time.Now().Add(23 * time.Hour))
	if state() != "DESTROY_SCHEDULED" {
		t.Error("destroyed before its time")
	}
	if doc := must(t, s, "POST", v+":restore", ""); doc["state"] != "DISABLED" || doc["destroyTime"] != nil {
		t.Errorf("restored: %v", doc)
	}
	must(t, s, "POST", v+":destroy", "")
	s.sweepKMS(time.Now().Add(25 * time.Hour))
	if doc := must(t, s, "GET", v, ""); doc["state"] != "DESTROYED" || doc["destroyEventTime"] == nil || doc["destroyTime"] != nil {
		t.Errorf("after its time: %v", doc)
	}
	res, _ := s.store.Get(kmsK)
	if strings.Contains(string(res.Body), "salt") {
		t.Error("the key material is still there")
	}
	if code, _ := gcpAs(t, s, "", "POST", v+":restore", ""); code != 400 || works("decrypt") {
		t.Errorf("a destroyed version comes back: %d", code)
	}
}

func TestAKeyRotates(t *testing.T) {
	s := newTestServer(t)
	due := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	withKey(t, s, `,"rotationPeriod":"86400s","nextRotationTime":"`+due.Format(time.RFC3339)+`"`)
	old := encrypted(t, s, kmsK, "x")
	s.sweepKMS(due.Add(-time.Second))
	key := func() (string, string) {
		doc := must(t, s, "GET", "/v1/"+kmsK, "")
		return lastSegment(str(mapOf(doc["primary"])["name"])), str(doc["nextRotationTime"])
	}
	if v, _ := key(); v != "1" {
		t.Errorf("rotated early, to %s", v)
	}
	s.sweepKMS(due)
	if v, next := key(); v != "2" || next != due.Add(24*time.Hour).Format(time.RFC3339) {
		t.Errorf("rotated to %s, next at %s", v, next)
	}
	// Three days without Nimbus are one rotation, not three.
	s.sweepKMS(due.Add(73 * time.Hour))
	if v, next := key(); v != "3" || next != due.Add(96*time.Hour).Format(time.RFC3339) {
		t.Errorf("rotated to %s, next at %s", v, next)
	}
	if doc := must(t, s, "POST", "/v1/"+kmsK+":decrypt", `{"ciphertext":"`+old+`"}`); doc["plaintext"] != b64("x") {
		t.Errorf("the old version decrypts: %v", doc)
	}
	must(t, s, "PATCH", "/v1/"+kmsK+"?updateMask=rotationPeriod,nextRotationTime", `{"nextRotationTime":"`+due.Format(time.RFC3339)+`"}`)
	s.sweepKMS(due)
	if v, next := key(); v != "4" || next != "" {
		t.Errorf("one rotation with no period: %s, next at %q", v, next)
	}
}

func TestKMSAccess(t *testing.T) {
	s := newEnforcingServer(t, "")
	withKey(t, s, "")
	must(t, s, "POST", "/v1/"+ring+"/cryptoKeys?cryptoKeyId=k2", `{"purpose":"ENCRYPT_DECRYPT"}`)
	const enc = `{"plaintext":"eA=="}`
	can := func(path string) bool {
		code, _ := gcpAs(t, s, appMember, "POST", "/v1/"+path, enc)
		return code == 200
	}
	if can(kmsK + ":encrypt") {
		t.Fatal("anybody encrypts")
	}
	grant := func(on, role string) {
		must(t, s, "POST", "/v1/"+on+":setIamPolicy", `{"policy":{"bindings":[{"role":"`+role+`","members":["`+appMember+`"]}]}}`)
	}
	grant(kmsK, "roles/cloudkms.cryptoKeyEncrypter")
	if !can(kmsK+":encrypt") || !can(kmsK+"/cryptoKeyVersions/1:encrypt") || can(kmsK+"2:encrypt") {
		t.Error("a binding on a key is for that key and its versions")
	}
	if code, body := gcpAs(t, s, appMember, "POST", "/v1/"+kmsK+":decrypt", enc); code != 403 || !strings.Contains(body, "cloudkms.cryptoKeyVersions.useToDecrypt") {
		t.Errorf("decrypting as an encrypter: %d %s", code, body)
	}
	if code, _ := gcpAs(t, s, appMember, "GET", "/v1/"+kmsK, ""); code != 403 {
		t.Errorf("an encrypter reads the key: %d", code)
	}
	if !s.ExplainOne(appMember, "cloudkms.cryptoKeyVersions.useToEncrypt", "//cloudkms.googleapis.com/"+kmsK).Allowed || !s.ExplainOne(appMember, "cloudkms.cryptoKeyVersions.useToEncrypt", kmsK).Allowed || s.ExplainOne(appMember, "cloudkms.cryptoKeyVersions.useToEncrypt", kmsK+"2").Allowed {
		t.Error("the explainer does not agree")
	}
	grant(ring, "roles/cloudkms.cryptoKeyEncrypter")
	if !can(kmsK + "2:encrypt") {
		t.Error("a binding on a ring reaches its keys")
	}
	must(t, s, "POST", "/v1/"+ring+":setIamPolicy", `{"policy":{}}`)
	setProject(t, s, conditional("roles/cloudkms.cryptoKeyEncrypter", `resource.name == '`+kmsK+`2' && resource.type == 'cloudkms.googleapis.com/CryptoKeyVersion'`))
	if !can(kmsK + "2:encrypt") {
		t.Error("a condition on the key's name")
	}
	setProject(t, s, conditional("roles/cloudkms.admin", `resource.name.endsWith('/cryptoKeys/mine')`))
	for id, want := range map[string]int{"mine": 200, "yours": 403} {
		if code, body := gcpAs(t, s, appMember, "POST", "/v1/"+ring+"/cryptoKeys?cryptoKeyId="+id, `{"purpose":"ENCRYPT_DECRYPT"}`); code != want {
			t.Errorf("creating %s: %d %s", id, code, body)
		}
	}
}

func TestKeysSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	s := persistentGCP(t, dir)
	withKey(t, s, "")
	sealed := encrypted(t, s, kmsK, "x")
	res, _ := s.store.Get(kmsK)
	key, err := core.EnsureSigningKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := &Server{kmsSecret: kmsSecretFrom(key)}
	again := &Server{kmsSecret: kmsSecretFrom(key)}
	stranger := &Server{kmsSecret: kmsSecretFrom(nil)}
	var doc map[string]any
	_ = json.Unmarshal(res.Body, &doc)
	v := versionOf(doc, "1")
	a, _ := first.kmsCipher("n", v)
	b, _ := again.kmsCipher("n", v)
	c, _ := stranger.kmsCipher("n", v)
	nonce := make([]byte, a.NonceSize())
	text := a.Seal(nil, nonce, []byte("x"), nil)
	if _, err := b.Open(nil, nonce, text, nil); err != nil {
		t.Errorf("the same Nimbus, started again: %v", err)
	}
	if _, err := c.Open(nil, nonce, text, nil); err == nil {
		t.Error("another Nimbus with the same state decrypts it")
	}
	if strings.Contains(string(res.Body), sealed) {
		t.Error("the store has the ciphertext")
	}
}

// --- objects ----------------------------------------------------------------

func TestObjectsWithACloudKMSKey(t *testing.T) {
	s := newTestServer(t)
	withKey(t, s, "")
	bucket(t, s, "")
	put(t, s, "plain", "x")
	const obj = "/storage/v1/b/b/o/"
	version := func(state string) {
		must(t, s, "PATCH", "/v1/"+kmsK+"/cryptoKeyVersions/1?updateMask=state", `{"state":"`+state+`"}`)
	}
	doc := must(t, s, "POST", up+"named&kmsKeyName="+kmsK, "secret")
	if doc["kmsKeyName"] != kmsK+"/cryptoKeyVersions/1" || doc["crc32c"] == nil {
		t.Errorf("an upload that names a key: %v", doc)
	}
	if doc := must(t, s, "PATCH", "/storage/v1/b/b", `{"encryption":{"defaultKmsKeyName":"`+kmsK+`"}}`); mapOf(doc["encryption"])["defaultKmsKeyName"] != kmsK {
		t.Errorf("the bucket: %v", doc["encryption"])
	}
	if doc := put(t, s, "default", "secret"); doc["kmsKeyName"] == nil {
		t.Errorf("an upload to a bucket with a key: %v", doc)
	}
	if doc := must(t, s, "PATCH", obj+"plain", `{"kmsKeyName":"`+kmsK+`"}`); doc["kmsKeyName"] != nil {
		t.Error("an update encrypted the object")
	}
	if got := must(t, s, "POST", obj+"plain/rewriteTo/b/b/o/rewritten?destinationKmsKeyName="+kmsK, ""); mapOf(got["resource"])["kmsKeyName"] == nil {
		t.Errorf("rewritten: %v", got)
	}
	must(t, s, "POST", obj+"composed/compose", `{"sourceObjects":[{"name":"plain"},{"name":"named"}]}`)
	must(t, s, "PATCH", "/storage/v1/b/b", `{"encryption":null}`)
	must(t, s, "POST", obj+"composed2/compose?kmsKeyName="+kmsK, `{"sourceObjects":[{"name":"plain"}]}`)
	must(t, s, "POST", obj+"rewritten/moveTo/o/moved", "")
	if got := must(t, s, "POST", obj+"named/copyTo/b/b/o/copied", ""); got["kmsKeyName"] != nil {
		t.Errorf("a copy to a bucket with no key: %v", got)
	}
	secrets := []string{"named", "default", "composed", "composed2", "moved"}
	for _, state := range []string{"ENABLED", "DISABLED", "ENABLED"} {
		version(state)
		for _, name := range secrets {
			code, body := gcpAs(t, s, "", "GET", obj+name+"?alt=media", "")
			if state == "ENABLED" != (code == 200) || code != 200 && !strings.Contains(body, "current state is: DISABLED") {
				t.Errorf("%s with its key %s: %d %s", name, state, code, body)
			}
			if doc := must(t, s, "GET", obj+name, ""); (doc["crc32c"] != nil) != (state == "ENABLED") || doc["size"] == nil {
				t.Errorf("what %s says of itself with its key %s: %v", name, state, doc)
			}
		}
		for _, name := range []string{"plain", "copied"} {
			if code, _ := gcpAs(t, s, "", "GET", obj+name+"?alt=media", ""); code != 200 {
				t.Errorf("%s has no key and answers %d", name, code)
			}
		}
	}
	for _, raw := range must(t, s, "GET", "/storage/v1/b/b/o", "")["items"].([]any) {
		if doc := mapOf(raw); (doc["crc32c"] == nil) != (doc["kmsKeyName"] != nil) {
			t.Errorf("listed: %v", doc)
		}
	}
	version("DISABLED")
	for _, c := range [][3]string{
		{"POST", up + "n&kmsKeyName=" + kmsK, "x"}, {"POST", obj + "named/rewriteTo/b/b/o/z", ""}, {"POST", obj + "named/moveTo/o/z", ""}, {"POST", obj + "z/compose", `{"sourceObjects":[{"name":"named"}]}`},
		{"PATCH", "/storage/v1/b/b", `{"encryption":{"defaultKmsKeyName":"` + kmsK + `"}}`}, {"POST", "/storage/v1/b", `{"name":"c","encryption":{"defaultKmsKeyName":"` + kmsK + `"}}`},
	} {
		if code, _ := gcpAs(t, s, "", c[0], c[1], c[2]); code != 400 {
			t.Errorf("with the key disabled, %s %s: %d", c[0], c[1], code)
		}
	}
	// It is still an object: it can be described, and deleted.
	must(t, s, "PATCH", obj+"named", `{"contentType":"a/b"}`)
	if code, _ := gcpAs(t, s, "", "DELETE", obj+"named", ""); code != 204 {
		t.Errorf("deleting it: %d", code)
	}
	version("ENABLED")
	must(t, s, "POST", "/v1/projects/nimbus-local/locations/eu/keyRings?keyRingId=r", `{}`)
	eu := strings.Replace(kmsK, "locations/us", "locations/eu", 1)
	must(t, s, "POST", "/v1/"+strings.TrimSuffix(eu, "/k")+"?cryptoKeyId=k", `{"purpose":"ENCRYPT_DECRYPT"}`)
	for name, want := range map[string]int{eu: 400, kmsK + "2": 404, "k": 400, kmsK + "/cryptoKeyVersions/1": 400, ring: 400} {
		if code, body := gcpAs(t, s, "", "POST", up+"n&kmsKeyName="+name, "x"); code != want {
			t.Errorf("with the key %s: %d %s", name, code, body)
		}
	}
	// Restoring keeps the key.
	gen := str(must(t, s, "POST", up+"back&kmsKeyName="+kmsK, "x")["generation"])
	must(t, s, "DELETE", obj+"back", "")
	if doc := must(t, s, "POST", obj+"back/restore?generation="+gen, ""); doc["kmsKeyName"] == nil {
		t.Errorf("restored: %v", doc)
	}
}

func TestCloudStorageNeedsTheKeysConsent(t *testing.T) {
	s := newEnforcingServer(t, "")
	withKey(t, s, "")
	bucket(t, s, "")
	grant := func(role string) {
		must(t, s, "POST", "/v1/"+kmsK+":setIamPolicy", `{"policy":{"bindings":[{"role":"`+role+`","members":["`+agent+`"]}]}}`)
	}
	write := func() int { code, _ := gcpAs(t, s, "", "POST", up+"o&kmsKeyName="+kmsK, "x"); return code }
	read := func() int { code, _ := gcpAs(t, s, "", "GET", "/storage/v1/b/b/o/o?alt=media", ""); return code }
	if code := write(); code != 403 {
		t.Errorf("without it: %d", code)
	}
	if code, _ := gcpAs(t, s, "", "PATCH", "/storage/v1/b/b", `{"encryption":{"defaultKmsKeyName":"`+kmsK+`"}}`); code != 403 {
		t.Errorf("as a bucket's key: %d", code)
	}
	grant("roles/cloudkms.cryptoKeyEncrypterDecrypter")
	if write() != 200 || read() != 200 {
		t.Error("with it")
	}
	grant("roles/cloudkms.cryptoKeyEncrypter")
	if write() != 200 || read() != 403 {
		t.Error("it may encrypt and not decrypt")
	}
}

// csek is the headers of a request that carries the 32-byte key made of c.
func csek(prefix string, c byte) []string {
	key := []byte(strings.Repeat(string(c), 32))
	sum := sha256.Sum256(key)
	return []string{prefix + "Algorithm", "AES256", prefix + "Key", base64.StdEncoding.EncodeToString(key), prefix + "Key-Sha256", base64.StdEncoding.EncodeToString(sum[:])}
}

func TestObjectsWithAKeyOfTheClients(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	put(t, s, "plain", "x")
	const obj = "/storage/v1/b/b/o/"
	a, b := csek(csekHeaders, 'a'), csek(csekHeaders, 'b')
	fromA := csek(csekSourceHeaders, 'a')
	do := func(method, path, body string, headers ...string) (int, map[string]any) {
		t.Helper()
		rec := web(t, s, method, path, body, headers...)
		var doc map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &doc)
		return rec.Code, doc
	}
	code, doc := do("POST", up+"o", "secret", a...)
	if code != 200 || mapOf(doc["customerEncryption"])["keySha256"] != a[5] || mapOf(doc["customerEncryption"])["encryptionAlgorithm"] != "AES256" || doc["md5Hash"] == nil {
		t.Fatalf("an upload: %d %v", code, doc)
	}
	rec := web(t, s, "GET", obj+"o?alt=media", "", a...)
	if rec.Body.String() != "secret" || rec.Header().Get("X-Goog-Encryption-Key-Sha256") != a[5] || rec.Header().Get("Cache-Control") != "private, max-age=0" {
		t.Errorf("read with the key: %d %v", rec.Code, rec.Header())
	}
	for name, headers := range map[string][]string{"no key": nil, "another key": b, "no algorithm": a[2:], "another algorithm": append([]string{a[0], "AES128"}, a[2:]...),
		"a hash of another key": append(append([]string{}, a[:4]...), b[4:]...), "a short key": {a[0], a[1], a[2], "YQ==", a[4], a[5]}, "a hash alone": a[4:],
		"the object's hash and another key": append(append([]string{}, b[:4]...), a[4:]...)} {
		for _, path := range []string{obj + "o?alt=media", "/b/o"} {
			if code, _ := do("GET", path, "", headers...); code != 400 {
				t.Errorf("GET %s with %s: %d", path, name, code)
			}
		}
	}
	if code, _ := do("GET", obj+"plain?alt=media", "", a...); code != 400 {
		t.Errorf("a key for an object that has none: %d", code)
	}
	if code, doc := do("GET", obj+"o", "", a...); code != 200 || doc["crc32c"] == nil {
		t.Errorf("described with the key: %d %v", code, doc)
	}
	if code, doc := do("GET", obj+"o", ""); code != 200 || doc["crc32c"] != nil || doc["md5Hash"] != nil || doc["size"] != "6" {
		t.Errorf("described without it: %d %v", code, doc)
	}
	if code, _ := do("GET", obj+"o", "", a[2:]...); code != 400 {
		t.Errorf("described with half a key: %d", code)
	}
	if code, _ := do("GET", obj+"o", "", b...); code != 400 {
		t.Errorf("described with another: %d", code)
	}
	if code, doc := do("PATCH", obj+"o", `{"contentType":"a/b"}`); code != 200 || doc["contentType"] != "a/b" {
		t.Errorf("updated without it: %d", code)
	}
	for _, c := range []struct {
		path, body string
		headers    []string
		want       int
	}{
		{obj + "o/rewriteTo/b/b/o/p", "", nil, 400}, {obj + "o/rewriteTo/b/b/o/p", "", a, 400}, {obj + "o/rewriteTo/b/b/o/p", "", append(append([]string{}, fromA...), b...), 200}, {obj + "o/rewriteTo/b/b/o/open", "", fromA, 200},
		{obj + "o/moveTo/o/m", "", nil, 400}, {obj + "o/moveTo/o/m", "", a, 200},
		{obj + "c/compose", `{"sourceObjects":[{"name":"m"}]}`, nil, 400}, {obj + "c/compose", `{"sourceObjects":[{"name":"m"},{"name":"plain"}]}`, a, 400}, {obj + "c/compose", `{"sourceObjects":[{"name":"m"},{"name":"m"}]}`, a, 200},
		{up + "both&kmsKeyName=" + kmsK, "x", a, 400}, {up + "bad", "x", a[2:], 400},
		{obj + "d/compose?kmsKeyName=" + kmsK, `{"sourceObjects":[{"name":"plain"}]}`, nil, 404},
	} {
		if code, doc := do("POST", c.path, c.body, c.headers...); code != c.want {
			t.Errorf("%s: %d %v", c.path, code, doc)
		}
	}
	for name, headers := range map[string][]string{"p": b, "open": nil, "m": a, "c": a} {
		if code, _ := do("GET", obj+name+"?alt=media", "", headers...); code != 200 {
			t.Errorf("%s with its key: %d", name, code)
		}
	}
	// A resumable upload is encrypted with the key it began with.
	rec = web(t, s, "POST", strings.Replace(up, "media", "resumable", 1)+"r", "{}", a...)
	at := strings.TrimPrefix(rec.Header().Get("Location"), "http://example.com")
	if code, doc := do("PUT", at, "bytes"); code != 200 || mapOf(doc["customerEncryption"])["keySha256"] != a[5] {
		t.Errorf("a resumable upload: %d %v", code, doc)
	}
	if rec := web(t, s, "PUT", "/b/x", "bytes", a...); rec.Code != 200 {
		t.Errorf("a PUT on the XML API: %d", rec.Code)
	} else if code, _ := do("GET", obj+"x?alt=media", ""); code != 400 {
		t.Errorf("what it made opens without the key: %d", code)
	}
}

func TestABucketRefusesAKindOfEncryption(t *testing.T) {
	s := newTestServer(t)
	withKey(t, s, "")
	bucket(t, s, "")
	gen := str(put(t, s, "o", "x")["generation"])
	must(t, s, "DELETE", "/storage/v1/b/b/o/o", "")
	uploads := func() string {
		out := ""
		for _, c := range []struct {
			path    string
			headers []string
		}{{up + "g", nil}, {up + "k&kmsKeyName=" + kmsK, nil}, {up + "c", csek(csekHeaders, 'a')}} {
			if rec := web(t, s, "POST", c.path, "x", c.headers...); rec.Code == http.StatusOK {
				out += "y"
			} else if rec.Code == http.StatusPreconditionFailed {
				out += "n"
			}
		}
		return out
	}
	for i, want := range []string{"nyy", "yny", "yyn"} {
		doc := must(t, s, "PATCH", "/storage/v1/b/b", `{"encryption":{"`+enforcementConfigs[0]+`":null,"`+enforcementConfigs[1]+`":null,"`+enforcementConfigs[2]+`":null,"`+enforcementConfigs[i]+`":{"restrictionMode":"FullyRestricted"}}}`)
		cfg := mapOf(mapOf(doc["encryption"])[enforcementConfigs[i]])
		if got := uploads(); got != want || cfg["effectiveTime"] == nil {
			t.Errorf("%s: %s, %v", enforcementConfigs[i], got, cfg)
		}
		if again := must(t, s, "PATCH", "/storage/v1/b/b", `{"labels":{"a":"b"}}`); asJSON(t, mapOf(again["encryption"])[enforcementConfigs[i]]) != asJSON(t, cfg) {
			t.Errorf("another change moved it: %v", again["encryption"])
		}
		if i == 0 {
			if code, _ := gcpAs(t, s, "", "POST", "/storage/v1/b/b/o/o/restore?generation="+gen, ""); code != 412 {
				t.Errorf("restoring one it does not allow: %d", code)
			}
		}
	}
	if code, _ := gcpAs(t, s, "", "PATCH", "/storage/v1/b/b", `{"encryption":{"`+enforcementConfigs[0]+`":{"restrictionMode":"Some"}}}`); code != 400 {
		t.Errorf("a mode there is not: %d", code)
	}
	if doc := must(t, s, "PATCH", "/storage/v1/b/b", `{"encryption":{"`+enforcementConfigs[2]+`":null}}`); doc["encryption"] != nil || uploads() != "yyy" {
		t.Errorf("with nothing set: %v", doc["encryption"])
	}
}

// Terraform's destroy of a key lists its versions under a version written twice.
func TestAKeysVersionsUnderADoubledVersion(t *testing.T) {
	s := newTestServer(t)
	const ring = "projects/nimbus-local/locations/us/keyRings"
	must(t, s, "POST", "/v1/"+ring+"?keyRingId=r", `{}`)
	must(t, s, "POST", "/v1/"+ring+"/r/cryptoKeys?cryptoKeyId=k", `{"purpose":"ENCRYPT_DECRYPT"}`)
	if doc := must(t, s, "GET", "/v1/v1/"+ring+"/r/cryptoKeys/k/cryptoKeyVersions", ""); doc["totalSize"] != 1.0 {
		t.Errorf("%v", doc)
	}
	must(t, s, "POST", "/v1/v1/"+ring+"/r/cryptoKeys/k/cryptoKeyVersions/1:destroy", `{}`)
}
