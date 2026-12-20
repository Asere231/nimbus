package storage

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// keeper is a handler whose account keeps what is deleted, with a clock a test
// moves. What ARM holds is kept in set.
type keeper struct {
	t   *testing.T
	h   *Handler
	a   *Account
	set AccountSettings
	now time.Time
}

func newKeeper(t *testing.T, days int) *keeper {
	h, a := blobTestHandler(t)
	k := &keeper{t: t, h: h, a: a, set: AccountSettings{BlobRetention: days}, now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	h.now = func() time.Time { return k.now }
	h.AccountSettings = func(string) AccountSettings { return k.set }
	h.SetBlobRetention = func(_ string, days int, permanent bool) string {
		k.set.BlobRetention, k.set.PermanentDelete = days, permanent
		return ""
	}
	return k
}

func (k *keeper) do(method, path string, hdr map[string]string) *httptest.ResponseRecorder {
	k.t.Helper()
	return blobCall(k.t, k.h, k.a, method, path, "", hdr)
}

func (k *keeper) want(code int, method, path string, hdr map[string]string) *httptest.ResponseRecorder {
	k.t.Helper()
	rec := k.do(method, path, hdr)
	if rec.Code != code {
		k.t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, code)
	}
	return rec
}

func (k *keeper) put(name, body string) {
	k.t.Helper()
	putText(k.t, k.h, k.a, "/disks/"+name, body, nil)
}

func (k *keeper) reads(path, want string) {
	k.t.Helper()
	if rec := k.do("GET", path, nil); rec.Code != 200 || rec.Body.String() != want {
		k.t.Errorf("GET %s = %d %q, want %q", path, rec.Code, rec.Body, want)
	}
}

// list is "name", with +s for a snapshot and +d for a deleted entry.
func (k *keeper) list(include string) string {
	k.t.Helper()
	body := k.want(200, "GET", "/disks?restype=container&comp=list&include="+include, nil).Body.String()
	var out []string
	for _, e := range strings.Split(body, "<Blob>")[1:] {
		n := nameRE.FindStringSubmatch(e)[1]
		if strings.Contains(e, "<Snapshot>") {
			n += "+s"
		}
		if strings.Contains(e, "<Deleted>true</Deleted>") {
			n += "+d"
		}
		out = append(out, n)
	}
	return strings.Join(out, " ")
}

func (k *keeper) lists(include, want string) {
	k.t.Helper()
	if got := k.list(include); got != want {
		k.t.Errorf("include=%s lists %q, want %q", include, got, want)
	}
}

func TestADeletedBlobComesBack(t *testing.T) {
	k := newKeeper(t, 7)
	putText(t, k.h, k.a, "/disks/a", "one", map[string]string{"x-ms-meta-k": "v", "x-ms-tags": "t=1"})
	takeSnapshot(t, k.h, k.a, "/disks/a", nil)
	rec := k.want(202, "DELETE", "/disks/a", map[string]string{"x-ms-delete-snapshots": "include"})
	if got := rec.Header().Get("x-ms-delete-type-permanent"); got != "false" {
		t.Errorf("x-ms-delete-type-permanent %q", got)
	}
	k.want(404, "GET", "/disks/a", nil)
	k.want(404, "DELETE", "/disks/a", nil)
	k.want(404, "PUT", "/disks/a?comp=metadata", nil)
	k.lists("", "")
	k.lists("snapshots", "")
	k.lists("deleted", "a+d")
	k.lists("deleted,snapshots", "a+s+d a+d")
	k.want(200, "PUT", "/disks/a?comp=undelete", nil)
	k.reads("/disks/a", "one")
	if b := k.a.Container("disks").Blob("a"); b.Metadata["k"] != "v" || b.Tags["t"] != "1" {
		t.Errorf("came back as %+v", b)
	}
	k.lists("deleted,snapshots", "a+s a")
	// On a blob that is there it does nothing, and on no blob it finds none.
	k.want(200, "PUT", "/disks/a?comp=undelete", nil)
	k.want(404, "PUT", "/disks/none?comp=undelete", nil)
}

