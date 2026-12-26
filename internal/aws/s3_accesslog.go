package aws

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Server access logs: a line for every request on a bucket, delivered to
// another bucket as objects.
//
// The format is AWS's space-delimited one, with "-" for what does not apply.
// AWS delivers "within a few hours" and on a best-effort basis; Nimbus every
// few seconds, and what is waiting when it is killed is lost. The deliveries
// themselves are not logged, or a bucket logging to itself would never stop.
//
// docs.aws.amazon.com/AmazonS3/latest/userguide/LogFormat.html,
// ServerLogs.html and enable-server-access-logging.html, read 2026-12-23.

const logDelivery = "logging.s3.amazonaws.com"

type bucketLoggingXML struct {
	XMLName xml.Name        `xml:"BucketLoggingStatus"`
	Xmlns   string          `xml:"xmlns,attr,omitempty"`
	Enabled *loggingEnabled `xml:"LoggingEnabled"`
}

type loggingEnabled struct {
	TargetBucket string
	Grants       []aclGrant `xml:"TargetGrants>Grant,omitempty"`
	TargetPrefix string
	KeyFormat    *struct {
		Simple      *emptyXMLObject `xml:"SimplePrefix"`
		Partitioned *struct {
			DateSource string `xml:"PartitionDateSource,omitempty"`
		} `xml:"PartitionedPrefix"`
	} `xml:"TargetObjectKeyFormat"`
}

func (s *Server) checkLogging(b *bucket, body []byte) *apiError {
	var doc bucketLoggingXML
	if aerr := decodeXML(body, "BucketLoggingStatus", &doc); aerr != nil || doc.Enabled == nil {
		return aerr
	}
	on := doc.Enabled
	target, aerr := s.loadBucket(on.TargetBucket)
	switch {
	case aerr != nil:
		return errorf(400, "InvalidTargetBucketForLogging", "The target bucket for logging does not exist")
	case target.Region != b.Region:
		return errorf(403, "CrossLocationLoggingProhibited", "Cross S3 location logging not allowed.")
	case target.Lock != nil:
		return errorf(400, "InvalidTargetBucketForLogging", "The target bucket has S3 Object Lock enabled, and such a bucket cannot take server access logs")
	case len(on.Grants) > 0 && target.enforced():
		return errorf(400, "InvalidArgument", "The target bucket does not allow ACLs, so TargetGrants cannot be given")
	}
	for _, g := range on.Grants {
		if aerr := s.checkGrant(g); aerr != nil {
			return aerr
		}
	}
	if f := on.KeyFormat; f != nil && f.Partitioned != nil {
		if d := f.Partitioned.DateSource; d != "" && d != "EventTime" && d != "DeliveryTime" {
			return malformedXML(fmt.Errorf("PartitionDateSource is %q; it must be EventTime or DeliveryTime", d))
		}
	}
	return nil
}

func (b *bucket) logging() *loggingEnabled {
	var doc bucketLoggingXML
	if raw := b.document("logging"); raw == "" || xml.Unmarshal([]byte(raw), &doc) != nil {
		return nil
	}
	return doc.Enabled
}

// accessLog holds the lines not delivered yet, by source bucket.
type accessLog struct {
	mu    sync.Mutex
	lines map[string][]string
}

// recordingWriter remembers what a log line says about a response.
type recordingWriter struct {
	http.ResponseWriter
	status int
	sent   int
	first  bytes.Buffer // enough of an error to find its code
}

func (w *recordingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *recordingWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	if w.status >= 400 && w.first.Len() < 512 {
		w.first.Write(p)
	}
	n, err := w.ResponseWriter.Write(p)
	w.sent += n
	return n, err
}

