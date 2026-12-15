package storage

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Snapshot Blob honours the conditional headers.
//
// Measured on 2026-12-15 with azure-storage-blob 12.31.1: create_snapshot
// with a deliberately wrong etag and MatchConditions.IfNotModified
// SUCCEEDED and returned a new snapshot. The client had said "snapshot
// only if the blob is unchanged" and the snapshot was taken regardless --
// an ignored condition, which is the silent direction.
//
// Microsoft's Snapshot Blob page, read 2026-12-15: "You can specify
// conditional headers on the request to take a snapshot of the blob only
// if a condition is met. If the specified condition isn't met, the
// snapshot isn't created. The service returns status code 412
// (Precondition Failed)". All four of If-Modified-Since,
// If-Unmodified-Since, If-Match and If-None-Match are listed, each with
// 412, and so is x-ms-lease-id -- "the operation is performed only if ...
// The blob's lease is currently active [and] The lease ID specified in
// the request matches that of the blob", failing with 412.
//
// Note the status: every failure here is 412, INCLUDING If-None-Match,
// because a snapshot is a write. The 304 a read answers does not arise.
func TestSnapshotBlobHonoursConditions(t *testing.T) {
	stale := `"0x8D00000000000"`
	past := time.Now().Add(-48 * time.Hour).UTC().Format(http.TimeFormat)
	future := time.Now().Add(48 * time.Hour).UTC().Format(http.TimeFormat)

	for _, tc := range []struct {
		name string
		hdr  func(b *Blob) map[string]string
		want int
	}{
		{"a stale If-Match", func(*Blob) map[string]string {
			return map[string]string{"If-Match": stale}
		}, 412},
		{"If-Match naming its ETag", func(b *Blob) map[string]string {
			return map[string]string{"If-Match": b.ETag}
		}, 201},
		{"If-None-Match naming its ETag", func(b *Blob) map[string]string {
			return map[string]string{"If-None-Match": b.ETag}
		}, 412},
		{"If-None-Match: *on an existing blob", func(*Blob) map[string]string {
			return map[string]string{"If-None-Match": "*"}
		}, 412},
		{"If-Unmodified-Since before it was written", func(*Blob) map[string]string {
			return map[string]string{"If-Unmodified-Since": past}
		}, 412},
		{"If-Modified-Since in the future", func(*Blob) map[string]string {
			return map[string]string{"If-Modified-Since": future}
		}, 412},
		{"no condition", func(*Blob) map[string]string { return nil }, 201},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, b := newCondHandler(t)
			before := len(h.store.Account("stnimbus").Container("docs").Snapshots(condBlob))
			rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=snapshot", "", tc.hdr(b))
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			after := len(h.store.Account("stnimbus").Container("docs").Snapshots(condBlob))
			if tc.want == 412 {
				if after != before {
					t.Errorf("a refused snapshot was taken anyway (%d -> %d)", before, after)
				}
				if !strings.Contains(rec.Body.String(), "ConditionNotMet") {
					t.Errorf("the refusal is not ConditionNotMet: %s", rec.Body)
				}
			} else if after != before+1 {
				t.Errorf("no snapshot was taken (%d -> %d)", before, after)
			}
		})
	}
}

// A snapshot of a LEASED blob needs the lease id, and a wrong one is 412
// -- not the 403 a write to a leased blob answers. Microsoft puts
// x-ms-lease-id among Snapshot Blob's conditional headers and gives 412
// for it, which is why it is decided here rather than by the ordinary
// leased-write check.
func TestSnapshotBlobHonoursTheLeaseCondition(t *testing.T) {
	h, _ := newCondHandler(t)
	rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=lease", "", map[string]string{
		"x-ms-lease-action":   "acquire",
		"x-ms-lease-duration": "60",
	})
	if rec.Code != 201 {
		t.Fatalf("acquire = %d %s", rec.Code, rec.Body)
	}
	id := rec.Header().Get("x-ms-lease-id")
	if id == "" {
		t.Fatal("no lease id")
	}

	// The right id works.
	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=snapshot", "",
		map[string]string{"x-ms-lease-id": id})
	if rec.Code != 201 {
		t.Errorf("snapshot with the holder's lease id = %d: %s", rec.Code, rec.Body)
	}

	// A wrong one is 412, as Microsoft's page says for this operation.
	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=snapshot", "",
		map[string]string{"x-ms-lease-id": "11111111-1111-1111-1111-111111111111"})
	if rec.Code != 412 {
		t.Errorf("snapshot with a wrong lease id = %d, want 412: %s", rec.Code, rec.Body)
	}

	// No lease id at all still works: Microsoft marks the header
	// Optional, and a snapshot does not modify the blob.
	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=snapshot", "", nil)
	if rec.Code != 201 {
		t.Errorf("snapshot of a leased blob with no lease id = %d, want 201: %s", rec.Code, rec.Body)
	}
}

