package aws

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// aclBucket is a bucket that takes ACLs, on a server that enforces.
func aclBucket(t *testing.T) *Server {
	t.Helper()
	s := newEnforcingServer(t, "")
	if w := s3req(t, s, "PUT", "/demo", "", "x-amz-object-ownership", "BucketOwnerPreferred"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return s
}

func TestAnACLDecides(t *testing.T) {
	s := aclBucket(t)
	makeRole(t, s, "nobody", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:ListQueues","Resource":"*"}]}`)
	for key, acl := range map[string]string{"shut": "private", "open": "public-read", "signed": "authenticated-read"} {
		if w := s3req(t, s, "PUT", "/demo/"+key, "x", "x-amz-acl", acl); w.Code != 200 {
			t.Fatalf("%s: %d %s", acl, w.Code, w.Body)
		}
	}
	check := func(what string, w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Errorf("%s: %d, want %d", what, w.Code, want)
		}
	}
	check("anonymous, private", unsigned(s, "GET", "/demo/shut"), 403)
	check("anonymous, public", unsigned(s, "GET", "/demo/open"), 200)
	check("anonymous, for the signed", unsigned(s, "GET", "/demo/signed"), 403)
	check("a role, for the signed", asKey(t, s, "nobody", "s3", "GET", "/demo/signed", ""), 200)
	check("a role, private", asKey(t, s, "nobody", "s3", "GET", "/demo/shut", ""), 403)
	check("anonymous, reading the ACL", unsigned(s, "GET", "/demo/open?acl"), 403)
	check("anonymous, writing it", unsigned(s, "PUT", "/demo/open"), 403)
	check("anonymous, listing", unsigned(s, "GET", "/demo"), 403)

	s3req(t, s, "PUT", "/demo?acl", "", "x-amz-acl", "public-read-write")
	check("anonymous, listing a public bucket", unsigned(s, "GET", "/demo"), 200)
	check("anonymous, uploading", unsigned(s, "PUT", "/demo/new"), 200)
	check("anonymous, deleting", unsigned(s, "DELETE", "/demo/new"), 403)
	check("anonymous, a private object still", unsigned(s, "GET", "/demo/shut"), 403)
	if b, _ := s.loadBucket("demo"); !b.Public || !strings.Contains(b.PublicReason, "ACL") {
		t.Errorf("the badge: %v %q", b.Public, b.PublicReason)
	}

	// An explicit Deny wins over an ACL.
	putBucketPolicy(t, s, "demo", `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::demo/open"}]}`)
	check("denied by policy", unsigned(s, "GET", "/demo/open"), 403)
	s3req(t, s, "DELETE", "/demo?policy", "")

	// IgnorePublicAcls hides them, BlockPublicAcls keeps new ones out.
	s3req(t, s, "PUT", "/demo?publicAccessBlock", `<PublicAccessBlockConfiguration><IgnorePublicAcls>true</IgnorePublicAcls></PublicAccessBlockConfiguration>`)
	check("ignored", unsigned(s, "GET", "/demo/open"), 403)
	if w := s3req(t, s, "GET", "/demo/open?acl", ""); strings.Contains(w.Body.String(), "AllUsers") {
		t.Errorf("an ignored grant is shown: %s", w.Body)
	}
	s3req(t, s, "PUT", "/demo?publicAccessBlock", `<PublicAccessBlockConfiguration><BlockPublicAcls>true</BlockPublicAcls></PublicAccessBlockConfiguration>`)
	check("one that was there", unsigned(s, "GET", "/demo/open"), 200)
	check("a public upload", s3req(t, s, "PUT", "/demo/x", "x", "x-amz-acl", "public-read"), 403)
	check("a private one", s3req(t, s, "PUT", "/demo/x", "x", "x-amz-acl", "private"), 200)

	// Switching ACLs off: refused while the bucket's own grants something.
	if w := s3req(t, s, "PUT", "/demo?ownershipControls", ownership("BucketOwnerEnforced")); w.Code != 400 || !strings.Contains(w.Body.String(), "InvalidBucketAclWithObjectOwnership") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	s3req(t, s, "PUT", "/demo?acl", "", "x-amz-acl", "private")
	check("off", s3req(t, s, "PUT", "/demo?ownershipControls", ownership("BucketOwnerEnforced")), 200)
	check("an object's no longer counts", unsigned(s, "GET", "/demo/open"), 403)
	// "Your preexisting bucket and object ACLs are restored."
	s3req(t, s, "PUT", "/demo?ownershipControls", ownership("ObjectWriter"))
	check("on again", unsigned(s, "GET", "/demo/open"), 200)
}

func TestAnACLBelongsToAVersion(t *testing.T) {
	s := aclBucket(t)
	s3req(t, s, "PUT", "/demo?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	open := s3req(t, s, "PUT", "/demo/k", "one", "x-amz-acl", "public-read").Header().Get("x-amz-version-id")
	shut := s3req(t, s, "PUT", "/demo/k", "two").Header().Get("x-amz-version-id")
	for path, want := range map[string]int{"/demo/k": 403, "/demo/k?versionId=" + open: 200, "/demo/k?versionId=" + shut: 403} {
		if w := unsigned(s, "GET", path); w.Code != want {
			t.Errorf("%s: %d, want %d", path, w.Code, want)
		}
	}
}

func TestACLsAsHeadersAndDocuments(t *testing.T) {
	s := aclBucket(t)
	owner := s.s3OwnerID()
	s3req(t, s, "PUT", "/demo/k", "x")
	if w := s3req(t, s, "PUT", "/demo/k?acl", "", "x-amz-grant-read", `uri="`+groupEverybody+`", id=`+owner, "x-amz-grant-write-acp", "id="+owner); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	read := s3req(t, s, "GET", "/demo/k?acl", "").Body.String()
	if strings.Count(read, "<Grant>") != 3 || !strings.Contains(read, `xsi:type="Group"`) || !strings.Contains(read, "WRITE_ACP") {
		t.Errorf("%s", read)
	}
	if w := s3req(t, s, "PUT", "/demo/k?acl", read); w.Code != 200 {
		t.Errorf("writing back what was read: %d %s", w.Code, w.Body)
	}
	if again := s3req(t, s, "GET", "/demo/k?acl", "").Body.String(); again != read {
		t.Errorf("%s", again)
	}
	for name, c := range map[string]struct{ header, value, code string }{
		"another account": {"x-amz-grant-read", "id=abc", "InvalidArgument"},
		"an address":      {"x-amz-grant-read", "emailAddress=a@b.c", "UnresolvableGrantByEmailAddress"},
		"another group":   {"x-amz-grant-read", "uri=http://x", "InvalidArgument"},
		"for a bucket":    {"x-amz-acl", "log-delivery-write", "InvalidArgument"},
		"EC2's":           {"x-amz-acl", "aws-exec-read", "NotImplemented"},
		"nothing known":   {"x-amz-acl", "nonsense", "InvalidArgument"},
	} {
		if w := s3req(t, s, "PUT", "/demo/k", "new", c.header, c.value); w.Code < 400 || !strings.Contains(w.Body.String(), c.code) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := s3req(t, s, "PUT", "/demo/k", "new", "x-amz-acl", "private", "x-amz-grant-read", "id="+owner); w.Code != 400 {
		t.Errorf("both ways at once: %d", w.Code)
	}
}

func TestTheS3ConditionKeysAreSupplied(t *testing.T) {
	r := httptest.NewRequest("PUT", "/b/k?versionId=v", nil)
	for name := range grantHeaders {
		r.Header.Set(name, "id=1")
	}
	r.Header.Set("x-amz-acl", "private")
	r.Header.Set("x-amz-object-lock-mode", "GOVERNANCE")
	r.Header.Set("x-amz-object-lock-legal-hold", "ON")
	r.Header.Set("x-amz-object-lock-retain-until-date", inDays(3))
	ctx := map[string]string{}
	s3ConditionContext(ctx, r)
	for key := range supportedConditionKeys {
		if strings.HasPrefix(key, "s3:") && ctx[key] == "" {
			t.Errorf("%s is listed and not supplied", key)
		}
	}
	if ctx["s3:object-lock-remaining-retention-days"] != "3" {
		t.Errorf("%v", ctx)
	}
}

// AWS's own example: uploads only with the bucket owner's full control.
func TestAPolicyCanAskAboutTheACL(t *testing.T) {
	s := aclBucket(t)
	makeRole(t, s, "up", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:PutObject","s3:PutObjectAcl"],"Resource":"*","Condition":{"StringEquals":{"s3:x-amz-acl":"bucket-owner-full-control"}}}]}`)
	for acl, want := range map[string]int{"bucket-owner-full-control": 200, "public-read": 403, "": 403} {
		r := httptest.NewRequest("PUT", "/demo/k", strings.NewReader("x"))
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=up/20261110/us-east-1/s3/aws4_request, Signature=x")
		if acl != "" {
			r.Header.Set("x-amz-acl", acl)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%q: %d, want %d %s", acl, w.Code, want, w.Body)
		}
	}
}