// logged wraps a response so that its request can be logged. done is called
// when it is over, and does nothing for a bucket that does not log.
func (s *Server) logged(w http.ResponseWriter, r *http.Request, bucketName, key, protocol string) (http.ResponseWriter, func()) {
	started := time.Now()
	b, aerr := s.loadBucket(bucketName)
	if aerr != nil || b.logging() == nil {
		return w, func() {}
	}
	rec := &recordingWriter{ResponseWriter: w, status: 200}
	return rec, func() {
		line := func(on *bucket, operation, key, version, uri string, size int64) {
			code := "-"
			if rec.status >= 400 {
				if code = cutBetween(rec.first.String(), "<Code>", "</Code>"); code == "" {
					code = dash(rec.Header().Get("x-amz-error-code"))
				}
			}
			sent, total := rec.sent, dash("")
			if r.Method == http.MethodHead {
				sent = 0
			}
			if size >= 0 {
				total = fmt.Sprint(size)
			}
			who := s.resolveCaller(r, "s3").Principal
			requester, signature, auth := "-", "-", "-"
			if accessKeyOf(r) != "" {
				requester, signature, auth = s.s3OwnerID(), "SigV4", "AuthHeader"
				if who.Kind == "role" || who.Kind == "user" {
					requester = who.ID
				}
				if r.Header.Get("Authorization") == "" {
					auth = "QueryString"
					if r.URL.Query().Get("X-Amz-Signature") == "" {
						signature = "SigV2"
					}
				}
			}
			took := time.Since(started).Milliseconds()
			id := rec.Header().Get("x-amz-request-id")
			s.access.add(on.Name, strings.Join([]string{s.s3OwnerID(), on.Name, started.UTC().Format("[02/Jan/2006:15:04:05 -0700]"),
				sourceIP(r), requester, dash(id), operation, dash(logEscape(key)), `"` + uri + `"`,
				fmt.Sprint(rec.status), code, dash(strings.TrimPrefix(fmt.Sprint(sent), "0")), total, fmt.Sprint(took), fmt.Sprint(took),
				`"` + dash(r.Referer()) + `"`, `"` + dash(r.UserAgent()) + `"`, dash(version), dash(rec.Header().Get("x-amz-id-2")),
				signature, "-", auth, dash(r.Host), "-", "-", "-", on.Region}, " "))
		}
		size := int64(-1)
		if key != "" {
			if _, info, ok := readVersion(s.objects, b.Name, key, r.URL.Query().Get("versionId")); ok && !info.DeleteMarker {
				size = info.Size
			}
		}
		line(b, protocol+"."+logOperation(r, key), key, r.URL.Query().Get("versionId"), r.Method+" "+r.URL.RequestURI()+" "+r.Proto, size)
		if src, aerr := parseCopySource(r); key != "" && r.Header.Get("x-amz-copy-source") != "" && aerr == nil {
			// A copy is two requests in one, and the read is logged on its own bucket.
			if from, aerr := s.loadBucket(src.bucket); aerr == nil && from.logging() != nil {
				size = -1
				if _, info, ok := readVersion(s.objects, src.bucket, src.key, src.versionID); ok {
					size = info.Size
				}
				kind := "OBJECT_GET"
				if r.URL.Query().Get("uploadId") != "" {
					kind = "PART_GET"
				}
				line(from, "REST.COPY."+kind, src.key, src.versionID, "GET /"+src.bucket+"/"+logEscape(src.key), size)
			}
		}
	}
}

func dash(v string) string { return orDefault(v, "-") }

func logEscape(key string) string { return (&url.URL{Path: key}).EscapedPath() }

func cutBetween(s, from, to string) string {
	_, rest, ok := strings.Cut(s, from)
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(rest, to)
	return v
}

