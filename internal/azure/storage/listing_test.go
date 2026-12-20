package storage

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var (
	nameRE   = regexp.MustCompile(`<Name>([^<]*)</Name>`)
	markerRE = regexp.MustCompile(`<NextMarker>([^<]*)</NextMarker>`)
)

// allPages follows NextMarker as a client does and returns the names on each
// page.
func allPages(t *testing.T, h *Handler, a *Account, path string) []string {
	t.Helper()
	var pages []string
	marker := ""
	for i := 0; i < 20; i++ {
		rec := blobCall(t, h, a, "GET", path+"&marker="+url.QueryEscape(marker), "", nil)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		var names []string
		for _, m := range nameRE.FindAllStringSubmatch(rec.Body.String(), -1) {
			names = append(names, m[1])
		}
		pages = append(pages, strings.Join(names, ","))
		marker = ""
		if m := markerRE.FindStringSubmatch(rec.Body.String()); m != nil {
			marker = m[1]
		}
		if marker == "" {
			return pages
		}
	}
	t.Fatalf("%s never ended: %v", path, pages)
	return nil
}

func wantPages(t *testing.T, got []string, want string) {
	t.Helper()
	if s := strings.Join(got, " | "); s != want {
		t.Errorf("pages %q, want %q", s, want)
	}
}

func TestAListingIsReadToItsEndInPages(t *testing.T) {
	h, a := blobTestHandler(t)
	for _, n := range []string{"a", "b", "d/1", "d/2", "e", "z"} {
		putText(t, h, a, "/disks/"+n, "x", nil)
	}
	takeSnapshot(t, h, a, "/disks/b", nil)
	takeSnapshot(t, h, a, "/disks/b", nil)
	const list = "/disks?restype=container&comp=list"
	wantPages(t, allPages(t, h, a, list+"&maxresults=2"), "a,b | d/1,d/2 | e,z")
	wantPages(t, allPages(t, h, a, list), "a,b,d/1,d/2,e,z")
	// A page may end between two snapshots of one blob.
	wantPages(t, allPages(t, h, a, list+"&maxresults=2&include=snapshots"), "a,b | b,b | d/1,d/2 | e,z")
	// And a prefix takes one place, on one page.
	wantPages(t, allPages(t, h, a, list+"&maxresults=1&delimiter=/"), "a | b | d/ | e | z")
	wantPages(t, allPages(t, h, a, list+"&maxresults=1&prefix=d/"), "d/1 | d/2")
	for _, bad := range []string{"&maxresults=0", "&maxresults=x", "&marker=nonsense"} {
		if rec := blobCall(t, h, a, "GET", list+bad, "", nil); rec.Code != 400 {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
}

// What a marker names may be deleted before the next page is read.
func TestAMarkerOutlivesWhatItNames(t *testing.T) {
	h, a := blobTestHandler(t)
	for _, n := range []string{"a", "b", "c", "d"} {
		putText(t, h, a, "/disks/"+n, "x", nil)
	}
	const list = "/disks?restype=container&comp=list&maxresults=1"
	m := markerRE.FindStringSubmatch(blobCall(t, h, a, "GET", list, "", nil).Body.String())[1]
	blobCall(t, h, a, "DELETE", "/disks/b", "", nil)
	if got := nameRE.FindStringSubmatch(blobCall(t, h, a, "GET", list+"&marker="+m, "", nil).Body.String()); got == nil || got[1] != "c" {
		t.Errorf("after b was deleted the page starts with %v, want c", got)
	}
}

func TestContainersAreListedInPages(t *testing.T) {
	h, a := blobTestHandler(t)
	for _, n := range []string{"c1", "c2", "c3"} {
		a.CreateContainer(n, map[string]string{"k": n}, "")
	}
	wantPages(t, allPages(t, h, a, "/?comp=list&maxresults=2&prefix=c"), "c1,c2 | c3")
	if b := blobCall(t, h, a, "GET", "/?comp=list", "", nil).Body.String(); strings.Contains(b, "<Metadata>") {
		t.Errorf("metadata nobody asked for: %s", b)
	}
	if b := blobCall(t, h, a, "GET", "/?comp=list&include=metadata", "", nil).Body.String(); !strings.Contains(b, "<Metadata><k>c2</k></Metadata>") {
		t.Errorf("no metadata: %s", b)
	}
}

func TestIncludeDecidesWhatAnEntryCarries(t *testing.T) {
	h, a := blobTestHandler(t)
	putText(t, h, a, "/disks/a", "x", map[string]string{"x-ms-meta-owner": "bryan", "x-ms-tags": "dept=eng"})
	b := a.Container("disks").Blob("a")
	b.CopyID, b.CopyStatus, b.CopySource, b.CopyCompleted = "cid", "success", "https://x/y", time.Now()
	const list = "/disks?restype=container&comp=list"
	plain := blobCall(t, h, a, "GET", list, "", nil).Body.String()
	all := blobCall(t, h, a, "GET", list+"&include=metadata,tags,copy", "", nil).Body.String()
	for _, want := range []string{"<Metadata><owner>bryan</owner></Metadata>", "<TagSet><Tag><Key>dept</Key><Value>eng</Value></Tag></TagSet>", "<CopyId>cid</CopyId>"} {
		if strings.Contains(plain, want) {
			t.Errorf("%s was not asked for", want)
		}
		if !strings.Contains(all, want) {
			t.Errorf("%s is missing from %s", want, all)
		}
	}
}

// Put Block alone makes no blob. One was listed, and read as empty, until
// 2026-12-19.
func TestAnUncommittedBlobIsNotThere(t *testing.T) {
	h, a := blobTestHandler(t)
	const list = "/disks?restype=container&comp=list"
	if rec := blobCall(t, h, a, "PUT", "/disks/ghost?comp=block&blockid=MDE=", "data", nil); rec.Code != 201 {
		t.Fatalf("Put Block: %d %s", rec.Code, rec.Body)
	}
	if rec := blobCall(t, h, a, "GET", "/disks/ghost", "", nil); rec.Code != 404 {
		t.Errorf("GET: %d %q, want 404", rec.Code, rec.Body)
	}
	if b := blobCall(t, h, a, "GET", list, "", nil).Body.String(); strings.Contains(b, "ghost") {
		t.Errorf("listed: %s", b)
	}
	if b := blobCall(t, h, a, "GET", list+"&include=uncommittedblobs", "", nil).Body.String(); !strings.Contains(b, "ghost") {
		t.Errorf("not listed when asked for: %s", b)
	}
	commit := `<BlockList><Latest>MDE=</Latest></BlockList>`
	if rec := blobCall(t, h, a, "PUT", "/disks/ghost?comp=blocklist", commit, nil); rec.Code != 201 {
		t.Fatalf("Put Block List: %d %s", rec.Code, rec.Body)
	}
	if rec := blobCall(t, h, a, "GET", "/disks/ghost", "", nil); rec.Body.String() != "data" {
		t.Errorf("committed, it reads %d %q", rec.Code, rec.Body)
	}
	// And one that was never committed can be deleted.
	blobCall(t, h, a, "PUT", "/disks/g2?comp=block&blockid=MDE=", "data", nil)
	if rec := blobCall(t, h, a, "DELETE", "/disks/g2", "", nil); rec.Code != 202 {
		t.Errorf("deleting an uncommitted blob: %d", rec.Code)
	}
	if b := blobCall(t, h, a, "GET", list+"&include=uncommittedblobs", "", nil).Body.String(); strings.Contains(b, "g2") {
		t.Errorf("still there: %s", b)
	}
}
