package aws

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// Whose CORS headers a browser is sent: the configuration's, or the function's.
func TestAFunctionURLsCORSOrTheHandlers(t *testing.T) {
	s, rie, u := urlServer(t)
	call := func(method string, h ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, strings.TrimPrefix(u, s.cfg.PublicURL), nil)
		for i := 0; i < len(h); i += 2 {
			r.Header.Set(h[i], h[i+1])
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	origin := func(w *httptest.ResponseRecorder) string { return w.Header().Get("Access-Control-Allow-Origin") }
	rie.setResponse(`{"statusCode":201,"headers":{"Access-Control-Allow-Origin":"http://own","Access-Control-Max-Age":"1"},"body":"b"}`)
	preflight := []string{"Origin", "https://a.test", "Access-Control-Request-Method", "POST"}

	// None configured: the function answers for itself, a preflight too.
	if w := call("OPTIONS", preflight...); w.Code != 201 || origin(w) != "http://own" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	if rec, _ := lambdaCall(t, s, http.MethodPut, urlPath, `{"AuthType":"NONE","Cors":{"MaxAge":86401}}`); rec.Code != 400 {
		t.Errorf("a MaxAge of over a day: %d", rec.Code)
	}
	if rec, _ := lambdaCall(t, s, http.MethodPut, urlPath, `{"AuthType":"NONE","Cors":{"AllowOrigins":["https://a.test"],"AllowMethods":["GET","POST"]}}`); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	before := rie.calledTimes()
	if w := call("OPTIONS", preflight...); w.Code != 200 || origin(w) != "https://a.test" {
		t.Errorf("a preflight: %d %v", w.Code, w.Header())
	}
	if w := call("OPTIONS", "Origin", "https://a.test", "Access-Control-Request-Method", "DELETE"); origin(w) != "" {
		t.Errorf("a method not allowed: %v", w.Header())
	}
	if rie.calledTimes() != before {
		t.Error("a preflight ran the handler")
	}
	if w := call("GET", "Origin", "https://a.test"); w.Code != 201 || origin(w) != "https://a.test" || w.Header().Get("Access-Control-Max-Age") != "" {
		t.Errorf("the configured headers replace the function's: %d %v", w.Code, w.Header())
	}
	if w := call("GET", "Origin", "https://b.test"); w.Code != 201 || origin(w) != "" {
		t.Errorf("another origin: %d %v", w.Code, w.Header())
	}
	if w := call("GET"); origin(w) != "http://own" {
		t.Errorf("no origin at all: %v", w.Header())
	}
	rie.setResponse(`{"statusCode":0,"body":"{}"}`)
	if w := call("GET"); w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("the defaults: %d %v", w.Code, w.Header())
	}
}

