package aws

import (
	"net/http"
	"strings"
	"time"
)

// Conditions on a write. `If-None-Match: *` writes only a key that is not
// there, and `If-Match` only over the version the caller last saw. They are
// how two writers avoid losing each other's work, so the check and the write
// are one step under the store's lock, and an ignored condition is data loss
// that answers 200.
//
// docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes.html and
// conditional-deletes.html, read 2026-12-13.

// precondition is asked about the current object, nil when there is none or a
// delete marker hides it, and answers why the write may not happen.
type precondition func(current *objectInfo) *apiError

func preconditionFailed(which string) *apiError {
	return &apiError{Status: 412, Code: "PreconditionFailed",
		Message: "At least one of the pre-conditions you specified did not hold (" + which + ")"}
}

func sameETag(a, b string) bool { return strings.Trim(a, `" `) == strings.Trim(b, `" `) }

// writeCondition reads the headers of a PUT, a copy or a completed upload.
func writeCondition(r *http.Request) (precondition, *apiError) {
	match, none := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
	if none != "" && none != "*" {
		return nil, errorf(400, "NotImplemented", "If-None-Match on a write takes only *")
	}
	if match == "" && none == "" {
		return nil, nil
	}
	return func(current *objectInfo) *apiError {
		if none != "" && current != nil {
			return preconditionFailed("If-None-Match")
		}
		return matchETag(match, current)
	}, nil
}

// deleteCondition is If-Match alone, where * is any object at all. An object
// that is not there fails * with a 412 and an ETag with a 404.
func deleteCondition(etag string) precondition {
	if etag == "" {
		return nil
	}
	return func(current *objectInfo) *apiError {
		if etag == "*" && current == nil {
			return preconditionFailed("If-Match")
		}
		return matchETag(etag, current)
	}
}

func matchETag(etag string, current *objectInfo) *apiError {
	switch {
	case etag == "":
		return nil
	case current == nil:
		return &apiError{Status: 404, Code: "NoSuchKey", Message: "The specified key does not exist."}
	case etag != "*" && !sameETag(etag, current.ETag):
		return preconditionFailed("If-Match")
	}
	return nil
}

// sourceCondition is the four x-amz-copy-source-if-* headers.
func sourceCondition(r *http.Request, src objectInfo) *apiError {
	if header, _ := failedCondition(r, "x-amz-copy-source-", src); header != "" {
		return preconditionFailed(header)
	}
	return nil
}

// failedCondition is the first of four conditions, on an object's ETag and on
// when it was written, that does not hold. An ETag decides alone when a date
// is beside it, as the GetObject and CopyObject pages have it. unchanged says
// that the caller already has what it asks for, which a read answers with 304.
func failedCondition(r *http.Request, prefix string, info objectInfo) (header string, unchanged bool) {
	etag := func(name string) (sent, matches bool) {
		v := r.Header.Get(prefix + name)
		for _, one := range strings.Split(v, ",") {
			matches = matches || strings.TrimSpace(one) == "*" || sameETag(one, info.ETag)
		}
		return v != "", matches
	}
	// An HTTP date has whole seconds, and an object's time has more.
	written := info.LastModified.Truncate(time.Second)
	date := func(name string) (time.Time, bool) {
		t, err := http.ParseTime(r.Header.Get(prefix + name))
		return t, err == nil
	}
	if sent, matches := etag("If-Match"); sent {
		if !matches {
			return prefix + "If-Match", false
		}
	} else if t, ok := date("If-Unmodified-Since"); ok && written.After(t) {
		return prefix + "If-Unmodified-Since", false
	}
	if sent, matches := etag("If-None-Match"); sent {
		if matches {
			return prefix + "If-None-Match", true
		}
	} else if t, ok := date("If-Modified-Since"); ok && !written.After(t) {
		return prefix + "If-Modified-Since", true
	}
	return "", false
}
