package azure

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// putTopic creates a custom topic and answers its id, endpoint and key1.
func (f *egFixture) putTopic(t *testing.T, name string, props map[string]any) (id, endpoint, key string) {
	t.Helper()
	id = f.rg + "/providers/Microsoft.EventGrid/topics/" + name
	if props == nil {
		props = map[string]any{}
	}
	if code, b := do(t, f.srv, "PUT", id, map[string]any{"location": "East US", "properties": props}); code != 200 && code != 201 {
		t.Fatalf("PUT topic = %d: %v", code, b)
	}
	_, b := do(t, f.srv, "GET", id, nil)
	endpoint = str(b["properties"].(map[string]any)["endpoint"])
	_, keys := do(t, f.srv, "POST", id+"/listKeys", nil)
	return id, endpoint, str(keys["key1"])
}

// publishTo posts to a topic's endpoint through the test server, with the
// endpoint's host as Host, as a client resolving the name would.
func (f *egFixture) publishTo(t *testing.T, endpoint, body string, header map[string]string) (int, string) {
	t.Helper()
	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", f.srv.URL+u.RequestURI(), strings.NewReader(body))
	req.Host = u.Host
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func topicSAS(resource, expiry, key string) string {
	r, e := url.QueryEscape(resource), url.QueryEscape(expiry)
	kb, _ := base64.StdEncoding.DecodeString(key)
	m := hmac.New(sha256.New, kb)
	m.Write([]byte("r=" + r + "&e=" + e))
	return "r=" + r + "&e=" + e + "&s=" + url.QueryEscape(base64.StdEncoding.EncodeToString(m.Sum(nil)))
}

const oneGridEvent = `[{"id":"1807","eventType":"recordInserted","subject":"myapp/vehicles/motorcycles",
	"eventTime":"2017-08-10T21:03:07+00:00","data":{"make":"Ducati","model":"Monster"},"dataVersion":"1.0"}]`

func TestATopicsEndpointCarriesOurPortAndItsRegion(t *testing.T) {
	f := newEventGridFixture(t)
	_, ep, _ := f.putTopic(t, "MyTopic", nil)
	u, _ := url.Parse(f.srv.URL)
	want := "https://mytopic.eastus-1.eventgrid.nimbus.localhost:" + u.Port() + "/api/events"
	if ep != want {
		t.Errorf("endpoint %s, want %s", ep, want)
	}
}

// Microsoft's own sample event, published with key1, reaches a queue
// subscription on the topic -- under both subscription paths.
func TestAPublishedEventReachesTheTopicsSubscriptions(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putTopic(t, "orders", nil)
	f.subscribe(t, id+"/providers/Microsoft.EventGrid/eventSubscriptions/scoped", map[string]any{"destination": queueDest(f.acct, "kv")})
	f.subscribe(t, id+"/eventSubscriptions/child", map[string]any{"destination": queueDest(f.acct, "kv2")})
	code, body := f.publishTo(t, ep+"?api-version=2018-01-01", oneGridEvent, map[string]string{"aeg-sas-key": key})
	if code != 200 {
		t.Fatalf("publish = %d %s", code, body)
	}
	for _, q := range []string{"kv", "kv2"} {
		evs := f.messages(t, q)
		if len(evs) != 1 {
			t.Fatalf("%s got %d events", q, len(evs))
		}
		e := evs[0]
		if str(e["id"]) != "1807" || str(e["topic"]) != id || str(e["metadataVersion"]) != "1" || str(e["eventType"]) != "recordInserted" {
			t.Errorf("%s got %v", q, e)
		}
	}
}

func TestTheKeyMayTravelInTheQueryAndAWrongOneIsRefused(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putTopic(t, "q", nil)
	f.subscribe(t, id+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, "kv")})
	if code, b := f.publishTo(t, ep+"?aeg-sas-key="+url.QueryEscape(key), oneGridEvent, nil); code != 200 {
		t.Fatalf("query key = %d %s", code, b)
	}
	_, keys := do(t, f.srv, "POST", id+"/listKeys", nil)
	if code, _ := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-key": str(keys["key2"])}); code != 200 {
		t.Errorf("key2 = %d", code)
	}
	for name, h := range map[string]map[string]string{
		"wrong key": {"aeg-sas-key": base64.StdEncoding.EncodeToString([]byte("nope"))},
		"no key":    nil,
		"bearer":    {"Authorization": "Bearer x"},
	} {
		if code, b := f.publishTo(t, ep, oneGridEvent, h); code != 401 {
			t.Errorf("%s = %d %s", name, code, b)
		} else if name == "bearer" && !strings.Contains(b, "Entra") {
			t.Errorf("bearer refusal does not name Entra: %s", b)
		}
	}
	if n := len(f.messages(t, "kv")); n != 2 {
		t.Errorf("%d events delivered, want 2", n)
	}
}

