package storage

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/avro"
)

// The change feed, measured from Microsoft's own page and from the client
// that reads it (azure-storage-blob-changefeed 12.0.0b5). See changefeed.go.

func feedAccount(t *testing.T, on bool) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stfeed")
	h := NewHandler(store)
	h.AccountSettings = func(string) AccountSettings { return AccountSettings{ChangeFeed: on} }
	if on {
		h.EnsureChangeFeed(a.Name)
	}
	return h, a
}

// Enabling the feature creates the container, with the initialisation file
// Microsoft documents -- "automatically created when you enable the change
// feed ... an always empty initialization file".
func TestEnablingTheChangeFeedCreatesItsContainerAndInitFile(t *testing.T) {
	_, a := feedAccount(t, true)
	c := a.Container(ChangeFeedContainer)
	if c == nil {
		t.Fatalf("no %s container after the feature was enabled", ChangeFeedContainer)
	}
	b := c.Blob(initSegmentPath)
	if b == nil {
		t.Fatalf("no %s; the client lists idx/segments/ and Microsoft says this one is always there", initSegmentPath)
	}
	// "Always empty" is about the CHANGES, not the bytes: Microsoft's own
	// listing shows this file at 584 bytes and the reading client parses it
	// like any other segment -- a zero-byte one crashed
	// azure-storage-blob-changefeed 12.0.0b5 on its first segment.
	var doc struct {
		Begin          string `json:"begin"`
		ChunkFilePaths []string
	}
	if err := json.Unmarshal(b.Content, &doc); err != nil {
		t.Fatalf("the initialisation file is not a readable manifest, which the client parses: %v", err)
	}
	if len(doc.ChunkFilePaths) != 0 {
		t.Errorf("the initialisation file names chunks: %v", doc.ChunkFilePaths)
	}
	if doc.Begin != "1601-01-01T00:00:00.000Z" {
		t.Errorf("begin = %q, want the instant its own path spells", doc.Begin)
	}
}

// With the feature off nothing is written at all, which is also what an
// account whose blobServices never mentioned it looks like.
func TestWithTheChangeFeedOffNothingIsRecorded(t *testing.T) {
	h, a := feedAccount(t, false)
	_ = h
	c, _ := a.CreateContainer("c", nil, "")
	c.PutBlob(&Blob{Name: "b", Content: []byte("hi"), BlobType: "BlockBlob"})
	h.blobEvent("BlobCreated", "PutBlob", a, c, c.Blob("b"))
	if a.Container(ChangeFeedContainer) != nil {
		t.Error("a change feed container was created for an account that has the feature off")
	}
}

func segmentPathAt(tm time.Time) string {
	return tm.UTC().Format("idx/segments/2006/01/02/1504") + "/meta.json"
}

// A segment is hourly and its path is the start of the hour, which is what
// the client parses to filter by time -- it reads year, month and day from
// the path's tokens and the hour from the first two characters of the next.
func TestAnEventWritesItsHourlySegmentManifest(t *testing.T) {
	h, a := feedAccount(t, true)
	c, _ := a.CreateContainer("c", nil, "")
	c.PutBlob(&Blob{Name: "b", Content: []byte("hi"), BlobType: "BlockBlob"})
	at := time.Date(2026, 12, 22, 6, 37, 14, 0, time.UTC)
	h.recordChange(blobEventOf("BlobCreated", "PutBlob", a, c, c.Blob("b")), at)

	feed := a.Container(ChangeFeedContainer)
	want := "idx/segments/2026/12/22/0600/meta.json"
	if got := segmentPathAt(at.Truncate(time.Hour)); got != want {
		t.Fatalf("the test's own path helper gives %q, want %q", got, want)
	}
	m := feed.Blob(want)
	if m == nil {
		var have []string
		for _, b := range feed.Blobs("") {
			have = append(have, b.Name)
		}
		t.Fatalf("no manifest at %q; the container holds %v", want, have)
	}
	var doc struct {
		Version        int    `json:"version"`
		Begin          string `json:"begin"`
		IntervalSecs   int    `json:"intervalSecs"`
		Status         string `json:"status"`
		ChunkFilePaths []string
		Config         struct {
			NumShards     int    `json:"numShards"`
			RecordsFormat string `json:"recordsFormat"`
		}
	}
	if err := json.Unmarshal(m.Content, &doc); err != nil {
		t.Fatalf("the manifest is not JSON: %v", err)
	}
	if doc.IntervalSecs != 3600 {
		t.Errorf("intervalSecs = %d, want 3600: a segment is hourly", doc.IntervalSecs)
	}
	if doc.Begin != "2026-12-22T06:00:00.000Z" {
		t.Errorf("begin = %q, want the start of the hour", doc.Begin)
	}
	if doc.Config.RecordsFormat != "avro" {
		t.Errorf("recordsFormat = %q, want avro", doc.Config.RecordsFormat)
	}
	// The client strips the container from each path and then LISTS blobs
	// under it, so a chunk path is a directory prefix and must end in a slash.
	if len(doc.ChunkFilePaths) != 1 {
		t.Fatalf("want one shard, got %v", doc.ChunkFilePaths)
	}
	p := doc.ChunkFilePaths[0]
	if !strings.HasPrefix(p, ChangeFeedContainer+"/") {
		t.Errorf("a chunk path must carry the container, which the client strips: %q", p)
	}
	if !strings.HasSuffix(p, "/") {
		t.Errorf("a chunk path is a directory the client lists, so it ends in a slash: %q", p)
	}
	// And the chunk it names must really be there, under that prefix.
	inside := strings.TrimPrefix(p, ChangeFeedContainer+"/")
	if got := feed.Blobs(inside); len(got) == 0 {
		t.Errorf("the manifest names %q and no blob is under it", inside)
	}
}

