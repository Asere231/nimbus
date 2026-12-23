package aws

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// S3, path-style.
//
// Path-style (`/bucket/key`) rather than virtual-hosted
// (`bucket.s3.amazonaws.com/key`) is why AWS needs no TLS here and no DNS
// work: there is no per-bucket hostname to put on a certificate. The
// provider is told with `s3_use_path_style = true` and the CLI with
// `addressing_style = path`.
//
// Unlike EC2, this is REST: the method and the path say what to do, and
// the sub-resource is a query parameter with no value -- `?versioning`,
// `?tagging`, `?policy`. A bucket's configuration is therefore not one
// document but a dozen, each with its own GET, PUT and DELETE.
//
// The lesson that shapes all of it, learned on Azure's Key Vault and
// repeated here: AFTER CREATING A BUCKET THE PROVIDER READS EVERY ONE OF
// THOSE SUB-RESOURCES. Each must answer the way AWS answers when nothing
// has been set -- which for most of them is a specific 404 code that the
// provider is written to tolerate. A 501, or the wrong code, fails the
// apply on a bucket that was created a moment ago.

const typeBucket = "AWS::S3::Bucket"

// bucket is the stored shape. The sub-configurations live on it because
// they belong to the bucket, even though each is read separately.
type bucket struct {
	Name         string             `json:"name"`
	ARN          string             `json:"arn"`
	Region       string             `json:"region"`
	CreationDate time.Time          `json:"creationDate"`
	Versioning   string             `json:"versioning,omitempty"` // "", Enabled, Suspended
	Tags         []tag              `json:"tags,omitempty"`
	Policy       string             `json:"policy,omitempty"`
	Encryption   *s3Encryption      `json:"encryption,omitempty"`
	PublicAccess *publicAccessBlock `json:"publicAccessBlock,omitempty"`
	Ownership    string             `json:"ownership,omitempty"`
	Lifecycle    []lifecycleRule    `json:"lifecycle,omitempty"`
	// LifecycleRaw is the rules exactly as the client sent them, echoed
	// back because the provider compares structs rather than parsing.
	LifecycleRaw string `json:"lifecycleRaw,omitempty"`
	// MFADelete is as it was sent, which is never Enabled.
	MFADelete string `json:"mfaDelete,omitempty"`
	// Documents are the parts kept as they were sent. See s3_config.go.
	Documents map[string]string `json:"documents,omitempty"`
	ACL       []aclGrant        `json:"acl,omitempty"`
	Lock      *bucketLock       `json:"lock,omitempty"`

	// Public and PublicReason are DERIVED in saveBucket by asking the
	// authorization evaluator what an anonymous caller may do here, and
	// exist for the visualizer's badge. They are stored, never sent: no
	// S3 response is built from this struct wholesale.
	Public       bool   `json:"public,omitempty"`
	PublicReason string `json:"publicReason,omitempty"`
}

type s3Encryption struct {
	Algorithm string `json:"algorithm"`
	KMSKeyID  string `json:"kmsKeyId,omitempty"`
	BucketKey *bool  `json:"bucketKey,omitempty"`
	// Blocked is BlockedEncryptionTypes. The one type it can block is a
	// customer's own key, which no upload here may use.
	Blocked []string `json:"blocked,omitempty"`
}

type publicAccessBlock struct {
	BlockPublicAcls       bool `json:"blockPublicAcls"`
	IgnorePublicAcls      bool `json:"ignorePublicAcls"`
	BlockPublicPolicy     bool `json:"blockPublicPolicy"`
	RestrictPublicBuckets bool `json:"restrictPublicBuckets"`
}

func bucketARN(name string) string { return "arn:aws:s3:::" + name }

func (s *Server) loadBucket(name string) (*bucket, *apiError) {
	res, err := s.store.Get(bucketARN(name))
	if err != nil || res.Type != typeBucket {
		return nil, &apiError{Status: 404, Code: "NoSuchBucket",
			Message: "The specified bucket does not exist", Resource: "/" + name}
	}
	var b bucket
	if err := json.Unmarshal(res.Body, &b); err != nil {
		return nil, errorf(500, "InternalError", "reading the bucket: %v", err)
	}
	return &b, nil
}

