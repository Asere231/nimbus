package storage

import (
	"net/http"
	"strconv"
	"time"
)

// Leases on files and on shares.
//
// They are blob leases with three differences. A FILE's lease is always
// infinite, so there is nothing to renew. A broken lease stays visible as
// `broken` until somebody takes a new one. And each refusal has a code naming
// the kind of thing that is leased, which the file service's own error list
// gives (read 2026-12-19).

// heldThing is a file or a share, as a lease sees it.
type heldThing struct {
	lease    **Lease
	kind     string // "File" or "FileShare", as the codes spell it
	what     string
	infinite bool
	etag     string
	modified time.Time
}

func (n *node) held() heldThing {
	return heldThing{&n.Lease, "File", "file", true, n.ETag, n.Modified}
}

func (s *Share) held() heldThing {
	return heldThing{&s.Lease, "FileShare", "file share", false, s.ETag, s.Modified}
}

// checkLease judges the lease id an operation carries, or should.
//
// A change of something leased needs its id. An id sent for something with no
// lease, or another's id, is refused even on a read, because the header asks
// for the operation only if that lease is held. Microsoft's lease tables answer
// 409 for another's id and its error list 412; the list names the code, so it
// is followed.
func checkLease(w http.ResponseWriter, id string, x heldThing, change bool) bool {
	l, now := *x.lease, time.Now().UTC()
	fail := func(code, msg string) bool {
		WriteError(w, http.StatusPreconditionFailed, code+"With"+x.kind+"Operation", msg)
		return false
	}
	switch {
	case id == "" && l.held(now) && change:
		return fail("LeaseIdMissing", "There's currently a lease on the "+x.what+" and no lease ID was specified in the request.")
	case id == "":
		return true
	case l == nil:
		return fail("LeaseNotPresent", "There's currently no lease on the "+x.what+".")
	case l.ID != id:
		return fail("LeaseIdMismatch", "The lease ID specified didn't match the lease ID for the "+x.what+".")
	case !l.held(now):
		return fail("LeaseLost", "A lease ID was specified, but the lease for the "+x.what+" has expired or is released.")
	}
	return true
}

// leaseAction is Lease File and Lease Share. changed says the lease is another
// now, so the caller saves it; on a refusal the answer is already written.
func leaseAction(w http.ResponseWriter, r *http.Request, x heldThing) (changed bool) {
	now := time.Now().UTC()
	l := *x.lease
	action, id := r.Header.Get("x-ms-lease-action"), r.Header.Get("x-ms-lease-id")
	proposed := r.Header.Get("x-ms-proposed-lease-id")
	conflict := func(code, msg string) bool {
		WriteError(w, http.StatusConflict, code, msg)
		return false
	}
	bad := func(msg string) bool {
		WriteError(w, 400, "InvalidHeaderValue", msg)
		return false
	}
	answer := func(status int, l *Lease, id string) bool {
		*x.lease = l
		if id != "" {
			w.Header().Set("x-ms-lease-id", id)
		}
		w.Header().Set("ETag", x.etag)
		w.Header().Set("Last-Modified", httpTime(x.modified))
		setCommonHeaders(w)
		w.WriteHeader(status)
		return true
	}
	breaking := l.held(now) && !l.BreakAt.IsZero()

	if action == "acquire" {
		raw := r.Header.Get("x-ms-lease-duration")
		secs, err := strconv.Atoi(raw)
		if x.infinite && (err != nil || secs != -1) {
			return bad("x-ms-lease-duration must be -1: a lease on a file never expires.")
		}
		if err != nil || (secs != -1 && (secs < 15 || secs > 60)) {
			return bad("x-ms-lease-duration must be -1, or 15 to 60 seconds; got " + strconv.Quote(raw) + ".")
		}
		if l.held(now) && (breaking || proposed == "" || proposed != l.ID) {
			return conflict("LeaseAlreadyPresent", "There is already a lease present.")
		}
		if proposed == "" {
			proposed = newLeaseID()
		}
		return answer(201, &Lease{ID: proposed, Duration: secs, Acquired: now}, proposed)
	}

	if l == nil {
		return conflict("LeaseNotPresentWith"+x.kind+"LeaseOperation", "There's currently no lease on the "+x.what+".")
	}
	if action == "break" {
		if !l.held(now) { // broken and expired leases break again, to nothing
			gone := *l
			gone.BreakAt = now.Add(-time.Nanosecond)
			w.Header().Set("x-ms-lease-time", "0")
			return answer(202, &gone, "")
		}
		// Without a period, a lease that would expire runs out its time.
		left := 0
		if l.Duration > 0 {
			left = int(l.Acquired.Add(time.Duration(l.Duration)*time.Second).Sub(now)/time.Second) + 1
		}
		if breaking {
			left = int(l.BreakAt.Sub(now)/time.Second) + 1
		}
		if raw := r.Header.Get("x-ms-lease-break-period"); raw != "" && !x.infinite {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 || n > 60 {
				return bad("x-ms-lease-break-period must be 0 to 60 seconds; got " + strconv.Quote(raw) + ".")
			}
			if n < left || (l.Duration < 0 && !breaking) {
				left = n
			}
		}
		broken := *l
		broken.BreakAt = now.Add(time.Duration(left) * time.Second)
		if left == 0 {
			broken.BreakAt = now.Add(-time.Nanosecond)
		}
		w.Header().Set("x-ms-lease-time", strconv.Itoa(left))
		return answer(202, &broken, "")
	}

	if id == "" {
		WriteError(w, 400, "MissingRequiredHeader", "x-ms-lease-id is required to "+action+" a lease.")
		return false
	}
	if id != l.ID && !(action == "change" && l.held(now) && proposed == l.ID) {
		return conflict("LeaseIdMismatchWith"+x.kind+"LeaseOperation",
			"The lease ID specified didn't match the lease ID for the "+x.what+".")
	}
	next := *l
	switch {
	case action == "release":
		return answer(200, nil, "")
	case action == "change" && proposed == "":
		WriteError(w, 400, "MissingRequiredHeader", "x-ms-proposed-lease-id is required to change a lease.")
		return false
	case action == "change" && (!l.held(now) || breaking), action == "renew" && (breaking || leaseState(l, now) == "broken"):
		return conflict("LeaseNotPresentWith"+x.kind+"LeaseOperation",
			"The lease on the "+x.what+" is "+leaseState(l, now)+", so it can only be taken anew.")
	case action == "change":
		next.ID = proposed
		return answer(200, &next, proposed)
	case action == "renew" && !x.infinite:
		next.Acquired = now
		return answer(200, &next, next.ID)
	}
	return bad("x-ms-lease-action " + strconv.Quote(action) + " is not an action on a " + x.what + " lease.")
}
