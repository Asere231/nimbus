package aws

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// What a mapping's options do. Each test drives the poller through the real
// invoke path and looks at what the handler was given.

const mappingsPath = "/2015-03-31/event-source-mappings"

// mapTable makes a table with a stream and maps it with extra settings.
func mapTable(t *testing.T, s *Server, extra string) (uuid string) {
	t.Helper()
	arn := makeStreamingTable(t, s, "events")
	code, doc := esmCall(t, s, http.MethodPost, mappingsPath,
		`{"EventSourceArn":"`+arn+`","FunctionName":"writer","StartingPosition":"TRIM_HORIZON"`+extra+`}`)
	if code != 202 {
		t.Fatalf("creating the mapping: %d %v", code, doc)
	}
	return str(doc["UUID"])
}

func putItems(t *testing.T, s *Server, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if code, doc := dynamoCall(t, s, "PutItem", `{"TableName":"events","Item":{"id":{"S":"`+id+`"}}}`); code != 200 {
			t.Fatalf("put %s: %d %v", id, code, doc)
		}
	}
}

// batches is every event the handler was given, as the ids in it.
func (r *fakeRIE) batches() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, body := range r.seen {
		out = append(out, strings.Join(idsIn([]byte(body)), ","))
	}
	return out
}

func idsIn(payload []byte) []string {
	var ids []string
	for _, rec := range recordsIn(payload) {
		ids = append(ids, rec.id)
	}
	return ids
}

type seenRecord struct{ id, sequence, name string }

func recordsIn(payload []byte) []seenRecord {
	var event struct {
		Records []struct {
			EventName string `json:"eventName"`
			Dynamodb  struct {
				Keys           map[string]map[string]string
				SequenceNumber string
			} `json:"dynamodb"`
		}
	}
	_ = json.Unmarshal(payload, &event)
	var out []seenRecord
	for _, rec := range event.Records {
		out = append(out, seenRecord{rec.Dynamodb.Keys["id"]["S"], rec.Dynamodb.SequenceNumber, rec.EventName})
	}
	return out
}

func (r *fakeRIE) answerWith(f func(payload []byte) (string, string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answer = f
}

// failOn makes the handler throw for a batch that holds one of the ids.
func failOn(ids ...string) func([]byte) (string, string) {
	return func(payload []byte) (string, string) {
		for _, id := range idsIn(payload) {
			if slices.Contains(ids, id) {
				return `{"errorMessage":"bad","errorType":"E"}`, "Unhandled"
			}
		}
		return `null`, ""
	}
}

// testClock is a clock a test moves.
type testClock struct {
	mu    sync.Mutex
	ahead time.Duration
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.ahead)
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ahead += d
}

func (s *Server) useClock(c *testClock) {
	s.esm.mu.Lock()
	s.esm.now = c.now
	s.esm.mu.Unlock()
	s.events.mu.Lock()
	s.events.now = c.now
	s.events.mu.Unlock()
}

func plainQueue(t *testing.T, s *Server, name string) (arn string) {
	t.Helper()
	makeQueue(t, s, name, "")
	return s.queueARN(name)
}

// queued is the messages in a queue, parsed.
func queued(s *Server, name string) []map[string]any {
	s.queues.mu.Lock()
	defer s.queues.mu.Unlock()
	var out []map[string]any
	for _, m := range s.queues.queues[name] {
		var doc map[string]any
		_ = json.Unmarshal([]byte(m.Body), &doc)
		out = append(out, doc)
	}
	return out
}

func TestAFilterDecidesWhatTheHandlerSees(t *testing.T) {
	s, rie := esmServer(t)
	uuid := mapTable(t, s, `,"FilterCriteria":{"Filters":[{"Pattern":"{\"eventName\":[\"REMOVE\"]}"}]}`)
	putItems(t, s, "a", "b")
	dynamoCall(t, s, "DeleteItem", `{"TableName":"events","Key":{"id":{"S":"b"}}}`)
	waitForInvocation(t, rie)
	time.Sleep(2 * esmPollInterval)
	if got := rie.batches(); len(got) != 1 || got[0] != "b" {
		t.Fatalf("the handler saw %q, want the one removal", got)
	}
	// An empty object takes the filter away.
	if code, doc := esmCall(t, s, http.MethodPut, mappingsPath+"/"+uuid, `{"FilterCriteria":{}}`); code != 202 || doc["FilterCriteria"] != nil {
		t.Fatalf("removing the filter: %d %v", code, doc)
	}
	putItems(t, s, "c")
	waitFor(t, func() bool { return slices.Contains(rie.batches(), "c") }, "an insert never arrived without the filter")
}