func TestAFunctionURLThatCannotRun(t *testing.T) {
	s, _, u := urlServer(t)
	call := func() *httptest.ResponseRecorder { return callURL(t, s, u, "GET", "", "") }
	if code, doc := esmCall(t, s, http.MethodPut, "/2017-10-31/functions/writer/concurrency", `{"ReservedConcurrentExecutions":0}`); code != 200 {
		t.Fatal(doc)
	}
	if w := call(); w.Code != 429 {
		t.Errorf("throttled: %d", w.Code)
	}
	esmCall(t, s, http.MethodDelete, "/2017-10-31/functions/writer/concurrency", "")
	_ = updateTyped(s, s.lambdaARN("writer"), func(f *lambdaFunction) { f.State = statePendingLambda })
	s.lambda.Stop(t.Context(), s.lambda.Get(s.lambdaARN("writer")))
	if w := call(); w.Code != 503 {
		t.Errorf("not running: %d %s", w.Code, w.Body)
	}
	// A second URL is refused, and a change keeps what it does not name.
	if rec, _ := lambdaCall(t, s, http.MethodPost, urlPath, `{"AuthType":"NONE"}`); rec.Code != 409 {
		t.Errorf("a second URL: %d", rec.Code)
	}
	lambdaCall(t, s, http.MethodPut, urlPath, `{"Cors":{"AllowOrigins":["*"]}}`)
	if _, doc := lambdaCall(t, s, http.MethodPut, urlPath, `{"AuthType":"AWS_IAM"}`); doc["AuthType"] != "AWS_IAM" || doc["Cors"] == nil || doc["FunctionUrl"] != u {
		t.Errorf("a change of one setting: %v", doc)
	}
	if _, doc := lambdaCall(t, s, http.MethodPut, urlPath, `{"Cors":{}}`); doc["Cors"] != nil {
		t.Errorf("CORS taken away: %v", doc)
	}
	for _, body := range []string{`{"AuthType":"OPEN"}`, `{"AuthType":"NONE","InvokeMode":"FAST"}`, `{"AuthType":`} {
		if rec, _ := lambdaCall(t, s, http.MethodPut, urlPath, body); rec.Code != 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
}

func TestMappingsAreListedByWhatTheyJoin(t *testing.T) {
	s, _ := esmServer(t)
	mapTable(t, s, `,"Enabled":false,"DestinationConfig":{"OnFailure":{"Destination":"`+plainQueue(t, s, "dead")+`"}},"FilterCriteria":{"Filters":[{"Pattern":"{\"eventName\":[\"INSERT\"]}"}]}`)
	for query, want := range map[string]int{
		"": 1, "?FunctionName=writer": 1, "?FunctionName=other": 0,
		"?EventSourceArn=arn:aws:dynamodb:us-east-1:000000000000:table/other/stream/x": 0,
	} {
		_, doc := esmCall(t, s, http.MethodGet, mappingsPath+query, "")
		got := objList(doc["EventSourceMappings"])
		if len(got) != want {
			t.Errorf("%q: %v", query, got)
		}
		if want == 1 && (!strings.HasSuffix(str(at(got[0], "DestinationConfig", "OnFailure", "Destination")), ":dead") || got[0]["FilterCriteria"] == nil ||
			fmt.Sprint(got[0]["FunctionResponseTypes"]) != "[]") {
			t.Errorf("%v", got[0])
		}
	}
	for _, body := range []string{`{"FunctionName":"writer"}`, `{"EventSourceArn":"arn:aws:dynamodb:us-east-1:000000000000:table/events/stream/x"}`} {
		if code, _ := esmCall(t, s, http.MethodPost, mappingsPath, body); code != 400 {
			t.Errorf("%s: %d", body, code)
		}
	}
}

// Each change of the configuration is stored, and one the container carries
// starts another.
func TestEachConfigurationChangeIsKept(t *testing.T) {
	s, f := newLambdaTestServer(t)
	f.FailRun = errors.New("no")
	createWriter(t, s)
	s.waitForStarts()
	for field, c := range map[string]struct {
		value   string
		restart bool
	}{
		"MemorySize": {`512`, true}, "Timeout": {`42`, true}, "Handler": {`"b.run"`, true}, "Role": {`"arn:aws:iam::000000000000:role/other"`, true},
		"Runtime": {`"nodejs20.x"`, true}, "Description": {`"words"`, false}, "Environment": {`{"Variables":{"A":"1"}}`, true},
	} {
		rec, doc := lambdaCall(t, s, http.MethodPut, "/2015-03-31/functions/writer/configuration", `{"`+field+`":`+c.value+`}`)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", field, rec.Code, rec.Body)
		}
		if (doc["LastUpdateStatus"] == updateInProgress) != c.restart {
			t.Errorf("%s: LastUpdateStatus is %v", field, doc["LastUpdateStatus"])
		}
		s.waitForStarts()
		_, doc = lambdaCall(t, s, http.MethodGet, "/2015-03-31/functions/writer/configuration", "")
		if got, _ := json.Marshal(doc[field]); string(got) != c.value {
			t.Errorf("%s reads %s, want %s", field, got, c.value)
		}
	}
	_, list := lambdaCall(t, s, http.MethodGet, "/2015-03-31/functions/", "")
	if got := objList(list["Functions"]); len(got) != 1 || got[0]["FunctionName"] != "writer" {
		t.Errorf("the list: %v", list)
	}
}

