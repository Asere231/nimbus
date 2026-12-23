package aws

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Event notifications: a bucket telling a queue or a function that one of its
// objects changed.
//
// Each configuration names the events it wants, one destination, and maybe a
// prefix and a suffix. A queue gets the message, and a function is invoked
// asynchronously, which means Lambda's retries and dead-letter queue apply.
// S3 has no identity of its own to be allowed by: it is the QUEUE's or the
// FUNCTION's policy that must let s3.amazonaws.com in, and S3 checks when the
// configuration is written.
//
// The message, the events and the rules about filters are from the user
// guide's pages on event notifications, read 2026-12-23.

type notificationXML struct {
	XMLName   xml.Name        `xml:"NotificationConfiguration"`
	Xmlns     string          `xml:"xmlns,attr,omitempty"`
	Topics    []notifyTarget  `xml:"TopicConfiguration"`
	Queues    []notifyTarget  `xml:"QueueConfiguration"`
	Functions []notifyTarget  `xml:"CloudFunctionConfiguration"`
	Bridge    *emptyXMLObject `xml:"EventBridgeConfiguration"`
}

type emptyXMLObject struct{}

type notifyTarget struct {
	ID       string        `xml:"Id"`
	Topic    string        `xml:"Topic,omitempty"`
	Queue    string        `xml:"Queue,omitempty"`
	Function string        `xml:"CloudFunction,omitempty"`
	Events   []string      `xml:"Event"`
	Filter   *notifyFilter `xml:"Filter,omitempty"`
}

type notifyFilter struct {
	Rules []struct {
		Name  string `xml:"Name"`
		Value string `xml:"Value"`
	} `xml:"S3Key>FilterRule"`
}

func (n notifyTarget) arn() string { return n.Queue + n.Function }

// affixes are the prefix and suffix of a filter. Its values are URL-encoded.
func (n notifyTarget) affixes() (prefix, suffix string) {
	if n.Filter == nil {
		return "", ""
	}
	for _, rule := range n.Filter.Rules {
		v, err := url.QueryUnescape(rule.Value)
		if err != nil {
			v = rule.Value
		}
		if strings.EqualFold(rule.Name, "prefix") {
			prefix = v
		} else {
			suffix = v
		}
	}
	return prefix, suffix
}

func eventMatches(wanted, event string) bool {
	wanted = strings.TrimPrefix(wanted, "s3:")
	return wanted == event || strings.HasSuffix(wanted, ":*") && strings.HasPrefix(event, wanted[:len(wanted)-1])
}

func (n notifyTarget) wants(event, key string) bool {
	prefix, suffix := n.affixes()
	return strings.HasPrefix(key, prefix) && strings.HasSuffix(key, suffix) &&
		slices.ContainsFunc(n.Events, func(w string) bool { return eventMatches(w, event) })
}

// s3Events are the events that can be asked for, by family.
var s3Events = map[string][]string{
	"ObjectCreated":       {"Put", "Post", "Copy", "CompleteMultipartUpload"},
	"ObjectRemoved":       {"Delete", "DeleteMarkerCreated"},
	"MultipartUpload":     {"PartUploaded", "PartCopied", "Aborted"},
	"ObjectTagging":       {"Put", "Delete"},
	"ObjectAcl":           {"Put"},
	"ObjectRetention":     {"Put"},
	"LifecycleExpiration": {"Delete", "DeleteMarkerCreated"},
	"Replication": {"OperationFailedReplication", "OperationMissedThreshold",
		"OperationReplicatedAfterThreshold", "OperationNotTracked"},
	"ReducedRedundancyLostObject": nil,
}

// unraised are the ones for things Nimbus refuses to do, so that nobody waits
// for a message that cannot come.
var unraised = map[string]string{
	"ObjectRestore": "restore an archived object", "IntelligentTiering": "move objects between tiers",
	"LifecycleTransition": "move objects between storage classes", "ObjectAnnotation": "keep object annotations",
}

func checkEvent(event string) *apiError {
	family, kind, _ := strings.Cut(strings.TrimPrefix(event, "s3:"), ":")
	if why := unraised[family]; why != "" {
		return errorf(501, "NotImplemented", "Nimbus does not %s, so %s would never be sent", why, event)
	}
	kinds, known := s3Events[family]
	if !strings.HasPrefix(event, "s3:") || !known || !(kind == "*" && kinds != nil || kind == "" && kinds == nil || slices.Contains(kinds, kind)) {
		return errorf(400, "InvalidArgument", "The event '%s' is not supported for notifications", event)
	}
	return nil
}

