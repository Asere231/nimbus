package storage

import (
	"encoding/xml"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The File service. The requests are the ones azure-storage-file-share 12.27.1,
// az 2.90.0 and azurerm 4.81.0 send; the rules are Microsoft's File service REST
// pages, read 2026-12-19.

type filesT struct {
	t *testing.T
	h *Handler
	a *Account
}

// newFiles is an account with an empty share "data".
func newFiles(t *testing.T) filesT {
	t.Helper()
	store := NewStore()
	f := filesT{t, NewHandler(store), store.CreateAccount("stfiles")}
	f.h.Suffix = "storage.nimbus.localhost:4701"
	f.ok(201, "PUT", "/data?restype=share", "")
	return f
}

func (f filesT) do(method, target, body string, kv ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	return ask(f.t, f.h, f.a, ServiceFile, method, target, body, kv...)
}

// ok sends a request that must answer with this status.
func (f filesT) ok(code int, method, target, body string, kv ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	rec := f.do(method, target, body, kv...)
	wantStatus(f.t, method+" "+target, rec, code, "")
	return rec
}

// no sends one that must be refused with this code.
func (f filesT) no(code int, errCode, method, target, body string, kv ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	rec := f.do(method, target, body, kv...)
	wantStatus(f.t, method+" "+target, rec, code, errCode)
	return rec
}

// put makes a file the way every client does: its size first, then a range.
func (f filesT) put(path, content string, kv ...string) {
	f.t.Helper()
	f.ok(201, "PUT", path, "", append([]string{"x-ms-type", "file", "x-ms-content-length", itoa(len(content))}, kv...)...)
	if content != "" {
		f.write(path, 0, content)
	}
}

func (f filesT) write(path string, at int, content string, kv ...string) {
	f.t.Helper()
	f.ok(201, "PUT", path+"?comp=range", content, append([]string{"x-ms-write", "update",
		"x-ms-range", "bytes=" + itoa(at) + "-" + itoa(at+len(content)-1)}, kv...)...)
}

func (f filesT) body(path string, kv ...string) string {
	f.t.Helper()
	rec := f.do("GET", path, "", kv...)
	if rec.Code != 200 && rec.Code != 206 {
		f.t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func (f filesT) ranges(path string, kv ...string) (written, cleared []pageRange, next string) {
	f.t.Helper()
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	rec := f.ok(200, "GET", path+sep+"comp=rangelist", "", kv...)
	var doc rangesXML
	if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		f.t.Fatal(err)
	}
	return doc.Ranges, doc.Cleared, doc.Next
}

type listed struct {
	Names []string
	Next  string
	Raw   string
}

func (f filesT) list(target string, kv ...string) listed {
	f.t.Helper()
	rec := f.ok(200, "GET", target, "", kv...)
	var doc struct {
		Entries struct {
			All []struct {
				XMLName xml.Name
				Name    string
			} `xml:",any"`
		}
		Shares struct {
			Share []struct{ Name, Snapshot string }
		}
		NextMarker string
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		f.t.Fatalf("%v in %s", err, rec.Body)
	}
	out := listed{Next: doc.NextMarker, Raw: rec.Body.String()}
	for _, e := range doc.Entries.All {
		out.Names = append(out.Names, e.XMLName.Local[:1]+":"+e.Name)
	}
	for _, s := range doc.Shares.Share {
		n := s.Name
		if s.Snapshot != "" {
			n += "@"
		}
		out.Names = append(out.Names, n)
	}
	return out
}

func (f filesT) snap() string {
	f.t.Helper()
	return f.ok(201, "PUT", "/data?restype=share&comp=snapshot", "").Header().Get("x-ms-snapshot")
}

const dirQ = "?restype=directory"

// ---- shares ----

func TestAShareHasAQuotaATierAndMetadata(t *testing.T) {
	f := newFiles(t)
	f.no(409, "ShareAlreadyExists", "PUT", "/data?restype=share", "")
	f.ok(201, "PUT", "/two?restype=share", "", "x-ms-share-quota", "7", "x-ms-access-tier", "hot", "x-ms-meta-Team", "a")
	h := f.ok(200, "GET", "/two?restype=share", "").Header()
	same(t, "quota", h.Get("x-ms-share-quota"), "7")
	same(t, "tier", h.Get("x-ms-access-tier"), "Hot")
	same(t, "protocols", h.Get("x-ms-enabled-protocols"), "SMB")
	same(t, "metadata", h["x-ms-meta-team"], []string{"a"})
	if h.Get("x-ms-access-tier-change-time") == "" {
		t.Error("a tier that was set has no change time")
	}
	h = f.ok(200, "HEAD", "/data?restype=share", "").Header()
	same(t, "default quota", h.Get("x-ms-share-quota"), "5120")
	same(t, "default tier", h.Get("x-ms-access-tier"), "TransactionOptimized")
	same(t, "no change time", h.Get("x-ms-access-tier-change-time"), "")

	was := h.Get("ETag")
	f.ok(200, "PUT", "/data?restype=share&comp=properties", "", "x-ms-share-quota", "9")
	f.ok(200, "PUT", "/data?restype=share&comp=metadata", "", "x-ms-meta-k", "v")
	h = f.ok(200, "GET", "/data?restype=share", "").Header()
	same(t, "quota set", h.Get("x-ms-share-quota"), "9")
	same(t, "metadata set", h["x-ms-meta-k"], []string{"v"})
	if h.Get("ETag") == was {
		t.Error("the ETag did not change")
	}
	for _, q := range []string{"0", "102401", "x"} {
		f.no(400, "InvalidHeaderValue", "PUT", "/three?restype=share", "", "x-ms-share-quota", q)
	}
	f.no(400, "InvalidHeaderValue", "PUT", "/three?restype=share", "", "x-ms-access-tier", "Premium")
	f.no(404, "ShareNotFound", "GET", "/three?restype=share", "")
	for _, n := range []string{"ab", "Data", "a--b", "-ab", "ab-", "a_b"} {
		f.no(400, "InvalidResourceName", "PUT", "/"+n+"?restype=share", "")
	}
}

func TestAPremiumAccountHasOneShareTier(t *testing.T) {
	f := newFiles(t)
	f.h.AccountSettings = func(string) AccountSettings { return AccountSettings{Premium: true} }
	same(t, "tier", f.ok(200, "GET", "/data?restype=share", "").Header().Get("x-ms-access-tier"), "Premium")
	f.no(400, "InvalidHeaderValue", "PUT", "/two?restype=share", "", "x-ms-access-tier", "Hot")
}

func TestSharesAreListedInPages(t *testing.T) {
	f := newFiles(t)
	f.ok(201, "PUT", "/alpha?restype=share", "", "x-ms-meta-k", "v")
	f.ok(201, "PUT", "/data-two?restype=share", "")
	f.snap()
	f.snap()
	same(t, "all", f.list("/?comp=list").Names, []string{"alpha", "data", "data-two"})
	same(t, "prefix", f.list("/?comp=list&prefix=data").Names, []string{"data", "data-two"})
	all := f.list("/?comp=list&include=snapshots,metadata")
	same(t, "with snapshots", all.Names, []string{"alpha", "data@", "data@", "data", "data-two"})
	if !strings.Contains(all.Raw, "<Metadata><k>v</k></Metadata>") || !strings.Contains(all.Raw, "<Quota>5120</Quota>") {
		t.Errorf("listing = %s", all.Raw)
	}
	if strings.Contains(f.list("/?comp=list").Raw, "<Metadata>") {
		t.Error("metadata was listed without being asked for")
	}
	var got []string
	next := ""
	for i := 0; i < 5; i++ {
		page := f.list("/?comp=list&include=snapshots&maxresults=2&marker=" + next)
		got = append(got, page.Names...)
		if next = page.Next; next == "" {
			break
		}
		if len(page.Names) != 2 {
			t.Errorf("page = %v", page.Names)
		}
	}
	same(t, "paged", got, all.Names)
	f.no(400, "OutOfRangeQueryParameterValue", "GET", "/?comp=list&maxresults=0", "")
	f.no(400, "OutOfRangeInput", "GET", "/?comp=list&marker=!", "")
}

func TestTheQuotaStopsAShareGrowing(t *testing.T) {
	f := newFiles(t)
	const g = 1 << 30
	f.ok(200, "PUT", "/data?restype=share&comp=properties", "", "x-ms-share-quota", "1")
	size := func(n int) []string { return []string{"x-ms-type", "file", "x-ms-content-length", itoa(n)} }
	f.ok(201, "PUT", "/data/a", "", size(g-100)...)
	f.no(403, "ShareSizeLimitReached", "PUT", "/data/b", "", size(101)...)
	f.ok(201, "PUT", "/data/b", "", size(100)...)
	f.ok(201, "PUT", "/data/empty", "", size(0)...)
	f.no(403, "ShareSizeLimitReached", "PUT", "/data/b?comp=properties", "", "x-ms-content-length", "101")
	f.ok(201, "PUT", "/data/b", "", size(50)...) // replacing a file counts only the difference
	f.ok(200, "PUT", "/data/b?comp=properties", "", "x-ms-content-length", "100")
	if raw := f.ok(200, "GET", "/data?restype=share&comp=stats", "").Body.String(); !strings.Contains(raw, "<ShareUsageBytes>1073741824</ShareUsageBytes>") {
		t.Errorf("stats = %s", raw)
	}
	f.no(403, "ShareSizeLimitReached", "PUT", "/data/c", "",
		"x-ms-copy-source", "https://stfiles.file.storage.nimbus.localhost:4701/data/b")
	// A quota below what is there is accepted, and nothing more fits.
	f.ok(200, "PUT", "/data/b?comp=properties", "", "x-ms-content-length", "10")
}

func TestAShareSnapshotIsWhatTheShareWas(t *testing.T) {
	f := newFiles(t)
	f.ok(201, "PUT", "/data/d"+dirQ, "")
	f.put("/data/d/f.txt", "0123456789", "x-ms-meta-v", "1")
	at := f.snap()
	q := "sharesnapshot=" + at
	f.write("/data/d/f.txt", 2, "XX")
	f.ok(200, "PUT", "/data/d/f.txt?comp=metadata", "", "x-ms-meta-v", "2")
	f.put("/data/d/new", "n")

	same(t, "now", f.body("/data/d/f.txt"), "01XX456789")
	same(t, "then", f.body("/data/d/f.txt?"+q), "0123456789")
	same(t, "then's metadata", f.ok(200, "HEAD", "/data/d/f.txt?"+q, "").Header()["x-ms-meta-v"], []string{"1"})
	same(t, "then's listing", f.list("/data/d"+dirQ+"&comp=list&"+q).Names, []string{"F:f.txt"})

	// A snapshot is read-only.
	f.no(400, "InvalidQueryParameterValue", "PUT", "/data/d/f.txt?comp=metadata&"+q, "")
	f.no(400, "InvalidQueryParameterValue", "DELETE", "/data/d/f.txt?"+q, "")
	f.no(400, "InvalidQueryParameterValue", "PUT", "/data?restype=share&comp=properties&"+q, "", "x-ms-share-quota", "1")
	f.no(400, "InvalidQueryParameterValue", "GET", "/data?restype=share&comp=stats&"+q, "")
	f.no(404, "ShareSnapshotNotFound", "GET", "/data/d/f.txt?sharesnapshot=2020-01-01T00:00:00.0000000Z", "")
	f.no(400, "InvalidQueryParameterValue", "GET", "/data/d/f.txt?sharesnapshot=x", "")

	// Deleting the share with one.
	f.no(409, "ShareHasSnapshots", "DELETE", "/data?restype=share", "")
	f.no(400, "InvalidQueryParameterValue", "DELETE", "/data?restype=share&"+q, "", "x-ms-delete-snapshots", "include")
	f.ok(202, "DELETE", "/data?restype=share&"+q, "")
	f.no(404, "ShareSnapshotNotFound", "GET", "/data?restype=share&"+q, "")
	f.snap()
	f.no(400, "InvalidHeaderValue", "DELETE", "/data?restype=share", "", "x-ms-delete-snapshots", "only")
	f.ok(202, "DELETE", "/data?restype=share", "", "x-ms-delete-snapshots", "include")
	f.no(404, "ShareNotFound", "GET", "/data/d/f.txt", "")
}

func TestAShareHasAtMost200Snapshots(t *testing.T) {
	f := newFiles(t)
	s := f.a.Share("data")
	for i := 0; i < maxShareSnapshots-1; i++ {
		s.snapshot(nil, time.Now())
	}
	f.snap()
	f.no(409, "ShareSnapshotCountExceeded", "PUT", "/data?restype=share&comp=snapshot", "")
	seen := map[string]bool{}
	for _, sn := range s.snaps { // taken faster than the clock ticks
		seen[sn.Snapshot] = true
	}
	same(t, "distinct times", len(seen), maxShareSnapshots)
}

func TestWhatNeedsSMBOrNFSIsRefusedAndTheDefaultsPass(t *testing.T) {
	f := newFiles(t)
	// azurerm's create, word for word.
	f.ok(201, "PUT", "/data/a", "", "x-ms-type", "file", "x-ms-content-length", "1", "x-ms-file-permission", "inherit",
		"x-ms-file-attributes", "None", "x-ms-file-creation-time", "now", "x-ms-file-last-write-time", "now")
	f.ok(201, "PUT", "/data/d"+dirQ, "", "x-ms-file-permission", "Inherit", "x-ms-file-attributes", "Directory")
	f.ok(200, "PUT", "/data/a?comp=properties", "", "x-ms-content-length", "2", "x-ms-file-permission", "preserve")
	f.ok(201, "PUT", "/nfsless?restype=share", "", "x-ms-enabled-protocols", "SMB")

	file := []string{"x-ms-type", "file", "x-ms-content-length", "1"}
	for _, h := range [][2]string{{"x-ms-file-attributes", "ReadOnly"}, {"x-ms-file-attributes", "Directory"},
		{"x-ms-file-permission", "O:SYG:SYD:"}, {"x-ms-file-permission-key", "1*1"}, {"x-ms-mode", "0644"},
		{"x-ms-owner", "0"}, {"x-ms-group", "0"}, {"x-ms-file-property-semantics", "Restore"},
		{"x-ms-structured-body", "XSM/1.0; properties=crc64"}} {
		rec := f.no(400, "UnsupportedHeader", "PUT", "/data/b", "", append(file, h[0], h[1])...)
		if !strings.Contains(rec.Body.String(), h[0]) {
			t.Errorf("the refusal does not name %s: %s", h[0], rec.Body)
		}
	}
	for _, h := range [][2]string{{"x-ms-enabled-protocols", "NFS"}, {"x-ms-root-squash", "RootSquash"},
		{"x-ms-share-provisioned-iops", "3000"}, {"x-ms-share-paid-bursting-enabled", "true"}} {
		f.no(400, "UnsupportedHeader", "PUT", "/other?restype=share", "", h[0], h[1])
	}
	f.no(404, "ShareNotFound", "GET", "/other?restype=share", "")
	f.no(400, "UnsupportedQueryParameter", "PUT", "/data?restype=share&comp=filepermission", `{"permission":"x"}`)
	f.no(400, "UnsupportedQueryParameter", "GET", "/data?restype=share&comp=filepermission", "")
	f.no(400, "UnsupportedQueryParameter", "PUT", "/data?restype=share&comp=undelete", "")
	for _, k := range []string{"hardlink", "symboliclink"} {
		f.no(400, "UnsupportedQueryParameter", "PUT", "/data/l?restype="+k, "")
	}
	// No client has anything open, and that is what both say.
	if raw := f.ok(200, "GET", "/data/a?comp=listhandles", "").Body.String(); strings.Contains(raw, "<Handle>") || !strings.Contains(raw, "<Entries>") {
		t.Errorf("handles = %s", raw)
	}
	same(t, "closed", f.ok(200, "PUT", "/data/d"+dirQ+"&comp=forceclosehandles", "", "x-ms-handle-id", "*", "x-ms-recursive", "true").
		Header().Get("x-ms-number-of-handles-closed"), "0")
	f.no(400, "InvalidHeaderValue", "PUT", "/data/a?comp=forceclosehandles", "", "x-ms-handle-id", "*", "x-ms-recursive", "true")
	f.no(400, "MissingRequiredHeader", "PUT", "/data/a?comp=forceclosehandles", "")
	f.no(404, "ResourceNotFound", "GET", "/data/none?comp=listhandles", "")
}

// ---- directories and names ----

func TestAFileNeedsItsDirectory(t *testing.T) {
	f := newFiles(t)
	f.no(404, "ParentNotFound", "PUT", "/data/d/f", "", "x-ms-type", "file", "x-ms-content-length", "0")
	f.no(404, "ParentNotFound", "PUT", "/data/d/e"+dirQ, "")
	f.ok(201, "PUT", "/data/d"+dirQ, "", "x-ms-meta-k", "v")
	f.no(409, "ResourceAlreadyExists", "PUT", "/data/d"+dirQ, "")
	f.ok(201, "PUT", "/data/d/e"+dirQ, "")
	f.put("/data/d/f", "x")
	f.no(404, "ParentNotFound", "PUT", "/data/d/f/g", "", "x-ms-type", "file", "x-ms-content-length", "0")

	// One name is a file or a directory, never both.
	f.no(409, "ResourceAlreadyExists", "PUT", "/data/d/f"+dirQ, "")
	f.no(409, "ResourceTypeMismatch", "PUT", "/data/d/e", "", "x-ms-type", "file", "x-ms-content-length", "0")
	f.no(409, "ResourceTypeMismatch", "DELETE", "/data/d/e", "")
	f.no(409, "ResourceTypeMismatch", "DELETE", "/data/d/f"+dirQ, "")
	f.no(404, "ResourceNotFound", "GET", "/data/d/e", "")
	f.no(404, "ResourceNotFound", "GET", "/data/d/f"+dirQ, "")

	h := f.ok(200, "GET", "/data/d"+dirQ, "").Header()
	same(t, "metadata", h["x-ms-meta-k"], []string{"v"})
	same(t, "attributes", h.Get("x-ms-file-attributes"), "Directory")
	same(t, "parent of e", f.ok(200, "HEAD", "/data/d/e"+dirQ, "").Header().Get("x-ms-file-parent-id"), h.Get("x-ms-file-id"))
	f.ok(200, "PUT", "/data/d"+dirQ+"&comp=metadata", "", "x-ms-meta-n", "w")
	f.ok(200, "PUT", "/data/d"+dirQ+"&comp=properties", "", "x-ms-file-creation-time", "2020-01-02T03:04:05.0000000Z")
	h = f.ok(200, "GET", "/data/d"+dirQ, "").Header()
	same(t, "replaced metadata", []any{h["x-ms-meta-k"], h["x-ms-meta-n"]}, []any{[]string(nil), []string{"w"}})
	same(t, "creation time", h.Get("x-ms-file-creation-time"), "2020-01-02T03:04:05.0000000Z")

	f.no(409, "DirectoryNotEmpty", "DELETE", "/data/d"+dirQ, "")
	f.ok(202, "DELETE", "/data/d/f", "")
	f.ok(202, "DELETE", "/data/d/e"+dirQ, "")
	f.ok(202, "DELETE", "/data/d"+dirQ, "")
	f.no(404, "ResourceNotFound", "DELETE", "/data/d"+dirQ, "")
	f.no(409, "CannotDeleteFileOrDirectory", "DELETE", "/data"+dirQ, "")
	f.ok(200, "GET", "/data"+dirQ, "")
}

func TestNamesIgnoreCaseAndKeepIt(t *testing.T) {
	f := newFiles(t)
	f.ok(201, "PUT", "/data/Docs"+dirQ, "")
	f.put("/data/docs/Read%20Me.txt", "one")
	same(t, "other case", f.body("/data/DOCS/read%20me.TXT"), "one")
	f.no(409, "ResourceAlreadyExists", "PUT", "/data/dOcS"+dirQ, "")
	f.put("/data/docs/READ%20ME.txt", "two") // replaces it
	same(t, "listing", f.list("/data/docs"+dirQ+"&comp=list").Names, []string{"F:READ ME.txt"})
	same(t, "root", f.list("/data"+dirQ+"&comp=list").Names, []string{"D:Docs"})
}

func TestATrailingDotIsDroppedUnlessAskedFor(t *testing.T) {
	f := newFiles(t)
	f.put("/data/a...", "x")
	same(t, "dropped", f.list("/data"+dirQ+"&comp=list").Names, []string{"F:a"})
	f.put("/data/b.", "y", "x-ms-allow-trailing-dot", "false")
	f.ok(201, "PUT", "/data/c.", "", "x-ms-type", "file", "x-ms-content-length", "0", "x-ms-allow-trailing-dot", "true")
	same(t, "kept", f.list("/data"+dirQ+"&comp=list").Names, []string{"F:a", "F:b", "F:c."})
	f.no(404, "ResourceNotFound", "GET", "/data/c.", "")
	f.ok(200, "GET", "/data/c.", "", "x-ms-allow-trailing-dot", "true")
}

func TestBadNamesAreRefused(t *testing.T) {
	f := newFiles(t)
	file := []string{"x-ms-type", "file", "x-ms-content-length", "0", "x-ms-allow-trailing-dot", "true"}
	for _, n := range []string{"a%3Ab", "a%7Cb", "a%3Fb", "a%2Ab", "a%22b", "a%5Cb", "a%3Cb", "a%01b", "NUL", "com1", "x//y",
		"..", strings.Repeat("a", 256)} {
		f.no(400, "InvalidResourceName", "PUT", "/data/"+n, "", file...)
	}
	f.no(400, "InvalidFileOrDirectoryPathName", "PUT", "/data/"+strings.Repeat("a/", 250)+"a", "", file...)
	f.ok(201, "PUT", "/data/"+strings.Repeat("a", 255), "", file...)
	f.ok(201, "PUT", "/data/NULL", "", file...)
}

func TestEntriesAreListedInPages(t *testing.T) {
	f := newFiles(t)
	for _, n := range []string{"b", "a1", "C"} {
		f.put("/data/"+n, "xyz")
	}
	f.ok(201, "PUT", "/data/a2"+dirQ, "")
	f.put("/data/a2/deeper", "")
	q := "/data" + dirQ + "&comp=list"
	same(t, "one level, by name", f.list(q).Names, []string{"F:a1", "D:a2", "F:b", "F:C"})
	same(t, "prefix", f.list(q+"&prefix=A").Names, []string{"F:a1", "D:a2"})
	same(t, "in a directory", f.list("/data/a2"+dirQ+"&comp=list").Names, []string{"F:deeper"})
	p := f.list(q + "&maxresults=3")
	same(t, "page 1", p.Names, []string{"F:a1", "D:a2", "F:b"})
	same(t, "page 2", f.list(q+"&maxresults=3&marker="+p.Next).Names, []string{"F:C"})
	same(t, "page 2 has no next", f.list(q+"&maxresults=3&marker="+p.Next).Next, "")
	f.no(400, "InvalidContinuationToken", "GET", q+"&marker=!", "")

	// az asks for all four; what it says of a permission key is nothing.
	raw := f.list(q + "&include=timestamps,Etag,Attributes,PermissionKey").Raw
	for _, want := range []string{"<Content-Length>3</Content-Length>", "<CreationTime>", "<LastWriteTime>", "<Etag>",
		"<Attributes>Directory</Attributes>", `ShareName="data"`, "<DirectoryId>0</DirectoryId>"} {
		if !strings.Contains(raw, want) {
			t.Errorf("no %s in %s", want, raw)
		}
	}
	if raw := f.list(q).Raw; strings.Contains(raw, "<CreationTime>") || strings.Contains(raw, "<Etag>") || strings.Contains(raw, "<Attributes>") {
		t.Errorf("more than was asked for: %s", raw)
	}
	f.no(404, "ResourceNotFound", "GET", "/data/none"+dirQ+"&comp=list", "")
}

// ---- files ----

func TestAFileIsReadBackWithItsProperties(t *testing.T) {
	f := newFiles(t)
	f.put("/data/f", "0123456789", "x-ms-content-type", "text/plain", "x-ms-content-encoding", "x", "x-ms-content-language", "en",
		"x-ms-cache-control", "no-cache", "x-ms-content-disposition", "inline", "x-ms-content-md5", "bWQ1", "x-ms-meta-k", "v")
	rec := f.ok(200, "GET", "/data/f", "")
	h := rec.Header()
	same(t, "body", rec.Body.String(), "0123456789")
	for k, want := range map[string]string{"Content-Type": "text/plain", "Content-Encoding": "x", "Content-Language": "en",
		"Cache-Control": "no-cache", "Content-Disposition": "inline", "Content-MD5": "bWQ1", "Content-Length": "10",
		"x-ms-type": "File", "Accept-Ranges": "bytes", "x-ms-file-attributes": "None", "x-ms-lease-state": "available"} {
		same(t, k, h.Get(k), want)
	}
	rec = f.ok(206, "GET", "/data/f", "", "x-ms-range", "bytes=2-4", "x-ms-range-get-content-md5", "true")
	same(t, "part", rec.Body.String(), "234")
	same(t, "Content-Range", rec.Header().Get("Content-Range"), "bytes 2-4/10")
	same(t, "the part's MD5", rec.Header().Get("Content-MD5"), "KJ3/B2adeiPeDviNL3Ep5w==")
	same(t, "the file's MD5", rec.Header().Get("x-ms-content-md5"), "bWQ1")
	f.no(400, "OutOfRangeInput", "GET", "/data/f", "", "x-ms-range-get-content-md5", "true")
	rec = f.no(416, "InvalidRange", "GET", "/data/f", "", "Range", "bytes=10-")
	same(t, "416 Content-Range", rec.Header().Get("Content-Range"), "bytes */10")
	same(t, "HEAD", f.ok(200, "HEAD", "/data/f", "").Header().Get("Content-Length"), "10")

	// Setting one property sets them all; a resize alone leaves them.
	f.ok(200, "PUT", "/data/f?comp=properties", "", "x-ms-content-length", "4")
	h = f.ok(200, "HEAD", "/data/f", "").Header()
	same(t, "after a resize", []string{h.Get("Content-Type"), h.Get("Cache-Control"), h.Get("Content-Length")}, []string{"text/plain", "no-cache", "4"})
	f.ok(200, "PUT", "/data/f?comp=properties", "", "x-ms-content-type", "a/b")
	h = f.ok(200, "HEAD", "/data/f", "").Header()
	same(t, "after a set", []string{h.Get("Content-Type"), h.Get("Cache-Control"), h.Get("Content-MD5")}, []string{"a/b", "", ""})
	same(t, "metadata stays", h["x-ms-meta-k"], []string{"v"})
	f.ok(200, "PUT", "/data/f?comp=metadata", "", "x-ms-meta-z", "1")
	h = f.ok(200, "GET", "/data/f?comp=metadata", "").Header()
	same(t, "metadata replaced", []any{h["x-ms-meta-k"], h["x-ms-meta-z"]}, []any{[]string(nil), []string{"1"}})

	// Growing back shows zeros, not what was cut off.
	f.ok(200, "PUT", "/data/f?comp=properties", "", "x-ms-content-length", "6")
	same(t, "grown", f.body("/data/f"), "0123\x00\x00")
}

func TestExplicitTimesAreKept(t *testing.T) {
	f := newFiles(t)
	const a, b = "2020-01-02T03:04:05.1234567Z", "2021-01-02T03:04:05.0000000Z"
	f.ok(201, "PUT", "/data/f", "", "x-ms-type", "file", "x-ms-content-length", "4", "x-ms-file-creation-time", a,
		"x-ms-file-last-write-time", "Sat, 02 Jan 2021 03:04:05 UTC") // azurerm's client writes this form
	times := func() []string {
		h := f.ok(200, "HEAD", "/data/f", "").Header()
		return []string{h.Get("x-ms-file-creation-time"), h.Get("x-ms-file-last-write-time")}
	}
	same(t, "set", times(), []string{a, b})
	f.write("/data/f", 0, "x", "x-ms-file-last-write-time", "preserve")
	same(t, "preserved by a write", times(), []string{a, b})
	f.write("/data/f", 0, "y")
	if got := times(); got[0] != a || got[1] == b {
		t.Errorf("after a write = %v", got)
	}
	f.no(400, "InvalidHeaderValue", "PUT", "/data/f?comp=properties", "", "x-ms-file-creation-time", "yesterday")
}

func TestCreateFileTakesContentFromItsVersionOn(t *testing.T) {
	f := newFiles(t)
	file := []string{"x-ms-type", "file", "x-ms-content-length", "5"}
	f.ok(201, "PUT", "/data/f", "abc", append(file, "x-ms-version", "2026-02-06")...)
	same(t, "content", f.body("/data/f"), "abc\x00\x00")
	f.no(400, "InvalidHeaderValue", "PUT", "/data/f", "abc", append(file, "x-ms-version", "2025-11-05")...)
	f.no(400, "InvalidHeaderValue", "PUT", "/data/f", "abcdef", append(file, "x-ms-version", "2026-02-06")...)
	f.no(400, "Md5Mismatch", "PUT", "/data/f", "abc", append(file, "x-ms-version", "2026-02-06", "Content-MD5", "eA==")...)
	f.no(400, "MissingRequiredHeader", "PUT", "/data/f", "", "x-ms-content-length", "5")
	f.no(400, "MissingRequiredHeader", "PUT", "/data/f", "", "x-ms-type", "file")
	f.no(400, "InvalidHeaderValue", "PUT", "/data/f", "", "x-ms-type", "file", "x-ms-content-length", "4398046511105")
}

// ---- ranges ----

func TestRangesAreWrittenClearedAndListed(t *testing.T) {
	f := newFiles(t)
	f.ok(201, "PUT", "/data/f", "", "x-ms-type", "file", "x-ms-content-length", "65536")
	w, _, _ := f.ranges("/data/f")
	same(t, "nothing written", len(w), 0)
	// Microsoft's own example: write it all, then clear 768-2303.
	f.write("/data/f", 0, strings.Repeat("a", 65536))
	f.ok(201, "PUT", "/data/f?comp=range", "", "x-ms-write", "clear", "x-ms-range", "bytes=768-2303")
	w, _, _ = f.ranges("/data/f")
	same(t, "after the clear", w, []pageRange{{0, 1023}, {2048, 65535}})
	body := f.body("/data/f")
	same(t, "zeros where it was cleared", []bool{body[767] == 'a', strings.Trim(body[768:2304], "\x00") == "", body[2304] == 'a'},
		[]bool{true, true, true})
	f.ok(201, "PUT", "/data/f?comp=range", "", "x-ms-write", "clear", "x-ms-range", "bytes=10-20") // inside one unit
	w, _, _ = f.ranges("/data/f")
	same(t, "a small clear writes zeros", w, []pageRange{{0, 1023}, {2048, 65535}})
	same(t, "and they read as zeros", f.body("/data/f", "x-ms-range", "bytes=9-21"), "a"+strings.Repeat("\x00", 11)+"a")

	// Written zeros are written.
	f.write("/data/f", 1024, strings.Repeat("\x00", 512))
	w, _, _ = f.ranges("/data/f")
	same(t, "written zeros", w, []pageRange{{0, 1535}, {2048, 65535}})
	w, _, _ = f.ranges("/data/f", "x-ms-range", "bytes=1000-3000")
	same(t, "in a range", w, []pageRange{{1000, 1535}, {2048, 3000}})

	w, _, next := f.ranges("/data/f?maxresults=1")
	same(t, "page 1", w, []pageRange{{0, 1535}})
	w, _, next2 := f.ranges("/data/f?maxresults=1&marker=" + next)
	same(t, "page 2", []any{w, next2}, []any{[]pageRange{{2048, 65535}}, ""})
	f.no(400, "InvalidContinuationToken", "GET", "/data/f?comp=rangelist&marker="+encodeToken("65536"), "")

	f.no(416, "InvalidRange", "PUT", "/data/f?comp=range", "xy", "x-ms-write", "update", "x-ms-range", "bytes=65535-65536")
	f.no(400, "InvalidHeaderValue", "PUT", "/data/f?comp=range", "xyz", "x-ms-write", "update", "x-ms-range", "bytes=0-1")
	f.no(400, "InvalidHeaderValue", "PUT", "/data/f?comp=range", "xy", "x-ms-range", "bytes=0-1")
	f.no(400, "InvalidHeaderValue", "PUT", "/data/f?comp=range", "xy", "x-ms-write", "update", "x-ms-range", "bytes=0-")
	f.no(400, "InvalidHeaderValue", "PUT", "/data/f?comp=range", "xy", "x-ms-write", "clear", "x-ms-range", "bytes=0-1")
	f.no(400, "Md5Mismatch", "PUT", "/data/f?comp=range", "xy", "x-ms-write", "update", "x-ms-range", "bytes=0-1", "Content-MD5", "eA==")
	f.no(404, "ResourceNotFound", "PUT", "/data/none?comp=range", "x", "x-ms-write", "update", "x-ms-range", "bytes=0-0")
	f.no(413, "RequestBodyTooLarge", "PUT", "/data/f?comp=range", "", "x-ms-write", "update", "x-ms-range", "bytes=0-4194304")
}

func TestAHugeSparseFileCostsNothing(t *testing.T) {
	f := newFiles(t)
	f.ok(201, "PUT", "/data/disk", "", "x-ms-type", "file", "x-ms-content-length", "4398046511104")
	f.write("/data/disk", 4398046511104-4, "tail")
	same(t, "the end", f.body("/data/disk", "x-ms-range", "bytes=4398046511098-4398046511103"), "\x00\x00tail")
}

func TestRangesWrittenOutOfOrder(t *testing.T) {
	var s sparse
	s = s.write(4, []byte("4567")).write(0, []byte("0123")).write(8, []byte("89")).write(2, []byte("AB")).write(7, []byte("CD"))
	var b bytesWriter
	_ = s.read(&b, 0, 12)
	same(t, "content", string(b.b), "01AB456CD9\x00\x00")
	same(t, "ranges", s.ranges(), []pageRange{{0, 9}})
	// A clone and the original may both grow from the same bytes.
	x := sparse{}.write(0, append(make([]byte, 0, 64), "ab"...))
	y := x.clone()
	x, y = x.write(2, []byte("X")), y.write(2, []byte("Y"))
	b.b = nil
	_ = x.read(&b, 0, 3)
	_ = y.read(&b, 0, 3)
	same(t, "each its own", string(b.b), "abXabY")
}

func TestRangesSinceASnapshot(t *testing.T) {
	f := newFiles(t)
	f.put("/data/f", strings.Repeat("a", 4096))
	first := f.snap()
	f.write("/data/f", 600, "b")                     // in the second unit
	f.write("/data/f", 1024, strings.Repeat("a", 8)) // the same bytes: no difference
	f.ok(201, "PUT", "/data/f?comp=range", "", "x-ms-write", "clear", "x-ms-range", "bytes=2048-3071")
	second := f.snap()
	f.write("/data/f", 0, "c")
	diff := func(q string, kv ...string) []any { a, b, _ := f.ranges("/data/f?"+q, kv...); return []any{a, b} }
	same(t, "first to now", diff("prevsharesnapshot="+first), []any{[]pageRange{{0, 1023}}, []pageRange{{2048, 3071}}})
	same(t, "first to second", diff("sharesnapshot="+second+"&prevsharesnapshot="+first), []any{[]pageRange{{512, 1023}}, []pageRange{{2048, 3071}}})
	a, b, next := f.ranges("/data/f?maxresults=1&prevsharesnapshot=" + first)
	same(t, "paged", []any{a, len(b), next != ""}, []any{[]pageRange{{0, 1023}}, 0, true})
	a, b, _ = f.ranges("/data/f?maxresults=1&prevsharesnapshot=" + first + "&marker=" + next)
	same(t, "page 2", []any{len(a), b}, []any{0, []pageRange{{2048, 3071}}})

	list := "/data/f?comp=rangelist&"
	f.no(400, "PreviousSnapshotCannotBeNewer", "GET", list+"sharesnapshot="+first+"&prevsharesnapshot="+second, "")
	f.no(409, "PreviousSnapshotNotFound", "GET", list+"prevsharesnapshot=2020-01-01T00:00:00.0000000Z", "")
	f.no(400, "InvalidHeaderValue", "GET", "/data/f?comp=rangelist", "", "x-ms-file-support-rename", "true")

	// Moved: only when asked. Copied over or made again: never.
	f.ok(200, "PUT", "/data/g?comp=rename", "", "x-ms-file-rename-source", "https://stfiles.file.storage.nimbus.localhost:4701/data/f")
	f.no(409, "FileGenerationMismatch", "GET", "/data/g?comp=rangelist&prevsharesnapshot="+second, "")
	a, _, _ = f.ranges("/data/g?prevsharesnapshot="+second, "x-ms-file-support-rename", "true")
	same(t, "after a rename", a, []pageRange{{0, 511}})
	f.put("/data/f", "new")
	f.no(409, "FileGenerationMismatch", "GET", list+"prevsharesnapshot="+second, "")
	f.put("/data/never", "new")
	f.no(404, "ResourceNotFound", "GET", "/data/never?comp=rangelist&prevsharesnapshot="+second, "")
	third := f.snap()
	f.ok(202, "PUT", "/data/g", "", "x-ms-copy-source", "https://stfiles.file.storage.nimbus.localhost:4701/data/f")
	f.no(409, "FileGenerationMismatch", "GET", "/data/g?comp=rangelist&prevsharesnapshot="+third, "")
}

// ---- leases ----

func TestAFileLeaseKeepsOthersOut(t *testing.T) {
	f := newFiles(t)
	f.put("/data/f", "x")
	lease := func(code int, errCode string, kv ...string) *httptest.ResponseRecorder {
		t.Helper()
		return f.no(code, errCode, "PUT", "/data/f?comp=lease", "", kv...)
	}
	lease(400, "InvalidHeaderValue", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "30")
	lease(400, "InvalidHeaderValue", "x-ms-lease-action", "acquire")
	lease(409, "LeaseNotPresentWithFileLeaseOperation", "x-ms-lease-action", "break")
	id := lease(201, "", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1").Header().Get("x-ms-lease-id")
	lease(409, "LeaseAlreadyPresent", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1", "x-ms-proposed-lease-id", "B")
	lease(201, "", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1", "x-ms-proposed-lease-id", id)
	h := f.ok(200, "HEAD", "/data/f", "").Header()
	same(t, "lease headers", []string{h.Get("x-ms-lease-state"), h.Get("x-ms-lease-status"), h.Get("x-ms-lease-duration")},
		[]string{"leased", "locked", "infinite"})

	src := "https://stfiles.file.storage.nimbus.localhost:4701/data/f"
	f.put("/data/other", "o")
	for _, w := range [][]string{
		{"PUT", "/data/f", "x-ms-type", "file", "x-ms-content-length", "1"},
		{"PUT", "/data/f?comp=metadata"}, {"PUT", "/data/f?comp=properties", "x-ms-content-length", "1"},
		{"PUT", "/data/f?comp=range", "x-ms-write", "clear", "x-ms-range", "bytes=0-0"},
		{"PUT", "/data/f", "x-ms-copy-source", strings.Replace(src, "/f", "/other", 1)},
		{"DELETE", "/data/f"},
	} {
		f.no(412, "LeaseIdMissingWithFileOperation", w[0], w[1], "", w[2:]...)
		f.no(412, "LeaseIdMismatchWithFileOperation", w[0], w[1], "", append(w[2:], "x-ms-lease-id", "B")...)
	}
	f.no(412, "LeaseIdMissingWithFileOperation", "PUT", "/data/g?comp=rename", "", "x-ms-file-rename-source", src)
	f.no(412, "LeaseIdMissingWithFileOperation", "PUT", "/data/f?comp=rename", "",
		"x-ms-file-rename-source", strings.Replace(src, "/f", "/other", 1), "x-ms-file-rename-replace-if-exists", "true")

	// Reading needs no id, and a wrong one is wrong there too.
	f.ok(200, "GET", "/data/f", "")
	f.ok(200, "GET", "/data/f", "", "x-ms-lease-id", id)
	f.no(412, "LeaseIdMismatchWithFileOperation", "GET", "/data/f", "", "x-ms-lease-id", "B")
	f.no(412, "LeaseNotPresentWithFileOperation", "GET", "/data/other", "", "x-ms-lease-id", "B")
	f.ok(202, "PUT", "/data/copied", "", "x-ms-copy-source", src)

	// Writing with it keeps it, replacing the file included.
	f.ok(201, "PUT", "/data/f", "", "x-ms-type", "file", "x-ms-content-length", "1", "x-ms-lease-id", id)
	f.no(412, "LeaseIdMissingWithFileOperation", "DELETE", "/data/f", "")

	lease(409, "LeaseIdMismatchWithFileLeaseOperation", "x-ms-lease-action", "change", "x-ms-lease-id", "B", "x-ms-proposed-lease-id", "C")
	lease(200, "", "x-ms-lease-action", "change", "x-ms-lease-id", id, "x-ms-proposed-lease-id", "N")
	lease(200, "", "x-ms-lease-action", "change", "x-ms-lease-id", id, "x-ms-proposed-lease-id", "N") // asked again
	lease(400, "InvalidHeaderValue", "x-ms-lease-action", "renew", "x-ms-lease-id", "N")
	same(t, "break", lease(202, "", "x-ms-lease-action", "break").Header().Get("x-ms-lease-time"), "0")
	same(t, "broken", f.ok(200, "HEAD", "/data/f", "").Header().Get("x-ms-lease-state"), "broken")
	f.no(412, "LeaseLostWithFileOperation", "DELETE", "/data/f", "", "x-ms-lease-id", "N")
	lease(409, "LeaseNotPresentWithFileLeaseOperation", "x-ms-lease-action", "change", "x-ms-lease-id", "N", "x-ms-proposed-lease-id", "C")
	lease(202, "", "x-ms-lease-action", "break")
	lease(409, "LeaseIdMismatchWithFileLeaseOperation", "x-ms-lease-action", "release", "x-ms-lease-id", "B")
	lease(200, "", "x-ms-lease-action", "release", "x-ms-lease-id", "N")
	same(t, "released", f.ok(200, "HEAD", "/data/f", "").Header().Get("x-ms-lease-state"), "available")
	f.ok(202, "DELETE", "/data/f", "")
}

func TestAShareLeaseKeepsItFromBeingDeleted(t *testing.T) {
	f := newFiles(t)
	lease := func(code int, errCode string, kv ...string) *httptest.ResponseRecorder {
		t.Helper()
		return f.no(code, errCode, "PUT", "/data?restype=share&comp=lease", "", kv...)
	}
	lease(400, "InvalidHeaderValue", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "14")
	lease(201, "", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "15", "x-ms-proposed-lease-id", "A")
	same(t, "duration", f.ok(200, "GET", "/data?restype=share", "").Header().Get("x-ms-lease-duration"), "fixed")
	f.no(412, "LeaseIdMissingWithFileShareOperation", "DELETE", "/data?restype=share", "")
	f.no(412, "LeaseIdMissingWithFileShareOperation", "PUT", "/data?restype=share&comp=properties", "", "x-ms-share-quota", "1")
	f.no(412, "LeaseIdMismatchWithFileShareOperation", "PUT", "/data?restype=share&comp=metadata", "", "x-ms-lease-id", "B")
	f.no(412, "LeaseIdMissingWithFileShareOperation", "PUT", "/data?restype=share&comp=acl", "")
	f.put("/data/inside", "x") // a share's lease says nothing about its files
	lease(200, "", "x-ms-lease-action", "renew", "x-ms-lease-id", "A")
	lease(409, "LeaseIdMismatchWithFileShareLeaseOperation", "x-ms-lease-action", "renew", "x-ms-lease-id", "B")

	// Its time runs out.
	s := f.a.Share("data")
	s.Lease.Acquired = time.Now().Add(-time.Minute)
	same(t, "expired", f.ok(200, "GET", "/data?restype=share", "").Header().Get("x-ms-lease-state"), "expired")
	f.no(412, "LeaseLostWithFileShareOperation", "DELETE", "/data?restype=share", "", "x-ms-lease-id", "A")
	lease(200, "", "x-ms-lease-action", "renew", "x-ms-lease-id", "A")

	same(t, "breaking", lease(202, "", "x-ms-lease-action", "break", "x-ms-lease-break-period", "5").Header().Get("x-ms-lease-time"), "5")
	same(t, "state", f.ok(200, "GET", "/data?restype=share", "").Header().Get("x-ms-lease-state"), "breaking")
	lease(409, "LeaseAlreadyPresent", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1", "x-ms-proposed-lease-id", "A")
	lease(409, "LeaseNotPresentWithFileShareLeaseOperation", "x-ms-lease-action", "renew", "x-ms-lease-id", "A")
	f.no(412, "LeaseIdMissingWithFileShareOperation", "DELETE", "/data?restype=share", "")
	lease(202, "", "x-ms-lease-action", "break", "x-ms-lease-break-period", "0")
	lease(409, "LeaseNotPresentWithFileShareLeaseOperation", "x-ms-lease-action", "renew", "x-ms-lease-id", "A")
	lease(201, "", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1", "x-ms-proposed-lease-id", "Z")
	same(t, "infinite breaks at once", lease(202, "", "x-ms-lease-action", "break").Header().Get("x-ms-lease-time"), "0")

	// A snapshot has a lease of its own.
	at := f.snap()
	f.ok(201, "PUT", "/data?restype=share&comp=lease&sharesnapshot="+at, "", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1")
	f.no(412, "LeaseIdMissingWithFileShareOperation", "DELETE", "/data?restype=share&sharesnapshot="+at, "")
	f.no(409, "DeleteShareWhenSnapshotLeased", "DELETE", "/data?restype=share", "", "x-ms-delete-snapshots", "include")
	f.ok(202, "DELETE", "/data?restype=share", "", "x-ms-delete-snapshots", "include-leased")
}

// ---- rename and copy ----

func TestRenamingAFile(t *testing.T) {
	f := newFiles(t)
	url := func(p string) string { return "https://stfiles.file.storage.nimbus.localhost:4701/data/" + p }
	f.ok(201, "PUT", "/data/d"+dirQ, "", "x-ms-meta-k", "v")
	f.ok(201, "PUT", "/data/e"+dirQ, "")
	f.put("/data/d/f", "one", "x-ms-content-type", "a/b", "x-ms-meta-k", "v")
	id := f.ok(200, "HEAD", "/data/d/f", "").Header().Get("x-ms-file-id")

	same(t, "id", f.ok(200, "PUT", "/data/e/g?comp=rename", "", "x-ms-file-rename-source", url("D/F")).Header().Get("x-ms-file-id"), id)
	same(t, "content", f.body("/data/e/g"), "one")
	h := f.ok(200, "HEAD", "/data/e/g", "").Header()
	same(t, "kept", []any{h.Get("Content-Type"), h["x-ms-meta-k"]}, []any{"a/b", []string{"v"}})
	f.no(404, "ResourceNotFound", "GET", "/data/d/f", "")
	f.ok(200, "PUT", "/data/e/G?comp=rename", "", "x-ms-file-rename-source", url("e/g"), "x-ms-content-type", "c/d", "x-ms-meta-n", "w")
	same(t, "case only", f.list("/data/e"+dirQ+"&comp=list").Names, []string{"F:G"})
	h = f.ok(200, "HEAD", "/data/e/g", "").Header()
	same(t, "changed", []any{h.Get("Content-Type"), h["x-ms-meta-k"], h["x-ms-meta-n"]}, []any{"c/d", []string(nil), []string{"w"}})

	f.put("/data/there", "two")
	f.no(409, "ResourceAlreadyExists", "PUT", "/data/there?comp=rename", "", "x-ms-file-rename-source", url("e/g"))
	f.ok(200, "PUT", "/data/there?comp=rename", "", "x-ms-file-rename-source", url("e/g"), "x-ms-file-rename-replace-if-exists", "true")
	same(t, "replaced", f.body("/data/there"), "one")
	f.no(400, "RenameDirectoryOperationNotSupported", "PUT", "/data/d?comp=rename", "",
		"x-ms-file-rename-source", url("there"), "x-ms-file-rename-replace-if-exists", "true")
	f.no(404, "ParentNotFound", "PUT", "/data/no/x?comp=rename", "", "x-ms-file-rename-source", url("there"))
	f.no(404, "ResourceNotFound", "PUT", "/data/x?comp=rename", "", "x-ms-file-rename-source", url("no"))
	f.no(409, "ResourceTypeMismatch", "PUT", "/data/x?comp=rename", "", "x-ms-file-rename-source", url("d"))
	f.no(400, "InvalidHeaderValue", "PUT", "/data/x?comp=rename", "")
	f.no(400, "InvalidHeaderValue", "PUT", "/data/x?comp=rename", "", "x-ms-file-rename-source", url("there"), "x-ms-file-rename-ignore-readonly", "true")
	for _, bad := range []string{strings.Replace(url("there"), "/data/", "/other/", 1), strings.Replace(url("there"), "stfiles", "stother", 1)} {
		f.no(400, "RenameAcrossAccountsAndSharesNotSupported", "PUT", "/data/x?comp=rename", "", "x-ms-file-rename-source", bad)
	}

	// A directory takes what is in it.
	f.ok(201, "PUT", "/data/d/sub"+dirQ, "")
	f.put("/data/d/sub/deep", "deep")
	f.no(409, "RenameCycle", "PUT", "/data/d/sub/x"+dirQ+"&comp=rename", "", "x-ms-file-rename-source", url("d"))
	f.no(409, "ResourceAlreadyExists", "PUT", "/data/e"+dirQ+"&comp=rename", "", "x-ms-file-rename-source", url("d"))
	f.ok(200, "PUT", "/data/d-moved"+dirQ+"&comp=rename", "", "x-ms-file-rename-source", url("d"))
	same(t, "moved", f.body("/data/d-moved/sub/deep"), "deep")
	f.no(404, "ResourceNotFound", "GET", "/data/d"+dirQ, "")
}

func TestCopyFile(t *testing.T) {
	f := newFiles(t)
	host := ".storage.nimbus.localhost:4701"
	url := func(p string) string { return "https://stfiles.file" + host + "/data/" + p }
	f.put("/data/f", "0123456789", "x-ms-content-type", "a/b", "x-ms-meta-k", "v")
	at := f.snap()
	f.write("/data/f", 0, "X")
	rec := f.ok(202, "PUT", "/data/g", "", "x-ms-copy-source", url("f"))
	same(t, "status", rec.Header().Get("x-ms-copy-status"), "success")
	h := f.ok(200, "HEAD", "/data/g", "").Header()
	same(t, "copied", []any{f.body("/data/g"), h.Get("Content-Type"), h["x-ms-meta-k"], h.Get("x-ms-copy-id"), h.Get("x-ms-copy-progress")},
		[]any{"X123456789", "a/b", []string{"v"}, rec.Header().Get("x-ms-copy-id"), "10/10"})
	f.write("/data/g", 1, "Y")
	same(t, "the source is untouched", f.body("/data/f"), "X123456789")
	same(t, "a changed copy forgets its copy", f.ok(200, "HEAD", "/data/g", "").Header().Get("x-ms-copy-id"), "")
	f.ok(202, "PUT", "/data/g", "", "x-ms-copy-source", url("f")+"?sharesnapshot="+at, "x-ms-meta-n", "w")
	same(t, "from a snapshot", f.body("/data/g"), "0123456789")
	same(t, "its own metadata", f.ok(200, "HEAD", "/data/g", "").Header()["x-ms-meta-k"], []string(nil))
	f.no(404, "CannotVerifyCopySource", "PUT", "/data/g", "", "x-ms-copy-source", url("none"))
	f.no(409, "NoPendingCopyOperation", "PUT", "/data/g?comp=copy&copyid=1", "", "x-ms-copy-action", "abort")
	f.no(400, "InvalidHeaderValue", "PUT", "/data/g", "body", "x-ms-copy-source", url("f"))
	f.no(400, "CannotVerifyCopySource", "PUT", "/data/g", "", "x-ms-copy-source", "https://example.com/x/y")

	// From a blob, and a blob from a file.
	blob := func(m, p, body string, kv ...string) *httptest.ResponseRecorder {
		return ask(t, f.h, f.a, ServiceBlob, m, p, body, kv...)
	}
	wantStatus(t, "container", blob("PUT", "/c?restype=container", ""), 201, "")
	wantStatus(t, "blob", blob("PUT", "/c/b", "from a blob", "x-ms-blob-type", "BlockBlob", "x-ms-blob-content-type", "c/d"), 201, "")
	f.ok(202, "PUT", "/data/h", "", "x-ms-copy-source", "https://stfiles.blob"+host+"/c/b")
	same(t, "from a blob", []string{f.body("/data/h"), f.ok(200, "HEAD", "/data/h", "").Header().Get("Content-Type")}, []string{"from a blob", "c/d"})
	wantStatus(t, "blob from a file", blob("PUT", "/c/b2", "", "x-ms-copy-source", url("f")), 202, "")
	same(t, "to a blob", blob("GET", "/c/b2", "").Body.String(), "X123456789")

	// A range from a URL needs a credential of the source's own.
	from := []string{"x-ms-write", "update", "x-ms-range", "bytes=0-2", "x-ms-source-range", "bytes=0-2"}
	f.no(403, "CannotVerifyCopySource", "PUT", "/data/g?comp=range", "", append(from, "x-ms-copy-source", url("f"))...)
	f.a.Container("c").SetPublicAccess("blob")
	f.ok(201, "PUT", "/data/g?comp=range", "", append(from, "x-ms-copy-source", "https://stfiles.blob"+host+"/c/b")...)
	same(t, "range", f.body("/data/g"), "fro3456789")
	f.no(412, "SourceConditionNotMet", "PUT", "/data/g?comp=range", "", append(from,
		"x-ms-copy-source", "https://stfiles.blob"+host+"/c/b", "x-ms-source-if-match-crc64", "AAAAAAAAAAA=")...)
	f.no(416, "InvalidRange", "PUT", "/data/g?comp=range", "", "x-ms-write", "update", "x-ms-range", "bytes=0-2",
		"x-ms-source-range", "bytes=9-11", "x-ms-copy-source", "https://stfiles.blob"+host+"/c/b")
}

// ---- restart ----

func TestSharesSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	open := func() filesT {
		store := NewStore()
		if err := store.Persist(dir); err != nil {
			t.Fatal(err)
		}
		f := filesT{t, NewHandler(store), store.CreateAccount("stfiles")}
		f.h.Suffix = "storage.nimbus.localhost:4701"
		return f
	}
	f := open()
	f.ok(201, "PUT", "/data?restype=share", "", "x-ms-share-quota", "3", "x-ms-access-tier", "Cool", "x-ms-meta-k", "v")
	f.ok(201, "PUT", "/data/Dir"+dirQ, "", "x-ms-meta-d", "1")
	f.ok(201, "PUT", "/data/Dir/f", "", "x-ms-type", "file", "x-ms-content-length", "8192", "x-ms-content-type", "a/b",
		"x-ms-file-creation-time", "2020-01-02T03:04:05.1234567Z")
	f.write("/data/Dir/f", 4096, "first")
	at := f.snap()
	f.write("/data/Dir/f", 4096, "SECOND") // in place on disk, so the snapshot must not share it
	f.write("/data/Dir/f", 0, "start")
	f.ok(201, "PUT", "/data/Dir/f?comp=lease", "", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1", "x-ms-proposed-lease-id", "A")
	was := f.ok(200, "HEAD", "/data/Dir/f", "").Header()
	// The last write is the one under test: a later one would save it too.
	f.ok(200, "PUT", "/data?restype=share&comp=acl",
		"<SignedIdentifiers><SignedIdentifier><Id>p</Id><AccessPolicy><Permission>r</Permission></AccessPolicy></SignedIdentifier></SignedIdentifiers>")

	f = open()
	h := f.ok(200, "GET", "/data?restype=share", "").Header()
	same(t, "share", []any{h.Get("x-ms-share-quota"), h.Get("x-ms-access-tier"), h["x-ms-meta-k"]}, []any{"3", "Cool", []string{"v"}})
	h = f.ok(200, "HEAD", "/data/Dir/f", "").Header()
	for _, k := range []string{"ETag", "Last-Modified", "Content-Type", "Content-Length", "x-ms-file-id", "x-ms-file-parent-id",
		"x-ms-file-creation-time", "x-ms-file-last-write-time", "x-ms-lease-state"} {
		same(t, k, h.Get(k), was.Get(k))
	}
	same(t, "content", f.body("/data/Dir/f", "x-ms-range", "bytes=4096-4102"), "SECOND\x00")
	same(t, "start", f.body("/data/Dir/f", "x-ms-range", "bytes=0-5"), "start\x00")
	same(t, "snapshot", f.body("/data/Dir/f?sharesnapshot="+at, "x-ms-range", "bytes=4096-4101"), "first\x00")
	w, _, _ := f.ranges("/data/Dir/f")
	same(t, "ranges", w, []pageRange{{0, 4}, {4096, 4101}})
	if raw := f.ok(200, "GET", "/data?restype=share&comp=acl", "").Body.String(); !strings.Contains(raw, "<Id>p</Id>") {
		t.Errorf("acl = %s", raw)
	}
	f.no(412, "LeaseIdMissingWithFileOperation", "DELETE", "/data/Dir/f", "")
	f.put("/data/Dir/after", "x") // ids go on from where they were
	if f.ok(200, "HEAD", "/data/Dir/after", "").Header().Get("x-ms-file-id") == was.Get("x-ms-file-id") {
		t.Error("a new file has an old file's id")
	}

	// What is deleted leaves the disk.
	f.ok(202, "DELETE", "/data?restype=share", "", "x-ms-delete-snapshots", "include")
	left, _ := os.ReadDir(filepath.Join(dir, "stfiles", "files"))
	same(t, "files left on disk", len(left), 0)
	f = open()
	f.no(404, "ShareNotFound", "GET", "/data?restype=share", "")
}

// Every change is saved by itself, with no later one to save it.
func TestEachFileChangeIsSaved(t *testing.T) {
	url := "https://stfiles.file.storage.nimbus.localhost:4701/data/f"
	for _, c := range []struct {
		name, method, target string
		kv                   []string
		check                func(f filesT) bool
	}{
		{"metadata", "PUT", "/data/f?comp=metadata", []string{"x-ms-meta-k", "v"}, func(f filesT) bool {
			return len(f.do("HEAD", "/data/f", "").Header()["x-ms-meta-k"]) == 1
		}},
		{"resize", "PUT", "/data/f?comp=properties", []string{"x-ms-content-length", "2"}, func(f filesT) bool { return f.body("/data/f") == "ab" }},
		{"clear", "PUT", "/data/f?comp=range", []string{"x-ms-write", "clear", "x-ms-range", "bytes=0-0"},
			func(f filesT) bool { return f.body("/data/f") == "\x00bc" }},
		{"rename", "PUT", "/data/g?comp=rename", []string{"x-ms-file-rename-source", url}, func(f filesT) bool { return f.body("/data/g") == "abc" }},
		{"copy", "PUT", "/data/g", []string{"x-ms-copy-source", url}, func(f filesT) bool { return f.body("/data/g") == "abc" }},
		{"delete", "DELETE", "/data/f", nil, func(f filesT) bool { return f.do("GET", "/data/f", "").Code == 404 }},
		{"directory", "PUT", "/data/d" + dirQ, nil, func(f filesT) bool { return f.do("GET", "/data/d"+dirQ, "").Code == 200 }},
		{"lease", "PUT", "/data/f?comp=lease", []string{"x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1"},
			func(f filesT) bool { return f.do("DELETE", "/data/f", "").Code == 412 }},
		{"snapshot", "PUT", "/data?restype=share&comp=snapshot", nil, func(f filesT) bool { return len(f.a.Share("data").snaps) == 1 }},
		{"quota", "PUT", "/data?restype=share&comp=properties", []string{"x-ms-share-quota", "4"}, func(f filesT) bool { return f.a.Share("data").Quota == 4 }},
	} {
		dir := t.TempDir()
		f := newFiles(t)
		if err := f.h.store.Persist(dir); err != nil {
			t.Fatal(err)
		}
		f.put("/data/f", "abc")
		if rec := f.do(c.method, c.target, "", c.kv...); rec.Code >= 300 {
			t.Errorf("%s = %d %s", c.name, rec.Code, rec.Body)
		}
		store := NewStore()
		if err := store.Persist(dir); err != nil {
			t.Fatal(err)
		}
		f.h, f.a = NewHandler(store), store.Account("stfiles")
		f.h.Suffix = "storage.nimbus.localhost:4701"
		if !c.check(f) {
			t.Errorf("%s was lost over a restart", c.name)
		}
	}
}

func TestReadingAndWritingOneFileTogether(t *testing.T) {
	f := newFiles(t)
	f.put("/data/f", strings.Repeat("a", 8192))
	done := make(chan bool)
	for i := 0; i < 4; i++ {
		go func(i int) {
			for j := 0; j < 25; j++ {
				f.write("/data/f", i*1024, strings.Repeat("b", 1024))
				_ = f.body("/data/f")
				f.snap()
			}
			done <- true
		}(i)
	}
	for i := 0; i < 4; i++ {
		<-done
	}
	same(t, "content", f.body("/data/f"), strings.Repeat("b", 4096)+strings.Repeat("a", 4096))
}
