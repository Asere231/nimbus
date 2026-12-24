package gcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Composite objects. What makes compose worth having is that `gcloud
// storage cp` uses it for a parallel composite upload: slices uploaded
// concurrently, composed into the real object, slices deleted.

func composeServer(t *testing.T) *Server {
	t.Helper()
	s := newTestServer(t)
	must(t, s, http.MethodPost, "/storage/v1/b?project=nimbus-local", `{"name":"demo"}`)
	for _, part := range []string{"a", "b", "c"} {
		must(t, s, http.MethodPost,
			"/upload/storage/v1/b/demo/o?uploadType=media&name=part-"+part, "["+part+"]")
	}
	return s
}

func TestComposeJoinsTheSourcesInOrder(t *testing.T) {
	s := composeServer(t)
	doc := must(t, s, http.MethodPost, "/storage/v1/b/demo/o/whole/compose",
		`{"sourceObjects":[{"name":"part-a"},{"name":"part-b"},{"name":"part-c"}]}`)
	if doc["size"] != "9" {
		t.Errorf("size = %v, want 9", doc["size"])
	}
	// A composite object reports its component COUNT, which is what makes
	// real GCS's 1024-component ceiling a ceiling.
	if doc["componentCount"] != 3.0 {
		t.Errorf("componentCount = %v", doc["componentCount"])
	}
	// And it has NO md5Hash: GCS cannot compute one for a composition and
	// omits it, reporting only the composable crc32c. An invented md5
	// would be compared against the client's own and report corruption
	// that is not there.
	if _, present := doc["md5Hash"]; present {
		t.Errorf("a composite object reports an md5Hash: %v", doc["md5Hash"])
	}
	if doc["crc32c"] == nil {
		t.Error("no crc32c on a composite object")
	}
	// Freshly created, so its metadata is at its first version. Going
	// through the client-facing patch path reported 2.
	if doc["metageneration"] != "1" {
		t.Errorf("metageneration = %v, want 1", doc["metageneration"])
	}

	// ORDER decides, which is the whole point.
	rec, _ := call(t, s, http.MethodGet, "/storage/v1/b/demo/o/whole?alt=media", "")
	if rec.Body.String() != "[a][b][c]" {
		t.Errorf("the bytes are %q", rec.Body.String())
	}

	reversed := must(t, s, http.MethodPost, "/storage/v1/b/demo/o/rev/compose",
		`{"sourceObjects":[{"name":"part-c"},{"name":"part-a"}]}`)
	_ = reversed
	rec, _ = call(t, s, http.MethodGet, "/storage/v1/b/demo/o/rev?alt=media", "")
	if rec.Body.String() != "[c][a]" {
		t.Errorf("the order was not honoured: %q", rec.Body.String())
	}
}

// Every source is read BEFORE anything is written, so a missing one
// leaves the destination untouched. Composing what was found and
// reporting success would produce a short object that looks complete --
// for a parallel composite upload, a silently truncated file, the same
// failure the S3 ranged-GET bug produced.
func TestComposeWithAMissingSourceChangesNothing(t *testing.T) {
	s := composeServer(t)
	must(t, s, http.MethodPost, "/storage/v1/b/demo/o/whole/compose",
		`{"sourceObjects":[{"name":"part-a"},{"name":"part-b"}]}`)

	rec, _ := call(t, s, http.MethodPost, "/storage/v1/b/demo/o/whole/compose",
		`{"sourceObjects":[{"name":"part-a"},{"name":"absent"}]}`)
	if rec.Code != 404 {
		t.Fatalf("a missing source gave %d, want 404: %s", rec.Code, rec.Body)
	}
	rec, _ = call(t, s, http.MethodGet, "/storage/v1/b/demo/o/whole?alt=media", "")
	if rec.Body.String() != "[a][b]" {
		t.Errorf("the destination was changed by a failed compose: %q", rec.Body.String())
	}
}

// An EMPTY source list is refused. The tempting reading -- "compose
// nothing into an empty object" -- would silently replace the
// destination with nothing, which is destructive and which nobody asks
// for on purpose.
func TestComposeRefusesAnEmptyOrOversizedSourceList(t *testing.T) {
	s := composeServer(t)
	rec, _ := call(t, s, http.MethodPost, "/storage/v1/b/demo/o/none/compose",
		`{"sourceObjects":[]}`)
	if rec.Code != 400 {
		t.Errorf("an empty source list gave %d, want 400", rec.Code)
	}

	body := `{"sourceObjects":[`
	for i := 0; i < 33; i++ {
		if i > 0 {
			body += ","
		}
		body += `{"name":"part-a"}`
	}
	body += `]}`
	rec, _ = call(t, s, http.MethodPost, "/storage/v1/b/demo/o/many/compose", body)
	if rec.Code != 400 {
		t.Errorf("33 sources gave %d, want 400", rec.Code)
	}
}

