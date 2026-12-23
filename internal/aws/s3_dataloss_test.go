package aws

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// Every test here is a request that answered success, or close to it, while
// changing an object the caller had not asked to change. Measured with
// aws-cli 1.40.33 and the aws provider 5.100.0 on 2026-12-13.

func s3Content(t *testing.T, s *Server, path string) string {
	t.Helper()
	rec := s3req(t, s, http.MethodGet, path, "")
	if rec.Code != 200 {
		return fmt.Sprintf("(%d)", rec.Code)
	}
	return rec.Body.String()
}

func s3Put(t *testing.T, s *Server, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	rec := s3req(t, s, http.MethodPut, path, body, headers...)
	if rec.Code != 200 {
		t.Fatalf("PUT %s: %d %s", path, rec.Code, rec.Body)
	}
	return rec
}

// wantS3 checks the status and, for a refusal, the code and that it says why.
func wantS3(t *testing.T, rec *httptest.ResponseRecorder, what string, status int, code string) {
	t.Helper()
	if rec.Code != status || !strings.Contains(rec.Body.String(), code) {
		t.Errorf("%s: %d %s, want %d %s", what, rec.Code, rec.Body, status, code)
	}
}

// --- copies ----------------------------------------------------------------

func TestACopyCarriesTheBytesAndWhatIsWithThem(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "from")
	makeBucket(t, s, "to")
	s3Put(t, s, "/from/dir/a%20b+c.txt", "hello", "Content-Type", "text/plain", "x-amz-meta-owner", "me",
		"Cache-Control", "max-age=60", "x-amz-tagging", "team=red",
		"x-amz-website-redirect-location", "/elsewhere", "x-amz-storage-class", "GLACIER")

	// The header is URL-encoded, and starts with a slash or does not.
	for i, source := range []string{"from/dir/a%20b%2Bc.txt", "/from/dir/a%20b%2Bc.txt", "from%2Fdir%2Fa%20b%2Bc.txt"} {
		path := fmt.Sprintf("/to/copy%d", i)
		rec := s3Put(t, s, path, "", "x-amz-copy-source", source)
		wantS3(t, rec, source, 200, "<CopyObjectResult")
		wantS3(t, rec, source, 200, "5d41402abc4b2a76b9719d911017c592")
		got := s3req(t, s, http.MethodGet, path, "")
		if got.Body.String() != "hello" {
			t.Fatalf("copying %s gave %q", source, got.Body)
		}
		for name, want := range map[string]string{
			"Content-Type": "text/plain", "x-amz-tagging-count": "1", "Cache-Control": "max-age=60",
			// The copy's own, not the source's.
			"x-amz-website-redirect-location": "", "x-amz-storage-class": "",
		} {
			if h := got.Header().Get(name); h != want {
				t.Errorf("the copy's %s is %q, want %q", name, h, want)
			}
		}
		if got.Header()["x-amz-meta-owner"] == nil {
			t.Error("the copy lost its metadata")
		}
	}
	if got := s3Content(t, s, "/from/dir/a%20b+c.txt"); got != "hello" {
		t.Errorf("the source is now %q", got)
	}

	s3Put(t, s, "/to/new", "", "x-amz-copy-source", "from/dir/a%20b%2Bc.txt", "x-amz-metadata-directive", "REPLACE",
		"Content-Type", "text/html", "x-amz-tagging-directive", "REPLACE", "x-amz-tagging", "a=1&b=2")
	got := s3req(t, s, http.MethodGet, "/to/new", "")
	if got.Body.String() != "hello" || got.Header().Get("Content-Type") != "text/html" ||
		got.Header()["x-amz-meta-owner"] != nil || got.Header().Get("Cache-Control") != "" ||
		got.Header().Get("x-amz-tagging-count") != "2" {
		t.Errorf("REPLACE gave %q %v", got.Body, got.Header())
	}
}

