package storage

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// x-ms-tags is honoured by the operations Microsoft lists it for, not only by
// Copy Blob.
//
// Measured on Windows against a live server on 2026-12-16, before this
// existed: a hand-made `PUT /docs/t4.txt` carrying
// `x-ms-tags: dept=eng&tier=gold` with a `sp=rwt` SAS answered 201, and
// `GET ?comp=tags` then returned an EMPTY TagSet. `az storage blob upload
// --tags dept=eng tier=gold` exited 0 the same way, making exactly one
// request (`PUT /docs/t3.txt` -> 201, no ?comp=tags call), and the tags were
// likewise absent. Put Block List behaved identically: 201, no tags. The tag
// STORE was never the problem -- `PUT ?comp=tags` answered 204 and the tags
// round-tripped -- so this was the accepted-and-inert shape: a client whose
// own configuration asked for tags is told the write succeeded and gets none.
//
// Microsoft's pages, read 2026-12-16, list x-ms-tags for five operations:
// Put Blob ("Optional. Sets the given query-string encoded tags on the blob.
// ... Supported in version 2019-12-12 and later."), Put Block List, Put Blob
// From URL, Copy Blob and Copy Blob From URL. It is NOT listed for Append
// Block, nor for Set Blob Tags itself, which takes an XML body instead. Of
// those five, Nimbus serves Put Blob, Put Block List and Copy Blob; the two
// From URL operations are refused BY NAME in refuseCopyCousin, so they
// cannot silently drop anything.

