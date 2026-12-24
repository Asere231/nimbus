package storage

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// The dfs endpoint, 404 InvalidResourceType for every request until
// 2026-12-19: measured with azurerm 4.81.0's
// azurerm_storage_data_lake_gen2_filesystem and azure-storage-file-datalake
// 12.26.1.

// lake is an account with a hierarchical namespace, or without, holding an
// empty filesystem "fs".
func lake(t *testing.T, hns bool) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stlake")
	h := NewHandler(store)
	h.Suffix = "storage.nimbus.localhost:4701"
	h.AccountSettings = func(string) AccountSettings { return AccountSettings{HNS: hns} }
	if rec := ask(t, h, a, ServiceDFS, "PUT", "/fs?resource=filesystem", ""); rec.Code != 201 {
		t.Fatalf("create filesystem = %d %s", rec.Code, rec.Body)
	}
	return h, a
}

// ask sends a request signed with the account key. kv are headers.
func ask(t *testing.T, h *Handler, a *Account, svc Service, method, target, body string, kv ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = a.Name + "." + string(svc) + "." + h.Suffix
	for i := 0; i+1 < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	sig, err := Sign(a.Keys[0], StringToSign(req, a.Name, svc, false))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "SharedKey "+a.Name+":"+sig)
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: a.Name, Service: svc})
	return rec
}

func wantStatus(t *testing.T, what string, rec *httptest.ResponseRecorder, code int, errCode string) {
	t.Helper()
	if rec.Code != code || rec.Header().Get("x-ms-error-code") != errCode {
		t.Errorf("%s = %d %s %s, want %d %s", what, rec.Code, rec.Header().Get("x-ms-error-code"), rec.Body, code, errCode)
	}
}

// put makes a file the way every client does: create, append, flush.
func (l lakeT) put(path, content string) {
	l.t.Helper()
	wantStatus(l.t, "create "+path, l.dfs("PUT", path+"?resource=file", ""), 201, "")
	wantStatus(l.t, "append "+path, l.dfs("PATCH", path+"?action=append&position=0", content), 202, "")
	wantStatus(l.t, "flush "+path, l.dfs("PATCH", path+"?action=flush&close=true&position="+itoa(len(content)), ""), 200, "")
}

type lakeT struct {
	t *testing.T
	h *Handler
	a *Account
}

func newLake(t *testing.T, hns bool) lakeT {
	h, a := lake(t, hns)
	return lakeT{t, h, a}
}
func (l lakeT) dfs(method, path, body string, kv ...string) *httptest.ResponseRecorder {
	l.t.Helper()
	return ask(l.t, l.h, l.a, ServiceDFS, method, "/fs/"+path, body, kv...)
}
func (l lakeT) blob(method, path, body string, kv ...string) *httptest.ResponseRecorder {
	l.t.Helper()
	return ask(l.t, l.h, l.a, ServiceBlob, method, "/fs/"+path, body, kv...)
}
func (l lakeT) names(query string) (names []string, next string) {
	l.t.Helper()
	rec := ask(l.t, l.h, l.a, ServiceDFS, "GET", "/fs?resource=filesystem&"+query, "")
	if rec.Code != 200 {
		l.t.Fatalf("list %s = %d %s", query, rec.Code, rec.Body)
	}
	var out struct{ Paths []listedPath }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		l.t.Fatal(err)
	}
	for _, p := range out.Paths {
		n := p.Name
		if p.IsDirectory == "true" {
			n += "/"
		}
		names = append(names, n)
	}
	return names, rec.Header().Get("x-ms-continuation")
}
func (l lakeT) acl(path string) string {
	l.t.Helper()
	rec := l.dfs("HEAD", path+"?action=getAccessControl", "")
	if rec.Code != 200 {
		l.t.Fatalf("getAccessControl %s = %d %s", path, rec.Code, rec.Header())
	}
	return rec.Header().Get("x-ms-acl")
}

func same(t *testing.T, what string, got any, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

func TestTheDFSHostIsStorage(t *testing.T) {
	got, ok := ParseHost("acct.dfs.storage.nimbus.localhost:4701", "storage.nimbus.localhost:4701")
	if !ok || got != (Target{Account: "acct", Service: ServiceDFS}) {
		t.Errorf("ParseHost = %v %v", got, ok)
	}
}

func TestAFilesystemIsAContainer(t *testing.T) {
	for _, hns := range []bool{true, false} {
		l := newLake(t, hns)
		props := "k=" + base64.StdEncoding.EncodeToString([]byte("a=b, c"))
		fs := func(method, q string, kv ...string) *httptest.ResponseRecorder {
			return ask(t, l.h, l.a, ServiceDFS, method, "/fs?resource=filesystem"+q, "", kv...)
		}
		wantStatus(t, "create again", fs("PUT", ""), 409, "FilesystemAlreadyExists")
		wantStatus(t, "set properties", fs("PATCH", "", "x-ms-properties", props), 200, "")
		rec := fs("HEAD", "")
		same(t, "x-ms-properties", rec.Header().Get("x-ms-properties"), props)
		same(t, "x-ms-namespace-enabled", rec.Header().Get("x-ms-namespace-enabled"), map[bool]string{true: "true", false: "false"}[hns])
		// The blob endpoint sees the same thing, unencoded.
		same(t, "metadata", ask(t, l.h, l.a, ServiceBlob, "GET", "/fs?restype=container", "").Header()["x-ms-meta-k"], []string{"a=b, c"})
		wantStatus(t, "not base64", fs("PATCH", "", "x-ms-properties", "k=%%"), 400, "InvalidHeaderValue")
		wantStatus(t, "no name", fs("PATCH", "", "x-ms-properties", "=YQ=="), 400, "InvalidPropertyName")
		wantStatus(t, "wrong etag", fs("DELETE", "", "If-Match", `"nope"`), 412, "ConditionNotMet")

		ask(t, l.h, l.a, ServiceDFS, "PUT", "/zz?resource=filesystem", "")
		rec = ask(t, l.h, l.a, ServiceDFS, "GET", "/?resource=account&maxResults=1", "")
		if !strings.Contains(rec.Body.String(), `"name":"fs"`) || strings.Contains(rec.Body.String(), `"zz"`) {
			t.Errorf("first page = %s", rec.Body)
		}
		rec = ask(t, l.h, l.a, ServiceDFS, "GET", "/?resource=account&continuation="+url.QueryEscape(rec.Header().Get("x-ms-continuation")), "")
		if strings.Contains(rec.Body.String(), `"fs"`) || !strings.Contains(rec.Body.String(), `"zz"`) {
			t.Errorf("second page = %s", rec.Body)
		}
		wantStatus(t, "delete", fs("DELETE", ""), 202, "")
		rec = fs("GET", "&recursive=true")
		wantStatus(t, "list a deleted one", rec, 404, "FilesystemNotFound")
		if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") || !strings.Contains(rec.Body.String(), `"error":{"code":"FilesystemNotFound"`) {
			t.Errorf("a dfs error is JSON; got %s %s", rec.Header().Get("Content-Type"), rec.Body)
		}
	}
}

