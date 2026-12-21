package storage

import (
	"net/http"
	"testing"
)

// Microsoft, create-service-sas, "Specify query parameters to override
// response headers (Blob Storage and Azure Files only)", read 2026-12-20: with
// rsct=binary "the Content-Type response header is set to binary. This value
// overrides the Content-Type header value that's stored for the blob for a
// request that uses this shared access signature only." Until 2026-12-20 the
// five were signed over and changed nothing in the answer.
var overrides = map[string]string{
	"Cache-Control": "no-store", "Content-Disposition": "attachment; filename=x.bin",
	"Content-Encoding": "identity", "Content-Language": "fr", "Content-Type": "binary",
}

func overrideTok(perms, resource string) *sasToken {
	return &sasToken{perms: perms, expiry: sasFar, resource: resource, rscc: overrides["Cache-Control"],
		rscd: overrides["Content-Disposition"], rsce: overrides["Content-Encoding"],
		rscl: overrides["Content-Language"], rsct: overrides["Content-Type"]}
}

func TestASASOverridesTheResponseHeadersOfABlob(t *testing.T) {
	h, a := sasFixtureStore(t)
	q := sasQuery(t, a, overrideTok("r", "b"), sasService, "docs", "hello.txt")
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rec := sasDo(h, method, "/docs/hello.txt", q, "")
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", method, rec.Code, rec.Body)
		}
		for name, want := range overrides {
			if got := rec.Header().Get(name); got != want {
				t.Errorf("%s %s = %q, want %q", method, name, got, want)
			}
		}
	}
	// The stored blob is unchanged: a request without them gets its own.
	plain := sasQuery(t, a, &sasToken{perms: "r", expiry: sasFar, resource: "b"}, sasService, "docs", "hello.txt")
	if got := sasDo(h, http.MethodGet, "/docs/hello.txt", plain, "").Header().Get("Content-Type"); got == "binary" {
		t.Errorf("the override stuck to the blob: %q", got)
	}
	// A refusal is not dressed up with them.
	wrong := sasQuery(t, a, overrideTok("r", "b"), sasService, "docs", "nosuch")
	if rec := sasDo(h, http.MethodGet, "/docs/nosuch", wrong, ""); rec.Header().Get("Content-Disposition") != "" {
		t.Errorf("a 404 carried an override: %d %v", rec.Code, rec.Header())
	}
}

func TestASASOverridesTheResponseHeadersOfAFile(t *testing.T) {
	f := newFiles(t)
	f.put("/data/a.txt", "hello")
	tok := *overrideTok("r", "f")
	rec := f.sasDo(tok, http.MethodGet, "/data/a.txt")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for name, want := range overrides {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}
