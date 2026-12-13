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

// sourceCondition is the four x-amz-copy-source-if-* headers. An ETag
// condition decides alone when a date one is beside it, as the CopyObject
// page has it.
func sourceCondition(r *http.Request, src objectInfo) *apiError {
	get := func(name string) string { return r.Header.Get("x-amz-copy-source-if-" + name) }
	date := func(name string) (time.Time, bool) {
		t, err := http.ParseTime(get(name))
		return t, err == nil
	}
	if etag := get("match"); etag != "" {
		if !sameETag(etag, src.ETag) {
			return preconditionFailed("x-amz-copy-source-If-Match")
		}
	} else if t, ok := date("unmodified-since"); ok && src.LastModified.After(t) {
		return preconditionFailed("x-amz-copy-source-If-Unmodified-Since")
	}
	if etag := get("none-match"); etag != "" {
		if sameETag(etag, src.ETag) {
			return preconditionFailed("x-amz-copy-source-If-None-Match")
		}
	} else if t, ok := date("modified-since"); ok && !src.LastModified.After(t) {
		return preconditionFailed("x-amz-copy-source-If-Modified-Since")
	}
	return nil
}