func TestACopyThatCannotBeMadeChangesNothing(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	s3Put(t, s, "/b/src", "source")
	s3Put(t, s, "/b/kept", "keep me")
	s3Put(t, s, "/b/src2", "x", "x-amz-storage-class", "STANDARD_IA")
	etag := s3req(t, s, http.MethodHead, "/b/src", "").Header().Get("ETag")
	past := time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)
	future := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	const src = "x-amz-copy-source"
	for _, c := range []struct {
		what    string
		status  int
		code    string
		headers []string
	}{
		{"no such key", 404, "NoSuchKey", []string{src, "b/none"}},
		{"no such bucket", 404, "NoSuchBucket", []string{src, "none/src"}},
		{"no such version", 404, "NoSuchVersion", []string{src, "b/src?versionId=abc"}},
		{"no key in the source", 400, "InvalidArgument", []string{src, "b"}},
		{"a bad escape", 400, "InvalidArgument", []string{src, "b/%zz"}},
		{"an empty source", 400, "InvalidArgument", []string{src, ""}},
		{"an access point", 400, "NotImplemented", []string{src, "arn:aws:s3:us-east-1:1:accesspoint/p/object/k"}},
		{"a bad directive", 400, "InvalidArgument", []string{src, "b/src", "x-amz-metadata-directive", "MERGE"}},
		{"if-match", 412, "PreconditionFailed", []string{src, "b/src", "x-amz-copy-source-if-match", `"0"`}},
		{"if-none-match", 412, "PreconditionFailed", []string{src, "b/src", "x-amz-copy-source-if-none-match", etag}},
		{"if-modified-since", 412, "PreconditionFailed", []string{src, "b/src", "x-amz-copy-source-if-modified-since", future}},
		{"if-unmodified-since", 412, "PreconditionFailed", []string{src, "b/src", "x-amz-copy-source-if-unmodified-since", past}},
		{"over something", 412, "PreconditionFailed", []string{src, "b/src", "If-None-Match", "*"}},
	} {
		wantS3(t, s3req(t, s, http.MethodPut, "/b/kept", "", c.headers...), c.what, c.status, c.code)
		if got := s3Content(t, s, "/b/kept"); got != "keep me" {
			t.Fatalf("%s left the destination as %q", c.what, got)
		}
	}

	// The ETag decides when a date beside it says otherwise.
	rec := s3req(t, s, http.MethodPut, "/b/made", "", src, "b/src",
		"x-amz-copy-source-if-match", etag, "x-amz-copy-source-if-unmodified-since", past)
	wantS3(t, rec, "the ETag matches", 200, "CopyObjectResult")

	// Onto itself.
	wantS3(t, s3req(t, s, http.MethodPut, "/b/src", "", src, "b/src"), "onto itself", 400, "InvalidRequest")
	if got := s3Content(t, s, "/b/src"); got != "source" {
		t.Fatalf("copying an object onto itself left %q", got)
	}
	s3Put(t, s, "/b/src", "", src, "b/src", "x-amz-metadata-directive", "REPLACE", "x-amz-meta-new", "1")
	s3Put(t, s, "/b/src", "", src, "b/src", "x-amz-storage-class", "GLACIER")
	got := s3req(t, s, http.MethodGet, "/b/src", "")
	if got.Body.String() != "source" || got.Header()["x-amz-meta-new"] == nil || got.Header().Get("x-amz-storage-class") != "GLACIER" {
		t.Errorf("changing an object in place gave %q %v", got.Body, got.Header())
	}
}

func TestACopyCanNameAVersion(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "v")
	s3req(t, s, http.MethodPut, "/v?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	first := s3Put(t, s, "/v/k", "one").Header().Get("x-amz-version-id")
	s3Put(t, s, "/v/k", "two")

	rec := s3Put(t, s, "/v/old", "", "x-amz-copy-source", "v/k?versionId="+first)
	if got := s3Content(t, s, "/v/old"); got != "one" {
		t.Errorf("copying version one gave %q", got)
	}
	if rec.Header().Get("x-amz-copy-source-version-id") != first || rec.Header().Get("x-amz-version-id") == "" {
		t.Errorf("the versions are not named: %v", rec.Header())
	}
	// An old version onto its own key is how one is restored.
	s3Put(t, s, "/v/k", "", "x-amz-copy-source", "v/k?versionId="+first)
	if got := s3Content(t, s, "/v/k"); got != "one" {
		t.Errorf("restoring version one gave %q", got)
	}

	marker := s3req(t, s, http.MethodDelete, "/v/k", "").Header().Get("x-amz-version-id")
	wantS3(t, s3req(t, s, http.MethodPut, "/v/x", "", "x-amz-copy-source", "v/k"), "a deleted source", 404, "NoSuchKey")
	wantS3(t, s3req(t, s, http.MethodPut, "/v/x", "", "x-amz-copy-source", "v/k?versionId="+marker), "a marker by id", 400, "InvalidRequest")
}

func TestAPartCanBeCopied(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	s3Put(t, s, "/b/src", "0123456789")
	id := startUpload(t, s, "b", "big")
	part := func(n int, headers ...string) *httptest.ResponseRecorder {
		return s3req(t, s, http.MethodPut, fmt.Sprintf("/b/big?partNumber=%d&uploadId=%s", n, id), "",
			append([]string{"x-amz-copy-source", "b/src"}, headers...)...)
	}
	list := ""
	for i, spec := range []string{"bytes=0-3", "bytes=4-9"} {
		rec := part(i+1, "x-amz-copy-source-range", spec)
		wantS3(t, rec, spec, 200, "<CopyPartResult")
		etag := between(rec.Body.String(), "<ETag>", "</ETag>")
		list += fmt.Sprintf("<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", i+1, etag)
	}
	for _, spec := range []string{"bytes=4-10", "bytes=-3", "bytes=5-", "4-9", "bytes=9-4"} {
		wantS3(t, part(3, "x-amz-copy-source-range", spec), spec, 400, "InvalidArgument")
	}
	wantS3(t, part(3, "x-amz-copy-source", "b/none"), "a missing source", 404, "NoSuchKey")
	wantS3(t, s3req(t, s, http.MethodPost, "/b/big?uploadId="+id, "<CompleteMultipartUpload>"+list+"</CompleteMultipartUpload>"),
		"completing", 200, "-2")
	if got := s3Content(t, s, "/b/big"); got != "0123456789" {
		t.Errorf("two copied parts made %q", got)
	}
}

func between(s, from, to string) string {
	_, s, _ = strings.Cut(s, from)
	s, _, _ = strings.Cut(s, to)
	return s
}

func startUpload(t *testing.T, s *Server, bucket, key string, headers ...string) string {
	t.Helper()
	s.uploads.least = 0 // so that parts can be a few letters
	rec := s3req(t, s, http.MethodPost, "/"+bucket+"/"+key+"?uploads", "", headers...)
	id := between(rec.Body.String(), "<UploadId>", "</UploadId>")
	if id == "" {
		t.Fatalf("no upload id: %d %s", rec.Code, rec.Body)
	}
	return id
}

