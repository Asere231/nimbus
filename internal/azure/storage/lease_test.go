package storage

import (
	"net/http"
	"testing"
	"time"
)

// Blob leases, which are how a distributed lock is built on storage.
//
// The client that needed these is the Azure Functions host: a timer trigger
// takes a lease on a blob so that it fires once however many host instances
// are running, and with no lease at all the listener never started --
// `Unsupported blob operation` from `AcquireLeaseAsync`, naming the HTTP verb
// rather than the lock.
//
// These tests are mostly about the REFUSALS, because a lease that always
// says yes is not a lock, and "accepted and inert" is the failure this
// project keeps finding (Pub/Sub's setIamPolicy, a container's PublicAccess,
// a diagnostic setting that routed nothing). Every test here fails when its
// guard is removed.

func leaseTestHandler(t *testing.T) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	if _, ok := a.CreateContainer("locks", nil, ""); !ok {
		t.Fatal("could not create the container")
	}
	h := NewHandler(store)
	// A lease is taken on a blob, so one has to exist -- the Functions
	// host creates its lock blob before leasing it.
	rec := blobCall(t, h, a, http.MethodPut, "/locks/timer", "", map[string]string{
		"x-ms-blob-type": "BlockBlob",
	})
	if rec.Code != 201 {
		t.Fatalf("creating the lock blob: %d %s", rec.Code, rec.Body)
	}
	return h, a
}

// acquire is the happy path, and 201 is the status: a client reads it, and
// this project has got a create's status wrong four times.
func TestAcquiringALeaseAnswers201WithALeaseID(t *testing.T) {
	h, a := leaseTestHandler(t)

	rec := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action":   "acquire",
		"x-ms-lease-duration": "-1",
	})
	if rec.Code != 201 {
		t.Fatalf("acquire = %d %s, want 201", rec.Code, rec.Body)
	}
	if rec.Header().Get("x-ms-lease-id") == "" {
		t.Error("acquire returned no x-ms-lease-id; the client has nothing to renew with")
	}

	// And the blob now reports itself as locked, which is how a second
	// host instance discovers the lock without trying to take it.
	rec = blobCall(t, h, a, http.MethodHead, "/locks/timer", "", nil)
	if got := rec.Header().Get("x-ms-lease-status"); got != "locked" {
		t.Errorf("lease status = %q, want locked", got)
	}
	if got := rec.Header().Get("x-ms-lease-state"); got != "leased" {
		t.Errorf("lease state = %q, want leased", got)
	}
	if got := rec.Header().Get("x-ms-lease-duration"); got != "infinite" {
		t.Errorf("lease duration = %q, want infinite", got)
	}
}

// THE test. A lease that a second caller can also acquire is not a lock,
// and a singleton timer would fire once per host instance.
func TestASecondAcquireIsRefused(t *testing.T) {
	h, a := leaseTestHandler(t)

	first := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1",
	})
	if first.Code != 201 {
		t.Fatalf("first acquire: %d %s", first.Code, first.Body)
	}

	second := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1",
	})
	if second.Code != http.StatusConflict {
		t.Fatalf("a second acquire = %d, want 409: a lease two callers can hold "+
			"is not a lock, and the singleton it is built for would fire twice",
			second.Code)
	}
	if got := second.Header().Get("x-ms-error-code"); got != "LeaseAlreadyPresent" {
		t.Errorf("error code = %q, want LeaseAlreadyPresent: the client matches on it", got)
	}
}

// Re-acquiring with the id you already hold is idempotent, as Azure allows,
// so a retried acquire does not fail against its own earlier success.
func TestReAcquiringWithTheSameProposedIDSucceeds(t *testing.T) {
	h, a := leaseTestHandler(t)
	const id = "11111111-2222-3333-4444-555555555555"

	for i := 0; i < 2; i++ {
		rec := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
			"x-ms-lease-action":      "acquire",
			"x-ms-lease-duration":    "-1",
			"x-ms-proposed-lease-id": id,
		})
		if rec.Code != 201 {
			t.Fatalf("acquire %d = %d %s, want 201", i, rec.Code, rec.Body)
		}
		if got := rec.Header().Get("x-ms-lease-id"); got != id {
			t.Errorf("acquire %d returned lease id %q, want the proposed %q", i, got, id)
		}
	}
}