// A precondition is HONOURED rather than ignored: it is how a client
// says "only if this is still the slice I uploaded", and ignoring it
// would compose a slice somebody has since replaced.
func TestComposeHonoursASourcePrecondition(t *testing.T) {
	s := composeServer(t)
	meta := must(t, s, http.MethodGet, "/storage/v1/b/demo/o/part-a", "")
	gen := meta["generation"]

	// The real generation: allowed.
	rec, _ := call(t, s, http.MethodPost, "/storage/v1/b/demo/o/ok/compose",
		`{"sourceObjects":[{"name":"part-a","objectPreconditions":{"ifGenerationMatch":"`+
			str(gen)+`"}}]}`)
	if rec.Code != 200 {
		t.Fatalf("a matching precondition was refused: %d %s", rec.Code, rec.Body)
	}

	// A different one: 412, which is what a client reads as "somebody
	// else changed it".
	rec, _ = call(t, s, http.MethodPost, "/storage/v1/b/demo/o/bad/compose",
		`{"sourceObjects":[{"name":"part-a","objectPreconditions":{"ifGenerationMatch":"9999"}}]}`)
	if rec.Code != 412 {
		t.Errorf("a failed precondition gave %d, want 412: %s", rec.Code, rec.Body)
	}

	// A JSON NUMBER must mean the same thing as the string: GCP writes
	// numbers as strings, but a hand-written client sends real ones.
	rec, _ = call(t, s, http.MethodPost, "/storage/v1/b/demo/o/num/compose",
		`{"sourceObjects":[{"name":"part-a","objectPreconditions":{"ifGenerationMatch":`+
			str(gen)+`}}]}`)
	if rec.Code != 200 {
		t.Errorf("a matching numeric precondition was refused: %d %s", rec.Code, rec.Body)
	}
	// And the FAILING numeric case is the one with teeth. Asserting only
	// that a matching number succeeds cannot tell "understood and
	// matched" from "not understood, so skipped" -- an injection making
	// numbers unreadable left the first assertion green, because an
	// unreadable precondition reads as no precondition at all.
	rec, _ = call(t, s, http.MethodPost, "/storage/v1/b/demo/o/numbad/compose",
		`{"sourceObjects":[{"name":"part-a","objectPreconditions":{"ifGenerationMatch":9999}}]}`)
	if rec.Code != 412 {
		t.Errorf("a failing numeric precondition gave %d, want 412: %s", rec.Code, rec.Body)
	}
}

// A source that is itself COMPOSITE contributes its components, not one
// -- which is what makes the component ceiling a ceiling in real GCS.
func TestComponentsAccumulateThroughNestedCompositions(t *testing.T) {
	s := composeServer(t)
	must(t, s, http.MethodPost, "/storage/v1/b/demo/o/first/compose",
		`{"sourceObjects":[{"name":"part-a"},{"name":"part-b"}]}`)
	doc := must(t, s, http.MethodPost, "/storage/v1/b/demo/o/second/compose",
		`{"sourceObjects":[{"name":"first"},{"name":"part-c"}]}`)
	// 2 from `first`, 1 from `part-c`.
	if doc["componentCount"] != 3.0 {
		t.Errorf("componentCount = %v, want 3", doc["componentCount"])
	}
}

// The destination's own metadata survives. A composed object with no
// contentType is served as a download rather than as what it is.
func TestComposeKeepsTheDestinationMetadata(t *testing.T) {
	s := composeServer(t)
	doc := must(t, s, http.MethodPost, "/storage/v1/b/demo/o/typed/compose",
		`{"destination":{"contentType":"text/plain","metadata":{"owner":"me"}},`+
			`"sourceObjects":[{"name":"part-a"}]}`)
	if doc["contentType"] != "text/plain" {
		t.Errorf("contentType = %v", doc["contentType"])
	}
	md, _ := doc["metadata"].(map[string]any)
	if md == nil || md["owner"] != "me" {
		t.Errorf("the destination's metadata was dropped: %v", doc["metadata"])
	}
}

// `compose` is a VERB, and an object name may contain slashes, so
// `.../o/dest/compose` is ambiguous on its face. The ESCAPED path
// settles it, as it does in real GCS: an object name is URL-encoded into
// one segment, so a client addressing `dest/compose` sends
// `dest%2Fcompose` while the verb arrives as its own literal segment.
func TestComposeIsToldApartFromAnObjectNamedCompose(t *testing.T) {
	s := composeServer(t)

	// The ENCODED form is an object name, not the verb -- so it reaches
	// the ordinary object path, which refuses a POST.
	req := httptest.NewRequest(http.MethodPost,
		"/storage/v1/b/demo/o/dest%2Fcompose", nil)
	req.Header.Set("Authorization", "Bearer nimbus")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	// The MESSAGE is what pins this, not the status. Reading the decoded
	// path instead would treat it as the verb and refuse it for having no
	// sources -- also a 400, so a status-only assertion passes either
	// way and proves nothing. It has to reach the ordinary object path.
	if !strings.Contains(rec.Body.String(), "not an upload") {
		t.Errorf("an object named dest/compose did not reach the object path: %d %s",
			rec.Code, rec.Body)
	}

	// And composing INTO an object whose own name ends in /compose works,
	// which is the other half of the same distinction.
	req = httptest.NewRequest(http.MethodPost,
		"/storage/v1/b/demo/o/x%2Fcompose/compose",
		strings.NewReader(`{"sourceObjects":[{"name":"part-a"}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer nimbus")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("composing into x/compose: %d %s", rec.Code, rec.Body)
	}
	doc := must(t, s, http.MethodGet, "/storage/v1/b/demo/o/x%2Fcompose", "")
	if doc["name"] != "x/compose" {
		t.Errorf("the destination is named %v", doc["name"])
	}
}

// A GET is never the verb, whatever the path looks like.
func TestComposeNeedsAPost(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/storage/v1/b/demo/o/dest/compose", nil)
	if p, _ := objectPathOf(req); p.verb != "" {
		t.Error("a GET was read as a compose")
	}
}