// logOperation is the operation as a log names it. AWS's page gives the form,
// REST.HTTP_method.resource_type, and a few of the types: OBJECT, VERSIONING,
// LOGGING_STATUS and BUCKETPOLICY. The rest follow them.
func logOperation(r *http.Request, key string) string {
	copying := r.Header.Get("x-amz-copy-source") != ""
	q := r.URL.Query()
	has := func(name string) bool { _, ok := q[name]; return ok }
	if key != "" {
		switch {
		case has("partNumber") && copying:
			return "COPY.PART"
		case has("partNumber"):
			return r.Method + ".PART"
		case has("uploads"):
			return r.Method + ".UPLOADS"
		case has("uploadId"):
			return r.Method + ".UPLOAD"
		case has("tagging"):
			return r.Method + ".OBJECT_TAGGING"
		case has("acl"):
			return r.Method + ".ACL"
		case has("retention"):
			return r.Method + ".OBJECT_LOCK_RETENTION"
		case has("legal-hold"):
			return r.Method + ".OBJECT_LOCK_LEGALHOLD"
		case has("attributes"):
			return r.Method + ".OBJECT_ATTRIBUTES"
		case r.Method == http.MethodPut && copying:
			return "COPY.OBJECT"
		}
		return r.Method + ".OBJECT"
	}
	switch sub := subResource(r); sub {
	case "":
		return r.Method + ".BUCKET"
	case "delete":
		return r.Method + ".MULTI_OBJECT_DELETE"
	case "policy":
		return r.Method + ".BUCKETPOLICY"
	case "versions":
		return r.Method + ".BUCKETVERSIONS"
	case "logging":
		return r.Method + ".LOGGING_STATUS"
	case "object-lock":
		return r.Method + ".OBJECT_LOCK_CONFIGURATION"
	case "publicAccessBlock":
		return r.Method + ".PUBLIC_ACCESS_BLOCK"
	case "ownershipControls":
		return r.Method + ".OWNERSHIP_CONTROLS"
	case "requestPayment":
		return r.Method + ".REQUEST_PAYMENT"
	case "policyStatus":
		return r.Method + ".POLICY_STATUS"
	default:
		return r.Method + "." + strings.ToUpper(strings.ReplaceAll(sub, "-", "_"))
	}
}

func (a *accessLog) add(bucket, line string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lines == nil {
		a.lines = map[string][]string{}
	}
	a.lines[bucket] = append(a.lines[bucket], line)
}

// keepOnly forgets the lines about every bucket but these.
func (a *accessLog) keepOnly(buckets map[string]bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	maps.DeleteFunc(a.lines, func(name string, _ []string) bool { return !buckets[name] })
}

// deliverAccessLogs writes what is waiting.
func (s *Server) deliverAccessLogs(now time.Time) {
	s.access.mu.Lock()
	waiting := s.access.lines
	s.access.lines = nil
	s.access.mu.Unlock()
	for _, name := range sortedKeys(waiting) {
		b, aerr := s.loadBucket(name)
		if aerr != nil {
			continue
		}
		on := b.logging()
		if on == nil {
			continue
		}
		note := func(status int, why string) {
			s.bus.Publish(core.Event{Kind: "request", Action: "delivery", Cloud: "aws", Method: "PUT",
				Path: "/" + on.TargetBucket + "/" + on.TargetPrefix, Status: status, Note: "access logs of " + name + why})
		}
		target, aerr := s.loadBucket(on.TargetBucket)
		if aerr != nil {
			note(404, ": "+aerr.Message)
			continue
		}
		key := logObjectKey(s.cfg.AccountID, b, on, now)
		if d := s.serviceMay(logDelivery, "s3:PutObject", target.ARN+"/"+key, b.ARN); !d.Allowed {
			note(403, ": "+d.Reason)
			continue
		}
		info := objectInfo{ContentType: "text/plain"}
		if len(on.Grants) > 0 && !target.enforced() {
			info.ACL = append(slices.Clone(on.Grants), s.ownerGrant())
		}
		_, aerr = s.writeObject(target, key, []byte(strings.Join(waiting[name], "\n")+"\n"), info, nil, s.s3InternalCause("ObjectCreated:Put", logDelivery))
		if aerr != nil {
			note(aerr.Status, ": "+aerr.Message)
			continue
		}
		note(200, "")
	}
}

func logObjectKey(account string, b *bucket, on *loggingEnabled, now time.Time) string {
	now = now.UTC()
	name := now.Format("2006-01-02-15-04-05-") + strings.ToUpper(hexID(16))
	if on.KeyFormat != nil && on.KeyFormat.Partitioned != nil {
		return on.TargetPrefix + account + "/" + b.Region + "/" + b.Name + now.Format("/2006/01/02/") + name
	}
	return on.TargetPrefix + name
}

const accessLogEvery = 5 * time.Second

func (s *Server) deliverAccessLogsUntil(done <-chan struct{}) {
	tick := time.NewTicker(accessLogEvery)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			s.deliverAccessLogs(time.Now())
		}
	}
}
