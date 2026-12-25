package aws

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/datadir/datadirtest"
)

const left = "left-from-before"

// fillAWS puts the mark into everything AWS keeps beside its resources.
func fillAWS(t *testing.T, s *Server) {
	t.Helper()
	makeResetNames(t, s)
	s3Put(t, s, "/kept/a/file.txt", left)
	s3Put(t, s, "/kept/a/file.txt", left+" again")
	if rec := s3req(t, s, http.MethodPost, "/kept/big?uploads", ""); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	s.access.add("kept", left)
	if code, doc := dynamoCall(t, s, "PutItem", `{"TableName":"kept","Item":{"id":{"S":"`+left+`"}}}`); code != 200 {
		t.Fatal(doc)
	}
	mustSQS(t, s, "SendMessage", `{"QueueUrl":"http://localhost:4702/000000000000/kept","MessageBody":"`+left+`"}`)
	logs(t, s, "PutLogEvents", `{"logGroupName":"kept","logStreamName":"one","logEvents":[{"timestamp":1700000000000,"message":"`+left+`"}]}`)
	s.events.send(s.lambdaARN("kept"), newSQSMessage(left, nil, nil), time.Hour)
	flushAWS(s)
}

func makeResetNames(t *testing.T, s *Server) {
	t.Helper()
	makeBucket(t, s, "kept")
	s3req(t, s, http.MethodPut, "/kept?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	if code, doc := dynamoCall(t, s, "CreateTable", `{"TableName":"kept","BillingMode":"PAY_PER_REQUEST",
		"KeySchema":[{"AttributeName":"id","KeyType":"HASH"}],"AttributeDefinitions":[{"AttributeName":"id","AttributeType":"S"}],
		"StreamSpecification":{"StreamEnabled":true,"StreamViewType":"NEW_IMAGE"}}`); code != 200 {
		t.Fatal(doc)
	}
	mustSQS(t, s, "CreateQueue", `{"QueueName":"kept"}`)
	for action, body := range map[string]string{"CreateLogGroup": `{"logGroupName":"kept"}`} {
		if rec, _ := logs(t, s, action, body); rec.Code != 200 {
			t.Fatal(rec.Body)
		}
	}
	logs(t, s, "CreateLogStream", `{"logGroupName":"kept","logStreamName":"one"}`)
}

func flushAWS(s *Server) {
	s.streams.flush()
	s.logs.flush()
	s.queues.flush()
	s.events.flush()
}

// A bucket made again after a Reset still held its old files (measured
// 2026-12-24), and so did every other store: only the records went.
func TestAResetEmptiesWhatAWSKeeps(t *testing.T) {
	dir := t.TempDir()
	s, _ := lambdaServerIn(t, "", dir)
	fillAWS(t, s)
	before := datadirtest.Holding(t, dir, left)
	for _, store := range []string{"s3", "dynamodb", "streams", "queues", "logs", "lambda-events"} {
		if !strings.Contains(strings.Join(before, "\n"), store) {
			t.Fatalf("the test left nothing in %s: %v", store, before)
		}
	}
	s.store.Reset()
	flushAWS(s)
	if after := datadirtest.Holding(t, dir, left); len(after) != 0 {
		t.Errorf("still on disk: %v", after)
	}

	makeResetNames(t, s)
	for what, path := range map[string]string{"versions": "/kept?versions", "objects": "/kept?list-type=2", "uploads": "/kept?uploads"} {
		if body := s3req(t, s, http.MethodGet, path, "").Body.String(); strings.Contains(body, "file.txt") || strings.Contains(body, "<Upload>") {
			t.Errorf("the new bucket has old %s: %s", what, body)
		}
	}
	if _, doc := dynamoCall(t, s, "Scan", `{"TableName":"kept"}`); len(doc["Items"].([]any)) != 0 {
		t.Errorf("the new table has old items: %v", doc)
	}
	if n := len(s.streams.since("kept", 0)); n != 0 {
		t.Errorf("the new table's stream has %d old records", n)
	}
	if got := mustSQS(t, s, "ReceiveMessage", `{"QueueUrl":"http://localhost:4702/000000000000/kept"}`); got["Messages"] != nil && len(got["Messages"].([]any)) != 0 {
		t.Errorf("the new queue has old messages: %v", got)
	}
	if rec, _ := logs(t, s, "GetLogEvents", `{"logGroupName":"kept","logStreamName":"one"}`); strings.Contains(rec.Body.String(), left) {
		t.Errorf("the new log group has old lines: %s", rec.Body)
	}
	if n := s.events.count(s.lambdaARN("kept")); n != 0 {
		t.Errorf("a function made again would get %d old events", n)
	}
	if len(s.access.lines) != 0 {
		t.Errorf("access log lines are left: %v", s.access.lines)
	}
}

// Files whose owner went with an earlier Reset, before a Reset emptied
// anything. Nothing has them in memory, and a restart after their name is used
// again would.
func TestAResetTakesFilesNobodyOwns(t *testing.T) {
	dir := t.TempDir()
	first, _ := lambdaServerIn(t, "", dir)
	fillAWS(t, first)
	s, _ := lambdaServerIn(t, "", dir) // the records are gone, the files are not
	s.reattach(t.Context())
	s.store.Reset()
	if after := datadirtest.Holding(t, dir, left); len(after) != 0 {
		t.Errorf("still on disk: %v", after)
	}
}

// What is made while a Reset stops containers is kept, with what is in it.
func TestAResetKeepsTheDataOfWhatWasMadeWhileItRan(t *testing.T) {
	dir := t.TempDir()
	s, _ := lambdaServerIn(t, "", dir)
	s.store.BeforeReset(func() { fillAWS(t, s) })
	s.store.Reset()
	if body := s3Content(t, s, "/kept/a/file.txt"); body != left+" again" {
		t.Errorf("the file of a new bucket reads %q", body)
	}
	flushAWS(s)
	if n := len(datadirtest.Holding(t, dir, left)); n < 6 {
		t.Errorf("only %d of the new files are left", n)
	}
}

// Clearing a full store takes a while. What is made in the next one meanwhile
// is new: which names there are is asked store by store.
func TestAResetKeepsWhatIsMadeWhileAnotherStoreIsCleared(t *testing.T) {
	s, _ := lambdaServerIn(t, "", t.TempDir())
	s.objects.mu.Lock()
	s.objects.mem["stale"] = map[string][]storedObject{}
	s.objects.mu.Unlock()
	s.access.mu.Lock() // the store after the objects takes its time
	done := make(chan struct{})
	go func() { s.emptyForReset(); close(done) }()
	for held := true; held; time.Sleep(time.Millisecond) {
		s.objects.mu.Lock()
		_, held = s.objects.mem["stale"]
		s.objects.mu.Unlock()
	}
	dynamoCall(t, s, "CreateTable", `{"TableName":"new","BillingMode":"PAY_PER_REQUEST",
		"KeySchema":[{"AttributeName":"id","KeyType":"HASH"}],"AttributeDefinitions":[{"AttributeName":"id","AttributeType":"S"}]}`)
	if code, doc := dynamoCall(t, s, "PutItem", `{"TableName":"new","Item":{"id":{"S":"1"}}}`); code != 200 {
		t.Fatal(doc)
	}
	mustSQS(t, s, "CreateQueue", `{"QueueName":"new"}`)
	mustSQS(t, s, "SendMessage", `{"QueueUrl":"http://localhost:4702/000000000000/new","MessageBody":"hi"}`)
	s.access.mu.Unlock()
	<-done
	if n := len(s.items.all("new")); n != 1 {
		t.Errorf("the new table has %d items, and one was put", n)
	}
	s.queues.mu.Lock()
	defer s.queues.mu.Unlock()
	if n := len(s.queues.queues["new"]); n != 1 {
		t.Errorf("the new queue has %d messages, and one was sent", n)
	}
}
