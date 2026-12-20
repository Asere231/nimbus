package storage

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func newVersioned(t *testing.T) *keeper {
	k := newKeeper(t, 0)
	k.set.Versioning = true
	return k
}

// write puts a blob and returns the version id the answer names.
func (k *keeper) write(name, body string) string {
	k.t.Helper()
	k.now = k.now.Add(time.Second)
	rec := blobCall(k.t, k.h, k.a, "PUT", "/disks/"+name, body, map[string]string{"x-ms-blob-type": "BlockBlob"})
	if rec.Code != 201 {
		k.t.Fatalf("PUT %s = %d %s", name, rec.Code, rec.Body)
	}
	return rec.Header().Get("x-ms-version-id")
}

func at(name, version string) string {
	return "/disks/" + name + "?versionid=" + url.QueryEscape(version)
}

// history is the bytes of every version, oldest first, the current one with *.
func (k *keeper) history(name string) string {
	k.t.Helper()
	body := k.want(200, "GET", "/disks?restype=container&comp=list&include=versions&prefix="+name, nil).Body.String()
	var out []string
	for _, e := range strings.Split(body, "<Blob>")[1:] {
		_, rest, _ := strings.Cut(e, "<VersionId>")
		id, _, _ := strings.Cut(rest, "<")
		if id == "" {
			out = append(out, "none")
			continue
		}
		s := k.want(200, "GET", at(name, id), nil).Body.String()
		if strings.Contains(e, "<IsCurrentVersion>true</IsCurrentVersion>") {
			s += "*"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func (k *keeper) hist(name, want string) {
	k.t.Helper()
	if got := k.history(name); got != want {
		k.t.Errorf("%s has versions %q, want %q", name, got, want)
	}
}

func TestEveryWriteKeepsWhatItReplacedAsAVersion(t *testing.T) {
	k := newVersioned(t)
	v1 := k.write("a", "one")
	v2 := k.write("a", "two")
	if v1 == "" || v1 == v2 || !snapshotTimeShape.MatchString(v1) {
		t.Fatalf("versions %q and %q", v1, v2)
	}
	k.hist("a", "one two*")
	k.lists("", "a")
	rec := k.want(200, "GET", "/disks/a", nil)
	if rec.Body.String() != "two" || rec.Header().Get("x-ms-version-id") != v2 || rec.Header().Get("x-ms-is-current-version") != "true" {
		t.Errorf("the blob: %s %v", rec.Body, rec.Header())
	}
	if rec := k.want(200, "HEAD", at("a", v1), nil); rec.Header().Get("x-ms-is-current-version") != "" || rec.Header().Get("x-ms-version-id") != v1 {
		t.Errorf("the previous version: %v", rec.Header())
	}
	k.reads(at("a", v2), "two")
	// A block list and metadata make one too.
	blobCall(t, k.h, k.a, "PUT", "/disks/a?comp=block&blockid=MDE=", "three", nil)
	k.hist("a", "one two*")
	if rec := blobCall(t, k.h, k.a, "PUT", "/disks/a?comp=blocklist", `<BlockList><Latest>MDE=</Latest></BlockList>`, nil); rec.Header().Get("x-ms-version-id") == "" {
		t.Errorf("Put Block List: %d %v", rec.Code, rec.Header())
	}
	k.hist("a", "one two three*")
	old := k.want(200, "GET", "/disks/a", nil).Header().Get("x-ms-version-id")
	if id := k.want(200, "PUT", "/disks/a?comp=metadata", map[string]string{"x-ms-meta-k": "v"}).Header().Get("x-ms-version-id"); id == "" || id == old {
		t.Errorf("Set Blob Metadata answers version %q, after %q", id, old)
	}
	k.hist("a", "one two three three*")
	if h := k.want(200, "HEAD", at("a", old), nil).Header(); len(h["x-ms-meta-k"]) != 0 {
		t.Errorf("the metadata reached the previous version: %v", h)
	}
	if h := k.want(200, "HEAD", "/disks/a", nil).Header(); len(h["x-ms-meta-k"]) != 1 {
		t.Errorf("the blob has no metadata: %v", h)
	}
	// Properties, tier and tags change the version that is there.
	k.want(200, "PUT", "/disks/a?comp=properties", map[string]string{"x-ms-blob-content-type": "a/b"})
	k.want(200, "PUT", "/disks/a?comp=tier", map[string]string{"x-ms-access-tier": "Cool"})
	k.hist("a", "one two three three*")
}

func TestPagesAndAppendsDoNotReachAPreviousVersion(t *testing.T) {
	k := newVersioned(t)
	k.want(201, "PUT", "/disks/p", map[string]string{"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "512"})
	page := func(b byte) {
		t.Helper()
		rec := blobCall(t, k.h, k.a, "PUT", "/disks/p?comp=page", strings.Repeat(string(rune(b)), 512),
			map[string]string{"x-ms-page-write": "update", "x-ms-range": "bytes=0-511"})
		if rec.Code != 201 {
			t.Fatal(rec.Body)
		}
	}
	page('a')
	v := k.want(200, "HEAD", "/disks/p", nil).Header().Get("x-ms-version-id")
	k.want(200, "PUT", "/disks/p?comp=metadata", map[string]string{"x-ms-meta-k": "v"})
	page('b')
	if got := k.do("GET", at("p", v), nil).Body.String(); got != strings.Repeat("a", 512) {
		t.Errorf("the previous version now starts %q", got[:3])
	}
	if n := len(k.a.Container("disks").versions["p"]); n != 1 {
		t.Errorf("%d previous versions, want 1: a page write makes none", n)
	}
}

func TestASnapshotMakesAVersion(t *testing.T) {
	k := newVersioned(t)
	v1 := k.write("a", "one")
	rec := k.want(201, "PUT", "/disks/a?comp=snapshot", nil)
	if id := rec.Header().Get("x-ms-version-id"); id == "" || id == v1 {
		t.Errorf("version %q, after %q", id, v1)
	}
	k.hist("a", "one one*")
	k.lists("snapshots", "a+s a")
}

func TestDeletingAVersionedBlob(t *testing.T) {
	k := newVersioned(t)
	v1, v2 := k.write("a", "one"), k.write("a", "two")
	k.want(403, "DELETE", at("a", v2), nil)
	if got := k.want(202, "DELETE", "/disks/a", nil).Header().Get("x-ms-delete-type-permanent"); got != "false" {
		t.Errorf("permanent %q", got)
	}
	k.want(404, "GET", "/disks/a", nil)
	k.lists("", "")
	k.lists("deleted", "")
	k.hist("a", "one two")
	body := k.do("GET", "/disks?restype=container&comp=list&include=deletedwithversions", nil).Body.String()
	if !strings.Contains(body, "<HasVersionsOnly>true</HasVersionsOnly>") || strings.Count(body, "<Blob>") != 1 {
		t.Errorf("deletedwithversions: %s", body)
	}
	if got := k.want(202, "DELETE", at("a", v1), nil).Header().Get("x-ms-delete-type-permanent"); got != "true" {
		t.Errorf("a version with soft delete off: permanent %q", got)
	}
	k.want(404, "GET", at("a", v1), nil)
	k.want(404, "DELETE", at("a", v1), nil)
	k.hist("a", "two")
	// What was the current one is had back by copying it.
	src := "https://stnimbus.blob.storage.nimbus.localhost:4701" + at("a", v2)
	rec := ask(t, k.h, k.a, ServiceBlob, "PUT", "/disks/a", "", "x-ms-copy-source", src)
	if rec.Code != 202 || rec.Header().Get("x-ms-version-id") == "" {
		t.Fatalf("copy: %d %s", rec.Code, rec.Body)
	}
	k.hist("a", "two two*")
}

func TestVersionsWithSoftDelete(t *testing.T) {
	k := newVersioned(t)
	k.set.BlobRetention, k.set.PermanentDelete = 7, true
	v1, v2 := k.write("a", "one"), k.write("a", "two")
	k.lists("snapshots,deleted", "a") // no soft-deleted snapshot
	if got := k.want(202, "DELETE", at("a", v1), nil).Header().Get("x-ms-delete-type-permanent"); got != "false" {
		t.Errorf("permanent %q", got)
	}
	k.want(404, "GET", at("a", v1), nil)
	k.hist("a", "two*")
	k.lists("versions,deleted", "a+d a")
	k.want(200, "PUT", "/disks/a?comp=undelete", nil)
	k.hist("a", "one two*")
	// Undelete does not make a previous version the current one.
	k.want(202, "DELETE", "/disks/a", nil)
	k.want(202, "DELETE", at("a", v2), nil)
	k.want(200, "PUT", "/disks/a?comp=undelete", nil)
	k.hist("a", "one two")
	k.want(404, "GET", "/disks/a", nil)
	// For good, and by time.
	k.want(409, "DELETE", at("a", v1)+"&deletetype=permanent", nil)
	k.want(202, "DELETE", at("a", v1), nil)
	k.want(202, "DELETE", at("a", v2), nil)
	k.want(202, "DELETE", at("a", v1)+"&deletetype=permanent", nil)
	k.lists("versions,deleted", "a+d")
	k.now = k.now.Add(8 * 24 * time.Hour)
	k.lists("versions,deleted", "")
}

// Soft-deleted versions do not hold the name to their type, and do not come
// back beside a blob of another.
func TestAnotherTypeOverSoftDeletedVersions(t *testing.T) {
	k := newVersioned(t)
	k.set.BlobRetention = 7
	v := k.write("a", "one")
	k.want(202, "DELETE", "/disks/a", nil)
	k.want(202, "DELETE", at("a", v), nil)
	k.want(201, "PUT", "/disks/a", map[string]string{"x-ms-blob-type": "AppendBlob"})
	k.lists("versions,deleted", "a")
	k.want(200, "PUT", "/disks/a?comp=undelete", nil)
	k.lists("versions", "a")
}

func TestABlobFromBeforeVersioningAndAfter(t *testing.T) {
	k := newKeeper(t, 0)
	k.put("a", "before")
	if h := k.do("HEAD", "/disks/a", nil).Header(); h.Get("x-ms-version-id") != "" {
		t.Errorf("a version without versioning: %v", h)
	}
	created := k.a.Container("disks").Blob("a").Created
	k.now = created.Add(time.Minute)
	k.set.Versioning = true
	k.write("a", "during")
	k.hist("a", "before during*")
	if got := k.a.Container("disks").versions["a"][0].Version; got != created.Truncate(snapshotTick).Format(snapshotLayout) {
		t.Errorf("its version id %s is not its creation time %s", got, created)
	}
	k.set.Versioning = false
	if v := k.write("a", "after"); v != "" {
		t.Errorf("a write after it was turned off made version %s", v)
	}
	k.hist("a", "before during none")
	k.write("a", "later")
	k.hist("a", "before during none")
	// Deleting that one is final, and the versions stay.
	if got := k.want(202, "DELETE", "/disks/a", nil).Header().Get("x-ms-delete-type-permanent"); got != "true" {
		t.Errorf("permanent %q", got)
	}
	k.hist("a", "before during")
}

func TestAllVersionsAreOneBlobType(t *testing.T) {
	k := newVersioned(t)
	v := k.write("a", "one")
	page := map[string]string{"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "512"}
	appendBlob := map[string]string{"x-ms-blob-type": "AppendBlob"}
	for _, hdr := range []map[string]string{page, appendBlob} {
		if rec := k.want(409, "PUT", "/disks/a", hdr); errorCode(rec.Body.String()) != "InvalidBlobType" {
			t.Errorf("%s", rec.Body)
		}
	}
	k.want(202, "DELETE", "/disks/a", nil)
	k.want(409, "PUT", "/disks/a", page)
	k.want(202, "DELETE", at("a", v), nil)
	k.want(201, "PUT", "/disks/a", page)
	if rec := blobCall(t, k.h, k.a, "PUT", "/disks/a", "x", map[string]string{"x-ms-blob-type": "BlockBlob"}); rec.Code != 409 {
		t.Errorf("a block blob over a page blob: %d", rec.Code)
	}
	blobCall(t, k.h, k.a, "PUT", "/disks/a?comp=block&blockid=MDE=", "x", nil)
	if rec := blobCall(t, k.h, k.a, "PUT", "/disks/a?comp=blocklist", `<BlockList><Latest>MDE=</Latest></BlockList>`, nil); rec.Code != 409 {
		t.Errorf("a block list over a page blob: %d", rec.Code)
	}
}

func TestWhatMayBeDoneToAPreviousVersion(t *testing.T) {
	k := newVersioned(t)
	v := k.write("a", "one")
	k.write("a", "two")
	k.want(200, "PUT", at("a", v)+"&comp=tier", map[string]string{"x-ms-access-tier": "Archive"})
	rec := blobCall(t, k.h, k.a, "PUT", at("a", v)+"&comp=tags", `<Tags><TagSet><Tag><Key>t</Key><Value>1</Value></Tag></TagSet></Tags>`, nil)
	if rec.Code != 204 {
		t.Fatalf("tags: %d %s", rec.Code, rec.Body)
	}
	if h := k.want(200, "HEAD", at("a", v), nil).Header(); h.Get("x-ms-access-tier") != "Archive" || h.Get("x-ms-tag-count") != "1" {
		t.Errorf("the version: %v", h)
	}
	if h := k.want(200, "HEAD", "/disks/a", nil).Header(); h.Get("x-ms-access-tier") != "" || h.Get("x-ms-tag-count") != "" {
		t.Errorf("they reached the blob: %v", h)
	}
	for _, comp := range []string{"", "&comp=metadata", "&comp=snapshot", "&comp=lease"} {
		k.want(400, "PUT", at("a", v)+comp, map[string]string{"x-ms-blob-type": "BlockBlob"})
	}
	k.want(400, "GET", "/disks/a?versionid=yesterday", nil)
	k.want(404, "GET", at("a", "2001-01-01T00:00:00.0000000Z"), nil)
	k.want(400, "GET", at("a", v)+"&snapshot=2001-01-01T00:00:00.0000000Z", nil)
	k.reads("/disks/a", "two")
}

func TestVersionsSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	k := newVersioned(t)
	k.set.BlobRetention = 7
	if err := k.h.store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	v1 := k.write("a", "one")
	k.write("a", "two")
	k.write("a", "three")
	k.write("gone", "x")
	k.want(202, "DELETE", "/disks/gone", nil)
	k.want(202, "DELETE", at("a", v1), nil)
	k.write("z", "last")
	again := NewStore()
	if err := again.Persist(dir); err != nil {
		t.Fatal(err)
	}
	k.h.store, k.a = again, again.Account("stnimbus")
	k.hist("a", "two three*")
	k.hist("gone", "x")
	k.want(404, "GET", "/disks/gone", nil)
	k.lists("versions,deleted", "a+d a a gone z")
	k.write("a", "four")
	k.hist("a", "two three four*")
}

// The token is azure-storage-blob 12.31.1's generate_blob_sas(version_id=...),
// made offline with the key below. The version is in what it signs and not in
// the token, so it opens that version and no other.
func TestARealSASForOneVersion(t *testing.T) {
	const token = "se=2099-01-01T00%3A00%3A00Z&sp=rx&sv=2026-10-06&sr=bv&sig=4styheO%2B4k%2BT8w9PJndyDPquxSuV7IziEQh0u2LJoHk%3D"
	k := newVersioned(t)
	k.a.Keys[0] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	k.now = time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC).Add(-time.Second)
	v := k.write("a", "one") // 10:00:00, the version the token was made for
	other := k.write("a", "two")
	for path, code := range map[string]int{
		at("a", v): 200, at("a", other): 403, "/disks/a?x=1": 403, at("b", v): 403,
	} {
		if rec := sasDo(k.h, "GET", strings.Split(path, "?")[0], strings.Split(path, "?")[1]+"&"+token, ""); rec.Code != code {
			t.Errorf("GET %s = %d %s, want %d", path, rec.Code, rec.Body, code)
		}
	}
	del := "versionid=" + url.QueryEscape(v) + "&" + token
	if rec := sasDo(k.h, "DELETE", "/disks/a", del, ""); rec.Code != 202 {
		t.Errorf("deleting it: %d %s", rec.Code, rec.Body)
	}
}

func TestDeletingAVersionNeedsItsOwnPermission(t *testing.T) {
	r := httptest.NewRequest("DELETE", "/c/b?versionid=T", nil)
	op, ok := blobSASOperation(r, "c", "b")
	if !ok || op.perms != "x" || op.level != 'o' {
		t.Errorf("%+v %v", op, ok)
	}
	if n := blobNeed(r, op, false).String(); !strings.Contains(n, "deleteBlobVersion/action") {
		t.Errorf("a role needs %s", n)
	}
	perm := httptest.NewRequest("DELETE", "/c/b?versionid=T&deletetype=permanent", nil)
	op, _ = blobSASOperation(perm, "c", "b")
	if n := blobNeed(perm, op, false).String(); op.perms != "y" || !strings.Contains(n, "permanentDelete/action") {
		t.Errorf("for good: %q and %s", op.perms, n)
	}
}

// The same for a user delegation SAS, which signs another layout.
func TestADelegatedSASForOneVersion(t *testing.T) {
	k := newVersioned(t)
	v := k.write("a", "one")
	k.write("a", "two")
	q := udSAS(t, mintKey(t, k.h, udOID, time.Time{}, time.Now().Add(2*time.Hour)),
		func(tok *sasToken) { tok.resource, tok.snapshot = "bv", v }, "disks", "a")
	for version, code := range map[string]int{v: 200, "2026-12-19T10:00:09.0000000Z": 403} {
		if rec := sasDo(k.h, "GET", "/disks/a", "versionid="+url.QueryEscape(version)+"&"+q, ""); rec.Code != code {
			t.Errorf("%s = %d %s, want %d", version, rec.Code, rec.Body, code)
		}
	}
}

// And a real one: the SDK's, made offline with the key value below.
func TestARealDelegatedSASForOneVersion(t *testing.T) {
	q, _ := url.ParseQuery("versionid=2026-12-19T10%3A00%3A00.0000000Z&se=2099-01-01T00%3A00%3A00Z&sp=r&sv=2026-10-06&sr=bv" +
		"&skoid=aaaaaaaa-1111-2222-3333-444444444444&sktid=00000000-0000-0000-0000-000000000001&skt=2026-12-19T00%3A00%3A00Z" +
		"&ske=2026-12-20T00%3A00%3A00Z&sks=b&skv=2026-10-06&sig=XU7uZCRp71414yYpvOPzb8KYa2zzA%2BEvk4FKNey2rj8%3D")
	tok, _, ref := parseSAS(q, ServiceBlob)
	if ref != nil {
		t.Fatal(ref)
	}
	if ref := tok.verifyWithKey("MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "stnimbus", "disks", "a"); ref != nil {
		t.Error(ref)
	}
}
