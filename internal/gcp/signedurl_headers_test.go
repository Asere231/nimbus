package gcp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A signed URL may be signed over MORE THAN `host`.
//
// `x-goog-signedheaders` was parsed and echoed into the signed-header
// LIST, while the canonical header BLOCK was always the single line
// `host:{bucket}.storage.googleapis.com` -- so a URL signed over two
// headers had a list of two names above a block of one, and the signature
// could never verify however correct the request was.
//
// This is the narrow kind of gap: not a permissive hole but a confusing
// REFUSAL, which is why it is worth the same care. A caller whose URL was
// signed with `x-goog-content-length-range` is told the signature did not
// match, which points at the key or the bytes rather than at the header
// Nimbus never put in the string it hashed.

// getSignedWithHeaders is getSigned with headers on the request, which is
// the half a signed-header set needs: the block is built from what the
// request really carries.
func getSignedWithHeaders(t *testing.T, s *Server, bucket, object string,
	q url.Values, hdrs map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/"+bucket+"/"+object+"?"+q.Encode(), nil)
	for name, v := range hdrs {
		req.Header.Set(name, v)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

// The whole gap: a URL signed over a header beyond `host` verifies when
// the request carries that header with the value that was signed.
func TestASignedURLCoveringMoreThanHostVerifies(t *testing.T) {
	s, kf := signedServer(t)
	q := signGOOG4WithHeaders(t, kf, "demo", "hello.txt", http.MethodGet,
		time.Now(), 300, nil, []string{
			"host:demo.storage.googleapis.com",
			"x-goog-content-length-range:0,1024",
		})

	rec := getSignedWithHeaders(t, s, "demo", "hello.txt", q,
		map[string]string{"x-goog-content-length-range": "0,1024"})
	if rec.Code != 200 {
		t.Fatalf("a URL signed over two headers was refused: %d\n%s", rec.Code, rec.Body)
	}
	if got := rec.Body.String(); got != "signed bytes" {
		t.Errorf("body = %q, want the object's bytes", got)
	}
}

// And the signature still COVERS that header: a request carrying a
// different value is refused. Without this the feature would be a
// signed-header list nobody checks, which is where it started.
func TestASignedHeaderWithADifferentValueIsRefused(t *testing.T) {
	s, kf := signedServer(t)
	q := signGOOG4WithHeaders(t, kf, "demo", "hello.txt", http.MethodGet,
		time.Now(), 300, nil, []string{
			"host:demo.storage.googleapis.com",
			"x-goog-content-length-range:0,1024",
		})

	rec := getSignedWithHeaders(t, s, "demo", "hello.txt", q,
		map[string]string{"x-goog-content-length-range": "0,99999"})
	if rec.Code != 403 {
		t.Errorf("a changed signed header was accepted: %d\n%s", rec.Code, rec.Body)
	}
}

// A signed header the request does not carry at all is refused BY NAME.
// The signature would fail either way -- an absent header contributes an
// empty value -- but "the request does not carry x" is the diagnosis,
// where a signature mismatch sends somebody to check their key.
func TestAMissingSignedHeaderIsRefusedByName(t *testing.T) {
	s, kf := signedServer(t)
	q := signGOOG4WithHeaders(t, kf, "demo", "hello.txt", http.MethodGet,
		time.Now(), 300, nil, []string{
			"host:demo.storage.googleapis.com",
			"x-goog-content-length-range:0,1024",
		})

	rec := getSigned(t, s, "demo", "hello.txt", q) // no headers at all
	if rec.Code != 403 {
		t.Fatalf("a URL missing its signed header was served: %d\n%s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, "x-goog-content-length-range") {
		t.Errorf("the refusal does not name the missing header:\n%s", body)
	}
}

// Several signed headers, and a value that needs canonicalising: GOOG4
// trims each value and collapses its internal whitespace, so a request
// whose header is padded still verifies against what the signer hashed.
func TestSignedHeaderValuesAreCanonicalised(t *testing.T) {
	s, kf := signedServer(t)
	q := signGOOG4WithHeaders(t, kf, "demo", "hello.txt", http.MethodGet,
		time.Now(), 300, nil, []string{
			"host:demo.storage.googleapis.com",
			"x-goog-meta-one:a b",
			"x-goog-meta-two:second",
		})

	rec := getSignedWithHeaders(t, s, "demo", "hello.txt", q, map[string]string{
		// Padded and with doubled inner spaces: the signer hashed "a b".
		"x-goog-meta-one": "  a   b  ",
		"x-goog-meta-two": "second",
	})
	if rec.Code != 200 {
		t.Errorf("a padded signed header value was refused: %d\n%s", rec.Code, rec.Body)
	}
}

// The ordinary case stays exactly as it was: `host` alone, reconstructed
// as Google's virtual-hosted name, with nothing read off the request.
func TestAHostOnlySignedURLIsUnchanged(t *testing.T) {
	s, kf := signedServer(t)
	q := signGOOG4(t, kf, "demo", "hello.txt", http.MethodGet, time.Now(), 300, nil)
	if rec := getSigned(t, s, "demo", "hello.txt", q); rec.Code != 200 {
		t.Errorf("a host-only signed URL broke: %d\n%s", rec.Code, rec.Body)
	}
}