func (s *Server) saveBucket(b *bucket) *apiError {
	// Whether the bucket is public is DERIVED here, on the one path every
	// write goes through, so no handler can forget it -- the same
	// argument as the single authorization point. It is derived by the
	// evaluator rather than by reading the policy's JSON, so the badge
	// the visualizer draws cannot disagree with what an anonymous
	// request actually gets. It is not part of any S3 response: the wire
	// format is built from the fields, and `?policy` still returns
	// b.Policy byte for byte.
	b.Public, b.PublicReason = s.isPublicBucket(b)

	body, err := json.Marshal(b)
	if err != nil {
		return errorf(500, "InternalError", "storing the bucket: %v", err)
	}
	s.store.Put(&core.Resource{
		Cloud: "aws", ID: b.ARN, Type: typeBucket, Name: b.Name,
		ParentID: s.accountARN(), Location: b.Region, Backing: "real", Body: body,
	})
	return nil
}

// updateBucket applies a change to a bucket ATOMICALLY.
//
// A bucket's configuration is a dozen separate sub-resources, and
// Terraform applies independent resources CONCURRENTLY -- so
// `aws_s3_bucket_policy` and `aws_s3_bucket_public_access_block` on the
// same bucket really do arrive at once. Load-mutate-save re-reads the
// bucket and still loses: both handlers read the same copy and the
// second to write restores the first one's fields.
//
// Measured, not theorised: a CI assertion that set a policy and a public
// access block in one apply found the block gone, and a 20-run
// concurrency test fails on nearly every iteration without this. It is
// the lost update core.Store.Update exists for, which this file was not
// using -- and it has been here since bucket sub-resources were built,
// not something resource policies introduced.
func (s *Server) updateBucket(name string, change func(b *bucket) *apiError) *apiError {
	var failed *apiError
	err := s.store.Update(bucketARN(name), func(doc map[string]any) error {
		raw, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		var b bucket
		if err := json.Unmarshal(raw, &b); err != nil {
			return err
		}
		if failed = change(&b); failed != nil {
			return errBucketChangeRefused
		}
		// Derived here too, for the same reason saveBucket derives it:
		// this is now the path every configuration write goes through.
		b.Public, b.PublicReason = s.isPublicBucket(&b)

		out, err := json.Marshal(&b)
		if err != nil {
			return err
		}
		var next map[string]any
		if err := json.Unmarshal(out, &next); err != nil {
			return err
		}
		for k := range doc {
			delete(doc, k)
		}
		for k, v := range next {
			doc[k] = v
		}
		return nil
	})
	switch {
	case failed != nil:
		return failed
	case err != nil:
		return errorf(500, "InternalError", "updating the bucket: %v", err)
	}
	return nil
}

// errBucketChangeRefused aborts the update without reporting the store's
// own error: the caller's apiError is the one worth showing.
var errBucketChangeRefused = errors.New("the change was refused")

// serveS3 routes on the method, the path and which sub-resource query
// parameter is present.
func (s *Server) serveS3(w http.ResponseWriter, r *http.Request) string {
	path := strings.TrimPrefix(r.URL.Path, "/")
	name, key, _ := strings.Cut(path, "/")

	var aerr *apiError
	if b, missing := s.loadBucket(name); missing == nil {
		aerr = s.payer(r, b)
	}
	switch {
	case aerr != nil:
	case name == "":
		if r.Method != http.MethodGet {
			aerr = errorf(405, "MethodNotAllowed", "%s on the service root", r.Method)
			break
		}
		aerr = s.listBuckets(w)
	case key == "":
		aerr = s.serveBucket(w, r, name)
	default:
		aerr = s.serveObject(w, r, name, key)
	}

	if aerr != nil {
		writeError(w, "s3", aerr)
		// A sub-resource nobody has configured answers 404 BY DESIGN, and
		// the provider reads every one of them on each refresh. Without
		// saying so, a clean plan paints the activity feed red and trains
		// people to ignore it -- so these are marked expected, and the
		// feed shows them only with "show all API calls" on.
		if expectedCodes[aerr.Code] {
			return "expected: " + aerr.Code
		}
		return "s3 " + r.Method + " " + r.URL.Path + ": " + aerr.Code
	}
	return ""
}