// By default a bad record blocks what is behind it, and a retry limit is what
// lets the stream go on.
func TestAFailingBatchIsRetriedUntilItsLimit(t *testing.T) {
	s, rie := esmServer(t)
	clock := &testClock{}
	s.useClock(clock)
	rie.answerWith(failOn("bad"))
	uuid := mapTable(t, s, `,"BatchSize":1`)
	putItems(t, s, "bad", "good")
	for i := 1; i <= 5; i++ {
		waitFor(t, func() bool { return len(rie.batches()) >= i }, "the batch was not retried")
		clock.advance(2 * time.Minute)
	}
	if got := rie.batches(); slices.Contains(got, "good") {
		t.Fatalf("a record passed the one being retried: %q", got)
	}
	_, doc := esmCall(t, s, http.MethodGet, mappingsPath+"/"+uuid, "")
	if !strings.Contains(str(doc["LastProcessingResult"]), "Unhandled") {
		t.Errorf("LastProcessingResult is %v", doc["LastProcessingResult"])
	}
	if code, _ := esmCall(t, s, http.MethodPut, mappingsPath+"/"+uuid, `{"MaximumRetryAttempts":0}`); code != 202 {
		t.Fatal("could not set the limit")
	}
	clock.advance(2 * time.Minute)
	waitFor(t, func() bool { return slices.Contains(rie.batches(), "good") }, "the stream never went on")
}

func TestADiscardedBatchIsReportedToItsDestination(t *testing.T) {
	s, rie := esmServer(t)
	clock := &testClock{}
	s.useClock(clock)
	rie.answerWith(failOn("bad"))
	target := plainQueue(t, s, "failed")
	uuid := mapTable(t, s, `,"MaximumRetryAttempts":1,"DestinationConfig":{"OnFailure":{"Destination":"`+target+`"}}`)
	putItems(t, s, "bad")
	waitFor(t, func() bool { return len(rie.batches()) == 1 }, "never ran")
	clock.advance(time.Minute)
	waitFor(t, func() bool { return len(queued(s, "failed")) == 1 }, "nothing reached the destination")
	doc := queued(s, "failed")[0]
	about, info := objMap(doc["requestContext"]), objMap(doc["DDBStreamBatchInfo"])
	if about["condition"] != "RetryAttemptsExhausted" || about["approximateInvokeCount"] != 2.0 ||
		info["batchSize"] != 1.0 || info["startSequenceNumber"] == "" || objMap(doc["responseContext"])["functionError"] != "Unhandled" {
		t.Errorf("the record is %v", doc)
	}
	if doc["payload"] != nil {
		t.Error("a queue is told which records, not given them")
	}

	// A bucket gets the records too, under the mapping's own prefix.
	makeBucket(t, s, "lost")
	esmCall(t, s, http.MethodPut, mappingsPath+"/"+uuid,
		`{"MaximumRetryAttempts":0,"DestinationConfig":{"OnFailure":{"Destination":"arn:aws:s3:::lost"}}}`)
	putItems(t, s, "bad")
	waitFor(t, func() bool { return len(s.objects.list("lost", "aws/lambda/"+uuid+"/"+streamShardID+"/")) == 1 }, "no object in the bucket")
	data, _, _ := s.objects.get("lost", s.objects.list("lost", "")[0].Key)
	_ = json.Unmarshal(data, &doc)
	if got := idsIn([]byte(str(doc["payload"]))); len(got) != 1 || got[0] != "bad" {
		t.Errorf("the object's payload holds %v", got)
	}
}

func TestABisectedBatchIsolatesTheBadRecord(t *testing.T) {
	s, rie := esmServer(t)
	rie.answerWith(failOn("c"))
	target := plainQueue(t, s, "failed")
	uuid := mapTable(t, s, `,"Enabled":false,"MaximumRetryAttempts":0,"BisectBatchOnFunctionError":true,
		"DestinationConfig":{"OnFailure":{"Destination":"`+target+`"}}`)
	putItems(t, s, "a", "b", "c", "d")
	esmCall(t, s, http.MethodPut, mappingsPath+"/"+uuid, `{"Enabled":true}`)
	waitFor(t, func() bool { return slices.Contains(rie.batches(), "d") }, "the last record never arrived")
	want := []string{"a,b,c,d", "a,b", "c,d", "c", "d"}
	if got := rie.batches(); !slices.Equal(got, want) {
		t.Errorf("the handler saw %q, want %q", got, want)
	}
	if got := queued(s, "failed"); len(got) != 1 || objMap(got[0]["DDBStreamBatchInfo"])["batchSize"] != 1.0 {
		t.Errorf("the destination got %v, want the one bad record", got)
	}
}

