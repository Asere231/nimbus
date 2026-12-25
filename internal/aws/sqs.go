package aws

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/core"
)

// SQS standard queues.
//
// JSON 1.0 with the action in X-Amz-Target, like DynamoDB. Every client since
// late 2023 speaks it; the Query protocol SQS had before is refused by name.
//
// A queue holds messages that somebody RECEIVES and then deletes. A receive
// only hides a message, for the visibility timeout; one whose reader dies
// comes back by itself, which is the whole reason the two are separate calls.
//
// FIFO queues are refused by name. Nothing is encrypted: the encryption
// attributes are kept and returned, as a bucket's are.
//
// The numbers are from API_SetQueueAttributes and API_SendMessage in the SQS
// API reference, read 2026-12-23.

const (
	typeQueue       = "AWS::SQS::Queue"
	sqsTargetPrefix = "AmazonSQS."
	maxLongPoll     = 20
)

type sqsQueue struct {
	QueueName    string            `json:"queueName"`
	QueueArn     string            `json:"queueArn"`
	Attributes   map[string]string `json:"attributes"`
	Tags         map[string]string `json:"tags,omitempty"`
	Created      int64             `json:"createdTimestamp"`
	LastModified int64             `json:"lastModifiedTimestamp"`
}

// sqsNumbers are the numeric attributes: the least, the most and the default.
var sqsNumbers = map[string][3]int{
	"DelaySeconds":                  {0, 900, 0},
	"MaximumMessageSize":            {1024, 1048576, 1048576},
	"MessageRetentionPeriod":        {60, 1209600, 345600},
	"ReceiveMessageWaitTimeSeconds": {0, maxLongPoll, 0},
	"VisibilityTimeout":             {0, 43200, 30},
	"KmsDataKeyReusePeriodSeconds":  {60, 86400, 300},
}

// sqsFIFOOnly are the attributes that only a FIFO queue may have.
var sqsFIFOOnly = map[string]bool{"FifoQueue": true, "ContentBasedDeduplication": true,
	"DeduplicationScope": true, "FifoThroughputLimit": true}

func (s *Server) queueARN(name string) string {
	return arn("sqs", s.cfg.Region, s.cfg.AccountID, name)
}

// queueURL is built from the address the request came in on. Some SDKs send
// their next request to the URL rather than to the endpoint, and from inside
// a container localhost is the container.
func (s *Server) queueURL(r *http.Request, name string) string {
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	return scheme + r.Host + "/" + s.cfg.AccountID + "/" + name
}

// queueNameOf is the queue a URL names. Only its end counts: the host is
// however the client reached us.
func queueNameOf(url string) string { return url[strings.LastIndex(url, "/")+1:] }

func objMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// --- errors -----------------------------------------------------------------

// sqsQueryCodes are the shapes whose old Query code is another word. Clients
// still report that one, from x-amzn-query-error.
var sqsQueryCodes = map[string]string{
	"QueueDoesNotExist":              "AWS.SimpleQueueService.NonExistentQueue",
	"QueueNameExists":                "QueueAlreadyExists",
	"UnsupportedOperation":           "AWS.SimpleQueueService.UnsupportedOperation",
	"PurgeQueueInProgress":           "AWS.SimpleQueueService.PurgeQueueInProgress",
	"MessageNotInflight":             "AWS.SimpleQueueService.MessageNotInflight",
	"EmptyBatchRequest":              "AWS.SimpleQueueService.EmptyBatchRequest",
	"TooManyEntriesInBatchRequest":   "AWS.SimpleQueueService.TooManyEntriesInBatchRequest",
	"BatchEntryIdsNotDistinct":       "AWS.SimpleQueueService.BatchEntryIdsNotDistinct",
	"BatchRequestTooLong":            "AWS.SimpleQueueService.BatchRequestTooLong",
	"InvalidBatchEntryId":            "AWS.SimpleQueueService.InvalidBatchEntryId",
	"InvalidParameterValueException": "InvalidParameterValue",
	"MissingParameterException":      "MissingParameter",
}

