package aws

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// bucketAndQueue is a versioned bucket called demo whose events go to a queue.
func bucketAndQueue(t *testing.T, s *Server, config string) {
	t.Helper()
	makeBucket(t, s, "demo")
	s3req(t, s, "PUT", "/demo?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	if _, aerr := s.createTestQueue("jobs"); aerr != nil {
		t.Fatal(aerr.Message)
	}
	if w := s3req(t, s, "PUT", "/demo?notification", config); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func (s *Server) createTestQueue(name string) (*sqsQueue, *apiError) {
	q := &sqsQueue{QueueName: name, QueueArn: s.queueARN(name), Attributes: map[string]string{}}
	s.saveTestQueue(q)
	return q, nil
}

func (s *Server) saveTestQueue(q *sqsQueue) {
	body, _ := json.Marshal(q)
	s.store.Put(&core.Resource{Cloud: "aws", ID: q.QueueArn, Type: typeQueue, Name: q.QueueName, ParentID: s.accountARN(), Body: body})
}

// drain is every message in a queue.
func drain(s *Server, queue string) (out []string) {
	for {
		got := s.queues.receive(queue, taking{max: 10, visibility: time.Hour})
		if len(got) == 0 {
			return out
		}
		for _, m := range got {
			out = append(out, m.Body)
		}
	}
}

const allToJobs = `<NotificationConfiguration><QueueConfiguration><Id>all</Id><Queue>arn:aws:sqs:us-east-1:000000000000:jobs</Queue>` +
	`<Event>s3:ObjectCreated:*</Event><Event>s3:ObjectRemoved:*</Event><Event>s3:ObjectTagging:*</Event><Event>s3:MultipartUpload:*</Event></QueueConfiguration></NotificationConfiguration>`

func TestABucketsEventsReachAQueue(t *testing.T) {
	s := newTestServer(t)
	bucketAndQueue(t, s, allToJobs)
	if got := drain(s, "jobs"); len(got) != 1 || !strings.Contains(got[0], `"s3:TestEvent"`) {
		t.Fatalf("the test message: %v", got)
	}
	first := s3req(t, s, "PUT", "/demo/a%20b.txt", "hello")
	s3req(t, s, "PUT", "/demo/copy", "", "x-amz-copy-source", "demo/a%20b.txt")
	s3req(t, s, "PUT", "/demo/copy?tagging", `<Tagging><TagSet><Tag><Key>a</Key><Value>b</Value></Tag></TagSet></Tagging>`)
	s3req(t, s, "DELETE", "/demo/copy", "")
	s3req(t, s, "DELETE", "/demo/a%20b.txt?versionId="+first.Header().Get("x-amz-version-id"), "")
	s3req(t, s, "DELETE", "/demo/never", "")
	s3req(t, s, "POST", "/demo?delete", `<Delete><Object><Key>copy</Key></Object></Delete>`)
	id := initiateUpload(t, s, "demo", "big")
	part := uploadPart(t, s, "demo", "big", id, 1, "part")
	completeUpload(t, s, "demo", "big", id, []string{part})

	var names []string
	last := ""
	for i, body := range drain(s, "jobs") {
		var doc struct {
			Records []struct {
				EventName, EventSource, EventVersion string
				ResponseElements                     map[string]string
				S3                                   struct {
					ConfigurationID string `json:"configurationId"`
					Object          struct {
						Key, ETag, VersionID, Sequencer string
						Size                            *int
					}
				}
				Upload *uploadEventData `json:"multipartUploadEventData"`
			}
		}
		if err := json.Unmarshal([]byte(body), &doc); err != nil || len(doc.Records) != 1 {
			t.Fatalf("%v %s", err, body)
		}
		r := doc.Records[0]
		names = append(names, r.EventName)
		if r.S3.Object.Sequencer <= last {
			t.Errorf("the sequencer did not rise: %s then %s", last, r.S3.Object.Sequencer)
		}
		last = r.S3.Object.Sequencer
		if i == 0 && (r.S3.Object.Key != "a+b.txt" || r.S3.Object.Size == nil || *r.S3.Object.Size != 5 || r.S3.ConfigurationID != "all" ||
			r.S3.Object.ETag != strings.Trim(first.Header().Get("ETag"), `"`) || r.S3.Object.VersionID != first.Header().Get("x-amz-version-id") ||
			r.ResponseElements["x-amz-request-id"] != first.Header().Get("x-amz-request-id") || r.EventSource != "aws:s3") {
			t.Errorf("the record of an upload: %s", body)
		}
		if strings.HasPrefix(r.EventName, "ObjectRemoved") && r.S3.Object.Size != nil {
			t.Errorf("a removal has a size: %s", body)
		}
	}
	want := "ObjectCreated:Put ObjectCreated:Copy ObjectTagging:Put ObjectRemoved:DeleteMarkerCreated ObjectRemoved:Delete " +
		"ObjectRemoved:DeleteMarkerCreated MultipartUpload:PartUploaded ObjectCreated:CompleteMultipartUpload"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestNotificationFilters(t *testing.T) {
	s := newTestServer(t)
	rule := func(name, value string) string {
		return "<FilterRule><Name>" + name + "</Name><Value>" + value + "</Value></FilterRule>"
	}
	config := func(filters ...string) string {
		out := "<NotificationConfiguration>"
		for i, f := range filters {
			out += fmt.Sprintf("<QueueConfiguration><Id>%d</Id><Queue>arn:aws:sqs:us-east-1:000000000000:jobs</Queue><Event>s3:ObjectCreated:*</Event><Filter><S3Key>%s</S3Key></Filter></QueueConfiguration>", i, f)
		}
		return out + "</NotificationConfiguration>"
	}
	bucketAndQueue(t, s, config(rule("prefix", "in/")+rule("suffix", ".jpg"), rule("Prefix", "my+dir/")))
	drain(s, "jobs")
	for _, key := range []string{"in/a.jpg", "in/a.png", "out/a.jpg", "my%20dir/x"} {
		s3req(t, s, "PUT", "/demo/"+key, "x")
	}
	if got := strings.Join(drain(s, "jobs"), "\n"); strings.Count(got, "eventName") != 2 || !strings.Contains(got, `"in/a.jpg"`) || !strings.Contains(got, `"my+dir/x"`) {
		t.Errorf("%s", got)
	}
	for name, c := range map[string]struct{ doc, code string }{
		"prefixes that overlap":    {config(rule("prefix", "a"), rule("prefix", "ab")), "InvalidArgument"},
		"one without a filter":     {config("", rule("suffix", "x")), "InvalidArgument"},
		"a filter of another kind": {config(rule("size", "1")), "InvalidArgument"},
		"no such queue":            {strings.ReplaceAll(allToJobs, ":jobs", ":none"), "InvalidArgument"},
		"no such event":            {strings.ReplaceAll(allToJobs, "ObjectCreated:*", "ObjectMoved:*"), "InvalidArgument"},
		"an event nothing raises":  {strings.ReplaceAll(allToJobs, "ObjectCreated:*", "ObjectRestore:*"), "NotImplemented"},
		"a topic":                  {`<NotificationConfiguration><TopicConfiguration><Topic>arn:aws:sns:us-east-1:000000000000:t</Topic><Event>s3:ObjectCreated:*</Event></TopicConfiguration></NotificationConfiguration>`, "NotImplemented"},
		"EventBridge":              {`<NotificationConfiguration><EventBridgeConfiguration></EventBridgeConfiguration></NotificationConfiguration>`, "NotImplemented"},
	} {
		if w := s3req(t, s, "PUT", "/demo?notification", c.doc); w.Code < 400 || !strings.Contains(w.Body.String(), c.code) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := s3req(t, s, "PUT", "/demo?notification", config(rule("prefix", "a")+rule("suffix", ".x"), rule("prefix", "a")+rule("suffix", ".y"))); w.Code != 200 {
		t.Errorf("one prefix and two suffixes: %d %s", w.Code, w.Body)
	}
	// An empty configuration turns them off.
	s3req(t, s, "PUT", "/demo?notification", `<NotificationConfiguration/>`)
	drain(s, "jobs")
	s3req(t, s, "PUT", "/demo/a.x", "x")
	if got := drain(s, "jobs"); len(got) != 0 {
		t.Errorf("after turning them off: %v", got)
	}
}

func TestAQueueMustLetS3In(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "demo")
	q, _ := s.createTestQueue("jobs")
	if w := s3req(t, s, "PUT", "/demo?notification", allToJobs); w.Code != 400 || !strings.Contains(w.Body.String(), "Unable to validate") {
		t.Fatalf("without a policy: %d %s", w.Code, w.Body)
	}
	policy := func(source string) string {
		return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sqs:SendMessage","Resource":"*","Condition":{"ArnLike":{"aws:SourceArn":"` + source + `"}}}]}`
	}
	q.Attributes["Policy"] = policy("arn:aws:s3:::other")
	s.saveTestQueue(q)
	if w := s3req(t, s, "PUT", "/demo?notification", allToJobs); w.Code != 400 {
		t.Fatalf("for another bucket: %d", w.Code)
	}
	q.Attributes["Policy"] = policy("arn:aws:s3:::demo")
	s.saveTestQueue(q)
	if w := s3req(t, s, "PUT", "/demo?notification", allToJobs); w.Code != 200 {
		t.Fatalf("for this one: %d %s", w.Code, w.Body)
	}
}

func TestAccessLogsAreDelivered(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	makeBucket(t, s, "logs")
	on := `<BucketLoggingStatus><LoggingEnabled><TargetBucket>logs</TargetBucket><TargetPrefix>demo/</TargetPrefix>%s</LoggingEnabled></BucketLoggingStatus>`
	if w := s3req(t, s, "PUT", "/demo?logging", strings.ReplaceAll(fmt.Sprintf(on, ""), "logs", "none")); w.Code != 400 || !strings.Contains(w.Body.String(), "InvalidTargetBucketForLogging") {
		t.Errorf("no such bucket: %d %s", w.Code, w.Body)
	}
	if w := s3req(t, s, "PUT", "/demo?logging", fmt.Sprintf(on, "")); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	s3req(t, s, "PUT", "/demo/a%20b", "hello", "User-Agent", "test/1")
	s3req(t, s, "GET", "/demo/a%20b", "")
	unsigned(s, "GET", "/demo/none")
	s3req(t, s, "PUT", "/demo/c", "", "x-amz-copy-source", "demo/a%20b")
	s3req(t, s, "GET", "/logs", "") // not a logged bucket
	s.deliverAccessLogs(time.Now())
	s.deliverAccessLogs(time.Now()) // nothing new, so nothing written

	objects := s.objects.list("logs", "demo/")
	if len(objects) != 1 {
		t.Fatalf("%d log objects", len(objects))
	}
	data, _, _ := s.objects.get("logs", objects[0].Key)
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		lines = append(lines, l)
	}
	owner := s.s3OwnerID()
	for i, want := range [][]string{
		// The request that switched it on came before it was on.
		{owner + " demo [", " REST.PUT.OBJECT a%20b \"PUT /demo/a%20b HTTP/1.1\" 200 - - 5 ", `"-" "test/1" - `, " SigV4 - AuthHeader "},
		{" REST.GET.OBJECT a%20b ", " 200 - 5 5 "},
		{" REST.GET.OBJECT none ", " 404 NoSuchKey ", " - - - "},
		{" REST.COPY.OBJECT c "},
		{" REST.COPY.OBJECT_GET a%20b "},
	} {
		if i >= len(lines) {
			t.Fatalf("only %d lines:\n%s", len(lines), data)
		}
		for _, w := range want {
			if !strings.Contains(lines[i], w) {
				t.Errorf("line %d has no %q: %s", i, w, lines[i])
			}
		}
	}
	if len(lines) != 5 {
		t.Errorf("%d lines", len(lines))
	}
	s3req(t, s, "PUT", "/demo?logging", fmt.Sprintf(on, "<TargetObjectKeyFormat><PartitionedPrefix><PartitionDateSource>DeliveryTime</PartitionDateSource></PartitionedPrefix></TargetObjectKeyFormat>"))
	s.deliverAccessLogs(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if got := s.objects.list("logs", "demo/000000000000/us-east-1/demo/2026/01/02/2026-01-02-03-04-05-"); len(got) != 1 {
		t.Errorf("a partitioned key: %v", s.objects.list("logs", ""))
	}
}

func TestLogDeliveryNeedsPermission(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "demo")
	makeBucket(t, s, "logs")
	s3req(t, s, "PUT", "/demo?logging", `<BucketLoggingStatus><LoggingEnabled><TargetBucket>logs</TargetBucket><TargetPrefix></TargetPrefix></LoggingEnabled></BucketLoggingStatus>`)
	s.deliverAccessLogs(time.Now())
	if s.objects.count("logs") != 0 {
		t.Fatal("delivered without permission")
	}
	putBucketPolicy(t, s, "logs", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"logging.s3.amazonaws.com"},"Action":"s3:PutObject","Resource":"arn:aws:s3:::logs/*"}]}`)
	s3req(t, s, "GET", "/demo", "")
	s.deliverAccessLogs(time.Now())
	if s.objects.count("logs") != 1 {
		t.Error("not delivered with it")
	}
	// The older way, an ACL.
	s3req(t, s, "DELETE", "/logs?policy", "")
	s3req(t, s, "PUT", "/logs?ownershipControls", ownership("BucketOwnerPreferred"))
	if w := s3req(t, s, "PUT", "/logs?acl", "", "x-amz-acl", "log-delivery-write"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	s3req(t, s, "GET", "/demo", "")
	s.deliverAccessLogs(time.Now())
	if s.objects.count("logs") != 2 {
		t.Error("not delivered with an ACL")
	}
}

func ownership(v string) string {
	return "<OwnershipControls><Rule><ObjectOwnership>" + v + "</ObjectOwnership></Rule></OwnershipControls>"
}