func TestADeletedBlobSaysHowLongItIsKept(t *testing.T) {
	k := newKeeper(t, 7)
	k.put("a", "x")
	k.want(202, "DELETE", "/disks/a", nil)
	days := func() string {
		_, rest, _ := strings.Cut(k.do("GET", "/disks?restype=container&comp=list&include=deleted", nil).Body.String(), "<RemainingRetentionDays>")
		n, _, _ := strings.Cut(rest, "<")
		return n
	}
	if d := days(); d != "7" {
		t.Errorf("%s days left at once, want 7", d)
	}
	body := k.do("GET", "/disks?restype=container&comp=list&include=deleted", nil).Body.String()
	if !strings.Contains(body, "<DeletedTime>Sat, 19 Dec 2026 10:00:00 GMT</DeletedTime>") || strings.Contains(body, "<Lease") {
		t.Errorf("the entry: %s", body)
	}
	// Neither another number of days nor turning it off reaches this one.
	k.set.BlobRetention = 0
	k.now = k.now.Add(6*24*time.Hour + time.Hour)
	if d := days(); d != "1" {
		t.Errorf("%s days left on the last day, want 1", d)
	}
	k.now = k.now.Add(23 * time.Hour)
	k.lists("deleted", "")
	k.want(404, "PUT", "/disks/a?comp=undelete", nil)
	if n := len(k.a.Container("disks").gone); n != 0 {
		t.Errorf("%d blobs still held after their time", n)
	}
}

func TestTheSweepLetsGoWithoutARequest(t *testing.T) {
	k := newKeeper(t, 1)
	k.put("a", "x")
	ts := takeSnapshot(t, k.h, k.a, "/disks/a", nil)
	k.want(202, "DELETE", snapURL("/disks/a", ts), nil)
	k.want(202, "DELETE", "/disks/a", nil)
	c := k.a.Container("disks")
	k.h.store.Sweep(k.now.Add(23 * time.Hour))
	if len(c.gone) != 1 || len(c.snaps["a"]) != 1 {
		t.Fatalf("swept early: %d %d", len(c.gone), len(c.snaps["a"]))
	}
	k.h.store.Sweep(k.now.Add(24 * time.Hour))
	if len(c.gone) != 0 || len(c.snaps) != 0 {
		t.Errorf("still held: %d %d", len(c.gone), len(c.snaps))
	}
}

func TestAnOverwriteKeepsWhatItReplaced(t *testing.T) {
	k := newKeeper(t, 7)
	k.put("a", "one")
	k.put("a", "two")
	k.lists("snapshots", "a")
	k.lists("snapshots,deleted", "a+s+d a")
	// Nothing is kept of metadata, properties, tags or tier.
	for _, comp := range []string{"metadata", "properties"} {
		k.want(200, "PUT", "/disks/a?comp="+comp, map[string]string{"x-ms-meta-z": "1"})
	}
	k.want(200, "PUT", "/disks/a?comp=tier", map[string]string{"x-ms-access-tier": "Cool"})
	k.lists("snapshots,deleted", "a+s+d a")
	// A snapshot that is only there because it was replaced does not stop a
	// plain delete.
	k.want(202, "DELETE", "/disks/a", nil)
	k.want(200, "PUT", "/disks/a?comp=undelete", nil)
	k.lists("snapshots,deleted", "a+s a")
	k.reads("/disks/a", "two")
	k.reads(snapURL("/disks/a", k.a.Container("disks").Snapshots("a")[0].Snapshot), "one")
}

func TestABlockListAndACopyKeepWhatTheyReplaced(t *testing.T) {
	k := newKeeper(t, 7)
	k.put("a", "one")
	k.put("src", "from src")
	blobCall(t, k.h, k.a, "PUT", "/disks/a?comp=block&blockid=MDE=", "two", nil)
	k.lists("snapshots,deleted", "a src")
	if rec := blobCall(t, k.h, k.a, "PUT", "/disks/a?comp=blocklist", `<BlockList><Latest>MDE=</Latest></BlockList>`, nil); rec.Code != 201 {
		t.Fatal(rec.Body)
	}
	k.lists("snapshots,deleted", "a+s+d a src")
	b := cloneBlob(k.a.Container("disks").Blob("src"))
	b.Name = "a"
	k.a.Container("disks").PutBlob(b)
	k.want(200, "PUT", "/disks/a?comp=undelete", nil)
	snaps := k.a.Container("disks").Snapshots("a")
	if len(snaps) != 2 || string(snaps[0].Content) != "one" || string(snaps[1].Content) != "two" {
		t.Errorf("%d snapshots", len(snaps))
	}
}