// --- a write that is not an upload, a delete that is not one ---------------

func TestAnUnknownWriteIsRefusedAndChangesNothing(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	makeBucket(t, s, "empty")
	s3Put(t, s, "/b/k", "keep me")
	for _, c := range []string{
		"PUT renameObject", "PUT encryption", "PUT annotation=a",
		"PUT website", "PUT nobody-knows-this", "PUT versionId=null", "PUT uploadId=x", "PUT partNumber=1",
		"DELETE acl", "DELETE annotation=a", "DELETE nobody-knows-this", "DELETE uploads", "DELETE retention",
		"DELETE versionId=", "DELETE tagging&versionId=", "PUT tagging&acl", "DELETE tagging&uploadId=x",
		"POST restore", "POST select&select-type=2",
		"GET torrent", "GET annotation=a", "HEAD legal-hold",
	} {
		method, param, _ := strings.Cut(c, " ")
		rec := s3req(t, s, method, "/b/k?"+param, "<x/>")
		if rec.Code < 400 || rec.Code >= 500 {
			t.Errorf("%s answered %d %s", c, rec.Code, rec.Body)
		}
		if rec.Body.String() == "keep me" {
			t.Errorf("%s answered with the object itself", c)
		}
		if got := s3Content(t, s, "/b/k"); got != "keep me" {
			t.Fatalf("%s left the object as %q", c, got)
		}
	}
	// Named, so a person can tell which part was not served.
	wantS3(t, s3req(t, s, http.MethodPut, "/b/k?renameObject", "<x/>"), "renameObject", 400, "?renameObject")
	// Appending is for a kind of bucket Nimbus has not got; taken for an
	// upload it replaced the object.
	for _, h := range []string{"x-amz-write-offset-bytes", "x-amz-object-lock-mode", "x-amz-grant-read"} {
		wantS3(t, s3req(t, s, http.MethodPut, "/b/k", "more", h, "7"), h, 400, "Code")
	}
	wantS3(t, s3req(t, s, http.MethodDelete, "/b/k", "", "x-amz-if-match-size", "1"), "if-match-size", 400, "NotImplemented")
	if got := s3Content(t, s, "/b/k"); got != "keep me" {
		t.Fatalf("a refused header left %q", got)
	}

	for _, param := range []string{"metadataTable", "metadataConfiguration", "abac", "nobody-knows-this", "tagging&nobody"} {
		wantS3(t, s3req(t, s, http.MethodDelete, "/empty?"+param, ""), "DELETE ?"+param, 400, "NotImplemented")
		wantS3(t, s3req(t, s, http.MethodPut, "/made?"+param, "<x/>"), "PUT ?"+param, 400, "NotImplemented")
	}
	if rec := s3req(t, s, http.MethodHead, "/empty", ""); rec.Code != 200 {
		t.Error("an unknown DELETE deleted the bucket")
	}
	if rec := s3req(t, s, http.MethodHead, "/made", ""); rec.Code != 404 {
		t.Error("an unknown PUT made a bucket")
	}
}

// What any request may carry must not stop it: how it is signed, and the
// operation's name from the newer SDKs.
func TestAWriteMayBeSignedInItsURL(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	expires := fmt.Sprint(time.Now().Add(time.Hour).Unix())
	for _, q := range []string{
		"x-id=PutObject", "AWSAccessKeyId=nimbus&Signature=x&Expires=" + expires,
		"X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=nimbus%2F20261213%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-SignedHeaders=host&X-Amz-Signature=x&X-Amz-Expires=3600&X-Amz-Date=" +
			time.Now().UTC().Format("20060102T150405Z"),
	} {
		r := httptest.NewRequest(http.MethodPut, "/b/"+q[:4]+"?"+q, strings.NewReader("x"))
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		if rec.Code != 200 {
			t.Errorf("PUT ?%s: %d %s", q, rec.Code, rec.Body)
		}
	}
}

// --- tags, ACL, attributes ---------------------------------------------------

