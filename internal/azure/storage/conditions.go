package storage

import (
	"net/http"
	"strconv"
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
// rather than refused.
//
// This file also holds the two other condition families, added
// 2026-12-15, each measured ignored first: the x-ms-source-if-*
// conditions on a copy's SOURCE, and a page blob's sequence-number
// conditions. Still out of scope: x-ms-if-tags, which is REFUSED by name
// rather than ignored (tags.go) because evaluating it needs a
// TagsPredicate parser; container-level conditions; and the conditions on
// lease and on snapshot reads. Snapshot Blob's four ARE decided now --
// Microsoft's conditional-headers page lists all four for it -- while Set
// Blob Tier and Set Blob Tags are not, because that same page lists only
// x-ms-if-tags for the first and only the x-ms-blob-if-* spellings, from
// version 2025-11-05, for the second.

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

// --- source conditions, on a copy ------------------------------------------

// sourceConditionsHold decides the four x-ms-source-if-* headers against
// the COPY SOURCE. It answers 412 itself and returns false when the
// request must stop.
//
// Measured on 2026-12-15 with azure-storage-blob 12.31.1: a copy with a
// wrong source_etag and IfNotModified, and one with a
// source_if_modified_since of 2030, both COPIED. The client had asked for
// the copy only if the source was in a particular state, and the copy
// happened regardless.
//
// Microsoft's conditional-headers page, read 2026-12-15, lists
// x-ms-source-if-modified-since, x-ms-source-if-unmodified-since,
// x-ms-source-if-match and x-ms-source-if-none-match for Copy Blob, each
// returning "Precondition Failed (412 (Precondition Failed))" when unmet.
// Every failure is 412 -- there is no 304 here, because a copy is a write
// however the source is being read.
//
// The source and the destination are judged SEPARATELY, which is the
// whole reason there are two sets of headers: the destination's own
// If-Match governs whether the copy may overwrite what is there, and the
// source's governs whether the bytes may be taken. Judging either against
// the wrong blob is invisible to a test whose two blobs share an ETag.
func sourceConditionsHold(w http.ResponseWriter, r *http.Request, src *Blob) bool {
	h := r.Header
	ifMatch, ifNone := h.Get("x-ms-source-if-match"), h.Get("x-ms-source-if-none-match")
	ifMod := httpDate(h.Get("x-ms-source-if-modified-since"))
	ifUnmod := httpDate(h.Get("x-ms-source-if-unmodified-since"))
	if ifMatch == "" && ifNone == "" && ifMod.IsZero() && ifUnmod.IsZero() {
		return true
	}
	var etag string
	var modified time.Time
	if src != nil {
		etag = src.ETag
		modified = src.Modified.UTC().Truncate(time.Second)
	}
	fail := func(which string) bool {
		WriteError(w, 412, "ConditionNotMet",
			"The condition specified using the "+which+" HTTP header is not met.")
		return false
	}
	if ifMatch != "" && (src == nil || !etagListed(ifMatch, etag)) {
		return fail("x-ms-source-if-match")
	}
	if ifNone != "" && src != nil && etagListed(ifNone, etag) {
		return fail("x-ms-source-if-none-match")
	}
	if !ifUnmod.IsZero() && src != nil && modified.After(ifUnmod) {
		return fail("x-ms-source-if-unmodified-since")
	}
	if !ifMod.IsZero() && src != nil && !modified.After(ifMod) {
		return fail("x-ms-source-if-modified-since")
	}
	return true
}

// --- page sequence-number conditions ---------------------------------------

// sequenceConditionsHold decides x-ms-if-sequence-number-le, -lt and -eq
// against a page blob's own counter. It answers itself and returns false
// when the request must stop.
//
// Measured on 2026-12-15: all three were ignored, so a page write asked
// for "only if the sequence number is below 0" went through on a blob
// whose number was 0.
//
// Microsoft's Put Page page, read 2026-12-15, gives one error for all
// three: "it fails with the SequenceNumberConditionNotMet error (HTTP
// status code 412 - Precondition Failed)".
//
// A value that is not a number is REFUSED rather than read as zero, which
// would make the condition hold or fail by accident -- the
// FilterExpression rule on a number, as a presigned URL's unreadable
// expiry already needed.
func sequenceConditionsHold(w http.ResponseWriter, r *http.Request, b *Blob) bool {
	var have int64
	if b != nil {
		have = b.SequenceNumber
	}
	for _, tc := range []struct {
		header string
		ok     func(want int64) bool
	}{
		{"x-ms-if-sequence-number-le", func(want int64) bool { return have <= want }},
		{"x-ms-if-sequence-number-lt", func(want int64) bool { return have < want }},
		{"x-ms-if-sequence-number-eq", func(want int64) bool { return have == want }},
	} {
		raw := r.Header.Get(tc.header)
		if raw == "" {
			continue
		}
		want, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			WriteError(w, 400, "InvalidHeaderValue",
				tc.header+" "+raw+" is not a sequence number.")
			return false
		}
		if !tc.ok(want) {
			WriteError(w, 412, "SequenceNumberConditionNotMet",
				"The sequence number condition specified using the "+tc.header+
					" HTTP header is not met: the blob's sequence number is "+
					strconv.FormatInt(have, 10)+".")
			return false
		}
	}
	return true
}
