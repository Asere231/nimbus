package aws

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Object Lock: versions that cannot be deleted, until a date or until a hold
// is lifted.
//
// It protects a VERSION. A plain delete still lays a delete marker over a
// locked object, and an upload still makes a newer version; what is refused is
// removing the locked one. Retention has a date and one of two modes:
// COMPLIANCE, which nobody can shorten or lift, root included, and GOVERNANCE,
// which a caller with s3:BypassGovernanceRetention who also says so in a
// header can. A legal hold has no date and no mode, and anybody with
// s3:PutObjectLegalHold turns it on and off.
//
// docs.aws.amazon.com/AmazonS3/latest/userguide/object-lock.html and
// object-lock-managing.html, read 2026-12-23. The event holds those pages also
// describe are refused by name.

// bucketLock is present on a bucket with Object Lock enabled, and holds the
// default retention if it has one.
type bucketLock struct {
	Mode  string `json:"mode,omitempty"`
	Days  int    `json:"days,omitempty"`
	Years int    `json:"years,omitempty"`
}

// objectLock is what protects one version.
type objectLock struct {
	Mode  string    `json:"mode,omitempty"`
	Until time.Time `json:"until"`
	Hold  string    `json:"hold,omitempty"` // ON, OFF, or "" when never set
}

func (l *objectLock) retained(now time.Time) bool {
	return l != nil && l.Mode != "" && now.Before(l.Until)
}

func checkMode(mode string) *apiError {
	if mode != "GOVERNANCE" && mode != "COMPLIANCE" {
		return malformedXML(fmt.Errorf("the Object Lock mode is %q; it must be GOVERNANCE or COMPLIANCE", mode))
	}
	return nil
}

func missingLock(bucket string) *apiError {
	return &apiError{Status: 400, Code: "InvalidRequest", Message: "Bucket is missing Object Lock Configuration", Resource: "/" + bucket}
}

// --- the bucket's configuration -----------------------------------------------

type objectLockXML struct {
	XMLName xml.Name `xml:"ObjectLockConfiguration"`
	Xmlns   string   `xml:"xmlns,attr,omitempty"`
	Enabled string   `xml:"ObjectLockEnabled,omitempty"`
	Rule    *struct {
		Retention struct {
			Mode      string          `xml:"Mode,omitempty"`
			Days      *int            `xml:"Days"`
			Years     *int            `xml:"Years"`
			EventHold *emptyXMLObject `xml:"DefaultEventHold"`
		} `xml:"DefaultRetention"`
	} `xml:"Rule"`
}

func applyBucketLock(b *bucket, body []byte) *apiError {
	var doc objectLockXML
	if aerr := decodeXML(body, "ObjectLockConfiguration", &doc); aerr != nil {
		return aerr
	}
	if doc.Enabled != "Enabled" {
		return malformedXML(fmt.Errorf("ObjectLockEnabled is %q; it must be Enabled", doc.Enabled))
	}
	if b.Versioning != "Enabled" {
		return errorf(409, "InvalidBucketState", "Versioning must be 'Enabled' on the bucket to apply a Object Lock configuration")
	}
	lock := &bucketLock{}
	if doc.Rule != nil {
		r := doc.Rule.Retention
		if r.EventHold != nil {
			return errorf(501, "NotImplemented", "Nimbus does not implement event holds, so DefaultEventHold is refused rather than kept")
		}
		if aerr := checkMode(r.Mode); aerr != nil {
			return aerr
		}
		if (r.Days == nil) == (r.Years == nil) {
			return malformedXML(fmt.Errorf("a DefaultRetention needs either Days or Years"))
		}
		lock.Mode = r.Mode
		if r.Days != nil {
			lock.Days = *r.Days
		} else {
			lock.Years = *r.Years
		}
		if lock.Days < 0 || lock.Years < 0 || lock.Days+lock.Years == 0 {
			return errorf(400, "InvalidArgument", "Default retention period must be a positive integer value.")
		}
		if lock.Days > 36500 || lock.Years > 100 {
			return errorf(400, "InvalidArgument", "Default retention period too large: at most 36500 days or 100 years")
		}
	}
	b.Lock = lock
	return nil
}

func writeBucketLock(w http.ResponseWriter, b *bucket) *apiError {
	if b.Lock == nil {
		return &apiError{Status: 404, Code: "ObjectLockConfigurationNotFoundError",
			Message: "Object Lock configuration does not exist for this bucket", Resource: "/" + b.Name}
	}
	var out strings.Builder
	out.WriteString(xml.Header + `<ObjectLockConfiguration xmlns="` + s3Namespace + `"><ObjectLockEnabled>Enabled</ObjectLockEnabled>`)
	if b.Lock.Mode != "" {
		period := fmt.Sprintf("<Days>%d</Days>", b.Lock.Days)
		if b.Lock.Years > 0 {
			period = fmt.Sprintf("<Years>%d</Years>", b.Lock.Years)
		}
		out.WriteString("<Rule><DefaultRetention><Mode>" + b.Lock.Mode + "</Mode>" + period + "</DefaultRetention></Rule>")
	}
	out.WriteString("</ObjectLockConfiguration>")
	writeDocument(w, out.String())
	return nil
}