func sqsQueryCode(shape string) string {
	if code, ok := sqsQueryCodes[shape]; ok {
		return code
	}
	return shape
}

func writeSQSError(w http.ResponseWriter, e *apiError) {
	status := e.Status
	if status == 0 {
		status = 400
	}
	w.Header().Set("x-amzn-query-error", sqsQueryCode(e.Code)+";Sender")
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": "com.amazonaws.sqs#" + e.Code, "message": e.Message})
}

func sqsBadValue(value, parameter, reason string) *apiError {
	return errorf(400, "InvalidParameterValueException", "Value %s for parameter %s is invalid. Reason: %s", value, parameter, reason)
}

// --- routing ----------------------------------------------------------------

func (s *Server) serveSQS(w http.ResponseWriter, r *http.Request) string {
	target := r.Header.Get("X-Amz-Target")
	action, ok := strings.CutPrefix(target, sqsTargetPrefix)
	if !ok {
		writeError(w, "", errorf(400, "InvalidAction", "Nimbus speaks SQS's JSON protocol, and this request uses the older Query one: update the client"))
		return "sqs: a request in the Query protocol"
	}
	var req map[string]any
	if err := readJSON(r, &req); err != nil {
		writeSQSError(w, errorf(400, "SerializationException", "%v", err))
		return "sqs: unreadable body"
	}
	out, aerr := s.sqsAction(r, action, req)
	if aerr != nil {
		writeSQSError(w, aerr)
		return "sqs " + action + ": " + aerr.Code
	}
	writeJSON(w, 200, out)
	return ""
}

func (s *Server) sqsAction(r *http.Request, action string, req map[string]any) (any, *apiError) {
	empty := map[string]any{}
	switch action {
	case "CreateQueue":
		return s.createQueue(r, req)
	case "ListQueues":
		return s.listQueues(r, req)
	}
	name := queueNameOf(str(req["QueueUrl"]))
	if action == "GetQueueUrl" {
		name = str(req["QueueName"])
	}
	q, aerr := s.loadQueue(name)
	if aerr != nil {
		return nil, aerr
	}
	s.reached(r, q.QueueArn)
	switch action {
	case "GetQueueUrl":
		return map[string]any{"QueueUrl": s.queueURL(r, q.QueueName)}, nil
	case "GetQueueAttributes":
		return s.getQueueAttributes(q, stringList(req["AttributeNames"]))
	case "SetQueueAttributes":
		return empty, s.setQueueAttributes(q, stringMap(req["Attributes"]))
	case "DeleteQueue":
		_, _ = s.store.Delete(q.QueueArn)
		s.queues.drop(q.QueueName)
		return empty, nil
	case "PurgeQueue":
		s.queues.purge(q.QueueName)
		return empty, nil
	case "ListQueueTags":
		return map[string]any{"Tags": q.Tags}, nil
	case "TagQueue":
		return empty, s.updateQueue(q.QueueArn, func(q *sqsQueue) {
			for k, v := range stringMap(req["Tags"]) {
				q.Tags[k] = v
			}
		})
	case "UntagQueue":
		return empty, s.updateQueue(q.QueueArn, func(q *sqsQueue) {
			for _, k := range stringList(req["TagKeys"]) {
				delete(q.Tags, k)
			}
		})
	case "ListDeadLetterSourceQueues":
		urls := []string{}
		for _, other := range s.allQueues() {
			if dead, _ := redriveOf(other); dead == q.QueueArn {
				urls = append(urls, s.queueURL(r, other.QueueName))
			}
		}
		return map[string]any{"queueUrls": urls}, nil
	case "SendMessage":
		return s.sendMessage(q, req)
	case "SendMessageBatch":
		return s.sqsBatch(req, func(entry map[string]any) (map[string]any, *apiError) { return s.sendMessage(q, entry) })
	case "ReceiveMessage":
		return s.receiveMessages(r.Context(), q, req)
	case "DeleteMessage":
		return empty, s.deleteMessage(q, req)
	case "DeleteMessageBatch":
		return s.sqsBatch(req, func(entry map[string]any) (map[string]any, *apiError) {
			return map[string]any{}, s.deleteMessage(q, entry)
		})
	case "ChangeMessageVisibility":
		return empty, s.changeVisibility(q, req)
	case "ChangeMessageVisibilityBatch":
		return s.sqsBatch(req, func(entry map[string]any) (map[string]any, *apiError) {
			return map[string]any{}, s.changeVisibility(q, entry)
		})
	}
	return nil, invalidAction("SQS", action)
}