func TestTagsAreKeptBesideTheObject(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	s3Put(t, s, "/b/k", "keep me")
	get := func(path string) string {
		rec := s3req(t, s, http.MethodGet, path, "")
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<TagSet>") {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
		return between(rec.Body.String(), "<TagSet>", "</TagSet>")
	}
	const one = "<Tag><Key>team</Key><Value>red &amp; blue</Value></Tag>"
	tagging := func(tags string) string {
		return `<Tagging xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><TagSet>` + tags + "</TagSet></Tagging>"
	}
	if got := get("/b/k?tagging"); strings.TrimSpace(got) != "" {
		t.Errorf("a new object has tags %s", got)
	}
	s3Put(t, s, "/b/k?tagging", tagging(one))
	if got := strings.Join(strings.Fields(get("/b/k?tagging")), " "); !strings.Contains(got, "<Key>team</Key> <Value>red &amp; blue</Value>") {
		t.Errorf("the tags read back as %s", got)
	}
	many := ""
	for i := 0; i < 11; i++ {
		many += fmt.Sprintf("<Tag><Key>%d</Key><Value/></Tag>", i)
	}
	for what, body := range map[string]string{
		"eleven": tagging(many), "twice": tagging(one + one), "no key": tagging("<Tag><Key/><Value>v</Value></Tag>"),
		"a long key":   tagging("<Tag><Key>" + strings.Repeat("k", 129) + "</Key><Value/></Tag>"),
		"a long value": tagging("<Tag><Key>k</Key><Value>" + strings.Repeat("v", 257) + "</Value></Tag>"),
		"not XML":      "nonsense", "another document": "<Other/>",
	} {
		if rec := s3req(t, s, http.MethodPut, "/b/k?tagging", body); rec.Code != 400 {
			t.Errorf("%s: %d %s", what, rec.Code, rec.Body)
		}
	}
	if !strings.Contains(get("/b/k?tagging"), "red &amp; blue") || s3Content(t, s, "/b/k") != "keep me" {
		t.Error("a refused tag set changed something")
	}
	if rec := s3req(t, s, http.MethodDelete, "/b/k?tagging", ""); rec.Code != 204 {
		t.Errorf("deleting the tags: %d %s", rec.Code, rec.Body)
	}
	if got := get("/b/k?tagging"); strings.Contains(got, "team") || s3Content(t, s, "/b/k") != "keep me" {
		t.Errorf("after deleting the tags: %s, content %q", got, s3Content(t, s, "/b/k"))
	}
	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		wantS3(t, s3req(t, s, m, "/b/none?tagging", tagging(one)), m+" a missing object's tags", 404, "NoSuchKey")
	}
}

// Each version has its own tags, and setting them makes no new version.
func TestTagsBelongToAVersion(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "v")
	s3req(t, s, http.MethodPut, "/v?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	first := s3Put(t, s, "/v/k", "one").Header().Get("x-amz-version-id")
	s3Put(t, s, "/v/k", "two", "x-amz-tagging", "of=two")
	s3Put(t, s, "/v/k?tagging&versionId="+first, "<Tagging><TagSet><Tag><Key>of</Key><Value>one</Value></Tag></TagSet></Tagging>")
	for path, want := range map[string]string{"/v/k?tagging": "two", "/v/k?tagging&versionId=" + first: "one"} {
		if got := between(s3req(t, s, http.MethodGet, path, "").Body.String(), "<Value>", "</Value>"); got != want {
			t.Errorf("%s is %q, want %q", path, got, want)
		}
	}
	if n := strings.Count(s3req(t, s, http.MethodGet, "/v?versions", "").Body.String(), "<Version>"); n != 2 {
		t.Errorf("%d versions, want 2", n)
	}
	wantS3(t, s3req(t, s, http.MethodGet, "/v/k?tagging&versionId=none", ""), "no such version", 404, "NoSuchVersion")
}

// Every way to ask for an ACL of a bucket that has none, which is a new
// bucket's setting, and what may be asked for all the same.
func TestAnACLThatGrantsAnythingIsRefused(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	s3Put(t, s, "/b/k", "keep me")
	owner := s3req(t, s, http.MethodGet, "/b/k?acl", "").Body.String()
	if !strings.Contains(owner, "FULL_CONTROL") || strings.Contains(owner, "AllUsers") {
		t.Fatalf("an object's ACL: %s", owner)
	}
	if got := s3req(t, s, http.MethodGet, "/b?acl", "").Body.String(); got != owner {
		t.Errorf("the bucket's: %s", got)
	}
	const open, close = "<AccessControlList>", "</AccessControlList>"
	everyone := `<Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="Group"><URI>http://acs.amazonaws.com/groups/global/AllUsers</URI></Grantee><Permission>READ</Permission></Grant>`
	someone := `<Grant><Grantee><ID>abc</ID></Grantee><Permission>READ</Permission></Grant>`
	before, after, _ := strings.Cut(owner, open)
	_, tail, _ := strings.Cut(after, close)

	for what, c := range map[string][]string{
		"an upload":           {"PUT", "/b/k", "new"},
		"a new bucket":        {"PUT", "/c", ""},
		"the bucket's own":    {"PUT", "/b", ""},
		"a bucket's ACL":      {"PUT", "/b?acl", ""},
		"an object's ACL":     {"PUT", "/b/k?acl", ""},
		"a copy":              {"PUT", "/b/copy", "", "x-amz-copy-source", "b/k"},
		"a multipart upload":  {"POST", "/b/big?uploads", ""},
		"a version's own ACL": {"PUT", "/b/k?acl&versionId=null", ""},
	} {
		for _, h := range [][2]string{{"x-amz-acl", "public-read"}, {"x-amz-acl", "public-read-write"}, {"x-amz-acl", "authenticated-read"},
			{"x-amz-acl", "aws-exec-read"}, {"x-amz-acl", "bucket-owner-read"}, {"x-amz-acl", "log-delivery-write"}, {"x-amz-acl", "nonsense"},
			{"x-amz-grant-read", "uri=x"}, {"x-amz-grant-full-control", "id=1"}} {
			rec := s3req(t, s, c[0], c[1], c[2], append([]string{h[0], h[1]}, c[3:]...)...)
			if what == "a new bucket" || what == "the bucket's own" { // S3 has a code of its own for this one
				wantS3(t, rec, what, 400, "InvalidBucketAclWithObjectOwnership")
				continue
			}
			wantS3(t, rec, what+" with "+h[0]+" "+h[1], 400, "AccessControlListNotSupported")
			wantS3(t, rec, what, 400, h[0])
		}
	}
	for _, path := range []string{"/b?acl", "/b/k?acl"} {
		for what, body := range map[string]string{
			"everyone":     before + open + strings.TrimSuffix(after, close+tail) + everyone + close + tail,
			"somebody":     before + open + strings.TrimSuffix(after, close+tail) + someone + close + tail,
			"nobody":       before + open + close + tail,
			"owner's READ": strings.Replace(owner, "FULL_CONTROL", "READ", 1),
		} {
			wantS3(t, s3req(t, s, http.MethodPut, path, body), path+", "+what, 400, "AccessControlListNotSupported")
		}
		wantS3(t, s3req(t, s, http.MethodPut, path, "junk<"), "not XML", 400, "MalformedXML")
		s3Put(t, s, path, owner) // what was read can be written back
	}
	if s.store.Exists(bucketARN("c")) || s3Content(t, s, "/b/k") != "keep me" ||
		s3req(t, s, http.MethodGet, "/b/copy", "").Code != 404 {
		t.Error("a refused ACL changed something")
	}
	for _, acl := range []string{"private", "bucket-owner-full-control"} {
		for _, path := range []string{"/b/" + acl, "/c-" + acl, "/b?acl", "/b/k?acl"} {
			s3Put(t, s, path, "", "x-amz-acl", acl)
		}
	}
	if got := s3req(t, s, http.MethodGet, "/b/k?acl", "").Body.String(); got != owner {
		t.Errorf("after all of it: %s", got)
	}
}

