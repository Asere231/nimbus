package storage

import (
	"bytes"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Page blobs and append blobs. The two types that are not a file, and
// the difference is the whole reason they exist -- see blobtypes.go.

func blobTestHandler(t *testing.T) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	if _, ok := a.CreateContainer("disks", nil, ""); !ok {
		t.Fatal("could not create the container")
	}
	return NewHandler(store), a
}

// blobCall drives one request against the blob endpoint.
func blobCall(t *testing.T, h *Handler, a *Account, method, path, body string,
	headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var r *strings.Reader
	if body != "" {
		r = strings.NewReader(body)
	} else {
		r = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, r)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.serveBlob(rec, req, a)
	return rec
}

// --- page blobs ---------------------------------------------------------

// A page blob is created EMPTY at a declared length. That is the whole
// shape of the type: the size comes first and the bytes later, which is
// what makes it a disk rather than a file.
func TestAPageBlobIsCreatedEmptyAtItsDeclaredLength(t *testing.T) {
	h, a := blobTestHandler(t)

	rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type":           "PageBlob",
		"x-ms-blob-content-length": "2048",
	})
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}

	b := a.Container("disks").Blob("vhd")
	if b == nil {
		t.Fatal("no blob was created")
	}
	if b.BlobType != "PageBlob" {
		t.Errorf("BlobType = %q", b.BlobType)
	}
	if len(b.Content) != 2048 {
		t.Errorf("the blob is %d bytes, want 2048", len(b.Content))
	}
	if !bytes.Equal(b.Content, make([]byte, 2048)) {
		t.Error("a fresh page blob is not all zeros")
	}
	// And NOTHING is written yet, which is what a backup tool reads to
	// decide there is nothing to copy.
	if ranges := b.PageRanges(); len(ranges) != 0 {
		t.Errorf("a fresh page blob reports written ranges: %v", ranges)
	}
}

// The length must be page-aligned and present. Rounding up instead
// would give the blob a size its own client did not ask for, and every
// later range check would be measured against the wrong length.
func TestAPageBlobsLengthMustBeAlignedAndPresent(t *testing.T) {
	h, a := blobTestHandler(t)
	// The names go into the URL, so they carry no spaces: a space in a
	// request target makes httptest.NewRequest PANIC on a malformed
	// HTTP version, naming neither the test nor the key that did it.
	for name, hdrs := range map[string]map[string]string{
		"missing":    {"x-ms-blob-type": "PageBlob"},
		"unaligned":  {"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "1000"},
		"nonnumeric": {"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "big"},
	} {
		rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd-"+name, "", hdrs)
		if rec.Code != 400 {
			t.Errorf("%s length gave %d, want 400: %s", name, rec.Code, rec.Body)
		}
	}
}

// A body on the create is REFUSED rather than stored. A client sending
// one has misunderstood the type, and silently dropping it would leave
// them hunting for bytes that never arrived.
func TestAPageBlobCreateRefusesABody(t *testing.T) {
	h, a := blobTestHandler(t)
	rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd", "some bytes", map[string]string{
		"x-ms-blob-type":           "PageBlob",
		"x-ms-blob-content-length": "512",
	})
	if rec.Code != 400 {
		t.Errorf("a body on the create gave %d, want 400: %s", rec.Code, rec.Body)
	}
}

