package storage

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A blob operation honours the four HTTP conditional headers.
//
// Measured with az 2.90.0 against a scratch server before this existed, every
// one of these exited 0: a download with a stale --if-match, an upload with
// --if-none-match '*' over an existing blob, and a delete with
// --if-unmodified-since 2020-01-01 -- which DELETED the blob. No code in this
// package read any of the four headers.
//
// The statuses are Microsoft's ("Specifying conditional headers for Blob
// service operations"): on a read, a failed If-None-Match or If-Modified-Since
// is 304 and a failed If-Match or If-Unmodified-Since is 412; on a write,
// every failure is 412. The code is ConditionNotMet, which azure-storage-blob
// 12.31.1 maps to ResourceModifiedError and, for upload_blob(overwrite=False),
// rewrites to BlobAlreadyExists itself (_upload_helpers.py).

const condBlob = "b1"

func newCondHandler(t *testing.T) (*Handler, *Blob) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	c, _ := a.CreateContainer("docs", nil, "")
	b := c.PutBlob(&Blob{Name: condBlob, Content: []byte("original"), ContentType: "text/plain",
		Metadata: map[string]string{"k": "v"}})
	// Last-Modified has whole-second resolution on the wire; move the blob
	// a few seconds into the past so "now" is unambiguously after it.
	b.Modified = time.Now().UTC().Add(-10 * time.Second).Truncate(time.Second)
	return NewHandler(store), b
}

func condCall(t *testing.T, h *Handler, method, path, query, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	target := path
	if query != "" {
		target += "?" + query
	}
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	signSharedKey(t, h, req, "stnimbus")
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	return rec
}

func blobNow(h *Handler, name string) *Blob {
	return h.store.Account("stnimbus").Container("docs").Blob(name)
}

