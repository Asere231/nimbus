package storage

import (
	"net/http"
	"strconv"
	"time"
)

// Blob leases, which are how a distributed lock is built on storage.
//
// # Why this exists
//
// A lease is the one storage feature whose whole purpose is to be CONTENDED.
// Everything else here answers a question; a lease answers "may I be the one
// doing this", and exactly one caller may hear yes. That is what makes it the
// mechanism the Azure Functions host builds its singleton lock out of -- and
// it is the client that found this gap. A timer trigger fires on a schedule
// and must fire ONCE however many host instances are running, so the listener
// takes a lease on a blob under `azure-webjobs-hosts/locks/` before it will
// start. Nimbus had no lease at all, so:
//
//	The listener for function 'Functions.ticker' was unable to start.
//	 ---> Azure.RequestFailedException: Unsupported blob operation.
//	     at Azure.Storage.Blobs.BlobRestClient.AcquireLeaseAsync
//
// -- a timer trigger simply never started, and the error named the HTTP verb
// rather than the lock.
//
// # Recording a lease is not implementing one
//
// The temptation is to answer `201` with a lease id and keep it, which makes
// the Functions host start and is a worse state than the refusal it replaces:
// a lock that always says yes is not a lock. The project has walked into this
// repeatedly -- Pub/Sub's `setIamPolicy` whose comment said "recorded, never
// enforced" while discarding the policy, a container's `PublicAccess` stored
// and echoed and read in no decision, a diagnostic setting that was storable
// from the start and routed nothing. So the lease DECIDES:
//
//   - acquiring a lease somebody else holds is refused (`LeaseAlreadyPresent`)
//   - renewing or releasing with the wrong id is refused (`LeaseIdMismatch...`)
//   - WRITING to a leased blob without its id is refused (`LeaseIdMissing`),
//     which is the half that makes the lock worth taking
//
// # The duration is real, because an expiring lease is the whole point
//
// A holder that dies must lose the lock, or the schedule stops for good. So a
// finite lease EXPIRES on the clock and the state is computed at read time
// rather than swept: there is nothing to run on a timer, and a lease nobody
// asks about has no observable state. `-1` is Azure's infinite lease, which
// is what a singleton lock renews instead of re-acquiring.

// Lease is a blob's lease, or nil for an unleased blob.
type Lease struct {
	ID string
	// Duration is the lease length in seconds, or -1 for an infinite
	// lease. Azure permits 15..60 or -1 and nothing between.
	Duration int
	// Acquired is when the current term began -- set by acquire and moved
	// forward by renew, which is the only difference between them.
	Acquired time.Time
	// BreakAt is set by a break with a period: the lease stays in force,
	// in state `breaking`, until then. A break with no period is
	// immediate and clears the lease outright.
	BreakAt time.Time
}

// expired reports whether a finite lease's term has run out. An infinite
// lease never expires, which is why a lock holder renews rather than
// re-acquires: the renew is what proves it is still alive.
func (l *Lease) expired(now time.Time) bool {
	if l == nil || l.Duration < 0 {
		return false
	}
	return now.After(l.Acquired.Add(time.Duration(l.Duration) * time.Second))
}

// held reports whether the lease is in force -- which a breaking lease still
// is, until its break period elapses.
func (l *Lease) held(now time.Time) bool {
	if l == nil || l.expired(now) {
		return false
	}
	if !l.BreakAt.IsZero() && now.After(l.BreakAt) {
		return false
	}
	return true
}

// leaseStatus is `x-ms-lease-status`: locked or unlocked, the coarse answer.
func leaseStatus(l *Lease, now time.Time) string {
	if l.held(now) {
		return "locked"
	}
	return "unlocked"
}

// leaseState is `x-ms-lease-state`, which distinguishes the two ways a lease
// can be gone. `expired` and `broken` both read as unlocked and mean
// different things to a client deciding whether to retry: an expired lease
// was held by something that stopped renewing, a broken one was taken away.
func leaseState(l *Lease, now time.Time) string {
	switch {
	case l == nil:
		return "available"
	case !l.BreakAt.IsZero() && now.After(l.BreakAt):
		return "broken"
	case !l.BreakAt.IsZero():
		return "breaking"
	case l.expired(now):
		return "expired"
	default:
		return "leased"
	}
}