func TestAReportedItemIsWhereTheBatchBeginsAgain(t *testing.T) {
	s, rie := esmServer(t)
	clock := &testClock{}
	s.useClock(clock)
	failed := false
	var mu sync.Mutex
	rie.answerWith(func(payload []byte) (string, string) {
		mu.Lock()
		defer mu.Unlock()
		for _, rec := range recordsIn(payload) {
			if rec.id == "c" && !failed {
				failed = true
				return `{"batchItemFailures":[{"itemIdentifier":"` + rec.sequence + `"}]}`, ""
			}
		}
		return `{"batchItemFailures":[]}`, ""
	})
	uuid := mapTable(t, s, `,"Enabled":false,"FunctionResponseTypes":["ReportBatchItemFailures"]`)
	putItems(t, s, "a", "b", "c", "d")
	esmCall(t, s, http.MethodPut, mappingsPath+"/"+uuid, `{"Enabled":true}`)
	waitFor(t, func() bool { return len(rie.batches()) == 1 }, "never ran")
	clock.advance(time.Minute)
	waitFor(t, func() bool { return len(rie.batches()) == 2 }, "never ran again")
	if got := rie.batches(); got[1] != "c,d" {
		t.Errorf("it began again with %q, want c,d", got[1])
	}
}

func TestTheRepliesThatFailAWholeBatch(t *testing.T) {
	rec := func(n string) streamRecord { return streamRecord{Dynamodb: map[string]any{"SequenceNumber": n}} }
	batch := []streamRecord{rec("1"), rec("2"), rec("3")}
	for reply, want := range map[string]int{
		`null`: -1, `{}`: -1, `{"batchItemFailures":null}`: -1, `{"batchItemFailures":[]}`: -1, `"ok"`: -1,
		`{"batchItemFailures":[{"itemIdentifier":"3"},{"itemIdentifier":"2"}]}`: 1,
		`{"batchItemFailures":[{"itemIdentifier":""}]}`:                         0,
		`{"batchItemFailures":[{"itemIdentifier":null}]}`:                       0,
		`{"batchItemFailures":[{"id":"2"}]}`:                                    0,
	} {
		if got := firstFailure([]byte(reply), batch); got != want {
			t.Errorf("%s: %d, want %d", reply, got, want)
		}
	}
}

func TestARecordTooOldIsNotSent(t *testing.T) {
	s, rie := esmServer(t)
	clock := &testClock{}
	s.useClock(clock)
	target := plainQueue(t, s, "failed")
	uuid := mapTable(t, s, `,"Enabled":false,"MaximumRecordAgeInSeconds":60,"DestinationConfig":{"OnFailure":{"Destination":"`+target+`"}}`)
	putItems(t, s, "old")
	clock.advance(2 * time.Minute)
	esmCall(t, s, http.MethodPut, mappingsPath+"/"+uuid, `{"Enabled":true}`)
	waitFor(t, func() bool { return len(queued(s, "failed")) == 1 }, "nothing reached the destination")
	if got := objMap(queued(s, "failed")[0]["requestContext"])["condition"]; got != "RecordAgeExceeded" {
		t.Errorf("condition %v", got)
	}
	if rie.calledTimes() != 0 {
		t.Error("the handler was given a record older than the mapping allows")
	}
}

func TestABatchingWindowGathersRecords(t *testing.T) {
	s, rie := esmServer(t)
	clock := &testClock{}
	s.useClock(clock)
	mapTable(t, s, `,"BatchSize":10,"MaximumBatchingWindowInSeconds":60`)
	putItems(t, s, "a")
	time.Sleep(3 * esmPollInterval)
	putItems(t, s, "b")
	time.Sleep(2 * esmPollInterval)
	if rie.calledTimes() != 0 {
		t.Fatal("the batch went before its window was over")
	}
	clock.advance(time.Minute)
	waitForInvocation(t, rie)
	if got := rie.batches(); got[0] != "a,b" {
		t.Errorf("the batch is %q, want both", got[0])
	}
}

