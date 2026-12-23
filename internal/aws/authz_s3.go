package aws

import (
	"net/http"
	"strings"
)

// Which permission an S3 request needs.
//
// S3 is the one service where the path and the query string say everything,
// which is why it is also the one service whose body is never buffered.
// The mapping is mechanical but not derivable: AWS's action names are
// inconsistent in a way no rule captures. Most sub-resources become
// `s3:GetBucketX`, but `?lifecycle` is `s3:GetLifecycleConfiguration` with
// no "Bucket" in it, `?replication`, `?encryption` and `?accelerate` are
// the same, and `?cors` capitalises as `CORS`. So they are tabulated, and
// a sub-resource missing from the table refuses rather than being guessed
// at -- the same choice as an unmapped action anywhere else.

// s3BucketSubResourceActions maps a bucket sub-resource to the part of the
// action name that follows Get/Put/Delete.
var s3BucketSubResourceActions = map[string]string{
	"versioning":          "BucketVersioning",
	"tagging":             "BucketTagging",
	"policy":              "BucketPolicy",
	"policyStatus":        "BucketPolicyStatus",
	"acl":                 "BucketAcl",
	"cors":                "BucketCORS",
	"website":             "BucketWebsite",
	"logging":             "BucketLogging",
	"notification":        "BucketNotification",
	"requestPayment":      "BucketRequestPayment",
	"publicAccessBlock":   "BucketPublicAccessBlock",
	"ownershipControls":   "BucketOwnershipControls",
	"location":            "BucketLocation",
	"object-lock":         "BucketObjectLockConfiguration",
	"lifecycle":           "LifecycleConfiguration",
	"encryption":          "EncryptionConfiguration",
	"replication":         "ReplicationConfiguration",
	"accelerate":          "AccelerateConfiguration",
	"intelligent-tiering": "IntelligentTieringConfiguration",
	"analytics":           "AnalyticsConfiguration",
	"inventory":           "InventoryConfiguration",
	"metrics":             "MetricsConfiguration",
}

// s3DeleteSubResource is the verb of the permission a DELETE of a bucket's
// sub-resource needs, from the Operations each action lists in AWS's service
// reference (servicereference.us-east-1.amazonaws.com/v1/s3, read
// 2026-12-12). One that is missing has no DELETE in S3's API.
var s3DeleteSubResource = map[string]string{
	"policy": "Delete", "website": "Delete",
	"tagging": "Put", "cors": "Put", "publicAccessBlock": "Put",
	"ownershipControls": "Put", "lifecycle": "Put", "encryption": "Put",
	"replication": "Put", "intelligent-tiering": "Put", "analytics": "Put",
	"inventory": "Put", "metrics": "Put",
}

// s3Target names the action and resource for an S3 request. The routing
// here deliberately mirrors serveS3/serveBucket/serveObject: if the two
// ever disagree, a request is authorized as one thing and served as
// another.
func (s *Server) s3Target(r *http.Request) (target, bool) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	name, key, _ := strings.Cut(path, "/")

	switch {
	case name == "":
		// The service root: listing the account's buckets. Its resource
		// is every bucket, which AWS writes as plain "*".
		if r.Method == http.MethodGet {
			return target{Action: "s3:ListAllMyBuckets", Resource: "*"}, true
		}
		return target{}, false
	case key == "":
		return s3BucketTarget(r, name)
	default:
		return s3ObjectTarget(r, name, key)
	}
}

func s3BucketTarget(r *http.Request, name string) (target, bool) {
	arn := bucketARN(name)
	sub := subResource(r)

	if sub == "" {
		switch r.Method {
		case http.MethodPut:
			// What the create sets beside the bucket needs its own permission
			// (API_CreateBucket.html, read 2026-12-23).
			t := target{Action: "s3:CreateBucket", Resource: arn}
			if asksForACL(r.Header) {
				t.Also = append(t.Also, permission{"s3:PutBucketAcl", arn})
			}
			if strings.EqualFold(r.Header.Get("x-amz-bucket-object-lock-enabled"), "true") {
				t.Also = append(t.Also, permission{"s3:PutBucketObjectLockConfiguration", arn}, permission{"s3:PutBucketVersioning", arn})
			}
			if r.Header.Get("x-amz-object-ownership") != "" {
				t.Also = append(t.Also, permission{"s3:PutBucketOwnershipControls", arn})
			}
			return t, true
		case http.MethodDelete:
			return target{Action: "s3:DeleteBucket", Resource: arn}, true
		case http.MethodGet, http.MethodHead:
			// Listing a bucket's objects, and HEAD to find out whether it
			// exists at all. Both are s3:ListBucket in IAM, whose resource
			// is the BUCKET rather than its objects -- the distinction
			// that makes "list the bucket but read nothing in it"
			// expressible.
			return target{Action: "s3:ListBucket", Resource: arn}, true
		}
		return target{}, false
	}

	// Three sub-resources are not configuration at all, and each is one
	// method only.
	switch sub {
	case "versions":
		return target{Action: "s3:ListBucketVersions", Resource: arn}, r.Method == http.MethodGet
	case "uploads":
		return target{Action: "s3:ListBucketMultipartUploads", Resource: arn}, r.Method == http.MethodGet
	case "delete":
		// POST ?delete is a bulk object delete, so its resource is the
		// objects rather than the bucket.
		//
		// s3:DeleteObject even when the body names version ids, where real
		// AWS would also want s3:DeleteObjectVersion: S3's bodies are
		// deliberately not buffered for the check (they are the large
		// ones), so the classifier cannot see them. Widening rather than
		// narrowing is the direction a client cannot be hurt by -- the same
		// choice as ignoring an unknown describe filter.
		return target{Action: "s3:DeleteObject", Resource: arn + "/*"}, r.Method == http.MethodPost
	}

	suffix, known := s3BucketSubResourceActions[sub]
	if !known {
		return target{}, false
	}
	switch r.Method {
	case http.MethodDelete:
		// Removing a configuration is the PUT's permission for all but
		// the policy and the website, and for some there is no such call.
		verb, ok := s3DeleteSubResource[sub]
		return target{Action: "s3:" + verb + suffix, Resource: arn}, ok
	case http.MethodPut, http.MethodPost:
		if sub == "location" || sub == "policyStatus" {
			return target{}, false // read only, so there is no permission
		}
	}
	verb, ok := s3Verb(r.Method)
	if !ok {
		return target{}, false
	}
	return target{Action: "s3:" + verb + suffix, Resource: arn}, true
}