// overlap is AWS's rule: two configurations may not both be told of one event
// on one key, so for events they share, their prefixes or their suffixes must
// be ones no key can have together.
func (n notifyTarget) overlap(other notifyTarget) bool {
	shared := false
	for _, a := range n.Events {
		for _, b := range other.Events {
			shared = shared || eventMatches(a, strings.TrimPrefix(b, "s3:")) || eventMatches(b, strings.TrimPrefix(a, "s3:"))
		}
	}
	p1, s1 := n.affixes()
	p2, s2 := other.affixes()
	return shared && (strings.HasPrefix(p1, p2) || strings.HasPrefix(p2, p1)) &&
		(strings.HasSuffix(s1, s2) || strings.HasSuffix(s2, s1))
}

// parseNotification reads a configuration, and names what has no name.
func parseNotification(body []byte) (*notificationXML, *apiError) {
	var doc notificationXML
	if aerr := decodeXML(body, "NotificationConfiguration", &doc); aerr != nil {
		return nil, aerr
	}
	if len(doc.Topics) > 0 {
		return nil, errorf(501, "NotImplemented", "Nimbus does not emulate SNS, so it cannot notify %s", doc.Topics[0].Topic)
	}
	if doc.Bridge != nil {
		return nil, errorf(501, "NotImplemented", "Nimbus does not emulate EventBridge, so it cannot send a bucket's events there")
	}
	var all []notifyTarget
	ids := map[string]bool{}
	for _, list := range [][]notifyTarget{doc.Queues, doc.Functions} {
		for i := range list {
			n := &list[i]
			if n.ID == "" {
				n.ID = uuidLike()
			}
			if ids[n.ID] {
				return nil, errorf(400, "InvalidArgument", "Same ID used for multiple configurations. IDs must be unique")
			}
			ids[n.ID] = true
			if n.arn() == "" || len(n.Events) == 0 {
				return nil, malformedXML(fmt.Errorf("a notification needs a destination and an Event"))
			}
			for _, e := range n.Events {
				if aerr := checkEvent(e); aerr != nil {
					return nil, aerr
				}
			}
			if n.Filter != nil {
				seen := map[string]bool{}
				for _, rule := range n.Filter.Rules {
					name := strings.ToLower(rule.Name)
					if name != "prefix" && name != "suffix" || seen[name] {
						return nil, errorf(400, "InvalidArgument", "filter rule name must be either prefix or suffix, and each may be given once")
					}
					seen[name] = true
				}
			}
			for _, other := range all {
				if n.overlap(other) {
					return nil, errorf(400, "InvalidArgument", "Configurations overlap. Configurations on the same bucket cannot share a common event type. (%s and %s)", other.ID, n.ID)
				}
			}
			all = append(all, *n)
		}
	}
	return &doc, nil
}

func (s *Server) putNotification(w http.ResponseWriter, r *http.Request, b *bucket) *apiError {
	body, aerr := readS3Body(r, 1<<20)
	if aerr != nil {
		return aerr
	}
	doc, aerr := parseNotification(body)
	if aerr != nil {
		return aerr
	}
	if !strings.EqualFold(r.Header.Get("x-amz-skip-destination-validation"), "true") {
		var bad []string
		for _, n := range append(slices.Clone(doc.Queues), doc.Functions...) {
			if why := s.notifiable(b, n); why != "" {
				bad = append(bad, n.arn()+": "+why)
			}
		}
		if len(bad) > 0 {
			return errorf(400, "InvalidArgument", "Unable to validate the following destination configurations (%s)", strings.Join(bad, "; "))
		}
	}
	doc.Xmlns = s3Namespace
	kept, err := xml.Marshal(doc)
	if err != nil {
		return errorf(500, "InternalError", "%v", err)
	}
	if aerr := s.writeBucketConfig(w, 200, b.Name, func(b *bucket) *apiError {
		b.keep("notification", kept)
		return nil
	}); aerr != nil {
		return aerr
	}
	test, _ := json.Marshal(map[string]string{"Service": "Amazon S3", "Event": "s3:TestEvent", "Time": lambdaRecordTime(time.Now()),
		"Bucket": b.Name, "RequestId": w.Header().Get("x-amz-request-id"), "HostId": w.Header().Get("x-amz-id-2")})
	for _, n := range doc.Queues {
		s.notify(b, n, test)
	}
	return nil
}

// notifiable is why S3 could not send to a destination, or nothing.
func (s *Server) notifiable(b *bucket, n notifyTarget) string {
	action, exists := "sqs:SendMessage", false
	if n.Queue != "" {
		q, aerr := s.loadQueue(n.Queue[strings.LastIndex(n.Queue, ":")+1:])
		exists = aerr == nil && q.QueueArn == n.Queue
	} else {
		action = "lambda:InvokeFunction"
		_, aerr := s.resolveQualified(lambdaName(n.Function), lambdaQualifier(n.Function, nil))
		exists = aerr == nil && strings.HasPrefix(n.Function, "arn:aws:lambda:")
	}
	if !exists {
		return "The destination does not exist"
	}
	if d := s.serviceMay("s3.amazonaws.com", action, n.arn(), b.ARN); !d.Allowed {
		return "Permissions on the destination do not allow S3 to publish notifications from this bucket (" + d.Reason + ")"
	}
	return ""
}

