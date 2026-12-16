package storage

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// findResult is the response shape, which is pinned by the SDK's own
// generated model rather than by the page: azure-storage-blob 12.31.1's
// FilterBlobSegment declares ServiceEndpoint as an ATTRIBUTE, Where, Blobs
// (wrapped, items named Blob) and NextMarker, with the first three
// REQUIRED in its validation; FilterBlobItem declares Name and
// ContainerName (both required) and Tags.
type findResult struct {
	XMLName    xml.Name   `xml:"EnumerationResults"`
	Endpoint   string     `xml:"ServiceEndpoint,attr"`
	Where      string     `xml:"Where"`
	Blobs      []findBlob `xml:"Blobs>Blob"`
	NextMarker string     `xml:"NextMarker"`
}

type findBlob struct {
	Name      string  `xml:"Name"`
	Container string  `xml:"ContainerName"`
	Tags      tagsDoc `xml:"Tags"`
}

// findHandler builds an account with tagged blobs across two containers.
func findHandler(t *testing.T) *Handler {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	c1, _ := a.CreateContainer("docs", nil, "")
	c2, _ := a.CreateContainer("media", nil, "")
	put := func(c *Container, name string, tags map[string]string) {
		b := c.PutBlob(&Blob{Name: name, Content: []byte("x")})
		c.setTags(b, tags)
	}
	put(c1, "a.txt", map[string]string{"Status": "In Progress", "Priority": "05"})
	put(c1, "b.txt", map[string]string{"Status": "Done", "Priority": "10"})
	put(c1, "untagged.txt", nil)
	put(c2, "c.mp4", map[string]string{"Status": "In Progress", "Priority": "01"})
	return NewHandler(store)
}

func find(t *testing.T, h *Handler, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/?"+query, nil)
	signSharedKey(t, h, req, "stnimbus")
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	return rec
}

func decodeFind(t *testing.T, rec *httptest.ResponseRecorder) findResult {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("= %d, want 200: %s", rec.Code, rec.Body)
	}
	var got findResult
	if err := xml.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("the response is not the document the SDK parses: %v\n%s", err, rec.Body)
	}
	return got
}

func foundNames(r findResult) []string {
	out := []string{}
	for _, b := range r.Blobs {
		out = append(out, b.Container+"/"+b.Name)
	}
	return out
}

// Find Blobs by Tags answers both routes with the document the SDK parses.
//
// Microsoft's REST page documents ONE URI, the account-level
// `GET /?comp=blobs&where=`. A container-level form exists and the page
// does not mention it at all -- MEASURED on 2026-12-15 with az 2.90.0 and
// azure-storage-blob 12.31.1, both of which send
// `GET /{container}?restype=container&comp=blobs&where=` for
// `az storage blob filter -c` and ContainerClient.find_blobs_by_tags. Real
// clients are the spec, so both are served.
func TestFindBlobsByTags(t *testing.T) {
	h := findHandler(t)

	t.Run("account level, across containers", func(t *testing.T) {
		got := decodeFind(t, find(t, h, `comp=blobs&where=%22Status%22%3D%27In+Progress%27`))
		want := []string{"docs/a.txt", "media/c.mp4"}
		if strings.Join(foundNames(got), ",") != strings.Join(want, ",") {
			t.Errorf("= %v, want %v", foundNames(got), want)
		}
		if got.Where != `"Status"='In Progress'` {
			t.Errorf("Where = %q, which the SDK requires to be the expression as sent", got.Where)
		}
		if got.Endpoint == "" {
			t.Error("ServiceEndpoint is empty, and the SDK's model requires it")
		}
	})

	t.Run("only the MATCHING tags come back", func(t *testing.T) {
		got := decodeFind(t, find(t, h, `comp=blobs&where=%22Status%22%3D%27Done%27`))
		if len(got.Blobs) != 1 {
			t.Fatalf("= %v, want one blob", foundNames(got))
		}
		// Microsoft: "In version 2020-04-08 and later, the blob's matching
		// tags are encapsulated within a `Tags` element." MATCHING: the
		// blob carries Priority too, and the predicate did not ask about
		// it.
		if len(got.Blobs[0].Tags.TagSet.Tag) != 1 {
			t.Errorf("the result carries %d tags, want only the one the predicate matched: %+v",
				len(got.Blobs[0].Tags.TagSet.Tag), got.Blobs[0].Tags.TagSet.Tag)
		}
		if tg := got.Blobs[0].Tags.TagSet.Tag[0]; tg.Key != "Status" || tg.Value != "Done" {
			t.Errorf("the matched tag is %q=%q", tg.Key, tg.Value)
		}
	})

	t.Run("container level, which the page does not document", func(t *testing.T) {
		got := decodeFind(t, find(t, h,
			`restype=container&comp=blobs&where=%22Status%22%3D%27In+Progress%27`))
		t.Log(foundNames(got))
	})

	t.Run("@container scopes it", func(t *testing.T) {
		got := decodeFind(t, find(t, h,
			`comp=blobs&where=%40container%3D%27docs%27+AND+%22Status%22%3D%27In+Progress%27`))
		want := []string{"docs/a.txt"}
		if strings.Join(foundNames(got), ",") != strings.Join(want, ",") {
			t.Errorf("= %v, want %v", foundNames(got), want)
		}
	})

	t.Run("a range", func(t *testing.T) {
		got := decodeFind(t, find(t, h,
			`comp=blobs&where=%22Priority%22%3E%3D%2705%27+AND+%22Priority%22%3C%2711%27`))
		want := []string{"docs/a.txt", "docs/b.txt"}
		if strings.Join(foundNames(got), ",") != strings.Join(want, ",") {
			t.Errorf("= %v, want %v", foundNames(got), want)
		}
	})

	t.Run("nothing matches", func(t *testing.T) {
		got := decodeFind(t, find(t, h, `comp=blobs&where=%22Status%22%3D%27Nope%27`))
		if len(got.Blobs) != 0 {
			t.Errorf("= %v, want nothing", foundNames(got))
		}
		if got.NextMarker != "" {
			t.Errorf("NextMarker = %q with nothing left to page", got.NextMarker)
		}
	})
}