// --- an object's ----------------------------------------------------------------

// uploadLock is the protection an upload asks for in its headers.
func uploadLock(b *bucket, h http.Header) (*objectLock, *apiError) {
	mode, until, hold := h.Get("x-amz-object-lock-mode"), h.Get("x-amz-object-lock-retain-until-date"), h.Get("x-amz-object-lock-legal-hold")
	for name := range h {
		if strings.HasPrefix(strings.ToLower(name), "x-amz-object-lock-event-hold") {
			return nil, errorf(501, "NotImplemented", "Nimbus does not implement event holds, so %s is refused rather than ignored", strings.ToLower(name))
		}
	}
	if mode == "" && until == "" && hold == "" {
		return nil, nil
	}
	if b.Lock == nil {
		return nil, missingLock(b.Name)
	}
	lock := &objectLock{Hold: hold}
	if hold != "" && hold != "ON" && hold != "OFF" {
		return nil, errorf(400, "InvalidArgument", "Legal Hold must be either of 'ON' or 'OFF'")
	}
	if (mode == "") != (until == "") {
		return nil, errorf(400, "InvalidArgument", "x-amz-object-lock-retain-until-date and x-amz-object-lock-mode must both be supplied")
	}
	if mode != "" {
		if mode != "GOVERNANCE" && mode != "COMPLIANCE" {
			return nil, errorf(400, "InvalidArgument", "Unknown wormMode directive.")
		}
		when, aerr := lockDate(until)
		if aerr != nil {
			return nil, aerr
		}
		lock.Mode, lock.Until = mode, when
	}
	return lock, nil
}

func lockDate(v string) (time.Time, *apiError) {
	when, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return when, errorf(400, "InvalidArgument", "The retain until date must be provided in ISO 8601 format")
	}
	if !when.After(time.Now()) {
		return when, errorf(400, "InvalidArgument", "The retain until date must be in the future!")
	}
	return when.UTC(), nil
}

// withDefault gives a new version its bucket's default retention, unless it
// came with its own.
func (l *bucketLock) withDefault(lock *objectLock, now time.Time) *objectLock {
	if l == nil || l.Mode == "" || lock != nil && lock.Mode != "" {
		return lock
	}
	out := &objectLock{Mode: l.Mode, Until: now.UTC().AddDate(l.Years, 0, l.Days)}
	if lock != nil {
		out.Hold = lock.Hold
	}
	return out
}

// checksummed is what S3 wants of an upload that will be retained: a way to
// know that the bytes it will keep are the ones that were sent.
func checksummed(b *bucket, lock *objectLock, h http.Header) *apiError {
	if (b.Lock == nil || b.Lock.Mode == "") && (lock == nil || lock.Mode == "") || h.Get("Content-MD5") != "" {
		return nil
	}
	for name := range h {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-amz-checksum-") || lower == "x-amz-sdk-checksum-algorithm" || lower == "x-amz-trailer" {
			return nil
		}
	}
	return errorf(400, "InvalidRequest", "Content-MD5 OR x-amz-checksum- HTTP header is required for Put Object requests with Object Lock parameters")
}

// bypass says whether a request may act on versions held in GOVERNANCE mode.
// It must say that it means to, and be allowed to.
func (s *Server) bypass(r *http.Request, b *bucket, key string) bool {
	if !strings.EqualFold(r.Header.Get("x-amz-bypass-governance-retention"), "true") {
		return false
	}
	if !s.cfg.EnforceIAM {
		return true
	}
	c := s.resolveCaller(r, "s3")
	return c.Principal.Unrestricted || s.decide(c, "s3:BypassGovernanceRetention", b.ARN+"/"+key, s.conditionContext(r, c.Principal)).Allowed
}

// locked is why a version may not be removed, asked with the store's lock held
// so that nothing changes between the question and the delete.
func locked(info objectInfo, bypass bool, now time.Time) *apiError {
	switch l := info.Lock; {
	case l == nil || info.DeleteMarker:
		return nil
	case l.Hold == "ON":
		return errorf(403, "AccessDenied", "Access Denied because object protected by object lock: a legal hold is on this version.")
	case l.retained(now) && !(bypass && l.Mode == "GOVERNANCE"):
		return errorf(403, "AccessDenied", "Access Denied because object protected by object lock: it is retained in %s mode until %s.", l.Mode, l.Until.Format(time.RFC3339))
	}
	return nil
}