func TestAppendsAreTheFileOnlyOnceFlushed(t *testing.T) {
	for _, hns := range []bool{true, false} {
		l := newLake(t, hns)
		wantStatus(t, "create", l.dfs("PUT", "f.txt?resource=file", "", "x-ms-content-type", "text/csv", "x-ms-properties", "k=dg=="), 201, "")
		// Out of order, as a parallel upload sends them.
		wantStatus(t, "append 3", l.dfs("PATCH", "f.txt?action=append&position=3", "def"), 202, "")
		wantStatus(t, "append 0", l.dfs("PATCH", "f.txt?action=append&position=0", "abc"), 202, "")
		same(t, "before the flush", l.dfs("GET", "f.txt", "").Body.String(), "")
		for _, pos := range []string{"2", "4", "7"} {
			wantStatus(t, "flush at "+pos, l.dfs("PATCH", "f.txt?action=flush&position="+pos, ""), 400, "InvalidFlushPosition")
		}
		wantStatus(t, "flush at 3, keeping the rest", l.dfs("PATCH", "f.txt?action=flush&retainUncommittedData=true&position=3", ""), 200, "")
		same(t, "half", l.dfs("GET", "f.txt", "").Body.String(), "abc")
		wantStatus(t, "flush at 6", l.dfs("PATCH", "f.txt?action=flush&position=6", "", "x-ms-content-language", "en"), 200, "")
		same(t, "whole, at the blob endpoint", l.blob("GET", "f.txt", "").Body.String(), "abcdef")
		wantStatus(t, "append inside", l.dfs("PATCH", "f.txt?action=append&position=2", "x"), 400, "InvalidQueryParameterValue")
		wantStatus(t, "no position", l.dfs("PATCH", "f.txt?action=append", "x"), 400, "InvalidQueryParameterValue")

		// Without retain, what was not flushed is gone.
		l.dfs("PATCH", "f.txt?action=append&position=6", "gh")
		l.dfs("PATCH", "f.txt?action=append&position=8", "ij")
		wantStatus(t, "flush at 8", l.dfs("PATCH", "f.txt?action=flush&position=8", ""), 200, "")
		wantStatus(t, "flush at 10", l.dfs("PATCH", "f.txt?action=flush&position=10", ""), 400, "InvalidFlushPosition")
		wantStatus(t, "append and flush at once", l.dfs("PATCH", "f.txt?action=append&flush=true&position=8", "!"), 202, "")

		rec := l.dfs("GET", "f.txt", "", "Range", "bytes=6-")
		same(t, "a range", rec.Body.String(), "gh!")
		same(t, "its status", rec.Code, 206)
		for hdr, want := range map[string]string{"Content-Type": "text/csv", "Content-Language": "en", "x-ms-properties": "k=dg==", "x-ms-resource-type": "file"} {
			same(t, hdr, rec.Header().Get(hdr), want)
		}

		l.blob("PUT", "b.txt", "blob", "x-ms-blob-type", "BlockBlob")
		wantStatus(t, "append to a blob endpoint's file", l.dfs("PATCH", "b.txt?action=append&position=4", "x"), 409, "InvalidFlushOperation")
		same(t, "read it through dfs", l.dfs("GET", "b.txt", "").Body.String(), "blob")
		wantStatus(t, "absent", l.dfs("GET", "none", ""), 404, "PathNotFound")
		wantStatus(t, "append to an absent one", l.dfs("PATCH", "none?action=append&position=0", "x"), 404, "PathNotFound")
	}
}

func TestAnAppendsHashIsChecked(t *testing.T) {
	l := newLake(t, true)
	l.dfs("PUT", "f?resource=file", "")
	wantStatus(t, "wrong MD5", l.dfs("PATCH", "f?action=append&position=0", "abc", "Content-MD5", "AAAA"), 400, "Md5Mismatch")
	wantStatus(t, "right MD5", l.dfs("PATCH", "f?action=append&position=0", "abc", "Content-MD5", "kAFQmDzST7DWlj99KOF/cg=="), 202, "")
	wantStatus(t, "wrong CRC", l.dfs("PATCH", "f?action=append&position=0", "abc", "x-ms-content-crc64", "AAAA"), 400, "Crc64Mismatch")
	wantStatus(t, "right CRC", l.dfs("PATCH", "f?action=append&position=0", "abc", "x-ms-content-crc64", crc64Header([]byte("abc"))), 202, "")
}

func TestSetPropertiesReplacesThemAll(t *testing.T) {
	l := newLake(t, true)
	l.dfs("PUT", "f?resource=file", "", "x-ms-properties", "a=YQ==,b=Yg==", "x-ms-content-md5", "AAAA", "x-ms-cache-control", "no-store")
	before := l.dfs("HEAD", "f", "").Header().Get("ETag")
	wantStatus(t, "set", l.dfs("PATCH", "f?action=setProperties", "", "x-ms-properties", "c=Yw=="), 200, "")
	hd := l.dfs("HEAD", "f", "").Header()
	same(t, "properties", hd.Get("x-ms-properties"), "c=Yw==")
	same(t, "MD5 cleared", hd.Get("Content-MD5"), "")
	same(t, "cache control kept", hd.Get("Cache-Control"), "no-store")
	if hd.Get("ETag") == before {
		t.Error("the ETag did not change")
	}
	if got := l.dfs("HEAD", "f?action=getStatus", "").Header()["X-Ms-Properties"]; got != nil {
		t.Errorf("getStatus returns only system properties; got %q", got)
	}
}

