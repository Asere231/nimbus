package storage

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Blob snapshots. A snapshot is a read-only copy of a blob at an instant,
// addressed by the base blob's URL plus ?snapshot=<timestamp>. Every
// request shape here is one az 2.90.0 or azure-storage-blob 12.31.1 was
// measured sending (see snapshot.go).

// snapshotTimeShape is what x-ms-snapshot looks like on the wire: UTC with
// SEVEN fractional digits. Clients pass the value back verbatim, so the
// shape is the contract.
var snapshotTimeShape = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{7}Z$`)

func takeSnapshot(t *testing.T, h *Handler, a *Account, path string, headers map[string]string) string {
	t.Helper()
	rec := blobCall(t, h, a, "PUT", path+"?comp=snapshot", "", headers)
	if rec.Code != 201 {
		t.Fatalf("Snapshot Blob = %d %s, want 201", rec.Code, rec.Body)
	}
	ts := rec.Header().Get("x-ms-snapshot")
	if !snapshotTimeShape.MatchString(ts) {
		t.Fatalf("x-ms-snapshot = %q, want UTC with seven fractional digits", ts)
	}
	return ts
}

func snapURL(path, ts string) string { return path + "?snapshot=" + url.QueryEscape(ts) }

func putText(t *testing.T, h *Handler, a *Account, path, body string, headers map[string]string) {
	t.Helper()
	if headers == nil {
		headers = map[string]string{}
	}
	headers["x-ms-blob-type"] = "BlockBlob"
	if rec := blobCall(t, h, a, "PUT", path, body, headers); rec.Code != 201 {
		t.Fatalf("Put Blob %s = %d %s", path, rec.Code, rec.Body)
	}
}

func errorCode(body string) string {
	var e struct {
		Code string `xml:"Code"`
	}
	_ = xml.Unmarshal([]byte(body), &e)
	return e.Code
}

// A snapshot reads back the bytes, properties and metadata the blob had
// when it was taken.
func TestASnapshotReadsBackWhatTheBlobWas(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "version one", map[string]string{
		"x-ms-blob-content-type": "text/plain", "x-ms-meta-owner": "bryan"})
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)

	rec := blobCall(t, h, a, "GET", snapURL("/disks/a.txt", ts), "", nil)
	if rec.Code != 200 || rec.Body.String() != "version one" {
		t.Fatalf("Get Blob on the snapshot = %d %q, want 200 \"version one\"", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain" {
		t.Errorf("snapshot Content-Type = %q, want text/plain", got)
	}
	if got := rec.Header()["x-ms-meta-owner"]; len(got) != 1 || got[0] != "bryan" {
		t.Errorf("snapshot metadata owner = %v, want [bryan]", got)
	}
	head := blobCall(t, h, a, "HEAD", snapURL("/disks/a.txt", ts), "", nil)
	if head.Code != 200 || head.Header().Get("Content-Length") != "11" {
		t.Errorf("HEAD on the snapshot = %d length %q, want 200 and 11",
			head.Code, head.Header().Get("Content-Length"))
	}
}

// The whole point: changing the base afterwards does not change the
// snapshot. Overwriting the base and rewriting its metadata both leave the
// snapshot as it was.
func TestTheBaseChangesAndTheSnapshotDoesNot(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "before", map[string]string{"x-ms-meta-v": "1"})
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)

	putText(t, h, a, "/disks/a.txt", "after", map[string]string{"x-ms-meta-v": "2"})
	if rec := blobCall(t, h, a, "PUT", "/disks/a.txt?comp=metadata", "",
		map[string]string{"x-ms-meta-v": "3"}); rec.Code != 200 {
		t.Fatalf("Set Blob Metadata = %d", rec.Code)
	}

	base := blobCall(t, h, a, "GET", "/disks/a.txt", "", nil)
	if base.Body.String() != "after" {
		t.Fatalf("base = %q, want \"after\"", base.Body)
	}
	snap := blobCall(t, h, a, "GET", snapURL("/disks/a.txt", ts), "", nil)
	if snap.Code != 200 || snap.Body.String() != "before" {
		t.Errorf("snapshot after the base changed = %d %q, want 200 \"before\"", snap.Code, snap.Body)
	}
	if got := snap.Header()["x-ms-meta-v"]; len(got) != 1 || got[0] != "1" {
		t.Errorf("snapshot metadata v = %v, want [1]", got)
	}
}

// A page write mutates the blob's bytes IN PLACE (copy into the slice), so
// a snapshot sharing the slice would change with it. This is the case that
// makes a snapshot a COPY rather than a reference.
func TestAPageWriteAfterASnapshotDoesNotReachIt(t *testing.T) {
	h, a := blobTestHandler(t)
	if rec := blobCall(t, h, a, "PUT", "/disks/d.vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "1024"}); rec.Code != 201 {
		t.Fatalf("create page blob = %d %s", rec.Code, rec.Body)
	}
	page := strings.Repeat("A", 512)
	if rec := blobCall(t, h, a, "PUT", "/disks/d.vhd?comp=page", page, map[string]string{
		"x-ms-page-write": "update", "x-ms-range": "bytes=0-511"}); rec.Code != 201 {
		t.Fatalf("put page = %d %s", rec.Code, rec.Body)
	}
	ts := takeSnapshot(t, h, a, "/disks/d.vhd", nil)
	if rec := blobCall(t, h, a, "PUT", "/disks/d.vhd?comp=page", strings.Repeat("B", 512),
		map[string]string{"x-ms-page-write": "update", "x-ms-range": "bytes=0-511"}); rec.Code != 201 {
		t.Fatalf("second put page = %d %s", rec.Code, rec.Body)
	}
	snap := blobCall(t, h, a, "GET", snapURL("/disks/d.vhd", ts), "", map[string]string{"x-ms-range": "bytes=0-511"})
	if snap.Body.String() != page {
		t.Errorf("snapshot's first page changed after a later page write: got %.8q...", snap.Body.String())
	}
}

// Request metadata REPLACES the base's on the snapshot; with none given, the
// base's is copied. Microsoft: "the snapshot is created with the specified
// metadata, and metadata isn't copied from the base blob".
func TestSnapshotMetadataReplacesRatherThanMerges(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "x", map[string]string{"x-ms-meta-owner": "bryan"})
	ts := takeSnapshot(t, h, a, "/disks/a.txt", map[string]string{"x-ms-meta-label": "nightly"})
	snap := blobCall(t, h, a, "HEAD", snapURL("/disks/a.txt", ts), "", nil)
	if _, has := snap.Header()["x-ms-meta-owner"]; has {
		t.Error("the base's metadata was merged into a snapshot that was given its own")
	}
	if got := snap.Header()["x-ms-meta-label"]; len(got) != 1 || got[0] != "nightly" {
		t.Errorf("snapshot label = %v, want [nightly]", got)
	}
	base := blobCall(t, h, a, "HEAD", "/disks/a.txt", "", nil)
	if _, has := base.Header()["x-ms-meta-label"]; has {
		t.Error("the snapshot's metadata reached the base blob")
	}
}

// Two snapshots taken back to back must get different timestamps, or the
// second would be unaddressable.
func TestSnapshotTimestampsAreUniqueAndOrdered(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "x", nil)
	var prev string
	for i := 0; i < 20; i++ {
		ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
		if ts <= prev {
			t.Fatalf("snapshot %d = %s, not after %s", i, ts, prev)
		}
		prev = ts
	}
}

func TestSnapshotOfAMissingBlobIs404(t *testing.T) {
	h, a := blobTestHandler(t)
	rec := blobCall(t, h, a, "PUT", "/disks/none.txt?comp=snapshot", "", nil)
	if rec.Code != 404 || errorCode(rec.Body.String()) != "BlobNotFound" {
		t.Errorf("snapshot of a missing blob = %d %s, want 404 BlobNotFound", rec.Code, rec.Body)
	}
}

// A missing snapshot of an existing blob must be a 404, NOT the base's bytes
// -- which is what Nimbus answered before snapshots existed: a 206 carrying
// the current content for a snapshot that was never taken.
func TestAMissingSnapshotIs404NotTheBase(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "current", nil)
	for _, m := range []string{"GET", "HEAD"} {
		rec := blobCall(t, h, a, m, snapURL("/disks/a.txt", "2026-12-03T00:00:00.0000000Z"), "", nil)
		if rec.Code != 404 {
			t.Errorf("%s of a snapshot never taken = %d %q, want 404", m, rec.Code, rec.Body)
		}
		if m == "GET" && errorCode(rec.Body.String()) != "BlobNotFound" {
			t.Errorf("code = %q, want BlobNotFound", errorCode(rec.Body.String()))
		}
	}
}

func TestAnUnreadableSnapshotTimeIsRefused(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "current", nil)
	rec := blobCall(t, h, a, "GET", "/disks/a.txt?snapshot=yesterday", "", nil)
	if rec.Code != 400 || errorCode(rec.Body.String()) != "InvalidQueryParameterValue" {
		t.Errorf("snapshot=yesterday = %d %s, want 400 InvalidQueryParameterValue", rec.Code, rec.Body)
	}
}

// A snapshot can be read, copied or deleted, but not modified. Every write
// verb addressed at one is refused, and the snapshot is unchanged after.
func TestEveryWriteToASnapshotIsRefused(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "frozen", nil)
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	s := url.QueryEscape(ts)
	writes := []struct {
		path, body string
		headers    map[string]string
	}{
		{"/disks/a.txt?snapshot=" + s, "thawed", map[string]string{"x-ms-blob-type": "BlockBlob"}},
		{"/disks/a.txt?comp=metadata&snapshot=" + s, "", map[string]string{"x-ms-meta-a": "b"}},
		{"/disks/a.txt?comp=properties&snapshot=" + s, "", map[string]string{"x-ms-blob-content-type": "x/y"}},
		{"/disks/a.txt?comp=lease&snapshot=" + s, "", map[string]string{"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1"}},
		{"/disks/a.txt?comp=block&blockid=YQ%3D%3D&snapshot=" + s, "blk", nil},
		{"/disks/a.txt?comp=blocklist&snapshot=" + s, "<BlockList/>", nil},
		{"/disks/a.txt?comp=snapshot&snapshot=" + s, "", nil},
		{"/disks/a.txt?snapshot=" + s, "", map[string]string{"x-ms-copy-source": "https://stnimbus.blob.core.windows.net/disks/a.txt"}},
	}
	for _, wr := range writes {
		rec := blobCall(t, h, a, "PUT", wr.path, wr.body, wr.headers)
		if rec.Code != 400 || errorCode(rec.Body.String()) != "InvalidQueryParameterValue" {
			t.Errorf("PUT %s = %d %s, want 400 InvalidQueryParameterValue", wr.path, rec.Code, rec.Body)
		}
	}
	if rec := blobCall(t, h, a, "GET", snapURL("/disks/a.txt", ts), "", nil); rec.Body.String() != "frozen" {
		t.Errorf("snapshot after refused writes = %q, want \"frozen\"", rec.Body)
	}
}

// Snapshot Blob on a LEASED blob: allowed without a lease id (Microsoft:
// "the exclusive-write lease is ignored"), refused with a wrong one, and the
// snapshot itself carries no lease.
func TestSnapshotOfALeasedBlob(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "x", nil)
	lease := blobCall(t, h, a, "PUT", "/disks/a.txt?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1"})
	if lease.Code != 201 {
		t.Fatalf("acquire = %d", lease.Code)
	}
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	takeSnapshot(t, h, a, "/disks/a.txt", map[string]string{"x-ms-lease-id": lease.Header().Get("x-ms-lease-id")})
	rec := blobCall(t, h, a, "PUT", "/disks/a.txt?comp=snapshot", "", map[string]string{
		"x-ms-lease-id": "00000000-0000-0000-0000-00000000dead"})
	if rec.Code != 412 {
		t.Errorf("snapshot with the wrong lease id = %d, want 412", rec.Code)
	}
	snap := blobCall(t, h, a, "HEAD", snapURL("/disks/a.txt", ts), "", nil)
	if got := snap.Header().Get("x-ms-lease-state"); got == "leased" {
		t.Error("the snapshot reports the base's lease; snapshots cannot be leased")
	}
}

type listedBlob struct {
	Name     string `xml:"Name"`
	Snapshot string `xml:"Snapshot"`
	Props    struct {
		Length int `xml:"Content-Length"`
	} `xml:"Properties"`
}

func listNames(t *testing.T, h *Handler, a *Account, query string) []listedBlob {
	t.Helper()
	rec := blobCall(t, h, a, "GET", "/disks?restype=container&comp=list"+query, "", nil)
	if rec.Code != 200 {
		t.Fatalf("List Blobs = %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Blobs struct {
			Blob []listedBlob `xml:"Blob"`
		} `xml:"Blobs"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Blobs.Blob
}