func TestAttributesAreNotTheObject(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	s3Put(t, s, "/b/k", "hello", "x-amz-storage-class", "STANDARD_IA")
	rec := s3req(t, s, http.MethodGet, "/b/k?attributes", "", "x-amz-object-attributes", "ETag,ObjectSize, StorageClass,ObjectParts")
	for _, want := range []string{"<ETag>5d41402abc4b2a76b9719d911017c592</ETag>", "<ObjectSize>5</ObjectSize>", "<StorageClass>STANDARD_IA</StorageClass>"} {
		wantS3(t, rec, "attributes", 200, want)
	}
	if strings.Contains(rec.Body.String(), "ObjectParts") || rec.Header().Get("Last-Modified") == "" {
		t.Errorf("attributes: %v %s", rec.Header(), rec.Body)
	}
	wantS3(t, s3req(t, s, http.MethodGet, "/b/k?attributes", "", "x-amz-object-attributes", "Colour"), "a bad name", 400, "InvalidArgument")
}

// --- conditions ----------------------------------------------------------------

func TestAConditionalWriteIsConditional(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	s3Put(t, s, "/b/k", "one", "If-None-Match", "*")
	wantS3(t, s3req(t, s, http.MethodPut, "/b/k", "two", "If-None-Match", "*"), "a second create", 412, "PreconditionFailed")
	wantS3(t, s3req(t, s, http.MethodPut, "/b/k", "two", "If-Match", `"0"`), "a stale ETag", 412, "PreconditionFailed")
	wantS3(t, s3req(t, s, http.MethodPut, "/b/none", "two", "If-Match", `"0"`), "nothing to match", 404, "NoSuchKey")
	wantS3(t, s3req(t, s, http.MethodPut, "/b/k", "two", "If-None-Match", `"0"`), "only * is allowed", 400, "NotImplemented")
	if got := s3Content(t, s, "/b/k"); got != "one" {
		t.Fatalf("a failed condition left %q", got)
	}
	etag := s3req(t, s, http.MethodHead, "/b/k", "").Header().Get("ETag")
	// With its quotes or without: the CLI sends what it was given.
	etag = s3Put(t, s, "/b/k", "two", "If-Match", strings.Trim(etag, `"`)).Header().Get("ETag")

	id := startUpload(t, s, "b", "k")
	p := uploadOnePart(t, s, "b", "k", id, 1, "three")
	body := "<CompleteMultipartUpload>" + p + "</CompleteMultipartUpload>"
	wantS3(t, s3req(t, s, http.MethodPost, "/b/k?uploadId="+id, body, "If-None-Match", "*"), "completing over it", 412, "PreconditionFailed")
	if got := s3Content(t, s, "/b/k"); got != "two" {
		t.Fatalf("a failed completion left %q", got)
	}
	wantS3(t, s3req(t, s, http.MethodPost, "/b/k?uploadId="+id, body, "If-Match", etag), "completing again", 200, "-1")

	wantS3(t, s3req(t, s, http.MethodDelete, "/b/k", "", "If-Match", `"0"`), "deleting what changed", 412, "PreconditionFailed")
	wantS3(t, s3req(t, s, http.MethodDelete, "/b/none", "", "If-Match", "*"), "deleting nothing", 412, "PreconditionFailed")
	wantS3(t, s3req(t, s, http.MethodDelete, "/b/none", "", "If-Match", `"0"`), "deleting nothing by ETag", 404, "NoSuchKey")
	s3Put(t, s, "/b/other", "x")
	rec := s3req(t, s, http.MethodPost, "/b?delete", `<Delete><Object><Key>k</Key><ETag>0</ETag></Object>
		<Object><Key>k</Key><Size>5</Size></Object><Object><Key>other</Key></Object></Delete>`)
	if body := rec.Body.String(); strings.Count(body, "<Error>") != 2 || strings.Count(body, "<Deleted>") != 1 || !strings.Contains(body, "PreconditionFailed") {
		t.Errorf("a batch delete: %s", body)
	}
	if got := s3Content(t, s, "/b/k"); got != "three" || s3Content(t, s, "/b/other") != "(404)" {
		t.Fatalf("conditional deletes left k as %q", got)
	}
	if rec := s3req(t, s, http.MethodDelete, "/b/k", "", "If-Match", "*"); rec.Code != 204 {
		t.Errorf("deleting what is there: %d %s", rec.Code, rec.Body)
	}
}