// s3ObjectActions is the permission each operation needs on the object. There
// is no s3:UploadPart: every step of a multipart upload that writes is
// s3:PutObject. With "%s", a request naming a versionId needs a DIFFERENT
// permission: s3:GetObject reads the current version and s3:GetObjectVersion
// reaches into the history, which is what versioning exists to make a choice.
// There is no PutObjectVersion -- a write of bytes never names a version.
var s3ObjectActions = map[s3Op]string{
	opPutObject: "s3:PutObject", opCopyObject: "s3:PutObject",
	opCreateMultipart: "s3:PutObject", opUploadPart: "s3:PutObject",
	opUploadPartCopy: "s3:PutObject", opCompleteUpload: "s3:PutObject",
	opAbortUpload: "s3:AbortMultipartUpload", opListParts: "s3:ListMultipartUploadParts",
	opGetObject: "s3:GetObject%s", opDeleteObject: "s3:DeleteObject%s",
	opGetTagging: "s3:GetObject%sTagging", opPutTagging: "s3:PutObject%sTagging",
	opDeleteTagging: "s3:DeleteObject%sTagging",
	opGetACL:        "s3:GetObject%sAcl", opPutACL: "s3:PutObject%sAcl",
	opGetAttributes: "s3:GetObject%sAttributes",
	opGetRetention:  "s3:GetObjectRetention", opPutRetention: "s3:PutObjectRetention",
	opGetLegalHold: "s3:GetObjectLegalHold", opPutLegalHold: "s3:PutObjectLegalHold",
}

func s3ObjectTarget(r *http.Request, name, key string) (target, bool) {
	op, aerr := objectOp(r)
	if aerr != nil {
		return target{}, false
	}
	arn := bucketARN(name) + "/" + key
	versioned := func(action, versionID string) string {
		if versionID != "" {
			versionID = "Version"
		}
		return strings.Replace(action, "%s", versionID, 1)
	}
	versionID := r.URL.Query().Get("versionId")
	t := target{Action: versioned(s3ObjectActions[op], versionID), Resource: arn}
	also := func(action, resource string) { t.Also = append(t.Also, permission{action, resource}) }

	// What the request's headers ask for beside the operation itself.
	ifMatch := r.Header.Get("If-Match")
	switch op {
	case opCopyObject, opUploadPartCopy:
		// Checked before anything says whether the source exists. One that
		// cannot be read is refused by the handler.
		if src, aerr := parseCopySource(r); aerr == nil {
			also(versioned("s3:GetObject%s", src.versionID), bucketARN(src.bucket)+"/"+src.key)
		}
	case opGetAttributes:
		also(versioned("s3:GetObject%s", versionID), arn)
	case opDeleteObject:
		// An ETag can be guessed at one request a time; "*" tells nothing.
		if ifMatch != "" && ifMatch != "*" {
			also("s3:GetObject", arn)
		}
	}
	switch op {
	case opPutObject, opCopyObject, opCreateMultipart:
		if asksForACL(r.Header) {
			also("s3:PutObjectAcl", arn)
		}
		if r.Header.Get("x-amz-object-lock-mode") != "" || r.Header.Get("x-amz-object-lock-retain-until-date") != "" {
			also("s3:PutObjectRetention", arn)
		}
		if r.Header.Get("x-amz-object-lock-legal-hold") != "" {
			also("s3:PutObjectLegalHold", arn)
		}
		if r.Header.Get("x-amz-tagging") != "" {
			also("s3:PutObjectTagging", arn)
		}
	}
	switch op {
	case opPutObject, opCopyObject, opCompleteUpload:
		if ifMatch != "" {
			also("s3:GetObject", arn)
		}
	}
	return t, true
}

func asksForACL(h http.Header) bool {
	for name := range grantHeaders {
		if h.Get(name) != "" {
			return true
		}
	}
	return h.Get("x-amz-acl") != ""
}

func s3Verb(method string) (string, bool) {
	switch method {
	case http.MethodGet, http.MethodHead:
		return "Get", true
	case http.MethodPut, http.MethodPost:
		return "Put", true
	case http.MethodDelete:
		return "Delete", true
	}
	return "", false
}
