package azure

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type nsFixture struct {
	*egFixture
	id, host, key string
}

func newNamespaceFixture(t *testing.T) *nsFixture {
	t.Helper()
	f := &nsFixture{egFixture: newEventGridFixture(t)}
	f.id = f.rg + "/providers/Microsoft.EventGrid/namespaces/ns1"
	mustPut(t, f.srv, f.id, map[string]any{"location": "East US", "identity": map[string]any{"type": "SystemAssigned"},
		"properties": map[string]any{}})
	_, got := do(t, f.srv, "GET", f.id, nil)
	f.host = str(got["properties"].(map[string]any)["topicsConfiguration"].(map[string]any)["hostname"])
	_, keys := do(t, f.srv, "POST", f.id+"/listKeys", nil)
	f.key = str(keys["key1"])
	mustPut(t, f.srv, f.id+"/topics/orders", map[string]any{"properties": map[string]any{}})
	return f
}

func (f *nsFixture) queueSub(t *testing.T, name string, queue map[string]any, extra map[string]any) string {
	t.Helper()
	props := map[string]any{"deliveryConfiguration": map[string]any{"deliveryMode": "Queue", "queue": queue}}
	for k, v := range extra {
		props[k] = v
	}
	id := f.id + "/topics/orders/eventSubscriptions/" + name
	mustPut(t, f.srv, id, map[string]any{"properties": props})
	return id
}

// call is one data-plane request, with the namespace's key unless told.
func (f *nsFixture) call(t *testing.T, path, body string, header map[string]string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("POST", f.srv.URL+path, strings.NewReader(body))
	req.Host = f.host
	req.Header.Set("Authorization", "SharedAccessKey "+f.key)
	req.Header.Set("Content-Type", "application/cloudevents+json; charset=utf-8")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func cloudEvent(id string) string {
	return `{"specversion":"1.0","id":"` + id + `","source":"/shop","type":"order.created","subject":"o/` + id + `","data":{"n":` + "1" + `}}`
}

func (f *nsFixture) publish(t *testing.T, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if code, out := f.call(t, "/topics/orders:publish?api-version=2024-06-01", cloudEvent(id), nil); code != 200 || len(out) != 0 {
			t.Fatalf("publish = %d %v", code, out)
		}
	}
}

type pulled struct {
	token string
	count float64
	event map[string]any
}

func (f *nsFixture) pull(t *testing.T, sub, query string) []pulled {
	t.Helper()
	code, out := f.call(t, "/topics/orders/eventsubscriptions/"+sub+":receive?"+query, "", nil)
	if code != 200 {
		t.Fatalf("receive = %d %v", code, out)
	}
	var got []pulled
	for _, raw := range asSlice(out["value"]) {
		m := raw.(map[string]any)
		b := m["brokerProperties"].(map[string]any)
		got = append(got, pulled{str(b["lockToken"]), b["deliveryCount"].(float64), m["event"].(map[string]any)})
	}
	return got
}

func (f *nsFixture) settle(t *testing.T, sub, op string, tokens ...string) (ok []any, failed []any) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"lockTokens": tokens})
	verb, q, _ := strings.Cut(op, "?")
	code, out := f.call(t, "/topics/orders/eventsubscriptions/"+sub+":"+verb+"?"+q, string(raw), nil)
	if code != 200 || out["succeededLockTokens"] == nil || out["failedLockTokens"] == nil {
		t.Fatalf("%s = %d %v", op, code, out)
	}
	return asSlice(out["succeededLockTokens"]), asSlice(out["failedLockTokens"])
}

func (f *nsFixture) rules(t *testing.T, subID string) egQueueRules {
	t.Helper()
	res, err := testServers[f.srv].store.Get(subID)
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := testServers[f.srv].readNamespaceSubscription(res)
	return sub.rules
}