// A SAS token, signed as azure-eventgrid's generate_sas signs it, in both
// headers; tampering, expiry, and a token for another topic are refused.
func TestASASTokenIsVerified(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putTopic(t, "sas", nil)
	f.subscribe(t, id+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, "kv")})
	future := time.Now().Add(time.Hour).UTC().Format("2006-01-02 15:04:05+00:00")
	good := topicSAS(ep+"?apiVersion=2018-01-01", future, key)
	if code, b := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-token": good}); code != 200 {
		t.Fatalf("aeg-sas-token = %d %s", code, b)
	}
	if code, b := f.publishTo(t, ep, oneGridEvent, map[string]string{"Authorization": "SharedAccessSignature " + good}); code != 200 {
		t.Fatalf("Authorization = %d %s", code, b)
	}
	// .NET's en-US expiry, Microsoft's C# sample.
	cs := topicSAS(ep, time.Now().Add(time.Hour).UTC().Format("1/2/2006 3:04:05 PM"), key)
	if code, b := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-token": cs}); code != 200 {
		t.Fatalf("C# expiry = %d %s", code, b)
	}
	tampered := strings.Replace(good, "&e=", "&e=2099", 1)
	past := topicSAS(ep, time.Now().Add(-time.Minute).UTC().Format("2006-01-02 15:04:05+00:00"), key)
	other := topicSAS(strings.Replace(ep, "sas.", "other.", 1), future, key)
	unreadable := topicSAS(ep, "soon", key)
	for name, c := range map[string]struct{ token, want string }{
		"tampered":   {tampered, "signature"},
		"expired":    {past, "expired"},
		"other":      {other, "does not lie under"},
		"unreadable": {unreadable, "not a date"},
		"partial":    {"r=x&e=y", "r=, e= and s="},
	} {
		code, b := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-token": c.token})
		if code != 401 || !strings.Contains(b, c.want) {
			t.Errorf("%s = %d %s, want 401 naming %q", name, code, b, c.want)
		}
	}
	if n := len(f.messages(t, "kv")); n != 3 {
		t.Errorf("%d events delivered, want 3", n)
	}
}

func TestDisableLocalAuthRefusesKeysAndTokens(t *testing.T) {
	f := newEventGridFixture(t)
	_, ep, key := f.putTopic(t, "noauth", map[string]any{"disableLocalAuth": true})
	if code, b := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-key": key}); code != 401 || !strings.Contains(b, "disableLocalAuth") {
		t.Errorf("key = %d %s", code, b)
	}
	tok := topicSAS(ep, time.Now().Add(time.Hour).UTC().Format(time.RFC3339), key)
	if code, _ := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-token": tok}); code != 401 {
		t.Errorf("token = %d", code)
	}
}

func TestABadEventIsRefusedAndNothingIsDelivered(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putTopic(t, "strict", nil)
	f.subscribe(t, id+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, "kv")})
	h := map[string]string{"aeg-sas-key": key}
	ok := `{"id":"1","eventType":"t","subject":"s","eventTime":"2026-12-18T10:00:00","data":{}}`
	cases := map[string]struct{ body, want string }{
		"not an array":   {ok, "array"},
		"no subject":     {`[{"id":"1","eventType":"t","eventTime":"2026-12-18T10:00:00Z","data":{}}]`, "subject"},
		"no data":        {`[{"id":"1","eventType":"t","subject":"s","eventTime":"2026-12-18T10:00:00Z"}]`, "data"},
		"bad time":       {`[{"id":"1","eventType":"t","subject":"s","eventTime":"yesterday","data":{}}]`, "eventTime"},
		"wrong topic":    {`[{"id":"1","topic":"/other","eventType":"t","subject":"s","eventTime":"2026-12-18T10:00:00Z","data":{}}]`, "topic"},
		"bad metadata":   {`[{"id":"1","metadataVersion":"2","eventType":"t","subject":"s","eventTime":"2026-12-18T10:00:00Z","data":{}}]`, "metadataVersion"},
		"one bad of two": {"[" + ok + `,{"id":"2"}]`, "Event 1"},
		"not json":       {`[{`, "JSON"},
		"empty":          {`[]`, "no events"},
	}
	for name, c := range cases {
		code, b := f.publishTo(t, ep, c.body, h)
		if code != 400 || !strings.Contains(b, c.want) {
			t.Errorf("%s = %d %s, want 400 naming %q", name, code, b, c.want)
		}
	}
	if n := len(f.messages(t, "kv")); n != 0 {
		t.Errorf("%d events delivered from refused requests", n)
	}
	// Microsoft's PowerShell sample sends a time with no zone: accepted.
	if code, b := f.publishTo(t, ep, "["+ok+"]", h); code != 200 {
		t.Errorf("Get-Date -Format s time = %d %s", code, b)
	}
}