func TestSettingsOfANetworkAndOfLogging(t *testing.T) {
	s, _ := esmServer(t)
	made := func(ask, tag string) string {
		_, body := query(t, s, "ec2", "Action="+ask+"&Version="+ec2Version)
		return cutBetween(string(body), "<"+tag+">", "</"+tag+">")
	}
	vpc := func(cidr string) (sub, group string) {
		id := made("CreateVpc&CidrBlock="+cidr, "vpcId")
		sub = made("CreateSubnet&VpcId="+id+"&CidrBlock="+cidr, "subnetId")
		group = made("CreateSecurityGroup&GroupName=g&GroupDescription=d&VpcId="+id, "groupId")
		return sub, group
	}
	subA, groupA := vpc("10.0.0.0/16")
	subB, groupB := vpc("10.1.0.0/16")
	set := func(body string) (int, string) {
		rec, _ := lambdaCall(t, s, http.MethodPut, "/2015-03-31/functions/writer/configuration", body)
		return rec.Code, rec.Body.String()
	}
	network := func(subnets, groups string) string {
		return `{"VpcConfig":{"SubnetIds":[` + subnets + `],"SecurityGroupIds":[` + groups + `]}}`
	}
	q := func(v string) string { return `"` + v + `"` }
	for body, says := range map[string]string{
		network(q(subA), ""):                                                  "needs SubnetIds and SecurityGroupIds",
		network(q(subA)+","+q(subB), q(groupA)):                               "different VPCs",
		network(q(subA), q(groupB)):                                           "does not exist in",
		`{"LoggingConfig":{"LogFormat":"JSON","SystemLogLevel":"ERROR"}}`:     "SystemLogLevel",
		`{"LoggingConfig":{"LogFormat":"JSON","ApplicationLogLevel":"LOUD"}}`: "ApplicationLogLevel",
		`{"LoggingConfig":{"LogFormat":"Text","ApplicationLogLevel":"INFO"}}`: "needs LogFormat JSON",
	} {
		if code, got := set(body); code != 400 || !strings.Contains(got, says) {
			t.Errorf("%s: %d %s", body, code, got)
		}
	}
	if code, got := set(network(q(subA), q(groupA))); code != 200 || !strings.Contains(got, `"VpcId":"vpc-`) {
		t.Errorf("%d %s", code, got)
	}
}

// LogType=Tail is the end of what the handler printed, and at most 4 KB of it.
func TestATailedLog(t *testing.T) {
	s, _ := esmServer(t)
	call := func(h ...string) string {
		r := httptest.NewRequest("POST", "/2015-03-31/functions/writer/invocations", strings.NewReader("{}"))
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=nimbus/20261223/us-east-1/lambda/aws4_request, SignedHeaders=host, Signature=0")
		for i := 0; i < len(h); i += 2 {
			r.Header.Set(h[i], h[i+1])
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if _, has := w.Header()["X-Amz-Log-Result"]; !has {
			return "none"
		}
		raw, _ := base64.StdEncoding.DecodeString(w.Header().Get("X-Amz-Log-Result"))
		return string(raw)
	}
	if got := call(); got != "none" {
		t.Errorf("not asked for: %q", got)
	}
	if got := call("X-Amz-Log-Type", "Tail"); got == "none" {
		t.Error("asked for and not sent")
	}
	lines := handlerLines("START RequestId: x Version: $LATEST\nmine\n\n23 Dec 2026 00:00:00,000 [INFO] (rapid) INVOKE\nEND RequestId: x\nREPORT RequestId: x\tMemory Size: 3008 MB\n")
	if !slices.Equal(lines, []string{"mine"}) {
		t.Errorf("the emulator's own lines: %q", lines)
	}
}

func TestFilterLimitsAndLists(t *testing.T) {
	for pattern, want := range map[string]string{
		`{"a":[{"anything-but":[["x"]]}]}`: "anything-but", `{"a":[{"anything-but":{"prefix":"x"}}]}`: "anything-but",
		`{"a":["` + strings.Repeat("x", 4096) + `"]}`: "4096",
	} {
		if _, err := filterOf(t, pattern); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40s: %v", pattern, err)
		}
	}
	many := &filterCriteria{}
	for range maxFilters + 1 {
		many.Filters = append(many.Filters, struct {
			Pattern string `json:"Pattern"`
		}{`{"a":["b"]}`})
	}
	if _, err := many.compile(); err == nil {
		t.Error("more filters than a mapping may have")
	}
	for pattern, want := range map[string]bool{
		`{"list":["b"]}`: true, `{"list":["c"]}`: false, `{"node":[{"exists":true}]}`: false, `{"none":["x"]}`: false,
		`{"n":[{"numeric":[">",1]}]}`: true, `{"list":[{"numeric":[">",1]}]}`: false,
	} {
		p, err := filterOf(t, pattern)
		if err != nil {
			t.Fatal(err)
		}
		if got := matchesFilters(p, exactJSON([]byte(`{"list":["a","b"],"node":{"x":1},"n":2}`))); got != want {
			t.Errorf("%s: %v", pattern, got)
		}
	}
}

