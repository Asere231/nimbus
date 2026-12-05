package storage

import (
	"net/http"
	"strings"
	"time"
)

// The four HTTP conditional headers on blob operations.
//
// Microsoft's rules ("Specifying conditional headers for Blob service
// operations"), which is what this implements:
//
//   - On a READ (GET or HEAD), a failed If-None-Match or If-Modified-Since
//     is 304 Not Modified, and a failed If-Match or If-Unmodified-Since is
//     412. The conditions combine as
//     If-Match && If-Unmodified-Since && (If-None-Match || If-Modified-Since).
//   - On a WRITE (PUT or DELETE) every failure is 412. If-None-Match takes
//     precedence over If-Modified-Since, and If-Match over
//     If-Unmodified-Since, when both of a pair are sent.
//   - If-None-Match: * means "only if it does not exist", which is how
//     upload_blob(overwrite=False) refuses to overwrite.
//
// The error code is ConditionNotMet. azure-storage-blob 12.31.1 maps it to
// ResourceModifiedError, and its upload helper rewrites it to
// BlobAlreadyExists for an If-None-Match: * upload, so the SDK depends on
// exactly this code.
//
// Two divergences, both Nimbus's choice: Azure refuses with 400 a write that
// combines conditions outside the two pairs above, or names more than one
// ETag; Nimbus evaluates them all instead. And a date that does not parse is
// IGNORED, as RFC 9110 requires of If-Modified-Since and If-Unmodified-Since,
// rather than refused. Out of scope here: x-ms-if-tags, the
// x-ms-source-if-* conditions on a copy's source, page sequence-number
// conditions, container-level conditions, and the conditions on lease,
// snapshot and snapshot reads.

// conditionsHold decides the four conditional headers against b, which may
// be nil for a write that creates. It answers 304 or 412 itself and returns
// false when the request must stop.
func conditionsHold(w http.ResponseWriter, r *http.Request, b *Blob) bool {
	h := r.Header
	ifMatch, ifNone := h.Get("If-Match"), h.Get("If-None-Match")
	ifMod, ifUnmod := httpDate(h.Get("If-Modified-Since")), httpDate(h.Get("If-Unmodified-Since"))
	if ifMatch == "" && ifNone == "" && ifMod.IsZero() && ifUnmod.IsZero() {
		return true
	}
	read := r.Method == http.MethodGet || r.Method == http.MethodHead

	var etag string
	var modified time.Time
	if b != nil {
		etag = b.ETag
		// Last-Modified travels with whole-second resolution, so that is
		// the resolution a client's date can be compared at.
		modified = b.Modified.UTC().Truncate(time.Second)
	}

	if !read {
		// The two precedence rules for writes.
		if ifMatch != "" {
			ifUnmod = time.Time{}
		}
		if ifNone != "" {
			ifMod = time.Time{}
		}
	}

	// If-Match and If-Unmodified-Since: 412 on either side of a read or a
	// write. With no blob there is no ETag to match, so If-Match fails
	// (RFC 9110), and a date says nothing about a blob that is not there.
	if ifMatch != "" && (b == nil || !etagListed(ifMatch, etag)) {
		return conditionFailed(w, 412, b)
	}
	if !ifUnmod.IsZero() && b != nil && modified.After(ifUnmod) {
		return conditionFailed(w, 412, b)
	}

	noneHolds := ifNone == "" || b == nil || !etagListed(ifNone, etag)
	modHolds := ifMod.IsZero() || b == nil || modified.After(ifMod)
	if read {
		// (If-None-Match || If-Modified-Since), each counting only if sent.
		switch {
		case ifNone != "" && !ifMod.IsZero():
			if !noneHolds && !modHolds {
				return conditionFailed(w, 304, b)
			}
		case !noneHolds || !modHolds:
			return conditionFailed(w, 304, b)
		}
		return true
	}
	if !noneHolds || !modHolds {
		return conditionFailed(w, 412, b)
	}
	return true
}

// etagListed reports whether a conditional header's list names etag: "*",
// or any of its comma-separated values with or without quotes. Microsoft
// ORs several If-Match values and ANDs several If-None-Match values, which
// is the same thing as asking this question once.
func etagListed(header, etag string) bool {
	want := strings.Trim(etag, `"`)
	for _, v := range strings.Split(header, ",") {
		v = strings.TrimSpace(v)
		if v == "*" || strings.Trim(v, `"`) == want {
			return true
		}
	}
	return false
}

// httpDate parses an HTTP date, answering the zero time for one that is
// absent or unreadable.
func httpDate(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, err := http.ParseTime(v)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func conditionFailed(w http.ResponseWriter, status int, b *Blob) bool {
	if status == http.StatusNotModified {
		// A 304 carries no body, and the validators the client compares.
		w.Header().Set("ETag", b.ETag)
		w.Header().Set("Last-Modified", httpTime(b.Modified))
		setCommonHeaders(w)
		w.WriteHeader(status)
		return false
	}
	WriteError(w, http.StatusPreconditionFailed, "ConditionNotMet",
		"The condition specified using HTTP conditional header(s) is not met.")
	return false
}