// leaseDuration is the word a LISTING reports for a held lease, and the
// empty string for one that is not held -- Microsoft gives LeaseDuration
// as "infinite | fixed" and sends it only when the lease is active, which
// is why the field is omitempty. The two listings reported nothing at all
// until 2026-12-15, so `az storage blob show` said "fixed" where the
// listing beside it said null.
func leaseDuration(l *Lease, now time.Time) string {
	if !l.held(now) {
		return ""
	}
	if l.Duration < 0 {
		return "infinite"
	}
	return "fixed"
}

// setLeaseHeaders reports a blob's lease on any response that describes it.
// `x-ms-lease-duration` is sent only while a lease is held, as Azure sends
// it, because a duration on an unleased blob would describe nothing.
func setLeaseHeaders(w http.ResponseWriter, l *Lease, now time.Time) {
	w.Header().Set("x-ms-lease-status", leaseStatus(l, now))
	w.Header().Set("x-ms-lease-state", leaseState(l, now))
	if l.held(now) {
		if l.Duration < 0 {
			w.Header().Set("x-ms-lease-duration", "infinite")
		} else {
			w.Header().Set("x-ms-lease-duration", "fixed")
		}
	}
}

// leased is the half of a lease that differs between the two resources
// that can carry one.
//
// A CONTAINER can be leased exactly as a blob can, and the five actions are
// the same five: `leaseOp` is written once against this interface rather
// than copied, because a second copy of acquire/renew/change/release/break
// is five more places for the statuses and the refusals to drift. What the
// interface carries is only what genuinely differs:
//
//   - where the lease lives, and how a write to it is saved
//   - the ETag and Last-Modified a lease response echoes
//   - which error code a refused WRITE carries, which is a different code
//     per resource: `LeaseIdMismatchWithContainerOperation` against
//     `LeaseIdMismatchWithBlobOperation`, both real codes in
//     azure-storage-blob 12.31.1's StorageErrorCode enum
//
// The lease-OPERATION refusals (`LeaseAlreadyPresent`,
// `LeaseNotPresentWithLeaseOperation`, `LeaseIdMismatchWithLeaseOperation`)
// are shared, because they are about the operation rather than the thing
// leased.
type leased interface {
	// currentLease is the lease in force, or nil.
	currentLease() *Lease
	// storeLease writes it back. Separate from reading it because a blob's
	// goes through its container's lock -- see Container.SetLease.
	storeLease(*Lease)
	// version is the ETag and Last-Modified to echo. A lease operation
	// does NOT change either: a client holding an ETag from before the
	// lease would otherwise find its If-Match failing because somebody
	// took a lock.
	version() (string, time.Time)
	// mismatchCode is the code for a WRITE presenting the wrong id.
	mismatchCode() string
}

// blobLease adapts a blob. The container comes along because the write goes
// through it.
type blobLease struct {
	c *Container
	b *Blob
}

func (x blobLease) currentLease() *Lease { return x.b.Lease }
func (x blobLease) storeLease(l *Lease) {
	x.b.Lease = l
	x.c.SetLease(x.b.Name, l)
}
func (x blobLease) version() (string, time.Time) { return x.b.ETag, x.b.Modified }
func (x blobLease) mismatchCode() string         { return "LeaseIdMismatchWithBlobOperation" }

// containerLeased adapts a container.
type containerLeased struct{ c *Container }

func (x containerLeased) currentLease() *Lease         { return x.c.Lease }
func (x containerLeased) storeLease(l *Lease)          { x.c.SetOwnLease(l) }
func (x containerLeased) version() (string, time.Time) { return x.c.ETag, x.c.Modified }
func (x containerLeased) mismatchCode() string         { return "LeaseIdMismatchWithContainerOperation" }

// checkLeaseForWrite refuses a write to a leased blob that does not present
// the lease id. This is the half of the feature that makes a lease a lock:
// without it, a holder's exclusive access is a claim nothing honours.
//
// An EXPIRED lease blocks nothing, which is what lets a dead holder's lock be
// taken over -- the state is computed rather than swept, so an expired lease
// simply stops being held the moment anyone looks.
func checkLeaseForWrite(w http.ResponseWriter, r *http.Request, x leased) bool {
	now := time.Now().UTC()
	l := x.currentLease()
	if !l.held(now) {
		return true
	}
	id := r.Header.Get("x-ms-lease-id")
	if id == "" {
		WriteError(w, http.StatusPreconditionFailed, "LeaseIdMissing",
			"There is currently a lease on the resource and no lease ID was specified in the request.")
		return false
	}
	if id != l.ID {
		WriteError(w, http.StatusPreconditionFailed, x.mismatchCode(),
			"The lease ID specified did not match the lease ID for the resource.")
		return false
	}
	return true
}

