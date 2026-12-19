package storage

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Copy Blob, narrowly: a source in the SAME account, finished at once.
//
// Before this existed, a PUT carrying x-ms-copy-source was handled as Put
// Blob with an empty body: 201, and the destination replaced by ZERO bytes.
// Measured with `az storage blob copy start` naming a source that did not
// exist -- exit 0, the destination's length 2 -> 0, nothing erred.

const copyHost = "https://stnimbus.blob.storage.nimbus.localhost:4701"

// copyCall sends Copy Blob with a bearer token, which Authenticate accepts
// without checking -- so the source is authorized by the destination
// request's own credential, as Azure authorizes a same-account source
// under Shared Key or OAuth.
func copyCall(t *testing.T, h *Handler, a *Account, dest, source string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	hdr := map[string]string{"x-ms-copy-source": source, "Authorization": "Bearer t"}
	for k, v := range headers {
		hdr[k] = v
	}
	return blobCall(t, h, a, "PUT", dest, "", hdr)
}

func TestCopyBlobCopiesBytesPropertiesAndMetadata(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/src.txt", "source bytes", map[string]string{
		"x-ms-blob-content-type": "text/plain", "x-ms-meta-owner": "bryan"})
	rec := copyCall(t, h, a, "/disks/dst.txt", copyHost+"/disks/src.txt", nil)
	if rec.Code != 202 {
		t.Fatalf("Copy Blob = %d %s, want 202", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("x-ms-copy-status"); got != "success" {
		t.Errorf("x-ms-copy-status = %q, want success (the copy finishes at once)", got)
	}
	if rec.Header().Get("x-ms-copy-id") == "" {
		t.Error("no x-ms-copy-id")
	}
	if rec.Header().Get("ETag") == "" || rec.Header().Get("Last-Modified") == "" {
		t.Error("no ETag/Last-Modified on the copy response")
	}
	got := blobCall(t, h, a, "GET", "/disks/dst.txt", "", nil)
	if got.Body.String() != "source bytes" || got.Header().Get("Content-Type") != "text/plain" {
		t.Errorf("destination = %q %q", got.Body, got.Header().Get("Content-Type"))
	}
	if m := got.Header()["x-ms-meta-owner"]; len(m) != 1 || m[0] != "bryan" {
		t.Errorf("destination metadata = %v, want the source's", m)
	}
	if got.Header().Get("x-ms-copy-status") != "success" || got.Header().Get("x-ms-copy-id") != rec.Header().Get("x-ms-copy-id") {
		t.Errorf("Get Blob copy properties = %q %q", got.Header().Get("x-ms-copy-status"), got.Header().Get("x-ms-copy-id"))
	}
	// The copy is independent of its source afterwards.
	putText(t, h, a, "/disks/src.txt", "changed", nil)
	if blobCall(t, h, a, "GET", "/disks/dst.txt", "", nil).Body.String() != "source bytes" {
		t.Error("changing the source changed the copy")
	}
}

// Metadata on the request REPLACES the source's, as for a snapshot.
func TestCopyBlobRequestMetadataReplacesTheSources(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/src.txt", "x", map[string]string{"x-ms-meta-owner": "bryan"})
	if rec := copyCall(t, h, a, "/disks/dst.txt", copyHost+"/disks/src.txt",
		map[string]string{"x-ms-meta-label": "copy"}); rec.Code != 202 {
		t.Fatal(rec.Code)
	}
	got := blobCall(t, h, a, "HEAD", "/disks/dst.txt", "", nil)
	if _, has := got.Header()["x-ms-meta-owner"]; has {
		t.Error("source metadata merged into a copy that was given its own")
	}
}

// THE RESTORE: copying a snapshot over its base brings back the snapshot's
// bytes, not the current blob's -- and the snapshot itself survives.
func TestCopyFromASnapshotRestoresTheSnapshotsBytes(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "good version", map[string]string{"x-ms-meta-v": "1"})
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	putText(t, h, a, "/disks/a.txt", "BROKEN", map[string]string{"x-ms-meta-v": "2"})

	rec := copyCall(t, h, a, "/disks/a.txt", copyHost+"/disks/a.txt?snapshot="+url.QueryEscape(ts), nil)
	if rec.Code != 202 {
		t.Fatalf("restore = %d %s", rec.Code, rec.Body)
	}
	got := blobCall(t, h, a, "GET", "/disks/a.txt", "", nil)
	if got.Body.String() != "good version" {
		t.Errorf("base after restore = %q, want the snapshot's \"good version\"", got.Body)
	}
	if m := got.Header()["x-ms-meta-v"]; len(m) != 1 || m[0] != "1" {
		t.Errorf("metadata after restore = %v, want the snapshot's [1]", m)
	}
	if blobCall(t, h, a, "GET", snapURL("/disks/a.txt", ts), "", nil).Body.String() != "good version" {
		t.Error("the snapshot did not survive being restored from")
	}
	// "any snapshots associated with the destination blob stay intact"
	if n := len(listNames(t, h, a, "&include=snapshots")); n != 2 {
		t.Errorf("after restore the listing has %d entries, want the snapshot and the base", n)
	}
	// The restored base is writable again.
	putText(t, h, a, "/disks/a.txt", "writable", nil)
}