func TestWritingOverADeletedBlob(t *testing.T) {
	k := newKeeper(t, 7)
	k.put("a", "one")
	k.want(202, "DELETE", "/disks/a", nil)
	k.put("a", "two")
	k.lists("snapshots,deleted", "a+s+d a")
	k.reads("/disks/a", "two")
	// Put Block alone does it too, and leaves no blob yet.
	k.want(202, "DELETE", "/disks/a", nil)
	blobCall(t, k.h, k.a, "PUT", "/disks/a?comp=block&blockid=MDE=", "three", nil)
	k.lists("snapshots,deleted", "a+s+d a+s+d")
	k.want(404, "GET", "/disks/a", nil)
	// A blob of another type takes everything deleted with it.
	k.put("b", "one")
	k.put("b", "two")
	k.want(202, "DELETE", "/disks/b", nil)
	k.want(201, "PUT", "/disks/b", map[string]string{"x-ms-blob-type": "AppendBlob"})
	k.lists("snapshots,deleted", "a+s+d a+s+d b")
}

func TestASoftDeletedSnapshot(t *testing.T) {
	k := newKeeper(t, 7)
	k.put("a", "one")
	ts := takeSnapshot(t, k.h, k.a, "/disks/a", nil)
	other := takeSnapshot(t, k.h, k.a, "/disks/a", nil)
	k.want(202, "DELETE", snapURL("/disks/a", other), nil)
	perm := snapURL("/disks/a", ts) + "&deletetype=permanent"
	k.set.PermanentDelete = true
	k.want(409, "DELETE", perm, nil) // not deleted yet
	if got := k.want(202, "DELETE", snapURL("/disks/a", ts), nil).Header().Get("x-ms-delete-type-permanent"); got != "false" {
		t.Errorf("permanent %q", got)
	}
	k.want(404, "GET", snapURL("/disks/a", ts), nil)
	k.want(404, "DELETE", snapURL("/disks/a", ts), nil)
	k.set.PermanentDelete = false
	k.want(409, "DELETE", perm, nil)
	k.lists("snapshots,deleted", "a+s+d a+s+d a")
	k.set.PermanentDelete = true
	k.want(409, "DELETE", "/disks/a?deletetype=permanent", nil)
	k.want(400, "DELETE", snapURL("/disks/a", ts)+"&deletetype=soft", nil)
	if got := k.want(202, "DELETE", perm, nil).Header().Get("x-ms-delete-type-permanent"); got != "true" {
		t.Errorf("permanent %q", got)
	}
	k.lists("snapshots,deleted", "a+s+d a")
}

func TestWithSoftDeleteOffADeleteIsForGood(t *testing.T) {
	k := newKeeper(t, 0)
	k.put("a", "one")
	k.put("a", "two")
	if got := k.want(202, "DELETE", "/disks/a", nil).Header().Get("x-ms-delete-type-permanent"); got != "true" {
		t.Errorf("permanent %q", got)
	}
	k.lists("snapshots,deleted", "")
}