// include=snapshots lists each snapshot, oldest to newest, with a <Snapshot>
// element; without it, snapshots are invisible.
func TestListingIncludesSnapshotsOnlyWhenAsked(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "one", nil)
	ts1 := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	putText(t, h, a, "/disks/a.txt", "three", nil)
	ts2 := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	putText(t, h, a, "/disks/b.txt", "b", nil)

	plain := listNames(t, h, a, "")
	if len(plain) != 2 {
		t.Fatalf("plain listing = %+v, want the two base blobs only", plain)
	}
	for _, b := range plain {
		if b.Snapshot != "" {
			t.Errorf("plain listing shows a snapshot: %+v", b)
		}
	}

	got := listNames(t, h, a, "&include=snapshots")
	want := []listedBlob{{Name: "a.txt", Snapshot: ts1}, {Name: "a.txt", Snapshot: ts2},
		{Name: "a.txt"}, {Name: "b.txt"}}
	if len(got) != len(want) {
		t.Fatalf("include=snapshots = %+v, want %d entries", got, len(want))
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Snapshot != want[i].Snapshot {
			t.Errorf("entry %d = %s@%q, want %s@%q", i, got[i].Name, got[i].Snapshot, want[i].Name, want[i].Snapshot)
		}
	}
	if got[0].Props.Length != 3 || got[2].Props.Length != 5 {
		t.Errorf("lengths = %d and %d, want the snapshot's 3 and the base's 5",
			got[0].Props.Length, got[2].Props.Length)
	}
	// include is a comma list; the SDK can send several at once.
	if n := len(listNames(t, h, a, "&include=metadata%2Csnapshots")); n != 4 {
		t.Errorf("include=metadata,snapshots listed %d entries, want 4", n)
	}
}

