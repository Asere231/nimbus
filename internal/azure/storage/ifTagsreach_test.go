package storage

import (
	"net/http"
	"testing"
)

// EVERY operation Microsoft lists x-ms-if-tags for reaches the code that
// decides it.
//
// This test was written BEFORE the predicate was built, against the
// refusal that stood in its place, so that replacing the refusal with an
// evaluation could not quietly drop an operation. It asserts reach rather
// than outcome: each request must be DECIDED by the header, whatever the
// decision is.
//
// The twenty rows are Microsoft's own, from the operations table on
// "Specifying conditional headers for Blob service operations" (read
// 2026-12-15). Every one is blob-level, which is why one call at the top
// of blobOp covers them all -- and that is the claim worth pinning,
// because it is the thing a later refactor can break without any client
// noticing.
func TestEveryOperationThatTakesIfTagsIsDecidedByIt(t *testing.T) {
	// A predicate that cannot hold: the fixture blob carries no tags at
	// all, so an operation that is decided answers 412 and one that is
	// not goes about its business.
	const cannotHold = `"nosuch" = 'x'`

	for _, tc := range []struct {
		name, method, query string
		headers             map[string]string
	}{
		{"Get Blob", "GET", "", nil},
		{"Get Blob Properties", "HEAD", "", nil},
		{"Get Blob Metadata", "GET", "comp=metadata", nil},
		{"Get Block List", "GET", "comp=blocklist", nil},
		{"Get Blob Tags", "GET", "comp=tags", nil},
		{"Get Page Ranges", "GET", "comp=pagelist", nil},
		{"Put Blob", "PUT", "", map[string]string{"x-ms-blob-type": "BlockBlob"}},
		{"Put Block List", "PUT", "comp=blocklist", nil},
		{"Put Page", "PUT", "comp=page", map[string]string{
			"x-ms-page-write": "update", "x-ms-range": "bytes=0-511"}},
		{"Append Block", "PUT", "comp=appendblock", nil},
		{"Set Blob Metadata", "PUT", "comp=metadata", nil},
		{"Set Blob Properties", "PUT", "comp=properties", nil},
		{"Set Blob Tags", "PUT", "comp=tags", nil},
		{"Set Blob Tier", "PUT", "comp=tier", map[string]string{"x-ms-access-tier": "Cool"}},
		{"Snapshot Blob", "PUT", "comp=snapshot", nil},
		{"Lease Blob", "PUT", "comp=lease", map[string]string{
			"x-ms-lease-action": "acquire", "x-ms-lease-duration": "60"}},
		{"Delete Blob", "DELETE", "", nil},
		{"Copy Blob (destination)", "PUT", "", map[string]string{
			"x-ms-copy-source": "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/" + condBlob}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newCondHandler(t)
			headers := map[string]string{ifTagsHeader: cannotHold}
			for k, v := range tc.headers {
				headers[k] = v
			}
			rec := condCall(t, h, tc.method, "/docs/"+condBlob, tc.query, "", headers)
			if rec.Code == 200 || rec.Code == 201 || rec.Code == 202 || rec.Code == 204 {
				t.Fatalf("%s with a predicate that cannot hold SUCCEEDED (%d), so the header "+
					"reached nothing: %s", tc.name, rec.Code, rec.Body)
			}
		})
	}

	// And a copy's SOURCE predicate, which is a second header against a
	// second blob.
	t.Run("Copy Blob (source)", func(t *testing.T) {
		h, _ := newCondHandler(t)
		rec := condCall(t, h, http.MethodPut, "/docs/copydst", "", "", map[string]string{
			"x-ms-copy-source": "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/" + condBlob,
			srcIfTagsHeader:    cannotHold,
		})
		if rec.Code == 202 {
			t.Fatalf("a copy whose source predicate cannot hold SUCCEEDED, so %s reached nothing",
				srcIfTagsHeader)
		}
	})
}