// How a batch is cut: by its size, by the end of a tumbling window, and by the
// lane an item belongs to.
func TestHowABatchIsGathered(t *testing.T) {
	s, _ := esmServer(t)
	uuid := mapTable(t, s, `,"Enabled":false,"BatchSize":100,"ParallelizationFactor":2`)
	m, _ := s.loadESM(uuid)
	table, aerr := s.streamTableFor(m.EventSourceArn)
	if aerr != nil {
		t.Fatal(aerr)
	}
	big := strings.Repeat("x", 300000)
	for i := range 40 {
		if code, doc := dynamoCall(t, s, "PutItem", fmt.Sprintf(`{"TableName":"events","Item":{"id":{"S":"k%d"},"b":{"S":"%s"}}}`, i, big)); code != 200 {
			t.Fatal(doc)
		}
	}
	lanes := [2][]streamRecord{}
	for i := range lanes {
		lane := esmLane{}
		for range 20 {
			batch, passed, full := s.gather(m, lane, i, table, nil, time.Now())
			raw, _ := json.Marshal(streamEventRecords(batch, m.EventSourceArn))
			if len(raw) > esmMaxPayload+100000 {
				t.Fatalf("a batch of %d bytes", len(raw))
			}
			lanes[i] = append(lanes[i], batch...)
			if !full {
				break
			}
			lane.Cursor = batch[len(batch)-1].sequence
			_ = passed
		}
	}
	if len(lanes[0]) == 0 || len(lanes[1]) == 0 || len(lanes[0])+len(lanes[1]) != 40 {
		t.Errorf("%d and %d records", len(lanes[0]), len(lanes[1]))
	}
	// Fewer lanes begin where the slowest was.
	_ = updateTyped(s, s.esmARN(uuid), func(m *eventSourceMapping) {
		m.NimbusLanes, m.ParallelizationFactor = []esmLane{{Cursor: 9}, {Cursor: 4}, {Cursor: 7}}, 1
	})
	m, _ = s.loadESM(uuid)
	s.arrangeLanes(m)
	if m, _ = s.loadESM(uuid); len(m.NimbusLanes) != 1 || m.NimbusLanes[0].Cursor != 4 {
		t.Errorf("%+v", m.NimbusLanes)
	}
}

func TestWhatWaitsForAFunctionGoesWithIt(t *testing.T) {
	s, _ := esmServer(t)
	arn := s.lambdaARN("writer")
	publish(t, s, "writer", `{}`)
	if code, doc := esmCall(t, s, http.MethodPut, "/2019-09-25/functions/writer/event-invoke-config?Qualifier=1", `{"MaximumRetryAttempts":0}`); code != 200 {
		t.Fatal(doc)
	}
	_ = updateTyped(s, arn, func(f *lambdaFunction) { f.State = statePendingLambda })
	for _, target := range []string{arn, arn + ":1", s.lambdaARN("writer-two")} {
		s.events.send(target, newSQSMessage("{}", nil, nil), time.Hour)
	}
	if code, doc := esmCall(t, s, http.MethodDelete, "/2015-03-31/functions/writer?Qualifier=1", ""); code != 204 {
		t.Fatal(code, doc)
	}
	fn, _ := s.loadFunction("writer")
	if s.events.count(arn+":1") != 0 || s.events.count(arn) != 1 || fn.NimbusInvokeConfigs["1"] != nil {
		t.Errorf("after the version: %v %+v", s.events.names(), fn.NimbusInvokeConfigs)
	}
	s.dropEvents(arn)
	if s.events.count(arn) != 0 || s.events.count(s.lambdaARN("writer-two")) != 1 {
		t.Errorf("after the function: %v", s.events.names())
	}
}

func TestThereIsNoURLToChange(t *testing.T) {
	s, _ := esmServer(t)
	if rec, _ := lambdaCall(t, s, http.MethodPut, urlPath, `{"AuthType":"NONE"}`); rec.Code != 404 {
		t.Errorf("%d", rec.Code)
	}
}

// One lane, one step at a time: a mapping whose poller is not running.
func laneAt(t *testing.T, s *Server, extra string) (m func() *eventSourceMapping, step func() bool) {
	t.Helper()
	uuid := mapTable(t, s, `,"Enabled":false`+extra)
	s.waitForStarts()
	_ = updateTyped(s, s.esmARN(uuid), func(m *eventSourceMapping) { m.NimbusEnabled = true })
	m = func() *eventSourceMapping { got, _ := s.loadESM(uuid); return got }
	s.arrangeLanes(m())
	return m, func() bool { return s.laneStep(t.Context(), uuid, 0) }
}

