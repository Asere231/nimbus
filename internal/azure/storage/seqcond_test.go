package storage

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// A page blob's sequence number is stored, reported, and DECIDES.
//
// Measured on 2026-12-15 with azure-storage-blob 12.31.1 against a fresh
// page blob:
//
//	get_blob_properties().page_blob_sequence_number -> None
//	set_sequence_number("update", 5)                -> OK, reads back None
//	upload_page(if_sequence_number_lt=0)            -> OK (must be 412)
//	upload_page(if_sequence_number_eq=9)            -> OK (must be 412)
//
// So the number was accepted and inert, and all three conditions were
// ignored: a client that said "write only if the sequence number is below
// 0" had its page written. The field had existed since page blobs did,
// under a comment calling it "reported and never used in a condition" --
// and it was reported on exactly one response, Put Page's, which no read
// ever sees.
//
// Microsoft's Put Page page, read 2026-12-15, names the three headers and
// one error for all of them: x-ms-if-sequence-number-le ("If the blob's
// sequence number is less than or equal to the specified value, the
// request proceeds"), -lt and -eq, each failing "with the
// SequenceNumberConditionNotMet error (HTTP status code 412 - Precondition
// Failed)".
func TestAPageBlobsSequenceNumberIsReportedAndDecides(t *testing.T) {
	h, _ := newCondHandler(t)
	const page = "p.bin"
	rec := condCall(t, h, http.MethodPut, "/docs/"+page, "", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "1024",
	})
	if rec.Code != 201 {
		t.Fatalf("create page blob = %d %s", rec.Code, rec.Body)
	}

	// Reported on a read, which it never was.
	rec = condCall(t, h, http.MethodHead, "/docs/"+page, "", "", nil)
	if got := rec.Header().Get("x-ms-blob-sequence-number"); got != "0" {
		t.Errorf("Get Blob Properties reports sequence number %q, want 0", got)
	}

	// Set Sequence Number, which was accepted and inert.
	for _, tc := range []struct {
		action string
		arg    string
		want   int64
	}{
		{"update", "5", 5},
		{"increment", "", 6},
		{"max", "3", 6}, // max keeps the larger of the two
		{"max", "9", 9},
	} {
		headers := map[string]string{"x-ms-sequence-number-action": tc.action}
		if tc.arg != "" {
			headers["x-ms-blob-sequence-number"] = tc.arg
		}
		rec = condCall(t, h, http.MethodPut, "/docs/"+page, "comp=properties", "", headers)
		if rec.Code != 200 {
			t.Fatalf("%s %s = %d %s", tc.action, tc.arg, rec.Code, rec.Body)
		}
		rec = condCall(t, h, http.MethodHead, "/docs/"+page, "", "", nil)
		if got := rec.Header().Get("x-ms-blob-sequence-number"); got != strconv.FormatInt(tc.want, 10) {
			t.Errorf("after %s %s the sequence number is %q, want %d", tc.action, tc.arg, got, tc.want)
		}
	}

	// The number is now 9. Each condition decides.
	pageWrite := func(cond, val string) *httptest.ResponseRecorder {
		headers := map[string]string{
			"x-ms-page-write": "update",
			"x-ms-range":      "bytes=0-511",
			"Content-Length":  "512",
		}
		if cond != "" {
			headers[cond] = val
		}
		return condCall(t, h, http.MethodPut, "/docs/"+page, "comp=page", strings.Repeat("\x00", 512), headers)
	}
	for _, tc := range []struct {
		name, cond, val string
		want            int
	}{
		{"le holds", "x-ms-if-sequence-number-le", "9", 201},
		{"le fails", "x-ms-if-sequence-number-le", "8", 412},
		{"lt holds", "x-ms-if-sequence-number-lt", "10", 201},
		{"lt fails", "x-ms-if-sequence-number-lt", "9", 412},
		{"eq holds", "x-ms-if-sequence-number-eq", "9", 201},
		{"eq fails", "x-ms-if-sequence-number-eq", "8", 412},
		{"no condition", "", "", 201},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := pageWrite(tc.cond, tc.val)
			if rec.Code != tc.want {
				t.Fatalf("%s %s = %d, want %d: %s", tc.cond, tc.val, rec.Code, tc.want, rec.Body)
			}
			if tc.want == 412 && !strings.Contains(rec.Body.String(), "SequenceNumberConditionNotMet") {
				t.Errorf("the refusal is not SequenceNumberConditionNotMet: %s", rec.Body)
			}
		})
	}

	// A value that is not a number is refused rather than read as zero,
	// which would make the condition hold or fail by accident.
	rec = pageWrite("x-ms-if-sequence-number-eq", "soon")
	if rec.Code != 400 {
		t.Errorf("an unreadable sequence condition = %d, want 400: %s", rec.Code, rec.Body)
	}
}

// Only a page blob has a sequence number, so only a page blob reports one
// and the conditions apply to its writes.
func TestOnlyAPageBlobHasASequenceNumber(t *testing.T) {
	h, _ := newCondHandler(t)
	rec := condCall(t, h, http.MethodHead, "/docs/"+condBlob, "", "", nil)
	if got := rec.Header().Get("x-ms-blob-sequence-number"); got != "" {
		t.Errorf("a block blob reports a sequence number: %q", got)
	}
	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=properties", "",
		map[string]string{"x-ms-sequence-number-action": "increment"})
	if rec.Code != 400 {
		t.Errorf("Set Sequence Number on a block blob = %d, want 400: %s", rec.Code, rec.Body)
	}
}

// x-ms-blob-content-length on a block blob is refused, which Microsoft
// states plainly and Nimbus silently ignored until 2026-12-15.
//
// Set Blob Properties, read 2026-12-15: "Setting this property for a block
// blob or an append blob returns status code 400 (Bad Request)." It is the
// sibling of the sequence-number headers above -- the same page's "Request
// headers (page blobs only)" section -- and the only one of the three
// whose refusal Microsoft gives a status for, which is why it is the
// precedent the other two's 400 is taken from.
func TestAPageOnlyHeaderIsRefusedOnABlockBlob(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers map[string]string
	}{
		{"a resize", map[string]string{"x-ms-blob-content-length": "1024"}},
		{"a sequence number", map[string]string{
			"x-ms-sequence-number-action": "update", "x-ms-blob-sequence-number": "5"}},
		{"a bare sequence number with no action", map[string]string{
			"x-ms-blob-sequence-number": "5"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, b := newCondHandler(t)
			size := len(b.Content)
			rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=properties", "", tc.headers)
			if rec.Code != 400 {
				t.Fatalf("got %d, want 400: %s", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), "page blob") {
				t.Errorf("the refusal does not say it is a page-blob header: %s", rec.Body)
			}
			after := blobNow(h, condBlob)
			if len(after.Content) != size {
				t.Errorf("a refused resize changed the blob from %d bytes to %d", size, len(after.Content))
			}
			if after.SequenceNumber != 0 {
				t.Errorf("a refused write set the sequence number to %d", after.SequenceNumber)
			}
		})
	}
}