// Writing to a leased blob without its id is refused. This is the half that
// makes a lease worth taking: without it, the holder's exclusive access is a
// claim nothing honours.
func TestAWriteToALeasedBlobNeedsTheLeaseID(t *testing.T) {
	h, a := leaseTestHandler(t)
	acq := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1",
	})
	id := acq.Header().Get("x-ms-lease-id")
	if id == "" {
		t.Fatal("no lease id")
	}

	// No id at all.
	rec := blobCall(t, h, a, http.MethodPut, "/locks/timer", "taken over", map[string]string{
		"x-ms-blob-type": "BlockBlob",
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Errorf("a write with no lease id = %d, want 412: a lease nothing "+
			"enforces is a record, not a lock", rec.Code)
	}
	if got := rec.Header().Get("x-ms-error-code"); got != "LeaseIdMissing" {
		t.Errorf("error code = %q, want LeaseIdMissing", got)
	}

	// Somebody else's id.
	rec = blobCall(t, h, a, http.MethodPut, "/locks/timer", "taken over", map[string]string{
		"x-ms-blob-type": "BlockBlob",
		"x-ms-lease-id":  "99999999-9999-9999-9999-999999999999",
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Errorf("a write with the wrong lease id = %d, want 412", rec.Code)
	}

	// The holder's own id works, or the lock would be useless to the
	// thing that took it.
	rec = blobCall(t, h, a, http.MethodPut, "/locks/timer", "written by the holder",
		map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-lease-id": id})
	if rec.Code != 201 {
		t.Errorf("the lease holder's own write = %d %s, want 201", rec.Code, rec.Body)
	}

	// And a DELETE is a write too -- it was a separate branch, so it
	// needs its own case rather than being assumed.
	rec = blobCall(t, h, a, http.MethodDelete, "/locks/timer", "", nil)
	if rec.Code != http.StatusPreconditionFailed {
		t.Errorf("a delete with no lease id = %d, want 412", rec.Code)
	}
}

// A read is NOT blocked by a lease, which is the other half of the rule: a
// lease serialises writers and says nothing about readers.
func TestALeaseDoesNotBlockAReader(t *testing.T) {
	h, a := leaseTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1",
	})
	rec := blobCall(t, h, a, http.MethodGet, "/locks/timer", "", nil)
	if rec.Code != 200 {
		t.Errorf("reading a leased blob = %d, want 200: a lease serialises "+
			"writers and says nothing about readers", rec.Code)
	}
}

// renew moves the term and KEEPS the id, which is what lets a holder hold a
// lock across any number of renewals. Swapping the id would make every
// renewal invalidate the caller's own stored id.
func TestRenewKeepsTheLeaseIDAndRefusesTheWrongOne(t *testing.T) {
	h, a := leaseTestHandler(t)
	acq := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "15",
	})
	id := acq.Header().Get("x-ms-lease-id")

	rec := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "renew", "x-ms-lease-id": id,
	})
	if rec.Code != 200 {
		t.Fatalf("renew = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("x-ms-lease-id"); got != id {
		t.Errorf("renew changed the lease id to %q, want %q kept", got, id)
	}

	rec = blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "renew", "x-ms-lease-id": "00000000-0000-0000-0000-000000000000",
	})
	if rec.Code != http.StatusConflict {
		t.Errorf("renewing with the wrong id = %d, want 409", rec.Code)
	}
	if got := rec.Header().Get("x-ms-error-code"); got != "LeaseIdMismatchWithLeaseOperation" {
		t.Errorf("error code = %q, want LeaseIdMismatchWithLeaseOperation", got)
	}
}

// release frees the lock for the next caller, which is the only orderly way
// a lock changes hands.
func TestReleaseFreesTheLeaseForTheNextCaller(t *testing.T) {
	h, a := leaseTestHandler(t)
	acq := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1",
	})
	id := acq.Header().Get("x-ms-lease-id")

	rec := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "release", "x-ms-lease-id": id,
	})
	if rec.Code != 200 {
		t.Fatalf("release = %d %s, want 200", rec.Code, rec.Body)
	}
	rec = blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1",
	})
	if rec.Code != 201 {
		t.Errorf("acquiring after a release = %d, want 201: a released lease "+
			"that cannot be re-taken leaves the lock stuck for ever", rec.Code)
	}
}

// break takes a lease away WITHOUT its id -- that is the point of it, and
// why it is a separate action rather than a release anybody may call. 202,
// because the lease may remain in force for the break period.
func TestBreakTakesALeaseAwayWithNoID(t *testing.T) {
	h, a := leaseTestHandler(t)
	blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1",
	})

	rec := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "break",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("break = %d %s, want 202", rec.Code, rec.Body)
	}
	rec = blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1",
	})
	if rec.Code != 201 {
		t.Errorf("acquiring after a break = %d, want 201", rec.Code)
	}
}