func TestANamespaceIsFilledInAndRefusesWhatItCannotBe(t *testing.T) {
	f := newNamespaceFixture(t)
	u, _ := url.Parse(f.srv.URL)
	if want := "ns1.eastus-1.eventgrid.nimbus.localhost:" + u.Port(); f.host != want {
		t.Errorf("hostname %q, want %q", f.host, want)
	}
	_, ns := do(t, f.srv, "GET", f.id, nil)
	if sku := ns["sku"].(map[string]any); str(sku["name"]) != "Standard" || sku["capacity"] != 1.0 {
		t.Errorf("sku %v", sku)
	}
	_, topic := do(t, f.srv, "GET", f.id+"/topics/orders", nil)
	if p := topic["properties"].(map[string]any); p["eventRetentionInDays"] != 1.0 || str(p["inputSchema"]) != "CloudEventSchemaV1_0" {
		t.Errorf("topic %v", p)
	}
	sub := f.queueSub(t, "sub1", map[string]any{}, nil)
	_, got := do(t, f.srv, "GET", sub, nil)
	q := got["properties"].(map[string]any)["deliveryConfiguration"].(map[string]any)["queue"].(map[string]any)
	if q["receiveLockDurationInSeconds"] != 60.0 || q["maxDeliveryCount"] != 10.0 || str(q["eventTimeToLive"]) != "P1D" {
		t.Errorf("queue defaults %v", q)
	}
	cases := []struct {
		id, want string
		body     map[string]any
	}{
		{f.rg + "/providers/Microsoft.EventGrid/namespaces/a_b", "not a valid", map[string]any{"location": "eastus"}},
		{f.rg + "/providers/Microsoft.EventGrid/namespaces/big", "capacity", map[string]any{"location": "eastus", "sku": map[string]any{"name": "Standard", "capacity": 41}}},
		{f.rg + "/providers/Microsoft.EventGrid/namespaces/dom", "customDomains", map[string]any{"location": "eastus",
			"properties": map[string]any{"topicsConfiguration": map[string]any{"customDomains": []any{map[string]any{"fullyQualifiedDomainName": "x.example.com"}}}}}},
		{f.id + "/topics/week", "eventRetentionInDays", map[string]any{"properties": map[string]any{"eventRetentionInDays": 8}}},
		{f.id + "/topics/orders/eventSubscriptions/none", "deliveryConfiguration", map[string]any{"properties": map[string]any{}}},
		{f.id + "/topics/orders/eventSubscriptions/lock", "receiveLockDurationInSeconds", map[string]any{"properties": map[string]any{
			"deliveryConfiguration": map[string]any{"deliveryMode": "Queue", "queue": map[string]any{"receiveLockDurationInSeconds": 30}}}}},
		{f.id + "/topics/orders/eventSubscriptions/ttl", "eventTimeToLive", map[string]any{"properties": map[string]any{
			"deliveryConfiguration": map[string]any{"deliveryMode": "Queue", "queue": map[string]any{"eventTimeToLive": "P2D"}}}}},
		{f.id + "/topics/orders/eventSubscriptions/sub1", "deliveryMode", map[string]any{"properties": map[string]any{
			"deliveryConfiguration": map[string]any{"deliveryMode": "Push", "push": map[string]any{"destination": webhookDest("https://x")}}}}},
		{f.id + "/topics/orders/eventSubscriptions/que", "StorageQueue", map[string]any{"properties": map[string]any{
			"deliveryConfiguration": map[string]any{"deliveryMode": "Push", "push": map[string]any{"destination": queueDest(f.acct, "kv")}}}}},
	}
	for _, c := range cases {
		if c.body["properties"] == nil {
			c.body["properties"] = map[string]any{}
		}
		code, out := do(t, f.srv, "PUT", c.id, c.body)
		if code != 400 || !strings.Contains(message(out), c.want) {
			t.Errorf("%s: %d %s, want a 400 naming %s", c.id, code, message(out), c.want)
		}
	}
	mustPut(t, f.srv, rgPath("rg2"), map[string]any{"location": "eastus"})
	other := rgPath("rg2") + "/providers/Microsoft.EventGrid/namespaces/NS1"
	if code, out := do(t, f.srv, "PUT", other, map[string]any{"location": "eastus"}); code != 409 {
		t.Errorf("a second ns1 in the region: %d %v", code, out)
	}
	if code, out := do(t, f.srv, "PUT", other, map[string]any{"location": "westus"}); code != 201 {
		t.Errorf("ns1 in another region: %d %v", code, out)
	}
}

func TestAnEventIsPulledAcknowledgedAndGone(t *testing.T) {
	f := newNamespaceFixture(t)
	sub := f.queueSub(t, "sub1", map[string]any{}, nil)
	f.publish(t, "a", "b", "c")
	one := f.pull(t, "sub1", "")
	if len(one) != 1 || str(one[0].event["id"]) != "a" || one[0].count != 1 || one[0].event["data"].(map[string]any)["n"] != 1.0 {
		t.Fatalf("maxEvents defaults to 1 and the oldest comes first: %+v", one)
	}
	rest := f.pull(t, "sub1", "maxEvents=10&maxWaitTime=10")
	if len(rest) != 2 {
		t.Fatalf("a locked event was handed out again, or one was missed: %+v", rest)
	}
	ok, failed := f.settle(t, "sub1", "acknowledge", one[0].token, rest[0].token, "nonsense")
	if len(ok) != 2 || len(failed) != 1 || str(failed[0].(map[string]any)["errorCode"]) != "BadToken" {
		t.Errorf("acknowledge: %v %v", ok, failed)
	}
	if _, failed := f.settle(t, "sub1", "acknowledge", one[0].token); len(failed) != 1 || str(failed[0].(map[string]any)["errorCode"]) != "TokenLost" {
		t.Errorf("a token used twice: %v", failed)
	}
	if n := testServers[f.srv].egQueues.count(sub); n != 1 {
		t.Errorf("%d events left, want the one still locked", n)
	}
}