// subResource is the query parameter that names which part of a bucket's
// configuration a request is about: ?versioning, ?tagging and so on. They
// carry no value, so Query().Get returns "" for all of them and the raw
// query has to be inspected.
func subResource(r *http.Request) string {
	// In a fixed order: authorization and the handler each ask, and a request
	// carrying two must be the same one to both.
	q := r.URL.Query()
	keys := make([]string, 0, len(q))
	for key := range q {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		switch key {
		case "versioning", "tagging", "policy", "acl", "cors", "website", "lifecycle",
			"encryption", "publicAccessBlock", "ownershipControls", "replication",
			"accelerate", "requestPayment", "logging", "notification", "object-lock",
			"location", "uploads", "delete", "policyStatus", "intelligent-tiering",
			"analytics", "inventory", "metrics", "versions":
			return key
		}
	}
	return ""
}

func (s *Server) serveBucket(w http.ResponseWriter, r *http.Request, name string) *apiError {
	sub := subResource(r)

	// A write naming something this does not know is refused. Ignored, the
	// name left an ordinary PUT or DELETE of the bucket: `aws s3api
	// delete-bucket-metadata-table-configuration` deleted the bucket.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		// "id" picks one of a bucket's several metrics or inventories.
		if param := unexpectedParam(r.URL.Query(), []string{sub, "id"}); param != "" {
			return notServed(r, param)
		}
	}

	// Create and head come first: they are the only ones that may run
	// before the bucket exists.
	if sub == "" {
		switch r.Method {
		case http.MethodPut:
			return s.createBucket(w, r, name)
		case http.MethodHead:
			return s.headBucket(w, name)
		case http.MethodDelete:
			return s.deleteBucket(w, name)
		case http.MethodGet:
			return s.listObjects(w, r, name)
		}
		return errorf(405, "MethodNotAllowed", "%s on a bucket", r.Method)
	}

	b, aerr := s.loadBucket(name)
	if aerr != nil {
		return aerr
	}
	if severalPerBucket[sub] != "" {
		return s.serveSeveral(w, r, b, sub)
	}
	switch r.Method {
	case http.MethodGet:
		// ?versions is a LISTING, not a piece of configuration, so it does
		// not belong with the dozen sub-resources below -- and landing in
		// their default answer is what made a versioned bucket impossible
		// to destroy.
		if sub == "versions" {
			return s.listObjectVersions(w, r, b.Name)
		}
		return s.getBucketConfig(w, r, b, sub)
	case http.MethodPut:
		return s.putBucketConfig(w, r, b, sub)
	case http.MethodDelete:
		return s.deleteBucketConfig(w, b, sub)
	case http.MethodPost:
		if sub == "delete" {
			return s.deleteObjects(w, r, b)
		}
	}
	return errorf(405, "MethodNotAllowed", "%s on ?%s", r.Method, sub)
}

// --- the bucket itself ----------------------------------------------------

func (s *Server) createBucket(w http.ResponseWriter, r *http.Request, name string) *apiError {
	ownership := r.Header.Get("x-amz-object-ownership")
	if ownership != "" && !objectOwnerships[ownership] {
		return errorf(400, "InvalidArgument", "Invalid x-amz-object-ownership header: %s", ownership)
	}
	region := regionOf(r, s.cfg.Region)
	body, aerr := readS3Body(r, 1<<20)
	if aerr != nil {
		return aerr
	}
	if len(body) > 0 {
		var doc struct{ LocationConstraint string }
		if aerr := decodeXML(body, "CreateBucketConfiguration", &doc); aerr != nil {
			return aerr
		}
		region = orDefault(doc.LocationConstraint, region)
	}
	b := &bucket{
		Name:         name,
		ARN:          bucketARN(name),
		Region:       region,
		Ownership:    ownership,
		CreationDate: time.Now().UTC(),
	}
	if b.ACL, aerr = s.requestedACL(b, r.Header, nil, true); aerr != nil {
		if aerr.Code == "AccessControlListNotSupported" {
			return ownerEnforced()
		}
		return aerr
	}
	if existing, _ := s.store.Get(bucketARN(name)); existing != nil {
		// A bucket you already own is not an error for the owner in most
		// regions, and the provider relies on that when it retries.
		w.Header().Set("Location", "/"+name)
		w.WriteHeader(200)
		return nil
	}
	if strings.EqualFold(r.Header.Get("x-amz-bucket-object-lock-enabled"), "true") {
		b.Lock, b.Versioning = &bucketLock{}, "Enabled"
	}
	if aerr := s.saveBucket(b); aerr != nil {
		return aerr
	}
	w.Header().Set("Location", "/"+name)
	w.WriteHeader(200)
	return nil
}