// A finite lease EXPIRES, and that is what lets a dead holder's lock be
// taken over -- without it a crashed host stops the schedule for good.
//
// Asserted on the model rather than by sleeping: the shortest lease Azure
// permits is 15 seconds, so a timing test would either take that long or
// prove nothing. The state is COMPUTED at read time, which is what makes it
// assertable at an arbitrary instant.
func TestAFiniteLeaseExpiresAndAnInfiniteOneDoesNot(t *testing.T) {
	start := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	finite := &Lease{ID: "x", Duration: 15, Acquired: start}
	infinite := &Lease{ID: "y", Duration: -1, Acquired: start}

	during := start.Add(10 * time.Second)
	after := start.Add(20 * time.Second)

	if !finite.held(during) {
		t.Error("a 15s lease is not held 10s in")
	}
	if finite.held(after) {
		t.Error("a 15s lease is still held 20s in; a dead holder would keep " +
			"the lock for ever and the schedule would stop")
	}
	if got := leaseState(finite, after); got != "expired" {
		t.Errorf("state after expiry = %q, want expired: a client tells an "+
			"expired lease from a broken one to decide whether to retry", got)
	}
	if !infinite.held(after) {
		t.Error("an infinite lease expired; that is the one a singleton renews")
	}
	// And nil is the unleased blob, not a special case the callers check.
	if (*Lease)(nil).held(after) {
		t.Error("an absent lease is held")
	}
	if got := leaseState(nil, after); got != "available" {
		t.Errorf("state with no lease = %q, want available", got)
	}
}

// A duration Azure does not permit is REFUSED rather than clamped. A caller
// asking for 600 seconds and silently getting 60 would have its lock expire
// ten times sooner than its own code believes.
func TestAnOutOfRangeLeaseDurationIsRefused(t *testing.T) {
	h, a := leaseTestHandler(t)
	for _, d := range []string{"0", "5", "600", "soon"} {
		rec := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "",
			map[string]string{"x-ms-lease-action": "acquire", "x-ms-lease-duration": d})
		if rec.Code != 400 {
			t.Errorf("duration %q = %d, want 400: clamping it would make a "+
				"lock expire sooner than the caller believes", d, rec.Code)
		}
	}
}

// An unleased blob's write path must not be disturbed, which is the
// regression this feature could most easily cause: every write in the
// account goes through the new check.
func TestAnUnleasedBlobIsWrittenAsBefore(t *testing.T) {
	h, a := leaseTestHandler(t)
	rec := blobCall(t, h, a, http.MethodPut, "/locks/plain", "hello", map[string]string{
		"x-ms-blob-type": "BlockBlob",
	})
	if rec.Code != 201 {
		t.Fatalf("writing an unleased blob = %d %s, want 201", rec.Code, rec.Body)
	}
	rec = blobCall(t, h, a, http.MethodHead, "/locks/plain", "", nil)
	if got := rec.Header().Get("x-ms-lease-status"); got != "unlocked" {
		t.Errorf("an unleased blob reports status %q, want unlocked", got)
	}
	if got := rec.Header().Get("x-ms-lease-duration"); got != "" {
		t.Errorf("an unleased blob reports duration %q; Azure sends none, and "+
			"one here would describe nothing", got)
	}
}

// A write by the HOLDER keeps the lease, and getting this wrong means a
// holder silently releases its own lock by using it.
//
// Found by a failure rather than by reading: the delete case in
// TestAWriteToALeasedBlobNeedsTheLeaseID started passing a write through
// first, and the delete after it was then allowed with no lease id at all.
// Every write path builds a FRESH Blob -- a block blob's PUT, a page or
// append create, a metadata or properties write -- so the lease has to be
// carried in Container.PutBlob, which is the one place they all meet.
func TestAWriteByTheHolderKeepsTheLease(t *testing.T) {
	h, a := leaseTestHandler(t)
	acq := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1",
	})
	id := acq.Header().Get("x-ms-lease-id")

	rec := blobCall(t, h, a, http.MethodPut, "/locks/timer", "the holder writes",
		map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-lease-id": id})
	if rec.Code != 201 {
		t.Fatalf("the holder's write = %d %s", rec.Code, rec.Body)
	}

	rec = blobCall(t, h, a, http.MethodHead, "/locks/timer", "", nil)
	if got := rec.Header().Get("x-ms-lease-status"); got != "locked" {
		t.Errorf("after the holder's own write the lease status is %q, want "+
			"locked: using a lock must not release it", got)
	}
	// And the id is unchanged, so the holder's stored id still renews.
	rec = blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "", map[string]string{
		"x-ms-lease-action": "renew", "x-ms-lease-id": id,
	})
	if rec.Code != 200 {
		t.Errorf("renewing after the holder's own write = %d, want 200", rec.Code)
	}
}