// Copy Blob honours the SOURCE conditions.
//
// Measured on 2026-12-15 with the real SDK: a copy with a wrong
// source_etag and IfNotModified, and a copy with a
// source_if_modified_since set to 2030, both COPIED. The client had asked
// for the copy only if the source was in a particular state and the copy
// happened regardless.
//
// Microsoft's conditional-headers page, read 2026-12-15, lists
// x-ms-source-if-modified-since, x-ms-source-if-unmodified-since,
// x-ms-source-if-match and x-ms-source-if-none-match for Copy Blob, each
// returning "Precondition Failed (412 (Precondition Failed))" when unmet.
// x-ms-source-if-tags is listed as applying to Copy Blob too; it needs the
// TagsPredicate parser and is refused by name with the destination's
// x-ms-if-tags.
func TestCopyBlobHonoursSourceConditions(t *testing.T) {
	stale := `"0x8D00000000000"`
	past := time.Now().Add(-48 * time.Hour).UTC().Format(http.TimeFormat)
	future := time.Now().Add(48 * time.Hour).UTC().Format(http.TimeFormat)

	for _, tc := range []struct {
		name string
		hdr  func(b *Blob) map[string]string
		want int
	}{
		{"a stale x-ms-source-if-match", func(*Blob) map[string]string {
			return map[string]string{"x-ms-source-if-match": stale}
		}, 412},
		{"x-ms-source-if-match naming its ETag", func(b *Blob) map[string]string {
			return map[string]string{"x-ms-source-if-match": b.ETag}
		}, 202},
		{"x-ms-source-if-none-match naming its ETag", func(b *Blob) map[string]string {
			return map[string]string{"x-ms-source-if-none-match": b.ETag}
		}, 412},
		{"x-ms-source-if-unmodified-since before it was written", func(*Blob) map[string]string {
			return map[string]string{"x-ms-source-if-unmodified-since": past}
		}, 412},
		{"x-ms-source-if-modified-since in the future", func(*Blob) map[string]string {
			return map[string]string{"x-ms-source-if-modified-since": future}
		}, 412},
		{"no source condition", func(*Blob) map[string]string { return nil }, 202},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, b := newCondHandler(t)
			headers := tc.hdr(b)
			if headers == nil {
				headers = map[string]string{}
			}
			headers["x-ms-copy-source"] = "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/" + condBlob
			rec := condCall(t, h, http.MethodPut, "/docs/copy1", "", "", headers)
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			dst := blobNow(h, "copy1")
			if tc.want == 412 {
				if dst != nil {
					t.Errorf("a refused copy wrote the destination anyway")
				}
				if !strings.Contains(rec.Body.String(), "ConditionNotMet") {
					t.Errorf("the refusal is not ConditionNotMet: %s", rec.Body)
				}
			} else if dst == nil {
				t.Error("the copy did not happen")
			}
		})
	}
}

// A source condition is judged against the SOURCE and a destination
// condition against the DESTINATION, which is the whole point of there
// being two sets. Judging either against the wrong blob passes every test
// above, because in those the two differ only by which header name is
// used.
func TestSourceAndDestinationConditionsAreJudgedSeparately(t *testing.T) {
	h, src := newCondHandler(t)
	c := h.store.Account("stnimbus").Container("docs")
	dst := c.PutBlob(&Blob{Name: "dst", Content: []byte("older"), BlobType: "BlockBlob"})
	// The two ETags are made to differ rather than left to the clock.
	// newETag is time.Now().UnixNano(), so two blobs written in one
	// nanosecond bucket get the same one -- measured once in this
	// package's own run, where the guard below fired. A test that only
	// USUALLY asserts something is worse than one that does not, because
	// the pass is what you see.
	dst.ETag = `"0x1000000000000001"`
	if dst.ETag == src.ETag {
		t.Fatal("the fixture gave both blobs one ETag, so this asserts nothing")
	}

	// The SOURCE's etag in a DESTINATION condition must fail, and the
	// destination's in a source condition must fail too.
	rec := condCall(t, h, http.MethodPut, "/docs/dst", "", "", map[string]string{
		"x-ms-copy-source": "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/" + condBlob,
		"If-Match":         src.ETag,
	})
	if rec.Code != 412 {
		t.Errorf("the source's ETag in If-Match = %d, want 412: %s", rec.Code, rec.Body)
	}
	rec = condCall(t, h, http.MethodPut, "/docs/dst", "", "", map[string]string{
		"x-ms-copy-source":     "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/" + condBlob,
		"x-ms-source-if-match": dst.ETag,
	})
	if rec.Code != 412 {
		t.Errorf("the destination's ETag in x-ms-source-if-match = %d, want 412: %s", rec.Code, rec.Body)
	}
	// Each against its own blob works.
	rec = condCall(t, h, http.MethodPut, "/docs/dst", "", "", map[string]string{
		"x-ms-copy-source":     "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/" + condBlob,
		"If-Match":             dst.ETag,
		"x-ms-source-if-match": src.ETag,
	})
	if rec.Code != 202 {
		t.Errorf("both conditions against their own blob = %d, want 202: %s", rec.Code, rec.Body)
	}
}
