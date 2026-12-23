package aws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/funcs"
)

func invokeAs(t *testing.T, s *Server, kind, function, payload string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/2015-03-31/functions/"+function+"/invocations", strings.NewReader(payload))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=nimbus/20261223/us-east-1/lambda/aws4_request, SignedHeaders=host, Signature=0")
	req.Header.Set("X-Amz-Invocation-Type", kind)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

// peek copies what a queue holds.
func peek(m *messageStore, queue string) []sqsMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sqsMessage
	for _, msg := range m.queues[queue] {
		out = append(out, *msg)
	}
	return out
}

// persistentLambda is a server on a data directory, with the writer function
// answering.
func persistentLambda(t *testing.T, dir string) (*Server, *fakeRIE) {
	t.Helper()
	s, _ := lambdaServerIn(t, dir, dir)
	if !s.store.Exists(s.lambdaARN("writer")) {
		createWriter(t, s)
	}
	rie := newFakeRIE(t)
	s.lambda.Put(&funcs.Function{ResourceID: s.lambdaARN("writer"), Name: "writer",
		Container: "nimbus-fake-writer", Port: rie.port(t), Started: time.Now()})
	return s, rie
}

const invokeConfigPath = "/2019-09-25/functions/writer/event-invoke-config"

func setInvokeConfig(t *testing.T, s *Server, body string) map[string]any {
	t.Helper()
	rec, doc := lambdaCall(t, s, http.MethodPut, invokeConfigPath, body)
	if rec.Code != 200 {
		t.Fatalf("%s: %d %v", body, rec.Code, doc)
	}
	return doc
}

func TestADryRunDoesNotRunTheHandler(t *testing.T) {
	s, rie := esmServer(t)
	if rec := invokeAs(t, s, "DryRun", "writer", `{}`); rec.Code != 204 || rec.Body.Len() != 0 {
		t.Errorf("a dry run answered %d %q", rec.Code, rec.Body)
	}
	if rie.calledTimes() != 0 {
		t.Error("a dry run ran the handler")
	}
	for kind, payload := range map[string]string{"Sometime": `{}`, "Event": `{not json`, "RequestResponse": `{not json`} {
		if rec := invokeAs(t, s, kind, "writer", payload); rec.Code != 400 {
			t.Errorf("%s %s answered %d", kind, payload, rec.Code)
		}
	}
	if rec := invokeAs(t, s, "Event", "writer", `"`+strings.Repeat("x", asyncMaxPayload)+`"`); rec.Code != 413 {
		t.Errorf("an event over the limit answered %d", rec.Code)
	}
}

// A handler that throws is run again after one minute and then two, and given
// up after that.
func TestAFailedEventIsRetriedTwice(t *testing.T) {
	s, rie := esmServer(t)
	clock := &testClock{}
	s.useClock(clock)
	rie.setFunctionError("Unhandled")
	if rec := invokeAs(t, s, "Event", "writer", `{"n":1}`); rec.Code != 202 || rec.Body.Len() != 0 {
		t.Fatalf("answered %d %q", rec.Code, rec.Body)
	}
	name := s.lambdaARN("writer")
	for attempt, wait := range []time.Duration{time.Minute, 2 * time.Minute} {
		waitFor(t, func() bool { return rie.calledTimes() == attempt+1 && !s.eventRunning(name) }, "it never ran")
		clock.advance(wait - 5*time.Second)
		time.Sleep(3 * asyncTick)
		if n := rie.calledTimes(); n != attempt+1 {
			t.Fatalf("retry %d came early", attempt+1)
		}
		clock.advance(5 * time.Second)
	}
	waitFor(t, func() bool { return s.events.count(name) == 0 }, "it was never given up")
	if n := rie.calledTimes(); n != 3 {
		t.Errorf("it ran %d times, want 3", n)
	}
}

func (s *Server) eventRunning(target string) bool {
	_, busy := s.asyncBusy.Load(target)
	return busy
}