// A blob the predicate does not mention is not a match, and an UNTAGGED
// blob is never one: every comparison against an absent tag is false.
func TestFindNeverReturnsAnUntaggedBlob(t *testing.T) {
	h := findHandler(t)
	// The widest predicate a client can write still names a tag.
	got := decodeFind(t, find(t, h, `comp=blobs&where=%22Status%22%3E%3D%27%27`))
	for _, n := range foundNames(got) {
		if strings.Contains(n, "untagged") {
			t.Errorf("an untagged blob matched: %v", foundNames(got))
		}
	}
}

// A SNAPSHOT is never a result, and the discriminating case is a snapshot
// whose tags the BASE no longer carries.
//
// Microsoft: "Index tags are preserved for soft-deleted blobs and
// snapshots, but those tags aren't passed to the blob index engine, so you
// cannot use them to retrieve soft-deleted blobs and snapshots."
//
// The obvious test -- snapshot a blob and count the results -- CANNOT see
// the fault, which an injection proved: a snapshot keeps its base's name,
// so a walk that included it would produce the same "docs/a.txt" key the
// base already consumed and the paging marker would drop it. Measured as
// NO TEETH against that version. So the base is RETAGGED after the
// snapshot is taken: the snapshot alone still carries the old value, and
// a query for that value must find nothing at all.
func TestFindSkipsSnapshots(t *testing.T) {
	h := findHandler(t)
	rec := condCall(t, h, http.MethodPut, "/docs/a.txt", "comp=snapshot", "", nil)
	if rec.Code != 201 {
		t.Fatalf("snapshot = %d: %s", rec.Code, rec.Body)
	}
	// Move the base off the value the snapshot holds.
	rec = condCall(t, h, http.MethodPut, "/docs/a.txt", "comp=tags",
		`<Tags><TagSet><Tag><Key>Status</Key><Value>Archived</Value></Tag></TagSet></Tags>`, nil)
	if rec.Code != 204 {
		t.Fatalf("retag = %d: %s", rec.Code, rec.Body)
	}
	// Only the snapshot still says "In Progress" in the docs container.
	got := decodeFind(t, find(t, h,
		`comp=blobs&where=%40container%3D%27docs%27+AND+%22Status%22%3D%27In+Progress%27`))
	if len(got.Blobs) != 0 {
		t.Errorf("= %v, want nothing -- only the snapshot carries that tag now, and a snapshot's "+
			"tags are not in the index", foundNames(got))
	}
	// Control: the base is found under its NEW value, so the query itself
	// works and the empty answer above is about the snapshot.
	got = decodeFind(t, find(t, h,
		`comp=blobs&where=%40container%3D%27docs%27+AND+%22Status%22%3D%27Archived%27`))
	if len(got.Blobs) != 1 {
		t.Fatalf("the control found %v, want the retagged base", foundNames(got))
	}
}

// Paging: marker and NextMarker, with maxresults bounding the page.
//
// Microsoft: "If the request doesn't specify `maxresults` or specifies a
// value greater than 5,000, the server returns up to 5,000 items"; "If
// there are additional results to return, the service returns a
// continuation token in the `NextMarker` response element"; "Setting
// `maxresults` to a value less than or equal to zero results in error
// response code 400 (Bad Request)."
func TestFindPaging(t *testing.T) {
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	c, _ := a.CreateContainer("docs", nil, "")
	for i := 0; i < 5; i++ {
		b := c.PutBlob(&Blob{Name: fmt.Sprintf("b%d.txt", i), Content: []byte("x")})
		c.setTags(b, map[string]string{"Status": "x"})
	}
	h := NewHandler(store)

	var seen []string
	marker := ""
	for page := 0; ; page++ {
		if page > 10 {
			t.Fatal("paging does not terminate")
		}
		q := `comp=blobs&maxresults=2&where=%22Status%22%3D%27x%27`
		if marker != "" {
			q += "&marker=" + marker
		}
		got := decodeFind(t, find(t, h, q))
		if len(got.Blobs) > 2 {
			t.Fatalf("a page carries %d blobs, over maxresults=2", len(got.Blobs))
		}
		seen = append(seen, foundNames(got)...)
		if got.NextMarker == "" {
			break
		}
		marker = got.NextMarker
	}
	want := "docs/b0.txt,docs/b1.txt,docs/b2.txt,docs/b3.txt,docs/b4.txt"
	if strings.Join(seen, ",") != want {
		t.Errorf("paged through %v", seen)
	}
}