// leaseOp handles PUT /{container}/{blob}?comp=lease.
//
// The five actions are one endpoint told apart by `x-ms-lease-action`, and
// their STATUS CODES differ: acquire is 201 because it creates something,
// renew and change are 200, release is 200, and break is 202 because the
// lease may still be in force for the break period. A client reads the
// status, so getting one wrong fails an operation that worked -- the
// confusion this project has hit four times with creates answering 201 where
// 202 was wanted.
func (h *Handler) leaseOp(w http.ResponseWriter, r *http.Request, a *Account, x leased) string {
	now := time.Now().UTC()
	action := r.Header.Get("x-ms-lease-action")
	id := r.Header.Get("x-ms-lease-id")

	// A lease does NOT modify what it locks, so this deliberately does not
	// go through PutBlob, which regenerates the ETag and Last-Modified. A
	// client holding an ETag from before the lease would otherwise find
	// its If-Match failing because somebody took a lock.
	save := func(l *Lease) {
		x.storeLease(l)
		h.persist(a)
	}

	switch action {
	case "acquire":
		duration := -1
		if v := r.Header.Get("x-ms-lease-duration"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || (n != -1 && (n < 15 || n > 60)) {
				// Refused rather than clamped: a caller asking for 600
				// seconds and silently getting 60 would have its lock
				// expire ten times sooner than its own code believes.
				WriteError(w, 400, "InvalidHeaderValue",
					"The value for one of the HTTP headers is not in the correct format.")
				return "lease: bad lease duration " + v
			}
			duration = n
		}
		if cur := x.currentLease(); cur.held(now) {
			// The refusal IS the feature. A proposed id matching the
			// current holder's is idempotent, as Azure allows, so a
			// retried acquire does not fail its own earlier success.
			if proposed := r.Header.Get("x-ms-proposed-lease-id"); proposed == "" || proposed != cur.ID {
				WriteError(w, http.StatusConflict, "LeaseAlreadyPresent",
					"There is already a lease present.")
				return "lease: already present"
			}
		}
		newID := r.Header.Get("x-ms-proposed-lease-id")
		if newID == "" {
			newID = newLeaseID()
		}
		save(&Lease{ID: newID, Duration: duration, Acquired: now})
		w.Header().Set("x-ms-lease-id", newID)
		writeLeaseResponse(w, x, 201)
		return ""

	case "renew":
		if !h.requireLease(w, x, id, now) {
			return "lease: renew without the lease"
		}
		// Only the term moves: the id survives a renew, which is what
		// lets a holder keep a lock across an arbitrary number of them.
		renewed := *x.currentLease()
		renewed.Acquired = now
		save(&renewed)
		w.Header().Set("x-ms-lease-id", renewed.ID)
		writeLeaseResponse(w, x, 200)
		return ""

	case "change":
		if !h.requireLease(w, x, id, now) {
			return "lease: change without the lease"
		}
		proposed := r.Header.Get("x-ms-proposed-lease-id")
		if proposed == "" {
			WriteError(w, 400, "MissingRequiredHeader",
				"An HTTP header that's mandatory for this request is not specified.")
			return "lease: change without a proposed id"
		}
		changed := *x.currentLease()
		changed.ID = proposed
		save(&changed)
		w.Header().Set("x-ms-lease-id", proposed)
		writeLeaseResponse(w, x, 200)
		return ""

	case "release":
		if !h.requireLease(w, x, id, now) {
			return "lease: release without the lease"
		}
		save(nil)
		writeLeaseResponse(w, x, 200)
		return ""

	case "break":
		cur := x.currentLease()
		if !cur.held(now) {
			WriteError(w, http.StatusConflict, "LeaseNotPresentWithLeaseOperation",
				"There is currently no lease on the resource.")
			return "lease: break with no lease"
		}
		// A break needs NO lease id -- that is the point of it, and the
		// reason it is a separate action rather than a release somebody
		// else may call.
		period := 0
		if v := r.Header.Get("x-ms-lease-break-period"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 60 {
				period = n
			}
		}
		remaining := 0
		if period == 0 {
			save(nil)
		} else {
			breaking := *cur
			breaking.BreakAt = now.Add(time.Duration(period) * time.Second)
			remaining = period
			save(&breaking)
		}
		w.Header().Set("x-ms-lease-time", strconv.Itoa(remaining))
		writeLeaseResponse(w, x, 202)
		return ""
	}

	WriteError(w, 400, "InvalidHeaderValue",
		"The value for one of the HTTP headers is not in the correct format.")
	return "lease: unknown action " + action
}