func TestWhereAFinishedEventGoes(t *testing.T) {
	s, rie := esmServer(t)
	good, bad, dead := plainQueue(t, s, "good"), plainQueue(t, s, "bad"), plainQueue(t, s, "dead")
	if rec, doc := lambdaCall(t, s, http.MethodPut, "/2015-03-31/functions/writer/configuration",
		`{"DeadLetterConfig":{"TargetArn":"`+dead+`"}}`); rec.Code != 200 || objMap(doc["DeadLetterConfig"])["TargetArn"] != dead {
		t.Fatalf("the dead-letter queue was not kept: %d %v", rec.Code, doc["DeadLetterConfig"])
	}
	setInvokeConfig(t, s, `{"MaximumRetryAttempts":0,"DestinationConfig":{
		"OnSuccess":{"Destination":"`+good+`"},"OnFailure":{"Destination":"`+bad+`"}}}`)

	rec := invokeAs(t, s, "Event", "writer", `{"n":1}`)
	waitFor(t, func() bool { return len(queued(s, "good")) == 1 }, "a success was not reported")
	doc := queued(s, "good")[0]
	about := objMap(doc["requestContext"])
	if about["condition"] != "Success" || about["requestId"] != rec.Header().Get("X-Amzn-RequestId") ||
		about["functionArn"] != s.lambdaARN("writer")+":$LATEST" || about["approximateInvokeCount"] != 1.0 ||
		objMap(doc["requestPayload"])["n"] != 1.0 || objMap(doc["responsePayload"])["ok"] != true {
		t.Errorf("the record of a success is %v", doc)
	}

	rie.setFunctionError("Unhandled")
	rie.setResponse(`{"errorMessage":"no luck","errorType":"E"}`)
	rec = invokeAs(t, s, "Event", "writer", `{"n":2}`)
	waitFor(t, func() bool { return len(queued(s, "bad")) == 1 && len(queued(s, "dead")) == 1 }, "a failure was not reported")
	doc = queued(s, "bad")[0]
	if objMap(doc["requestContext"])["condition"] != "RetriesExhausted" ||
		objMap(doc["responseContext"])["functionError"] != "Unhandled" ||
		objMap(doc["responsePayload"])["errorMessage"] != "no luck" {
		t.Errorf("the record of a failure is %v", doc)
	}
	// The dead-letter queue gets the event itself.
	msg := peek(s.queues, "dead")[0]
	attribute := func(name string) any { return objMap(msg.Attributes[name])["StringValue"] }
	if msg.Body != `{"n":2}` || attribute("RequestID") != rec.Header().Get("X-Amzn-RequestId") ||
		attribute("ErrorCode") != "200" || attribute("ErrorMessage") != "no luck" {
		t.Errorf("the dead letter is %q %v", msg.Body, msg.Attributes)
	}
	if len(queued(s, "good")) != 1 {
		t.Error("a failure was reported as a success")
	}
}

func TestAnEventGoesToABucketOrAnotherFunction(t *testing.T) {
	s, rie := esmServer(t)
	makeBucket(t, s, "lost")
	setInvokeConfig(t, s, `{"MaximumRetryAttempts":0,"DestinationConfig":{"OnFailure":{"Destination":"arn:aws:s3:::lost"}}}`)
	rie.setFunctionError("Unhandled")
	invokeAs(t, s, "Event", "writer", `{}`)
	waitFor(t, func() bool { return len(s.objects.list("lost", "aws/lambda/async/writer/")) == 1 }, "no object")

	rie.setFunctionError("")
	rie.reset()
	setInvokeConfig(t, s, `{"DestinationConfig":{"OnSuccess":{"Destination":"`+s.lambdaARN("writer")+`"}}}`)
	invokeAs(t, s, "Event", "writer", `{"first":true}`)
	waitFor(t, func() bool { return rie.calledTimes() >= 2 }, "the second function was never called")
	setInvokeConfig(t, s, `{}`) // or it calls itself for ever
	if !strings.Contains(string(rie.payload()), `"condition":"Success"`) {
		t.Errorf("the second function was given %s", rie.payload())
	}
}

// Switched off, a function's events are not tried at all.
func TestAnEventForAThrottledFunction(t *testing.T) {
	s, rie := esmServer(t)
	clock := &testClock{}
	s.useClock(clock)
	bad := plainQueue(t, s, "bad")
	setInvokeConfig(t, s, `{"MaximumEventAgeInSeconds":60,"DestinationConfig":{"OnFailure":{"Destination":"`+bad+`"}}}`)
	lambdaCall(t, s, http.MethodPut, "/2017-10-31/functions/writer/concurrency", `{"ReservedConcurrentExecutions":0}`)
	invokeAs(t, s, "Event", "writer", `{}`)
	waitFor(t, func() bool { return len(queued(s, "bad")) == 1 }, "it did not go to the destination")
	if rie.calledTimes() != 0 {
		t.Error("it ran")
	}
	lambdaCall(t, s, http.MethodDelete, "/2017-10-31/functions/writer/concurrency", "")

	// One whose container is not there waits, and is given up when too old.
	running := s.lambda.Get(s.lambdaARN("writer"))
	s.lambda.Forget(s.lambdaARN("writer"))
	invokeAs(t, s, "Event", "writer", `{}`)
	waitFor(t, func() bool { m := peek(s.events, s.lambdaARN("writer")); return len(m) == 1 && m[0].Refusals > 0 }, "never tried")
	if len(queued(s, "bad")) != 1 {
		t.Fatal("given up at once")
	}
	clock.advance(2 * time.Minute)
	waitFor(t, func() bool { return len(queued(s, "bad")) == 2 }, "never given up")
	if got := objMap(queued(s, "bad")[1]["requestContext"])["condition"]; got != "EventAgeExceeded" {
		t.Errorf("condition %v", got)
	}
	s.lambda.Put(running)
}