// Of many who may each create it, one does.
func TestOneOfManyCreatesTheObject(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	for round := 0; round < 30; round++ {
		var wg sync.WaitGroup
		codes := make([]int, 16)
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[i] = s3req(t, s, http.MethodPut, fmt.Sprintf("/b/%d", round), fmt.Sprint(i), "If-None-Match", "*").Code
			}()
		}
		wg.Wait()
		made := 0
		for _, c := range codes {
			if c == 200 {
				made++
			}
		}
		if made != 1 {
			t.Fatalf("round %d: %d of %d created it: %v", round, made, len(codes), codes)
		}
	}
}

// A deleted object is not there, whatever its history holds.
func TestAConditionSeesADeleteMarkerAsNothing(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "v")
	s3req(t, s, http.MethodPut, "/v?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	s3Put(t, s, "/v/k", "one")
	s3req(t, s, http.MethodDelete, "/v/k", "")
	wantS3(t, s3req(t, s, http.MethodDelete, "/v/k", "", "If-Match", "*"), "deleting twice", 412, "PreconditionFailed")
	s3Put(t, s, "/v/k", "two", "If-None-Match", "*")
}

// --- sizes, digests, parts -------------------------------------------------------

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestAnUploadOverTheLimitIsRefusedNotCut(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	s3Put(t, s, "/b/k", "keep me")
	for _, declared := range []int64{maxObject + 1, -1} {
		r := httptest.NewRequest(http.MethodPut, "/b/k", io.LimitReader(zeros{}, maxObject+1))
		r.ContentLength = declared
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=nimbus/20261106/us-east-1/s3/aws4_request, Signature=x")
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		wantS3(t, rec, fmt.Sprintf("declared as %d", declared), 400, "EntityTooLarge")
		if got := s3Content(t, s, "/b/k"); len(got) != 7 {
			t.Fatalf("an upload of %d bytes was stored as %d", int64(maxObject+1), len(got))
		}
	}
}

func TestAWrongDigestIsRefused(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	s3Put(t, s, "/b/k", "hello", "Content-MD5", "XUFAKrxLKna5cZ2REBfFkg==")
	id := startUpload(t, s, "b", "k")
	for _, path := range []string{"/b/k", "/b/k?partNumber=1&uploadId=" + id, "/b/k?tagging"} {
		wantS3(t, s3req(t, s, http.MethodPut, path, "jello", "Content-MD5", "XUFAKrxLKna5cZ2REBfFkg=="), path, 400, "BadDigest")
		wantS3(t, s3req(t, s, http.MethodPut, path, "hello", "Content-MD5", "nonsense"), path, 400, "InvalidDigest")
	}
	if got := s3Content(t, s, "/b/k"); got != "hello" {
		t.Errorf("a refused upload left %q", got)
	}
}

func uploadOnePart(t *testing.T, s *Server, bucket, key, id string, n int, body string) string {
	t.Helper()
	rec := s3Put(t, s, fmt.Sprintf("/%s/%s?partNumber=%d&uploadId=%s", bucket, key, n, id), body)
	return fmt.Sprintf("<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", n, rec.Header().Get("ETag"))
}

func TestAnUploadIsThePartsTheClientLists(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	s3Put(t, s, "/b/k", "keep me")
	id := startUpload(t, s, "b", "k", "Cache-Control", "no-store", "x-amz-tagging", "a=1")
	one, two, three := uploadOnePart(t, s, "b", "k", id, 1, "aa"), uploadOnePart(t, s, "b", "k", id, 2, "bb"), uploadOnePart(t, s, "b", "k", id, 3, "cc")
	for _, c := range []struct{ what, parts, code string }{
		{"a part never uploaded", one + strings.Replace(two, ">2<", ">9<", 1), "InvalidPart"},
		{"another part's ETag", strings.Replace(one, ">1<", ">2<", 1), "InvalidPart"},
		{"no ETag", "<Part><PartNumber>1</PartNumber></Part>", "InvalidPart"},
		{"out of order", two + one, "InvalidPartOrder"},
		{"the same twice", one + one, "InvalidPartOrder"},
		{"none", "", "InvalidRequest"},
	} {
		wantS3(t, s3req(t, s, http.MethodPost, "/b/k?uploadId="+id, "<CompleteMultipartUpload>"+c.parts+"</CompleteMultipartUpload>"), c.what, 400, c.code)
		if got := s3Content(t, s, "/b/k"); got != "keep me" {
			t.Fatalf("%s left %q", c.what, got)
		}
	}
	wantS3(t, s3req(t, s, http.MethodPost, "/b/k?uploadId="+id, "<CompleteMultipartUpload>"+one+three+"</CompleteMultipartUpload>"), "two of three", 200, "-2")
	got := s3req(t, s, http.MethodGet, "/b/k", "")
	if got.Body.String() != "aacc" || got.Header().Get("Cache-Control") != "no-store" || got.Header().Get("x-amz-tagging-count") != "1" {
		t.Errorf("the object is %q %v", got.Body, got.Header())
	}
}