// What is refused, and with which code. Microsoft gives the STATUS for
// both and names no code, so InvalidQueryParameterValue is Nimbus's
// choice: the fault is in a query parameter's value, where the header's
// twin answers InvalidHeaderValue.
func TestFindRefusals(t *testing.T) {
	h := findHandler(t)
	for _, tc := range []struct{ name, query, says string }{
		{"no where at all", `comp=blobs`, "where"},
		{"an empty where", `comp=blobs&where=`, "where"},
		{"an unparseable expression", `comp=blobs&where=%22Status%22%3DDone`, "single quotes"},
		{"<>, which the filter does not have", `comp=blobs&where=%22Status%22%3C%3E%27x%27`, "<>"},
		{"OR, which the filter does not have", `comp=blobs&where=%22a%22%3D%27x%27+OR+%22b%22%3D%27y%27`, "OR"},
		{"same-sided ranges on one key",
			`comp=blobs&where=%22Rank%22%3E%2710%27+AND+%22Rank%22%3E%3D%2715%27`, "Rank"},
		{"maxresults of zero", `comp=blobs&maxresults=0&where=%22Status%22%3D%27x%27`, "maxresults"},
		{"a negative maxresults", `comp=blobs&maxresults=-1&where=%22Status%22%3D%27x%27`, "maxresults"},
		{"a maxresults that is not a number", `comp=blobs&maxresults=lots&where=%22Status%22%3D%27x%27`, "maxresults"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := find(t, h, tc.query)
			if rec.Code != 400 {
				t.Fatalf("= %d, want 400: %s", rec.Code, rec.Body)
			}
			if code := errorCodeOf(rec); code != "InvalidQueryParameterValue" {
				t.Errorf("the code is %q, want InvalidQueryParameterValue", code)
			}
			// Read the MESSAGE rather than the raw body: `<>` is
			// XML-escaped on the wire, so a substring search over the
			// bytes would miss the very operator the refusal names.
			var doc struct {
				Message string `xml:"Message"`
			}
			if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
				t.Fatalf("the refusal is not a storage error document: %v", err)
			}
			if !strings.Contains(doc.Message, tc.says) {
				t.Errorf("the refusal does not say %q: %s", tc.says, doc.Message)
			}
		})
	}
}

// maxresults above Microsoft's ceiling is CLAMPED, not refused: "If the
// request doesn't specify `maxresults` or specifies a value greater than
// 5,000, the server returns up to 5,000 items" -- the page says the server
// returns up to 5,000, not that it refuses the request.
func TestFindClampsMaxResults(t *testing.T) {
	h := findHandler(t)
	if rec := find(t, h, `comp=blobs&maxresults=99999&where=%22Status%22%3D%27Done%27`); rec.Code != 200 {
		t.Fatalf("= %d, want 200: %s", rec.Code, rec.Body)
	}
}

// An unreadable marker is refused rather than read as "start from the
// beginning", which would silently re-serve a page the client already had
// and never terminate for a client that pages until the marker stops
// changing.
func TestFindRefusesAnUnreadableMarker(t *testing.T) {
	h := findHandler(t)
	rec := find(t, h, `comp=blobs&marker=%21%21%21&where=%22Status%22%3D%27Done%27`)
	if rec.Code != 400 {
		t.Fatalf("= %d, want 400: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "marker") {
		t.Errorf("the refusal does not name the marker: %s", rec.Body)
	}
}

// A `@container`-only predicate does NOT return the container's untagged
// blobs.
//
// This is the one case where skipping an untagged blob is load-bearing
// rather than a shortcut: every other predicate names a tag, and an
// untagged blob fails every comparison against one anyway, so removing the
// skip changes nothing. `@container = 'docs'` names no tag at all, so
// without the skip it matches everything in the container -- which would
// be the blob index returning blobs the index does not hold.
//
// Found by an injection that reported NO TEETH against the first version
// of these tests: the skip really was unreachable by anything they sent.
// A missing case, not a weak test -- the same conclusion three injections
// reached in the blob-tags job a day earlier.
func TestAContainerOnlyPredicateStillSkipsUntaggedBlobs(t *testing.T) {
	h := findHandler(t)
	got := decodeFind(t, find(t, h, `comp=blobs&where=%40container%3D%27docs%27`))
	want := []string{"docs/a.txt", "docs/b.txt"}
	if strings.Join(foundNames(got), ",") != strings.Join(want, ",") {
		t.Errorf("= %v, want %v -- docs/untagged.txt carries no tags, so the index does not "+
			"hold it", foundNames(got), want)
	}
}