// A missing source must fail with 404 CannotVerifyCopySource and leave the
// destination EXACTLY as it was. This is the zero-byte bug's own test.
func TestCopyFromAMissingSourceIs404AndLeavesTheDestination(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/dst.txt", "keep", map[string]string{"x-ms-meta-k": "v"})
	before := blobCall(t, h, a, "HEAD", "/disks/dst.txt", "", nil).Header().Get("ETag")
	sources := []string{
		copyHost + "/disks/nope.txt",
		copyHost + "/nocontainer/x.txt",
		copyHost + "/disks/dst.txt?snapshot=" + url.QueryEscape("2026-12-03T00:00:00.0000000Z"),
	}
	for _, src := range sources {
		rec := copyCall(t, h, a, "/disks/dst.txt", src, nil)
		if rec.Code != 404 || errorCode(rec.Body.String()) != "CannotVerifyCopySource" {
			t.Errorf("copy from %s = %d %s, want 404 CannotVerifyCopySource", src, rec.Code, rec.Body)
		}
	}
	got := blobCall(t, h, a, "GET", "/disks/dst.txt", "", nil)
	if got.Body.String() != "keep" || got.Header().Get("ETag") != before {
		t.Errorf("destination after failed copies = %q etag %s (was %s)", got.Body, got.Header().Get("ETag"), before)
	}
	// A failed copy to a destination that did not exist creates nothing.
	copyCall(t, h, a, "/disks/new.txt", copyHost+"/disks/nope.txt", nil)
	if blobCall(t, h, a, "GET", "/disks/new.txt", "", nil).Code != 404 {
		t.Error("a failed copy created its destination")
	}
}

// Any other source is refused WITH A REASON rather than truncating the
// destination: a host outside Nimbus, a non-blob host, an unreadable URL, and
// what belongs to another of the operations that carry x-ms-copy-source.
func TestEveryOtherCopySourceIsRefusedWithAReason(t *testing.T) {
	h, a := blobTestHandler(t)
	h.Suffix = "storage.nimbus.localhost:4701"
	putText(t, h, a, "/disks/src.txt", "s", nil)
	putText(t, h, a, "/disks/dst.txt", "keep", nil)
	cases := []struct {
		name, source string
		headers      map[string]string
		code         string
	}{
		{"outside Nimbus", "https://stnimbus.blob.core.windows.net/disks/src.txt", nil, "CannotVerifyCopySource"},
		{"a file", "https://stnimbus.file.storage.nimbus.localhost:4701/share/src.txt", nil, "InvalidHeaderValue"},
		{"not a blob host", "https://stnimbus.queue.storage.nimbus.localhost:4701/disks/src.txt", nil, "InvalidHeaderValue"},
		{"not a url", "::not a url::", nil, "InvalidHeaderValue"},
		{"no blob in path", copyHost + "/disks", nil, "InvalidHeaderValue"},
		{"put page blob from url", copyHost + "/disks/src.txt", map[string]string{"x-ms-blob-type": "PageBlob"}, "InvalidHeaderValue"},
		{"tag option on Copy Blob", copyHost + "/disks/src.txt", map[string]string{tagOptionHeader: "COPY"}, "UnsupportedHeader"},
		{"source token on Copy Blob", copyHost + "/disks/src.txt", map[string]string{copySourceAuthHeader: "Bearer t"}, "UnsupportedHeader"},
		{"source MD5 on Copy Blob", copyHost + "/disks/src.txt", map[string]string{sourceMD5Header: "x"}, "UnsupportedHeader"},
	}
	for _, c := range cases {
		rec := copyCall(t, h, a, "/disks/dst.txt", c.source, c.headers)
		if rec.Code != 400 || errorCode(rec.Body.String()) != c.code {
			t.Errorf("%s: %d %s, want 400 %s", c.name, rec.Code, rec.Body, c.code)
		}
		if !strings.Contains(rec.Body.String(), "copy") && !strings.Contains(rec.Body.String(), "Copy") {
			t.Errorf("%s: the refusal does not say it is about the copy: %s", c.name, rec.Body)
		}
	}
	if got := blobCall(t, h, a, "GET", "/disks/dst.txt", "", nil); got.Body.String() != "keep" {
		t.Errorf("a refused copy touched the destination: %q", got.Body)
	}
}