// A lease SURVIVES a restart, on probation -- and the first version of
// this test asserted the opposite, which is the interesting part.
//
// It said a lease must not be persisted, by analogy with a Lambda's
// in-flight concurrency counter: a lease describes a LIVE holder, and
// after a restart nobody holds it. That covered a restarted HOST asking
// for its own lock back and missed the case that actually happens. With
// `--persist` the CONTAINER outlives the Nimbus process, so the holder is
// still running and still renewing a lock the store has forgotten.
//
// Measured against the real Functions host: the renew is refused
// `LeaseNotPresentWithLeaseOperation` and the timer stops firing
// PERMANENTLY, while the apply reports success, the resource reads back
// clean and the container sits plainly Up. The fire count went 5, 5, 5
// across two minutes of a ten-second schedule -- the "Terraform tells the
// truth across a restart" property broken by a decision taken for a
// good-sounding reason, and found only by restarting and watching.
//
// It does not come back verbatim, because an INFINITE lease never expires
// and nothing can verify its holder across a process boundary: restored
// as it was, a lock whose holder died while Nimbus was down could never be
// reclaimed. That hazard was real and the conclusion drawn from it was
// wrong. A loaded lease is held with its term restarted and capped at
// LeaseProbation, so a live holder renews inside the minute and keeps it
// while a dead one loses it.
func TestALeaseSurvivesARestartOnProbation(t *testing.T) {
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
	if rec := blobCall(t, h, a, http.MethodPut, "/locks/timer", "x",
		map[string]string{"x-ms-blob-type": "BlockBlob"}); rec.Code != 201 {
		t.Fatalf("create: %d", rec.Code)
	}
	// INFINITE, which is the hard case and the one a singleton lock asks
	// for: it is what cannot be restored verbatim.
	acq := blobCall(t, h, a, http.MethodPut, "/locks/timer?comp=lease", "",
		map[string]string{"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1"})
	if acq.Code != 201 {
		t.Fatalf("acquire: %d", acq.Code)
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

	// The surviving holder's RENEW works, which is the whole point: a
	// Functions host that is still running must keep its lock.
	rec := blobCall(t, rh, ra, http.MethodPut, "/locks/timer?comp=lease", "",
		map[string]string{"x-ms-lease-action": "renew", "x-ms-lease-id": id})
	if rec.Code != 200 {
		t.Fatalf("renewing after a restart = %d %s, want 200: a surviving holder "+
			"whose renew is refused stops firing its timer for ever, while the "+
			"apply still reports success", rec.Code, rec.Body)
	}

	// And somebody else still cannot take it.
	rec = blobCall(t, rh, ra, http.MethodPut, "/locks/timer?comp=lease", "",
		map[string]string{"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1"})
	if rec.Code != http.StatusConflict {
		t.Errorf("acquiring after a restart = %d, want 409: the lock is still held", rec.Code)
	}

	// The PROBATION: the restored lease is finite even though an
	// infinite one was taken, so a holder that did NOT survive loses the
	// lock within the minute instead of holding it for ever.
	rb := ra.Container("locks").Blob("timer")
	if rb == nil || rb.Lease == nil {
		t.Fatal("the lease did not survive at all")
	}
	if rb.Lease.Duration < 0 {
		t.Error("an infinite lease came back infinite; a lock whose holder died " +
			"while Nimbus was down could then never be reclaimed")
	}
	if rb.Lease.Duration != int(LeaseProbation/time.Second) {
		t.Errorf("probationary duration = %ds, want %ds",
			rb.Lease.Duration, int(LeaseProbation/time.Second))
	}
	if rb.Lease.held(time.Now().UTC().Add(LeaseProbation + time.Second)) {
		t.Error("the restored lease outlives its probation; it has to expire so a " +
			"dead holder's lock frees itself")
	}
	// A renew by the live holder restores what it asked for, so a
	// singleton that renews does not end up on probation for ever.
	if rb.Lease.ID != id {
		t.Errorf("the lease id changed across the restart: %q want %q", rb.Lease.ID, id)
	}
}