func TestTheInvokeConfigAPI(t *testing.T) {
	s, _ := esmServer(t)
	if rec, doc := lambdaCall(t, s, http.MethodGet, invokeConfigPath, ""); rec.Code != 404 || !strings.Contains(str(doc["message"]), "EventInvokeConfig") {
		t.Errorf("none set: %d %v", rec.Code, doc)
	}
	setInvokeConfig(t, s, `{"MaximumRetryAttempts":1}`)
	rec, doc := lambdaCall(t, s, http.MethodPost, invokeConfigPath, `{"MaximumEventAgeInSeconds":300}`)
	if rec.Code != 200 || doc["MaximumRetryAttempts"] != 1.0 || doc["MaximumEventAgeInSeconds"] != 300.0 {
		t.Errorf("POST must change only what it names: %d %v", rec.Code, doc)
	}
	if doc = setInvokeConfig(t, s, `{"MaximumRetryAttempts":0}`); doc["MaximumEventAgeInSeconds"] != nil {
		t.Errorf("PUT must replace everything: %v", doc)
	}
	_, doc = lambdaCall(t, s, http.MethodGet, invokeConfigPath+"/list", "")
	if list, _ := doc["FunctionEventInvokeConfigs"].([]any); len(list) != 1 || objMap(list[0])["FunctionArn"] != s.lambdaARN("writer")+":$LATEST" {
		t.Errorf("list: %v", doc)
	}
	for body, want := range map[string]string{
		`{"MaximumRetryAttempts":3}`:                                                                   "MaximumRetryAttempts",
		`{"MaximumEventAgeInSeconds":59}`:                                                              "MaximumEventAgeInSeconds",
		`{"DestinationConfig":{"OnSuccess":{"Destination":"arn:aws:s3:::b"}}}`:                         "not supported",
		`{"DestinationConfig":{"OnFailure":{"Destination":"arn:aws:events:us-east-1:1:event-bus/b"}}}`: "EventBridge",
		`{"DestinationConfig":{"OnFailure":{"Destination":"arn:aws:s3:::nope"}}}`:                      "does not exist",
	} {
		if rec, doc := lambdaCall(t, s, http.MethodPut, invokeConfigPath, body); rec.Code != 400 || !strings.Contains(str(doc["message"]), want) {
			t.Errorf("%s: %d %v", body, rec.Code, doc)
		}
	}
	if rec, _ := lambdaCall(t, s, http.MethodDelete, invokeConfigPath, ""); rec.Code != 204 {
		t.Errorf("delete: %d", rec.Code)
	}
	if rec, _ := lambdaCall(t, s, http.MethodGet, invokeConfigPath, ""); rec.Code != 404 {
		t.Errorf("after the delete: %d", rec.Code)
	}
}

// An accepted event outlives the process, and one that was running runs again.
func TestAcceptedEventsSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	s, _ := persistentLambda(t, dir)
	s.endLife() // nothing runs in this process
	if rec := invokeAs(t, s, "Event", "writer", `{"kept":true}`); rec.Code != 202 {
		t.Fatalf("answered %d", rec.Code)
	}
	s.events.receive(s.lambdaARN("writer"), taking{max: 1, visibility: asyncHeldFor})
	s.events.flush()

	again, rie := persistentLambda(t, dir)
	again.startAsync()
	waitForInvocation(t, rie)
	if string(rie.payload()) != `{"kept":true}` {
		t.Errorf("it ran with %s", rie.payload())
	}
	again.Shutdown(context.Background())
}