func (s *Server) headBucket(w http.ResponseWriter, name string) *apiError {
	b, aerr := s.loadBucket(name)
	if aerr != nil {
		// HEAD has no body, so the code goes in a header -- otherwise the
		// client sees a bare 404 and cannot tell why.
		return aerr
	}
	w.Header().Set("x-amz-bucket-region", b.Region)
	w.WriteHeader(200)
	return nil
}

func (s *Server) deleteBucket(w http.ResponseWriter, name string) *apiError {
	b, aerr := s.loadBucket(name)
	if aerr != nil {
		return aerr
	}
	// S3 refuses to delete a bucket with anything in it, and the provider
	// depends on that: force_destroy works by emptying it first, and a
	// silent cascade would hide a bucket it meant to keep.
	if n := s.objects.count(name); n > 0 {
		return &apiError{Status: 409, Code: "BucketNotEmpty",
			Message: "The bucket you tried to delete is not empty", Resource: "/" + name}
	}
	if _, err := s.store.Delete(b.ARN); err != nil {
		return &apiError{Status: 404, Code: "NoSuchBucket", Message: "The specified bucket does not exist"}
	}
	s.objects.deleteBucket(name)
	w.WriteHeader(204)
	return nil
}

type listAllBucketsResult struct {
	XMLName xml.Name `xml:"ListAllMyBucketsResult"`
	Xmlns   string   `xml:"xmlns,attr"`
	Owner   struct {
		ID          string `xml:"ID"`
		DisplayName string `xml:"DisplayName"`
	} `xml:"Owner"`
	Buckets []listedBucket `xml:"Buckets>Bucket"`
}

type listedBucket struct {
	Name         string `xml:"Name"`
	CreationDate string `xml:"CreationDate"`
}

func (s *Server) listBuckets(w http.ResponseWriter) *apiError {
	doc := listAllBucketsResult{Xmlns: s3Namespace}
	doc.Owner.ID = stableID(s.cfg.AccountID, 64)
	doc.Owner.DisplayName = "nimbus"
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == typeBucket }) {
		var b bucket
		if json.Unmarshal(res.Body, &b) != nil {
			continue
		}
		doc.Buckets = append(doc.Buckets, listedBucket{
			Name:         b.Name,
			CreationDate: b.CreationDate.Format(time.RFC3339),
		})
	}
	writeXML(w, 200, doc)
	return nil
}

const s3Namespace = "http://s3.amazonaws.com/doc/2006-03-01/"

// --- the sub-configuration matrix ----------------------------------------

// notConfigured is the error S3 gives for a sub-resource nobody has set.
//
// These codes are not interchangeable and they are not optional. The
// provider reads every one of them after creating a bucket and is written
// to tolerate exactly this answer; anything else -- a 501, a 200 with an
// empty document, the wrong code -- fails the apply. This is the Key Vault
// certificate-contacts lesson from Milestone 4, one service later.
var notConfigured = map[string]string{
	"tagging":           "NoSuchTagSet",
	"policy":            "NoSuchBucketPolicy",
	"cors":              "NoSuchCORSConfiguration",
	"website":           "NoSuchWebsiteConfiguration",
	"lifecycle":         "NoSuchLifecycleConfiguration",
	"replication":       "ReplicationConfigurationNotFoundError",
	"publicAccessBlock": "NoSuchPublicAccessBlockConfiguration",
	"encryption":        "ServerSideEncryptionConfigurationNotFoundError",
	"ownershipControls": "OwnershipControlsNotFoundError",
	"object-lock":       "ObjectLockConfigurationNotFoundError",
	"policyStatus":      "NoSuchBucketPolicy",
}

