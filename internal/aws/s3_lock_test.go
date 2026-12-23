package aws

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func inDays(n int) string {
	return time.Now().UTC().Add(time.Duration(n)*24*time.Hour - time.Minute).Format(time.RFC3339)
}

func lockBucket(t *testing.T, s *Server, name string) {
	t.Helper()
	if w := s3req(t, s, "PUT", "/"+name, "", "x-amz-bucket-object-lock-enabled", "true"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

const md5OfX = "ndTkYSaMgDT1yFZOFVxnpg==" // of "x"

func putLocked(t *testing.T, s *Server, path, mode string, days int) string {
	t.Helper()
	w := s3req(t, s, "PUT", path, "x", "x-amz-object-lock-mode", mode, "x-amz-object-lock-retain-until-date", inDays(days), "x-amz-sdk-checksum-algorithm", "CRC32")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return w.Header().Get("x-amz-version-id")
}

func TestALockedVersionCannotBeDeleted(t *testing.T) {
	s := newTestServer(t)
	lockBucket(t, s, "demo")
	governed, strict := putLocked(t, s, "/demo/g", "GOVERNANCE", 1), putLocked(t, s, "/demo/c", "COMPLIANCE", 1)
	held := s3req(t, s, "PUT", "/demo/h", "x", "x-amz-object-lock-legal-hold", "ON").Header().Get("x-amz-version-id")
	bypass := []string{"x-amz-bypass-governance-retention", "true"}
	status := func(what string, w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Errorf("%s: %d %s, want %d", what, w.Code, w.Body, want)
		}
	}
	status("governed", s3req(t, s, "DELETE", "/demo/g?versionId="+governed, ""), 403)
	status("strict", s3req(t, s, "DELETE", "/demo/c?versionId="+strict, "", bypass...), 403)
	status("held", s3req(t, s, "DELETE", "/demo/h?versionId="+held, "", bypass...), 403)
	if w := s3req(t, s, "POST", "/demo?delete", "<Delete><Object><Key>g</Key><VersionId>"+governed+"</VersionId></Object></Delete>"); !strings.Contains(w.Body.String(), "AccessDenied") {
		t.Errorf("in a batch: %s", w.Body)
	}
	// A plain delete lays a marker, a new upload a version, and neither is
	// what was locked.
	status("a marker", s3req(t, s, "DELETE", "/demo/g", ""), 204)
	status("a new version", s3req(t, s, "PUT", "/demo/c", "y"), 200)
	status("the old one still", s3req(t, s, "GET", "/demo/c?versionId="+strict, ""), 200)
	status("lifting the hold", s3req(t, s, "PUT", "/demo/h?legal-hold&versionId="+held, "<LegalHold><Status>OFF</Status></LegalHold>"), 200)
	status("no longer held", s3req(t, s, "DELETE", "/demo/h?versionId="+held, ""), 204)
	status("bypassed", s3req(t, s, "DELETE", "/demo/g?versionId="+governed, "", bypass...), 204)
}

func TestRetentionCanBeExtendedAndNotShortened(t *testing.T) {
	s := newTestServer(t)
	lockBucket(t, s, "demo")
	doc := func(mode string, days int) string {
		return "<Retention><Mode>" + mode + "</Mode><RetainUntilDate>" + inDays(days) + "</RetainUntilDate></Retention>"
	}
	for _, c := range []struct {
		what, mode, body string
		bypass           bool
		want             int
	}{
		{"longer", "COMPLIANCE", doc("COMPLIANCE", 9), false, 200},
		{"shorter", "COMPLIANCE", doc("COMPLIANCE", 2), true, 403},
		{"another mode", "COMPLIANCE", doc("GOVERNANCE", 9), true, 403},
		{"none", "COMPLIANCE", "<Retention/>", true, 403},
		{"longer", "GOVERNANCE", doc("GOVERNANCE", 9), false, 200},
		{"shorter", "GOVERNANCE", doc("GOVERNANCE", 2), false, 403},
		{"shorter with the bypass", "GOVERNANCE", doc("GOVERNANCE", 2), true, 200},
		{"none", "GOVERNANCE", "<Retention/>", false, 403},
		{"none with the bypass", "GOVERNANCE", "<Retention/>", true, 200},
		{"a past date", "GOVERNANCE", doc("GOVERNANCE", -1), true, 400},
		{"an unknown mode", "GOVERNANCE", doc("FOREVER", 9), true, 400},
	} {
		putLocked(t, s, "/demo/k", c.mode, 5)
		var h []string
		if c.bypass {
			h = []string{"x-amz-bypass-governance-retention", "true"}
		}
		if w := s3req(t, s, "PUT", "/demo/k?retention", c.body, h...); w.Code != c.want {
			t.Errorf("%s, %s: %d %s, want %d", c.mode, c.what, w.Code, w.Body, c.want)
		}
	}
	if w := s3req(t, s, "GET", "/demo/k?retention", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "<Mode>GOVERNANCE</Mode>") {
		t.Errorf("reading it: %d %s", w.Code, w.Body)
	}
	if w := s3req(t, s, "HEAD", "/demo/k", ""); w.Header().Get("x-amz-object-lock-mode") != "GOVERNANCE" || w.Header().Get("x-amz-object-lock-retain-until-date") == "" {
		t.Errorf("on a HEAD: %v", w.Header())
	}
	if w := s3req(t, s, "GET", "/demo/k?legal-hold", ""); w.Code != 404 || !strings.Contains(w.Body.String(), "NoSuchObjectLockConfiguration") {
		t.Errorf("a hold never set: %d %s", w.Code, w.Body)
	}
}

func TestABucketsDefaultRetention(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	rule := `<ObjectLockConfiguration><ObjectLockEnabled>Enabled</ObjectLockEnabled><Rule><DefaultRetention><Mode>COMPLIANCE</Mode><Days>10</Days></DefaultRetention></Rule></ObjectLockConfiguration>`
	if w := s3req(t, s, "PUT", "/demo?object-lock", rule); w.Code != 409 {
		t.Errorf("without versioning: %d %s", w.Code, w.Body)
	}
	if w := s3req(t, s, "PUT", "/demo/k", "x", "x-amz-object-lock-legal-hold", "ON"); w.Code != 400 {
		t.Errorf("a hold where nothing locks: %d", w.Code)
	}
	s3req(t, s, "PUT", "/demo?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	if w := s3req(t, s, "PUT", "/demo?object-lock", rule); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := s3req(t, s, "GET", "/demo?object-lock", ""); !strings.Contains(w.Body.String(), "<Days>10</Days>") {
		t.Errorf("%s", w.Body)
	}
	if w := s3req(t, s, "PUT", "/demo?versioning", `<VersioningConfiguration><Status>Suspended</Status></VersioningConfiguration>`); w.Code != 409 {
		t.Errorf("suspending versioning: %d", w.Code)
	}
	if w := s3req(t, s, "PUT", "/demo/k", "x"); w.Code != 400 {
		t.Errorf("an upload with no checksum: %d", w.Code)
	}
	s3req(t, s, "PUT", "/demo/k", "x", "Content-MD5", md5OfX)
	_, info, _ := s.objects.get("demo", "k")
	if days := time.Until(info.Lock.Until).Hours() / 24; info.Lock.Mode != "COMPLIANCE" || days < 9.9 || days > 10 {
		t.Errorf("the default: %+v", info.Lock)
	}
	putLocked(t, s, "/demo/own", "GOVERNANCE", 3)
	if _, info, _ := s.objects.get("demo", "own"); info.Lock.Mode != "GOVERNANCE" {
		t.Errorf("an upload's own retention: %+v", info.Lock)
	}
	for _, junk := range []string{
		strings.Replace(rule, "<Days>10</Days>", "<Days>10</Days><Years>1</Years>", 1),
		strings.Replace(rule, "<Days>10</Days>", "", 1), strings.Replace(rule, "10", "0", 1), strings.Replace(rule, "COMPLIANCE", "X", 1),
		strings.Replace(rule, "<Days>10</Days>", "<DefaultEventHold><Days>1</Days></DefaultEventHold>", 1),
	} {
		if w := s3req(t, s, "PUT", "/demo?object-lock", junk); w.Code < 400 {
			t.Errorf("accepted %s", junk)
		}
	}
	// A locked version outlives a lifecycle rule.
	s3req(t, s, "PUT", "/demo?lifecycle", `<LifecycleConfiguration><Rule><ID>a</ID><Status>Enabled</Status><Filter><Prefix></Prefix></Filter><NoncurrentVersionExpiration><NoncurrentDays>1</NoncurrentDays></NoncurrentVersionExpiration></Rule></LifecycleConfiguration>`)
	s3req(t, s, "PUT", "/demo/k", "x", "Content-MD5", md5OfX)
	if n := s.sweepLifecycle(time.Now().Add(5 * 24 * time.Hour)); n != 0 {
		t.Errorf("a sweep took %d locked versions", n)
	}
	if n := s.sweepLifecycle(time.Now().Add(20 * 24 * time.Hour)); n != 1 {
		t.Errorf("a sweep after the retention took %d", n)
	}
	// Nor may such a bucket take access logs.
	makeBucket(t, s, "src")
	if w := s3req(t, s, "PUT", "/src?logging", `<BucketLoggingStatus><LoggingEnabled><TargetBucket>demo</TargetBucket><TargetPrefix/></LoggingEnabled></BucketLoggingStatus>`); w.Code != 400 {
		t.Errorf("logs into a locked bucket: %d", w.Code)
	}
}

func TestBypassingNeedsPermission(t *testing.T) {
	s := newEnforcingServer(t, "")
	lockBucket(t, s, "demo")
	id := putLocked(t, s, "/demo/k", "GOVERNANCE", 5)
	makeRole(t, s, "del", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:DeleteObjectVersion","s3:GetObject"],"Resource":"*"}]}`)
	makeRole(t, s, "boss", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:DeleteObjectVersion","s3:BypassGovernanceRetention"],"Resource":"*"}]}`)
	try := func(role string) int {
		r := httptest.NewRequest("DELETE", "/demo/k?versionId="+id, nil)
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+role+"/20261110/us-east-1/s3/aws4_request, Signature=x")
		r.Header.Set("x-amz-bypass-governance-retention", "true")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	if h := asKey(t, s, "del", "s3", "GET", "/demo/k", "").Header(); h.Get("x-amz-object-lock-mode") != "" {
		t.Error("the lock is shown to a role that may not read it")
	}
	if got := try("del"); got != 403 {
		t.Errorf("without it: %d", got)
	}
	if got := try("boss"); got != 204 {
		t.Errorf("with it: %d", got)
	}
}

// AWS's example of a limit on how long anybody may lock something.
func TestAPolicyLimitsRetention(t *testing.T) {
	s := newEnforcingServer(t, "")
	lockBucket(t, s, "demo")
	s3req(t, s, "PUT", "/demo/k", "x")
	makeRole(t, s, "r", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`)
	putBucketPolicy(t, s, "demo", `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:PutObjectRetention","Resource":"arn:aws:s3:::demo/*","Condition":{"NumericGreaterThan":{"s3:object-lock-remaining-retention-days":"10"}}}]}`)
	for days, want := range map[int]int{5: 200, 30: 403} {
		body := "<Retention><Mode>GOVERNANCE</Mode><RetainUntilDate>" + inDays(days) + "</RetainUntilDate></Retention>"
		if w := asKey(t, s, "r", "s3", "PUT", "/demo/k?retention", body); w.Code != want {
			t.Errorf("%d days: %d %s", days, w.Code, w.Body)
		}
	}
}

func TestALockSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	before := newObjectStore(dir)
	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	info := before.put("b", "k", []byte("x"), objectInfo{Lock: &objectLock{Mode: "COMPLIANCE", Until: until, Hold: "ON"}, ACL: []aclGrant{groupGrant(groupEverybody, "READ")}, Replication: "COMPLETED"}, true)
	after := newObjectStore(dir)
	after.load()
	_, got, ok := after.getVersion("b", "k", info.VersionID)
	if !ok || got.Lock == nil || !got.Lock.Until.Equal(until) || got.Lock.Hold != "ON" || len(got.ACL) != 1 || got.Replication != "COMPLETED" {
		t.Errorf("%v %+v", ok, got)
	}
}
