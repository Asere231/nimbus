package storage

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Container leases.
//
// A container can be leased exactly as a blob can, and before this it could
// not: measured with az 2.90.0 against a live server,
// `az storage container lease acquire` answered
// `ERROR: Unsupported container operation. ErrorCode:InvalidUri`, while
// `az storage blob lease acquire` on a blob in that same container returned
// a lease id -- which is what proves the refusal was the container path and
// not the signature or the endpoint.
//
// The MECHANISM is the blob lease's, unchanged: `Lease`, `expired`, `held`,
// `leaseStatus`, `leaseState`, `setLeaseHeaders`, `newLeaseID` and
// `loadedLease` are all type-agnostic and take a `*Lease`. What differs is
// where the lease lives, how it is saved, and which error code a refused
// WRITE carries -- `LeaseIdMismatchWithContainerOperation` rather than
// `...WithBlobOperation`, both confirmed as real codes from
// azure-storage-blob 12.31.1's StorageErrorCode enum. So the five actions
// have one implementation (see `leased` in lease.go) rather than two
// copies, and these tests are about what the container adds.

func containerLeaseHandler(t *testing.T) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	if _, ok := a.CreateContainer("locks", map[string]string{"owner": "me"}, ""); !ok {
		t.Fatal("could not create the container")
	}
	h := NewHandler(store)
	return h, a
}

func containerLease(t *testing.T, h *Handler, a *Account, action string,
	extra map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{"x-ms-lease-action": action}
	for k, v := range extra {
		headers[k] = v
	}
	return blobCall(t, h, a, http.MethodPut, "/locks?restype=container&comp=lease", "", headers)
}