func TestDirectoriesAreReal(t *testing.T) {
	l := newLake(t, true)
	l.put("a/b/f.txt", "hi")
	wantStatus(t, "mkdir", l.dfs("PUT", "empty?resource=directory", ""), 201, "")
	l.blob("PUT", "c/blob.txt", "x", "x-ms-blob-type", "BlockBlob")
	got, _ := l.names("recursive=true")
	same(t, "everything", got, []string{"a/", "a/b/", "a/b/f.txt", "c/", "c/blob.txt", "empty/"})
	got, _ = l.names("recursive=false")
	same(t, "the root", got, []string{"a/", "c/", "empty/"})
	got, _ = l.names("recursive=false&directory=a/b")
	same(t, "a/b", got, []string{"a/b/f.txt"})
	wantStatus(t, "list an absent one", ask(t, l.h, l.a, ServiceDFS, "GET", "/fs?resource=filesystem&recursive=false&directory=zz", ""), 404, "PathNotFound")
	wantStatus(t, "list a file", ask(t, l.h, l.a, ServiceDFS, "GET", "/fs?resource=filesystem&recursive=false&directory=a/b/f.txt", ""), 404, "PathNotFound")

	// They outlive what was in them.
	l.blob("DELETE", "c/blob.txt", "")
	same(t, "an emptied directory", l.dfs("HEAD", "c", "").Header().Get("x-ms-resource-type"), "directory")

	wantStatus(t, "mkdir again", l.dfs("PUT", "a?resource=directory", ""), 201, "")
	got, _ = l.names("recursive=false&directory=a")
	same(t, "what was in it", got, []string{"a/b/"})

	for what, rec := range map[string]*httptest.ResponseRecorder{
		"a file over a directory":  l.dfs("PUT", "a?resource=file", ""),
		"a directory over a file":  l.dfs("PUT", "a/b/f.txt?resource=directory", ""),
		"a file under a file":      l.dfs("PUT", "a/b/f.txt/x?resource=file", ""),
		"appending to a directory": l.dfs("PATCH", "a?action=append&position=0", "x"),
	} {
		wantStatus(t, what, rec, 409, "PathConflict")
	}
	wantStatus(t, "reading a directory", l.dfs("GET", "a", ""), 409, "ResourceTypeMismatch")
	wantStatus(t, "an empty element", l.dfs("PUT", "a//x?resource=file", ""), 400, "InvalidResourceName")
	wantStatus(t, "create if absent", l.dfs("PUT", "a/b/f.txt?resource=file", "", "If-None-Match", "*"), 409, "PathAlreadyExists")
	wantStatus(t, "no resource", l.dfs("PUT", "q", ""), 400, "MissingRequiredQueryParameter")
	wantStatus(t, "a body", l.dfs("PUT", "q?resource=file", "x"), 400, "ContentLengthMustBeZero")
	if l.a.Container("fs").Blob("q") != nil {
		t.Error("a refused create made the file")
	}

	wantStatus(t, "delete a full one", l.dfs("DELETE", "a", ""), 409, "DirectoryNotEmpty")
	wantStatus(t, "recursively", l.dfs("DELETE", "a?recursive=true", ""), 200, "")
	wantStatus(t, "an empty one", l.dfs("DELETE", "empty", ""), 200, "")
	got, _ = l.names("recursive=true")
	same(t, "what is left", got, []string{"c/"})
}

// A sibling whose name begins with the directory's is not inside it, and "/"
// sorts before everything.
func TestADirectoryIsNotItsSiblings(t *testing.T) {
	l := newLake(t, true)
	for _, p := range []string{"d/x", "d-1", "d2/x"} {
		l.put(p, "1")
	}
	got, _ := l.names("recursive=true")
	same(t, "order", got, []string{"d/", "d/x", "d-1", "d2/", "d2/x"})
	l.dfs("DELETE", "d?recursive=true", "")
	got, _ = l.names("recursive=true")
	same(t, "left", got, []string{"d-1", "d2/", "d2/x"})
}

func TestListPathsPages(t *testing.T) {
	for _, hns := range []bool{true, false} {
		l := newLake(t, hns)
		for _, p := range []string{"a/1", "a/2", "b", "c/1"} {
			l.put(p, "1")
		}
		var all []string
		next := ""
		for i := 0; i < 5; i++ {
			got, token := l.names("recursive=false&maxResults=1&continuation=" + url.QueryEscape(next))
			all = append(all, got...)
			if next = token; next == "" {
				break
			}
		}
		same(t, "pages", all, []string{"a/", "b", "c/"})
		got, _ := l.names("recursive=false&beginFrom=b")
		same(t, "beginFrom", got, []string{"b", "c/"})
	}
	l := newLake(t, true)
	wantStatus(t, "beginFrom two levels", ask(t, l.h, l.a, ServiceDFS, "GET", "/fs?resource=filesystem&recursive=false&beginFrom=a/b", ""), 400, "InvalidQueryParameterValue")
	wantStatus(t, "maxResults=0", ask(t, l.h, l.a, ServiceDFS, "GET", "/fs?resource=filesystem&recursive=false&maxResults=0", ""), 400, "OutOfRangeQueryParameterValue")
	wantStatus(t, "no recursive", ask(t, l.h, l.a, ServiceDFS, "GET", "/fs?resource=filesystem", ""), 400, "MissingRequiredQueryParameter")
}