// With several lanes one bad item holds up only its own lane, and the changes
// of one item stay in order.
func TestLanesKeepABadItemFromBlockingTheOthers(t *testing.T) {
	s, rie := esmServer(t)
	rie.answerWith(failOn("k0"))
	mapTable(t, s, `,"BatchSize":1,"ParallelizationFactor":10`)
	var ids []string
	for i := range 12 {
		ids = append(ids, fmt.Sprintf("k%d", i))
	}
	putItems(t, s, ids...)
	bad := streamRecord{Dynamodb: map[string]any{"Keys": map[string]any{"id": map[string]any{"S": "k0"}}}}
	var others []string
	for _, id := range ids {
		rec := streamRecord{Dynamodb: map[string]any{"Keys": map[string]any{"id": map[string]any{"S": id}}}}
		if laneOf(rec, 10) != laneOf(bad, 10) {
			others = append(others, id)
		}
	}
	waitFor(t, func() bool {
		got := rie.batches()
		return !slices.ContainsFunc(others, func(id string) bool { return !slices.Contains(got, id) })
	}, "the other lanes were held up")
}

func TestATumblingWindowCarriesState(t *testing.T) {
	s, rie := esmServer(t)
	clock := &testClock{}
	s.useClock(clock)
	rie.answerWith(func(payload []byte) (string, string) {
		var event struct {
			State   map[string]int `json:"state"`
			Records []any
		}
		_ = json.Unmarshal(payload, &event)
		return fmt.Sprintf(`{"state":{"n":%d}}`, event.State["n"]+len(event.Records)), ""
	})
	mapTable(t, s, `,"BatchSize":1,"TumblingWindowInSeconds":900`)
	// Two records, which may fall either side of a boundary only once in 900 s.
	putItems(t, s, "a", "b")
	waitFor(t, func() bool { return rie.calledTimes() == 2 }, "both records never arrived")
	clock.advance(16 * time.Minute)
	waitFor(t, func() bool { return rie.calledTimes() == 3 }, "the window was never closed")
	var last map[string]any
	_ = json.Unmarshal(rie.payload(), &last)
	if last["isFinalInvokeForWindow"] != true || objMap(last["state"])["n"] != 2.0 || len(last["Records"].([]any)) != 0 {
		t.Errorf("the final call was %v", last)
	}
}

// The service failing to run a function uses up no retry.
func TestAThrottledBatchIsNotDiscarded(t *testing.T) {
	s, rie := esmServer(t)
	clock := &testClock{}
	s.useClock(clock)
	lambdaCall(t, s, http.MethodPut, "/2017-10-31/functions/writer/concurrency", `{"ReservedConcurrentExecutions":0}`)
	uuid := mapTable(t, s, `,"MaximumRetryAttempts":0`)
	putItems(t, s, "a")
	waitFor(t, func() bool {
		_, doc := esmCall(t, s, http.MethodGet, mappingsPath+"/"+uuid, "")
		return strings.Contains(str(doc["LastProcessingResult"]), "Rate Exceeded")
	}, "the throttle was never reported")
	lambdaCall(t, s, http.MethodDelete, "/2017-10-31/functions/writer/concurrency", "")
	clock.advance(time.Minute)
	waitForInvocation(t, rie)
}