// The log file is an APPEND blob, which is what Microsoft says and what lets
// an hour's events arrive one at a time, and the first is 00000.avro.
func TestTheLogFileIsAnAppendBlobNamedFromZero(t *testing.T) {
	h, a := feedAccount(t, true)
	c, _ := a.CreateContainer("c", nil, "")
	c.PutBlob(&Blob{Name: "b", Content: []byte("hi"), BlobType: "BlockBlob"})
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	h.recordChange(blobEventOf("BlobCreated", "PutBlob", a, c, c.Blob("b")), at)

	feed := a.Container(ChangeFeedContainer)
	want := "log/00/2026/12/22/0600/00000.avro"
	b := feed.Blob(want)
	if b == nil {
		t.Fatalf("no chunk at %q", want)
	}
	if b.BlobType != "AppendBlob" {
		t.Errorf("the chunk is a %s; Microsoft documents change feed files as append blobs", b.BlobType)
	}
	if len(b.Content) == 0 {
		t.Fatal("the chunk is empty")
	}
	if string(b.Content[:4]) != "Obj\x01" {
		t.Errorf("the chunk does not begin with the Avro magic: %q", b.Content[:4])
	}
}

// Two events in one hour go into ONE chunk, as two Avro blocks after a single
// header -- which is the whole reason the chunk is an append blob. A second
// header in the middle of a file is not readable.
func TestASecondEventInTheHourAppendsABlockAndNotAHeader(t *testing.T) {
	h, a := feedAccount(t, true)
	c, _ := a.CreateContainer("c", nil, "")
	c.PutBlob(&Blob{Name: "b", Content: []byte("hi"), BlobType: "BlockBlob"})
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	ev := blobEventOf("BlobCreated", "PutBlob", a, c, c.Blob("b"))
	h.recordChange(ev, at)
	first := len(a.Container(ChangeFeedContainer).Blob("log/00/2026/12/22/0600/00000.avro").Content)
	h.recordChange(ev, at.Add(time.Minute))

	b := a.Container(ChangeFeedContainer).Blob("log/00/2026/12/22/0600/00000.avro")
	if len(b.Content) <= first {
		t.Fatalf("the second event did not grow the chunk: %d then %d bytes", first, len(b.Content))
	}
	if n := strings.Count(string(b.Content), "Obj\x01"); n != 1 {
		t.Errorf("the chunk carries %d Avro headers; a container file has exactly one", n)
	}
	if n := strings.Count(string(b.Content), "avro.schema"); n != 1 {
		t.Errorf("the schema appears %d times; it belongs in the one header", n)
	}
}

