package storage

import (
	"net/http"
	"strings"
	"testing"
)

// The Python blob SDK's from_blob_url sends the container twice for a
// hostname with "localhost" in it: `_from_blob_url` (azure-storage-blob
// 12.31.1, _blob_client_helpers.py) takes such a host for Azurite, whose URLs
// begin with an account, so https://{acct}.blob.storage.nimbus.localhost:4701/
// docs/a.txt goes out as /docs/docs/a.txt. Measured 2026-12-23.
//
// Nimbus answers what was asked, because /docs/docs/a.txt is also the address
// of a real blob called "docs/a.txt". A SAS for one blob was not signed for
// that one, so it is refused; a SAS for the container covers it, and a write
// there makes that blob. Reading the path as /docs/a.txt instead would hand a
// client the wrong blob.
func TestADoubledContainerIsAnotherBlob(t *testing.T) {
	h, a := sasFixtureStore(t)
	docs := a.Container("docs")

	blob := sasQuery(t, a, &sasToken{perms: "r", expiry: sasFar, resource: "b"}, sasService, "docs", "hello.txt")
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", blob, ""); rec.Code != 200 {
		t.Fatalf("the URL as minted answered %d: %s", rec.Code, rec.Body)
	}
	rec := sasDo(h, http.MethodGet, "/docs/docs/hello.txt", blob, "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "/blob/stnimbus/docs/docs/hello.txt") {
		t.Errorf("the doubled path answered %d, want 403 naming the path signed: %s", rec.Code, rec.Body)
	}

	whole := sasQuery(t, a, &sasToken{perms: "racwl", expiry: sasFar, resource: "c"}, sasService, "docs", "")
	if rec := sasDo(h, http.MethodGet, "/docs/docs/hello.txt", whole, ""); rec.Code != http.StatusNotFound {
		t.Errorf("reading the doubled path with a container SAS answered %d, want 404", rec.Code)
	}
	if rec := sasDo(h, http.MethodPut, "/docs/docs/hello.txt", whole, "NEW"); rec.Code != http.StatusCreated {
		t.Fatalf("writing it answered %d: %s", rec.Code, rec.Body)
	}
	if got := string(docs.Blob("hello.txt").Content); got != "HELLO" {
		t.Errorf("hello.txt holds %q, so the write went to the wrong blob", got)
	}
	if b := docs.Blob("docs/hello.txt"); b == nil || string(b.Content) != "NEW" {
		t.Errorf("docs/hello.txt was not written: %+v", b)
	}
}
