package aws

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSettingAQueuesAttributes(t *testing.T) {
	s := newTestServer(t)
	url := makeQueue(t, s, "q", "")
	set := func(attributes string) {
		t.Helper()
		mustSQS(t, s, "SetQueueAttributes", `{"QueueUrl":"`+url+`","Attributes":`+attributes+`}`)
	}
	get := func(name string) string {
		t.Helper()
		return str(objMap(mustSQS(t, s, "GetQueueAttributes", `{"QueueUrl":"`+url+`","AttributeNames":["`+name+`"]}`)["Attributes"])[name])
	}
	dead := makeQueue(t, s, "dead", "")
	redrive := `{\"deadLetterTargetArn\":\"arn:aws:sqs:us-east-1:000000000000:dead\",\"maxReceiveCount\":\"3\"}`
	set(`{"DelaySeconds":"7","RedrivePolicy":"` + redrive + `"}`)
	if get("DelaySeconds") != "7" || !strings.Contains(get("RedrivePolicy"), "dead") {
		t.Errorf("what was set reads %q and %q", get("DelaySeconds"), get("RedrivePolicy"))
	}
	if got := mustSQS(t, s, "ListDeadLetterSourceQueues", `{"QueueUrl":"`+dead+`"}`); fmt.Sprint(got["queueUrls"]) != "["+url+"]" {
		t.Errorf("the sources of dead: %v", got)
	}
	// "" clears one, and the default is back.
	set(`{"RedrivePolicy":"","Policy":""}`)
	if got := mustSQS(t, s, "GetQueueAttributes", `{"QueueUrl":"`+url+`","AttributeNames":["All"]}`); objMap(got["Attributes"])["RedrivePolicy"] != nil {
		t.Errorf("a cleared policy: %v", got)
	}
	if get("SqsManagedSseEnabled") != "true" {
		t.Error("encryption is on unless something else is asked for")
	}
	set(`{"KmsMasterKeyId":"alias/k"}`)
	if get("SqsManagedSseEnabled") != "false" || get("KmsDataKeyReusePeriodSeconds") != "300" {
		t.Error("a KMS key replaces it")
	}
	// Asked for by a name that is a FIFO queue's, nothing is said.
	if got := mustSQS(t, s, "GetQueueAttributes", `{"QueueUrl":"`+url+`","AttributeNames":["FifoQueue"]}`); len(objMap(got["Attributes"])) != 0 {
		t.Errorf("%v", got)
	}
	for _, policy := range []string{
		`{\"maxReceiveCount\":3}`, `{\"deadLetterTargetArn\":\"arn:aws:sqs:us-east-1:000000000000:dead\"}`,
		`{\"deadLetterTargetArn\":\"arn:aws:sqs:us-east-1:000000000000:dead\",\"maxReceiveCount\":1001}`,
		`{\"deadLetterTargetArn\":\"arn:aws:sqs:us-east-1:000000000000:none\",\"maxReceiveCount\":3}`,
	} {
		wantSQSError(t, s, "SetQueueAttributes", `{"QueueUrl":"`+url+`","Attributes":{"RedrivePolicy":"`+policy+`"}}`, "InvalidAttributeValue", "InvalidAttributeValue")
	}
	wantSQSError(t, s, "SetQueueAttributes", `{"QueueUrl":"`+url+`","Attributes":{"DeduplicationScope":"queue"}}`, "UnsupportedOperation", "AWS.SimpleQueueService.UnsupportedOperation")
	wantSQSError(t, s, "GetQueueAttributes", `{"QueueUrl":"`+url+`","AttributeNames":["Colour"]}`, "InvalidAttributeName", "InvalidAttributeName")
}

func TestListingQueuesInPages(t *testing.T) {
	s := newTestServer(t)
	for _, name := range []string{"b2", "a1", "b1", "b3"} {
		makeQueue(t, s, name, "")
	}
	names := func(doc map[string]any) string {
		var out []string
		for _, u := range stringList(doc["QueueUrls"]) {
			out = append(out, queueNameOf(u))
		}
		return strings.Join(out, " ")
	}
	first := mustSQS(t, s, "ListQueues", `{"QueueNamePrefix":"b","MaxResults":2}`)
	if names(first) != "b1 b2" || str(first["NextToken"]) == "" {
		t.Fatalf("%v", first)
	}
	if rest := mustSQS(t, s, "ListQueues", `{"QueueNamePrefix":"b","MaxResults":2,"NextToken":"`+str(first["NextToken"])+`"}`); names(rest) != "b3" || rest["NextToken"] != nil {
		t.Errorf("%v", rest)
	}
	if all := mustSQS(t, s, "ListQueues", `{}`); names(all) != "a1 b1 b2 b3" {
		t.Errorf("%v", all)
	}
}