func TestAMappingRefusesSettingsItCannotHonour(t *testing.T) {
	s, _ := esmServer(t)
	arn := makeStreamingTable(t, s, "events")
	for extra, want := range map[string]string{
		`"BatchSize":10001`:                              "BatchSize",
		`"BatchSize":0`:                                  "BatchSize",
		`"MaximumBatchingWindowInSeconds":301`:           "MaximumBatchingWindowInSeconds",
		`"ParallelizationFactor":11`:                     "ParallelizationFactor",
		`"MaximumRecordAgeInSeconds":59`:                 "MaximumRecordAgeInSeconds",
		`"MaximumRetryAttempts":10001`:                   "MaximumRetryAttempts",
		`"TumblingWindowInSeconds":901`:                  "TumblingWindowInSeconds",
		`"FunctionResponseTypes":["Everything"]`:         "ReportBatchItemFailures",
		`"FilterCriteria":{"Filters":[{"Pattern":"x"}]}`: "Invalid filter pattern",
		`"FilterCriteria":{"Filters":[{"Pattern":"{\"a\":[{\"wildcard\":\"x*\"}]}"}]}`:                "wildcard",
		`"DestinationConfig":{"OnFailure":{"Destination":"arn:aws:sns:us-east-1:1:t"}}`:               "SNS",
		`"DestinationConfig":{"OnFailure":{"Destination":"arn:aws:sqs:us-east-1:000000000000:nope"}}`: "does not exist",
		`"DestinationConfig":{"OnSuccess":{"Destination":"arn:aws:s3:::b"}}`:                          "OnFailure",
		`"KMSKeyArn":"arn:aws:kms:us-east-1:1:key/k"`:                                                 "KMS",
		`"StartingPosition":"AT_TIMESTAMP"`:                                                           "StartingPosition",
		`"StartingPosition":""`:                                                                       "StartingPosition",
	} {
		body := `{"EventSourceArn":"` + arn + `","FunctionName":"writer","StartingPosition":"LATEST",` + extra + `}`
		code, doc := esmCall(t, s, http.MethodPost, mappingsPath, body)
		if code != 400 || !strings.Contains(str(doc["message"]), want) {
			t.Errorf("%s: %d %v", extra, code, doc["message"])
		}
	}
	// Empty settings, which is how an SDK sends what it was not given.
	if code, doc := esmCall(t, s, http.MethodPost, mappingsPath, `{"EventSourceArn":"`+arn+`","FunctionName":"writer",
		"StartingPosition":"LATEST","KMSKeyArn":"","MetricsConfig":{"Metrics":[]},"DestinationConfig":{"OnFailure":{}}}`); code != 202 {
		t.Errorf("empty settings were refused: %d %v", code, doc)
	}
}

func TestAMappingOntoAnAliasRunsTheVersionBehindIt(t *testing.T) {
	s, _ := esmServer(t)
	lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions/writer/versions", `{}`)
	lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions/writer/aliases", `{"Name":"live","FunctionVersion":"1"}`)
	arn := makeStreamingTable(t, s, "events")
	code, doc := esmCall(t, s, http.MethodPost, mappingsPath,
		`{"EventSourceArn":"`+arn+`","FunctionName":"writer:live","StartingPosition":"LATEST"}`)
	if code != 202 || doc["FunctionArn"] != s.lambdaARN("writer")+":live" {
		t.Errorf("the alias was dropped: %d %v", code, doc["FunctionArn"])
	}
}

// A batch being retried when Nimbus stops is still that batch afterwards.
func TestALaneSurvivesInTheStore(t *testing.T) {
	s, rie := esmServer(t)
	rie.answerWith(failOn("bad"))
	uuid := mapTable(t, s, `,"BatchSize":2`)
	putItems(t, s, "bad", "good")
	waitFor(t, func() bool { m, _ := s.loadESM(uuid); return len(m.NimbusLanes) == 1 && m.NimbusLanes[0].Attempts > 0 }, "no attempt was recorded")
	s.stopPollers()
	m, _ := s.loadESM(uuid)
	if m.MaximumRetryAttempts != -1 || len(m.NimbusLanes[0].Ends) != 1 {
		t.Errorf("the stored mapping is %+v", m)
	}
	// One saved before these settings existed means "no limit" by their absence.
	var old eventSourceMapping
	_ = json.Unmarshal([]byte(`{"UUID":"u","BatchSize":7,"nimbusCursor":9}`), &old)
	if old.MaximumRetryAttempts != -1 || old.MaximumRecordAgeInSeconds != -1 || old.ParallelizationFactor != 1 || old.BatchSize != 7 {
		t.Errorf("an old mapping reads as %+v", old.esmSettings)
	}
}

func TestAMappingHasTags(t *testing.T) {
	s, _ := esmServer(t)
	uuid := mapTable(t, s, `,"Tags":{"a":"1"}`)
	path := "/2017-03-31/tags/" + url.PathEscape(s.esmARN(uuid))
	if rec, _ := lambdaCall(t, s, http.MethodPost, path, `{"Tags":{"b":"2"}}`); rec.Code != 204 {
		t.Fatalf("tagging: %d", rec.Code)
	}
	lambdaCall(t, s, http.MethodDelete, path+"?tagKeys=a", "")
	if _, doc := lambdaCall(t, s, http.MethodGet, path, ""); len(objMap(doc["Tags"])) != 1 || objMap(doc["Tags"])["b"] != "2" {
		t.Errorf("tags: %v", doc)
	}
}