func (s *Server) getBucketConfig(w http.ResponseWriter, r *http.Request, b *bucket, sub string) *apiError {
	switch sub {
	case "location":
		// An empty LocationConstraint means us-east-1, which is S3's
		// oldest wart and still how every client reads it.
		constraint := b.Region
		if constraint == "us-east-1" {
			constraint = ""
		}
		writeXML(w, 200, struct {
			XMLName xml.Name `xml:"LocationConstraint"`
			Xmlns   string   `xml:"xmlns,attr"`
			Value   string   `xml:",chardata"`
		}{Xmlns: s3Namespace, Value: constraint})
		return nil

	case "versioning":
		// Never an error: an unversioned bucket answers with an empty
		// document rather than a 404.
		writeXML(w, 200, bucketVersioningXML{Xmlns: s3Namespace, Status: b.Versioning, MFADelete: b.MFADelete})
		return nil

	case "policyStatus":
		if b.Policy == "" {
			return notSet(sub, b.Name)
		}
		// The policy's own doing, whatever the ACL says.
		policyOnly := *b
		policyOnly.ACL = nil
		public, _ := s.isPublicBucket(&policyOnly)
		writeXML(w, 200, struct {
			XMLName  xml.Name `xml:"PolicyStatus"`
			Xmlns    string   `xml:"xmlns,attr"`
			IsPublic bool     `xml:"IsPublic"`
		}{Xmlns: s3Namespace, IsPublic: public})
		return nil

	case "uploads":
		return s.listMultipartUploads(w, r, b.Name)

	case "tagging":
		if len(b.Tags) == 0 {
			return notSet(sub, b.Name)
		}
		type xmlTag struct {
			Key   string `xml:"Key"`
			Value string `xml:"Value"`
		}
		doc := struct {
			XMLName xml.Name `xml:"Tagging"`
			Xmlns   string   `xml:"xmlns,attr"`
			TagSet  []xmlTag `xml:"TagSet>Tag"`
		}{Xmlns: s3Namespace}
		for _, t := range b.Tags {
			doc.TagSet = append(doc.TagSet, xmlTag{Key: t.Key, Value: t.Value})
		}
		writeXML(w, 200, doc)
		return nil

	case "policy":
		if b.Policy == "" {
			return notSet(sub, b.Name)
		}
		// A bucket policy is JSON, not XML -- the one S3 call that is.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, b.Policy)
		return nil

	case "lifecycle":
		if len(b.Lifecycle) == 0 {
			return notSet(sub, b.Name)
		}
		// The field S3 returns in a HEADER, which the provider compares
		// before it looks at a single rule.
		w.Header().Set("x-amz-transition-default-minimum-object-size",
			transitionDefaultMinimumObjectSize)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(lifecycleBody(b.LifecycleRaw)))
		return nil
	case "encryption":
		if b.Encryption == nil {
			return notSet(sub, b.Name)
		}
		type rule struct {
			Apply struct {
				Algorithm string `xml:"SSEAlgorithm"`
				KMSKeyID  string `xml:"KMSMasterKeyID,omitempty"`
			} `xml:"ApplyServerSideEncryptionByDefault"`
			BucketKey *bool    `xml:"BucketKeyEnabled,omitempty"`
			Blocked   []string `xml:"BlockedEncryptionTypes>EncryptionType,omitempty"`
		}
		doc := struct {
			XMLName xml.Name `xml:"ServerSideEncryptionConfiguration"`
			Xmlns   string   `xml:"xmlns,attr"`
			Rules   []rule   `xml:"Rule"`
		}{Xmlns: s3Namespace}
		var ru rule
		ru.Apply.Algorithm = b.Encryption.Algorithm
		ru.Apply.KMSKeyID = b.Encryption.KMSKeyID
		ru.BucketKey, ru.Blocked = b.Encryption.BucketKey, b.Encryption.Blocked
		doc.Rules = append(doc.Rules, ru)
		writeXML(w, 200, doc)
		return nil

	case "publicAccessBlock":
		if b.PublicAccess == nil {
			return notSet(sub, b.Name)
		}
		writeXML(w, 200, struct {
			XMLName               xml.Name `xml:"PublicAccessBlockConfiguration"`
			Xmlns                 string   `xml:"xmlns,attr"`
			BlockPublicAcls       bool     `xml:"BlockPublicAcls"`
			IgnorePublicAcls      bool     `xml:"IgnorePublicAcls"`
			BlockPublicPolicy     bool     `xml:"BlockPublicPolicy"`
			RestrictPublicBuckets bool     `xml:"RestrictPublicBuckets"`
		}{
			Xmlns:                 s3Namespace,
			BlockPublicAcls:       b.PublicAccess.BlockPublicAcls,
			IgnorePublicAcls:      b.PublicAccess.IgnorePublicAcls,
			BlockPublicPolicy:     b.PublicAccess.BlockPublicPolicy,
			RestrictPublicBuckets: b.PublicAccess.RestrictPublicBuckets,
		})
		return nil

	case "ownershipControls":
		if b.Ownership == "" {
			return notSet(sub, b.Name)
		}
		type rule struct {
			ObjectOwnership string `xml:"ObjectOwnership"`
		}
		writeXML(w, 200, struct {
			XMLName xml.Name `xml:"OwnershipControls"`
			Xmlns   string   `xml:"xmlns,attr"`
			Rules   []rule   `xml:"Rule"`
		}{Xmlns: s3Namespace, Rules: []rule{{ObjectOwnership: b.Ownership}}})
		return nil

	case "acl":
		// Always answers: a bucket always has an owner and a grant.
		s.writeACL(w, b, b.ACL)
		return nil

	case "object-lock":
		return writeBucketLock(w, b)

	case "requestPayment":
		if doc := b.document(sub); doc != "" {
			writeDocument(w, doc)
			return nil
		}
		writeXML(w, 200, struct {
			XMLName xml.Name `xml:"RequestPaymentConfiguration"`
			Xmlns   string   `xml:"xmlns,attr"`
			Payer   string   `xml:"Payer"`
		}{Xmlns: s3Namespace, Payer: "BucketOwner"})
		return nil

	case "accelerate":
		if doc := b.document(sub); doc != "" {
			writeDocument(w, doc)
			return nil
		}
		writeXML(w, 200, struct {
			XMLName xml.Name `xml:"AccelerateConfiguration"`
			Xmlns   string   `xml:"xmlns,attr"`
		}{Xmlns: s3Namespace})
		return nil

	case "logging":
		if doc := b.document(sub); doc != "" {
			writeDocument(w, doc)
			return nil
		}
		writeXML(w, 200, bucketLoggingXML{Xmlns: s3Namespace})
		return nil

	case "notification":
		if doc := b.document(sub); doc != "" {
			writeDocument(w, doc)
			return nil
		}
		writeXML(w, 200, struct {
			XMLName xml.Name `xml:"NotificationConfiguration"`
			Xmlns   string   `xml:"xmlns,attr"`
		}{Xmlns: s3Namespace})
		return nil
	}

	if doc := b.document(sub); doc != "" {
		writeDocument(w, doc)
		return nil
	}
	// Anything else that has a "nothing is set" code uses it; the rest
	// get an empty document, which is the safer of the two wrong answers.
	if code, ok := notConfigured[sub]; ok {
		return &apiError{Status: 404, Code: code,
			Message: "The " + sub + " configuration was not found", Resource: "/" + b.Name}
	}
	writeXML(w, 200, struct {
		XMLName xml.Name `xml:"Configuration"`
	}{})
	return nil
}