// --- deletes -------------------------------------------------------------

func TestDeletingABlobWithSnapshotsNeedsTheHeader(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "x", nil)
	takeSnapshot(t, h, a, "/disks/a.txt", nil)
	rec := blobCall(t, h, a, "DELETE", "/disks/a.txt", "", nil)
	if rec.Code != 409 || errorCode(rec.Body.String()) != "SnapshotsPresent" {
		t.Errorf("delete without x-ms-delete-snapshots = %d %s, want 409 SnapshotsPresent", rec.Code, rec.Body)
	}
	if blobCall(t, h, a, "GET", "/disks/a.txt", "", nil).Code != 200 {
		t.Error("the refused delete removed the blob anyway")
	}
}

func TestDeleteSnapshotsIncludeTakesEverything(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "x", nil)
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	rec := blobCall(t, h, a, "DELETE", "/disks/a.txt", "", map[string]string{"x-ms-delete-snapshots": "include"})
	if rec.Code != 202 {
		t.Fatalf("delete include = %d %s", rec.Code, rec.Body)
	}
	if blobCall(t, h, a, "GET", "/disks/a.txt", "", nil).Code != 404 {
		t.Error("the base survived delete-snapshots include")
	}
	if blobCall(t, h, a, "GET", snapURL("/disks/a.txt", ts), "", nil).Code != 404 {
		t.Error("a snapshot survived delete-snapshots include")
	}
	if n := len(listNames(t, h, a, "&include=snapshots")); n != 0 {
		t.Errorf("listing after include delete = %d entries, want 0", n)
	}
}