type retentionXML struct {
	XMLName   xml.Name        `xml:"Retention"`
	Xmlns     string          `xml:"xmlns,attr,omitempty"`
	Mode      string          `xml:"Mode,omitempty"`
	Until     string          `xml:"RetainUntilDate,omitempty"`
	EventHold *emptyXMLObject `xml:"EventHold"`
}

type legalHoldXML struct {
	XMLName xml.Name `xml:"LegalHold"`
	Xmlns   string   `xml:"xmlns,attr,omitempty"`
	Status  string   `xml:"Status"`
}

func noObjectLock() *apiError {
	return errorf(404, "NoSuchObjectLockConfiguration", "The specified object does not have a ObjectLock configuration")
}

// retentionChange reads a PUT ?retention and answers the edit, with the check
// it must pass against the version as it is at that moment.
func retentionChange(body []byte, bypass bool) (func(*objectInfo) *apiError, *apiError) {
	var doc retentionXML
	if aerr := decodeXML(body, "Retention", &doc); aerr != nil {
		return nil, aerr
	}
	if doc.EventHold != nil {
		return nil, errorf(501, "NotImplemented", "Nimbus does not implement event holds, so EventHold is refused rather than kept")
	}
	var until time.Time
	if doc.Mode != "" || doc.Until != "" {
		if aerr := checkMode(doc.Mode); aerr != nil {
			return nil, aerr
		}
		var aerr *apiError
		if until, aerr = lockDate(doc.Until); aerr != nil {
			return nil, aerr
		}
	}
	return func(info *objectInfo) *apiError {
		old := objectLock{}
		if info.Lock != nil {
			old = *info.Lock
		}
		weaker := doc.Mode != old.Mode || until.Before(old.Until)
		if old.retained(time.Now()) && weaker && !(bypass && old.Mode == "GOVERNANCE") {
			return errorf(403, "AccessDenied", "Access Denied because object protected by object lock: its %s retention until %s can only be extended.", old.Mode, old.Until.Format(time.RFC3339))
		}
		old.Mode, old.Until = doc.Mode, until
		info.Lock = &old
		return nil
	}, nil
}

// lockHeaders shows a reader how a version is protected, if it may see that.
func (s *Server) lockHeaders(w http.ResponseWriter, r *http.Request, b *bucket, info objectInfo) {
	l := info.Lock
	if l == nil {
		return
	}
	may := func(action string) bool {
		if !s.cfg.EnforceIAM {
			return true
		}
		c := s.resolveCaller(r, "s3")
		return c.Principal.Unrestricted || s.decide(c, action, b.ARN+"/"+info.Key, s.conditionContext(r, c.Principal)).Allowed
	}
	if l.Mode != "" && may("s3:GetObjectRetention") {
		w.Header().Set("x-amz-object-lock-mode", l.Mode)
		w.Header().Set("x-amz-object-lock-retain-until-date", l.Until.Format("2006-01-02T15:04:05.000Z"))
	}
	if l.Hold != "" && may("s3:GetObjectLegalHold") {
		w.Header().Set("x-amz-object-lock-legal-hold", l.Hold)
	}
}

// lockConditionContext is the keys a bucket policy limits retention with. An
// upload says them in headers. PUT ?retention and ?legal-hold say them in a
// body, a small one, so it is read here and put back.
func lockConditionContext(ctx map[string]string, r *http.Request) {
	mode, until := r.Header.Get("x-amz-object-lock-mode"), r.Header.Get("x-amz-object-lock-retain-until-date")
	hold := r.Header.Get("x-amz-object-lock-legal-hold")
	if op, aerr := objectOp(r); aerr == nil && (op == opPutRetention || op == opPutLegalHold) && r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		r.Body = io.NopCloser(bytes.NewReader(raw))
		copied := r.Clone(r.Context())
		copied.Body = io.NopCloser(bytes.NewReader(raw))
		if body, aerr := readS3Body(copied, 1<<20); aerr == nil {
			var doc struct{ Mode, RetainUntilDate, Status string }
			if xml.Unmarshal(body, &doc) == nil {
				mode, until, hold = doc.Mode, doc.RetainUntilDate, doc.Status
			}
		}
	}
	for name, v := range map[string]string{"mode": mode, "retain-until-date": until, "legal-hold": hold} {
		if v != "" {
			ctx["s3:object-lock-"+name] = v
		}
	}
	if when, err := time.Parse(time.RFC3339, until); err == nil {
		ctx["s3:object-lock-remaining-retention-days"] = strconv.Itoa(int(math.Ceil(time.Until(when).Hours() / 24)))
	}
}
