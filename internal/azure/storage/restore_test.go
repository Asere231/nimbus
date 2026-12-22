package storage

import (
	"strings"
	"testing"
	"time"
)

// restoreFixture sets the clock, so a restore point is a chosen instant.
type restoreFixture struct {
	h   *Handler
	a   *Account
	now time.Time
}

func newRestoreFixture(t *testing.T) *restoreFixture {
	h, seed := newCondHandler(t)
	seed.Created = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) // on the fixture's clock, not the real one
	f := &restoreFixture{h: h, a: h.store.Account("stnimbus"), now: time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)}
	h.AccountSettings = func(string) AccountSettings {
		return AccountSettings{ChangeFeed: true, Versioning: true, BlobRetention: 7, ContainerRetention: 7}
	}
	h.now = func() time.Time { return f.now }
	return f
}

// call makes a request a minute after the one before, and returns when.
func (f *restoreFixture) call(t *testing.T, method, path, query, body string, headers map[string]string) time.Time {
	t.Helper()
	f.now = f.now.Add(time.Minute)
	if rec := condCall(t, f.h, method, path, query, body, headers); rec.Code >= 300 {
		t.Fatalf("%s %s?%s = %d %s", method, path, query, rec.Code, rec.Body)
	}
	return f.now
}

var block = map[string]string{"x-ms-blob-type": "BlockBlob"}

func (f *restoreFixture) put(t *testing.T, name, body string) time.Time {
	t.Helper()
	return f.call(t, "PUT", "/docs/"+name, "", body, block)
}

func (f *restoreFixture) text(name string) string {
	b := f.a.Container("docs").Blob(name)
	if b == nil {
		return "(none)"
	}
	return string(b.Content)
}

func (f *restoreFixture) restore(at time.Time, ranges ...RestoreRange) string {
	f.now = f.now.Add(time.Minute)
	if len(ranges) == 0 {
		ranges = []RestoreRange{{}}
	}
	return f.h.RestoreBlobs("stnimbus", at, ranges)
}

