package storage

import (
	"encoding/xml"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Set Blob Tier stores a tier and every read reports it.
//
// Measured on 2026-12-15 with azure-storage-blob 12.31.1:
// set_standard_blob_tier("Cool") answered 400 INVALID_URI "Unsupported
// blob operation", get_blob_properties().blob_tier was None -- and
// list_blobs reported blob_tier "Hot" for every blob, because the listing
// hard-coded it. So two reads of one blob disagreed, and the one that
// answered asserted a tier nobody had set.
//
// Microsoft's Set Blob Tier page, read 2026-12-15: PUT
// .../blob?comp=tier, "A successful operation returns status code 200
// (OK) if the new tier takes effect immediately", the header is
// x-ms-access-tier and for a block blob in a blob storage or general
// purpose v2 account "Valid values are Hot, Cool, Cold, Smart and
// Archive."
//
// What a tier DOES here is bookkeeping and nothing else: it is stored and
// reported, and there is no rehydration, no latency and no cost, so the
// 202 real Azure answers for a transition out of Archive never arises.
// Stated rather than hidden.
func TestSetBlobTierStoresAndReportsIt(t *testing.T) {
	h, b := newCondHandler(t)
	etag, modified := b.ETag, b.Modified

	// Before anything is set, no tier is claimed -- an absent header
	// rather than an invented "Hot", so a client can tell "nobody set
	// one" from "somebody chose Hot".
	rec := condCall(t, h, http.MethodHead, "/docs/"+condBlob, "", "", nil)
	if got := rec.Header().Get("x-ms-access-tier"); got != "" {
		t.Errorf("an untiered blob reported x-ms-access-tier = %q", got)
	}

	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tier", "",
		map[string]string{"x-ms-access-tier": "Cool"})
	if rec.Code != 200 {
		t.Fatalf("Set Blob Tier = %d, want 200: %s", rec.Code, rec.Body)
	}

	rec = condCall(t, h, http.MethodHead, "/docs/"+condBlob, "", "", nil)
	if got := rec.Header().Get("x-ms-access-tier"); got != "Cool" {
		t.Errorf("Get Blob Properties reports x-ms-access-tier = %q, want Cool", got)
	}

	// The listing must agree with the properties. It reported a
	// hard-coded Hot for every blob until 2026-12-15.
	rec = condCall(t, h, http.MethodGet, "/docs", "restype=container&comp=list", "", nil)
	if rec.Code != 200 {
		t.Fatalf("List Blobs = %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Blobs struct {
			Blob []struct {
				Name       string `xml:"Name"`
				Properties struct {
					AccessTier string `xml:"AccessTier"`
				} `xml:"Properties"`
			} `xml:"Blob"`
		} `xml:"Blobs"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, e := range list.Blobs.Blob {
		if e.Name != condBlob {
			continue
		}
		seen = true
		if e.Properties.AccessTier != "Cool" {
			t.Errorf("List Blobs reports AccessTier %q, want Cool", e.Properties.AccessTier)
		}
	}
	if !seen {
		t.Fatalf("the blob is not in the listing: %s", rec.Body)
	}

	// A tier is not a change to the content: real Azure's Set Blob Tier
	// response carries neither an ETag nor a Last-Modified, and a client
	// comparing either would otherwise see the blob change.
	after := blobNow(h, condBlob)
	if after.ETag != etag || !after.Modified.Equal(modified) {
		t.Errorf("Set Blob Tier changed the blob's identity: etag %q->%q modified %v->%v",
			etag, after.ETag, modified, after.Modified)
	}
}

// A tier the page does not list is refused by name, and a missing header
// is refused too -- Microsoft marks x-ms-access-tier "Required".
func TestAnUnknownBlobTierIsRefused(t *testing.T) {
	for _, tc := range []struct{ name, tier, says string }{
		{"a tier that is not a tier", "Lukewarm", "Lukewarm"},
		{"a premium page tier on a block blob", "P10", "P10"},
		{"no header at all", "", "x-ms-access-tier"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newCondHandler(t)
			headers := map[string]string{}
			if tc.tier != "" {
				headers["x-ms-access-tier"] = tc.tier
			}
			rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tier", "", headers)
			if rec.Code != 400 {
				t.Fatalf("got %d, want 400: %s", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), tc.says) {
				t.Errorf("the refusal does not say %q: %s", tc.says, rec.Body)
			}
			if got := blobNow(h, condBlob).AccessTier; got != "" {
				t.Errorf("a refused tier was stored anyway: %q", got)
			}
		})
	}
}

// A SNAPSHOT can be tiered, which is the one place Nimbus's "a snapshot is
// read-only" refusal diverged from Microsoft: the Snapshot Blob page says
// "You can set a blob tier on a snapshot, beginning with REST version
// 2019-12-12." Everything else about a snapshot stays read-only.
func TestASnapshotCanBeTieredButNotOtherwiseWritten(t *testing.T) {
	h, _ := newCondHandler(t)
	rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=snapshot", "", nil)
	snap := rec.Header().Get("x-ms-snapshot")
	if snap == "" {
		t.Fatalf("no snapshot: %d %s", rec.Code, rec.Body)
	}

	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tier&snapshot="+snap, "",
		map[string]string{"x-ms-access-tier": "Archive"})
	if rec.Code != 200 {
		t.Fatalf("Set Blob Tier on a snapshot = %d, want 200: %s", rec.Code, rec.Body)
	}
	rec = condCall(t, h, http.MethodHead, "/docs/"+condBlob, "snapshot="+snap, "", nil)
	if got := rec.Header().Get("x-ms-access-tier"); got != "Archive" {
		t.Errorf("the snapshot reports tier %q, want Archive", got)
	}
	// The BASE keeps its own tier: a snapshot is a separate addressable
	// thing, so tiering one must not tier the other.
	rec = condCall(t, h, http.MethodHead, "/docs/"+condBlob, "", "", nil)
	if got := rec.Header().Get("x-ms-access-tier"); got != "" {
		t.Errorf("tiering the snapshot tiered the base too: %q", got)
	}

	// Everything else is still refused.
	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=metadata&snapshot="+snap, "",
		map[string]string{"x-ms-meta-k": "v"})
	if rec.Code != 400 {
		t.Errorf("Set Blob Metadata on a snapshot = %d, want a refusal: %s", rec.Code, rec.Body)
	}
}

// A LEASED blob can be tiered with no lease id, which is the one place
// Set Blob Tier parts company with every other blob write here.
//
// Microsoft's Set Blob Tier page (read 2026-12-15) lists NO x-ms-lease-id
// in its request headers at all, where Set Blob Tags lists it as "Required
// if the blob has an active lease" and says the operation "fails with
// status code 403 (Forbidden)" without it. So the generic leased-write
// check in blobOp -- which exists precisely so that a lease is a lock --
// has to exempt comp=tier, or Nimbus refuses something real Azure allows.
//
// Written because a teeth-check found nothing asserting it: with the
// exemption removed, every other test in this file still passed, because
// none of them leases the blob first.
func TestTieringALeasedBlobNeedsNoLeaseID(t *testing.T) {
	h, _ := newCondHandler(t)
	rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=lease", "", map[string]string{
		"x-ms-lease-action":   "acquire",
		"x-ms-lease-duration": "60",
	})
	if rec.Code != 201 {
		t.Fatalf("acquire = %d %s", rec.Code, rec.Body)
	}

	// The control: an ordinary write IS refused, so the exemption below
	// is about this operation rather than about a lease that was never
	// taken.
	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=metadata", "",
		map[string]string{"x-ms-meta-k": "v"})
	if rec.Code != 412 && rec.Code != 403 {
		t.Fatalf("Set Blob Metadata on a leased blob = %d, want a refusal: %s", rec.Code, rec.Body)
	}

	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tier", "",
		map[string]string{"x-ms-access-tier": "Cool"})
	if rec.Code != 200 {
		t.Fatalf("Set Blob Tier on a leased blob with no lease id = %d, want 200: %s", rec.Code, rec.Body)
	}
	if got := blobNow(h, condBlob).AccessTier; got != "Cool" {
		t.Errorf("the tier did not land: %q", got)
	}
	// And the lease is still there: a tier change is not a write to the
	// blob, so it must neither need the lease nor release it.
	if !blobNow(h, condBlob).Lease.held(time.Now().UTC()) {
		t.Error("Set Blob Tier released the lease")
	}
}

// A LEASED blob reads as leased in the listing too, which it did not until
// 2026-12-15: List Blobs had "unlocked"/"available" as CONSTANTS, so two
// reads of one blob disagreed -- Get Blob Properties said locked and the
// listing said available, with nothing saying which was right.
//
// The same two constants are in List Containers, and were the same lie
// there; Get Container Properties had them hard-coded too and was fixed
// when container leases arrived.
func TestAListingReportsTheRealLeaseState(t *testing.T) {
	h, _ := newCondHandler(t)
	blobLeased := func() (string, string, string) {
		t.Helper()
		rec := condCall(t, h, http.MethodGet, "/docs", "restype=container&comp=list", "", nil)
		var list struct {
			Blobs struct {
				Blob []struct {
					Name       string `xml:"Name"`
					Properties struct {
						LeaseStatus string `xml:"LeaseStatus"`
						LeaseState  string `xml:"LeaseState"`
						LeaseDur    string `xml:"LeaseDuration"`
					} `xml:"Properties"`
				} `xml:"Blob"`
			} `xml:"Blobs"`
		}
		if err := xml.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		for _, e := range list.Blobs.Blob {
			if e.Name == condBlob {
				return e.Properties.LeaseStatus, e.Properties.LeaseState, e.Properties.LeaseDur
			}
		}
		t.Fatalf("the blob is not in the listing: %s", rec.Body)
		return "", "", ""
	}

	if st, state, dur := blobLeased(); st != "unlocked" || state != "available" || dur != "" {
		t.Errorf("an unleased blob lists as %q/%q/%q, want unlocked/available and no duration",
			st, state, dur)
	}
	rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=lease", "", map[string]string{
		"x-ms-lease-action":   "acquire",
		"x-ms-lease-duration": "60",
	})
	if rec.Code != 201 {
		t.Fatalf("acquire = %d %s", rec.Code, rec.Body)
	}
	// The control: the properties read says it is leased, so the listing
	// is being compared against something rather than against a guess.
	rec = condCall(t, h, http.MethodHead, "/docs/"+condBlob, "", "", nil)
	if got := rec.Header().Get("x-ms-lease-status"); got != "locked" {
		t.Fatalf("Get Blob Properties says the lease is %q, so the fixture did not take one", got)
	}
	// LeaseDuration too: Microsoft sends it only while a lease is held,
	// and the listing sent it never, so `az storage blob show` reported
	// "fixed" where the listing beside it reported null.
	if st, state, dur := blobLeased(); st != "locked" || state != "leased" || dur != "fixed" {
		t.Errorf("a leased blob lists as %q/%q/%q, want locked/leased/fixed", st, state, dur)
	}

	// An INFINITE lease reports "infinite", which is the only other value
	// Microsoft gives for the field. Without this case nothing told the
	// two apart: a teeth-check showed the fixed/infinite branch could be
	// collapsed with every other assertion still passing, because a
	// 60-second lease is the only kind the tests above take.
	h2, _ := newCondHandler(t)
	rec = condCall(t, h2, http.MethodPut, "/docs/"+condBlob, "comp=lease", "", map[string]string{
		"x-ms-lease-action":   "acquire",
		"x-ms-lease-duration": "-1",
	})
	if rec.Code != 201 {
		t.Fatalf("acquire an infinite lease = %d %s", rec.Code, rec.Body)
	}
	rec = condCall(t, h2, http.MethodGet, "/docs", "restype=container&comp=list", "", nil)
	if !strings.Contains(rec.Body.String(), "<LeaseDuration>infinite</LeaseDuration>") {
		t.Errorf("an infinite lease does not list as infinite: %s", rec.Body)
	}
}

// And a leased CONTAINER reads as leased in List Containers, which had the
// same two constants.
func TestTheContainerListingReportsTheRealLeaseState(t *testing.T) {
	h, _ := newCondHandler(t)
	rec := condCall(t, h, http.MethodPut, "/docs", "restype=container&comp=lease", "", map[string]string{
		"x-ms-lease-action":   "acquire",
		"x-ms-lease-duration": "60",
	})
	if rec.Code != 201 {
		t.Fatalf("acquire on the container = %d %s", rec.Code, rec.Body)
	}
	rec = condCall(t, h, http.MethodGet, "/", "comp=list", "", nil)
	if rec.Code != 200 {
		t.Fatalf("List Containers = %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Containers []struct {
			Name       string `xml:"Name"`
			Properties struct {
				LeaseStatus string `xml:"LeaseStatus"`
				LeaseState  string `xml:"LeaseState"`
				LeaseDur    string `xml:"LeaseDuration"`
			} `xml:"Properties"`
		} `xml:"Containers>Container"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, e := range list.Containers {
		if e.Name != "docs" {
			continue
		}
		seen = true
		if e.Properties.LeaseStatus != "locked" || e.Properties.LeaseState != "leased" ||
			e.Properties.LeaseDur != "fixed" {
			t.Errorf("a leased container lists as %q/%q/%q, want locked/leased/fixed",
				e.Properties.LeaseStatus, e.Properties.LeaseState, e.Properties.LeaseDur)
		}
	}
	if !seen {
		t.Fatalf("the container is not in the listing: %s", rec.Body)
	}
}