// A new hour is a new segment and a new chunk, so a consumer can read one
// hour without reading the others.
func TestTheNextHourIsItsOwnSegmentAndChunk(t *testing.T) {
	h, a := feedAccount(t, true)
	c, _ := a.CreateContainer("c", nil, "")
	c.PutBlob(&Blob{Name: "b", Content: []byte("hi"), BlobType: "BlockBlob"})
	ev := blobEventOf("BlobCreated", "PutBlob", a, c, c.Blob("b"))
	h.recordChange(ev, time.Date(2026, 12, 22, 6, 59, 0, 0, time.UTC))
	h.recordChange(ev, time.Date(2026, 12, 22, 7, 0, 0, 0, time.UTC))

	feed := a.Container(ChangeFeedContainer)
	for _, p := range []string{
		"idx/segments/2026/12/22/0600/meta.json", "idx/segments/2026/12/22/0700/meta.json",
		"log/00/2026/12/22/0600/00000.avro", "log/00/2026/12/22/0700/00000.avro",
	} {
		if feed.Blob(p) == nil {
			t.Errorf("no %s", p)
		}
	}
}

// Every blob event that Event Grid raises is recorded, and the change feed
// hears it whether or not anything is listening for Event Grid -- the two are
// separate consumers of the same change.
func TestTheChangeFeedRecordsWithNoEventGridListener(t *testing.T) {
	h, a := feedAccount(t, true)
	if h.OnBlobEvent != nil {
		t.Fatal("the fixture has an Event Grid listener, so this asserts nothing")
	}
	c, _ := a.CreateContainer("c", nil, "")
	c.PutBlob(&Blob{Name: "b", Content: []byte("hi"), BlobType: "BlockBlob"})
	h.blobEvent("BlobCreated", "PutBlob", a, c, c.Blob("b"))

	feed := a.Container(ChangeFeedContainer)
	if n := len(feed.Blobs("log/")); n == 0 {
		t.Error("nothing was recorded, so the change feed only works when Event Grid is wired up")
	}
}

// The record carries the fields a consumer reads, with the subject shaped as
// Microsoft documents it.
func TestTheRecordNamesTheBlobTheWayAConsumerReadsIt(t *testing.T) {
	h, a := feedAccount(t, true)
	c, _ := a.CreateContainer("pics", nil, "")
	c.PutBlob(&Blob{Name: "a/b.txt", Content: []byte("hi"), BlobType: "BlockBlob", ContentType: "text/plain"})
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	h.recordChange(blobEventOf("BlobCreated", "PutBlob", a, c, c.Blob("a/b.txt")), at)

	raw := string(a.Container(ChangeFeedContainer).Blob("log/00/2026/12/22/0600/00000.avro").Content)
	for _, want := range []string{
		"/blobServices/default/containers/pics/blobs/a/b.txt",
		"BlobCreated", "PutBlob", "BlockBlob", "text/plain",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("the record does not carry %q", want)
		}
	}
}

// index reads what a consumer sees of an hour's records, in order.
func feedText(a *Account, path string) string {
	b := a.Container(ChangeFeedContainer).Blob(path)
	if b == nil {
		return ""
	}
	return string(b.Content)
}

var sequencerRE = regexp.MustCompile(`0{20}[0-9a-f]{28}`)

// The sequencer orders the records, so it must rise and never repeat, also
// after a restart: a counter in memory began again there (measured 2026-12-22).
func TestTheSequencerRisesAcrossHoursAndARestart(t *testing.T) {
	h, a := feedAccount(t, true)
	six := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	ev := BlobEvent{Type: "BlobCreated", API: "PutBlob", Account: a.Name, Container: "c", Blob: "b"}
	h.recordChange(ev, six)
	again := NewHandler(h.store)
	again.AccountSettings = h.AccountSettings
	again.recordChange(ev, six.Add(time.Minute))
	again.recordChange(ev, six.Add(time.Hour))

	got := sequencerRE.FindAllString(feedText(a, "log/00/2026/12/22/0600/00000.avro")+feedText(a, "log/00/2026/12/22/0700/00000.avro"), -1)
	if len(got) != 3 || !(got[0] < got[1] && got[1] < got[2]) {
		t.Errorf("sequencers = %v, want three that rise", got)
	}
}

// Every write is its own request, so appends overlap. None may be lost.
func TestConcurrentChangesAreAllRecorded(t *testing.T) {
	h, a := feedAccount(t, true)
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.appendChange(a, BlobEvent{Type: "BlobCreated", API: "PutBlob", Account: a.Name, Container: "c", Blob: "b"}, at)
		}()
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, s := range sequencerRE.FindAllString(feedText(a, "log/00/2026/12/22/0600/00000.avro"), -1) {
		seen[s] = true
	}
	if len(seen) != 64 {
		t.Errorf("%d distinct records of 64", len(seen))
	}
}