// `only` deletes the snapshots and KEEPS the base. Before snapshots existed
// Nimbus ignored the header and deleted the base -- measured with az.
func TestDeleteSnapshotsOnlyKeepsTheBase(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "keep me", nil)
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	rec := blobCall(t, h, a, "DELETE", "/disks/a.txt", "", map[string]string{"x-ms-delete-snapshots": "only"})
	if rec.Code != 202 {
		t.Fatalf("delete only = %d %s", rec.Code, rec.Body)
	}
	if got := blobCall(t, h, a, "GET", "/disks/a.txt", "", nil); got.Code != 200 || got.Body.String() != "keep me" {
		t.Errorf("base after delete only = %d %q, want 200 \"keep me\"", got.Code, got.Body)
	}
	if blobCall(t, h, a, "GET", snapURL("/disks/a.txt", ts), "", nil).Code != 404 {
		t.Error("a snapshot survived delete-snapshots only")
	}
	// With no snapshots left, a plain delete now works.
	if rec := blobCall(t, h, a, "DELETE", "/disks/a.txt", "", nil); rec.Code != 202 {
		t.Errorf("plain delete after the snapshots went = %d", rec.Code)
	}
}

func TestDeleteSnapshotsRejectsAnUnknownValue(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "x", nil)
	rec := blobCall(t, h, a, "DELETE", "/disks/a.txt", "", map[string]string{"x-ms-delete-snapshots": "all"})
	if rec.Code != 400 || errorCode(rec.Body.String()) != "InvalidHeaderValue" {
		t.Errorf("x-ms-delete-snapshots: all = %d %s, want 400 InvalidHeaderValue", rec.Code, rec.Body)
	}
	if blobCall(t, h, a, "GET", "/disks/a.txt", "", nil).Code != 200 {
		t.Error("a refused delete removed the blob")
	}
}

