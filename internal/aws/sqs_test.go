package aws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// sqsCall replays what aws-cli 1.40.33 sends: JSON 1.0 posted to "/", with
// the action in X-Amz-Target.
func sqsCall(t *testing.T, s *Server, key, action, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://localhost:4702/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-amz-json-1.0")
	r.Header.Set("X-Amz-Target", "AmazonSQS."+action)
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+key+"/20261223/us-east-1/sqs/aws4_request, SignedHeaders=host, Signature=0")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	var doc map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &doc)
	return rec, doc
}

func mustSQS(t *testing.T, s *Server, action, body string) map[string]any {
	t.Helper()
	rec, doc := sqsCall(t, s, "nimbus", action, body)
	if rec.Code != 200 {
		t.Fatalf("%s: %d %s", action, rec.Code, rec.Body)
	}
	return doc
}

func makeQueue(t *testing.T, s *Server, name, attributes string) string {
	t.Helper()
	if attributes == "" {
		attributes = "{}"
	}
	return str(mustSQS(t, s, "CreateQueue", `{"QueueName":"`+name+`","Attributes":`+attributes+`}`)["QueueUrl"])
}

func receive(t *testing.T, s *Server, url, extra string) []map[string]any {
	t.Helper()
	return objList(mustSQS(t, s, "ReceiveMessage", `{"QueueUrl":"`+url+`","AttributeNames":["All"],"MessageAttributeNames":["All"]`+extra+`}`)["Messages"])
}

func wantSQSError(t *testing.T, s *Server, action, body, shape, queryCode string) {
	t.Helper()
	rec, doc := sqsCall(t, s, "nimbus", action, body)
	if rec.Code != 400 || str(doc["__type"]) != "com.amazonaws.sqs#"+shape {
		t.Errorf("%s %s: %d %s, want 400 %s", action, body, rec.Code, rec.Body, shape)
	}
	// botocore takes the code from this header, because the service used to
	// speak Query (awsQueryCompatible in its model).
	if got := rec.Header().Get("x-amzn-query-error"); got != queryCode+";Sender" {
		t.Errorf("%s: x-amzn-query-error is %q, want %q", action, got, queryCode+";Sender")
	}
}

func TestAMessageIsSentReceivedOnceAndDeleted(t *testing.T) {
	s := newTestServer(t)
	url := makeQueue(t, s, "q", "")
	if url != "http://localhost:4702/000000000000/q" {
		t.Errorf("the queue's URL is %q", url)
	}
	sent := mustSQS(t, s, "SendMessage", `{"QueueUrl":"`+url+`","MessageBody":"This is a test message",
		"MessageAttributes":{"City":{"DataType":"String","StringValue":"Any City"}}}`)
	if sent["MD5OfMessageBody"] != "fafb00f5732ab283681e124bf8747ed1" {
		t.Errorf("the body's MD5 is %v; clients compare it with their own", sent["MD5OfMessageBody"])
	}
	got := receive(t, s, url, "")
	if len(got) != 1 || got[0]["Body"] != "This is a test message" || got[0]["MessageId"] != sent["MessageId"] {
		t.Fatalf("received %v", got)
	}
	if got[0]["MD5OfMessageAttributes"] == nil || got[0]["MD5OfMessageAttributes"] != sent["MD5OfMessageAttributes"] {
		t.Errorf("the attributes' MD5s are %v and %v", sent["MD5OfMessageAttributes"], got[0]["MD5OfMessageAttributes"])
	}
	if a := objMap(got[0]["Attributes"]); a["ApproximateReceiveCount"] != "1" || a["SentTimestamp"] == nil {
		t.Errorf("its attributes are %v", a)
	}
	// In flight, so nobody else gets it.
	if again := receive(t, s, url, ""); len(again) != 0 {
		t.Errorf("a message in flight was handed out again: %v", again)
	}
	counts := objMap(mustSQS(t, s, "GetQueueAttributes", `{"QueueUrl":"`+url+`","AttributeNames":["All"]}`)["Attributes"])
	if counts["ApproximateNumberOfMessages"] != "0" || counts["ApproximateNumberOfMessagesNotVisible"] != "1" {
		t.Errorf("counts are %v", counts)
	}
	mustSQS(t, s, "DeleteMessage", `{"QueueUrl":"`+url+`","ReceiptHandle":"`+str(got[0]["ReceiptHandle"])+`"}`)
	counts = objMap(mustSQS(t, s, "GetQueueAttributes", `{"QueueUrl":"`+url+`","AttributeNames":["All"]}`)["Attributes"])
	if counts["ApproximateNumberOfMessagesNotVisible"] != "0" {
		t.Errorf("the message is still there after its delete: %v", counts)
	}
}