// requireLease refuses an operation whose lease id is absent or wrong, with
// the code Azure uses for each -- a client distinguishes "I lost the lease"
// from "I never sent one", and they are different bugs at the caller.
func (h *Handler) requireLease(w http.ResponseWriter, x leased, id string, now time.Time) bool {
	l := x.currentLease()
	if !l.held(now) {
		WriteError(w, http.StatusConflict, "LeaseNotPresentWithLeaseOperation",
			"There is currently no lease on the resource.")
		return false
	}
	if id == "" {
		WriteError(w, 400, "MissingRequiredHeader",
			"An HTTP header that's mandatory for this request is not specified.")
		return false
	}
	if id != l.ID {
		WriteError(w, http.StatusConflict, "LeaseIdMismatchWithLeaseOperation",
			"The lease ID specified did not match the lease ID for the resource.")
		return false
	}
	return true
}

func writeLeaseResponse(w http.ResponseWriter, x leased, status int) {
	etag, modified := x.version()
	w.Header().Set("ETag", etag)
	w.Header().Set("Last-Modified", httpTime(modified))
	setCommonHeaders(w)
	w.WriteHeader(status)
}

// newLeaseID is a lease id Azure's clients will accept: they require a GUID,
// and one of them validates the shape before sending it back.
func newLeaseID() string { return newRequestID() }

// LeaseProbation is how long a lease loaded from disk is held for.
//
// See loadedLease. It is long enough that any client renewing on a sane
// schedule keeps its lock -- the Azure Functions host renews a 60-second
// lease about every 25 -- and short enough that a lock whose holder is
// gone frees itself while somebody is still watching.
const LeaseProbation = 60 * time.Second

// loadedLease gives a lease read from the data directory a bounded term.
//
// # Why a lease is persisted at all
//
// The first version of this feature deliberately did NOT persist one, by
// analogy with a Lambda's in-flight concurrency counter: a lease describes
// a LIVE holder, and after a restart nobody holds it. That reasoning
// covered a restarted HOST asking for its own lock back and missed the
// case that actually happens, which is the opposite one -- with
// `--persist` the CONTAINER outlives the Nimbus process, so the holder is
// still running and still renewing a lock the store has forgotten.
//
// Measured, and it is the worst kind of failure: a Functions host whose
// renew is refused `LeaseNotPresentWithLeaseOperation` stops firing its
// timer PERMANENTLY, while the apply reports success, the resource reads
// back clean and the container sits plainly Up. The timer count went 5, 5,
// 5 across two minutes of a ten-second schedule. That is precisely the
// "Terraform tells the truth across a restart" property this project
// claims, broken by a decision made for a good-sounding reason.
//
// # Why it does not simply come back as it was
//
// Because an INFINITE lease never expires, and nothing can verify its
// holder across a process boundary. Restored verbatim, a lock whose holder
// died while Nimbus was down could never be reclaimed by anything -- the
// wedge the original decision was trying to avoid, which was a real
// hazard and the wrong conclusion.
//
// So a loaded lease is held, and on probation: its term restarts at load
// and is capped at LeaseProbation. A live holder renews inside that and
// the renew restores the lease to whatever it asked for, infinite
// included. A dead holder's lock frees itself within the minute. Both
// directions work, which neither "drop it" nor "restore it verbatim"
// manages.
//
// A finite lease keeps its own duration when it is shorter, because
// lengthening somebody's lock is not this function's business.
func loadedLease(l *Lease) *Lease {
	if l == nil {
		return nil
	}
	out := *l
	out.Acquired = time.Now().UTC()
	// A break in progress is not carried over: the break period was
	// measured against a clock this process does not share, and a
	// half-broken lease nobody can finish breaking is worse than one
	// that simply expires.
	out.BreakAt = time.Time{}
	probation := int(LeaseProbation / time.Second)
	if out.Duration < 0 || out.Duration > probation {
		out.Duration = probation
	}
	return &out
}