// expectedCodes are the answers that mean "nothing is set here", which is
// a normal reply rather than a failure.
var expectedCodes = func() map[string]bool {
	out := map[string]bool{}
	for _, code := range notConfigured {
		out[code] = true
	}
	return out
}()

// notSet is the 404 S3 gives for a sub-resource nobody has configured.
func notSet(sub, bucket string) *apiError {
	code := notConfigured[sub]
	if code == "" {
		code = "NoSuchConfiguration"
	}
	return &apiError{Status: 404, Code: code,
		Message: "The " + sub + " configuration does not exist", Resource: "/" + bucket}
}

func (s *Server) putBucketConfig(w http.ResponseWriter, r *http.Request, b *bucket, sub string) *apiError {
	if sub == "notification" {
		return s.putNotification(w, r, b)
	}
	body, aerr := readS3Body(r, 1<<20)
	if aerr != nil {
		return aerr
	}
	switch sub {
	case "replication":
		body, aerr = s.checkReplication(b, body)
	case "logging":
		aerr = s.checkLogging(b, body)
	}
	if aerr != nil {
		return aerr
	}
	return s.writeBucketConfig(w, 200, b.Name, func(b *bucket) *apiError {
		return s.applyBucketConfig(r, b, sub, body)
	})
}

// applyBucketConfig is the mutation itself, run inside updateBucket's
// lock. It parses what was sent; it never writes to the store.
func (s *Server) applyBucketConfig(r *http.Request, b *bucket, sub string, body []byte) *apiError {
	switch sub {
	case "versioning":
		var doc bucketVersioningXML
		if aerr := decodeXML(body, "VersioningConfiguration", &doc); aerr != nil {
			return aerr
		}
		switch {
		case doc.Status == "":
			return errorf(400, "IllegalVersioningConfigurationException", "The Versioning element must be specified")
		case doc.Status != "Enabled" && doc.Status != "Suspended":
			return malformedXML(fmt.Errorf("Status is %q; it must be Enabled or Suspended", doc.Status))
		case doc.MFADelete == "Enabled":
			return errorf(501, "NotImplemented", "Nimbus has no MFA devices, so MFA delete is refused rather than kept: "+
				"a bucket that says it is on would still let anybody delete a version")
		case doc.MFADelete != "" && doc.MFADelete != "Disabled":
			return malformedXML(fmt.Errorf("MfaDelete is %q; it must be Enabled or Disabled", doc.MFADelete))
		}
		if doc.Status == "Suspended" && b.Lock != nil {
			return errorf(409, "InvalidBucketState", "An Object Lock configuration is present on this bucket, so the versioning state cannot be changed.")
		}
		if doc.Status == "Suspended" && b.document("replication") != "" {
			return errorf(409, "InvalidBucketState", "A replication configuration is present on this bucket, so the versioning state cannot be changed.")
		}
		b.Versioning, b.MFADelete = doc.Status, doc.MFADelete
	case "tagging":
		var doc taggingXML
		if aerr := decodeXML(body, "Tagging", &doc); aerr != nil {
			return aerr
		}
		var tags []tag
		for _, t := range doc.TagSet.Tags {
			tags = append(tags, tag(t))
		}
		if aerr := checkTags(tags, 50); aerr != nil {
			return aerr
		}
		b.Tags = tags
	case "policy":
		if aerr := checkPolicy(body); aerr != nil {
			return aerr
		}
		if b.PublicAccess != nil && b.PublicAccess.BlockPublicPolicy {
			// Judged without RestrictPublicBuckets, which would hide it.
			next := *b
			next.Policy, next.PublicAccess, next.ACL = string(body), nil, nil
			if public, _ := s.isPublicBucket(&next); public {
				return errorf(403, "AccessDenied", "Access Denied because public policies are blocked by the BlockPublicPolicy block public access setting.")
			}
		}
		b.Policy = string(body)
	case "lifecycle":
		// Stored, and REFUSED when it asks for something Nimbus does not
		// apply. Falling through with no case meant the PUT was accepted
		// and discarded, and the provider then polled for rules that
		// never appeared -- an apply that failed after two minutes with
		// "couldn't find resource (21 retries)". See s3_lifecycle.go.
		rules, raw, aerr := parseLifecycle(body)
		if aerr != nil {
			return aerr
		}
		b.Lifecycle = rules
		b.LifecycleRaw = raw
	case "encryption":
		var doc struct {
			Rules []struct {
				Apply struct {
					Algorithm string `xml:"SSEAlgorithm"`
					KMSKeyID  string `xml:"KMSMasterKeyID"`
				} `xml:"ApplyServerSideEncryptionByDefault"`
				BucketKey *bool    `xml:"BucketKeyEnabled"`
				Blocked   []string `xml:"BlockedEncryptionTypes>EncryptionType"`
			} `xml:"Rule"`
		}
		if aerr := decodeXML(body, "ServerSideEncryptionConfiguration", &doc); aerr != nil {
			return aerr
		}
		if len(doc.Rules) != 1 {
			return malformedXML(fmt.Errorf("an encryption configuration has one Rule, not %d", len(doc.Rules)))
		}
		rule := doc.Rules[0]
		// A rule may set the bucket key alone, and then S3's own keys are used.
		algorithm := orDefault(rule.Apply.Algorithm, "AES256")
		if algorithm != "AES256" && algorithm != "aws:kms" && algorithm != "aws:kms:dsse" {
			return malformedXML(fmt.Errorf("SSEAlgorithm is %q; it must be AES256, aws:kms or aws:kms:dsse", algorithm))
		}
		if algorithm == "AES256" && rule.Apply.KMSKeyID != "" {
			return errorf(400, "InvalidArgument", "a KMSMasterKeyID is not applicable if the default sse algorithm is not aws:kms or aws:kms:dsse")
		}
		b.Encryption = &s3Encryption{Algorithm: algorithm, KMSKeyID: rule.Apply.KMSKeyID,
			BucketKey: rule.BucketKey, Blocked: rule.Blocked}
	case "publicAccessBlock":
		var doc publicAccessBlockXML
		if aerr := decodeXML(body, "PublicAccessBlockConfiguration", &doc); aerr != nil {
			return aerr
		}
		b.PublicAccess = &publicAccessBlock{
			BlockPublicAcls:       doc.BlockPublicAcls,
			IgnorePublicAcls:      doc.IgnorePublicAcls,
			BlockPublicPolicy:     doc.BlockPublicPolicy,
			RestrictPublicBuckets: doc.RestrictPublicBuckets,
		}
	case "ownershipControls":
		var doc struct {
			Rules []struct {
				ObjectOwnership string `xml:"ObjectOwnership"`
			} `xml:"Rule"`
		}
		if aerr := decodeXML(body, "OwnershipControls", &doc); aerr != nil {
			return aerr
		}
		if len(doc.Rules) != 1 || !objectOwnerships[doc.Rules[0].ObjectOwnership] {
			return malformedXML(fmt.Errorf("OwnershipControls takes one Rule, with an ObjectOwnership of BucketOwnerEnforced, BucketOwnerPreferred or ObjectWriter"))
		}
		next := *b
		next.Ownership = doc.Rules[0].ObjectOwnership
		if next.enforced() && len(b.ACL) > 0 && !slices.Equal(b.ACL, []aclGrant{s.ownerGrant()}) {
			return ownerEnforced()
		}
		b.Ownership = next.Ownership
	case "acl":
		acl, aerr := s.requestedACL(b, r.Header, body, true)
		if aerr != nil {
			return aerr
		}
		b.ACL = acl
	case "object-lock":
		return applyBucketLock(b, body)
	case "replication", "logging":
		// Checked in putBucketConfig, against buckets this cannot look at: the
		// store's lock is held here. What could have changed since is asked again.
		if sub == "replication" && b.Versioning != "Enabled" {
			return errorf(400, "InvalidRequest", "Versioning must be 'Enabled' on the bucket to apply a replication configuration")
		}
		b.keep(sub, body)
	case "cors", "website", "accelerate", "requestPayment":
		if aerr := checkDocument(b, sub, body); aerr != nil {
			return aerr
		}
		b.keep(sub, body)
	default:
		return errorf(405, "MethodNotAllowed", "PUT on ?%s", sub)
	}
	return nil
}