// --- what an upload says about the object ----------------------------------------

func TestWhatAnUploadSaysIsKept(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	sent := map[string]string{
		"Cache-Control": "max-age=60", "Content-Disposition": `attachment; filename="a b"`, "Content-Encoding": "gzip",
		"Content-Language": "en", "Expires": "Wed, 21 Oct 2026 07:28:00 GMT", "x-amz-storage-class": "STANDARD_IA",
		"x-amz-website-redirect-location": "/other", "x-amz-server-side-encryption": "AES256",
	}
	headers := []string{"x-amz-tagging", "a=1&b=two%20words"}
	for k, v := range sent {
		headers = append(headers, k, v)
	}
	s3Put(t, s, "/b/k", "x", headers...)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		h := s3req(t, s, method, "/b/k", "").Header()
		for name, want := range sent {
			if h.Get(name) != want {
				t.Errorf("%s: %s is %q, want %q", method, name, h.Get(name), want)
			}
		}
		if h.Get("x-amz-tagging-count") != "2" {
			t.Errorf("%s: the tag count is %q", method, h.Get("x-amz-tagging-count"))
		}
	}
	for _, list := range []string{"/b?list-type=2", "/b?versions"} {
		wantS3(t, s3req(t, s, http.MethodGet, list, ""), list, 200, "<StorageClass>STANDARD_IA</StorageClass>")
	}
	// How the body travelled is not about the object.
	s3Put(t, s, "/b/framed", "1\r\nx\r\n0\r\n\r\n", "Content-Encoding", "aws-chunked,gzip", "x-amz-storage-class", "STANDARD")
	h := s3req(t, s, http.MethodGet, "/b/framed", "").Header()
	if h.Get("Content-Encoding") != "gzip" || h.Get("x-amz-storage-class") != "" {
		t.Errorf("a framed upload: %v", h)
	}
	for _, bad := range []string{"a=1&a=2", "=v", "a=1&b&c&d&e&f&g&h&i&j&k", "%zz"} {
		if rec := s3req(t, s, http.MethodPut, "/b/bad", "x", "x-amz-tagging", bad); rec.Code != 400 {
			t.Errorf("tags %q: %d", bad, rec.Code)
		}
	}
}

// --- a rule deletes only what it says ---------------------------------------------

func TestALifecycleRuleWithMoreThanAPrefixIsRefused(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "b")
	rule := func(and string) string {
		return `<LifecycleConfiguration><Rule><ID>r</ID><Status>Enabled</Status><Filter><And><Prefix>logs/</Prefix>` +
			and + `</And></Filter><Expiration><Days>1</Days></Expiration></Rule></LifecycleConfiguration>`
	}
	for _, and := range []string{
		"<Tag><Key>tmp</Key><Value>1</Value></Tag>",
		"<ObjectSizeGreaterThan>5</ObjectSizeGreaterThan>", "<ObjectSizeLessThan>5</ObjectSizeLessThan>",
	} {
		wantS3(t, s3req(t, s, http.MethodPut, "/b?lifecycle", rule(and)), and, 400, "InvalidArgument")
	}
	if rec := s3req(t, s, http.MethodPut, "/b?lifecycle", rule("")); rec.Code != 200 {
		t.Errorf("a prefix alone: %d %s", rec.Code, rec.Body)
	}
}

// --- on disk -------------------------------------------------------------------------

// A key is flat and a directory is not: "a" and "a/b" are two objects.
func TestKeysADiskCannotHoldTogetherAreAllKept(t *testing.T) {
	long := strings.Repeat("L", 400)
	sets := [][]string{
		{"a", "a/b", "a/b/c", "a/x"}, {".", "./z"}, {long, long + "/" + long, "d/" + long},
		{"a.v0%", "a", "a/b"}, {"app.v1", "app", "app.v1.v0"}, {strings.Repeat("k/", 300) + "k"},
	}
	for _, keys := range sets {
		for _, backwards := range []bool{false, true} {
			dir := t.TempDir()
			s := newObjectStore(dir)
			order := append([]string(nil), keys...)
			if backwards {
				for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
					order[i], order[j] = order[j], order[i]
				}
			}
			for _, versioned := range []bool{false, true} {
				for _, k := range order {
					s.put("Bucket", k, []byte("content of "+k), objectInfo{Metadata: map[string]string{"k": "v"}}, versioned)
				}
			}
			wantSameAfterLoad(t, dir, s)
		}
	}
}

// What was in the way can go, and come back, and nothing stale returns.
func TestAKeyThatWasInTheWayLeavesNoOldCopy(t *testing.T) {
	dir := t.TempDir()
	s := newObjectStore(dir)
	put := func(key, body string) { s.put("b", key, []byte(body), objectInfo{}, false) }
	put("a", "file")
	put("a/b", "blocked")
	s.deleteVersion("b", "a", nullVersionID)
	wantSameAfterLoad(t, dir, s)
	put("a/b", "free")
	wantSameAfterLoad(t, dir, s)
	put("a", "now blocked")
	put("a", "and again")
	wantSameAfterLoad(t, dir, s)
	s.deleteVersion("b", "a/b", nullVersionID)
	put("a", "free too")
	wantSameAfterLoad(t, dir, s)
	s.deleteVersion("b", "a", nullVersionID)
	wantSameAfterLoad(t, dir, s)
	s.deleteBucket("b")
	if left, _ := os.ReadDir(dir + "/s3"); len(left) != 0 {
		t.Errorf("a deleted bucket left %v", left)
	}
}

