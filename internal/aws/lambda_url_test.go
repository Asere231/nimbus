package aws

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Lambda function URLs. The configuration is the easy half; the shape of
// the EVENT and the interpretation of the RESPONSE are where the protocol
// lives, and both are exercised here through the real HTTP path against
// the fake RIE that lambda_esm_test.go already provides.

const urlPath = "/2021-10-31/functions/writer/url"

// urlServer is a Lambda server with a function whose container is a fake
// RIE, plus a function URL configured.
func urlServer(t *testing.T) (*Server, *fakeRIE, string) {
	t.Helper()
	s, rie := esmServer(t)
	rec, doc := lambdaCall(t, s, http.MethodPost, urlPath, `{"AuthType": "NONE"}`)
	if rec.Code != 201 {
		t.Fatalf("creating the function url: %d %s", rec.Code, rec.Body)
	}
	u, _ := doc["FunctionUrl"].(string)
	if u == "" {
		t.Fatalf("no FunctionUrl in %v", doc)
	}
	return s, rie, u
}

// callURL calls a function URL the way anything holding it would: no
// credentials at all, which is what AuthType NONE means.
func callURL(t *testing.T, s *Server, fullURL, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	// The path Nimbus serves, taken off the URL it handed out rather than
	// composed here -- so a change to the shape shows up as a failure
	// rather than being hidden by a literal that happens to match.
	trimmed := strings.TrimPrefix(fullURL, s.cfg.PublicURL)
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, trimmed+path, nil)
	} else {
		req = httptest.NewRequest(method, trimmed+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestAFunctionURLConfigRoundTrips(t *testing.T) {
	s, _, u := urlServer(t)

	if !strings.Contains(u, lambdaURLPrefix) {
		t.Errorf("FunctionUrl = %q, want a path under %s", u, lambdaURLPrefix)
	}
	rec, doc := lambdaCall(t, s, http.MethodGet, urlPath, "")
	if rec.Code != 200 {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	if doc["FunctionUrl"] != u {
		t.Errorf("the url changed between reads: %v then %v", u, doc["FunctionUrl"])
	}
	if doc["AuthType"] != "NONE" || doc["InvokeMode"] != "BUFFERED" {
		t.Errorf("AuthType/InvokeMode = %v/%v", doc["AuthType"], doc["InvokeMode"])
	}

	// The id is DERIVED from the ARN, so the provider -- which stores
	// `function_url` and re-reads it on every refresh -- sees no diff.
	rec, again := lambdaCall(t, s, http.MethodGet, urlPath, "")
	if rec.Code != 200 || again["FunctionUrl"] != u {
		t.Errorf("a second read disagreed: %v", again["FunctionUrl"])
	}

	// Listed, and then gone.
	_, list := lambdaCall(t, s, http.MethodGet, "/2021-10-31/functions/writer/urls", "")
	if configs, _ := list["FunctionUrlConfigs"].([]any); len(configs) != 1 {
		t.Errorf("listed %v", list["FunctionUrlConfigs"])
	}
	if rec, _ := lambdaCall(t, s, http.MethodDelete, urlPath, ""); rec.Code != 204 {
		t.Errorf("delete: %d", rec.Code)
	}
	// 404 with ResourceNotFoundException, which is the code the provider
	// is written to tolerate when no URL is configured.
	rec, doc = lambdaCall(t, s, http.MethodGet, urlPath, "")
	// REST-JSON spells the field lowercase, beside the `__type` that
	// carries the exception name -- the two spellings different SDK
	// versions read.
	if rec.Code != 404 || doc["message"] == nil || doc["__type"] == nil {
		t.Errorf("after the delete: %d %v", rec.Code, doc)
	}
}

// The event is payload format 2.0, and the details matter: a handler
// looking up `headers["content-type"]` finds nothing if the names are not
// lower-cased, and one reading `requestContext.http.method` finds nothing
// if the method is only at the top level.
func TestAFunctionURLDeliversPayloadFormat2(t *testing.T) {
	s, rie, u := urlServer(t)

	// Appended WITHOUT a leading slash, which is how a caller uses a URL
	// that already ends in one. The test below covers the other spelling.
	rec := callURL(t, s, u, http.MethodPost, "orders?limit=5&tag=a", `{"id":7}`)
	if rec.Code != 200 {
		t.Fatalf("calling the url: %d %s", rec.Code, rec.Body)
	}

	var event map[string]any
	if err := json.Unmarshal(rie.payload(), &event); err != nil {
		t.Fatalf("the handler was not given JSON: %v\n%s", err, rie.payload())
	}
	if event["version"] != "2.0" {
		t.Errorf("version = %v, want 2.0", event["version"])
	}
	if event["rawPath"] != "/orders" {
		t.Errorf("rawPath = %v", event["rawPath"])
	}
	if event["rawQueryString"] != "limit=5&tag=a" {
		t.Errorf("rawQueryString = %v", event["rawQueryString"])
	}
	if event["body"] != `{"id":7}` {
		t.Errorf("body = %v", event["body"])
	}
	if event["isBase64Encoded"] != false {
		t.Errorf("a text body was marked base64: %v", event["isBase64Encoded"])
	}
	headers, _ := event["headers"].(map[string]any)
	if headers["content-type"] == nil {
		t.Errorf("headers are not lower-cased: %v", headers)
	}
	query, _ := event["queryStringParameters"].(map[string]any)
	if query["limit"] != "5" {
		t.Errorf("queryStringParameters = %v", query)
	}
	ctx, _ := event["requestContext"].(map[string]any)
	httpCtx, _ := ctx["http"].(map[string]any)
	if httpCtx["method"] != http.MethodPost {
		t.Errorf("requestContext.http.method = %v", httpCtx["method"])
	}
	if httpCtx["path"] != "/orders" {
		t.Errorf("requestContext.http.path = %v", httpCtx["path"])
	}
	if ctx["requestId"] == nil {
		t.Error("requestContext carries no requestId")
	}
}

// A handler MAY shape the response, and MAY just return a value. Both
// have to work: real Lambda tells them apart by whether `statusCode` is
// present, and a handler returning `{"ok": true}` is an object too -- so
// "is it an object" is the wrong question.
func TestAFunctionURLInterpretsTheHandlersResponse(t *testing.T) {
	s, rie, u := urlServer(t)

	// 1. A response envelope.
	rie.setResponse(`{"statusCode":201,"headers":{"Content-Type":"text/plain","X-Thing":"yes"},"body":"created"}`)
	rec := callURL(t, s, u, http.MethodGet, "/", "")
	if rec.Code != 201 {
		t.Errorf("statusCode was not honoured: %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("X-Thing"); got != "yes" {
		t.Errorf("a handler header did not reach the response: %q", got)
	}
	if rec.Body.String() != "created" {
		t.Errorf("body = %q", rec.Body.String())
	}

	// 2. A plain value, which is NOT an envelope and must come back
	//    verbatim as 200 JSON.
	rie.setResponse(`{"ok":true}`)
	rec = callURL(t, s, u, http.MethodGet, "/", "")
	if rec.Code != 200 {
		t.Errorf("a plain value answered %d, want 200", rec.Code)
	}
	if strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Errorf("a plain value was not returned verbatim: %q", rec.Body.String())
	}

	// 3. A base64 body is decoded, which is how binary travels.
	rie.setResponse(`{"statusCode":200,"isBase64Encoded":true,"body":"aGVsbG8="}`)
	rec = callURL(t, s, u, http.MethodGet, "/", "")
	if rec.Body.String() != "hello" {
		t.Errorf("a base64 body was not decoded: %q", rec.Body.String())
	}
}

// A handler that THREW is a 502 here, not a 200 carrying the error. There
// is no X-Amz-Function-Error header for a browser to read, so the status
// has to say it.
func TestAThrowingHandlerIsABadGateway(t *testing.T) {
	s, rie, u := urlServer(t)
	rie.setFunctionError("Unhandled")
	rie.setResponse(`{"errorMessage":"boom","errorType":"Exception"}`)

	rec := callURL(t, s, u, http.MethodGet, "/", "")
	if rec.Code != http.StatusBadGateway {
		t.Errorf("a thrown handler answered %d, want 502", rec.Code)
	}
	// And the handler's own error text is NOT leaked to the caller, which
	// is what real Lambda does: a function URL answers a generic body.
	if strings.Contains(rec.Body.String(), "boom") {
		t.Errorf("the handler's error reached the caller: %s", rec.Body)
	}
}

// A URL nobody configured is a 404, and an HTTP one rather than a Lambda
// error envelope -- whoever called it holds a URL, not an SDK.
func TestAnUnknownFunctionURLIs404(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	req := httptest.NewRequest(http.MethodGet, lambdaURLPrefix+"deadbeef/", nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Errorf("an unconfigured url answered %d, want 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "ResourceNotFound") {
		t.Errorf("an SDK error envelope was returned to a plain HTTP caller: %s", rec.Body)
	}
}

// Both spellings of appending a path reach the handler as one slash. A
// real function URL ends in "/", so a caller writes `{url}orders`; one
// who writes `{url}/orders` sends a double slash, and a handler matching
// `rawPath == "/orders"` would miss it.
func TestAFunctionURLPathIsNormalised(t *testing.T) {
	s, rie, u := urlServer(t)

	for _, suffix := range []string{"orders", "/orders"} {
		rie.reset()
		if rec := callURL(t, s, u, http.MethodGet, suffix, ""); rec.Code != 200 {
			t.Fatalf("calling %q: %d", suffix, rec.Code)
		}
		var event map[string]any
		if err := json.Unmarshal(rie.payload(), &event); err != nil {
			t.Fatal(err)
		}
		if event["rawPath"] != "/orders" {
			t.Errorf("appending %q gave rawPath %v, want /orders", suffix, event["rawPath"])
		}
	}
}

// Whoever asks, a run is recorded with the function it was of. A call that
// Nimbus refused ran nothing.
func TestEveryRunIsRecordedWithItsFunction(t *testing.T) {
	s, _, u := urlServer(t)
	runs := func() (n int, id string) {
		for _, e := range s.bus.History() {
			if e.Action == "invoke" {
				n, id = n+1, e.ResourceID
				if e.Method == "" {
					t.Error("the feed has no word for a run")
				}
			}
		}
		return
	}
	callURL(t, s, u, http.MethodGet, "", "")
	if n, id := runs(); n != 1 || !strings.Contains(id, ":function:") || !s.store.Exists(id) {
		t.Fatalf("%d runs recorded, of %q", n, id)
	}
	callURL(t, s, u[:len(u)-5]+"zzzz/", http.MethodGet, "", "")
	if n, _ := runs(); n != 1 {
		t.Errorf("a refused call was recorded as a run")
	}
}