func TestAMessageComesBackWhenItsTimeoutEnds(t *testing.T) {
	s := newTestServer(t)
	url := makeQueue(t, s, "q", `{"VisibilityTimeout":"30"}`)
	mustSQS(t, s, "SendMessage", `{"QueueUrl":"`+url+`","MessageBody":"m"}`)
	first := receive(t, s, url, "")
	now := time.Now()
	s.queues.now = func() time.Time { return now.Add(29 * time.Second) }
	if got := receive(t, s, url, ""); len(got) != 0 {
		t.Fatalf("back after 29 of its 30 seconds: %v", got)
	}
	s.queues.now = func() time.Time { return now.Add(31 * time.Second) }
	second := receive(t, s, url, "")
	if len(second) != 1 || objMap(second[0]["Attributes"])["ApproximateReceiveCount"] != "2" {
		t.Fatalf("after its timeout: %v", second)
	}
	// "The most recently received ReceiptHandle" is the one that deletes.
	mustSQS(t, s, "DeleteMessage", `{"QueueUrl":"`+url+`","ReceiptHandle":"`+str(first[0]["ReceiptHandle"])+`"}`)
	if n := s.queues.count("q"); n != 1 {
		t.Errorf("an old receipt deleted a message somebody else now holds; %d left", n)
	}
	// And a visibility of 0 gives it back at once.
	mustSQS(t, s, "ChangeMessageVisibility", `{"QueueUrl":"`+url+`","VisibilityTimeout":0,"ReceiptHandle":"`+str(second[0]["ReceiptHandle"])+`"}`)
	if got := receive(t, s, url, ""); len(got) != 1 {
		t.Errorf("not given back: %v", got)
	}
}

func TestADelayAndARetentionAreKept(t *testing.T) {
	s := newTestServer(t)
	url := makeQueue(t, s, "q", `{"MessageRetentionPeriod":"60"}`)
	now := time.Now()
	s.queues.now = func() time.Time { return now }
	mustSQS(t, s, "SendMessage", `{"QueueUrl":"`+url+`","MessageBody":"later","DelaySeconds":10}`)
	if got := receive(t, s, url, ""); len(got) != 0 {
		t.Errorf("a delayed message was delivered: %v", got)
	}
	s.queues.now = func() time.Time { return now.Add(11 * time.Second) }
	if got := receive(t, s, url, `,"VisibilityTimeout":0`); len(got) != 1 {
		t.Errorf("not delivered after its delay: %v", got)
	}
	s.queues.now = func() time.Time { return now.Add(61 * time.Second) }
	if got := receive(t, s, url, ""); len(got) != 0 {
		t.Errorf("kept past the retention period: %v", got)
	}
}

// More receives than maxReceiveCount and the message goes to the other queue.
func TestAMessageNobodyDeletesGoesToTheDeadLetterQueue(t *testing.T) {
	s := newTestServer(t)
	dead := makeQueue(t, s, "dead", "")
	url := makeQueue(t, s, "q", `{"RedrivePolicy":"{\"deadLetterTargetArn\":\"arn:aws:sqs:us-east-1:000000000000:dead\",\"maxReceiveCount\":2}"}`)
	sent := mustSQS(t, s, "SendMessage", `{"QueueUrl":"`+url+`","MessageBody":"poison"}`)
	for i := 0; i < 2; i++ {
		if got := receive(t, s, url, `,"VisibilityTimeout":0`); len(got) != 1 {
			t.Fatalf("receive %d: %v", i+1, got)
		}
	}
	if got := receive(t, s, url, ""); len(got) != 0 {
		t.Errorf("received a third time: %v", got)
	}
	got := receive(t, s, dead, "")
	if len(got) != 1 || got[0]["Body"] != "poison" || got[0]["MessageId"] != sent["MessageId"] {
		t.Fatalf("the dead-letter queue holds %v", got)
	}
	sources := mustSQS(t, s, "ListDeadLetterSourceQueues", `{"QueueUrl":"`+dead+`"}`)
	if l := stringList(sources["queueUrls"]); len(l) != 1 || l[0] != url {
		t.Errorf("its sources are %v", sources)
	}
	wantSQSError(t, s, "SetQueueAttributes", `{"QueueUrl":"`+url+`","Attributes":{"RedrivePolicy":"{\"deadLetterTargetArn\":\"arn:aws:sqs:us-east-1:000000000000:nope\",\"maxReceiveCount\":2}"}}`,
		"InvalidAttributeValue", "InvalidAttributeValue")
}