func TestTooMuchIsRefusedWith413(t *testing.T) {
	f := newEventGridFixture(t)
	_, ep, key := f.putTopic(t, "big", nil)
	h := map[string]string{"aeg-sas-key": key}
	huge := `[{"id":"1","eventType":"t","subject":"s","eventTime":"2026-12-18T10:00:00Z","data":"` + strings.Repeat("x", 1<<20) + `"}]`
	if code, _ := f.publishTo(t, ep, huge, h); code != 413 {
		t.Errorf("over 1 MB = %d", code)
	}
	many := "[" + strings.TrimSuffix(strings.Repeat(`{"id":"1","eventType":"t","subject":"s","eventTime":"2026-12-18T10:00:00Z","data":1},`, 5001), ",") + "]"
	if code, b := f.publishTo(t, ep, many, h); code != 413 {
		t.Errorf("5001 events = %d %.100s", code, b)
	}
}

func TestAWrongEndpointIs404AndAGetIs405(t *testing.T) {
	f := newEventGridFixture(t)
	_, ep, key := f.putTopic(t, "e", nil)
	h := map[string]string{"aeg-sas-key": key}
	if code, _ := f.publishTo(t, strings.Replace(ep, "/api/events", "/api/other", 1), oneGridEvent, h); code != 404 {
		t.Errorf("wrong path = %d", code)
	}
	if code, b := f.publishTo(t, strings.Replace(ep, "e.eastus", "nosuch.eastus", 1), oneGridEvent, h); code != 404 || !strings.Contains(b, "No Event Grid topic") {
		t.Errorf("unknown topic = %d %s", code, b)
	}
	u, _ := url.Parse(ep)
	req, _ := http.NewRequest("GET", f.srv.URL+u.Path, nil)
	req.Host = u.Host
	res, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 405 {
		t.Errorf("GET = %d", res.StatusCode)
	}
}

// CloudEvents in, as the SDK sends them (a batch) and as one object; out
// as CloudEvents, the only schema such a topic may deliver.
func TestACloudEventsTopic(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putTopic(t, "ce", map[string]any{"inputSchema": "CloudEventSchemaV1_0"})
	sub := id + "/eventSubscriptions/s"
	f.subscribe(t, sub, map[string]any{"destination": queueDest(f.acct, "kv")})
	_, read := do(t, f.srv, "GET", sub, nil)
	if s := str(read["properties"].(map[string]any)["eventDeliverySchema"]); s != "CloudEventSchemaV1_0" {
		t.Errorf("a CloudEvents topic's subscription delivers %q", s)
	}
	if code, b := do(t, f.srv, "PUT", id+"/eventSubscriptions/eg", map[string]any{"properties": map[string]any{
		"destination": queueDest(f.acct, "kv"), "eventDeliverySchema": "EventGridSchema"}}); code != 400 || !strings.Contains(str(b["error"].(map[string]any)["message"]), "CloudEventSchemaV1_0") {
		t.Errorf("EventGridSchema from a CloudEvents topic = %d %v", code, b)
	}
	h := map[string]string{"aeg-sas-key": key, "Content-Type": "application/cloudevents-batch+json; charset=utf-8"}
	batch := `[{"id":"a","source":"/src","type":"T","specversion":"1.0","comexampleext":"v","data":{"n":1}}]`
	if code, b := f.publishTo(t, ep, batch, h); code != 200 {
		t.Fatalf("batch = %d %s", code, b)
	}
	single := `{"id":"b","source":"/src","type":"T","specversion":"1.0","subject":"x"}`
	if code, b := f.publishTo(t, ep, single, map[string]string{"aeg-sas-key": key, "Content-Type": "application/cloudevents+json"}); code != 200 {
		t.Fatalf("single = %d %s", code, b)
	}
	if code, b := f.publishTo(t, ep, `[{"id":"c","source":"/s","type":"T"}]`, h); code != 400 || !strings.Contains(b, "specversion") {
		t.Errorf("no specversion = %d %s", code, b)
	}
	evs := f.messages(t, "kv")
	if len(evs) != 2 || str(evs[0]["comexampleext"]) != "v" || str(evs[0]["source"]) != "/src" {
		t.Errorf("delivered %v, want the CloudEvents as sent, extension kept", evs)
	}
}