func TestWritingAndClearingPages(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "2048",
	})

	// Write the second page.
	rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page",
		strings.Repeat("A", 512), map[string]string{
			"x-ms-page-write": "update", "Range": "bytes=512-1023",
		})
	if rec.Code != 201 {
		t.Fatalf("put page: %d %s", rec.Code, rec.Body)
	}
	b := a.Container("disks").Blob("vhd")
	if b.Content[511] != 0 || b.Content[512] != 'A' || b.Content[1023] != 'A' || b.Content[1024] != 0 {
		t.Error("the page landed at the wrong offset")
	}
	ranges := b.PageRanges()
	if len(ranges) != 1 || ranges[0].Start != 512 || ranges[0].End != 1023 {
		t.Fatalf("ranges = %v", ranges)
	}

	// An ADJACENT page merges into one span. Reporting them separately
	// would make the page list grow without bound for a sequential
	// writer.
	blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page",
		strings.Repeat("B", 512), map[string]string{
			"x-ms-page-write": "update", "Range": "bytes=1024-1535",
		})
	ranges = a.Container("disks").Blob("vhd").PageRanges()
	if len(ranges) != 1 || ranges[0].Start != 512 || ranges[0].End != 1535 {
		t.Errorf("adjacent pages did not merge: %v", ranges)
	}

	// A CLEAR in the MIDDLE splits the span in two. Handling only the
	// ends would silently report a cleared page as still written.
	rec = blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page", "", map[string]string{
		"x-ms-page-write": "clear", "Range": "bytes=1024-1535",
	})
	if rec.Code != 201 {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	b = a.Container("disks").Blob("vhd")
	if b.Content[1024] != 0 {
		t.Error("the clear did not zero the bytes")
	}
	ranges = b.PageRanges()
	if len(ranges) != 1 || ranges[0].End != 1023 {
		t.Errorf("after clearing the tail, ranges = %v", ranges)
	}
}

// The written ranges are TRACKED, not derived from the bytes. A client
// may legitimately write a page of ZEROS, and scanning the content for
// non-zero bytes would report that page as never written -- which a
// backup tool reading the page list would then skip, so the restored
// disk would differ from the original.
func TestAPageOfRealZerosCountsAsWritten(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "1024",
	})
	rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page",
		strings.Repeat("\x00", 512), map[string]string{
			"x-ms-page-write": "update", "Range": "bytes=0-511",
		})
	if rec.Code != 201 {
		t.Fatalf("put page: %d %s", rec.Code, rec.Body)
	}
	ranges := a.Container("disks").Blob("vhd").PageRanges()
	if len(ranges) != 1 || ranges[0].Start != 0 || ranges[0].End != 511 {
		t.Errorf("a page of real zeros is not reported as written: %v", ranges)
	}
}

// The body must match the range EXACTLY. Padding or truncating would
// write bytes at offsets the client did not name -- silent corruption
// inside a sparse blob, which is the hardest place to notice it.
func TestAPageWriteRefusesAMismatchedBody(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "1024",
	})
	for name, body := range map[string]string{
		"short": strings.Repeat("A", 100),
		"long":  strings.Repeat("A", 600),
	} {
		rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page", body,
			map[string]string{"x-ms-page-write": "update", "Range": "bytes=0-511"})
		if rec.Code != 400 {
			t.Errorf("a %s body gave %d, want 400: %s", name, rec.Code, rec.Body)
		}
	}
}

func TestAPageWriteMustBeAlignedAndInBounds(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "1024",
	})
	for name, c := range map[string]struct {
		rng  string
		want int
	}{
		"unaligned start": {"bytes=100-611", 400},
		"unaligned end":   {"bytes=0-500", 400},
		"open ended":      {"bytes=0-", 400},
		"past the end":    {"bytes=1024-1535", 416},
		"no range at all": {"", 400},
	} {
		hdrs := map[string]string{"x-ms-page-write": "update"}
		if c.rng != "" {
			hdrs["Range"] = c.rng
		}
		rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page",
			strings.Repeat("A", 512), hdrs)
		if rec.Code != c.want {
			t.Errorf("%s gave %d, want %d: %s", name, rec.Code, c.want, rec.Body)
		}
	}
}

