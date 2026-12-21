package storage

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Microsoft's Snapshot Blob page (read 2026-12-19) gives a PAGE blob in a
// Premium account three rules of its own: at most 100 snapshots (409, Snapshot
// Count Exceeded), one every ten minutes (409, Snapshot Operation Rate
// Exceeded), and no Get Blob on a snapshot (400, Invalid Operation). Measured
// that day with azure-storage-blob 12.31.1, 101 snapshots in a row succeeded.

// premiumHandler is a premium account on a clock the test moves. The cap takes
// sixteen hours to reach at one snapshot every ten minutes, so nothing but a
// set clock can show it.
func premiumHandler(t *testing.T) (*Handler, *Account, *time.Time) {
	t.Helper()
	h, a := blobTestHandler(t)
	h.AccountSettings = func(string) AccountSettings { return AccountSettings{Premium: true} }
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	if rec := blobCall(t, h, a, "PUT", "/disks/d", "", map[string]string{
		"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "512"}); rec.Code != 201 {
		t.Fatalf("create page blob = %d %s", rec.Code, rec.Body)
	}
	return h, a, &now
}

func snapCode(t *testing.T, h *Handler, a *Account, path string) (int, string) {
	t.Helper()
	rec := blobCall(t, h, a, "PUT", path+"?comp=snapshot", "", nil)
	return rec.Code, rec.Header().Get("x-ms-error-code")
}

func TestAPremiumPageBlobTakesOneSnapshotEveryTenMinutes(t *testing.T) {
	h, a, now := premiumHandler(t)
	if code, _ := snapCode(t, h, a, "/disks/d"); code != 201 {
		t.Fatalf("the first snapshot = %d", code)
	}
	*now = now.Add(10*time.Minute - time.Second)
	if code, e := snapCode(t, h, a, "/disks/d"); code != 409 || e != "SnapshotOperationRateExceeded" {
		t.Errorf("9m59s later = %d %s, want 409 SnapshotOperationRateExceeded", code, e)
	}
	*now = now.Add(time.Second)
	if code, e := snapCode(t, h, a, "/disks/d"); code != 201 {
		t.Errorf("ten minutes later = %d %s, want 201", code, e)
	}
	// From the NEWEST snapshot, not from the first.
	*now = now.Add(5 * time.Minute)
	if code, _ := snapCode(t, h, a, "/disks/d"); code != 409 {
		t.Errorf("five minutes after the second = %d, want 409", code)
	}
	if n := len(a.Container("disks").Snapshots("d")); n != 2 {
		t.Errorf("%d snapshots, want 2: a refused one must not be kept", n)
	}
}

func TestAPremiumPageBlobHoldsAHundredSnapshots(t *testing.T) {
	h, a, now := premiumHandler(t)
	for i := 1; i <= 100; i++ {
		if code, e := snapCode(t, h, a, "/disks/d"); code != 201 {
			t.Fatalf("snapshot %d = %d %s", i, code, e)
		}
		*now = now.Add(10 * time.Minute)
	}
	if code, e := snapCode(t, h, a, "/disks/d"); code != 409 || e != "SnapshotCountExceeded" {
		t.Errorf("snapshot 101 = %d %s, want 409 SnapshotCountExceeded", code, e)
	}
	// Room is made by deleting one.
	first := a.Container("disks").Snapshots("d")[0]
	blobCall(t, h, a, "DELETE", snapURL("/disks/d", first.Snapshot), "", nil)
	if code, e := snapCode(t, h, a, "/disks/d"); code != 201 {
		t.Errorf("after deleting one = %d %s, want 201", code, e)
	}
}

func TestAPremiumPageBlobSnapshotIsNotReadWithGetBlob(t *testing.T) {
	h, a, _ := premiumHandler(t)
	ts := takeSnapshot(t, h, a, "/disks/d", nil)
	url := snapURL("/disks/d", ts)
	if rec := blobCall(t, h, a, "GET", url, "", nil); rec.Code != 400 || errorCode(rec.Body.String()) != "InvalidOperation" {
		t.Errorf("Get Blob on the snapshot = %d %s, want 400 InvalidOperation", rec.Code, rec.Body)
	}
	// "However, you can call Get Blob Properties and Get Blob Metadata against a
	// snapshot", and copying it to another blob is how its bytes are read.
	if rec := blobCall(t, h, a, "HEAD", url, "", nil); rec.Code != 200 {
		t.Errorf("Get Blob Properties = %d, want 200", rec.Code)
	}
	if rec := blobCall(t, h, a, "GET", url+"&comp=metadata", "", nil); rec.Code != 200 {
		t.Errorf("Get Blob Metadata = %d, want 200", rec.Code)
	}
	if rec := blobCall(t, h, a, "PUT", "/disks/copy", "", map[string]string{"Authorization": "Bearer x", "x-ms-copy-source": "https://stnimbus.blob.storage.nimbus.localhost:4701" + url}); rec.Code != 202 {
		t.Errorf("copying the snapshot = %d %s", rec.Code, rec.Body)
	}
	if rec := blobCall(t, h, a, "GET", "/disks/d", "", nil); rec.Code != 200 {
		t.Errorf("Get Blob on the base = %d, want 200", rec.Code)
	}
}

// The rules are about page blobs in premium accounts and nothing else.
func TestThePremiumRulesReachNothingElse(t *testing.T) {
	h, a, _ := premiumHandler(t)
	// A block blob is in a premium BlockBlobStorage account, as a premium
	// StorageV2 account holds page blobs only (premiumtypes.go).
	page := h.AccountSettings
	h.AccountSettings = func(string) AccountSettings { return AccountSettings{Premium: true, Kind: "BlockBlobStorage"} }
	putText(t, h, a, "/disks/block", "x", nil)
	var last string
	for i := 0; i < 101; i++ {
		last = takeSnapshot(t, h, a, "/disks/block", nil)
	}
	if rec := blobCall(t, h, a, http.MethodGet, snapURL("/disks/block", last), "", nil); rec.Code != 200 {
		t.Errorf("a block blob's snapshot in a premium account = %d, want 200", rec.Code)
	}
	h.AccountSettings = page
	for name, s := range map[string]func(string) AccountSettings{
		"standard": func(string) AccountSettings { return AccountSettings{} }, "unset": nil,
	} {
		h.AccountSettings = s
		takeSnapshot(t, h, a, "/disks/d", nil)
		ts := takeSnapshot(t, h, a, "/disks/d", nil)
		if rec := blobCall(t, h, a, http.MethodGet, snapURL("/disks/d", ts), "", nil); rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "\x00") {
			t.Errorf("%s account: a page blob's snapshot = %d", name, rec.Code)
		}
	}
}