// Event Grid in, CloudEvents out: Nimbus's mapping, the system sources'.
func TestAGridEventDeliveredAsACloudEvent(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putTopic(t, "conv", nil)
	f.subscribe(t, id+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, "kv"), "eventDeliverySchema": "CloudEventSchemaV1_0"})
	if code, _ := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-key": key}); code != 200 {
		t.Fatal(code)
	}
	evs := f.messages(t, "kv")
	if len(evs) != 1 || str(evs[0]["type"]) != "recordInserted" || str(evs[0]["source"]) != id || str(evs[0]["specversion"]) != "1.0" {
		t.Errorf("delivered %v", evs)
	}
}

// Microsoft's input-mappings example: mapped, defaulted, and delivered as
// Event Grid and as the input itself.
func TestACustomSchemaTopicMapsItsEvents(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putTopic(t, "custom", map[string]any{"inputSchema": "CustomEventSchema", "inputSchemaMapping": map[string]any{
		"inputSchemaMappingType": "Json",
		"properties": map[string]any{
			"eventType":   map[string]any{"sourceField": "myEventTypeField"},
			"subject":     map[string]any{"defaultValue": "DefaultSubject"},
			"dataVersion": map[string]any{"defaultValue": "1.0"},
		}}})
	f.subscribe(t, id+"/eventSubscriptions/grid", map[string]any{"destination": queueDest(f.acct, "kv")})
	// Filtered as Microsoft documents for a custom schema: on data.*, which
	// only the Event Grid form has.
	f.subscribe(t, id+"/eventSubscriptions/raw", map[string]any{"destination": queueDest(f.acct, "kv2"), "eventDeliverySchema": "CustomInputSchema",
		"filter": map[string]any{"advancedFilters": []any{
			map[string]any{"operatorType": "StringBeginsWith", "key": "data.resource", "values": []any{"Users/"}}}}})
	ev := `[{"myEventTypeField":"Created","resource":"Users/example/Messages/1000","resourceData":{"someDataField1":"SomeDataFieldValue"}}]`
	if code, b := f.publishTo(t, ep, ev, map[string]string{"aeg-sas-key": key}); code != 200 {
		t.Fatalf("publish = %d %s", code, b)
	}
	g := f.messages(t, "kv")
	if len(g) != 1 || str(g[0]["eventType"]) != "Created" || str(g[0]["subject"]) != "DefaultSubject" ||
		str(g[0]["dataVersion"]) != "1.0" || str(g[0]["topic"]) != id || str(g[0]["id"]) == "" ||
		str(g[0]["data"].(map[string]any)["resource"]) != "Users/example/Messages/1000" {
		t.Errorf("mapped event %v", g)
	}
	r := f.messages(t, "kv2")
	if len(r) != 1 || str(r[0]["myEventTypeField"]) != "Created" || r[0]["eventType"] != nil {
		t.Errorf("raw event %v", r)
	}
	if code, b := f.publishTo(t, ep, `[{"other":1}]`, map[string]string{"aeg-sas-key": key}); code != 400 || !strings.Contains(b, "eventType") {
		t.Errorf("unmappable = %d %s", code, b)
	}
	// CustomInputSchema from an Event Grid topic is refused at create.
	gid, _, _ := f.putTopic(t, "plain", nil)
	if code, _ := do(t, f.srv, "PUT", gid+"/eventSubscriptions/raw", map[string]any{"properties": map[string]any{
		"destination": queueDest(f.acct, "kv"), "eventDeliverySchema": "CustomInputSchema"}}); code != 400 {
		t.Errorf("CustomInputSchema from an Event Grid topic = %d", code)
	}
}