func TestWhatAQueueRefuses(t *testing.T) {
	s := newTestServer(t)
	url := makeQueue(t, s, "q", `{"MaximumMessageSize":"1024","DelaySeconds":"5"}`)
	gone := `"QueueUrl":"http://localhost:4702/000000000000/none"`
	for _, c := range []struct{ action, body, shape, code string }{
		{"SendMessage", `{` + gone + `,"MessageBody":"m"}`, "QueueDoesNotExist", "AWS.SimpleQueueService.NonExistentQueue"},
		{"GetQueueUrl", `{"QueueName":"none"}`, "QueueDoesNotExist", "AWS.SimpleQueueService.NonExistentQueue"},
		{"DeleteQueue", `{` + gone + `}`, "QueueDoesNotExist", "AWS.SimpleQueueService.NonExistentQueue"},
		{"CreateQueue", `{"QueueName":"q","Attributes":{"DelaySeconds":"6"}}`, "QueueNameExists", "QueueAlreadyExists"},
		{"CreateQueue", `{"QueueName":"a b"}`, "InvalidParameterValueException", "InvalidParameterValue"},
		{"CreateQueue", `{"QueueName":"x","Attributes":{"VisibilityTimeout":"43201"}}`, "InvalidAttributeValue", "InvalidAttributeValue"},
		{"CreateQueue", `{"QueueName":"x","Attributes":{"DelaySeconds":"soon"}}`, "InvalidAttributeValue", "InvalidAttributeValue"},
		{"CreateQueue", `{"QueueName":"x","Attributes":{"Colour":"red"}}`, "InvalidAttributeName", "InvalidAttributeName"},
		{"CreateQueue", `{"QueueName":"x","Attributes":{"Policy":"not json"}}`, "InvalidAttributeValue", "InvalidAttributeValue"},
		{"CreateQueue", `{"QueueName":"x.fifo","Attributes":{"FifoQueue":"true"}}`, "UnsupportedOperation", "AWS.SimpleQueueService.UnsupportedOperation"},
		{"SendMessage", `{"QueueUrl":"` + url + `","MessageBody":"` + strings.Repeat("x", 1025) + `"}`, "InvalidParameterValueException", "InvalidParameterValue"},
		{"SendMessage", `{"QueueUrl":"` + url + `","MessageBody":""}`, "MissingParameterException", "MissingParameter"},
		{"SendMessage", `{"QueueUrl":"` + url + `","MessageBody":"m","DelaySeconds":901}`, "InvalidParameterValueException", "InvalidParameterValue"},
		{"SendMessage", `{"QueueUrl":"` + url + `","MessageBody":"m","MessageDeduplicationId":"d"}`, "InvalidParameterValueException", "InvalidParameterValue"},
		{"ReceiveMessage", `{"QueueUrl":"` + url + `","MaxNumberOfMessages":11}`, "InvalidParameterValueException", "InvalidParameterValue"},
		{"DeleteMessage", `{"QueueUrl":"` + url + `","ReceiptHandle":"junk"}`, "ReceiptHandleIsInvalid", "ReceiptHandleIsInvalid"},
		{"SendMessageBatch", `{"QueueUrl":"` + url + `","Entries":[]}`, "EmptyBatchRequest", "AWS.SimpleQueueService.EmptyBatchRequest"},
		{"SendMessageBatch", `{"QueueUrl":"` + url + `","Entries":[{"Id":"a","MessageBody":"1"},{"Id":"a","MessageBody":"2"}]}`, "BatchEntryIdsNotDistinct", "AWS.SimpleQueueService.BatchEntryIdsNotDistinct"},
	} {
		wantSQSError(t, s, c.action, c.body, c.shape, c.code)
	}
	if n := s.queues.count("q"); n != 0 {
		t.Errorf("%d refused messages were stored", n)
	}
	// The same create again is the same queue.
	if again := makeQueue(t, s, "q", `{"DelaySeconds":"5"}`); again != url {
		t.Errorf("creating it again gave %q", again)
	}
}

func TestABatchSaysWhatHappenedToEachEntry(t *testing.T) {
	s := newTestServer(t)
	url := makeQueue(t, s, "q", "")
	out := mustSQS(t, s, "SendMessageBatch", `{"QueueUrl":"`+url+`","Entries":[
		{"Id":"a","MessageBody":"1"},{"Id":"b","MessageBody":"2","DelaySeconds":9999}]}`)
	if ok, bad := objList(out["Successful"]), objList(out["Failed"]); len(ok) != 1 || ok[0]["Id"] != "a" || len(bad) != 1 || bad[0]["Id"] != "b" || bad[0]["SenderFault"] != true {
		t.Fatalf("the batch answered %v", out)
	}
	got := receive(t, s, url, `,"MaxNumberOfMessages":10`)
	out = mustSQS(t, s, "DeleteMessageBatch", `{"QueueUrl":"`+url+`","Entries":[
		{"Id":"x","ReceiptHandle":"`+str(got[0]["ReceiptHandle"])+`"},{"Id":"y","ReceiptHandle":"junk"}]}`)
	if len(objList(out["Successful"])) != 1 || len(objList(out["Failed"])) != 1 || s.queues.count("q") != 0 {
		t.Errorf("the delete batch answered %v", out)
	}
}