func TestAReleasedEventComesBackNowOrAfterItsDelay(t *testing.T) {
	f := newNamespaceFixture(t)
	sub := f.queueSub(t, "sub1", map[string]any{}, nil)
	f.publish(t, "a")
	first := f.pull(t, "sub1", "")
	f.settle(t, "sub1", "release", first[0].token)
	again := f.pull(t, "sub1", "")
	if len(again) != 1 || again[0].count != 2 || again[0].token == first[0].token {
		t.Fatalf("after a release: %+v", again)
	}
	f.settle(t, "sub1", "release?releaseDelayInSeconds=60", again[0].token)
	q, r := testServers[f.srv].egQueues, f.rules(t, sub)
	if got, _ := q.receive(sub, r, 1, time.Now().Add(58*time.Second)); len(got) != 0 {
		t.Error("received before the delay had passed")
	}
	if got, _ := q.receive(sub, r, 1, time.Now().Add(61*time.Second)); len(got) != 1 {
		t.Error("not received after the delay")
	}
	if code, out := f.call(t, "/topics/orders/eventsubscriptions/sub1:release?releaseDelayInSeconds=7", `{"lockTokens":["x"]}`, nil); code != 400 {
		t.Errorf("a delay of 7 seconds: %d %v", code, out)
	}
}

func TestALockRunsOutIsRenewedAndIsNotRenewedForEver(t *testing.T) {
	f := newNamespaceFixture(t)
	sub := f.queueSub(t, "sub1", map[string]any{"receiveLockDurationInSeconds": 60}, nil)
	q, r := testServers[f.srv].egQueues, f.rules(t, sub)
	t0 := time.Now()
	q.add(sub, []egPublished{{json.RawMessage(cloudEvent("a")), "order.created"}}, t0)
	got, _ := q.receive(sub, r, 1, t0)
	tok := []string{got[0].Token}
	if ok, _, _ := q.settle(sub, r, "renewLock", tok, 0, t0.Add(50*time.Second)); len(ok) != 1 {
		t.Fatal("a live lock was not renewed")
	}
	if again, _ := q.receive(sub, r, 1, t0.Add(100*time.Second)); len(again) != 0 {
		t.Fatal("a renewed lock did not hold")
	}
	again, _ := q.receive(sub, r, 1, t0.Add(111*time.Second))
	if len(again) != 1 || again[0].Count != 2 {
		t.Fatalf("a lock that ran out: %+v", again)
	}
	if _, failed, _ := q.settle(sub, r, "acknowledge", tok, 0, t0.Add(112*time.Second)); len(failed) != 1 || failed[0].ErrorCode != "TokenLost" {
		t.Errorf("the lost lock's token: %+v", failed)
	}
	at := t0.Add(111 * time.Second)
	for m := 0; m < 63; m++ {
		at = at.Add(59 * time.Second)
		ok, failed, _ := q.settle(sub, r, "renewLock", []string{again[0].Token}, 0, at)
		if late := at.Sub(t0.Add(111*time.Second)) > time.Hour; late != (len(ok) == 0) {
			t.Fatalf("renewal %d at %s: %v %v", m, at.Sub(t0), ok, failed)
		} else if late {
			return
		}
	}
	t.Error("a lock was renewed past an hour")
}

func (f *nsFixture) dlConfig() map[string]any {
	return map[string]any{"identity": map[string]any{"type": "SystemAssigned"}, "deadLetterDestination": deadLetterTo(f.acct, "dead")}
}