func TestARestorePutsEachBlobBackToWhatItWas(t *testing.T) {
	f := newRestoreFixture(t)
	f.put(t, "changed", "one")
	f.put(t, "deleted", "keep")
	f.put(t, "gone-before", "old")
	f.call(t, "DELETE", "/docs/gone-before", "", "", nil)
	f.put(t, "same", "same")
	f.call(t, "PUT", "/docs/meta", "", "m", map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-meta-k": "v1"})
	at := f.put(t, "rewritten", "first")

	f.put(t, "changed", "two")
	f.put(t, "changed", "three")
	f.call(t, "DELETE", "/docs/deleted", "", "", nil)
	f.put(t, "gone-before", "again")
	f.put(t, "new", "new")
	f.call(t, "PUT", "/docs/meta", "comp=metadata", "", map[string]string{"x-ms-meta-k": "v2"})
	f.call(t, "DELETE", "/docs/rewritten", "", "", nil)
	f.put(t, "rewritten", "second")
	same := f.a.Container("docs").Blob("same")
	last := f.now

	want := map[string]string{"changed": "one", "deleted": "keep", "gone-before": "(none)", "same": "same",
		"new": "(none)", "rewritten": "first", "meta": "m"}
	check := func(when string) {
		t.Helper()
		for name, body := range want {
			if got := f.text(name); got != body {
				t.Errorf("%s: %s = %q, want %q", when, name, got, body)
			}
		}
	}
	if why := f.restore(at); why != "" {
		t.Fatalf("the restore failed: %s", why)
	}
	check("restored")
	if m := f.a.Container("docs").Blob("meta").Metadata["k"]; m != "v1" {
		t.Errorf("metadata k = %q, want v1", m)
	}
	if f.a.Container("docs").Blob("same") != same {
		t.Error("a blob that had not changed was written again")
	}

	// "You can perform a second restore operation to undo the first."
	want = map[string]string{"changed": "three", "deleted": "(none)", "gone-before": "again", "same": "same",
		"new": "new", "rewritten": "second", "meta": "m"}
	if why := f.restore(last); why != "" {
		t.Fatalf("undoing it failed: %s", why)
	}
	check("undone")
}

// The end is exclusive and the start is not.
func TestARestoreTouchesOnlyItsRanges(t *testing.T) {
	f := newRestoreFixture(t)
	at := f.now.Add(time.Second)
	for _, name := range []string{"a", "b", "c", "d"} {
		f.put(t, name, name)
	}
	if why := f.restore(at, RestoreRange{"docs/b", "docs/c"}, RestoreRange{"docs/d", ""}); why != "" {
		t.Fatal(why)
	}
	if got := f.text("a") + f.text("b") + f.text("c") + f.text("d"); got != "a(none)c(none)" {
		t.Errorf("a, b, c, d = %s; want b and d gone", got)
	}
}

// "The restore operation is atomic."
func TestARestoreThatCannotDoOneBlobDoesNone(t *testing.T) {
	for name, block := range map[string]func(*testing.T, *restoreFixture){
		"active lease": func(t *testing.T, f *restoreFixture) {
			f.call(t, "PUT", "/docs/z", "comp=lease", "", map[string]string{"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1"})
		},
		"archive tier": func(t *testing.T, f *restoreFixture) {
			f.call(t, "PUT", "/docs/z", "comp=tier", "", map[string]string{"x-ms-access-tier": "Archive"})
		},
		"docs2 was deleted": func(t *testing.T, f *restoreFixture) {
			f.call(t, "DELETE", "/docs2", "restype=container", "", nil)
		},
		"was in the archive tier": nil,
	} {
		f := newRestoreFixture(t)
		f.call(t, "PUT", "/docs2", "restype=container", "", nil)
		f.call(t, "PUT", "/docs2/x", "", "x", map[string]string{"x-ms-blob-type": "BlockBlob"})
		at := f.put(t, "a", "one")
		if block == nil {
			f.put(t, "z", "z")
			at = f.call(t, "PUT", "/docs/z", "comp=tier", "", map[string]string{"x-ms-access-tier": "Archive"})
			f.call(t, "PUT", "/docs/z", "comp=tier", "", map[string]string{"x-ms-access-tier": "Hot"})
		}
		f.put(t, "a", "two")
		if block != nil {
			f.put(t, "z", "z")
			block(t, f)
		}
		if why := f.restore(at); !strings.Contains(why, name) {
			t.Errorf("%s: failed with %q", name, why)
		}
		if got := f.text("a"); got != "two" {
			t.Errorf("%s: the failed restore left a = %q", name, got)
		}
		if why := f.restore(at, RestoreRange{"docs/a", "docs/b"}); why != "" {
			t.Errorf("%s: a range without it failed: %s", name, why)
		}
	}
}

// "If a blob moves between the hot and cool tiers ... the restore operation
// restores the blob to its previous tier."
func TestARestorePutsTheTierBack(t *testing.T) {
	f := newRestoreFixture(t)
	tier := func(name, tier string) time.Time {
		return f.call(t, "PUT", "/docs/"+name, "comp=tier", "", map[string]string{"x-ms-access-tier": tier})
	}
	f.put(t, "moved", "x")
	f.put(t, "rewritten", "x")
	tier("rewritten", "Hot")
	at := tier("moved", "Hot")
	tier("moved", "Cool")
	tier("moved", "Cold")
	tier("rewritten", "Cool")
	f.put(t, "rewritten", "y")
	if why := f.restore(at); why != "" {
		t.Fatal(why)
	}
	for _, name := range []string{"moved", "rewritten"} {
		if b := f.a.Container("docs").Blob(name); b.AccessTier != "Hot" || string(b.Content) != "x" {
			t.Errorf("%s is %q in %q, want x in Hot", name, b.Content, b.AccessTier)
		}
	}
}

// "You can't restore append blobs, page blobs", and neither stops a restore.
func TestARestoreLeavesOtherBlobTypesAndSnapshots(t *testing.T) {
	f := newRestoreFixture(t)
	at := f.put(t, "a", "one")
	f.call(t, "PUT", "/docs/log", "", "", map[string]string{"x-ms-blob-type": "AppendBlob"})
	f.call(t, "PUT", "/docs/a", "comp=snapshot", "", nil)
	f.put(t, "a", "two")
	if why := f.restore(at); why != "" {
		t.Fatal(why)
	}
	if f.a.Container("docs").Blob("log") == nil {
		t.Error("the append blob is gone")
	}
	if n := len(f.a.Container("docs").Snapshots("a")); n != 1 || f.text("a") != "one" {
		t.Errorf("%d snapshots and a = %q, want 1 and one", n, f.text("a"))
	}
}

// A consumer of the change feed hears of a restore, which is a change.
func TestARestoreIsInTheChangeFeed(t *testing.T) {
	f := newRestoreFixture(t)
	at := f.put(t, "a", "one")
	f.put(t, "b", "b")
	f.put(t, "a", "two")
	feed := f.a.Container(ChangeFeedContainer)
	files := feed.Blobs("")
	for _, b := range files {
		b.Created = f.now // after the restore point
	}
	f.restore(at)
	if n := len(feed.Blobs("")); n != len(files) {
		t.Errorf("the restore left %d of the feed's own %d files", n, len(files))
	}
	var log string
	for _, b := range feed.Blobs("log/") {
		log += string(b.Content)
	}
	if n := strings.Count(log, "RestoreBlobRanges"); n != 2 {
		t.Errorf("%d records of the restore, want 2", n)
	}
}

// What a restore reads must survive a restart.
func TestARestoreWorksAfterARestart(t *testing.T) {
	dir := t.TempDir()
	f := newRestoreFixture(t)
	if err := f.h.store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	f.put(t, "deleted-before", "old")
	f.call(t, "DELETE", "/docs/deleted-before", "", "", nil)
	f.call(t, "PUT", "/docs/tier", "", "x", block)
	at := f.put(t, "a", "one")
	f.put(t, "a", "two")
	f.put(t, "deleted-before", "new")
	f.call(t, "PUT", "/docs/tier", "comp=tier", "", map[string]string{"x-ms-access-tier": "Cool"})
	f.h.SetRestoreStatus("stnimbus", &RestoreStatus{Status: "Complete", RestoreID: "id", Parameters: []byte("{}")})

	again := NewStore()
	if err := again.Persist(dir); err != nil {
		t.Fatal(err)
	}
	old := f.h
	f.h = NewHandler(again)
	f.h.AccountSettings, f.h.now = old.AccountSettings, old.now
	f.a = again.Account("stnimbus")
	if st := f.h.LastRestore("stnimbus"); st == nil || st.RestoreID != "id" {
		t.Errorf("the last restore = %+v", st)
	}
	if why := f.restore(at); why != "" {
		t.Fatal(why)
	}
	if f.text("a") != "one" || f.text("deleted-before") != "(none)" || f.a.Container("docs").Blob("tier").AccessTier != "" {
		t.Errorf("a = %q, deleted-before = %q, tier = %q", f.text("a"), f.text("deleted-before"), f.a.Container("docs").Blob("tier").AccessTier)
	}
}

// Two writes can share a clock tick, and then the second version begins a tick
// late. The first lasts until it does, or a restore to that moment would find
// nothing and delete the blob.
func TestThereIsNoGapBetweenTwoVersions(t *testing.T) {
	f := newRestoreFixture(t)
	at := f.put(t, "a", "one")
	f.now = at.Add(-time.Minute) // call moves it back to the same instant
	f.put(t, "a", "two")
	if why := f.restore(at); why != "" || f.text("a") != "one" {
		t.Errorf("a = %q (%s), want one", f.text("a"), why)
	}
}

// A container deleted before the restore point was not there either.
func TestAContainerDeletedBeforeTheRestorePointDoesNotStopIt(t *testing.T) {
	f := newRestoreFixture(t)
	f.call(t, "PUT", "/docs2", "restype=container", "", nil)
	f.call(t, "PUT", "/docs2/x", "", "x", block)
	f.call(t, "DELETE", "/docs2", "restype=container", "", nil)
	at := f.put(t, "a", "one")
	f.put(t, "a", "two")
	if why := f.restore(at); why != "" || f.text("a") != "one" {
		t.Errorf("a = %q (%s), want one", f.text("a"), why)
	}
}