func TestAcquiringAContainerLeaseAnswers201WithALeaseID(t *testing.T) {
	h, a := containerLeaseHandler(t)

	rec := containerLease(t, h, a, "acquire", map[string]string{"x-ms-lease-duration": "-1"})
	if rec.Code != 201 {
		t.Fatalf("acquire = %d %s, want 201", rec.Code, rec.Body)
	}
	id := rec.Header().Get("x-ms-lease-id")
	if id == "" {
		t.Fatal("acquire returned no x-ms-lease-id; the client has nothing to renew with")
	}

	// Get Container Properties must now report the lease. Those two
	// headers were HARD-CODED to unlocked/available before this -- the
	// one existing response this feature had to change, and a container
	// that reported itself unlocked while holding a lease would make a
	// second host instance try to take it.
	rec = blobCall(t, h, a, http.MethodGet, "/locks?restype=container", "", nil)
	if rec.Code != 200 {
		t.Fatalf("get properties = %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("x-ms-lease-status"); got != "locked" {
		t.Errorf("x-ms-lease-status = %q, want locked", got)
	}
	if got := rec.Header().Get("x-ms-lease-state"); got != "leased" {
		t.Errorf("x-ms-lease-state = %q, want leased", got)
	}
	if got := rec.Header().Get("x-ms-lease-duration"); got != "infinite" {
		t.Errorf("x-ms-lease-duration = %q, want infinite", got)
	}

	// A second acquire is the refusal that makes it a lock.
	rec = containerLease(t, h, a, "acquire", map[string]string{"x-ms-lease-duration": "-1"})
	if rec.Code != http.StatusConflict {
		t.Errorf("a second acquire = %d, want 409: a lease that always says yes is not a lock", rec.Code)
	}
}

// The write guard. This is the half that makes a container lease worth
// taking, and the three writes are the three Azure documents as honouring
// the lease: Delete Container, Set Container Metadata and Set Container ACL.
func TestWritesToALeasedContainerNeedTheLeaseID(t *testing.T) {
	h, a := containerLeaseHandler(t)
	acq := containerLease(t, h, a, "acquire", map[string]string{"x-ms-lease-duration": "-1"})
	if acq.Code != 201 {
		t.Fatalf("acquire: %d %s", acq.Code, acq.Body)
	}
	id := acq.Header().Get("x-ms-lease-id")

	writes := []struct {
		name, method, path, body string
		headers                  map[string]string
	}{
		{"delete", http.MethodDelete, "/locks?restype=container", "", nil},
		{"set metadata", http.MethodPut, "/locks?restype=container&comp=metadata", "",
			map[string]string{"x-ms-meta-owner": "someone-else"}},
		{"set acl", http.MethodPut, "/locks?restype=container&comp=acl",
			`<?xml version="1.0" encoding="utf-8"?><SignedIdentifiers />`, nil},
	}

	for _, wr := range writes {
		t.Run("no id: "+wr.name, func(t *testing.T) {
			rec := blobCall(t, h, a, wr.method, wr.path, wr.body, wr.headers)
			if rec.Code != http.StatusPreconditionFailed {
				t.Fatalf("%s with no lease id = %d %s, want 412", wr.name, rec.Code, rec.Body)
			}
			if got := rec.Header().Get("x-ms-error-code"); got != "LeaseIdMissing" {
				t.Errorf("%s error code = %q, want LeaseIdMissing", wr.name, got)
			}
		})
		t.Run("wrong id: "+wr.name, func(t *testing.T) {
			hh := map[string]string{"x-ms-lease-id": "00000000-0000-0000-0000-000000000000"}
			for k, v := range wr.headers {
				hh[k] = v
			}
			rec := blobCall(t, h, a, wr.method, wr.path, wr.body, hh)
			if rec.Code != http.StatusPreconditionFailed {
				t.Fatalf("%s with the wrong lease id = %d %s, want 412", wr.name, rec.Code, rec.Body)
			}
			// The CONTAINER code, not the blob one: a client reads it,
			// and they are different codes in the SDK's own enum.
			if got := rec.Header().Get("x-ms-error-code"); got != "LeaseIdMismatchWithContainerOperation" {
				t.Errorf("%s error code = %q, want LeaseIdMismatchWithContainerOperation", wr.name, got)
			}
		})
	}

	// And the holder's own writes go through, keeping the lease -- the
	// trap the blob lease paid for. A container is mutated in place
	// rather than rebuilt, so there is no fresh object to carry the
	// lease onto, but the lease must still be there afterwards.
	rec := blobCall(t, h, a, http.MethodPut, "/locks?restype=container&comp=metadata", "",
		map[string]string{"x-ms-lease-id": id, "x-ms-meta-owner": "still-me"})
	if rec.Code != 200 {
		t.Fatalf("the holder's own metadata write = %d %s, want 200", rec.Code, rec.Body)
	}
	if c := a.Container("locks"); c == nil || !c.Lease.held(time.Now().UTC()) {
		t.Error("the holder's own write released its own lock")
	}
	rec = blobCall(t, h, a, http.MethodDelete, "/locks?restype=container", "",
		map[string]string{"x-ms-lease-id": id})
	if rec.Code != 202 {
		t.Errorf("the holder's own delete = %d %s, want 202", rec.Code, rec.Body)
	}
}

// A lease blocks WRITERS and says nothing about readers -- and for a
// container the readers include List Blobs, which is the one a client is
// most likely to be doing while somebody holds the lock.
func TestAContainerLeaseDoesNotBlockReadersOrItsBlobs(t *testing.T) {
	h, a := containerLeaseHandler(t)
	if acq := containerLease(t, h, a, "acquire", map[string]string{"x-ms-lease-duration": "-1"}); acq.Code != 201 {
		t.Fatalf("acquire: %d %s", acq.Code, acq.Body)
	}

	for _, path := range []string{
		"/locks?restype=container",
		"/locks?restype=container&comp=metadata",
		"/locks?restype=container&comp=acl",
		"/locks?restype=container&comp=list",
	} {
		if rec := blobCall(t, h, a, http.MethodGet, path, "", nil); rec.Code != 200 {
			t.Errorf("GET %s = %d %s, want 200: a lease blocks writers, not readers",
				path, rec.Code, rec.Body)
		}
	}

	// A container lease must NOT reach the blobs inside it. Azure leases
	// the container and the blob separately, so a container lock that
	// froze every blob would be a far larger restriction than the one
	// the client asked for.
	rec := blobCall(t, h, a, http.MethodPut, "/locks/inside", "hello",
		map[string]string{"x-ms-blob-type": "BlockBlob"})
	if rec.Code != 201 {
		t.Errorf("writing a blob in a leased container = %d %s, want 201: a container "+
			"lease does not lease its blobs", rec.Code, rec.Body)
	}
}

func TestContainerRenewReleaseAndBreak(t *testing.T) {
	h, a := containerLeaseHandler(t)
	acq := containerLease(t, h, a, "acquire", map[string]string{"x-ms-lease-duration": "30"})
	if acq.Code != 201 {
		t.Fatalf("acquire: %d %s", acq.Code, acq.Body)
	}
	id := acq.Header().Get("x-ms-lease-id")

	// Renew keeps the id, which is what lets a holder hold a lock across
	// any number of them.
	rec := containerLease(t, h, a, "renew", map[string]string{"x-ms-lease-id": id})
	if rec.Code != 200 {
		t.Fatalf("renew = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("x-ms-lease-id"); got != id {
		t.Errorf("renew changed the lease id to %q, want %q", got, id)
	}
	// The wrong id is a CONFLICT for a lease operation, not a
	// precondition failure -- a different code from the write guard's.
	rec = containerLease(t, h, a, "renew", map[string]string{"x-ms-lease-id": "nope"})
	if rec.Code != http.StatusConflict {
		t.Errorf("renew with the wrong id = %d, want 409", rec.Code)
	}

	// Change moves the id, which is how a holder hands a lock on.
	rec = containerLease(t, h, a, "change", map[string]string{
		"x-ms-lease-id":          id,
		"x-ms-proposed-lease-id": "11111111-1111-1111-1111-111111111111",
	})
	if rec.Code != 200 {
		t.Fatalf("change = %d %s, want 200", rec.Code, rec.Body)
	}
	id = rec.Header().Get("x-ms-lease-id")
	if id != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("change gave the id %q", id)
	}

	// Break needs NO id -- that is the point of it, and the reason it is
	// a separate action rather than a release anyone may call.
	rec = containerLease(t, h, a, "break", nil)
	if rec.Code != 202 {
		t.Fatalf("break = %d %s, want 202", rec.Code, rec.Body)
	}
	// Broken, so a write needs no id again.
	if rec := blobCall(t, h, a, http.MethodPut, "/locks?restype=container&comp=metadata", "",
		map[string]string{"x-ms-meta-owner": "next"}); rec.Code != 200 {
		t.Errorf("a write after a break = %d %s, want 200", rec.Code, rec.Body)
	}
	// And release of a lease that is gone is a conflict rather than a
	// silent success, so a caller learns it lost the lock.
	if rec := containerLease(t, h, a, "release", map[string]string{"x-ms-lease-id": id}); rec.Code != http.StatusConflict {
		t.Errorf("release after a break = %d, want 409", rec.Code)
	}
}

func TestAnOutOfRangeContainerLeaseDurationIsRefused(t *testing.T) {
	h, a := containerLeaseHandler(t)
	for _, d := range []string{"0", "5", "600", "soon"} {
		rec := containerLease(t, h, a, "acquire", map[string]string{"x-ms-lease-duration": d})
		if rec.Code != 400 {
			t.Errorf("duration %q = %d, want 400: clamping it would make a lock "+
				"expire sooner than the caller believes", d, rec.Code)
		}
	}
}

// An UNLEASED container must be written exactly as before, which is the
// regression this feature could most easily cause: every container write
// now goes through the new check.
func TestAnUnleasedContainerIsWrittenAsBefore(t *testing.T) {
	h, a := containerLeaseHandler(t)
	for _, tc := range []struct {
		name, method, path, body string
		headers                  map[string]string
		want                     int
	}{
		{"set metadata", http.MethodPut, "/locks?restype=container&comp=metadata", "",
			map[string]string{"x-ms-meta-a": "b"}, 200},
		{"set acl", http.MethodPut, "/locks?restype=container&comp=acl",
			`<?xml version="1.0" encoding="utf-8"?><SignedIdentifiers />`, nil, 200},
		{"delete", http.MethodDelete, "/locks?restype=container", "", nil, 202},
	} {
		rec := blobCall(t, h, a, tc.method, tc.path, tc.body, tc.headers)
		if rec.Code != tc.want {
			t.Errorf("%s on an unleased container = %d %s, want %d",
				tc.name, rec.Code, rec.Body, tc.want)
		}
	}
	// An unleased container also reports itself available, which it did
	// before by a hard-coded header and must still do by a derived one.
	h2, a2 := containerLeaseHandler(t)
	rec := blobCall(t, h2, a2, http.MethodGet, "/locks?restype=container", "", nil)
	if got := rec.Header().Get("x-ms-lease-status"); got != "unlocked" {
		t.Errorf("x-ms-lease-status = %q, want unlocked", got)
	}
	if got := rec.Header().Get("x-ms-lease-state"); got != "available" {
		t.Errorf("x-ms-lease-state = %q, want available", got)
	}
	if got := rec.Header().Get("x-ms-lease-duration"); got != "" {
		t.Errorf("x-ms-lease-duration = %q on an unleased container, want it absent", got)
	}
}

// A container lease survives a restart on probation, for the reason the blob
// lease's does: with --persist the CONTAINER outlives the Nimbus process, so
// a live holder is still renewing a lock the store would otherwise have
// forgotten -- and a renew refused `LeaseNotPresent...` makes a Functions
// host stop firing PERMANENTLY while everything still reads back clean.
func TestAContainerLeaseSurvivesARestartOnProbation(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := store.CreateAccount("stnimbus")
	if _, ok := a.CreateContainer("locks", nil, ""); !ok {
		t.Fatal("could not create the container")
	}
	h := NewHandler(store)
	// INFINITE: the hard case, and the one a singleton lock asks for.
	acq := containerLease(t, h, a, "acquire", map[string]string{"x-ms-lease-duration": "-1"})
	if acq.Code != 201 {
		t.Fatalf("acquire: %d %s", acq.Code, acq.Body)
	}
	id := acq.Header().Get("x-ms-lease-id")

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	ra := reloaded.Account("stnimbus")
	if ra == nil {
		t.Fatal("the account did not survive the restart")
	}
	rh := NewHandler(reloaded)

	rec := blobCall(t, rh, ra, http.MethodPut, "/locks?restype=container&comp=lease", "",
		map[string]string{"x-ms-lease-action": "renew", "x-ms-lease-id": id})
	if rec.Code != 200 {
		t.Fatalf("renewing after a restart = %d %s, want 200: a surviving holder whose "+
			"renew is refused stops firing for ever while the apply reports success",
			rec.Code, rec.Body)
	}
	// And somebody else still cannot take it.
	rec = blobCall(t, rh, ra, http.MethodPut, "/locks?restype=container&comp=lease", "",
		map[string]string{"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1"})
	if rec.Code != http.StatusConflict {
		t.Errorf("acquiring after a restart = %d, want 409: the lock is still held", rec.Code)
	}

	rc := ra.Container("locks")
	if rc == nil || rc.Lease == nil {
		t.Fatal("the container's lease did not survive at all")
	}
	if rc.Lease.ID != id {
		t.Errorf("the lease id changed across the restart: %q want %q", rc.Lease.ID, id)
	}
	if rc.Lease.Duration < 0 {
		t.Error("an infinite lease came back infinite; a lock whose holder died while " +
			"Nimbus was down could then never be reclaimed")
	}
	if rc.Lease.Duration != int(LeaseProbation/time.Second) {
		t.Errorf("probationary duration = %ds, want %ds",
			rc.Lease.Duration, int(LeaseProbation/time.Second))
	}
	if rc.Lease.held(time.Now().UTC().Add(LeaseProbation + time.Second)) {
		t.Error("the restored lease outlives its probation; it has to expire so a dead " +
			"holder's lock frees itself")
	}
}