func TestAnEventEndsAtItsLimitsAndIsDeadLettered(t *testing.T) {
	f := newNamespaceFixture(t)
	mustPut(t, f.srv, f.acct+"/blobServices/default/containers/dead", map[string]any{"properties": map[string]any{}})
	az := testServers[f.srv]
	sub := f.queueSub(t, "sub1", map[string]any{"maxDeliveryCount": 2, "eventTimeToLive": "PT5M",
		"deadLetterDestinationWithResourceIdentity": f.dlConfig()}, nil)
	f.publish(t, "rejected")
	got := f.pull(t, "sub1", "")
	f.settle(t, "sub1", "reject", got[0].token)
	f.publish(t, "twice")
	f.settle(t, "sub1", "release", f.pull(t, "sub1", "")[0].token)
	f.settle(t, "sub1", "release", f.pull(t, "sub1", "")[0].token)
	f.publish(t, "old")
	az.sweepNamespaceQueues(time.Now().Add(4 * time.Minute))
	if n := az.egQueues.count(sub); n != 1 {
		t.Fatalf("%d events before the time to live, want 1", n)
	}
	az.sweepNamespaceQueues(time.Now().Add(6 * time.Minute))
	if n := az.egQueues.count(sub); n != 0 {
		t.Fatalf("%d events after everything ended", n)
	}
	want := map[string][2]any{"rejected": {"rejected", 1.0}, "twice": {"attempts was exceeded", 2.0}, "old": {"time to live", 0.0}}
	c := az.storage.Store().Account("stevents").Container("dead")
	seen := 0
	for _, b := range c.Blobs("") {
		var ev map[string]any
		if err := json.Unmarshal(b.Content, &ev); err != nil {
			t.Fatalf("%s: %v", b.Name, err)
		}
		d, _ := ev["deadletterProperties"].(map[string]any)
		w := want[str(ev["id"])]
		if w[0] == nil || !strings.Contains(str(d["deadletterreason"]), w[0].(string)) || d["deliveryattempts"] != w[1] || str(d["publishutc"]) == "" {
			t.Errorf("%v dead-lettered as %v", ev["id"], d)
		}
		if !strings.HasPrefix(b.Name, "SUB1/") {
			t.Errorf("blob name %s", b.Name)
		}
		seen++
	}
	if seen != 3 {
		t.Errorf("%d dead letters, want 3", seen)
	}
}

func TestANamespaceSubscriptionsFiltersDecide(t *testing.T) {
	f := newNamespaceFixture(t)
	f.queueSub(t, "typed", map[string]any{}, map[string]any{"filtersConfiguration": map[string]any{
		"includedEventTypes": []any{"order.shipped"}}})
	f.queueSub(t, "subj", map[string]any{}, map[string]any{"filtersConfiguration": map[string]any{
		"filters": []any{map[string]any{"operatorType": "StringEndsWith", "key": "subject", "values": []any{"/b"}}}}})
	f.queueSub(t, "ended", map[string]any{}, map[string]any{"expirationTimeUtc": "2020-01-01T00:00:00Z"})
	f.publish(t, "a", "b")
	az := testServers[f.srv]
	for name, want := range map[string]int{"typed": 0, "subj": 1, "ended": 0} {
		if n := az.egQueues.count(f.id + "/topics/orders/eventSubscriptions/" + name); n != want {
			t.Errorf("%s holds %d, want %d", name, n, want)
		}
	}
}

func TestThreeContentModesArePublished(t *testing.T) {
	f := newNamespaceFixture(t)
	f.queueSub(t, "sub1", map[string]any{}, nil)
	pub := func(want int, body string, h map[string]string) {
		t.Helper()
		if code, out := f.call(t, "/topics/orders:publish", body, h); code != want {
			t.Errorf("publish %v %q = %d %v, want %d", h, body, code, out, want)
		}
	}
	pub(200, "["+cloudEvent("a")+","+cloudEvent("b")+"]", map[string]string{"Content-Type": "application/cloudevents-batch+json; charset=utf-8"})
	bin := func(id, ct string) map[string]string {
		return map[string]string{"Content-Type": ct, "ce-specversion": "1.0", "ce-id": id, "ce-source": "/s", "ce-type": "t", "ce-myext": "caf%C3%A9"}
	}
	pub(200, `{"x":1}`, bin("json", "application/json"))
	pub(200, "<a/>", bin("xml", "text/xml"))
	pub(200, "\x00\x01", bin("raw", "application/octet-stream"))
	pub(400, "{", bin("bad", "application/json"))
	pub(400, `{"id":"x"}`, nil)
	pub(400, "[]", map[string]string{"Content-Type": "application/cloudevents-batch+json"})
	pub(400, "["+cloudEvent("z")+"]", nil)
	pub(413, `{"specversion":"1.0","id":"big","source":"s","type":"t","data":"`+strings.Repeat("x", 1<<20)+`"}`, nil)
	got := map[string]map[string]any{}
	for _, p := range f.pull(t, "sub1", "maxEvents=100&maxWaitTime=10") {
		got[str(p.event["id"])] = p.event
	}
	if len(got) != 5 {
		t.Fatalf("%d events: %v", len(got), got)
	}
	if got["json"]["data"].(map[string]any)["x"] != 1.0 || str(got["json"]["myext"]) != "café" || str(got["json"]["datacontenttype"]) != "application/json" {
		t.Errorf("binary JSON: %v", got["json"])
	}
	if str(got["xml"]["data"]) != "<a/>" || str(got["raw"]["data_base64"]) != "AAE=" {
		t.Errorf("text %v, bytes %v", got["xml"], got["raw"])
	}
}