// A long poll answers as soon as there is something, and gives up on time.
func TestALongPollWaits(t *testing.T) {
	s := newTestServer(t)
	url := makeQueue(t, s, "q", "")
	time.AfterFunc(150*time.Millisecond, func() { s.queues.send("q", newSQSMessage("late", nil, nil), 0) })
	began := time.Now()
	if got := receive(t, s, url, `,"WaitTimeSeconds":15`); len(got) != 1 {
		t.Fatalf("the poll came back with %v", got)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("it took %s to hand over a message sent after 0.15 s", took)
	}
	// Stopping Nimbus ends a poll, or it would hold the shutdown.
	stop := s.Start()
	time.AfterFunc(100*time.Millisecond, stop)
	began = time.Now()
	receive(t, s, url, `,"WaitTimeSeconds":20`)
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("a poll held a stopping server for %s", took)
	}
}

func TestAQueueAndItsMessagesSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	start := func() *Server {
		store, err := core.NewStore(core.NewBus(10), dir)
		if err != nil {
			t.Fatal(err)
		}
		return New(Config{PublicURL: "http://localhost:4702", DataDir: dir, KeepClusters: true}, store, core.NewBus(10))
	}
	s := start()
	url := makeQueue(t, s, "q", "")
	mustSQS(t, s, "SendMessage", `{"QueueUrl":"`+url+`","MessageBody":"kept"}`)
	mustSQS(t, s, "SendMessage", `{"QueueUrl":"`+makeQueue(t, s, "going", "")+`","MessageBody":"gone"}`)
	s.queues.flush()
	mustSQS(t, s, "DeleteQueue", `{"QueueUrl":"http://localhost:4702/000000000000/going"}`)
	s.Shutdown(context.Background())

	s = start()
	s.restoreIndexes()
	if got := receive(t, s, url, ""); len(got) != 1 || got[0]["Body"] != "kept" {
		t.Errorf("after a restart the queue holds %v", got)
	}
	if got := receive(t, s, makeQueue(t, s, "going", ""), ""); len(got) != 0 {
		t.Errorf("a queue made again has the old one's messages: %v", got)
	}
	s.stopPollers()
}

// A queue's own policy grants, as a bucket's does.
func TestAQueuePolicyDecides(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeRole(t, s, "sender", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:SendMessage","Resource":"arn:aws:sqs:us-east-1:000000000000:q"}]}`)
	makeRole(t, s, "other", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`)
	url := makeQueue(t, s, "q", `{"Policy":"{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":{\"AWS\":\"arn:aws:iam::000000000000:role/other\"},\"Action\":\"sqs:ReceiveMessage\",\"Resource\":\"*\"}]}"}`)
	for _, c := range []struct {
		who, action, body string
		want              int
	}{
		{"sender", "SendMessage", `{"QueueUrl":"` + url + `","MessageBody":"m"}`, 200},
		{"sender", "SendMessageBatch", `{"QueueUrl":"` + url + `","Entries":[{"Id":"a","MessageBody":"m"}]}`, 200},
		{"sender", "ReceiveMessage", `{"QueueUrl":"` + url + `"}`, 403},
		{"other", "ReceiveMessage", `{"QueueUrl":"` + url + `"}`, 200},
		{"other", "SendMessage", `{"QueueUrl":"` + url + `","MessageBody":"m"}`, 403},
		{"other", "DeleteQueue", `{"QueueUrl":"` + url + `"}`, 403},
	} {
		if rec, _ := sqsCall(t, s, c.who, c.action, c.body); rec.Code != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.who, c.action, rec.Code, rec.Body, c.want)
		}
	}
}

func TestAQueuesTags(t *testing.T) {
	s := newTestServer(t)
	url := str(mustSQS(t, s, "CreateQueue", `{"QueueName":"q","tags":{"a":"1","b":"2"}}`)["QueueUrl"])
	mustSQS(t, s, "TagQueue", `{"QueueUrl":"`+url+`","Tags":{"c":"3"}}`)
	mustSQS(t, s, "UntagQueue", `{"QueueUrl":"`+url+`","TagKeys":["a"]}`)
	if tags := objMap(mustSQS(t, s, "ListQueueTags", `{"QueueUrl":"`+url+`"}`)["Tags"]); len(tags) != 2 || tags["b"] != "2" || tags["c"] != "3" {
		t.Errorf("tags are %v", tags)
	}
}