// A reader holds the chunk it was given, so an append must not change it.
func TestAnAppendDoesNotChangeTheChunkAReaderHolds(t *testing.T) {
	h, a := feedAccount(t, true)
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	ev := BlobEvent{Type: "BlobCreated", API: "PutBlob", Account: a.Name, Container: "c", Blob: "b"}
	h.recordChange(ev, at)
	held := a.Container(ChangeFeedContainer).Blob("log/00/2026/12/22/0600/00000.avro")
	was := len(held.Content)
	h.recordChange(ev, at)
	if len(held.Content) != was {
		t.Errorf("the chunk a reader holds went from %d to %d bytes", was, len(held.Content))
	}
}

// The JavaScript client reads meta/segments.json first, and takes only the
// segments before lastConsumable.
func TestLastConsumableCoversTheNewestSegment(t *testing.T) {
	h, a := feedAccount(t, true)
	if s := feedText(a, "meta/segments.json"); !strings.Contains(s, `"lastConsumable":"1601-01-01T00:00:00.000Z"`) {
		t.Errorf("a new feed's meta/segments.json = %s", s)
	}
	ev := BlobEvent{Type: "BlobCreated", API: "PutBlob", Account: a.Name, Container: "c", Blob: "b"}
	for _, hour := range []int{7, 6} { // a late record must not move it back
		h.recordChange(ev, time.Date(2026, 12, 22, hour, 30, 0, 0, time.UTC))
	}
	if s := feedText(a, "meta/segments.json"); !strings.Contains(s, `"lastConsumable":"2026-12-22T08:00:00.000Z"`) {
		t.Errorf("meta/segments.json = %s, want past the 07:00 segment", s)
	}
}

// "The Segments start out in Publishing status", and retentionInDays deletes.
func TestTheSweepFinalizesAndExpiresSegments(t *testing.T) {
	h, a := feedAccount(t, true)
	h.AccountSettings = func(string) AccountSettings { return AccountSettings{ChangeFeed: true, ChangeFeedRetention: 2} }
	six := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	h.recordChange(BlobEvent{Type: "BlobCreated", API: "PutBlob", Account: a.Name, Container: "c", Blob: "b"}, six)
	manifest := "idx/segments/2026/12/22/0600/meta.json"
	for _, step := range []struct {
		at   time.Time
		want string
	}{
		{six.Add(59 * time.Minute), `"Publishing"`},
		{six.Add(time.Hour), `"Finalized"`},
		{six.Add(49*time.Hour - time.Second), `"Finalized"`},
	} {
		h.SweepChangeFeeds(step.at)
		if s := feedText(a, manifest); !strings.Contains(s, step.want) {
			t.Errorf("at %s the manifest is %s, want %s", step.at, s, step.want)
		}
	}
	h.SweepChangeFeeds(six.Add(49 * time.Hour))
	if feedText(a, manifest) != "" || feedText(a, "log/00/2026/12/22/0600/00000.avro") != "" {
		t.Error("the segment is still there past its retention")
	}
	if feedText(a, initSegmentPath) == "" {
		t.Error("retention took the initialisation file")
	}
}

func TestAFullChunkIsFollowedByAnother(t *testing.T) {
	h, a := feedAccount(t, true)
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	for i := 0; i <= recordsPerChunk; i++ {
		h.appendChange(a, BlobEvent{Type: "BlobCreated", API: "PutBlob", Account: a.Name, Container: "c", Blob: "b"}, at)
	}
	second := feedText(a, "log/00/2026/12/22/0600/00001.avro")
	if !strings.HasPrefix(second, "Obj\x01") {
		t.Fatalf("no second chunk with a header of its own: %d bytes", len(second))
	}
	first := sequencerRE.FindAllString(feedText(a, "log/00/2026/12/22/0600/00000.avro"), -1)
	if next := sequencerRE.FindString(second); next <= first[len(first)-1] {
		t.Errorf("the second chunk starts at %s, not after %s", next, first[len(first)-1])
	}
}

// Requests to the dfs endpoint "aren't logged".
func TestADataLakeChangeIsNotRecorded(t *testing.T) {
	h, a := feedAccount(t, true)
	for _, api := range []string{"CreateFile", "FlushWithClose", "DeleteFile"} {
		h.recordChange(BlobEvent{Type: "BlobCreated", API: api, Account: a.Name, Container: "c", Blob: "b"}, time.Now())
	}
	if n := len(a.Container(ChangeFeedContainer).Blobs("log/")); n != 0 {
		t.Errorf("%d chunks were written", n)
	}
}