func TestFunctionSettingsAreKeptOrRefused(t *testing.T) {
	s, _ := esmServer(t)
	const path = "/2015-03-31/functions/writer/configuration"
	for body, want := range map[string]string{
		`{"KMSKeyArn":"arn:aws:kms:us-east-1:1:key/k"}`:                             "KMS",
		`{"FileSystemConfigs":[{"Arn":"a","LocalMountPath":"/mnt/a"}]}`:             "EFS",
		`{"SnapStart":{"ApplyOn":"PublishedVersions"}}`:                             "SnapStart",
		`{"TracingConfig":{"Mode":"Active"}}`:                                       "X-Ray",
		`{"DeadLetterConfig":{"TargetArn":"arn:aws:sns:us-east-1:1:t"}}`:            "SNS",
		`{"DeadLetterConfig":{"TargetArn":"arn:aws:sqs:us-east-1:000000000000:q"}}`: "does not exist",
		`{"VpcConfig":{"SubnetIds":["subnet-1"],"SecurityGroupIds":["sg-1"]}}`:      "subnet-1",
		`{"Timeout":901}`:                                       "Timeout",
		`{"MemorySize":64}`:                                     "MemorySize",
		`{"EphemeralStorage":{"Size":100}}`:                     "EphemeralStorage",
		`{"LoggingConfig":{"LogFormat":"XML"}}`:                 "LogFormat",
		`{"LoggingConfig":{"SystemLogLevel":"WARN"}}`:           "JSON",
		`{"RevisionId":"not-this-one","Description":"changed"}`: "Revision",
	} {
		if rec, doc := lambdaCall(t, s, http.MethodPut, path, body); rec.Code/100 != 4 || !strings.Contains(str(doc["message"]), want) {
			t.Errorf("%s: %d %v", body, rec.Code, doc["message"])
		}
	}
	rec, doc := lambdaCall(t, s, http.MethodPut, path, `{"SnapStart":{"ApplyOn":"None"},"KMSKeyArn":"","VpcConfig":{},
		"TracingConfig":{"Mode":"PassThrough"},"EphemeralStorage":{"Size":1024}}`)
	if rec.Code != 200 || objMap(doc["EphemeralStorage"])["Size"] != 1024.0 {
		t.Errorf("settings that ask for nothing were refused: %d %v", rec.Code, doc)
	}
}

func TestALogFormatDecidesTheLinesLambdaAdds(t *testing.T) {
	fn := &lambdaFunction{FunctionName: "f", Version: "3", MemorySize: 128}
	if err := applyLogging(fn, map[string]any{"LogGroup": "/mine"}); err != nil || fn.NimbusLogGroup != "/mine" {
		t.Errorf("the log group was dropped: %v %q", err, fn.NimbusLogGroup)
	}
	start, end := fn.platformLines("id", time.Millisecond, "")
	if start[0] != "START RequestId: id Version: 3" || len(end) != 2 {
		t.Errorf("text: %q %q", start, end)
	}
	_ = applyLogging(fn, map[string]any{"LogFormat": "JSON"})
	start, end = fn.platformLines("id", time.Millisecond, "")
	var doc map[string]any
	if json.Unmarshal([]byte(end[0]), &doc) != nil || doc["type"] != "platform.report" || len(start) != 1 {
		t.Errorf("JSON: %q %q", start, end)
	}
	_ = applyLogging(fn, map[string]any{"LogFormat": "JSON", "SystemLogLevel": "WARN"})
	if start, end = fn.platformLines("id", time.Millisecond, ""); len(start)+len(end) != 0 {
		t.Errorf("WARN still writes %q %q", start, end)
	}
}

func TestUpdateCodeCanPublishAndDryRun(t *testing.T) {
	s, _ := esmServer(t)
	const path = "/2015-03-31/functions/writer/code"
	zip := `"ZipFile":"` + pyZip(t) + `"`
	_ = updateTyped(s, s.lambdaARN("writer"), func(f *lambdaFunction) { f.CodeSha256 = "old" })
	before, _ := s.loadFunction("writer")
	if rec, _ := lambdaCall(t, s, http.MethodPut, path, `{`+zip+`,"DryRun":true}`); rec.Code != 200 {
		t.Fatalf("dry run: %d", rec.Code)
	}
	if after, _ := s.loadFunction("writer"); after.CodeSha256 != before.CodeSha256 {
		t.Error("a dry run changed the code")
	}
	if _, doc := lambdaCall(t, s, http.MethodPut, path, `{`+zip+`,"Publish":true}`); doc["Version"] != "1" {
		t.Errorf("Publish made version %v", doc["Version"])
	}
}