// A topic's subscriptions get subject and advanced filters like any other.
func TestATopicsFiltersDecide(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putTopic(t, "filt", nil)
	f.subscribe(t, id+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, "kv"),
		"filter": map[string]any{"subjectBeginsWith": "myapp/", "advancedFilters": []any{
			map[string]any{"operatorType": "StringIn", "key": "data.make", "values": []any{"ducati"}},
			map[string]any{"operatorType": "NumberGreaterThan", "key": "data.cc", "value": 500.0},
		}}})
	h := map[string]string{"aeg-sas-key": key}
	for _, e := range []string{
		`{"id":"keep","eventType":"t","subject":"myapp/a","eventTime":"2026-12-18T10:00:00Z","data":{"make":"Ducati","cc":900}}`,
		`{"id":"small","eventType":"t","subject":"myapp/a","eventTime":"2026-12-18T10:00:00Z","data":{"make":"Ducati","cc":125}}`,
		`{"id":"bmw","eventType":"t","subject":"myapp/a","eventTime":"2026-12-18T10:00:00Z","data":{"make":"BMW","cc":900}}`,
		`{"id":"subj","eventType":"t","subject":"other/a","eventTime":"2026-12-18T10:00:00Z","data":{"make":"Ducati","cc":900}}`,
	} {
		if code, b := f.publishTo(t, ep, "["+e+"]", h); code != 200 {
			t.Fatalf("publish = %d %s", code, b)
		}
	}
	evs := f.messages(t, "kv")
	if len(evs) != 1 || str(evs[0]["id"]) != "keep" {
		t.Errorf("delivered %v, want only keep", evs)
	}
}

func TestATopicKeyCanBeRegenerated(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key1 := f.putTopic(t, "regen", nil)
	_, before := do(t, f.srv, "POST", id+"/listKeys", nil)
	code, after := do(t, f.srv, "POST", id+"/regenerateKey", map[string]any{"keyName": "key1"})
	if code != 200 || str(after["key1"]) == "" || str(after["key1"]) == key1 || str(after["key2"]) != str(before["key2"]) {
		t.Fatalf("regenerate = %d %v (before %v)", code, after, before)
	}
	if code, _ := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-key": key1}); code != 401 {
		t.Errorf("old key1 still publishes: %d", code)
	}
	if code, _ := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-key": str(after["key1"])}); code != 200 {
		t.Errorf("new key1 = %d", code)
	}
	// Re-applying the topic keeps the regenerated key.
	do(t, f.srv, "PUT", id, map[string]any{"location": "East US", "properties": map[string]any{}})
	if _, again := do(t, f.srv, "POST", id+"/listKeys", nil); str(again["key1"]) != str(after["key1"]) {
		t.Errorf("a re-apply moved key1")
	}
	if code, _ := do(t, f.srv, "POST", id+"/regenerateKey", map[string]any{"keyName": "key3"}); code != 400 {
		t.Errorf("key3 = %d", code)
	}
}

// Subscriptions under domains, domain topics, partner topics and namespace
// topics went through unchecked. Partner and namespace topics are refused by
// name; a domain's and a domain topic's are delivered since 2026-12-18, so
// they get the checks every other subscription gets -- here, the refusal of
// a webhook off this machine.
func TestUnservedSubscriptionParentsAreRefused(t *testing.T) {
	f := newEventGridFixture(t)
	eg := f.rg + "/providers/Microsoft.EventGrid/"
	do(t, f.srv, "PUT", eg+"domains/d", map[string]any{"location": "eastus"})
	do(t, f.srv, "PUT", eg+"domains/d/topics/dt", map[string]any{"properties": map[string]any{}})
	do(t, f.srv, "PUT", eg+"partnerTopics/p", map[string]any{"location": "eastus"})
	do(t, f.srv, "PUT", eg+"namespaces/n", map[string]any{"location": "eastus"})
	do(t, f.srv, "PUT", eg+"namespaces/n/topics/nt", map[string]any{"properties": map[string]any{}})
	hook := map[string]any{"properties": map[string]any{"destination": map[string]any{
		"endpointType": "WebHook", "properties": map[string]any{"endpointUrl": "https://example.com"}}}}
	for path, want := range map[string]string{
		"domains/d/eventSubscriptions/s":                               "hostname it serves",
		"domains/d/topics/dt/eventSubscriptions/s":                     "hostname it serves",
		"partnerTopics/p/eventSubscriptions/s":                         "partner topic",
		"namespaces/n/topics/nt/eventSubscriptions/s":                  "Event Grid namespaces",
		"domains/d/providers/Microsoft.EventGrid/eventSubscriptions/s": "hostname it serves",
	} {
		code, b := do(t, f.srv, "PUT", eg+path, hook)
		msg, _ := b["error"].(map[string]any)
		if code != 400 || !strings.Contains(str(msg["message"]), want) {
			t.Errorf("%s = %d %v, want 400 naming %q", path, code, b, want)
		}
	}
	// And a topic subscription to an off-machine webhook is refused, as on
	// every other source.
	id, _, _ := f.putTopic(t, "t", nil)
	if code, _ := do(t, f.srv, "PUT", id+"/eventSubscriptions/w", hook); code != 400 {
		t.Errorf("topic subscription to example.com = %d", code)
	}
	if code, _ := do(t, f.srv, "PUT", f.rg+"/providers/Microsoft.EventGrid/topics/nosuch/providers/Microsoft.EventGrid/eventSubscriptions/s",
		map[string]any{"properties": map[string]any{"destination": queueDest(f.acct, "kv")}}); code != 400 && code != 404 {
		t.Errorf("subscription on a missing topic = %d", code)
	}
}