// A leased destination needs its lease id, as any write does.
func TestCopyOntoALeasedBlobNeedsTheLease(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/src.txt", "s", nil)
	putText(t, h, a, "/disks/dst.txt", "keep", nil)
	lease := blobCall(t, h, a, "PUT", "/disks/dst.txt?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1"})
	if rec := copyCall(t, h, a, "/disks/dst.txt", copyHost+"/disks/src.txt", nil); rec.Code != 412 {
		t.Errorf("copy onto a leased blob without the id = %d, want 412", rec.Code)
	}
	if rec := copyCall(t, h, a, "/disks/dst.txt", copyHost+"/disks/src.txt",
		map[string]string{"x-ms-lease-id": lease.Header().Get("x-ms-lease-id")}); rec.Code != 202 {
		t.Errorf("copy with the lease id = %d, want 202", rec.Code)
	}
}

// Copy properties survive a restart, or a client reading them after one
// would be told no copy ever happened.
func TestCopyPropertiesSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	s1 := NewStore()
	if err := s1.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := s1.CreateAccount("stnimbus")
	a.CreateContainer("disks", nil, "")
	h := NewHandler(s1)
	putText(t, h, a, "/disks/src.txt", "s", nil)
	rec := copyCall(t, h, a, "/disks/dst.txt", copyHost+"/disks/src.txt", nil)
	s2 := NewStore()
	_ = s2.Persist(dir)
	got := blobCall(t, NewHandler(s2), s2.Account("stnimbus"), "HEAD", "/disks/dst.txt", "", nil)
	if got.Header().Get("x-ms-copy-id") != rec.Header().Get("x-ms-copy-id") || got.Header().Get("x-ms-copy-status") != "success" {
		t.Errorf("after restart copy id %q status %q", got.Header().Get("x-ms-copy-id"), got.Header().Get("x-ms-copy-status"))
	}
}

// --- source authorization through Serve ----------------------------------

func copyThroughServe(h *Handler, dest, destQuery, source string) *httptest.ResponseRecorder {
	target := dest
	if destQuery != "" {
		target += "?" + destQuery
	}
	req := httptest.NewRequest(http.MethodPut, target, nil)
	req.Header.Set("x-ms-copy-source", source)
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	return rec
}

// A SAS on the destination authorizes the DESTINATION only. The source must
// authorize itself -- its own SAS, or a public container -- or a token for
// one container could read every other container by copying out of it.
func TestASASCopyMustBeAbleToReadTheSource(t *testing.T) {
	h, a := sasFixtureStore(t)
	a.Container("other").PutBlob(&Blob{Name: "secret.txt", Content: []byte("SECRET")})
	dest := sasQuery(t, a, &sasToken{perms: "rwc", expiry: sasFar, resource: "c"}, sasService, "docs", "")

	rec := copyThroughServe(h, "/docs/stolen.txt", dest, copyHost+"/other/secret.txt")
	if rec.Code != 403 || errorCode(rec.Body.String()) != "CannotVerifyCopySource" {
		t.Errorf("copy from a container the SAS cannot read = %d %s, want 403 CannotVerifyCopySource", rec.Code, rec.Body)
	}
	if a.Container("docs").Blob("stolen.txt") != nil {
		t.Error("the refused copy created its destination")
	}

	// With a SAS for the source on the source URL, it works.
	src := sasQuery(t, a, &sasToken{perms: "r", expiry: sasFar, resource: "c"}, sasService, "other", "")
	rec = copyThroughServe(h, "/docs/allowed.txt", dest, copyHost+"/other/secret.txt?"+src)
	if rec.Code != 202 {
		t.Fatalf("copy with a source SAS = %d %s, want 202", rec.Code, rec.Body)
	}
	if b := a.Container("docs").Blob("allowed.txt"); b == nil || string(b.Content) != "SECRET" {
		t.Error("the authorized copy did not land")
	}

	// A public source container needs no token of its own.
	a.Container("other").SetAccess("blob", nil)
	if rec := copyThroughServe(h, "/docs/public.txt", dest, copyHost+"/other/secret.txt"); rec.Code != 202 {
		t.Errorf("copy from a public container = %d %s, want 202", rec.Code, rec.Body)
	}
}

func TestCopyIsAClassifiedSASWrite(t *testing.T) {
	req := httptest.NewRequest("PUT", "/disks/a.txt", nil)
	req.Header.Set("x-ms-copy-source", copyHost+"/disks/b.txt")
	op, ok := blobSASOperation(req, "disks", "a.txt")
	if !ok || op.perms != "wc" {
		t.Errorf("copy classified as %+v ok=%v, want perms wc", op, ok)
	}
}

// A normal upload is untouched by any of this: the guard is that Put Blob
// without x-ms-copy-source still stores the body.
func TestAnOrdinaryUploadStillStoresItsBytes(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/plain.txt", "plain bytes", nil)
	if got := blobCall(t, h, a, "GET", "/disks/plain.txt", "", nil); got.Body.String() != "plain bytes" {
		t.Errorf("ordinary upload = %q", got.Body)
	}
}