func TestGetPageRangesReportsWhatWasWritten(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "4096",
	})
	for _, start := range []int{0, 2048} {
		blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page",
			strings.Repeat("A", 512), map[string]string{
				"x-ms-page-write": "update",
				"Range":           "bytes=" + strconv.Itoa(start) + "-" + strconv.Itoa(start+511),
			})
	}

	rec := blobCall(t, h, a, http.MethodGet, "/disks/vhd?comp=pagelist", "", nil)
	if rec.Code != 200 {
		t.Fatalf("pagelist: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		XMLName xml.Name    `xml:"PageList"`
		Ranges  []pageRange `xml:"PageRange"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("the page list is not readable XML: %v\n%s", err, rec.Body)
	}
	if len(list.Ranges) != 2 {
		t.Fatalf("ranges = %v", list.Ranges)
	}
	// SORTED, so a client walking them does not have to.
	if list.Ranges[0].Start != 0 || list.Ranges[1].Start != 2048 {
		t.Errorf("the ranges are not in order: %v", list.Ranges)
	}
	if got := rec.Header().Get("x-ms-blob-content-length"); got != "4096" {
		t.Errorf("x-ms-blob-content-length = %q", got)
	}
}

// A `prevsnapshot` diff is ANSWERED now that snapshots exist (see
// snapshot_test.go), so this test used to assert a refusal of a working
// feature -- the rot a refusal list suffers as the code improves. What stays
// refused is a value that is not a timestamp at all, which is malformed for
// ever.
func TestAnUnreadablePrevsnapshotIsRefused(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "512",
	})
	rec := blobCall(t, h, a, http.MethodGet,
		"/disks/vhd?comp=pagelist&prevsnapshot=yesterday", "", nil)
	if rec.Code != 400 {
		t.Errorf("prevsnapshot=yesterday gave %d, want 400: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "prevsnapshot") {
		t.Errorf("the refusal does not say which parameter:\n%s", rec.Body)
	}
}

// Shrinking drops the ranges beyond the new end, or the page list would
// name pages outside the blob and a reader following it would ask for a
// range the server then refuses.
func TestResizingAPageBlobTrimsItsRanges(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "2048",
	})
	blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page",
		strings.Repeat("A", 512), map[string]string{
			"x-ms-page-write": "update", "Range": "bytes=1536-2047",
		})

	rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=properties", "",
		map[string]string{"x-ms-blob-content-length": "1024"})
	if rec.Code != 200 {
		t.Fatalf("resize: %d %s", rec.Code, rec.Body)
	}
	b := a.Container("disks").Blob("vhd")
	if len(b.Content) != 1024 {
		t.Errorf("the blob is %d bytes after the resize", len(b.Content))
	}
	if ranges := b.PageRanges(); len(ranges) != 0 {
		t.Errorf("a range beyond the new end survived: %v", ranges)
	}

	// And GROWING adds zeros rather than refusing.
	if rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=properties", "",
		map[string]string{"x-ms-blob-content-length": "4096"}); rec.Code != 200 {
		t.Fatalf("grow: %d %s", rec.Code, rec.Body)
	}
	if n := len(a.Container("disks").Blob("vhd").Content); n != 4096 {
		t.Errorf("the blob is %d bytes after growing, want 4096", n)
	}
}

// --- append blobs -------------------------------------------------------

func TestAppendingToAnAppendBlob(t *testing.T) {
	h, a := blobTestHandler(t)
	rec := blobCall(t, h, a, http.MethodPut, "/disks/log", "",
		map[string]string{"x-ms-blob-type": "AppendBlob"})
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if b := a.Container("disks").Blob("log"); b.BlobType != "AppendBlob" || len(b.Content) != 0 {
		t.Fatalf("a fresh append blob is %q with %d bytes", b.BlobType, len(b.Content))
	}

	for i, line := range []string{"first\n", "second\n"} {
		rec := blobCall(t, h, a, http.MethodPut, "/disks/log?comp=appendblock", line, nil)
		if rec.Code != 201 {
			t.Fatalf("append %d: %d %s", i, rec.Code, rec.Body)
		}
		// The OFFSET this block landed at, which is what a client feeds
		// back as the next appendpos.
		want := "0"
		if i == 1 {
			want = "6"
		}
		if got := rec.Header().Get("x-ms-blob-append-offset"); got != want {
			t.Errorf("append %d landed at offset %q, want %q", i, got, want)
		}
		if got := rec.Header().Get("x-ms-blob-committed-block-count"); got != strconv.Itoa(i+1) {
			t.Errorf("after append %d the block count is %q", i, got)
		}
	}
	if got := string(a.Container("disks").Blob("log").Content); got != "first\nsecond\n" {
		t.Errorf("the content is %q", got)
	}
}

// The append POSITION condition is how two writers to one log avoid
// interleaving: each says where it believes the end is, and exactly one
// of them is right. Ignoring it would let both appends land and the
// loser never learn it had raced.
func TestTheAppendPositionConditionIsHonoured(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/log", "",
		map[string]string{"x-ms-blob-type": "AppendBlob"})
	blobCall(t, h, a, http.MethodPut, "/disks/log?comp=appendblock", "hello", nil)

	// The right offset is allowed.
	if rec := blobCall(t, h, a, http.MethodPut, "/disks/log?comp=appendblock", "!",
		map[string]string{"x-ms-blob-condition-appendpos": "5"}); rec.Code != 201 {
		t.Fatalf("a correct appendpos was refused: %d %s", rec.Code, rec.Body)
	}
	// A stale one is 412, which is what a client retries on.
	rec := blobCall(t, h, a, http.MethodPut, "/disks/log?comp=appendblock", "?",
		map[string]string{"x-ms-blob-condition-appendpos": "5"})
	if rec.Code != 412 {
		t.Fatalf("a stale appendpos gave %d, want 412: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "AppendPositionConditionNotMet") {
		t.Errorf("the refusal does not name the condition:\n%s", rec.Body)
	}
	// And the losing append did NOT land.
	if got := string(a.Container("disks").Blob("log").Content); got != "hello!" {
		t.Errorf("the refused append changed the content: %q", got)
	}
}

func TestTheMaxSizeConditionIsHonoured(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/log", "",
		map[string]string{"x-ms-blob-type": "AppendBlob"})

	rec := blobCall(t, h, a, http.MethodPut, "/disks/log?comp=appendblock",
		strings.Repeat("x", 20), map[string]string{"x-ms-blob-condition-maxsize": "10"})
	if rec.Code != 412 {
		t.Fatalf("an oversized append gave %d, want 412: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "MaxBlobSizeConditionNotMet") {
		t.Errorf("the refusal does not name the condition:\n%s", rec.Body)
	}
	if n := len(a.Container("disks").Blob("log").Content); n != 0 {
		t.Errorf("the refused append wrote %d bytes", n)
	}
}

// --- the types do not mix -----------------------------------------------

// An operation for one type against another is 409 InvalidBlobType, as
// real Azure answers. Accepting it would let a page write silently
// corrupt a block blob's bytes at an offset nobody checked.
func TestAnOperationForTheWrongBlobTypeIsRefused(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/file", "plain bytes",
		map[string]string{"x-ms-blob-type": "BlockBlob"})

	for name, call := range map[string]struct {
		path, body string
		hdrs       map[string]string
	}{
		"put page on a block blob": {"/disks/file?comp=page", strings.Repeat("A", 512),
			map[string]string{"x-ms-page-write": "update", "Range": "bytes=0-511"}},
		"append to a block blob": {"/disks/file?comp=appendblock", "more", nil},
	} {
		rec := blobCall(t, h, a, http.MethodPut, call.path, call.body, call.hdrs)
		if rec.Code != 409 {
			t.Errorf("%s gave %d, want 409: %s", name, rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "InvalidBlobType") {
			t.Errorf("%s: the refusal does not name InvalidBlobType:\n%s", name, rec.Body)
		}
	}
	// And the block blob's bytes are untouched.
	if got := string(a.Container("disks").Blob("file").Content); got != "plain bytes" {
		t.Errorf("the block blob was modified: %q", got)
	}

	// The page LIST is a read, so it is 409 rather than 400.
	rec := blobCall(t, h, a, http.MethodGet, "/disks/file?comp=pagelist", "", nil)
	if rec.Code != 409 {
		t.Errorf("a page list on a block blob gave %d, want 409: %s", rec.Code, rec.Body)
	}
}

// An unknown blob type is refused by NAME. It used to say "Nimbus
// emulates block blobs only", which was true and is now not.
func TestAnUnknownBlobTypeIsRefusedByName(t *testing.T) {
	h, a := blobTestHandler(t)
	rec := blobCall(t, h, a, http.MethodPut, "/disks/odd", "x",
		map[string]string{"x-ms-blob-type": "SomethingBlob"})
	if rec.Code != 400 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "SomethingBlob") {
		t.Errorf("the refusal does not name the type:\n%s", rec.Body)
	}
}

// A GET reports the type back, which is how a client knows what
// operations it may use.
func TestABlobReportsItsType(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "512",
	})
	rec := blobCall(t, h, a, http.MethodHead, "/disks/vhd", "", nil)
	if rec.Code != 200 {
		t.Fatalf("head: %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("x-ms-blob-type"); got != "PageBlob" {
		t.Errorf("x-ms-blob-type = %q", got)
	}
}

// --- across a restart ---------------------------------------------------

// A page blob's WRITTEN RANGES cannot be recovered from the bytes: a
// page of real zeros is written and a sparse page is not, and the two
// are byte-identical on disk. So losing them on a restart is silent --
// a backup reading the page list afterwards would copy nothing -- which
// is the shape of every persistence bug this project has found.
func TestPageAndAppendBlobsSurviveARestart(t *testing.T) {
	dir := t.TempDir()

	s1 := NewStore()
	if err := s1.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := s1.CreateAccount("stnimbus")
	c, ok := a.CreateContainer("disks", nil, "")
	if !ok {
		t.Fatal("could not create the container")
	}
	// A page blob with a written page of REAL ZEROS, which is the case
	// no amount of reading the bytes could reconstruct.
	page := &Blob{Name: "vhd", BlobType: "PageBlob", Content: make([]byte, 2048),
		SequenceNumber: 7}
	page.recordPages(1024, 1535)
	c.PutBlob(page)
	c.PutBlob(&Blob{Name: "log", BlobType: "AppendBlob",
		Content: []byte("one\ntwo\n"), CommittedBlocks: 2})
	// And an ordinary block blob beside them, so the restart is not
	// tested only on the new shapes.
	c.PutBlob(&Blob{Name: "file", Content: []byte("plain"), ContentType: "text/plain"})
	s1.Save(a)

	s2 := NewStore()
	if err := s2.Persist(dir); err != nil {
		t.Fatal(err)
	}
	restored := s2.Account("stnimbus").Container("disks")
	if restored == nil {
		t.Fatal("the container did not survive the restart")
	}

	gotPage := restored.Blob("vhd")
	if gotPage == nil || gotPage.BlobType != "PageBlob" {
		t.Fatalf("the page blob came back as %v", gotPage)
	}
	if len(gotPage.Content) != 2048 {
		t.Errorf("the page blob is %d bytes after the restart", len(gotPage.Content))
	}
	if gotPage.SequenceNumber != 7 {
		t.Errorf("the sequence number is %d after the restart", gotPage.SequenceNumber)
	}
	ranges := gotPage.PageRanges()
	if len(ranges) != 1 || ranges[0].Start != 1024 || ranges[0].End != 1535 {
		t.Errorf("the written ranges did not survive: %v", ranges)
	}

	gotLog := restored.Blob("log")
	if gotLog == nil || gotLog.BlobType != "AppendBlob" {
		t.Fatalf("the append blob came back as %v", gotLog)
	}
	if gotLog.CommittedBlocks != 2 {
		t.Errorf("the committed block count is %d after the restart", gotLog.CommittedBlocks)
	}
	if string(gotLog.Content) != "one\ntwo\n" {
		t.Errorf("the append blob holds %q", gotLog.Content)
	}

	// A BLOCK blob still comes back as one with the field absent from
	// the file, which is what makes a data directory written before
	// these types existed load unchanged.
	gotFile := restored.Blob("file")
	if gotFile == nil || gotFile.BlobType != "BlockBlob" {
		t.Fatalf("the block blob came back as %v", gotFile)
	}
}

// A manifest written BEFORE page and append blobs existed has no
// blobType field at all, and must still load -- every blob in such a
// directory is a block blob. The field is omitted on the way out for
// exactly this reason, so the file this version writes for a block blob
// is byte-identical to what the previous one wrote.
func TestAManifestWithNoBlobTypeLoadsAsBlockBlobs(t *testing.T) {
	dir := t.TempDir()
	s1 := NewStore()
	if err := s1.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := s1.CreateAccount("stnimbus")
	c, _ := a.CreateContainer("uploads", nil, "")
	c.PutBlob(&Blob{Name: "readme.txt", Content: []byte("hi"), BlobType: "BlockBlob"})
	s1.Save(a)

	// The manifest must not mention a type for a block blob.
	manifest := readAccountManifest(t, dir)
	if strings.Contains(manifest, "blobType") {
		t.Errorf("a block blob wrote a blobType into the manifest:\n%s", manifest)
	}

	s2 := NewStore()
	if err := s2.Persist(dir); err != nil {
		t.Fatal(err)
	}
	b := s2.Account("stnimbus").Container("uploads").Blob("readme.txt")
	if b == nil || b.BlobType != "BlockBlob" {
		t.Fatalf("a typeless blob loaded as %v", b)
	}
}

// readAccountManifest reads the on-disk manifest, so a test can assert
// about the FILE rather than about what a fresh load makes of it.
func readAccountManifest(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "stnimbus", "account.json"))
	if err != nil {
		t.Fatalf("reading the manifest: %v", err)
	}
	return string(raw)
}

// Clearing the MIDDLE of a written span leaves TWO ranges. The earlier
// test clears a span's tail, which only exercises one of the two
// branches -- an injection deleting the other survived it, because a
// tail clear never needs the split.
func TestClearingTheMiddleOfASpanSplitsIt(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/disks/vhd", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "2048",
	})
	// One contiguous written span over all four pages.
	rec := blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page",
		strings.Repeat("A", 2048), map[string]string{
			"x-ms-page-write": "update", "Range": "bytes=0-2047",
		})
	if rec.Code != 201 {
		t.Fatalf("put page: %d %s", rec.Code, rec.Body)
	}
	if ranges := a.Container("disks").Blob("vhd").PageRanges(); len(ranges) != 1 {
		t.Fatalf("the write did not make one span: %v", ranges)
	}

	// Clear the two middle pages.
	rec = blobCall(t, h, a, http.MethodPut, "/disks/vhd?comp=page", "", map[string]string{
		"x-ms-page-write": "clear", "Range": "bytes=512-1535",
	})
	if rec.Code != 201 {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	ranges := a.Container("disks").Blob("vhd").PageRanges()
	if len(ranges) != 2 {
		t.Fatalf("clearing the middle gave %v, want two spans", ranges)
	}
	if ranges[0].Start != 0 || ranges[0].End != 511 {
		t.Errorf("the first span is %v, want 0-511", ranges[0])
	}
	if ranges[1].Start != 1536 || ranges[1].End != 2047 {
		t.Errorf("the second span is %v, want 1536-2047", ranges[1])
	}
	// And the bytes on either side survived.
	b := a.Container("disks").Blob("vhd")
	if b.Content[0] != 'A' || b.Content[2047] != 'A' || b.Content[512] != 0 || b.Content[1535] != 0 {
		t.Error("the clear took the wrong bytes")
	}
}