func TestWhoMayPublishAndReceive(t *testing.T) {
	f := newNamespaceFixture(t)
	f.queueSub(t, "sub1", map[string]any{}, nil)
	_, keys := do(t, f.srv, "POST", f.id+"/topics/orders/listKeys", nil)
	for name, c := range map[string]struct {
		auth string
		want int
	}{
		"topic key":  {"SharedAccessKey " + str(keys["key2"]), 200},
		"wrong key":  {"SharedAccessKey nope", 401},
		"none":       {"", 401},
		"entra":      {egBearer(map[string]any{"oid": "o", "aud": "https://eventgrid.azure.net"})["Authorization"], 200},
		"arm token":  {egBearer(map[string]any{"oid": "o", "aud": "https://management.azure.com"})["Authorization"], 401},
		"stale":      {egBearer(map[string]any{"oid": "o", "aud": "https://eventgrid.azure.net", "exp": 1000})["Authorization"], 401},
		"basic auth": {"Basic " + str(keys["key1"]), 401},
	} {
		if code, out := f.call(t, "/topics/orders:publish", cloudEvent("a"), map[string]string{"Authorization": c.auth}); code != c.want {
			t.Errorf("%s: %d %v, want %d", name, code, out, c.want)
		}
	}
	if code, _ := do(t, f.srv, "POST", f.id+"/regenerateKey", map[string]any{"keyName": "key1"}); code != 200 {
		t.Errorf("regenerateKey = %d", code)
	}
	if code, _ := f.call(t, "/topics/orders:publish", cloudEvent("a"), nil); code != 401 {
		t.Errorf("the old key after a regenerate: %d", code)
	}
	_, keys = do(t, f.srv, "POST", f.id+"/listKeys", nil)
	for path, want := range map[string]int{
		"/topics/nope:publish": 404, "/topics/orders/eventsubscriptions/nope:receive": 404,
		"/topics/orders/eventsubscriptions/sub1:explode": 404, "/topics/orders/eventsubscriptions/sub1:receive?maxEvents=101": 400,
		"/topics/orders/eventsubscriptions/sub1:receive?maxWaitTime=5": 400,
	} {
		if code, out := f.call(t, path, cloudEvent("a"), map[string]string{"Authorization": "SharedAccessKey " + str(keys["key1"])}); code != want {
			t.Errorf("%s = %d %v, want %d", path, code, out, want)
		}
	}
}

func TestPullingNeedsItsOwnRole(t *testing.T) {
	srv, _ := newTestServerWith(t, func(c *Config) { c.EnforceIAM = true })
	f := &nsFixture{egFixture: newEventGridFixtureOn(t, srv)}
	f.id = f.rg + "/providers/Microsoft.EventGrid/namespaces/ns1"
	mustPut(t, srv, f.id, map[string]any{"location": "eastus"})
	mustPut(t, srv, f.id+"/topics/orders", map[string]any{"properties": map[string]any{}})
	f.queueSub(t, "sub1", map[string]any{}, nil)
	f.host = "ns1.eastus-1.eventgrid.nimbus.localhost"
	const sender = "00000000-0000-0000-0000-00000000aaaa"
	assign(t, srv, f.id, roleEventGridDataSender, sender)
	tok := egBearer(map[string]any{"oid": sender})
	if code, out := f.call(t, "/topics/orders:publish", cloudEvent("a"), tok); code != 200 {
		t.Errorf("a Data Sender on the namespace publishing: %d %v", code, out)
	}
	const recv = "/topics/orders/eventsubscriptions/sub1:receive?maxWaitTime=10"
	code, out := f.call(t, recv, "", tok)
	if code != 403 || !strings.Contains(message(out), "Microsoft.EventGrid/events/receive/action") {
		t.Errorf("a Data Sender receiving: %d %v", code, out)
	}
	if code, _ := f.call(t, recv, "", egBearer(map[string]any{"oid": DefaultObjectID})); code != 200 {
		t.Errorf("the unrestricted identity receiving: %d", code)
	}
}