func TestRename(t *testing.T) {
	l := newLake(t, true)
	ask(t, l.h, l.a, ServiceDFS, "PUT", "/two?resource=filesystem", "")
	l.put("d/in/f", "one")
	l.put("d/g", "two")
	l.put("dx", "sibling")
	l.put("over", "old")
	l.dfs("PUT", "empty?resource=directory", "")
	l.dfs("PATCH", "d/g?action=setAccessControl", "", "x-ms-acl", "user::rwx,group::---,other::---")
	mv := func(to, from string, kv ...string) *httptest.ResponseRecorder {
		return ask(t, l.h, l.a, ServiceDFS, "PUT", to+"?mode=legacy", "", append(kv, "x-ms-rename-source", from)...)
	}
	for _, c := range []struct {
		why, to, from string
		status        int
		code          string
	}{
		{"absent", "/fs/n", "/fs/none", 404, "SourcePathNotFound"},
		{"absent filesystem", "/fs/n", "/nofs/x", 404, "SourcePathNotFound"},
		{"no parent", "/fs/no/n", "/fs/d", 404, "RenameDestinationParentPathNotFound"},
		{"into itself", "/fs/d/in/n", "/fs/d", 409, "InvalidRenameSourcePath"},
		{"onto itself", "/fs/d", "/fs/d", 409, "InvalidRenameSourcePath"},
		{"a file onto a directory", "/fs/empty", "/fs/dx", 409, "InvalidSourceOrDestinationResourceType"},
		{"onto a full directory", "/fs/d", "/fs/empty", 409, "PathAlreadyExists"},
		{"under a file", "/fs/dx/n", "/fs/over", 409, "PathConflict"},
		{"a whole URL", "/fs/n", "https://stlake.dfs.storage.nimbus.localhost:4701/fs/dx", 400, "InvalidSourceUri"},
	} {
		wantStatus(t, c.why, mv(c.to, c.from), c.status, c.code)
	}
	wantStatus(t, "only if absent", mv("/fs/over", "/fs/dx", "If-None-Match", "*"), 409, "PathAlreadyExists")
	wantStatus(t, "a source condition", mv("/fs/over", "/fs/dx", "x-ms-source-if-match", `"no"`), 412, "ConditionNotMet")

	wantStatus(t, "a directory, to the other filesystem", mv("/two/moved", "/fs/d"), 201, "")
	got, _ := l.names("recursive=true")
	same(t, "left behind", got, []string{"dx", "empty/", "over"})
	same(t, "its content", ask(t, l.h, l.a, ServiceDFS, "GET", "/two/moved/in/f", "").Body.String(), "one")
	same(t, "its ACL", ask(t, l.h, l.a, ServiceDFS, "HEAD", "/two/moved/g?action=getAccessControl", "").Header().Get("x-ms-acl"), "user::rwx,group::---,other::---")

	// Over a leased file: "the lease is broken".
	wantStatus(t, "lease", l.dfs("POST", "over", "", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1"), 201, "")
	wantStatus(t, "over a file", mv("/fs/over", "/fs/dx"), 201, "")
	same(t, "what is there", l.dfs("GET", "over", "").Body.String(), "sibling")
	same(t, "its lease", l.dfs("HEAD", "over", "").Header().Get("x-ms-lease-status"), "unlocked")

	id := l.dfs("POST", "over", "", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1").Header().Get("x-ms-lease-id")
	wantStatus(t, "a leased source", mv("/fs/n", "/fs/over"), 412, "LeaseIdMissing")
	wantStatus(t, "with its id", mv("/fs/n", "/fs/over", "x-ms-source-lease-id", id), 201, "")
}

func TestALeasedPathIsLocked(t *testing.T) {
	l := newLake(t, true)
	l.put("d/f", "x")
	id := l.dfs("POST", "d/f", "", "x-ms-lease-action", "acquire", "x-ms-lease-duration", "15", "x-ms-proposed-lease-id", "11111111-1111-1111-1111-111111111111").Header().Get("x-ms-lease-id")
	for what, rec := range map[string]*httptest.ResponseRecorder{
		"append":         l.dfs("PATCH", "d/f?action=append&position=1", "y"),
		"set properties": l.dfs("PATCH", "d/f?action=setProperties", ""),
		"set ACL":        l.dfs("PATCH", "d/f?action=setAccessControl", "", "x-ms-permissions", "0700"),
		"create over it": l.dfs("PUT", "d/f?resource=file", ""),
		"delete":         l.dfs("DELETE", "d/f", ""),
		"delete above":   l.dfs("DELETE", "d?recursive=true", ""),
		"the blob side":  l.blob("DELETE", "d/f", ""),
	} {
		wantStatus(t, what, rec, 412, "LeaseIdMissing")
	}
	wantStatus(t, "another id", l.dfs("DELETE", "d/f", "", "x-ms-lease-id", "other"), 412, "LeaseIdMismatch")
	wantStatus(t, "the holder", l.dfs("DELETE", "d/f", "", "x-ms-lease-id", id), 200, "")
	wantStatus(t, "create with a lease", l.dfs("PUT", "n?resource=file", "", "x-ms-proposed-lease-id", id, "x-ms-lease-duration", "-1"), 201, "")
	same(t, "held", l.dfs("HEAD", "n", "").Header().Get("x-ms-lease-state"), "leased")
	wantStatus(t, "a bad duration", l.dfs("PUT", "m?resource=file", "", "x-ms-proposed-lease-id", id, "x-ms-lease-duration", "5"), 400, "InvalidHeaderValue")
}

// The numbers and the inheritance are Microsoft's; see dfsacl.go.
func TestACLs(t *testing.T) {
	l := newLake(t, true)
	const dirACL, fileACL = "user::rwx,group::r-x,other::---", "user::rw-,group::r--,other::---"
	same(t, "root", l.acl("/"), dirACL)
	l.put("d/f", "x")
	same(t, "directory", l.acl("d"), dirACL)
	same(t, "file", l.acl("d/f"), fileACL)
	hd := l.dfs("HEAD", "d/f", "").Header()
	same(t, "owner", hd.Get("x-ms-owner"), "$superuser")
	same(t, "permissions", hd.Get("x-ms-permissions"), "rw-r-----")

	l.dfs("PUT", "p?resource=directory", "", "x-ms-permissions", "0777", "x-ms-umask", "0057", "x-ms-owner", "me", "x-ms-group", "us")
	same(t, "0777 under 0057", l.dfs("HEAD", "p", "").Header().Get("x-ms-permissions"), "rwx-w----")
	same(t, "x-ms-owner", l.dfs("HEAD", "p", "").Header().Get("x-ms-owner"), "me")
	l.dfs("PUT", "p/kid?resource=file", "")
	same(t, "the group comes from the directory", l.dfs("HEAD", "p/kid", "").Header().Get("x-ms-group"), "us")

	// A default ACL is inherited, a directory taking it twice.
	set := func(path, acl string) *httptest.ResponseRecorder {
		return l.dfs("PATCH", path+"?action=setAccessControl", "", "x-ms-acl", acl)
	}
	wantStatus(t, "set", set("d", "user::rwx,group::r-x,other::---,default:user:bob:rwx"), 200, "")
	const def = "default:user::rwx,default:user:bob:rwx,default:group::r-x,default:mask::rwx,default:other::---"
	same(t, "completed", l.acl("d"), dirACL+","+def)
	l.dfs("PUT", "d/sub/deep/f?resource=file", "")
	inherited := strings.ReplaceAll(def, "default:", "")
	same(t, "a directory", l.acl("d/sub/deep"), inherited+","+def)
	same(t, "a file", l.acl("d/sub/deep/f"), inherited)
	same(t, "its short form", l.dfs("HEAD", "d/sub/deep/f", "").Header().Get("x-ms-permissions"), "rwxrwx---+")
	same(t, "one that was there", l.acl("d/f"), fileACL)
	l.blob("PUT", "d/b", "x", "x-ms-blob-type", "BlockBlob")
	same(t, "the blob endpoint's file", l.acl("d/b"), inherited)
	set("d/b", fileACL)
	l.blob("PUT", "d/b", "y", "x-ms-blob-type", "BlockBlob")
	same(t, "written again, it keeps its ACL", l.acl("d/b"), fileACL)

	for _, bad := range []string{"user::rwx,group::r-x", "user::rwz,group::r-x,other::---", "everyone::rwx", "user::rwx",
		"user::rwx,group::r-x,other::---,other::---", "other:bob:rwx,user::rwx,group::rwx,other::---"} {
		wantStatus(t, bad, set("d", bad), 400, "InvalidHeaderValue")
	}
	wantStatus(t, "a default on a file", set("d/f", fileACL+",default:user::rwx"), 400, "InvalidHeaderValue")
	wantStatus(t, "both headers", l.dfs("PATCH", "d?action=setAccessControl", "", "x-ms-acl", dirACL, "x-ms-permissions", "0700"), 400, "InvalidHeaderValue")
	wantStatus(t, "neither", l.dfs("PATCH", "d?action=setAccessControl", ""), 400, "MissingRequiredHeader")
	same(t, "after the refusals", l.acl("d"), dirACL+","+def)

	// chmod on an ACL with a mask changes the mask, and the sticky bit shows.
	wantStatus(t, "chmod", l.dfs("PATCH", "d/sub/deep/f?action=setAccessControl", "", "x-ms-permissions", "rwxr----T"), 200, "")
	same(t, "the mask", l.acl("d/sub/deep/f"), "user::rwx,user:bob:rwx,group::r-x,mask::r--,other::---")
	same(t, "sticky", l.dfs("HEAD", "d/sub/deep/f", "").Header().Get("x-ms-permissions"), "rwxr----T+")
	wantStatus(t, "the root too", l.dfs("PATCH", "/?action=setAccessControl", "", "x-ms-permissions", "0755"), 200, "")
	same(t, "root", l.acl("/"), "user::rwx,group::r-x,other::r-x")
	long := dirACL
	for i := 0; i < 30; i++ {
		long += ",user:u" + itoa(i) + ":r--"
	}
	wantStatus(t, "33 entries", set("d", long), 400, "InvalidHeaderValue")
}

func TestACLsChangeRecursively(t *testing.T) {
	l := newLake(t, true)
	l.put("d/a", "x")
	l.put("d/s/b", "x")
	l.put("dz", "x")
	rec := func(q, acl string) (dirs, files int, next string) {
		t.Helper()
		r := l.dfs("PATCH", "d?action=setAccessControlRecursive&"+q, "", "x-ms-acl", acl)
		if r.Code != 200 {
			t.Fatalf("%s = %d %s", q, r.Code, r.Body)
		}
		var out struct{ DirectoriesSuccessful, FilesSuccessful int }
		_ = json.Unmarshal(r.Body.Bytes(), &out)
		return out.DirectoriesSuccessful, out.FilesSuccessful, r.Header().Get("x-ms-continuation")
	}
	dirs, files, next := rec("mode=modify", "user:bob:r-x,default:user:bob:r-x")
	same(t, "changed", []any{dirs, files, next}, []any{2, 2, ""})
	same(t, "a directory", l.acl("d/s"), "user::rwx,user:bob:r-x,group::r-x,mask::r-x,other::---,default:user::rwx,default:user:bob:r-x,default:group::r-x,default:mask::r-x,default:other::---")
	same(t, "a file has no default", l.acl("d/s/b"), "user::rw-,user:bob:r-x,group::r--,mask::r-x,other::---")
	same(t, "the sibling", l.acl("dz"), "user::rw-,group::r--,other::---")

	rec("mode=remove", "user:bob,mask:,default:user:bob:,default:mask:")
	same(t, "removed", l.acl("d/s/b"), "user::rw-,group::r--,other::---")
	rec("mode=set", "user::r--,group::r--,other::r--")
	same(t, "set", l.acl("d/s/b"), "user::r--,group::r--,other::r--")
	if got := l.acl("d/s"); !strings.HasPrefix(got, "user::r--,group::r--,other::r--,default:user::rwx") {
		t.Errorf("setting the access scope changed the default one: %s", got)
	}

	// A page at a time: d, d/a, d/s, d/s/b.
	dirs, files, next = rec("mode=modify&maxRecords=3", "other::---")
	same(t, "first page", []int{dirs, files}, []int{2, 1})
	same(t, "not yet", l.acl("d/s/b"), "user::r--,group::r--,other::r--")
	dirs, files, next = rec("mode=modify&maxRecords=3&continuation="+url.QueryEscape(next), "other::---")
	same(t, "second page", []any{dirs, files, next}, []any{0, 1, ""})
	same(t, "now", l.acl("d/s/b"), "user::r--,group::r--,other::---")

	bad := func(q, acl string) *httptest.ResponseRecorder {
		return l.dfs("PATCH", "d?action=setAccessControlRecursive&"+q, "", "x-ms-acl", acl)
	}
	wantStatus(t, "removing the owner", bad("mode=remove", "user:"), 400, "InvalidHeaderValue")
	wantStatus(t, "permissions on a remove", bad("mode=remove", "user:bob:rwx"), 400, "InvalidHeaderValue")
	wantStatus(t, "set without other", bad("mode=set", "user::rwx,group::rwx"), 400, "InvalidHeaderValue")
	wantStatus(t, "no mode", bad("", "user::rwx"), 400, "InvalidQueryParameterValue")
}

func TestThePlainAccountHasNoDirectories(t *testing.T) {
	l := newLake(t, false)
	l.put("a/f", "x")
	for what, rec := range map[string]*httptest.ResponseRecorder{
		"mkdir":           l.dfs("PUT", "d?resource=directory", ""),
		"rename":          l.dfs("PUT", "g?mode=legacy", "", "x-ms-rename-source", "/fs/a/f"),
		"get ACL":         l.dfs("HEAD", "a/f?action=getAccessControl", ""),
		"set ACL":         l.dfs("PATCH", "a/f?action=setAccessControl", "", "x-ms-permissions", "0700"),
		"set recursively": l.dfs("PATCH", "a/f?action=setAccessControlRecursive&mode=set", "", "x-ms-acl", "user::rwx"),
		"umask on create": l.dfs("PUT", "g?resource=file", "", "x-ms-umask", "0000"),
	} {
		wantStatus(t, what, rec, 400, "HierarchicalNamespaceNotEnabled")
	}
	got, _ := l.names("recursive=true")
	same(t, "the files", got, []string{"a/f"})
	got, _ = l.names("recursive=false")
	same(t, "a prefix reads as a directory", got, []string{"a/"})
	same(t, "x-ms-owner", l.dfs("HEAD", "a/f", "").Header().Get("x-ms-owner"), "")
	wantStatus(t, "the prefix is not there", l.dfs("HEAD", "a", ""), 404, "PathNotFound")
}

func TestWhatTheBlobEndpointMayNotDoToAHierarchy(t *testing.T) {
	l := newLake(t, true)
	l.put("d/f", "x")
	l.dfs("PUT", "e?resource=directory", "", "x-ms-properties", "k=dg==")
	for _, c := range []struct {
		why  string
		rec  *httptest.ResponseRecorder
		code int
		err  string
	}{
		{"a page blob", l.blob("PUT", "p", "", "x-ms-blob-type", "PageBlob", "x-ms-blob-content-length", "512"), 409, "InvalidOperation"},
		{"page ranges", l.blob("GET", "d/f?comp=pagelist", ""), 409, "InvalidOperation"},
		{"a full directory", l.blob("DELETE", "d", ""), 409, "DirectoryNotEmpty"},
		{"a blob over a directory", l.blob("PUT", "d", "x", "x-ms-blob-type", "BlockBlob"), 409, "ResourceTypeMismatch"},
		{"a blob under a file", l.blob("PUT", "d/f/x", "x", "x-ms-blob-type", "BlockBlob"), 409, "ResourceTypeMismatch"},
		{"a block under a file", l.blob("PUT", "d/f/x?comp=block&blockid=YQ==", "x"), 409, "ResourceTypeMismatch"},
		{"a block onto a dfs file", l.blob("PUT", "d/f?comp=block&blockid=YQ==", "x"), 409, "InvalidOperation"},
		{"a snapshot of a directory", l.blob("PUT", "d?comp=snapshot", ""), 409, "ResourceTypeMismatch"},
		{"an empty element", l.blob("PUT", "d//x", "x", "x-ms-blob-type", "BlockBlob"), 400, "InvalidResourceName"},
		{"expiry", l.blob("PUT", "d/f?comp=expiry", "", "x-ms-expiry-option", "NeverExpire"), 400, "UnsupportedQueryParameter"},
		// Served since 2026-12-20 (hnssoftdelete_test.go): f is not deleted.
		{"undelete", l.dfs("PUT", "d/f?comp=undelete", ""), 404, "PathNotFound"},
		{"expiry on create", l.dfs("PUT", "n?resource=file", "", "x-ms-expiry-option", "RelativeToNow"), 400, "UnsupportedHeader"},
		{"deleted paths", ask(t, l.h, l.a, ServiceBlob, "GET", "/fs?restype=container&comp=list&showonly=deleted", ""), 200, ""},
		{"another delimiter", ask(t, l.h, l.a, ServiceBlob, "GET", "/fs?restype=container&comp=list&delimiter=-", ""), 400, "InvalidQueryParameterValue"},
	} {
		wantStatus(t, c.why, c.rec, c.code, c.err)
	}
	wantStatus(t, "Put Blob replaces a dfs file", l.blob("PUT", "d/f", "new", "x-ms-blob-type", "BlockBlob"), 201, "")
	same(t, "its content", l.dfs("GET", "d/f", "").Body.String(), "new")

	// A copy is the blob endpoint's own file, and takes its new directory's ACL.
	l.put("src", "x")
	l.dfs("PATCH", "src?action=setAccessControl", "", "x-ms-permissions", "0777")
	wantStatus(t, "copy", l.blob("PUT", "d/copy", "", copySourceHeader, "https://stlake.blob."+l.h.Suffix+"/fs/src"), 202, "")
	same(t, "its ACL", l.acl("d/copy"), "user::rw-,group::r--,other::---")
	wantStatus(t, "append to it", l.dfs("PATCH", "d/copy?action=append&position=1", "y"), 409, "InvalidFlushOperation")
	wantStatus(t, "snapshot", l.blob("PUT", "d/copy?comp=snapshot", ""), 201, "")
	wantStatus(t, "delete what has snapshots", l.dfs("DELETE", "d?recursive=true", ""), 409, "SnapshotsPresent")
	l.blob("DELETE", "d/copy", "", "x-ms-delete-snapshots", "include")
	l.dfs("DELETE", "src", "")

	list := func(q string) string {
		return ask(t, l.h, l.a, ServiceBlob, "GET", "/fs?restype=container&comp=list"+q, "").Body.String()
	}
	flat := list("")
	for _, want := range []string{"<Name>d</Name>", "<Name>d/f</Name>", "<Name>e</Name>", "<ResourceType>directory</ResourceType>"} {
		if !strings.Contains(flat, want) {
			t.Errorf("a flat listing has the directories too; no %s in %s", want, flat)
		}
	}
	if strings.Contains(flat, "<Acl>") || !strings.Contains(list("&include=permissions"), "<Acl>user::rwx,group::r-x,other::---</Acl>") {
		t.Error("the ACL is listed when include=permissions asks, and only then")
	}
	tree := list("&delimiter=/")
	if strings.Contains(tree, "<Blob>") || strings.Count(tree, "<BlobPrefix>") != 2 || !strings.Contains(tree, "<Name>e/</Name>") {
		t.Errorf("with a delimiter a directory is a prefix, once, even empty; got %s", tree)
	}
	hd := l.blob("HEAD", "e", "").Header()
	same(t, "a directory's type", hd.Get("x-ms-resource-type"), "directory")
	same(t, "its metadata", hd["x-ms-meta-k"], []string{"v"})
	wantStatus(t, "an empty directory", l.blob("DELETE", "e", ""), 202, "")
}

func TestAHierarchySurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := store.CreateAccount("stlake")
	h := NewHandler(store)
	h.Suffix = "storage.nimbus.localhost:4701"
	h.AccountSettings = func(string) AccountSettings { return AccountSettings{HNS: true} }
	ask(t, h, a, ServiceDFS, "PUT", "/fs?resource=filesystem", "")
	l := lakeT{t, h, a}
	l.put("d/f", "x")
	l.dfs("PUT", "e?resource=directory", "")
	l.dfs("PATCH", "d/f?action=setProperties", "", "x-ms-content-encoding", "br", "x-ms-content-language", "es", "x-ms-content-disposition", "inline")
	l.dfs("PATCH", "e?action=setAccessControl", "", "x-ms-acl", "user::r--,group::---,other::---")
	l.dfs("PATCH", "/?action=setAccessControl", "", "x-ms-owner", "me")

	h.store = NewStore()
	if err := h.store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	l.a = h.store.Account("stlake")
	got, _ := l.names("recursive=true")
	same(t, "paths", got, []string{"d/", "d/f", "e/"})
	same(t, "ACL", l.acl("e"), "user::r--,group::---,other::---")
	same(t, "the root's owner", l.dfs("HEAD", "/", "").Header().Get("x-ms-owner"), "me")
	hd := l.dfs("GET", "d/f", "").Header()
	same(t, "content settings", []string{hd.Get("Content-Encoding"), hd.Get("Content-Language"), hd.Get("Content-Disposition")}, []string{"br", "es", "inline"})
	wantStatus(t, "still a dfs file", l.dfs("PATCH", "d/f?action=append&flush=true&position=1", "y"), 202, "")
}

// --- who may ---------------------------------------------------------------

func (l lakeT) sas(method, path, perms, resource, signed, depth string, kv ...string) *httptest.ResponseRecorder {
	l.t.Helper()
	tok := &sasToken{perms: perms, expiry: sasFar, resource: resource, dirDepth: depth}
	q := sasQuery(l.t, l.a, tok, sasService, "fs", signed)
	if depth != "" {
		q += "&sdd=" + depth
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	req := httptest.NewRequest(method, "/fs"+path+sep+q, strings.NewReader(""))
	req.Host = "stlake.dfs." + l.h.Suffix
	for i := 0; i+1 < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	rec := httptest.NewRecorder()
	l.h.Serve(rec, req, Target{Account: "stlake", Service: ServiceDFS})
	return rec
}

// Each operation, the letters that permit it, and that every other is refused.
func TestWhichSASLetterADFSOperationNeeds(t *testing.T) {
	for _, c := range []struct {
		method, path, any string
		kv                []string
	}{
		{"GET", "?resource=filesystem&recursive=true", "l", nil},
		{"PUT", "/n?resource=file", "cw", nil},
		{"PUT", "/n?resource=directory", "cw", nil},
		{"PATCH", "/d/f?action=append&position=1", "wa", nil},
		{"PATCH", "/d/f?action=flush&position=1", "wa", nil},
		{"PATCH", "/d/f?action=setProperties", "w", nil},
		{"PATCH", "/d/f?action=setAccessControl", "p", []string{"x-ms-permissions", "0700"}},
		{"PATCH", "/d/f?action=setAccessControl", "o", []string{"x-ms-owner", "me"}},
		{"PATCH", "/d?action=setAccessControlRecursive&mode=modify", "p", []string{"x-ms-acl", "other::---"}},
		{"GET", "/d/f", "r", nil},
		{"HEAD", "/d/f", "r", nil},
		{"HEAD", "/d/f?action=getStatus", "re", nil},
		{"HEAD", "/d/f?action=getAccessControl", "e", nil},
		{"POST", "/d/f", "w", []string{"x-ms-lease-action", "acquire", "x-ms-lease-duration", "15"}},
		{"DELETE", "/d/f", "d", nil},
	} {
		for _, letter := range "racwdlmeop" {
			l := newLake(t, true)
			l.put("d/f", "x")
			rec := l.sas(c.method, c.path, string(letter), "c", "", "", c.kv...)
			allowed := rec.Code < 300
			if allowed != strings.ContainsRune(c.any, letter) {
				t.Errorf("%s %s with sp=%c = %d %s, want allowed %v", c.method, c.path, letter, rec.Code, rec.Body, !allowed)
			}
		}
	}
	// A new path given to somebody needs the owner's letter as well.
	for perms, want := range map[string]int{"w": 403, "wo": 201} {
		l := newLake(t, true)
		if rec := l.sas("PUT", "/n?resource=file", perms, "c", "", "", "x-ms-owner", "me"); rec.Code != want {
			t.Errorf("create with an owner and sp=%s = %d, want %d", perms, rec.Code, want)
		}
	}
	// Owner and permissions together need both letters.
	for perms, want := range map[string]int{"o": 403, "p": 403, "op": 200} {
		l := newLake(t, true)
		l.put("d/f", "x")
		if rec := l.sas("PATCH", "/d/f?action=setAccessControl", perms, "c", "", "", "x-ms-owner", "me", "x-ms-permissions", "0700"); rec.Code != want {
			t.Errorf("owner and permissions with sp=%s = %d, want %d", perms, rec.Code, want)
		}
	}
}

func TestADirectorySASReachesItsDirectoryOnly(t *testing.T) {
	l := newLake(t, true)
	l.put("d1/d2/f", "in")
	l.put("d1/d2x/f", "out")
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/d1/d2/f", 200},
		{"GET", "/d1/d2x/f", 403},
		{"GET", "?resource=filesystem&recursive=true&directory=d1/d2", 200},
		{"GET", "?resource=filesystem&recursive=true&directory=d1/d2x", 403},
		{"GET", "?resource=filesystem&recursive=true", 403},
		// prefix is the blob endpoint's word, and names nothing here.
		{"GET", "?resource=filesystem&recursive=true&prefix=d1/d2", 403},
		{"HEAD", "?resource=filesystem", 403},
	} {
		if rec := l.sas(c.method, c.path, "rl", "d", "d1/d2", "2"); rec.Code != c.want {
			t.Errorf("%s %s = %d %s, want %d", c.method, c.path, rec.Code, rec.Body, c.want)
		}
	}
	// A SAS for one path does not reach what is under it.
	if rec := l.sas("DELETE", "/d1?recursive=true", "d", "b", "d1", ""); rec.Code != 403 {
		t.Errorf("deleting a directory with a SAS for one blob = %d", rec.Code)
	}
}

// A rename is two requests as far as a SAS is concerned.
func TestARenamesSourceNeedsItsOwnPermission(t *testing.T) {
	for _, c := range []struct {
		why, perms, srcPerms string
		want                 int
	}{
		{"one token that writes and moves", "wm", "", 201},
		{"one token that writes and deletes", "cd", "", 201},
		{"one token that only writes", "w", "", 403},
		{"the source's own token", "w", "m", 201},
		{"a source token that only reads", "wm", "r", 403},
		{"a token that only moves", "m", "", 403},
	} {
		l := newLake(t, true)
		l.put("f", "x")
		src := "/fs/f"
		if c.srcPerms != "" {
			src += "?" + sasQuery(t, l.a, &sasToken{perms: c.srcPerms, expiry: sasFar, resource: "c"}, sasService, "fs", "")
		}
		if rec := l.sas("PUT", "/g?mode=legacy", c.perms, "c", "", "", "x-ms-rename-source", src); rec.Code != c.want {
			t.Errorf("%s = %d %s, want %d", c.why, rec.Code, rec.Body, c.want)
		}
	}
	// Named without permission, an absent source and one that is there answer alike.
	l := newLake(t, true)
	if rec := l.sas("PUT", "/g?mode=legacy", "w", "c", "", "", "x-ms-rename-source", "/fs/none"); rec.Code != 403 {
		t.Errorf("an absent source without permission = %d", rec.Code)
	}
}

// as sends a request with a bearer token naming oid.
func (l lakeT) as(oid, method, path string, kv ...string) *httptest.ResponseRecorder {
	l.t.Helper()
	req := httptest.NewRequest(method, "/fs"+path, strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer "+jwtFor(oid))
	for i := 0; i+1 < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	rec := httptest.NewRecorder()
	l.h.Serve(rec, req, Target{Account: "stlake", Service: ServiceDFS})
	return rec
}

func jwtFor(oid string) string {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	return enc(`{"alg":"none"}`) + "." + enc(`{"oid":"`+oid+`","tid":"t"}`) + "."
}

// The actions asked for, and the owner's exception: Storage Blob Data
// Contributor "can modify the ACL of items that are owned by the security
// principal".
func TestWhatADFSOperationAsksOfAPrincipal(t *testing.T) {
	granted := map[string]bool{}
	l := newLake(t, true)
	l.put("d/f", "x")
	l.h.Authorize = func(r RBACRequest) (bool, string) {
		return granted[strings.TrimPrefix(strings.TrimPrefix(r.Action, actBlobs), actContainers+"/")] == true, "no role"
	}
	const write, perm, owner = "write", "modifyPermissions/action", "manageOwnership/action"
	chmod := []string{"x-ms-permissions", "0700"}
	for _, c := range []struct {
		why, method, path string
		kv                []string
		roles             string
		want              int
	}{
		{"read", "GET", "/d/f", nil, "read", 200},
		{"read without", "GET", "/d/f", nil, write, 403},
		{"list", "GET", "?resource=filesystem&recursive=true", nil, "read", 200},
		{"get ACL", "HEAD", "/d/f?action=getAccessControl", nil, "read", 200},
		{"make a new file", "PUT", "/d/mine?resource=file", nil, "add/action", 201},
		{"replace one", "PUT", "/d/f?resource=file", nil, "add/action", 403},
		{"flush", "PATCH", "/d/f?action=flush&position=1", nil, write, 200},
		{"chmod somebody else's", "PATCH", "/d/f?action=setAccessControl", chmod, write, 403},
		{"chmod their own", "PATCH", "/d/mine?action=setAccessControl", chmod, write, 200},
		{"chown their own", "PATCH", "/d/mine?action=setAccessControl", []string{"x-ms-owner", "x"}, write, 403},
		{"recursively, where some is another's", "PATCH", "/d?action=setAccessControlRecursive&mode=modify", []string{"x-ms-acl", "other::---"}, write, 403},
		{"chmod with the action", "PATCH", "/d/f?action=setAccessControl", chmod, perm, 200},
		{"chown with the action", "PATCH", "/d/f?action=setAccessControl", []string{"x-ms-owner", "x"}, owner, 200},
		{"rename", "PUT", "/d/g?mode=legacy", []string{"x-ms-rename-source", "/fs/d/f"}, write, 403},
		{"rename with move", "PUT", "/d/g?mode=legacy", []string{"x-ms-rename-source", "/fs/d/f"}, "write move/action", 201},
		{"delete", "DELETE", "/d/g", nil, "delete", 200},
	} {
		granted = map[string]bool{}
		for _, a := range strings.Fields(c.roles) {
			granted[a] = true
		}
		if rec := l.as("alice", c.method, c.path, c.kv...); rec.Code != c.want {
			t.Errorf("%s = %d %s, want %d", c.why, rec.Code, rec.Body, c.want)
		}
	}
	// What a principal makes is theirs, and what was there is not.
	granted = map[string]bool{"read": true, write: true}
	l.as("alice", "PUT", "/d/new/f?resource=file")
	for path, want := range map[string]string{"/d": superuser, "/d/new": "alice", "/d/new/f": "alice"} {
		same(t, "owner of "+path, l.as("alice", "HEAD", path).Header().Get("x-ms-owner"), want)
	}
	// Unless the request names another owner, which it needs an action for.
	give := []string{"x-ms-owner", "carol"}
	same(t, "giving a file away", l.as("alice", "PUT", "/d/given?resource=file", give...).Code, 403)
	granted[owner] = true
	same(t, "giving it with the action", l.as("alice", "PUT", "/d/given?resource=file", give...).Code, 201)
	same(t, "its owner", l.as("alice", "HEAD", "/d/given").Header().Get("x-ms-owner"), "carol")
	// Theirs at the top and another's below.
	ask(t, l.h, l.a, ServiceDFS, "PUT", "/fs/d/new/theirs?resource=file", "")
	granted = map[string]bool{write: true}
	all := func() int {
		return l.as("alice", "PATCH", "/d/new?action=setAccessControlRecursive&mode=modify", "x-ms-acl", "other::---").Code
	}
	same(t, "a tree with another's file in it", all(), 403)
	ask(t, l.h, l.a, ServiceDFS, "DELETE", "/fs/d/new/theirs", "")
	same(t, "a tree all theirs", all(), 200)

	// An ACL on the file is no way to it: the root directory is closed to bob.
	granted = map[string]bool{}
	ask(t, l.h, l.a, ServiceDFS, "PATCH", "/fs/d/new/f?action=setAccessControl", "", "x-ms-acl", "user::rwx,user:bob:rwx,group::rwx,other::rwx")
	if rec := l.as("bob", "GET", "/d/new/f"); rec.Code != 403 {
		t.Errorf("bob read through a directory that is closed: %d", rec.Code)
	}
}

func TestAnonymousReadsOfAPublicFilesystem(t *testing.T) {
	l := newLake(t, true)
	l.put("f", "x")
	get := func(method, path string) int {
		rec := httptest.NewRecorder()
		l.h.Serve(rec, httptest.NewRequest(method, "/fs"+path, nil), Target{Account: "stlake", Service: ServiceDFS})
		return rec.Code
	}
	same(t, "private", get("GET", "/f"), 404)
	l.a.Container("fs").SetAccess("blob", nil)
	same(t, "a public blob", get("GET", "/f"), 200)
	same(t, "the list", get("GET", "?resource=filesystem&recursive=true"), 403)
	same(t, "its ACL", get("HEAD", "/f?action=getAccessControl"), 403)
	same(t, "a write", get("DELETE", "/f"), 403)
	l.a.Container("fs").SetAccess("container", nil)
	same(t, "a public list", get("GET", "?resource=filesystem&recursive=true"), 200)
}

func TestDFSWritesAreEvents(t *testing.T) {
	l := newLake(t, true)
	var got []string
	l.h.OnBlobEvent = func(e BlobEvent) { got = append(got, e.Type+" "+e.API+" "+e.Blob) }
	l.put("f", "x")
	l.dfs("DELETE", "f", "")
	same(t, "events", got, []string{"BlobCreated CreateFile f", "BlobCreated FlushWithClose f", "BlobDeleted DeleteFile f"})
}

// Two writes in one tick of the clock are two versions. Red on CI's Windows leg
// on 2026-12-19, where the clock is coarse; here the tick is held still.
func TestTwoWritesInOneTickHaveTwoETags(t *testing.T) {
	now := lastETag.Load() + 1000
	if a, b := etagAt(now), etagAt(now); a == b {
		t.Errorf("both writes answered %s", a)
	}
}