func TestMessageAttributesAndVisibility(t *testing.T) {
	s := newTestServer(t)
	now := time.Now()
	s.queues.now = func() time.Time { return now }
	url := makeQueue(t, s, "q", `{"DelaySeconds":"5"}`)
	at := `{"QueueUrl":"` + url + `"`
	// The digest is what AWS's page computes: 2 marks a binary value.
	raw := base64.StdEncoding.EncodeToString([]byte("hi"))
	sent := mustSQS(t, s, "SendMessage", at+`,"MessageBody":"m","MessageAttributes":{"b":{"DataType":"Binary","BinaryValue":"`+raw+`"}}}`)
	if want := md5Hex([]byte("\x00\x00\x00\x01b\x00\x00\x00\x06Binary\x02\x00\x00\x00\x02hi")); sent["MD5OfMessageAttributes"] != want {
		t.Errorf("the digest is %v, want %s", sent["MD5OfMessageAttributes"], want)
	}
	for _, a := range []string{`{"DataType":"Colour","StringValue":"x"}`, `{"DataType":"String","StringValue":""}`} {
		wantSQSError(t, s, "SendMessage", at+`,"MessageBody":"m","MessageAttributes":{"a":`+a+`}}`, "InvalidParameterValueException", "InvalidParameterValue")
	}
	counts := func() string {
		a := objMap(mustSQS(t, s, "GetQueueAttributes", at+`,"AttributeNames":["All"]}`)["Attributes"])
		return fmt.Sprint(a["ApproximateNumberOfMessages"], a["ApproximateNumberOfMessagesNotVisible"], a["ApproximateNumberOfMessagesDelayed"])
	}
	seen := []string{counts()}
	now = now.Add(6 * time.Second)
	seen = append(seen, counts())
	first := receive(t, s, url, "")[0]
	seen = append(seen, counts())
	if strings.Join(seen, "|") != "001|100|010" {
		t.Errorf("delayed, visible, in flight: %v", seen)
	}
	// Received again later, it was still first received then.
	now = now.Add(time.Minute)
	again := receive(t, s, url, "")[0]
	if objMap(again["Attributes"])["ApproximateFirstReceiveTimestamp"] != objMap(first["Attributes"])["ApproximateFirstReceiveTimestamp"] {
		t.Errorf("%v then %v", first["Attributes"], again["Attributes"])
	}
	now = now.Add(time.Minute)
	receipt := `,"ReceiptHandle":"` + str(again["ReceiptHandle"]) + `","VisibilityTimeout":60}`
	wantSQSError(t, s, "ChangeMessageVisibility", at+receipt, "MessageNotInflight", "AWS.SimpleQueueService.MessageNotInflight")
	wantSQSError(t, s, "ChangeMessageVisibility", at+`,"ReceiptHandle":"junk","VisibilityTimeout":60}`, "ReceiptHandleIsInvalid", "ReceiptHandleIsInvalid")
}

func TestBatchesThatAreRefusedWhole(t *testing.T) {
	s := newTestServer(t)
	url := makeQueue(t, s, "q", "")
	entry := func(id, body string) string { return `{"Id":"` + id + `","MessageBody":"` + body + `"}` }
	var eleven []string
	for i := range 11 {
		eleven = append(eleven, entry(fmt.Sprint(i), "x"))
	}
	half := strings.Repeat("x", 600000)
	for entries, code := range map[string]string{
		strings.Join(eleven, ","): "TooManyEntriesInBatchRequest", entry("a b", "x"): "InvalidBatchEntryId",
		entry("a", half) + "," + entry("b", half): "BatchRequestTooLong",
	} {
		wantSQSError(t, s, "SendMessageBatch", `{"QueueUrl":"`+url+`","Entries":[`+entries+`]}`, code, "AWS.SimpleQueueService."+code)
	}
	if n := s.queues.count("q"); n != 0 {
		t.Errorf("%d messages of refused batches", n)
	}
}

func TestALongPollEndsWithItsQueue(t *testing.T) {
	s := newTestServer(t)
	url := makeQueue(t, s, "q", "")
	time.AfterFunc(50*time.Millisecond, func() { s.store.Delete(s.queueARN("q")) })
	began := time.Now()
	wantSQSError(t, s, "ReceiveMessage", `{"QueueUrl":"`+url+`","WaitTimeSeconds":10}`, "QueueDoesNotExist", "AWS.SimpleQueueService.NonExistentQueue")
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("it waited %s", took)
	}
}

func TestAQueuesFileGoesWithIt(t *testing.T) {
	s := newTestServer(t)
	s.queues.dir = t.TempDir()
	url := makeQueue(t, s, "q", "")
	mustSQS(t, s, "SendMessage", `{"QueueUrl":"`+url+`","MessageBody":"m"}`)
	s.queues.flush()
	if _, err := os.Stat(s.queues.file("q")); err != nil {
		t.Fatal(err)
	}
	mustSQS(t, s, "DeleteQueue", `{"QueueUrl":"`+url+`"}`)
	if _, err := os.Stat(s.queues.file("q")); err == nil {
		t.Error("a deleted queue left its messages on disk")
	}
	left := s.queues.file("other") + ".tmp"
	_ = os.WriteFile(left, []byte("half"), 0o600)
	s.queues.load(func(string) bool { return true })
	if _, err := os.Stat(left); err == nil {
		t.Error("a half-written file was left")
	}
}