func wantSameAfterLoad(t *testing.T, dir string, before *objectStore) {
	t.Helper()
	after := newObjectStore(dir)
	after.load()
	for bucket := range before.mem {
		want, got := before.versions(bucket, ""), after.versions(bucket, "")
		if len(want) != len(got) {
			t.Fatalf("%d versions were stored and %d came back", len(want), len(got))
		}
		for i := range want {
			a, _, _ := before.getVersion(bucket, want[i].Key, want[i].VersionID)
			b, _, _ := after.getVersion(bucket, want[i].Key, want[i].VersionID)
			if want[i].Key != got[i].Key || want[i].VersionID != got[i].VersionID || !bytes.Equal(a, b) {
				t.Fatalf("%.40q came back as %.40q: %.40q, was %.40q", want[i].Key, got[i].Key, b, a)
			}
		}
	}
}

// What is set on an object after it was written is written too, and the
// restart comes straight after, so that no later write saves it.
func TestTagsAndHeadersSurviveARestart(t *testing.T) {
	for _, blocker := range []string{"", "k"} { // the second is stored under its digest
		s := newTestServer(t)
		dir := t.TempDir()
		s.objects = newObjectStore(dir)
		makeBucket(t, s, "v")
		s3req(t, s, http.MethodPut, "/v?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
		if blocker != "" {
			s3Put(t, s, "/v/"+blocker, "in the way")
		}
		first := s3Put(t, s, "/v/k/o", "one", "Cache-Control", "no-store").Header().Get("x-amz-version-id")
		s3Put(t, s, "/v/k/o", "two")
		s3Put(t, s, "/v/k/o?tagging&versionId="+first, "<Tagging><TagSet><Tag><Key>of</Key><Value>one</Value></Tag></TagSet></Tagging>")

		s.objects = newObjectStore(dir)
		s.objects.load()
		old := s3req(t, s, http.MethodGet, "/v/k/o?versionId="+first, "")
		if old.Body.String() != "one" || old.Header().Get("Cache-Control") != "no-store" || old.Header().Get("x-amz-tagging-count") != "1" {
			t.Errorf("version one came back as %q %v", old.Body, old.Header())
		}
		if got := s3Content(t, s, "/v/k/o"); got != "two" {
			t.Errorf("the current version came back as %q", got)
		}
	}
}

// --- who may ---------------------------------------------------------------------------

func TestACopyNeedsToReadItsSource(t *testing.T) {
	s := newEnforcingServer(t, "")
	for _, p := range []string{"/pub", "/secret", "/mine"} {
		asKey(t, s, "nimbus", "s3", http.MethodPut, p, "")
	}
	asKey(t, s, "nimbus", "s3", http.MethodPut, "/pub/k", "open")
	asKey(t, s, "nimbus", "s3", http.MethodPut, "/secret/k", "closed")
	makeRole(t, s, "copier", `{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Action":"s3:PutObject","Resource":"arn:aws:s3:::mine/*"},
		{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::pub/*"}]}`)
	as := func(method, path string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(""))
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=copier/20261110/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=x")
		for i := 0; i+1 < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		return rec
	}
	const src = "x-amz-copy-source"
	wantS3(t, as("PUT", "/mine/a", src, "pub/k"), "a source it may read", 200, "CopyObjectResult")
	id := startUpload(t, s, "mine", "big")
	for what, c := range map[string][]string{
		"a source it may not":          {"/mine/a", "s3:GetObject", src, "secret/k"},
		"one it may not, and is not":   {"/mine/a", "s3:GetObject", src, "secret/none"},
		"by version":                   {"/mine/a", "s3:GetObjectVersion", src, "pub/k?versionId=null"},
		"as a part":                    {"/mine/big?partNumber=1&uploadId=" + id, "s3:GetObject", src, "secret/k"},
		"a destination it may not":     {"/pub/a", "s3:PutObject", src, "pub/k"},
		"with tags":                    {"/mine/a", "s3:PutObjectTagging", src, "pub/k", "x-amz-tagging", "a=1"},
		"with an ACL":                  {"/mine/a", "s3:PutObjectAcl", src, "pub/k", "x-amz-acl", "private"},
		"an upload with tags":          {"/mine/b", "s3:PutObjectTagging", "x-amz-tagging", "a=1"},
		"an upload if the ETag is":     {"/mine/b", "s3:GetObject", "If-Match", "0"},
		"the tags of what it may put":  {"/mine/a?tagging", "s3:PutObjectTagging"},
		"the ACL of what it may put":   {"/mine/a?acl", "s3:PutObjectAcl", "x-amz-acl", "public-read"},
		"the tags of an older version": {"/mine/a?tagging&versionId=null", "s3:PutObjectVersionTagging"},
	} {
		wantS3(t, as("PUT", c[0], c[2:]...), what, 403, "perform "+c[1]+":")
	}
	if got := asKey(t, s, "nimbus", "s3", http.MethodGet, "/mine/a", "").Body.String(); got != "open" {
		t.Errorf("a refused copy left %q", got)
	}
}