// The certificate for a topic's region is minted only while a topic lives
// there, and the endpoint's name is in the hosts containers are given.
func TestATopicsRegionGetsACertificateAndAHostAlias(t *testing.T) {
	f := newEventGridFixture(t)
	f.putTopic(t, "cert", nil)
	certs, err := core.EnsureCerts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := core.NewMinter(certs)
	if err != nil {
		t.Fatal(err)
	}
	get := f.az.GetCertificate(m)
	c, err := get(&tls.ClientHelloInfo{ServerName: "cert.eastus-1." + EventGridSuffix})
	if err != nil || c == nil {
		t.Fatalf("no certificate for a live topic's region: %v", err)
	}
	if c, _ := get(&tls.ClientHelloInfo{ServerName: "x.westus-1." + EventGridSuffix}); c != nil {
		t.Error("a certificate was minted for a region holding no topic")
	}
	found := false
	for _, h := range f.az.DataPlaneHosts() {
		if h == "cert.eastus-1."+EventGridSuffix {
			found = true
		}
	}
	if !found {
		t.Errorf("DataPlaneHosts lacks the topic: %v", f.az.DataPlaneHosts())
	}
}

// A custom topic is not a system topic's source.
func TestASystemTopicCannotWrapACustomTopic(t *testing.T) {
	f := newEventGridFixture(t)
	id, _, _ := f.putTopic(t, "wrapped", nil)
	st := f.rg + "/providers/Microsoft.EventGrid/systemTopics/st"
	do(t, f.srv, "PUT", st, map[string]any{"location": "eastus", "properties": map[string]any{"source": id, "topicType": customTopicType}})
	if code, _ := do(t, f.srv, "PUT", st+"/eventSubscriptions/s", map[string]any{"properties": map[string]any{
		"destination": queueDest(f.acct, "kv")}}); code != 400 {
		t.Errorf("subscription under a system topic over a custom topic = %d", code)
	}
}

// A subscription asking for a schema its topic's events cannot take --
// refused at create now, but one stored before that check -- gets nothing
// rather than an empty message.
func TestAnUndeliverableSchemaDeliversNothing(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putTopic(t, "ce2", map[string]any{"inputSchema": "CloudEventSchemaV1_0"})
	subID := id + "/eventSubscriptions/old"
	body, _ := json.Marshal(map[string]any{"properties": map[string]any{"destination": queueDest(f.acct, "kv"), "eventDeliverySchema": "EventGridSchema"}})
	f.az.store.Put(&core.Resource{ID: subID, Type: typeEventGridTopicSub, Name: "old", ParentID: id, Cloud: "azure", Body: body})
	if code, b := f.publishTo(t, ep, `[{"id":"a","source":"/s","type":"T","specversion":"1.0"}]`, map[string]string{"aeg-sas-key": key}); code != 200 {
		t.Fatalf("publish = %d %s", code, b)
	}
	if n := f.az.egRetry.len(); n != 0 {
		t.Errorf("%d events held for an undeliverable schema", n)
	}
	if q := f.az.storage.Store().Account("stevents").Queue("kv"); q != nil && len(q.Get(32, time.Minute, false)) != 0 {
		t.Error("an empty message was delivered")
	}
}
