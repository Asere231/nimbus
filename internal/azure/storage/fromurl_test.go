package storage

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Copies from another account and the five From-URL operations, all 400 until
// 2026-12-19 (measured with azure-storage-blob 12.31.1).

const otherHost = "https://stother.blob.storage.nimbus.localhost:4701"

// twoAccounts is the destination "stnimbus" with container docs, and "stother"
// holding docs/src.txt in a private container.
func twoAccounts(t *testing.T) (h *Handler, dst, src *Account) {
	t.Helper()
	h, dst = sasFixtureStore(t)
	h.Suffix = "storage.nimbus.localhost:4701"
	src = h.store.CreateAccount("stother")
	src.CreateContainer("docs", nil, "")
	src.Container("docs").PutBlob(&Blob{Name: "src.txt", Content: []byte("0123456789"), BlobType: "BlockBlob",
		ContentType: "text/plain", Metadata: map[string]string{"owner": "b"}, Tags: map[string]string{"k": "v"}, AccessTier: "Cool"})
	return h, dst, src
}

func srcSAS(t *testing.T, a *Account, perms string) string {
	t.Helper()
	return sasQuery(t, a, &sasToken{perms: perms, expiry: sasFar, resource: "c"}, sasService, "docs", "")
}

// keyed sends a PUT signed with the destination account's own key.
func keyed(t *testing.T, h *Handler, dst *Account, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, target, strings.NewReader(body))
	req.Host = "stnimbus.blob.storage.nimbus.localhost:4701"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	sig, err := Sign(dst.Keys[0], StringToSign(req, dst.Name, ServiceBlob, false))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "SharedKey "+dst.Name+":"+sig)
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: dst.Name, Service: ServiceBlob})
	if h.copyStep == nil { // nil unless a test holds its copies
		h.WaitCopies(context.Background())
	}
	return rec
}

// the six operations that read a source, on blobs of the right type.
var fromURLOps = []struct {
	name, target string
	hdr          map[string]string
	ok           int
	own          bool // the request's own key opens a same-account source
}{
	{"Copy Blob", "/docs/new", nil, 202, true},
	{"Copy Blob From URL", "/docs/new", map[string]string{"x-ms-requires-sync": "true"}, 202, true},
	{"Put Blob From URL", "/docs/new", map[string]string{"x-ms-blob-type": "BlockBlob"}, 201, false},
	{"Put Block From URL", "/docs/new?comp=block&blockid=YQ==", nil, 201, false},
	{"Put Page From URL", "/docs/page?comp=page", map[string]string{"x-ms-range": "bytes=0-511", "x-ms-page-write": "update", "x-ms-source-range": "bytes=0-511"}, 201, false},
	{"Append Block From URL", "/docs/log?comp=appendblock", nil, 201, false},
}

func withTargets(dst *Account) {
	dst.Container("docs").PutBlob(&Blob{Name: "page", BlobType: "PageBlob", Content: make([]byte, 1024)})
	dst.Container("docs").PutBlob(&Blob{Name: "log", BlobType: "AppendBlob", Content: []byte("old-")})
}