// Through real requests: which writes are recorded, that a client cannot write
// to the feed, and that List Containers does not show it.
func TestTheChangeFeedThroughRequests(t *testing.T) {
	h, _ := newCondHandler(t)
	a := h.store.Account("stnimbus")
	// Versioning is on, so a manifest stored the ordinary way would leave a
	// version behind at every event.
	h.AccountSettings = func(string) AccountSettings {
		return AccountSettings{ChangeFeed: true, Versioning: true, BlobRetention: 7}
	}
	// Reading the feed is what gives its container the account's keep rules.
	h.EnsureChangeFeed(a.Name)
	condCall(t, h, "GET", "/"+ChangeFeedContainer, "restype=container&comp=list", "", nil)
	for _, c := range []struct {
		method, query string
		headers       map[string]string
		event         string
	}{
		{"PUT", "", map[string]string{"x-ms-blob-type": "BlockBlob"}, "PutBlob"},
		{"PUT", "comp=metadata", map[string]string{"x-ms-meta-k": "v2"}, "SetBlobMetadata"},
		{"PUT", "comp=properties", map[string]string{"x-ms-blob-cache-control": "max-age=77"}, "SetBlobProperties"},
		{"PUT", "comp=snapshot", nil, "SnapshotBlob"},
		{"PUT", "comp=tier", map[string]string{"x-ms-access-tier": "Cool"}, "SetBlobTier"},
		{"DELETE", "", map[string]string{"x-ms-delete-snapshots": "include"}, "DeleteBlob"},
	} {
		if rec := condCall(t, h, c.method, "/docs/x", c.query, "", c.headers); rec.Code >= 300 {
			t.Fatalf("%s ?%s = %d %s", c.method, c.query, rec.Code, rec.Body)
		}
		var log string
		for _, b := range a.Container(ChangeFeedContainer).Blobs("log/") {
			log += string(b.Content)
		}
		if n := strings.Count(log, c.event); n != 1 {
			t.Errorf("%s is recorded %d times, want once", c.event, n)
		}
		if c.event == "SetBlobProperties" && !strings.Contains(log, "max-age=77") {
			t.Error("the record does not say what the property became")
		}
	}

	feed := a.Container(ChangeFeedContainer)
	if n := len(feed.snaps) + len(feed.gone); n != 0 {
		t.Errorf("the feed kept %d old copies of its own files", n)
	}
	for _, b := range feed.Blobs("") {
		if b.Version != "" {
			t.Errorf("%s was given a version", b.Name)
		}
	}
	if rec := condCall(t, h, "GET", "/", "comp=list", "", nil); strings.Contains(rec.Body.String(), ChangeFeedContainer) || !strings.Contains(rec.Body.String(), "docs") {
		t.Errorf("List Containers = %s, want docs and not the feed", rec.Body)
	}
	if rec := condCall(t, h, "GET", "/"+ChangeFeedContainer, "restype=container&comp=list", "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "meta/segments.json") {
		t.Errorf("listing the feed itself = %d %s", rec.Code, rec.Body)
	}
	for _, w := range []struct{ method, path, query string }{
		{"PUT", "/" + ChangeFeedContainer + "/x", ""},
		{"DELETE", "/" + ChangeFeedContainer + "/meta/segments.json", ""},
		{"DELETE", "/" + ChangeFeedContainer, "restype=container"},
	} {
		if rec := condCall(t, h, w.method, w.path, w.query, "", map[string]string{"x-ms-blob-type": "BlockBlob"}); rec.Code != 403 {
			t.Errorf("%s %s = %d, want 403", w.method, w.path, rec.Code)
		}
	}
	if feed.Blob("meta/segments.json") == nil {
		t.Error("a refused delete removed the file")
	}
}

// Every block must end with the marker the header declared, also when the
// append is made after a restart.
func TestEveryAppendEndsWithTheHeadersMarker(t *testing.T) {
	h, a := feedAccount(t, true)
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	ev := BlobEvent{Type: "BlobCreated", API: "PutBlob", Account: a.Name, Container: "c", Blob: "b"}
	tail := func() string {
		s := feedText(a, "log/00/2026/12/22/0600/00000.avro")
		return s[len(s)-avro.SyncSize:]
	}
	h.recordChange(ev, at)
	first := tail()
	h.recordChange(ev, at)
	if second := tail(); second != first {
		t.Errorf("the second block ends with %x, the first with %x", second, first)
	}
}