// writeBucketConfig applies a change and answers with a bare status,
// which is what every bucket sub-resource write returns.
func (s *Server) writeBucketConfig(w http.ResponseWriter, status int, name string,
	change func(b *bucket) *apiError) *apiError {
	if aerr := s.updateBucket(name, change); aerr != nil {
		return aerr
	}
	w.WriteHeader(status)
	return nil
}

func ownerEnforced() *apiError {
	return errorf(400, "InvalidBucketAclWithObjectOwnership", "Bucket cannot have ACLs set with ObjectOwnership's BucketOwnerEnforced setting")
}

var objectOwnerships = map[string]bool{"BucketOwnerEnforced": true, "BucketOwnerPreferred": true, "ObjectWriter": true}

type publicAccessBlockXML struct {
	BlockPublicAcls       bool `xml:"BlockPublicAcls"`
	IgnorePublicAcls      bool `xml:"IgnorePublicAcls"`
	BlockPublicPolicy     bool `xml:"BlockPublicPolicy"`
	RestrictPublicBuckets bool `xml:"RestrictPublicBuckets"`
}

func (s *Server) deleteBucketConfig(w http.ResponseWriter, b *bucket, sub string) *apiError {
	return s.writeBucketConfig(w, 204, b.Name, func(b *bucket) *apiError {
		switch sub {
		case "tagging":
			b.Tags = nil
		case "policy":
			b.Policy = ""
		case "encryption":
			b.Encryption = nil
		case "publicAccessBlock":
			b.PublicAccess = nil
		case "ownershipControls":
			b.Ownership = ""
		case "lifecycle":
			b.Lifecycle, b.LifecycleRaw = nil, ""
		case "cors", "website", "replication":
			delete(b.Documents, sub)
		default:
			return errorf(405, "MethodNotAllowed", "DELETE on ?%s", sub)
		}
		return nil
	})
}