// tagsOf reads a blob's tags back through the wire rather than off the
// struct, so the test fails if they are stored somewhere the read path
// cannot see -- which is the half that makes them useful to a client.
func tagsOf(t *testing.T, h *Handler, name string) string {
	t.Helper()
	rec := condCall(t, h, http.MethodGet, "/docs/"+name, "comp=tags", "", nil)
	if rec.Code != 200 {
		t.Fatalf("get blob tags on %s = %d: %s", name, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestPutBlobHonoursXMsTags(t *testing.T) {
	h, _ := newCondHandler(t)

	rec := condCall(t, h, http.MethodPut, "/docs/tagged", "", "bytes", map[string]string{
		"x-ms-blob-type": "BlockBlob",
		"x-ms-tags":      "dept=eng&tier=gold&note=x+y",
	})
	if rec.Code != 201 {
		t.Fatalf("put blob with x-ms-tags = %d, want 201: %s", rec.Code, rec.Body)
	}
	b := blobNow(h, "tagged")
	if b == nil {
		t.Fatal("the blob was not written at all")
	}
	if b.Tags["dept"] != "eng" || b.Tags["tier"] != "gold" {
		t.Errorf("x-ms-tags did not land: %v", b.Tags)
	}
	// A `+` is a SPACE in a query string, which is the whole reason the
	// header has its own parser rather than being split on & and =.
	if b.Tags["note"] != "x y" {
		t.Errorf("the query-string encoding was not decoded: %q", b.Tags["note"])
	}
	// The bytes still arrived, so this is about what the write carries
	// rather than whether it happened.
	if string(b.Content) != "bytes" {
		t.Errorf("the blob's content = %q, want %q", b.Content, "bytes")
	}

	body := tagsOf(t, h, "tagged")
	for _, want := range []string{"<Key>dept</Key>", "<Value>eng</Value>"} {
		if !strings.Contains(body, want) {
			t.Errorf("get blob tags is missing %s: %s", want, body)
		}
	}

	// x-ms-tag-count is reported on a read, as it is for tags set the
	// other way, or a client cannot tell a tagged blob from an untagged
	// one without a second call.
	head := condCall(t, h, http.MethodHead, "/docs/tagged", "", "", nil)
	if got := head.Header().Get("x-ms-tag-count"); got != "3" {
		t.Errorf("x-ms-tag-count = %q, want %q", got, "3")
	}
}

func TestPutBlobRefusesABadXMsTagsAndWritesNothing(t *testing.T) {
	h, _ := newCondHandler(t)

	rec := condCall(t, h, http.MethodPut, "/docs/bad", "", "bytes", map[string]string{
		"x-ms-blob-type": "BlockBlob",
		"x-ms-tags":      "bad%21key=v",
	})
	if rec.Code != 400 {
		t.Fatalf("a disallowed character in x-ms-tags = %d, want 400: %s", rec.Code, rec.Body)
	}
	// The REFUSAL has to come before the write. A 400 beside a stored blob
	// would be the worst of both: the client is told its tags were refused
	// and the untagged bytes are live anyway.
	if blobNow(h, "bad") != nil {
		t.Error("a refused put wrote the blob anyway")
	}
}

func TestPutBlockListHonoursXMsTags(t *testing.T) {
	h, _ := newCondHandler(t)
	const id = "YmxvY2stMDAwMDAwMQ==" // base64("block-0000001")

	rec := condCall(t, h, http.MethodPut, "/docs/fromblocks", "comp=block&blockid="+id, "chunk", nil)
	if rec.Code != 201 {
		t.Fatalf("put block = %d, want 201: %s", rec.Code, rec.Body)
	}
	list := "<?xml version=\"1.0\" encoding=\"utf-8\"?><BlockList><Latest>" + id + "</Latest></BlockList>"
	rec = condCall(t, h, http.MethodPut, "/docs/fromblocks", "comp=blocklist", list, map[string]string{
		"x-ms-tags": "dept=eng",
	})
	if rec.Code != 201 {
		t.Fatalf("put block list with x-ms-tags = %d, want 201: %s", rec.Code, rec.Body)
	}
	b := blobNow(h, "fromblocks")
	if b == nil {
		t.Fatal("the blob was not committed")
	}
	if b.Tags["dept"] != "eng" {
		t.Errorf("x-ms-tags did not land on a block-committed blob: %v", b.Tags)
	}
	if string(b.Content) != "chunk" {
		t.Errorf("the commit did not carry the bytes: %q", b.Content)
	}
}

func TestPutBlockListRefusesABadXMsTagsAndCommitsNothing(t *testing.T) {
	h, _ := newCondHandler(t)
	const id = "YmxvY2stMDAwMDAwMQ==" // base64("block-0000001")

	condCall(t, h, http.MethodPut, "/docs/uncommitted", "comp=block&blockid="+id, "chunk", nil)
	list := "<?xml version=\"1.0\" encoding=\"utf-8\"?><BlockList><Latest>" + id + "</Latest></BlockList>"
	rec := condCall(t, h, http.MethodPut, "/docs/uncommitted", "comp=blocklist", list, map[string]string{
		"x-ms-tags": "bad%21key=v",
	})
	if rec.Code != 400 {
		t.Fatalf("a disallowed character in x-ms-tags = %d, want 400: %s", rec.Code, rec.Body)
	}
	// The blocks must still be UNCOMMITTED: a commit that happened and
	// then reported 400 leaves bytes a client believes it did not write.
	b := blobNow(h, "uncommitted")
	if b != nil && len(b.Content) > 0 {
		t.Errorf("a refused commit wrote the content anyway: %q", b.Content)
	}
}

// sasDoWithHeaders is sasDo plus request headers, which the SAS rule below is
// decided from.
func sasDoWithHeaders(h *Handler, method, path, query, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path+"?"+query, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	return rec
}

// A write that SETS tags needs the tags permission on top of its own letter.
//
// Microsoft's Put Blob page, Authorization section, read 2026-12-16: "If a
// request specifies tags with the `x-ms-tags` request header, the caller must
// meet the authorization requirements of the Set Blob Tags operation." Set
// Blob Tags requires the Tags (t) permission. Put Block List, Copy Blob and
// Copy Blob From URL carry the same sentence.
//
// So this is the x-ms-if-tags rule's twin and is decided the same way, from
// the REQUEST rather than from the operation: a token holding `w` may write a
// blob and may not write one WITH tags. Without it, `t` would be required to
// set tags through ?comp=tags and not required to set the same tags through
// the upload beside it, which makes the permission decorative.
func TestSettingTagsOnAWriteNeedsTheTagsPermission(t *testing.T) {
	for _, tc := range []struct {
		name, perms string
		headers     map[string]string
		want        int
	}{
		{"w alone cannot set tags on a put", "w",
			map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-tags": "dept=eng"}, 403},
		{"wt can", "wt",
			map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-tags": "dept=eng"}, 201},
		{"w alone is still enough with no tags", "w",
			map[string]string{"x-ms-blob-type": "BlockBlob"}, 201},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := sasFixtureStore(t)
			q := sasQuery(t, a, &sasToken{perms: tc.perms, expiry: sasFar, resource: "b"},
				sasService, "docs", "fresh.txt")
			rec := sasDoWithHeaders(h, http.MethodPut, "/docs/fresh.txt", q, "bytes", tc.headers)
			if rec.Code != tc.want {
				t.Fatalf("sp=%s = %d, want %d: %s", tc.perms, rec.Code, tc.want, rec.Body)
			}
			if tc.want == 403 && !strings.Contains(rec.Body.String(), "t") {
				t.Errorf("the refusal does not name the permission: %s", rec.Body)
			}
		})
	}
}