// --- the queue --------------------------------------------------------------

func (s *Server) loadQueue(name string) (*sqsQueue, *apiError) {
	var q sqsQueue
	if name == "" || !s.loadResource(s.queueARN(name), &q) || q.QueueName != name {
		return nil, errorf(400, "QueueDoesNotExist", "The specified queue does not exist.")
	}
	return &q, nil
}

func (s *Server) allQueues() []*sqsQueue {
	var out []*sqsQueue
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == typeQueue }) {
		var q sqsQueue
		if json.Unmarshal(res.Body, &q) == nil {
			out = append(out, &q)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].QueueName < out[j].QueueName })
	return out
}

// updateTyped changes a resource through its Go type, in one step.
func updateTyped[T any](s *Server, id string, change func(*T)) error {
	return s.store.Update(id, func(body map[string]any) error {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		var v T
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		change(&v)
		if raw, err = json.Marshal(v); err != nil {
			return err
		}
		var next map[string]any
		if err := json.Unmarshal(raw, &next); err != nil {
			return err
		}
		clear(body)
		for k, x := range next {
			body[k] = x
		}
		return nil
	})
}

func (s *Server) updateQueue(id string, change func(q *sqsQueue)) *apiError {
	err := updateTyped(s, id, func(q *sqsQueue) {
		if q.Tags == nil {
			q.Tags = map[string]string{}
		}
		change(q)
		q.LastModified = time.Now().Unix()
	})
	if err != nil {
		return errorf(400, "QueueDoesNotExist", "The specified queue does not exist.")
	}
	return nil
}

var queueNameShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

func (s *Server) createQueue(r *http.Request, req map[string]any) (any, *apiError) {
	name, attributes := str(req["QueueName"]), stringMap(req["Attributes"])
	if strings.HasSuffix(name, ".fifo") || attributes["FifoQueue"] == "true" {
		return nil, errorf(400, "UnsupportedOperation", "Nimbus has standard queues only, and %s is a FIFO one", name)
	}
	if !queueNameShape.MatchString(name) {
		return nil, errorf(400, "InvalidParameterValueException", "Can only include alphanumeric characters, hyphens, or underscores. 1 to 80 in length")
	}
	if existing, aerr := s.loadQueue(name); aerr == nil {
		// Asking again for the same queue is not an error; asking for another
		// one under its name is. Only what the request names is compared.
		for k, v := range attributes {
			if queueAttribute(existing, k) != v {
				return nil, errorf(400, "QueueNameExists", "A queue already exists with the same name and a different value for attribute %s", k)
			}
		}
		return map[string]any{"QueueUrl": s.queueURL(r, name)}, nil
	}
	if aerr := s.checkQueueAttributes(attributes); aerr != nil {
		return nil, aerr
	}
	now := time.Now().Unix()
	q := &sqsQueue{QueueName: name, QueueArn: s.queueARN(name), Attributes: nonEmpty(attributes),
		Tags: stringMap(req["tags"]), Created: now, LastModified: now}
	body, _ := json.Marshal(q)
	s.store.Put(&core.Resource{Cloud: "aws", ID: q.QueueArn, Type: typeQueue, Name: name,
		ParentID: s.accountARN(), Location: s.cfg.Region, Backing: "real", Body: body})
	return map[string]any{"QueueUrl": s.queueURL(r, name)}, nil
}