func TestAReceiveWaitsForAnEventAndStopsWithNimbus(t *testing.T) {
	f := newNamespaceFixture(t)
	sub := f.queueSub(t, "sub1", map[string]any{}, nil)
	az := testServers[f.srv]
	done := make(chan []pulled, 1)
	began := time.Now()
	go func() { done <- f.pull(t, "sub1", "maxWaitTime=10") }()
	time.Sleep(50 * time.Millisecond)
	az.egQueues.add(sub, []egPublished{{json.RawMessage(cloudEvent("late")), "order.created"}}, time.Now())
	if got := <-done; len(got) != 1 || time.Since(began) > 900*time.Millisecond {
		t.Errorf("%d events after %s", len(got), time.Since(began))
	}
	go func() { done <- f.pull(t, "sub1", "maxWaitTime=10") }()
	time.Sleep(50 * time.Millisecond)
	az.stopStreams()
	select {
	case got := <-done:
		if len(got) != 0 {
			t.Errorf("got %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("a receive held up the shutdown")
	}
}

func TestAPushSubscriptionDeliversAndDeadLettersItsOwnWay(t *testing.T) {
	f := newNamespaceFixture(t)
	az := testServers[f.srv]
	mustPut(t, f.srv, f.acct+"/blobServices/default/containers/dead", map[string]any{"properties": map[string]any{}})
	status := 200
	var headers http.Header
	var bodies []string
	az.egLocal = func(r *http.Request) localReply {
		if r.Method == http.MethodOptions {
			return localReply{status: 200, header: http.Header{"Webhook-Allowed-Origin": {"*"}}}
		}
		raw, _ := io.ReadAll(r.Body)
		headers, bodies = r.Header, append(bodies, string(raw))
		return localReply{status: status}
	}
	dest := webhookDest(f.hookURL("/hook?code=shh"))
	dest["properties"].(map[string]any)["deliveryAttributeMappings"] = []any{
		map[string]any{"name": "X-Order", "type": "Dynamic", "properties": map[string]any{"sourceField": "data.n"}},
		map[string]any{"name": "X-Secret", "type": "Static", "properties": map[string]any{"value": "pw", "isSecret": true}},
	}
	id := f.id + "/topics/orders/eventSubscriptions/hook"
	mustPut(t, f.srv, id, map[string]any{"properties": map[string]any{"deliveryConfiguration": map[string]any{"deliveryMode": "Push",
		"push": map[string]any{"maxDeliveryCount": 2, "destination": dest, "deadLetterDestinationWithResourceIdentity": f.dlConfig()}}}})
	_, got := do(t, f.srv, "GET", id, nil)
	if raw := string(mustJSON(got)); strings.Contains(raw, "shh") || strings.Contains(raw, `"pw"`) {
		t.Errorf("a read shows a secret: %s", raw)
	}
	if _, full := do(t, f.srv, "POST", id+"/getFullUrl", nil); !strings.HasSuffix(str(full["endpointUrl"]), "code=shh") {
		t.Errorf("getFullUrl %v", full)
	}
	if _, attrs := do(t, f.srv, "POST", id+"/getDeliveryAttributes", nil); !strings.Contains(string(mustJSON(attrs)), `"pw"`) {
		t.Errorf("getDeliveryAttributes %v", attrs)
	}
	f.publish(t, "a")
	az.sweepEventGrid(time.Now())
	if len(bodies) != 1 || !strings.Contains(bodies[0], `"id":"a"`) || headers.Get("X-Order") != "1" || headers.Get("X-Secret") != "pw" ||
		headers.Get("aeg-subscription-name") != "HOOK" || headers.Get("aeg-delivery-count") != "0" {
		t.Fatalf("delivered %v with %v", bodies, headers)
	}
	// 503 is tried again at once, then given up at the count of two.
	status = 503
	f.publish(t, "b")
	az.sweepEventGrid(time.Now())
	az.sweepEventGrid(time.Now())
	// 404 is not tried again.
	status = 404
	f.publish(t, "c")
	az.sweepEventGrid(time.Now())
	if len(bodies) != 4 {
		t.Errorf("%d attempts, want 1 + 2 + 1", len(bodies))
	}
	reasons := map[string]string{}
	for _, b := range az.storage.Store().Account("stevents").Container("dead").Blobs("") {
		var ev map[string]any
		_ = json.Unmarshal(b.Content, &ev)
		reasons[str(ev["id"])] = str(ev["deadletterProperties"].(map[string]any)["deadletterreason"])
		if c := ev["customDeliveryProperties"].(map[string]any); str(c["x-order"]) != "1" || len(c) != 1 {
			t.Errorf("custom properties %v", c)
		}
	}
	if !strings.Contains(reasons["b"], "attempts") || !strings.Contains(reasons["c"], "client error") || len(reasons) != 2 {
		t.Errorf("dead letters %v", reasons)
	}
}

func TestABasicSubscriptionForwardsToANamespaceTopic(t *testing.T) {
	f := newNamespaceFixture(t)
	f.queueSub(t, "sub1", map[string]any{}, nil)
	dest := map[string]any{"endpointType": "NamespaceTopic", "properties": map[string]any{"resourceId": f.id + "/topics/orders"}}
	if code, out := do(t, f.srv, "PUT", f.scoped("grid"), map[string]any{"properties": map[string]any{"destination": dest}}); code != 400 || !strings.Contains(message(out), "CloudEvents") {
		t.Errorf("in EventGridSchema: %d %v", code, out)
	}
	f.subscribe(t, f.scoped("fwd"), map[string]any{"destination": dest, "eventDeliverySchema": "CloudEventSchemaV1_0"})
	f.setSecret(t, "db", `{"value":"x"}`)
	testServers[f.srv].sweepEventGrid(time.Now())
	got := f.pull(t, "sub1", "maxWaitTime=10")
	if len(got) != 1 || str(got[0].event["type"]) != "Microsoft.KeyVault.SecretNewVersionCreated" || str(got[0].event["subject"]) != "db" {
		t.Errorf("forwarded %+v", got)
	}
}

func TestDeliveryWithAnIdentityIsDecidedByItsRoles(t *testing.T) {
	srv, _ := newTestServerWith(t, func(c *Config) { c.EnforceIAM = true })
	f := newEventGridFixtureOn(t, srv)
	az := testServers[srv]
	id, _, _ := f.putTopic(t, "orders", nil)
	wrapped := map[string]any{"deliveryWithResourceIdentity": map[string]any{
		"identity": map[string]any{"type": "SystemAssigned"}, "destination": queueDest(f.acct, "kv")}}
	if code, out := do(t, srv, "PUT", id+"/eventSubscriptions/s", map[string]any{"properties": wrapped}); code != 400 || !strings.Contains(message(out), "identity") {
		t.Errorf("a topic with no identity: %d %v", code, out)
	}
	mustPut(t, srv, id, map[string]any{"location": "eastus", "identity": map[string]any{"type": "SystemAssigned"}, "properties": map[string]any{}})
	mustPut(t, srv, id+"/eventSubscriptions/s", map[string]any{"properties": wrapped})
	_, topic := do(t, srv, "GET", id, nil)
	principal := str(topic["identity"].(map[string]any)["principalId"])
	ep := str(topic["properties"].(map[string]any)["endpoint"])
	_, keys := do(t, srv, "POST", id+"/listKeys", nil)
	key := str(keys["key1"])
	send := func() int {
		if code, b := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-key": key}); code != 200 {
			t.Fatalf("publish %d %s", code, b)
		}
		return len(f.messages(t, "kv"))
	}
	if n := send(); n != 0 {
		t.Errorf("%d delivered by an identity with no role", n)
	}
	if n := az.egRetry.len(); n != 0 {
		t.Errorf("a forbidden delivery was kept for retry (%d)", n)
	}
	assign(t, srv, f.acct, "c6a89b2d-59bc-44d0-9896-0f6e12d7b80a", principal)
	if n := send(); n != 1 {
		t.Errorf("%d delivered once the role was there", n)
	}
}

// Until 2026-12-23 only the scoped and the system-topic subscriptions had
// their URL taken out: under a topic it stayed in the body, readable, and the
// delivery went to "".
func TestAWebhookUnderATopicKeepsItsURLSecretAndIsDelivered(t *testing.T) {
	f := newEventGridFixture(t)
	az := testServers[f.srv]
	var hit string
	az.egLocal = func(r *http.Request) localReply {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		if r.Header.Get("aeg-event-type") == "SubscriptionValidation" {
			return echoValidation(200)(r, body)
		}
		hit = r.URL.String()
		return localReply{status: 200}
	}
	id, ep, key := f.putTopic(t, "orders", nil)
	sub := id + "/eventSubscriptions/hook"
	f.subscribe(t, sub, map[string]any{"destination": webhookDest(f.hookURL("/h?code=shh"))})
	if _, got := do(t, f.srv, "GET", sub, nil); strings.Contains(string(mustJSON(got)), "shh") {
		t.Errorf("a read shows the URL's secret: %v", got)
	}
	f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-key": key})
	az.sweepEventGrid(time.Now())
	if hit != "/h?code=shh" {
		t.Errorf("delivered to %q", hit)
	}
}

func TestDeliveryHeadersAreChecked(t *testing.T) {
	f := newEventGridFixture(t)
	id, _, _ := f.putTopic(t, "orders", nil)
	many := []any{}
	for i := 0; i < 11; i++ {
		many = append(many, map[string]any{"name": "h" + itoaInt(i), "type": "Static", "properties": map[string]any{"value": "v"}})
	}
	for want, list := range map[string][]any{
		"at most 10":  many,
		"reserved":    {map[string]any{"name": "aeg-x", "type": "Static", "properties": map[string]any{"value": "v"}}},
		"sourceField": {map[string]any{"name": "x", "type": "Dynamic", "properties": map[string]any{}}},
		"4096":        {map[string]any{"name": "x", "type": "Static", "properties": map[string]any{"value": strings.Repeat("v", 4097)}}},
		"header":      {map[string]any{"name": "x", "type": "Static", "properties": map[string]any{"value": "a\r\nb: c"}}},
	} {
		dest := webhookDest(f.hookURL("/h"))
		dest["properties"].(map[string]any)["deliveryAttributeMappings"] = list
		if code, out := do(t, f.srv, "PUT", id+"/eventSubscriptions/s", map[string]any{"properties": map[string]any{"destination": dest}}); code != 400 || !strings.Contains(message(out), want) {
			t.Errorf("%s: %d %s", want, code, message(out))
		}
	}
}

func TestInboundRulesDecideWhoReachesEventGrid(t *testing.T) {
	f := newNamespaceFixture(t)
	f.queueSub(t, "sub1", map[string]any{}, nil)
	set := func(props map[string]any) int {
		mustPut(t, f.srv, f.id, map[string]any{"location": "eastus", "properties": props})
		code, _ := f.call(t, "/topics/orders:publish", cloudEvent("a"), nil)
		return code
	}
	rule := func(m string) map[string]any {
		return map[string]any{"inboundIpRules": []any{map[string]any{"ipMask": m, "action": "Allow"}}}
	}
	if a, b, c := set(rule("10.0.0.0/8")), set(rule("127.0.0.0/8")), set(map[string]any{"publicNetworkAccess": "Disabled"}); a != 403 || b != 200 || c != 403 {
		t.Errorf("another network %d, this one %d, disabled %d", a, b, c)
	}
	id, ep, key := f.putTopic(t, "basic", map[string]any{"publicNetworkAccess": "Disabled"})
	if code, _ := f.publishTo(t, ep, oneGridEvent, map[string]string{"aeg-sas-key": key}); code != 403 {
		t.Errorf("a topic with public access off: %d", code)
	}
	if code, out := do(t, f.srv, "PUT", id, map[string]any{"location": "eastus", "properties": rule("nonsense")}); code != 400 {
		t.Errorf("a rule that is no address: %d %v", code, out)
	}
}

func TestAQueueSurvivesARestartAndGoesWithItsSubscription(t *testing.T) {
	dir := t.TempDir()
	q := newEgQueues(dir)
	r := egQueueRules{lock: time.Minute, maxCount: 10, ttl: time.Hour}
	now := time.Now()
	q.add("/sub/A", []egPublished{{json.RawMessage(cloudEvent("a")), "t"}, {json.RawMessage(cloudEvent("b")), "t"}}, now)
	got, _ := q.receive("/sub/A", r, 1, now)
	q = newEgQueues(dir)
	more, _ := q.receive("/sub/a", r, 10, now)
	if len(more) != 1 || !strings.Contains(string(more[0].Event), `"b"`) {
		t.Fatalf("after a restart the lock was not kept: %+v", more)
	}
	if ok, _, _ := q.settle("/sub/a", r, "acknowledge", []string{got[0].Token}, 0, now); len(ok) != 1 {
		t.Error("the token from before the restart was refused")
	}
	q.remove("/sub/A")
	if q = newEgQueues(dir); q.count("/sub/A") != 0 {
		t.Error("a removed queue came back")
	}

	f := newNamespaceFixture(t)
	sub := f.queueSub(t, "sub1", map[string]any{}, nil)
	f.publish(t, "a")
	do(t, f.srv, "DELETE", f.id, nil)
	if n := testServers[f.srv].egQueues.count(sub); n != 0 {
		t.Errorf("the namespace is gone and its queue holds %d", n)
	}
}

func TestISODurations(t *testing.T) {
	for in, want := range map[string]time.Duration{"PT1M": time.Minute, "P1D": 24 * time.Hour, "P1DT0H0M0S": 24 * time.Hour,
		"P0DT23H12M": 23*time.Hour + 12*time.Minute, "PT90S": 90 * time.Second, "P1W": 7 * 24 * time.Hour} {
		if got, err := parseISODuration(in); err != nil || got != want {
			t.Errorf("%s = %s %v", in, got, err)
		}
	}
	for _, in := range []string{"", "P", "PT", "1D", "P1M", "P1Y", "PT1X", "P99999999999999999999D"} {
		if d, err := parseISODuration(in); err == nil {
			t.Errorf("%q read as %s", in, d)
		}
	}
}