func TestATumblingWindowEndsWhereTheNextBegins(t *testing.T) {
	s, rie := esmServer(t)
	rie.setResponse(`{"state":{"n":1}}`)
	m, step := laneAt(t, s, `,"TumblingWindowInSeconds":60`)
	putItems(t, s, "a", "b")
	// The second record is of the next minute.
	arn := m().EventSourceArn
	table, _ := s.streamTableFor(arn)
	s.streams.mu.Lock()
	records := s.streams.records[table]
	first, _ := records[0].Dynamodb["ApproximateCreationDateTime"].(float64)
	records[1].Dynamodb["ApproximateCreationDateTime"] = first + 60
	s.streams.mu.Unlock()
	rie.reset()
	step()
	if got := rie.batches(); fmt.Sprint(got) != "[a]" || !strings.Contains(string(rie.payload()), `"state":{}`) {
		t.Fatalf("the first window: %q %s", got, rie.payload())
	}
	step()
	if got := string(rie.payload()); !strings.Contains(got, `"isFinalInvokeForWindow":true`) || !strings.Contains(got, `"n":1`) {
		t.Fatalf("its end: %s", got)
	}
	step()
	if got := rie.batches(); fmt.Sprint(got) != "[a  b]" {
		t.Errorf("then the next: %q", got)
	}
}

func TestALaneMovesPastWhatItDoesNotSend(t *testing.T) {
	s, rie := esmServer(t)
	m, step := laneAt(t, s, `,"FilterCriteria":{"Filters":[{"Pattern":"{\"eventName\":[\"REMOVE\"]}"}]}`)
	putItems(t, s, "a", "b")
	rie.reset()
	step()
	if lane := m().NimbusLanes[0]; lane.Cursor < 2 || rie.calledTimes() != 0 {
		t.Errorf("%+v after %d calls", lane, rie.calledTimes())
	}
	// A lane told to wait does.
	if code, doc := dynamoCall(t, s, "DeleteItem", `{"TableName":"events","Key":{"id":{"S":"a"}}}`); code != 200 {
		t.Fatal(doc)
	}
	_ = updateTyped(s, s.esmARN(m().UUID), func(m *eventSourceMapping) { m.NimbusLanes[0].Next = time.Now().Add(time.Hour) })
	if step(); rie.calledTimes() != 0 {
		t.Error("it did not wait")
	}
	_ = updateTyped(s, s.esmARN(m().UUID), func(m *eventSourceMapping) { m.NimbusLanes[0].Next = time.Time{} })
	if step(); fmt.Sprint(rie.batches()) != "[a]" {
		t.Errorf("%q", rie.batches())
	}
}

func TestPartOfARetriedBatchExpires(t *testing.T) {
	s, rie := esmServer(t)
	m, step := laneAt(t, s, `,"MaximumRecordAgeInSeconds":60`)
	putItems(t, s, "a", "b", "c")
	table, _ := s.streamTableFor(m().EventSourceArn)
	s.streams.mu.Lock()
	records := s.streams.records[table]
	at, _ := records[0].Dynamodb["ApproximateCreationDateTime"].(float64)
	records[0].Dynamodb["ApproximateCreationDateTime"] = at - 120
	s.streams.mu.Unlock()
	// a and b failed together once, and are tried again as they were.
	end := records[1].sequence
	_ = updateTyped(s, s.esmARN(m().UUID), func(m *eventSourceMapping) {
		m.NimbusLanes[0].Ends, m.NimbusLanes[0].Attempts = []int64{end}, 1
	})
	rie.reset()
	step()
	if lane := m().NimbusLanes[0]; len(lane.Ends) != 1 || lane.Attempts != 1 || lane.Cursor != records[0].sequence {
		t.Errorf("once a is too old: %+v", lane)
	}
	step()
	step()
	if got := fmt.Sprint(rie.batches()); got != "[b c]" {
		t.Errorf("%s", got)
	}
}

func TestAnImageFunctionsCodeIsAnotherImage(t *testing.T) {
	s, f := newLambdaTestServer(t)
	f.Images["app:1"], f.Images["app:2"] = true, true
	f.FailRun = errors.New("no")
	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions", `{"FunctionName":"im","PackageType":"Image","Role":"r","Code":{"ImageUri":"app:1"}}`)
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	s.waitForStarts()
	if rec, _ := lambdaCall(t, s, http.MethodPut, "/2015-03-31/functions/im/code", `{"ZipFile":"`+pyZip(t)+`"}`); rec.Code != 400 {
		t.Errorf("a zip for an image function: %d", rec.Code)
	}
	if rec, _ := lambdaCall(t, s, http.MethodPut, "/2015-03-31/functions/im/code", `{"ImageUri":"app:2"}`); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	s.waitForStarts()
	if fn, _ := s.loadFunction("im"); fn.NimbusImage != "app:2" || fn.CodeSha256 != sha256Base64([]byte("app:2")) {
		t.Errorf("%s %s", fn.NimbusImage, fn.CodeSha256)
	}
}
