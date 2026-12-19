package storage

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Soft delete and versioning are not built, so everything that asks for them
// is refused BY NAME. Measured 2026-12-19 with azure-storage-blob 12.31.1
// before this: DELETE ?versionid=... deleted the LIVE blob and answered 202,
// and GET ?versionid=... answered the current bytes as though they were the
// old ones.
func TestAVersionIDIsRefusedAndTheLiveBlobIsUntouched(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "live", nil)
	const v = "versionid=2026-12-19T10%3A00%3A00.0000000Z"
	for _, c := range []struct{ method, q string }{
		{"DELETE", v}, {"GET", v}, {"HEAD", v}, {"PUT", v}, {"PUT", "comp=tier&" + v},
		{"GET", "comp=tags&" + v}, {"DELETE", "versionid="},
	} {
		hdr := map[string]string{}
		if c.method == "PUT" {
			hdr = map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-access-tier": "Cool"}
		}
		rec := blobCall(t, h, a, c.method, "/disks/a.txt?"+c.q, "", hdr)
		if rec.Code != 400 || rec.Header().Get("x-ms-error-code") != "UnsupportedQueryParameter" {
			t.Errorf("%s ?%s = %d %s, want 400 UnsupportedQueryParameter", c.method, c.q, rec.Code, rec.Header().Get("x-ms-error-code"))
		}
		if c.method == "GET" && !strings.Contains(rec.Body.String(), "versionid") {
			t.Errorf("the refusal does not name versionid: %s", rec.Body)
		}
	}
	if b := a.Container("disks").Blob("a.txt"); b == nil || string(b.Content) != "live" || b.AccessTier != "" {
		t.Fatalf("the live blob changed: %+v", b)
	}
	// A copy whose SOURCE is a version would otherwise copy the live blob.
	rec := blobCall(t, h, a, "PUT", "/disks/b.txt", "", map[string]string{
		"x-ms-copy-source": "https://" + a.Name + ".blob.storage.nimbus.localhost:4701/disks/a.txt?" + v})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "versionid") {
		t.Errorf("a copy from a version = %d %s, want 400 naming versionid", rec.Code, rec.Body)
	}
	if a.Container("disks").Blob("b.txt") != nil {
		t.Error("the refused copy wrote its destination")
	}
}

func TestUndeleteIsRefusedByName(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "live", nil)
	for path, says := range map[string]string{
		"/disks/a.txt?comp=undelete":             "soft delete",
		"/gone?restype=container&comp=undelete":  "soft delete",
		"/disks?restype=container&comp=undelete": "soft delete",
	} {
		rec := blobCall(t, h, a, "PUT", path, "", nil)
		if rec.Code != 400 || errorCode(rec.Body.String()) != "UnsupportedQueryParameter" || !strings.Contains(rec.Body.String(), says) {
			t.Errorf("PUT %s = %d %s, want 400 UnsupportedQueryParameter naming %q", path, rec.Code, rec.Body, says)
		}
	}
}

// Microsoft's Delete Blob page (read 2026-12-19): deletetype=permanent is 409
// when the feature is not enabled for the account, when neither versionid nor
// snapshot is given, or when the snapshot is not soft-deleted. All three hold
// here, always. Ignoring it deleted the live blob.
func TestAPermanentDeleteIsAConflictAndDeletesNothing(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "live", nil)
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	for _, path := range []string{"/disks/a.txt?deletetype=permanent", snapURL("/disks/a.txt", ts) + "&deletetype=permanent"} {
		if rec := blobCall(t, h, a, "DELETE", path, "", nil); rec.Code != 409 {
			t.Errorf("DELETE %s = %d %s, want 409", path, rec.Code, rec.Body)
		}
	}
	if c := a.Container("disks"); c.Blob("a.txt") == nil || len(c.Snapshots("a.txt")) != 1 {
		t.Error("a refused permanent delete removed something")
	}
}

// The data plane's own switch for soft delete, which the SDK's
// set_service_properties(delete_retention_policy=...) sends.
func TestTurningSoftDeleteOnThroughTheDataPlaneIsRefused(t *testing.T) {
	h, a := blobTestHandler(t)
	put := func(svc Service, doc string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.serviceProperties(rec, httptest.NewRequest(http.MethodPut, "/?restype=service&comp=properties", strings.NewReader(doc)), a, svc, "properties")
		return rec
	}
	const on = `<StorageServiceProperties><DeleteRetentionPolicy><Enabled> true </Enabled><Days>7</Days></DeleteRetentionPolicy></StorageServiceProperties>`
	const off = `<?xml version="1.0" encoding="utf-8"?><StorageServiceProperties><Logging><RetentionPolicy><Enabled>true</Enabled><Days>7</Days></RetentionPolicy></Logging><DeleteRetentionPolicy><Enabled>false</Enabled></DeleteRetentionPolicy></StorageServiceProperties>`
	if rec := put(ServiceBlob, off); rec.Code != 202 {
		t.Fatalf("soft delete off = %d %s, want 202", rec.Code, rec.Body)
	}
	rec := put(ServiceBlob, on)
	if rec.Code != 400 || errorCode(rec.Body.String()) != "UnsupportedXmlNode" || !strings.Contains(rec.Body.String(), "DeleteRetentionPolicy") {
		t.Errorf("soft delete on = %d %s, want 400 UnsupportedXmlNode naming DeleteRetentionPolicy", rec.Code, rec.Body)
	}
	if got := string(a.ServiceProps[ServiceBlob]); got != off {
		t.Errorf("the refused document was stored: %s", got)
	}
	if rec := put(ServiceBlob, "<StorageServiceProperties><Del"); rec.Code != 400 {
		t.Errorf("a document that does not parse = %d, want 400", rec.Code)
	}
}