// --- the events -------------------------------------------------------------

type uploadEventData struct {
	UploadID   string `json:"uploadId"`
	PartNumber int    `json:"partNumber,omitempty"`
	PartSize   *int   `json:"partSize,omitempty"`
	PartETag   string `json:"partETag,omitempty"`
}

type s3EventObject struct {
	Key       string `json:"key"`
	Size      *int64 `json:"size,omitempty"`
	ETag      string `json:"eTag,omitempty"`
	VersionID string `json:"versionId,omitempty"`
	Sequencer string `json:"sequencer,omitempty"`
}

// raise tells the bucket's notifications of a change. Nothing is sent for a
// bucket that has none.
func (s *Server) raise(b *bucket, info objectInfo, cause s3Cause) {
	raw := b.document("notification")
	if raw == "" || cause.event == "" {
		return
	}
	var doc notificationXML
	if xml.Unmarshal([]byte(raw), &doc) != nil {
		return
	}
	object := s3EventObject{Key: strings.ReplaceAll(url.QueryEscape(info.Key), "%2F", "/"), ETag: strings.Trim(info.ETag, `"`)}
	if b.Versioning != "" {
		object.VersionID = info.VersionID
	}
	if !strings.HasPrefix(cause.event, "ObjectRemoved") && !strings.HasPrefix(cause.event, "LifecycleExpiration") {
		object.Size = &info.Size
	}
	if info.DeleteMarker {
		object.Size, object.ETag = nil, ""
	}
	object.Sequencer = s.nextSequencer()
	for _, n := range append(slices.Clone(doc.Queues), doc.Functions...) {
		if !n.wants(cause.event, info.Key) {
			continue
		}
		record := map[string]any{
			"eventVersion": "2.7", "eventSource": "aws:s3", "awsRegion": b.Region, "eventTime": lambdaRecordTime(time.Now()),
			"eventName":         cause.event,
			"userIdentity":      map[string]string{"principalId": cause.principal},
			"requestParameters": map[string]string{"sourceIPAddress": cause.sourceIP},
			"responseElements":  map[string]string{"x-amz-request-id": cause.requestID, "x-amz-id-2": s3HostID(cause.requestID)},
			"s3": map[string]any{
				"s3SchemaVersion": "1.0", "configurationId": n.ID, "object": object,
				"bucket": map[string]any{"name": b.Name, "arn": b.ARN, "ownerIdentity": map[string]string{"principalId": s.s3OwnerID()}},
			},
		}
		if cause.upload != nil {
			record["multipartUploadEventData"] = cause.upload
		}
		if info.Lock != nil && strings.HasPrefix(cause.event, "ObjectRetention") {
			record["objectRetentionEventData"] = map[string]any{"mode": info.Lock.Mode, "retainUntilDate": info.Lock.Until}
		}
		payload, err := json.Marshal(map[string]any{"Records": []any{record}})
		if err != nil {
			continue
		}
		s.notify(b, n, payload)
	}
}

// notify sends one message, and says in the activity feed how it went. One
// that cannot be delivered is lost, as AWS's is.
func (s *Server) notify(b *bucket, n notifyTarget, payload []byte) {
	status, note := 200, ""
	switch why := s.notifiable(b, n); {
	case why != "":
		status, note = 403, why
	case n.Queue != "":
		q, aerr := s.loadQueue(n.Queue[strings.LastIndex(n.Queue, ":")+1:])
		if aerr != nil {
			status, note = 404, aerr.Message
		} else if len(payload) > queueLimit(q) {
			status, note = 400, "larger than the queue takes"
		} else {
			s.queues.send(q.QueueName, newSQSMessage(string(payload), nil, nil), q.seconds("DelaySeconds"))
		}
	default:
		if aerr := s.enqueueEvent(n.Function, uuidLike(), payload); aerr != nil {
			status, note = aerr.Status, aerr.Message
		}
	}
	s.bus.Publish(core.Event{Kind: "request", Action: "notification", Cloud: "aws", Method: "POST",
		Path: n.arn(), Status: status, Note: strings.TrimSuffix("s3 "+b.Name+" to "+n.arn()+": "+note, ": ")})
}

// s3HostID is the x-amz-id-2 that goes with a request id.
func s3HostID(requestID string) string { return stableID("s3-host/"+requestID, 64) }