func merged(a map[string]string, kv ...string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

// A source in another account needs its own credential: the destination's key
// opens nothing there. In the SAME account the two copies accept the key and
// the other four, whose pages have no such row, do not.
func TestWhoMayReadACopySource(t *testing.T) {
	for _, op := range fromURLOps {
		h, dst, src := twoAccounts(t)
		withTargets(dst)
		big := bytes.Repeat([]byte("x"), 1024)
		src.Container("docs").PutBlob(&Blob{Name: "b", Content: big, BlobType: "BlockBlob"})
		dst.Container("docs").PutBlob(&Blob{Name: "b", Content: big, BlobType: "BlockBlob"})
		for _, c := range []struct {
			why, url string
			want     int
		}{
			{"another account, no credential", otherHost + "/docs/b", 403},
			{"another account, a SAS that cannot read", otherHost + "/docs/b?" + srcSAS(t, src, "w"), 403},
			{"another account, the DESTINATION's SAS", otherHost + "/docs/b?" + srcSAS(t, dst, "r"), 403},
			{"another account, its own SAS", otherHost + "/docs/b?" + srcSAS(t, src, "r"), op.ok},
			{"another account, absent blob", otherHost + "/docs/none?" + srcSAS(t, src, "r"), 404},
			{"no such account", "https://stnone.blob.storage.nimbus.localhost:4701/docs/b", 404},
			{"outside Nimbus", "https://stother.blob.core.windows.net/docs/b", 400},
			{"same account, only the key", copyHost + "/docs/b", map[bool]int{true: op.ok, false: 403}[op.own]},
			{"same account, a SAS", copyHost + "/docs/b?" + srcSAS(t, dst, "r"), op.ok},
		} {
			rec := keyed(t, h, dst, op.target, "", merged(op.hdr, copySourceHeader, c.url))
			if rec.Code != c.want {
				t.Errorf("%s, %s = %d %s, want %d", op.name, c.why, rec.Code, rec.Body, c.want)
			}
		}
		src.Container("docs").SetAccess("blob", nil)
		if rec := keyed(t, h, dst, op.target, "", merged(op.hdr, copySourceHeader, otherHost+"/docs/b")); rec.Code != op.ok {
			t.Errorf("%s, public source = %d %s, want %d", op.name, rec.Code, rec.Body, op.ok)
		}
	}
}

// x-ms-copy-source-authorization is judged as the source's own bearer token,
// at the SOURCE account.
func TestASourceBearerTokenIsJudgedAtTheSource(t *testing.T) {
	h, dst, _ := twoAccounts(t)
	var asked RBACRequest
	allow := true
	h.Authorize = func(r RBACRequest) (bool, string) { asked = r; return allow, "no role" }
	h.Bearer = func(r *http.Request, account, _ string) string {
		if r.Header.Get("Authorization") != "Bearer good" {
			return "not a token for " + account
		}
		return ""
	}
	call := func(auth string) *httptest.ResponseRecorder {
		return keyed(t, h, dst, "/docs/new", "", map[string]string{"x-ms-blob-type": "BlockBlob",
			copySourceHeader: otherHost + "/docs/src.txt", copySourceAuthHeader: auth})
	}
	if rec := call("Bearer good"); rec.Code != 201 {
		t.Fatalf("with a good token = %d %s", rec.Code, rec.Body)
	}
	if asked.Account != "stother" || asked.Container != "docs" || !strings.HasSuffix(asked.Action, "/blobs/read") {
		t.Errorf("the role question was %+v, want blobs/read at docs in stother", asked)
	}
	allow = false
	for _, auth := range []string{"Bearer good", "Bearer bad", "SharedKey stother:x"} {
		if rec := call(auth); rec.Code != 403 || errorCode(rec.Body.String()) != "CannotVerifyCopySource" {
			t.Errorf("%s without a role = %d %s, want 403", auth, rec.Code, rec.Body)
		}
	}
	allow = true
	if rec := call("Bearer bad"); rec.Code != 403 {
		t.Errorf("a token that is not one = %d, want 403", rec.Code)
	}
	if rec := call("SharedKey stother:x"); rec.Code != 403 || !strings.Contains(rec.Body.String(), "must be a Bearer token") {
		t.Errorf("another scheme = %d %s", rec.Code, rec.Body)
	}
	// The request's OWN token opens a source in its account and, having no
	// row in Microsoft's table, none in another.
	for source, want := range map[string]int{copyHost + "/docs/mine": 202, otherHost + "/docs/src.txt": 403} {
		dst.Container("docs").PutBlob(&Blob{Name: "mine", Content: []byte("m")})
		req := httptest.NewRequest(http.MethodPut, "/docs/new", nil)
		req.Header.Set("Authorization", "Bearer good")
		req.Header.Set(copySourceHeader, source)
		rec := httptest.NewRecorder()
		h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
		if rec.Code != want {
			t.Errorf("own token, source %s = %d %s, want %d", source, rec.Code, rec.Body, want)
		}
	}
}

func TestPutBlobFromURLTakesPropertiesAndNotTags(t *testing.T) {
	h, dst, src := twoAccounts(t)
	from := otherHost + "/docs/src.txt?" + srcSAS(t, src, "rt")
	put := func(name string, kv ...string) *Blob {
		t.Helper()
		rec := keyed(t, h, dst, "/docs/"+name, "", merged(map[string]string{"x-ms-blob-type": "BlockBlob", copySourceHeader: from}, kv...))
		if rec.Code != 201 {
			t.Fatalf("%s = %d %s", name, rec.Code, rec.Body)
		}
		return dst.Container("docs").Blob(name)
	}
	b := put("plain")
	if string(b.Content) != "0123456789" || b.ContentType != "text/plain" || b.Metadata["owner"] != "b" || len(b.Tags) != 0 || b.AccessTier != "" {
		t.Errorf("default = %+v", b)
	}
	b = put("asked", "x-ms-meta-mine", "1", "x-ms-blob-content-type", "a/b", "x-ms-access-tier", "Cold", "x-ms-tags", "t=1")
	if b.ContentType != "a/b" || b.Metadata["owner"] != "" || b.Metadata["mine"] != "1" || b.Tags["t"] != "1" || b.AccessTier != "Cold" {
		t.Errorf("with its own = %+v", b)
	}
	if b = put("bare", "x-ms-copy-source-blob-properties", "false"); b.ContentType != "" {
		t.Errorf("properties=false kept %q", b.ContentType)
	}
	if b = put("tagged", tagOptionHeader, "COPY"); b.Tags["k"] != "v" {
		t.Errorf("tag option COPY gave %v", b.Tags)
	}
	src.Container("docs").Blob("src.txt").Content[0] = 'X'
	if c := dst.Container("docs").Blob("plain").Content; c[0] != '0' {
		t.Error("the copy shares its bytes with the source")
	}
}

func TestTheTagOption(t *testing.T) {
	h, dst, src := twoAccounts(t)
	sync := map[string]string{"x-ms-requires-sync": "true"}
	for _, c := range []struct {
		why  string
		sas  string
		hdr  map[string]string
		want int
	}{
		{"COPY with leave to read tags", "rt", merged(sync, tagOptionHeader, "COPY"), 202},
		{"COPY without it", "r", merged(sync, tagOptionHeader, "COPY"), 403},
		{"COPY and x-ms-tags", "rt", merged(sync, tagOptionHeader, "COPY", "x-ms-tags", "a=b"), 409},
		{"case matters", "rt", merged(sync, tagOptionHeader, "copy"), 400},
		{"REPLACE", "r", merged(sync, tagOptionHeader, "REPLACE"), 202},
	} {
		dst.Container("docs").DeleteBlob("new")
		rec := keyed(t, h, dst, "/docs/new", "", merged(c.hdr, copySourceHeader, otherHost+"/docs/src.txt?"+srcSAS(t, src, c.sas)))
		if rec.Code != c.want {
			t.Errorf("%s = %d %s, want %d", c.why, rec.Code, rec.Body, c.want)
		}
		b := dst.Container("docs").Blob("new")
		if (b != nil) != (c.want == 202) {
			t.Errorf("%s: destination exists = %v", c.why, b != nil)
		}
		if b != nil && (b.Tags["k"] == "v") != (c.hdr[tagOptionHeader] == "COPY") {
			t.Errorf("%s: tags %v", c.why, b.Tags)
		}
	}
}

func TestCopyBlobFromURLIsForBlockBlobs(t *testing.T) {
	h, dst, src := twoAccounts(t)
	withTargets(dst)
	src.Container("docs").PutBlob(&Blob{Name: "log", BlobType: "AppendBlob", Content: []byte("x")})
	src.Container("docs").PutBlob(&Blob{Name: "huge", BlobType: "BlockBlob", Content: make([]byte, copyFromURLMax+1)})
	sas := "?" + srcSAS(t, src, "r")
	for _, c := range []struct {
		target, source, code string
	}{
		{"/docs/new", "/docs/log", "InvalidSourceBlobType"},
		{"/docs/log", "/docs/src.txt", "InvalidBlobType"},
		{"/docs/new", "/docs/huge", "CopySourceTooLarge"},
	} {
		rec := keyed(t, h, dst, c.target, "", map[string]string{"x-ms-requires-sync": "true", copySourceHeader: otherHost + c.source + sas})
		if rec.Code != 409 || errorCode(rec.Body.String()) != c.code {
			t.Errorf("%s from %s = %d %s, want 409 %s", c.target, c.source, rec.Code, rec.Body, c.code)
		}
	}
	// Copy Blob has no such limits.
	if rec := keyed(t, h, dst, "/docs/new", "", map[string]string{copySourceHeader: otherHost + "/docs/log" + sas}); rec.Code != 202 {
		t.Errorf("Copy Blob of an append blob = %d %s", rec.Code, rec.Body)
	}
	if b := dst.Container("docs").Blob("new"); b == nil || b.BlobType != "AppendBlob" {
		t.Errorf("Copy Blob made %+v", b)
	}
}

func TestBlocksPagesAndAppendsFromURL(t *testing.T) {
	h, dst, src := twoAccounts(t)
	withTargets(dst)
	page := bytes.Repeat([]byte("p"), 512)
	src.Container("docs").PutBlob(&Blob{Name: "disk", BlobType: "PageBlob", Content: append(make([]byte, 512), page...)})
	sas := "?" + srcSAS(t, src, "r")
	txt, disk := otherHost+"/docs/src.txt"+sas, otherHost+"/docs/disk"+sas
	docs := dst.Container("docs")

	if rec := keyed(t, h, dst, "/docs/new?comp=block&blockid=YQ==", "", map[string]string{copySourceHeader: txt, "x-ms-source-range": "bytes=2-4"}); rec.Code != 201 {
		t.Fatalf("block = %d %s", rec.Code, rec.Body)
	}
	keyed(t, h, dst, "/docs/new?comp=blocklist", "<BlockList><Latest>YQ==</Latest></BlockList>", nil)
	if b := docs.Blob("new"); b == nil || string(b.Content) != "234" {
		t.Errorf("committed %v, want 234", b)
	}
	rec := keyed(t, h, dst, "/docs/log?comp=appendblock", "", map[string]string{copySourceHeader: txt, "x-ms-source-range": "bytes=8-"})
	if rec.Code != 201 || string(docs.Blob("log").Content) != "old-89" || rec.Header().Get("x-ms-blob-append-offset") != "4" {
		t.Errorf("append = %d, %q at %s", rec.Code, docs.Blob("log").Content, rec.Header().Get("x-ms-blob-append-offset"))
	}
	pageHdr := map[string]string{copySourceHeader: disk, "x-ms-page-write": "update", "x-ms-range": "bytes=0-511"}
	if rec := keyed(t, h, dst, "/docs/page?comp=page", "", merged(pageHdr, "x-ms-source-range", "bytes=512-1023")); rec.Code != 201 {
		t.Fatalf("page = %d %s", rec.Code, rec.Body)
	}
	if b := docs.Blob("page"); !bytes.Equal(b.Content[:512], page) || len(b.PageRanges()) != 1 {
		t.Errorf("page content or ranges wrong: %v", b.PageRanges())
	}
	for _, c := range []struct {
		why string
		hdr map[string]string
		n   int
	}{
		{"no source range", pageHdr, 400},
		{"open source range", merged(pageHdr, "x-ms-source-range", "bytes=512-"), 416},
		{"past the source", merged(pageHdr, "x-ms-source-range", "bytes=512-1535"), 416},
		{"range lengths differ", merged(pageHdr, "x-ms-source-range", "bytes=0-1023"), 400},
	} {
		if rec := keyed(t, h, dst, "/docs/page?comp=page", "", c.hdr); rec.Code != c.n {
			t.Errorf("%s = %d %s, want %d", c.why, rec.Code, rec.Body, c.n)
		}
	}
	if rec := keyed(t, h, dst, "/docs/page?comp=page", "", pageHdr); errorCode(rec.Body.String()) != "MissingRequiredHeader" {
		t.Errorf("no source range is refused for another reason: %s", rec.Body)
	}
	// A body beside a source.
	for _, op := range fromURLOps[2:] {
		if rec := keyed(t, h, dst, op.target, "body", merged(op.hdr, copySourceHeader, disk)); rec.Code != 400 {
			t.Errorf("%s with a body = %d %s, want 400", op.name, rec.Code, rec.Body)
		}
	}
}

// The value is from azure-storage-extensions, Microsoft's own implementation.
func TestStorageCRC64IsMicrosofts(t *testing.T) {
	if got, want := crc64Header([]byte("123456789")), base64.StdEncoding.EncodeToString([]byte{0x88, 0x98, 0x79, 0x0a, 0x86, 0x14, 0x8b, 0xae}); got != want {
		t.Errorf("crc64 = %s, want %s", got, want)
	}
}

func TestTheSourceHashIsCheckedAndReported(t *testing.T) {
	sum := md5.Sum([]byte("0123456789"))
	good, crc := base64.StdEncoding.EncodeToString(sum[:]), crc64Header([]byte("0123456789"))
	for _, op := range fromURLOps[1:] {
		if strings.Contains(op.target, "comp=page") {
			continue // needs an aligned source; the same check
		}
		h, dst, src := twoAccounts(t)
		withTargets(dst)
		hdr := merged(op.hdr, copySourceHeader, otherHost+"/docs/src.txt?"+srcSAS(t, src, "r"))
		for _, c := range []struct {
			kv   []string
			code string
		}{
			{[]string{sourceMD5Header, "AAAA"}, "Md5Mismatch"},
			{[]string{sourceCRCHeader, "AAAA"}, "Crc64Mismatch"},
			{[]string{sourceMD5Header, good, sourceCRCHeader, crc}, "InvalidHeaderValue"},
		} {
			rec := keyed(t, h, dst, op.target, "", merged(hdr, c.kv...))
			if rec.Code != 400 || errorCode(rec.Body.String()) != c.code {
				t.Errorf("%s %v = %d %s, want 400 %s", op.name, c.kv, rec.Code, rec.Body, c.code)
			}
		}
		if dst.Container("docs").Blob("new") != nil || string(dst.Container("docs").Blob("log").Content) != "old-" {
			t.Errorf("%s wrote something it refused", op.name)
		}
		if rec := keyed(t, h, dst, op.target, "", merged(hdr, sourceMD5Header, good)); rec.Code != op.ok || rec.Header().Get("Content-MD5") != good {
			t.Errorf("%s with the right MD5 = %d, Content-MD5 %q", op.name, rec.Code, rec.Header().Get("Content-MD5"))
		}
		if rec := keyed(t, h, dst, op.target, "", hdr); rec.Header().Get("x-ms-content-crc64") != crc {
			t.Errorf("%s reports crc64 %q, want %q", op.name, rec.Header().Get("x-ms-content-crc64"), crc)
		}
	}
}

func TestFromURLSizeLimits(t *testing.T) {
	h, dst, src := twoAccounts(t)
	withTargets(dst)
	src.Container("docs").PutBlob(&Blob{Name: "big", BlobType: "BlockBlob", Content: make([]byte, appendURLMax+1)})
	from := map[string]string{copySourceHeader: otherHost + "/docs/big?" + srcSAS(t, src, "r")}
	for _, c := range []struct {
		target, version, rng string
		want                 int
	}{
		{"/docs/new?comp=block&blockid=YQ==", "2025-05-05", "", 413},
		{"/docs/log?comp=appendblock", "2025-05-05", "", 413},
		{"/docs/log?comp=appendblock", "2021-12-02", "bytes=0-4194304", 413},
		{"/docs/log?comp=appendblock", "2022-11-02", "bytes=0-4194304", 201},
		{"/docs/page?comp=page", "2025-05-05", "bytes=0-4194815", 413},
	} {
		hdr := merged(from, "x-ms-version", c.version, "x-ms-range", "bytes=0-511")
		if c.rng != "" {
			hdr["x-ms-source-range"] = c.rng
		}
		if rec := keyed(t, h, dst, c.target, "", hdr); rec.Code != c.want {
			t.Errorf("%s %s %s = %d %s, want %d", c.target, c.version, c.rng, rec.Code, rec.Body, c.want)
		}
	}
	if withinCopyLimit(httptest.NewRecorder(), putBlobURLMax, putBlobURLMax) != true ||
		withinCopyLimit(httptest.NewRecorder(), putBlobURLMax+1, putBlobURLMax) != false {
		t.Error("the Put Blob From URL limit is not inclusive")
	}
}

// The source conditions are judged for all of them.
func TestEveryFromURLOperationJudgesTheSourceConditions(t *testing.T) {
	for _, op := range fromURLOps {
		h, dst, src := twoAccounts(t)
		withTargets(dst)
		rec := keyed(t, h, dst, op.target, "", merged(op.hdr, copySourceHeader, otherHost+"/docs/src.txt?"+srcSAS(t, src, "r"),
			"x-ms-source-if-match", `"0x1"`))
		if rec.Code != 412 {
			t.Errorf("%s = %d %s, want 412", op.name, rec.Code, rec.Body)
		}
	}
}