func TestPremiumCountsOnlyLiveSnapshots(t *testing.T) {
	k := newKeeper(t, 7)
	k.set.Premium = true
	k.want(201, "PUT", "/disks/p", map[string]string{"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "512"})
	for i := 0; i < premiumSnapshotCap+1; i++ {
		k.now = k.now.Add(premiumSnapshotInterval)
		ts := k.want(201, "PUT", "/disks/p?comp=snapshot", nil).Header().Get("x-ms-snapshot")
		k.want(202, "DELETE", snapURL("/disks/p", ts), nil)
	}
}

func TestASoftDeletedBlobSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	k := newKeeper(t, 7)
	if err := k.h.store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	k.put("a", "one")
	k.put("a", "two")
	k.want(202, "DELETE", "/disks/a", nil)
	k.put("z", "live")
	again := NewStore()
	if err := again.Persist(dir); err != nil {
		t.Fatal(err)
	}
	k.h.store, k.a = again, again.Account("stnimbus")
	k.lists("snapshots,deleted", "a+s+d a+d z")
	k.want(404, "GET", "/disks/a", nil)
	k.want(200, "PUT", "/disks/a?comp=undelete", nil)
	k.reads("/disks/a", "two")
	k.reads(snapURL("/disks/a", k.a.Container("disks").Snapshots("a")[0].Snapshot), "one")
}

func TestServicePropertiesAreMerged(t *testing.T) {
	k := newKeeper(t, 0)
	call := func(svc Service, method, doc string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		k.h.serviceProperties(rec, httptest.NewRequest(method, "/?restype=service&comp=properties", strings.NewReader(doc)), k.a, svc, "properties")
		return rec
	}
	doc := func(inner string) string { return "<StorageServiceProperties>" + inner + "</StorageServiceProperties>" }
	keepFor := func(days int) string {
		return "<DeleteRetentionPolicy><Enabled> true </Enabled><Days>" + strconv.Itoa(days) + "</Days></DeleteRetentionPolicy>"
	}
	if rec := call(ServiceBlob, "PUT", doc("<Logging><Version>1.0</Version><Read>true</Read></Logging>")); rec.Code != 202 {
		t.Fatal(rec.Body)
	}
	if rec := call(ServiceBlob, "PUT", doc(keepFor(9))); rec.Code != 202 {
		t.Fatal(rec.Body)
	}
	if k.set.BlobRetention != 9 {
		t.Errorf("ARM was told %d days", k.set.BlobRetention)
	}
	got := call(ServiceBlob, "GET", "").Body.String()
	for _, want := range []string{"<Read>true</Read>", "<DeleteRetentionPolicy><Enabled>true</Enabled><Days>9</Days>"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s is not in %s", want, got)
		}
	}
	// What ARM says since is what a GET answers.
	k.set.BlobRetention = 0
	if got := call(ServiceBlob, "GET", "").Body.String(); !strings.Contains(got, "<DeleteRetentionPolicy><Enabled>false</Enabled></DeleteRetentionPolicy>") {
		t.Errorf("after ARM turned it off: %s", got)
	}
	for _, bad := range []string{doc(keepFor(0)), doc(keepFor(366)), "<StorageServiceProperties><Del"} {
		if rec := call(ServiceBlob, "PUT", bad); rec.Code != 400 {
			t.Errorf("%s = %d", bad, rec.Code)
		}
	}
	if got := call(ServiceQueue, "GET", "").Body.String(); strings.Contains(got, "DeleteRetentionPolicy") {
		t.Errorf("the queue service: %s", got)
	}
}

func TestSoftDeleteBlocksTheDFSEndpointOfAFlatAccount(t *testing.T) {
	k := newKeeper(t, 7)
	call := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		k.h.Serve(rec, httptest.NewRequest(http.MethodGet, "/disks?resource=filesystem", nil), Target{Account: k.a.Name, Service: ServiceDFS})
		return rec
	}
	if rec := call(); rec.Code != 409 || rec.Header().Get("x-ms-error-code") != "EndpointUnsupportedAccountFeatures" {
		t.Errorf("%d %s", rec.Code, rec.Header().Get("x-ms-error-code"))
	}
	k.set.BlobRetention = 0
	if rec := call(); rec.Code == 409 {
		t.Errorf("with it off: %d", rec.Code)
	}
	k.set.BlobRetention, k.set.HNS = 7, true
	if rec := call(); rec.Code == 409 {
		t.Errorf("with a hierarchical namespace: %d", rec.Code)
	}
}

func TestWhatASASNeedsToUndeleteAndToDeleteForGood(t *testing.T) {
	for _, c := range []struct {
		method, path, perms string
		level               byte
	}{
		{"PUT", "/c/b?comp=undelete", "w", 'c'}, {"DELETE", "/c/b?snapshot=T&deletetype=permanent", "y", 'o'}, {"DELETE", "/c/b?snapshot=T", "d", 'o'},
	} {
		op, ok := blobSASOperation(httptest.NewRequest(c.method, c.path, nil), "c", "b")
		if !ok || op.perms != c.perms || op.level != c.level {
			t.Errorf("%s %s: %+v %v", c.method, c.path, op, ok)
		}
	}
}

func TestTheCreationTimeIsKeptAcrossAnOverwrite(t *testing.T) {
	k := newKeeper(t, 0)
	k.put("a", "one")
	b := k.a.Container("disks").Blob("a")
	b.Created = b.Created.Add(-time.Hour)
	want := httpTime(b.Created)
	k.put("a", "two")
	if got := k.do("HEAD", "/disks/a", nil).Header().Get("x-ms-creation-time"); got != want {
		t.Errorf("creation time %q, want %q", got, want)
	}
	if !strings.Contains(k.do("GET", "/disks?restype=container&comp=list", nil).Body.String(), "<Creation-Time>"+want) {
		t.Error("not in the listing")
	}
}