func TestAFailedConditionRefusesTheBlobOperation(t *testing.T) {
	stale := `"0x8D00000000000"`
	past := time.Now().Add(-48 * time.Hour).UTC().Format(http.TimeFormat)
	future := time.Now().Add(48 * time.Hour).UTC().Format(http.TimeFormat)

	for _, tc := range []struct {
		name, method, query, body string
		headers                   func(b *Blob) map[string]string
		want                      int
	}{
		{"Get Blob with a stale If-Match", "GET", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Match": stale} }, 412},
		{"Get Blob Properties with a stale If-Match", "HEAD", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Match": stale} }, 412},
		{"Get Blob with If-None-Match naming its ETag", "GET", "", "",
			func(b *Blob) map[string]string { return map[string]string{"If-None-Match": b.ETag} }, 304},
		{"Get Blob with If-None-Match *", "GET", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-None-Match": "*"} }, 304},
		{"Get Blob with If-Modified-Since after its change", "GET", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Modified-Since": future} }, 304},
		// Both halves of (If-None-Match || If-Modified-Since) fail.
		{"Get Blob whose If-None-Match and If-Modified-Since both fail", "GET", "", "",
			func(b *Blob) map[string]string {
				return map[string]string{"If-None-Match": b.ETag, "If-Modified-Since": future}
			}, 304},
		{"Get Blob with If-Unmodified-Since before its change", "GET", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Unmodified-Since": past} }, 412},
		{"Put Blob with If-None-Match * over an existing blob", "PUT", "", "replaced",
			func(*Blob) map[string]string { return map[string]string{"If-None-Match": "*"} }, 412},
		{"Put Blob with a stale If-Match", "PUT", "", "replaced",
			func(*Blob) map[string]string { return map[string]string{"If-Match": stale} }, 412},
		{"Put Blob with If-Modified-Since after its change", "PUT", "", "replaced",
			func(*Blob) map[string]string { return map[string]string{"If-Modified-Since": future} }, 412},
		{"Delete Blob with If-Unmodified-Since before its change", "DELETE", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Unmodified-Since": past} }, 412},
		{"Delete Blob with a stale If-Match", "DELETE", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Match": stale} }, 412},
		{"Delete Blob with If-None-Match naming its ETag", "DELETE", "", "",
			func(b *Blob) map[string]string { return map[string]string{"If-None-Match": b.ETag} }, 412},
		{"Set Blob Metadata with a stale If-Match", "PUT", "comp=metadata", "",
			func(*Blob) map[string]string {
				return map[string]string{"If-Match": stale, "x-ms-meta-k": "changed"}
			}, 412},
		{"Set Blob Properties with If-Modified-Since after its change", "PUT", "comp=properties", "",
			func(*Blob) map[string]string {
				return map[string]string{"If-Modified-Since": future, "x-ms-blob-content-type": "text/x-changed"}
			}, 412},
		{"Put Block List with If-None-Match * over an existing blob", "PUT", "comp=blocklist",
			`<?xml version="1.0"?><BlockList></BlockList>`,
			func(*Blob) map[string]string { return map[string]string{"If-None-Match": "*"} }, 412},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, b := newCondHandler(t)
			before := *b
			rec := condCall(t, h, tc.method, "/docs/"+condBlob, tc.query, tc.body, tc.headers(b))
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			if tc.want == 412 {
				if code := rec.Header().Get("x-ms-error-code"); code != "ConditionNotMet" {
					t.Errorf("error code %q, want ConditionNotMet", code)
				}
			}
			if tc.want == 304 {
				if rec.Body.Len() != 0 {
					t.Errorf("a 304 carries a body: %q", rec.Body)
				}
				if rec.Header().Get("ETag") != b.ETag {
					t.Errorf("a 304 carries ETag %q, want %q", rec.Header().Get("ETag"), b.ETag)
				}
			}
			// A refused write changed nothing.
			now := blobNow(h, condBlob)
			if now == nil {
				t.Fatal("a refused operation deleted the blob")
			}
			if now.ETag != before.ETag || string(now.Content) != "original" ||
				now.Metadata["k"] != "v" || now.ContentType != "text/plain" {
				t.Errorf("a refused operation changed the blob: etag %s->%s content %q meta %v type %q",
					before.ETag, now.ETag, now.Content, now.Metadata, now.ContentType)
			}
		})
	}
}

func TestAConditionThatHoldsLetsTheOperationThrough(t *testing.T) {
	past := time.Now().Add(-48 * time.Hour).UTC().Format(http.TimeFormat)
	future := time.Now().Add(48 * time.Hour).UTC().Format(http.TimeFormat)
	for _, tc := range []struct {
		name, method, path, query, body string
		headers                         func(b *Blob) map[string]string
		want                            int
	}{
		{"Get Blob with its own ETag in If-Match", "GET", "/docs/b1", "", "",
			func(b *Blob) map[string]string { return map[string]string{"If-Match": b.ETag} }, 200},
		{"Get Blob with its ETag unquoted", "GET", "/docs/b1", "", "",
			func(b *Blob) map[string]string { return map[string]string{"If-Match": strings.Trim(b.ETag, `"`)} }, 200},
		{"Get Blob with If-Match *", "GET", "/docs/b1", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Match": "*"} }, 200},
		{"Get Blob with If-Match listing a stale ETag and its own", "GET", "/docs/b1", "", "",
			func(b *Blob) map[string]string { return map[string]string{"If-Match": `"0x1", ` + b.ETag} }, 200},
		{"Get Blob with a different If-None-Match", "GET", "/docs/b1", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-None-Match": `"0x1"`} }, 200},
		{"Get Blob with If-Modified-Since before its change", "GET", "/docs/b1", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Modified-Since": past} }, 200},
		{"Get Blob with If-Unmodified-Since after its change", "GET", "/docs/b1", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Unmodified-Since": future} }, 200},
		// Microsoft's expression for reads: If-None-Match OR If-Modified-Since.
		{"Get Blob whose If-None-Match fails but If-Modified-Since holds", "GET", "/docs/b1", "", "",
			func(b *Blob) map[string]string {
				return map[string]string{"If-None-Match": b.ETag, "If-Modified-Since": past}
			}, 200},
		// An unreadable date is ignored, as RFC 9110 requires.
		{"Get Blob with an unreadable If-Modified-Since", "GET", "/docs/b1", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Modified-Since": "soon"} }, 200},
		{"Put Blob with If-None-Match * on a new name", "PUT", "/docs/fresh", "", "new",
			func(*Blob) map[string]string { return map[string]string{"If-None-Match": "*"} }, 201},
		{"Put Blob with its own ETag", "PUT", "/docs/b1", "", "replaced",
			func(b *Blob) map[string]string { return map[string]string{"If-Match": b.ETag} }, 201},
		{"Set Blob Metadata with its own ETag", "PUT", "/docs/b1", "comp=metadata", "",
			func(b *Blob) map[string]string { return map[string]string{"If-Match": b.ETag, "x-ms-meta-k": "w"} }, 200},
		{"Delete Blob with its own ETag", "DELETE", "/docs/b1", "", "",
			func(b *Blob) map[string]string { return map[string]string{"If-Match": b.ETag} }, 202},
		// On a write, If-Match decides over If-Unmodified-Since and
		// If-None-Match over If-Modified-Since (Microsoft's two pairs).
		{"Delete Blob whose If-Match holds and If-Unmodified-Since does not", "DELETE", "/docs/b1", "", "",
			func(b *Blob) map[string]string {
				return map[string]string{"If-Match": b.ETag, "If-Unmodified-Since": past}
			}, 202},
		{"Put Blob whose If-None-Match holds and If-Modified-Since does not", "PUT", "/docs/b1", "", "replaced",
			func(*Blob) map[string]string {
				return map[string]string{"If-None-Match": `"0x1"`, "If-Modified-Since": future}
			}, 201},
		{"Delete Blob with If-Unmodified-Since after its change", "DELETE", "/docs/b1", "", "",
			func(*Blob) map[string]string { return map[string]string{"If-Unmodified-Since": future} }, 202},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, b := newCondHandler(t)
			rec := condCall(t, h, tc.method, tc.path, tc.query, tc.body, tc.headers(b))
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
		})
	}
}

// A conditional write to a name that does not exist yet: If-Match can never
// hold (there is no ETag to match), and every other operation's absent blob
// is still its own 404, not a precondition failure.
func TestAConditionOnAnAbsentBlob(t *testing.T) {
	h, _ := newCondHandler(t)
	if rec := condCall(t, h, "PUT", "/docs/nobody", "", "x", map[string]string{"If-Match": "*"}); rec.Code != 412 {
		t.Errorf("Put Blob with If-Match * on an absent name: %d, want 412", rec.Code)
	}
	if blobNow(h, "nobody") != nil {
		t.Error("the refused Put Blob created the blob anyway")
	}
	if rec := condCall(t, h, "GET", "/docs/nobody", "", "", map[string]string{"If-Match": `"0x1"`}); rec.Code != 404 {
		t.Errorf("Get Blob with If-Match on an absent blob: %d, want 404", rec.Code)
	}
	if rec := condCall(t, h, "DELETE", "/docs/nobody", "", "", map[string]string{"If-Match": `"0x1"`}); rec.Code != 404 {
		t.Errorf("Delete Blob with If-Match on an absent blob: %d, want 404", rec.Code)
	}
}

// Copy Blob honours the conditions on its DESTINATION. The x-ms-source-if-*
// conditions on the source are out of scope and not read.
func TestCopyBlobHonoursItsDestinationConditions(t *testing.T) {
	h, _ := newCondHandler(t)
	h.store.Account("stnimbus").Container("docs").PutBlob(&Blob{Name: "dest", Content: []byte("kept")})
	rec := condCall(t, h, "PUT", "/docs/dest", "", "", map[string]string{
		"x-ms-copy-source": "https://stnimbus.blob.core.windows.net/docs/" + condBlob,
		"If-None-Match":    "*",
	})
	if rec.Code != 412 {
		t.Fatalf("Copy Blob over an existing destination with If-None-Match *: %d, want 412: %s", rec.Code, rec.Body)
	}
	if got := string(blobNow(h, "dest").Content); got != "kept" {
		t.Errorf("the refused copy changed the destination to %q", got)
	}
}

// A client sends back the Last-Modified it was given, which has whole-second
// resolution, while the blob's own time has nanoseconds. The two must compare
// equal: an If-Modified-Since naming exactly the Last-Modified is "not
// modified since", and an If-Unmodified-Since naming it is "unmodified".
func TestALastModifiedEchoedBackComparesEqual(t *testing.T) {
	h, b := newCondHandler(t)
	b.Modified = time.Now().UTC().Add(-10 * time.Second).Truncate(time.Second).Add(700 * time.Millisecond)
	lm := httpTime(b.Modified)
	if rec := condCall(t, h, "GET", "/docs/"+condBlob, "", "", map[string]string{"If-Modified-Since": lm}); rec.Code != 304 {
		t.Errorf("If-Modified-Since equal to Last-Modified: %d, want 304", rec.Code)
	}
	if rec := condCall(t, h, "GET", "/docs/"+condBlob, "", "", map[string]string{"If-Unmodified-Since": lm}); rec.Code != 200 {
		t.Errorf("If-Unmodified-Since equal to Last-Modified: %d, want 200", rec.Code)
	}
}