// nonEmpty drops what was sent as "", which is how a client clears one.
func nonEmpty(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// checkQueueAttributes refuses what the queue could not act on.
func (s *Server) checkQueueAttributes(attributes map[string]string) *apiError {
	for k, v := range attributes {
		bad := errorf(400, "InvalidAttributeValue", "Invalid value for the parameter %s.", k)
		limits, number := sqsNumbers[k]
		switch {
		case number:
			if n, err := strconv.Atoi(v); err != nil || n < limits[0] || n > limits[1] {
				return bad
			}
		case sqsFIFOOnly[k]:
			if v != "" && v != "false" {
				return errorf(400, "UnsupportedOperation", "Nimbus has standard queues only, and %s belongs to a FIFO one", k)
			}
		case k == "Policy", k == "RedriveAllowPolicy":
			if v != "" && !json.Valid([]byte(v)) {
				return bad
			}
		case k == "RedrivePolicy":
			if v == "" {
				continue
			}
			dead, times := redriveOf(&sqsQueue{Attributes: map[string]string{k: v}})
			if dead == "" || times < 1 || times > 1000 {
				return errorf(400, "InvalidAttributeValue", "Value %s for parameter RedrivePolicy is invalid. Reason: it needs a deadLetterTargetArn and a maxReceiveCount from 1 to 1000.", v)
			}
			target, aerr := s.loadQueue(dead[strings.LastIndex(dead, ":")+1:])
			if aerr != nil || target.QueueArn != dead {
				return errorf(400, "InvalidAttributeValue", "Value %s for parameter RedrivePolicy is invalid. Reason: Dead letter target does not exist.", v)
			}
		case k == "KmsMasterKeyId", k == "SqsManagedSseEnabled":
		default:
			return errorf(400, "InvalidAttributeName", "Unknown Attribute %s.", k)
		}
	}
	return nil
}

// redriveOf reads a queue's RedrivePolicy. maxReceiveCount arrives as a
// number or as a string.
func redriveOf(q *sqsQueue) (deadARN string, maxReceives int) {
	var doc struct {
		Target string          `json:"deadLetterTargetArn"`
		Count  json.RawMessage `json:"maxReceiveCount"`
	}
	if json.Unmarshal([]byte(q.Attributes["RedrivePolicy"]), &doc) != nil {
		return "", 0
	}
	n, _ := strconv.Atoi(strings.Trim(string(doc.Count), `"`))
	return doc.Target, n
}

func (s *Server) setQueueAttributes(q *sqsQueue, attributes map[string]string) *apiError {
	if aerr := s.checkQueueAttributes(attributes); aerr != nil {
		return aerr
	}
	return s.updateQueue(q.QueueArn, func(q *sqsQueue) {
		if q.Attributes == nil {
			q.Attributes = map[string]string{}
		}
		for k, v := range attributes {
			if v == "" {
				delete(q.Attributes, k)
				continue
			}
			q.Attributes[k] = v
		}
	})
}

// queueAttribute is one stored attribute, or its default.
func queueAttribute(q *sqsQueue, name string) string {
	if v, ok := q.Attributes[name]; ok {
		return v
	}
	if limits, ok := sqsNumbers[name]; ok && (name != "KmsDataKeyReusePeriodSeconds" || q.Attributes["KmsMasterKeyId"] != "") {
		return strconv.Itoa(limits[2])
	}
	if name == "SqsManagedSseEnabled" {
		// On unless a KMS key or the client says otherwise.
		return strconv.FormatBool(q.Attributes["KmsMasterKeyId"] == "")
	}
	return ""
}

func queueLimit(q *sqsQueue) int {
	limit, _ := strconv.Atoi(queueAttribute(q, "MaximumMessageSize"))
	return limit
}

func (q *sqsQueue) seconds(name string) time.Duration {
	n, _ := strconv.Atoi(queueAttribute(q, name))
	return time.Duration(n) * time.Second
}

func (s *Server) getQueueAttributes(q *sqsQueue, names []string) (any, *apiError) {
	visible, inFlight, delayed := s.queues.counts(q.QueueName, q.seconds("MessageRetentionPeriod"))
	all := map[string]string{
		"QueueArn":                              q.QueueArn,
		"CreatedTimestamp":                      strconv.FormatInt(q.Created, 10),
		"LastModifiedTimestamp":                 strconv.FormatInt(q.LastModified, 10),
		"ApproximateNumberOfMessages":           strconv.Itoa(visible),
		"ApproximateNumberOfMessagesNotVisible": strconv.Itoa(inFlight),
		"ApproximateNumberOfMessagesDelayed":    strconv.Itoa(delayed),
	}
	for name := range sqsNumbers {
		all[name] = queueAttribute(q, name)
	}
	for _, name := range []string{"Policy", "RedrivePolicy", "RedriveAllowPolicy", "KmsMasterKeyId", "SqsManagedSseEnabled"} {
		all[name] = queueAttribute(q, name)
	}
	out := map[string]string{}
	for _, name := range names {
		if name == "All" {
			return map[string]any{"Attributes": nonEmpty(all)}, nil
		}
		v, known := all[name]
		if !known && !sqsFIFOOnly[name] {
			return nil, errorf(400, "InvalidAttributeName", "Unknown Attribute %s.", name)
		}
		if v != "" {
			out[name] = v
		}
	}
	return map[string]any{"Attributes": out}, nil
}

func (s *Server) listQueues(r *http.Request, req map[string]any) (any, *apiError) {
	urls := []string{}
	for _, q := range s.allQueues() {
		if strings.HasPrefix(q.QueueName, str(req["QueueNamePrefix"])) {
			urls = append(urls, s.queueURL(r, q.QueueName))
		}
	}
	limit, aerr := sqsNumber(req, "MaxResults", 1, 1000, 0)
	if aerr != nil {
		return nil, aerr
	}
	if after := str(req["NextToken"]); after != "" {
		for len(urls) > 0 && queueNameOf(urls[0]) <= after {
			urls = urls[1:]
		}
	}
	out := map[string]any{"QueueUrls": urls}
	if limit > 0 && len(urls) > limit {
		out["QueueUrls"], out["NextToken"] = urls[:limit], queueNameOf(urls[limit-1])
	}
	return out, nil
}

// --- messages ---------------------------------------------------------------

// sqsNumber reads an optional whole number within its range.
func sqsNumber(req map[string]any, name string, least, most, fallback int) (int, *apiError) {
	v, sent := req[name]
	if !sent || v == nil {
		return fallback, nil
	}
	n, ok := v.(float64)
	if !ok || n != float64(int(n)) || int(n) < least || int(n) > most {
		return 0, sqsBadValue(sprintf("%v", v), name, sprintf("Must be between %d and %d.", least, most))
	}
	return int(n), nil
}

func (s *Server) sendMessage(q *sqsQueue, req map[string]any) (map[string]any, *apiError) {
	body := str(req["MessageBody"])
	if body == "" {
		return nil, errorf(400, "MissingParameterException", "The request must contain the parameter MessageBody.")
	}
	delay, aerr := sqsNumber(req, "DelaySeconds", 0, 900, int(q.seconds("DelaySeconds")/time.Second))
	if aerr != nil {
		return nil, aerr
	}
	if str(req["MessageDeduplicationId"]) != "" {
		return nil, sqsBadValue(str(req["MessageDeduplicationId"]), "MessageDeduplicationId", "The request includes a parameter that is not valid for this queue type.")
	}
	attributes := objMap(req["MessageAttributes"])
	size := len(body)
	for name, v := range attributes {
		a := objMap(v)
		kind, _, _ := strings.Cut(str(a["DataType"]), ".")
		value := str(a["StringValue"])
		if kind == "Binary" {
			value = str(a["BinaryValue"])
		}
		if (kind != "String" && kind != "Number" && kind != "Binary") || value == "" {
			return nil, errorf(400, "InvalidParameterValueException", "The message attribute '%s' must contain a non-empty value of type String, Number or Binary.", name)
		}
		size += len(name) + len(str(a["DataType"])) + len(value)
	}
	if limit := queueLimit(q); size > limit {
		return nil, errorf(400, "InvalidParameterValueException", "One or more parameters are invalid. Reason: Message must be shorter than %d bytes.", limit)
	}
	msg := newSQSMessage(body, attributes, objMap(req["MessageSystemAttributes"]))
	s.queues.send(q.QueueName, msg, time.Duration(delay)*time.Second)
	out := map[string]any{"MessageId": msg.ID, "MD5OfMessageBody": md5Hex([]byte(body))}
	if len(attributes) > 0 {
		out["MD5OfMessageAttributes"] = md5OfAttributes(attributes)
	}
	return out, nil
}

func (s *Server) receiveMessages(ctx context.Context, q *sqsQueue, req map[string]any) (any, *apiError) {
	limit, aerr := sqsNumber(req, "MaxNumberOfMessages", 1, 10, 1)
	if aerr != nil {
		return nil, aerr
	}
	hide, aerr := sqsNumber(req, "VisibilityTimeout", 0, 43200, int(q.seconds("VisibilityTimeout")/time.Second))
	if aerr != nil {
		return nil, aerr
	}
	wait, aerr := sqsNumber(req, "WaitTimeSeconds", 0, maxLongPoll, int(q.seconds("ReceiveMessageWaitTimeSeconds")/time.Second))
	if aerr != nil {
		return nil, aerr
	}
	how := taking{max: limit, visibility: time.Duration(hide) * time.Second, retention: q.seconds("MessageRetentionPeriod")}
	if dead, times := redriveOf(q); dead != "" {
		// Gone since it was named: the messages stay where they are.
		if target, aerr := s.loadQueue(dead[strings.LastIndex(dead, ":")+1:]); aerr == nil {
			how.deadQueue, how.maxReceives = target.QueueName, times
		}
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		arrived := s.queues.waitFor()
		got := s.queues.receive(q.QueueName, how)
		left := time.Until(deadline)
		if len(got) > 0 || left <= 0 {
			return map[string]any{"Messages": receivedJSON(got, req)}, nil
		}
		// A message may also become visible with nothing sent.
		select {
		case <-arrived:
		case <-time.After(min(left, 250*time.Millisecond)):
		case <-ctx.Done():
			return map[string]any{}, nil
		case <-s.life.Done():
			return map[string]any{}, nil
		}
		if !s.store.Exists(q.QueueArn) {
			return nil, errorf(400, "QueueDoesNotExist", "The specified queue does not exist.")
		}
	}
}

func receivedJSON(got []sqsMessage, req map[string]any) []any {
	system := append(stringList(req["AttributeNames"]), stringList(req["MessageSystemAttributeNames"])...)
	wanted := stringList(req["MessageAttributeNames"])
	out := []any{}
	for _, m := range got {
		doc := map[string]any{"MessageId": m.ID, "ReceiptHandle": m.Receipt, "Body": m.Body, "MD5OfBody": md5Hex([]byte(m.Body))}
		facts := map[string]string{
			"SentTimestamp":                    strconv.FormatInt(m.Sent.UnixMilli(), 10),
			"ApproximateReceiveCount":          strconv.Itoa(m.Receives),
			"ApproximateFirstReceiveTimestamp": strconv.FormatInt(m.First.UnixMilli(), 10),
			"AWSTraceHeader":                   str(objMap(m.System["AWSTraceHeader"])["StringValue"]),
		}
		shown := map[string]string{}
		for name, v := range facts {
			if v != "" && (containsString(system, "All") || containsString(system, name)) {
				shown[name] = v
			}
		}
		if len(shown) > 0 {
			doc["Attributes"] = shown
		}
		attributes := map[string]any{}
		for name, v := range m.Attributes {
			for _, w := range wanted {
				prefix, wild := strings.CutSuffix(w, ".*")
				if w == "All" || w == name || wild && strings.HasPrefix(name, prefix) {
					attributes[name] = v
				}
			}
		}
		if len(attributes) > 0 {
			doc["MessageAttributes"], doc["MD5OfMessageAttributes"] = attributes, md5OfAttributes(attributes)
		}
		out = append(out, doc)
	}
	return out
}

func (s *Server) deleteMessage(q *sqsQueue, req map[string]any) *apiError {
	receipt := str(req["ReceiptHandle"])
	if !receiptIsFor(q.QueueName, receipt) {
		return errorf(400, "ReceiptHandleIsInvalid", "The input receipt handle %q is not a valid receipt handle.", receipt)
	}
	// Already gone, or received again since: a success that deletes nothing.
	s.queues.remove(q.QueueName, receipt)
	return nil
}

func (s *Server) changeVisibility(q *sqsQueue, req map[string]any) *apiError {
	receipt := str(req["ReceiptHandle"])
	if !receiptIsFor(q.QueueName, receipt) {
		return errorf(400, "ReceiptHandleIsInvalid", "The input receipt handle %q is not a valid receipt handle.", receipt)
	}
	hide, aerr := sqsNumber(req, "VisibilityTimeout", 0, 43200, 0)
	if aerr != nil {
		return aerr
	}
	inFlight := false
	s.queues.withReceipt(q.QueueName, receipt, func(m *sqsMessage, now time.Time) bool {
		if inFlight = now.Before(m.Visible); inFlight {
			m.Visible = now.Add(time.Duration(hide) * time.Second)
		}
		return false
	})
	if !inFlight {
		return errorf(400, "MessageNotInflight", "The message referred to isn't in flight.")
	}
	return nil
}

var batchIDShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

// sqsBatch does one thing to each of up to ten entries, and says how each
// went: a batch with a failure in it is still a 200.
func (s *Server) sqsBatch(req map[string]any, one func(map[string]any) (map[string]any, *apiError)) (any, *apiError) {
	entries := objList(req["Entries"])
	if len(entries) == 0 {
		return nil, errorf(400, "EmptyBatchRequest", "There should be at least one entry in the request.")
	}
	if len(entries) > 10 {
		return nil, errorf(400, "TooManyEntriesInBatchRequest", "Maximum number of entries per request are 10. You have sent %d.", len(entries))
	}
	seen, size := map[string]bool{}, 0
	for _, e := range entries {
		id := str(e["Id"])
		if !batchIDShape.MatchString(id) {
			return nil, errorf(400, "InvalidBatchEntryId", "A batch entry id can only contain alphanumeric characters, hyphens and underscores. It can be at most 80 letters long.")
		}
		if seen[id] {
			return nil, errorf(400, "BatchEntryIdsNotDistinct", "Id %s repeated.", id)
		}
		seen[id] = true
		size += len(str(e["MessageBody"]))
	}
	if size > 1048576 {
		return nil, errorf(400, "BatchRequestTooLong", "Batch requests cannot be longer than 1048576 bytes. You have sent %d bytes.", size)
	}
	ok, failed := []any{}, []any{}
	for _, e := range entries {
		doc, aerr := one(e)
		if aerr != nil {
			failed = append(failed, map[string]any{"Id": e["Id"], "SenderFault": true, "Code": sqsQueryCode(aerr.Code), "Message": aerr.Message})
			continue
		}
		doc["Id"] = e["Id"]
		ok = append(ok, doc)
	}
	return map[string]any{"Successful": ok, "Failed": failed}, nil
}

func md5Hex(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

// md5OfAttributes is the digest a client compares with its own: the
// attributes sorted by name, each as its name, its type, a byte for how the
// value travels and the value, every length in four big-endian bytes ("Amazon
// SQS message metadata", read 2026-12-23).
func md5OfAttributes(attributes map[string]any) string {
	names := make([]string, 0, len(attributes))
	for name := range attributes {
		names = append(names, name)
	}
	sort.Strings(names)
	var b []byte
	field := func(v []byte) { b = append(binary.BigEndian.AppendUint32(b, uint32(len(v))), v...) }
	for _, name := range names {
		a := objMap(attributes[name])
		kind := str(a["DataType"])
		field([]byte(name))
		field([]byte(kind))
		if strings.HasPrefix(kind, "Binary") {
			raw, _ := base64.StdEncoding.DecodeString(str(a["BinaryValue"]))
			b = append(b, 2)
			field(raw)
			continue
		}
		b = append(b, 1)
		field([]byte(str(a["StringValue"])))
	}
	return md5Hex(b)
}

// startQueueFlusher saves changed queues every second, with --persist.
func (s *Server) startQueueFlusher(ctx context.Context) {
	if s.queues.dir == "" {
		return
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return // Shutdown's own flush is the last one
		case <-t.C:
			s.queues.flush()
			s.events.flush()
		}
	}
}

// --- who may ----------------------------------------------------------------

// sqsTarget: a queue, by its URL or its name. A batch needs the permission of
// the single call (AWS's service reference for sqs, read 2026-12-23).
func (s *Server) sqsTarget(r *http.Request) (target, bool) {
	action, body := jsonCall(r)
	if action == "" {
		return target{}, false
	}
	name := queueNameOf(str(body["QueueUrl"]))
	t := tagging{}
	switch action {
	case "ListQueues":
		return target{Action: "sqs:ListQueues", Resource: "*"}, true
	case "CreateQueue":
		name, t.Tags = str(body["QueueName"]), sortedTags(stringMap(body["tags"]))
	case "GetQueueUrl":
		name = str(body["QueueName"])
	case "TagQueue":
		t.Tags = sortedTags(stringMap(body["Tags"]))
	case "UntagQueue":
		t.Removes = stringList(body["TagKeys"])
	}
	if name == "" {
		name = "*"
	}
	return target{Action: "sqs:" + strings.TrimSuffix(action, "Batch"), Resource: s.queueARN(name), Tagging: sameTags(t)}, true
}

// serviceMay asks a resource's own policy whether an AWS service may act on
// it for a source: S3 putting an event on a queue for a bucket. Like every
// permission it decides only under --enforce-iam.
func (s *Server) serviceMay(service, action, resource, source string) authz.Decision {
	if !s.cfg.EnforceIAM {
		return authz.Decision{Allowed: true}
	}
	p := authz.Principal{ID: service, Name: service, Kind: serviceKind}
	return s.decide(caller{Principal: p}, action, resource, s.serviceContext(p, source))
}

func (s *Server) serviceContext(p authz.Principal, source string) map[string]string {
	ctx := s.explainContext(p)
	ctx["aws:SourceArn"], ctx["aws:SourceAccount"] = source, s.cfg.AccountID
	return ctx
}

// roleMay asks what a role may do, for the things a service does under one:
// Lambda sending a failed event on.
func (s *Server) roleMay(role, action, resource string) authz.Decision {
	if !s.cfg.EnforceIAM {
		return authz.Decision{Allowed: true}
	}
	c, ok := s.callerForKey(sessionKeyFor(role))
	if !ok {
		return authz.Decision{Reason: "the role " + role + " does not exist"}
	}
	return s.decide(c, action, resource, s.explainContext(c.Principal))
}