// Deleting ONE snapshot leaves the base and the other snapshots. Before
// snapshots existed, the SDK's snapshot-client delete removed the BASE.
func TestDeletingOneSnapshotLeavesTheRest(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "base", nil)
	ts1 := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	ts2 := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	if rec := blobCall(t, h, a, "DELETE", snapURL("/disks/a.txt", ts1), "", nil); rec.Code != 202 {
		t.Fatalf("delete snapshot = %d %s", rec.Code, rec.Body)
	}
	if blobCall(t, h, a, "GET", snapURL("/disks/a.txt", ts1), "", nil).Code != 404 {
		t.Error("the deleted snapshot is still readable")
	}
	if blobCall(t, h, a, "GET", snapURL("/disks/a.txt", ts2), "", nil).Code != 200 {
		t.Error("deleting one snapshot removed another")
	}
	if got := blobCall(t, h, a, "GET", "/disks/a.txt", "", nil); got.Body.String() != "base" {
		t.Errorf("deleting a snapshot changed the base: %d %q", got.Code, got.Body)
	}
	if rec := blobCall(t, h, a, "DELETE", snapURL("/disks/a.txt", ts1), "", nil); rec.Code != 404 {
		t.Errorf("deleting the same snapshot twice = %d, want 404", rec.Code)
	}
}

// x-ms-delete-snapshots belongs on a request against the BASE; on a snapshot
// delete it is a 400 (Microsoft documents the status).
func TestDeleteSnapshotsHeaderOnASnapshotIsRefused(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "base", nil)
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	rec := blobCall(t, h, a, "DELETE", snapURL("/disks/a.txt", ts), "", map[string]string{"x-ms-delete-snapshots": "include"})
	if rec.Code != 400 || errorCode(rec.Body.String()) != "InvalidHeaderValue" {
		t.Errorf("header on a snapshot delete = %d %s, want 400 InvalidHeaderValue", rec.Code, rec.Body)
	}
	if blobCall(t, h, a, "GET", snapURL("/disks/a.txt", ts), "", nil).Code != 200 {
		t.Error("the refused delete removed the snapshot")
	}
}

// A snapshot cannot be leased, so deleting one needs no lease id even while
// the base is leased.
func TestDeletingASnapshotOfALeasedBlobNeedsNoLease(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "x", nil)
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	if rec := blobCall(t, h, a, "PUT", "/disks/a.txt?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1"}); rec.Code != 201 {
		t.Fatalf("acquire = %d", rec.Code)
	}
	if rec := blobCall(t, h, a, "DELETE", snapURL("/disks/a.txt", ts), "", nil); rec.Code != 202 {
		t.Errorf("delete snapshot of a leased base = %d %s, want 202", rec.Code, rec.Body)
	}
}

// Deleting the container takes the snapshots with it: a container created
// again under the same name must not inherit them.
func TestDeletingTheContainerTakesTheSnapshots(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a.txt", "x", nil)
	takeSnapshot(t, h, a, "/disks/a.txt", nil)
	if rec := blobCall(t, h, a, "DELETE", "/disks?restype=container", "", nil); rec.Code != 202 {
		t.Fatalf("delete container = %d", rec.Code)
	}
	if rec := blobCall(t, h, a, "PUT", "/disks?restype=container", "", nil); rec.Code != 201 {
		t.Fatalf("recreate container = %d", rec.Code)
	}
	if n := len(listNames(t, h, a, "&include=snapshots")); n != 0 {
		t.Errorf("recreated container lists %d entries, want 0", n)
	}
}

// --- page ranges and prevsnapshot ---------------------------------------

type pageList struct {
	Page  []pageRange `xml:"PageRange"`
	Clear []pageRange `xml:"ClearRange"`
}

