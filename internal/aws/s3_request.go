package aws

import (
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// What a request on an object's path is asking for.
//
// Authorization and the handler both ask here, so a request cannot be judged
// as one operation and served as another.
//
// **A write that is not recognised is refused by name, never taken for an
// upload or a delete.** The operations on an object differ only in a query
// parameter, and until 2026-12-13 one Nimbus did not know was ignored:
// `aws s3api put-object-tagging` replaced the object with the tag XML, and
// `delete-object-tagging` deleted it, both answering success.

type s3Op string

const (
	opPutObject       s3Op = "PutObject"
	opCopyObject      s3Op = "CopyObject"
	opGetObject       s3Op = "GetObject"
	opDeleteObject    s3Op = "DeleteObject"
	opCreateMultipart s3Op = "CreateMultipartUpload"
	opUploadPart      s3Op = "UploadPart"
	opUploadPartCopy  s3Op = "UploadPartCopy"
	opCompleteUpload  s3Op = "CompleteMultipartUpload"
	opAbortUpload     s3Op = "AbortMultipartUpload"
	opListParts       s3Op = "ListParts"
	opGetTagging      s3Op = "GetObjectTagging"
	opPutTagging      s3Op = "PutObjectTagging"
	opDeleteTagging   s3Op = "DeleteObjectTagging"
	opGetACL          s3Op = "GetObjectAcl"
	opPutACL          s3Op = "PutObjectAcl"
	opGetAttributes   s3Op = "GetObjectAttributes"
	opGetRetention    s3Op = "GetObjectRetention"
	opPutRetention    s3Op = "PutObjectRetention"
	opGetLegalHold    s3Op = "GetObjectLegalHold"
	opPutLegalHold    s3Op = "PutObjectLegalHold"
)

// s3ObjectOps is every operation served on an object, by method and then by
// the parameters that name it. The parameters beside those are ones the
// operation accepts; any other refuses a write.
var s3ObjectOps = []struct {
	method   string
	named    []string // all must be there
	op       s3Op
	copied   s3Op // with x-amz-copy-source, if that is an operation too
	accepted []string
}{
	{http.MethodPost, []string{"uploads"}, opCreateMultipart, "", nil},
	{http.MethodPut, []string{"partNumber", "uploadId"}, opUploadPart, opUploadPartCopy, nil},
	{http.MethodPost, []string{"uploadId"}, opCompleteUpload, "", nil},
	{http.MethodDelete, []string{"uploadId"}, opAbortUpload, "", nil},
	{http.MethodGet, []string{"uploadId"}, opListParts, "", []string{"max-parts", "part-number-marker", "encoding-type"}},
	{http.MethodGet, []string{"tagging"}, opGetTagging, "", []string{"versionId"}},
	{http.MethodPut, []string{"tagging"}, opPutTagging, "", []string{"versionId"}},
	{http.MethodDelete, []string{"tagging"}, opDeleteTagging, "", []string{"versionId"}},
	{http.MethodGet, []string{"acl"}, opGetACL, "", []string{"versionId"}},
	{http.MethodPut, []string{"acl"}, opPutACL, "", []string{"versionId"}},
	{http.MethodGet, []string{"attributes"}, opGetAttributes, "", []string{"versionId"}},
	{http.MethodGet, []string{"retention"}, opGetRetention, "", []string{"versionId"}},
	{http.MethodPut, []string{"retention"}, opPutRetention, "", []string{"versionId"}},
	{http.MethodGet, []string{"legal-hold"}, opGetLegalHold, "", []string{"versionId"}},
	{http.MethodPut, []string{"legal-hold"}, opPutLegalHold, "", []string{"versionId"}},
	{http.MethodPut, nil, opPutObject, opCopyObject, nil},
	{http.MethodDelete, nil, opDeleteObject, "", []string{"versionId"}},
	{http.MethodGet, nil, opGetObject, "", nil},
	{http.MethodHead, nil, opGetObject, "", nil},
}

// s3ObjectSubResources are the names in S3's API that ask something other than
// "send me the object". A read of one is refused, or the client is handed the
// object's bytes as an answer about it. Any other unknown parameter on a read
// changes nothing and is ignored.
var s3ObjectSubResources = map[string]bool{
	"tagging": true, "acl": true, "attributes": true, "legal-hold": true,
	"retention": true, "torrent": true, "restore": true, "select": true,
	"renameObject": true, "encryption": true, "annotation": true,
	"annotations": true, "uploads": true,
}

// objectOp names the operation, or the reason it is refused.
func objectOp(r *http.Request) (s3Op, *apiError) {
	q := r.URL.Query()
	if v, sent := q["versionId"]; sent && v[0] == "" {
		// Taken for no version at all, a delete would remove the current one.
		return "", errorf(400, "InvalidArgument", "Version id cannot be the empty string")
	}
	_, copying := r.Header["X-Amz-Copy-Source"]
	for _, o := range s3ObjectOps {
		if o.method != r.Method || !hasAll(q, o.named) {
			continue
		}
		if o.op == opGetObject {
			for _, name := range paramNames(q) {
				if s3ObjectSubResources[name] {
					return "", notServed(r, name)
				}
			}
			return opGetObject, nil
		}
		if name := unexpectedParam(q, append(o.accepted, o.named...)); name != "" {
			return "", notServed(r, name)
		}
		if o.copied != "" && copying {
			return o.copied, nil
		}
		return o.op, nil
	}
	if name := unexpectedParam(q, nil); name != "" {
		return "", notServed(r, name)
	}
	return "", errorf(405, "MethodNotAllowed", "%s on an object", r.Method)
}

func notServed(r *http.Request, param string) *apiError {
	return &apiError{Status: 400, Code: "NotImplemented", Resource: r.URL.Path,
		Message: "Nimbus does not serve " + r.Method + " with ?" + param + " here; nothing was changed"}
}

// unexpectedParam is the first query parameter that is neither accepted nor
// part of how any request may be signed or labelled.
func unexpectedParam(q url.Values, accepted []string) string {
	for _, name := range paramNames(q) {
		ok := false
		for _, a := range accepted {
			ok = ok || a == name
		}
		lower := strings.ToLower(name)
		switch {
		case ok, strings.HasPrefix(lower, "x-amz-"):
		case name == "x-id": // the operation's name, from the newer SDKs
		case name == "AWSAccessKeyId", name == "Signature", name == "Expires": // a SigV2 URL
		default:
			return name
		}
	}
	return ""
}

func hasAll(q url.Values, names []string) bool {
	for _, n := range names {
		if _, ok := q[n]; !ok {
			return false
		}
	}
	return true
}

func paramNames(q url.Values) []string {
	out := make([]string, 0, len(q))
	for k := range q {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// refusedHeader is a header that asks a write for something Nimbus cannot do,
// and that would lose or expose data if it were ignored.
func refusedHeader(r *http.Request) *apiError {
	h := r.Header
	switch {
	case h.Get("x-amz-write-offset-bytes") != "":
		// Appending. Taken for an upload, it would replace the object.
		return errorf(400, "NotImplemented",
			"x-amz-write-offset-bytes appends to an object in a directory bucket, which Nimbus does not have")
	case h.Get("x-amz-server-side-encryption-customer-algorithm") != "":
		return errorf(501, "NotImplemented", "Nimbus encrypts nothing, so a customer's own key is refused: "+
			"the object could be read without it")
	}
	for name := range h {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-amz-if-match-") {
			return errorf(400, "NotImplemented", "Nimbus does not serve the header %s", lower)
		}
	}
	return nil
}