func pageRanges(t *testing.T, h *Handler, a *Account, path string) pageList {
	t.Helper()
	rec := blobCall(t, h, a, "GET", path, "", nil)
	if rec.Code != 200 {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body)
	}
	var pl pageList
	if err := xml.Unmarshal(rec.Body.Bytes(), &pl); err != nil {
		t.Fatal(err)
	}
	return pl
}

func writePage(t *testing.T, h *Handler, a *Account, path string, start int, fill byte, clear bool) {
	t.Helper()
	hdr := map[string]string{"x-ms-page-write": "update",
		"x-ms-range": "bytes=" + itoa(start) + "-" + itoa(start+511)}
	body := strings.Repeat(string(fill), 512)
	if clear {
		hdr["x-ms-page-write"] = "clear"
		body = ""
	}
	if rec := blobCall(t, h, a, "PUT", path+"?comp=page", body, hdr); rec.Code != 201 {
		t.Fatalf("page write at %d = %d %s", start, rec.Code, rec.Body)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// The diff a backup tool asks for: which pages changed since a snapshot.
// A page rewritten with different bytes, a page newly written, and a page
// CLEARED since are each reported; a page rewritten with the same bytes and
// an untouched one are not.
func TestPrevsnapshotReportsWhatChangedSinceTheSnapshot(t *testing.T) {
	h, a := blobTestHandler(t)
	if rec := blobCall(t, h, a, "PUT", "/disks/d.vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "4096"}); rec.Code != 201 {
		t.Fatalf("create = %d", rec.Code)
	}
	writePage(t, h, a, "/disks/d.vhd", 0, 'A', false)    // will be rewritten differently
	writePage(t, h, a, "/disks/d.vhd", 512, 'B', false)  // will be rewritten identically
	writePage(t, h, a, "/disks/d.vhd", 1024, 'C', false) // untouched
	writePage(t, h, a, "/disks/d.vhd", 1536, 'D', false) // will be cleared
	ts := takeSnapshot(t, h, a, "/disks/d.vhd", nil)

	writePage(t, h, a, "/disks/d.vhd", 0, 'a', false)
	writePage(t, h, a, "/disks/d.vhd", 512, 'B', false)
	writePage(t, h, a, "/disks/d.vhd", 1536, 0, true)
	writePage(t, h, a, "/disks/d.vhd", 3072, 'E', false) // new

	pl := pageRanges(t, h, a, "/disks/d.vhd?comp=pagelist&prevsnapshot="+url.QueryEscape(ts))
	wantPage := []pageRange{{Start: 0, End: 511}, {Start: 3072, End: 3583}}
	wantClear := []pageRange{{Start: 1536, End: 2047}}
	if !samePages(pl.Page, wantPage) {
		t.Errorf("changed pages = %+v, want %+v", pl.Page, wantPage)
	}
	if !samePages(pl.Clear, wantClear) {
		t.Errorf("cleared pages = %+v, want %+v", pl.Clear, wantClear)
	}

	// The snapshot's own page list is what it was when taken.
	snapPL := pageRanges(t, h, a, "/disks/d.vhd?comp=pagelist&snapshot="+url.QueryEscape(ts))
	if !samePages(snapPL.Page, []pageRange{{Start: 0, End: 2047}}) {
		t.Errorf("snapshot page list = %+v, want 0-2047", snapPL.Page)
	}
}

func samePages(a, b []pageRange) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPrevsnapshotThatDoesNotExistIsRefused(t *testing.T) {
	h, a := blobTestHandler(t)
	if rec := blobCall(t, h, a, "PUT", "/disks/d.vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "1024"}); rec.Code != 201 {
		t.Fatalf("create = %d", rec.Code)
	}
	rec := blobCall(t, h, a, "GET", "/disks/d.vhd?comp=pagelist&prevsnapshot="+
		url.QueryEscape("2026-12-03T00:00:00.0000000Z"), "", nil)
	if rec.Code != 409 || errorCode(rec.Body.String()) != "PreviousSnapshotNotFound" {
		t.Errorf("prevsnapshot never taken = %d %s, want 409 PreviousSnapshotNotFound", rec.Code, rec.Body)
	}
}

// --- persistence ---------------------------------------------------------

func TestSnapshotsSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	s1 := NewStore()
	if err := s1.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := s1.CreateAccount("stnimbus")
	if _, ok := a.CreateContainer("disks", nil, ""); !ok {
		t.Fatal("container")
	}
	h := NewHandler(s1)
	putText(t, h, a, "/disks/a.txt", "old", map[string]string{"x-ms-meta-v": "1"})
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	putText(t, h, a, "/disks/a.txt", "new", nil)

	s2 := NewStore()
	if err := s2.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a2 := s2.Account("stnimbus")
	h2 := NewHandler(s2)
	snap := blobCall(t, h2, a2, "GET", snapURL("/disks/a.txt", ts), "", nil)
	if snap.Code != 200 || snap.Body.String() != "old" {
		t.Fatalf("snapshot after a restart = %d %q, want 200 \"old\"", snap.Code, snap.Body)
	}
	if got := snap.Header()["x-ms-meta-v"]; len(got) != 1 || got[0] != "1" {
		t.Errorf("snapshot metadata after restart = %v", got)
	}
	if base := blobCall(t, h2, a2, "GET", "/disks/a.txt", "", nil); base.Body.String() != "new" {
		t.Errorf("base after restart = %q, want \"new\"", base.Body)
	}
	if n := len(listNames(t, h2, a2, "&include=snapshots")); n != 2 {
		t.Errorf("listing after restart = %d entries, want 2", n)
	}
	// The snapshot rule survives the restart too.
	if rec := blobCall(t, h2, a2, "DELETE", "/disks/a.txt", "", nil); rec.Code != 409 {
		t.Errorf("delete after restart = %d, want 409 SnapshotsPresent", rec.Code)
	}
}

// A snapshot deleted before a restart must stay deleted after it: the file
// left behind on disk must not resurrect it.
func TestADeletedSnapshotStaysDeletedAfterARestart(t *testing.T) {
	dir := t.TempDir()
	s1 := NewStore()
	if err := s1.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := s1.CreateAccount("stnimbus")
	a.CreateContainer("disks", nil, "")
	h := NewHandler(s1)
	putText(t, h, a, "/disks/a.txt", "x", nil)
	ts := takeSnapshot(t, h, a, "/disks/a.txt", nil)
	if rec := blobCall(t, h, a, "DELETE", snapURL("/disks/a.txt", ts), "", nil); rec.Code != 202 {
		t.Fatal(rec.Code)
	}
	s2 := NewStore()
	_ = s2.Persist(dir)
	if rec := blobCall(t, NewHandler(s2), s2.Account("stnimbus"), "GET", snapURL("/disks/a.txt", ts), "", nil); rec.Code != 404 {
		t.Errorf("a deleted snapshot came back after a restart: %d", rec.Code)
	}
}

// The SAS classifier must know Snapshot Blob, or every SAS caller is refused
// for an "unclassified" operation. Azure lets w or c snapshot a blob.
func TestSnapshotIsAClassifiedSASOperation(t *testing.T) {
	req := mustRequest(t, "PUT", "/disks/a.txt?comp=snapshot")
	op, ok := blobSASOperation(req, "disks", "a.txt")
	if !ok || op.perms != "wc" {
		t.Errorf("snapshot classified as %+v ok=%v, want perms wc", op, ok)
	}
}

func mustRequest(t *testing.T, method, target string) *http.Request {
	t.Helper()
	return httptest.NewRequest(method, target, nil)
}

// The bump that keeps two snapshots of one blob apart cannot be reached by
// taking snapshots on a real clock: two calls almost never land in the same
// 100 ns tick, so a test that only takes them quickly passes with the bump
// deleted (it did). Putting the latest snapshot in the FUTURE makes the next
// one collide every time.
func TestASnapshotThatWouldCollideIsMovedOneTickLater(t *testing.T) {
	_, a := blobTestHandler(t)
	c := a.Container("disks")
	c.PutBlob(&Blob{Name: "a.txt", Content: []byte("x")})
	future := time.Now().UTC().Add(time.Hour).Truncate(snapshotTick)
	c.addSnapshot(&Blob{Name: "a.txt", Snapshot: future.Format(snapshotLayout), snapAt: future})
	s, ok := c.TakeSnapshot("a.txt", nil)
	if !ok {
		t.Fatal("TakeSnapshot failed")
	}
	if !s.snapAt.Equal(future.Add(snapshotTick)) {
		t.Errorf("colliding snapshot at %s, want one tick after %s", s.Snapshot, future.Format(snapshotLayout))
	}
}
