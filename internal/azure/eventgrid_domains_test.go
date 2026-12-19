package azure

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// putDomain creates an Event Grid domain and answers its id, endpoint and
// key1.
func (f *egFixture) putDomain(t *testing.T, name string, props map[string]any) (id, endpoint, key string) {
	t.Helper()
	id = f.rg + "/providers/Microsoft.EventGrid/domains/" + name
	if props == nil {
		props = map[string]any{}
	}
	if code, b := do(t, f.srv, "PUT", id, map[string]any{"location": "eastus", "properties": props}); code != 201 {
		t.Fatalf("PUT domain = %d: %v", code, b)
	}
	_, b := do(t, f.srv, "GET", id, nil)
	endpoint = str(b["properties"].(map[string]any)["endpoint"])
	_, keys := do(t, f.srv, "POST", id+"/listKeys", nil)
	return id, endpoint, str(keys["key1"])
}

func domainEvent(topic, id string) string {
	t := ""
	if topic != "" {
		t = `"topic":"` + topic + `",`
	}
	return `{` + t + `"id":"` + id + `","eventType":"maintenanceRequested","subject":"myapp/vehicles/diggers",` +
		`"eventTime":"2018-10-30T21:03:07+00:00","data":{"make":"Contoso"},"dataVersion":"1.0"}`
}

func egBearer(claims map[string]any) map[string]string {
	if _, ok := claims["aud"]; !ok {
		claims["aud"] = "https://eventgrid.azure.net"
	}
	return map[string]string{"Authorization": "Bearer " + fakeJWT(claims)}
}

func TestADomainHasAnEndpointAndKeys(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putDomain(t, "Dom1", nil)
	u, _ := url.Parse(f.srv.URL)
	if want := "https://dom1.eastus-1.eventgrid.nimbus.localhost:" + u.Port() + "/api/events"; ep != want {
		t.Errorf("endpoint %s, want %s", ep, want)
	}
	if key == "" {
		t.Fatal("listKeys answered no key1")
	}
	_, keys := do(t, f.srv, "POST", id+"/regenerateKey", map[string]any{"keyName": "key1"})
	if str(keys["key1"]) == "" || str(keys["key1"]) == key {
		t.Errorf("regenerateKey answered key1 %q after %q", keys["key1"], key)
	}
}

// Microsoft's own two-event example: each event reaches its domain topic's
// subscriptions on both paths, and a domain-scope subscription on either
// path hears both.
func TestADomainEventReachesItsTopicAndTheDomainScope(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putDomain(t, "dom", nil)
	for _, tp := range []string{"foo", "bar"} {
		if code, b := do(t, f.srv, "PUT", id+"/topics/"+tp, nil); code != 201 {
			t.Fatalf("domain topic %s = %d %v", tp, code, b)
		}
	}
	f.subscribe(t, id+"/topics/foo/providers/Microsoft.EventGrid/eventSubscriptions/a", map[string]any{"destination": queueDest(f.acct, "kv")})
	f.subscribe(t, id+"/topics/foo/eventSubscriptions/b", map[string]any{"destination": queueDest(f.acct, "kv")})
	f.subscribe(t, id+"/providers/Microsoft.EventGrid/eventSubscriptions/c", map[string]any{"destination": queueDest(f.acct, "kv2")})
	f.subscribe(t, id+"/eventSubscriptions/d", map[string]any{"destination": queueDest(f.acct, "kv2")})
	body := "[" + domainEvent("foo", "1111") + "," + domainEvent("bar", "2222") + "]"
	if code, b := f.publishTo(t, ep+"?api-version=2018-01-01", body, map[string]string{"aeg-sas-key": key}); code != 200 {
		t.Fatalf("publish = %d %s", code, b)
	}
	foo := f.messages(t, "kv")
	if len(foo) != 2 {
		t.Fatalf("foo's two subscriptions got %d events, want 2", len(foo))
	}
	for _, e := range foo {
		if str(e["id"]) != "1111" || str(e["topic"]) != id+"/topics/foo" {
			t.Errorf("foo's subscription got %v", e)
		}
	}
	if n := len(f.messages(t, "kv2")); n != 4 {
		t.Errorf("the domain-scope subscriptions got %d events, want 4 (two events, two subscriptions)", n)
	}
}

func TestADomainEventMustNameItsTopic(t *testing.T) {
	f := newEventGridFixture(t)
	_, ep, key := f.putDomain(t, "dom", nil)
	for name, ev := range map[string]string{
		"no topic":     domainEvent("", "1"),
		"a path":       domainEvent("a/b", "1"),
		"an empty one": strings.Replace(domainEvent("x", "1"), `"topic":"x"`, `"topic":""`, 1),
	} {
		if code, b := f.publishTo(t, ep, "["+ev+"]", map[string]string{"aeg-sas-key": key}); code != 400 || !strings.Contains(b, "topic") {
			t.Errorf("%s = %d %s", name, code, b)
		}
	}
}

func TestAnUnknownDomainTopicReachesOnlyTheDomainScope(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putDomain(t, "dom", nil)
	f.subscribe(t, id+"/topics/foo/eventSubscriptions/a", map[string]any{"destination": queueDest(f.acct, "kv")})
	f.subscribe(t, id+"/eventSubscriptions/d", map[string]any{"destination": queueDest(f.acct, "kv2")})
	if code, b := f.publishTo(t, ep, "["+domainEvent("ghost", "1")+"]", map[string]string{"aeg-sas-key": key}); code != 200 {
		t.Fatalf("publish = %d %s", code, b)
	}
	if n := len(f.messages(t, "kv")); n != 0 {
		t.Errorf("foo's subscription heard an event for ghost: %d", n)
	}
	got := f.messages(t, "kv2")
	if len(got) != 1 || str(got[0]["topic"]) != id+"/topics/ghost" {
		t.Errorf("the domain scope got %v", got)
	}
	if code, _ := do(t, f.srv, "GET", id+"/topics/ghost", nil); code != 404 {
		t.Errorf("publishing to ghost created it: GET = %d", code)
	}
}

func TestACloudEventNamesItsDomainTopicInSource(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putDomain(t, "dom", map[string]any{"inputSchema": "CloudEventSchemaV1_0"})
	f.subscribe(t, id+"/topics/foo/eventSubscriptions/a", map[string]any{"destination": queueDest(f.acct, "kv")})
	ev := `[{"source":"foo","id":"1111","type":"t","specversion":"1.0","data":{}},{"source":"bar","id":"2222","type":"t","specversion":"1.0","data":{}}]`
	if code, b := f.publishTo(t, ep, ev, map[string]string{"aeg-sas-key": key, "Content-Type": "application/cloudevents-batch+json"}); code != 200 {
		t.Fatalf("publish = %d %s", code, b)
	}
	got := f.messages(t, "kv")
	if len(got) != 1 || str(got[0]["id"]) != "1111" || str(got[0]["source"]) != "foo" {
		t.Errorf("foo's subscription got %v", got)
	}
}

// Microsoft: a domain topic is auto-managed -- the first subscription
// creates it and deleting the last removes it, on both paths.
func TestASubscriptionCreatesItsDomainTopicAndTheLastRemovesIt(t *testing.T) {
	f := newEventGridFixture(t)
	id, _, _ := f.putDomain(t, "dom", nil)
	tp := id + "/topics/auto"
	scoped := tp + "/providers/Microsoft.EventGrid/eventSubscriptions/a"
	f.subscribe(t, scoped, map[string]any{"destination": queueDest(f.acct, "kv")})
	if code, _ := do(t, f.srv, "GET", tp, nil); code != 200 {
		t.Fatalf("the first subscription did not create the domain topic: GET = %d", code)
	}
	child := id + "/topics/auto2/eventSubscriptions/b"
	f.subscribe(t, child, map[string]any{"destination": queueDest(f.acct, "kv")})
	f.subscribe(t, tp+"/eventSubscriptions/c", map[string]any{"destination": queueDest(f.acct, "kv")})
	if code, _ := do(t, f.srv, "GET", id+"/topics/auto2", nil); code != 200 {
		t.Fatalf("a child subscription did not create its domain topic: GET = %d", code)
	}
	do(t, f.srv, "DELETE", scoped, nil)
	if code, _ := do(t, f.srv, "GET", tp, nil); code != 200 {
		t.Errorf("the domain topic went while it still had a subscription: GET = %d", code)
	}
	do(t, f.srv, "DELETE", tp+"/eventSubscriptions/c", nil)
	if code, _ := do(t, f.srv, "GET", tp, nil); code != 404 {
		t.Errorf("the last subscription's delete left the domain topic: GET = %d", code)
	}
	do(t, f.srv, "DELETE", child, nil)
	if code, _ := do(t, f.srv, "GET", id+"/topics/auto2", nil); code != 404 {
		t.Errorf("the last child subscription's delete left its domain topic: GET = %d", code)
	}
}

func TestWithTheFlagsOffADomainTopicIsNotManaged(t *testing.T) {
	f := newEventGridFixture(t)
	id, _, _ := f.putDomain(t, "dom", map[string]any{
		"autoCreateTopicWithFirstSubscription": false, "autoDeleteTopicWithLastSubscription": false})
	for _, path := range []string{
		id + "/topics/none/providers/Microsoft.EventGrid/eventSubscriptions/a",
		id + "/topics/none/eventSubscriptions/b",
	} {
		code, b := do(t, f.srv, "PUT", path, map[string]any{"properties": map[string]any{"destination": queueDest(f.acct, "kv")}})
		if code != 404 || errorCode(b) != "ParentResourceNotFound" {
			t.Errorf("%s = %d %v", path, code, b)
		}
	}
	do(t, f.srv, "PUT", id+"/topics/kept", nil)
	sub := id + "/topics/kept/eventSubscriptions/a"
	f.subscribe(t, sub, map[string]any{"destination": queueDest(f.acct, "kv")})
	do(t, f.srv, "DELETE", sub, nil)
	if code, _ := do(t, f.srv, "GET", id+"/topics/kept", nil); code != 200 {
		t.Errorf("autoDelete off and the domain topic went with its last subscription: GET = %d", code)
	}
}

func TestADomainTakesASASTokenAndHonoursDisableLocalAuth(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, key := f.putDomain(t, "dom", nil)
	f.subscribe(t, id+"/eventSubscriptions/d", map[string]any{"destination": queueDest(f.acct, "kv2")})
	tok := topicSAS(ep, time.Now().Add(time.Hour).UTC().Format(time.RFC3339), key)
	if code, b := f.publishTo(t, ep, "["+domainEvent("foo", "1")+"]", map[string]string{"aeg-sas-token": tok}); code != 200 {
		t.Errorf("SAS = %d %s", code, b)
	}
	if code, _ := f.publishTo(t, ep, "["+domainEvent("foo", "1")+"]", map[string]string{"aeg-sas-key": "bm9wZQ=="}); code != 401 {
		t.Errorf("wrong key = %d", code)
	}
	_, ep2, key2 := f.putDomain(t, "locked", map[string]any{"disableLocalAuth": true})
	if code, _ := f.publishTo(t, ep2, "["+domainEvent("foo", "1")+"]", map[string]string{"aeg-sas-key": key2}); code != 401 {
		t.Errorf("a key on a disableLocalAuth domain = %d, want 401", code)
	}
	if code, b := f.publishTo(t, ep2, "["+domainEvent("foo", "1")+"]", egBearer(map[string]any{"oid": appPrincipal})); code != 200 {
		t.Errorf("a token on a disableLocalAuth domain = %d %s", code, b)
	}
}

// Entra publishing, enforcement off: a valid token for Event Grid is
// enough; a token for something else, an expired one, or one that will not
// read is a 401.
func TestATopicTakesAnEntraToken(t *testing.T) {
	f := newEventGridFixture(t)
	id, ep, _ := f.putTopic(t, "orders", map[string]any{"disableLocalAuth": true})
	f.subscribe(t, id+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, "kv")})
	if code, b := f.publishTo(t, ep, oneGridEvent, egBearer(map[string]any{"oid": appPrincipal})); code != 200 {
		t.Fatalf("token = %d %s", code, b)
	}
	if n := len(f.messages(t, "kv")); n != 1 {
		t.Errorf("the subscription got %d events", n)
	}
	for name, h := range map[string]map[string]string{
		"ARM's audience": egBearer(map[string]any{"oid": appPrincipal, "aud": "https://management.core.windows.net/"}),
		"expired":        egBearer(map[string]any{"oid": appPrincipal, "exp": time.Now().Add(-time.Hour).Unix()}),
		"not a token":    {"Authorization": "Bearer x"},
		"no audience":    {"Authorization": "Bearer " + fakeJWT(map[string]any{"oid": appPrincipal})},
	} {
		code, b := f.publishTo(t, ep, oneGridEvent, h)
		if code != 401 {
			t.Errorf("%s = %d %s", name, code, b)
		}
		if name == "ARM's audience" && !strings.Contains(b, "management.core.windows.net") {
			t.Errorf("the audience refusal does not name the audience: %s", b)
		}
	}
	// The trailing-slash spelling is the same audience.
	if code, b := f.publishTo(t, ep, oneGridEvent, egBearer(map[string]any{"oid": appPrincipal, "aud": "https://eventgrid.azure.net/"})); code != 200 {
		t.Errorf("trailing slash = %d %s", code, b)
	}
}

const roleEventGridDataSender = "d5a91429-5739-47e2-a06b-3470a27159e7"

// With --enforce-iam the token's principal must hold
// Microsoft.EventGrid/events/send/action at the topic or domain: on the
// DATA axis, so Contributor's Actions "*" does not carry it.
func TestEntraPublishingNeedsEventGridDataSender(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	f := newEventGridFixtureOn(t, srv)
	tid, tep, _ := f.putTopic(t, "orders", nil)
	did, dep, _ := f.putDomain(t, "dom", nil)
	f.subscribe(t, tid+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, "kv")})
	const who = "22222222-2222-2222-2222-222222222222"
	tok := egBearer(map[string]any{"oid": who})
	assign(t, srv, f.rg, roleContrib, who)
	for _, ep := range []string{tep, dep} {
		code, b := f.publishTo(t, ep, "["+domainEvent("foo", "1")+"]", tok)
		if ep == tep {
			code, b = f.publishTo(t, ep, oneGridEvent, tok)
		}
		if code != 403 || !strings.Contains(b, "Microsoft.EventGrid/events/send/action") {
			t.Errorf("a Contributor publishing to %s = %d %s", ep, code, b)
		}
	}
	assign(t, srv, tid, roleEventGridDataSender, who)
	if code, b := f.publishTo(t, tep, oneGridEvent, tok); code != 200 {
		t.Errorf("Data Sender at the topic = %d %s", code, b)
	}
	if code, _ := f.publishTo(t, dep, "["+domainEvent("foo", "1")+"]", tok); code != 403 {
		t.Errorf("Data Sender at one topic reached the domain: %d", code)
	}
	assign(t, srv, did, roleEventGridDataSender, who)
	if code, b := f.publishTo(t, dep, "["+domainEvent("foo", "1")+"]", tok); code != 200 {
		t.Errorf("Data Sender at the domain = %d %s", code, b)
	}
	// Keys still work under enforcement: they name no principal.
	_, _, key := f.putTopic(t, "orders", nil)
	if code, _ := f.publishTo(t, tep, oneGridEvent, map[string]string{"aeg-sas-key": key}); code != 200 {
		t.Errorf("a key under --enforce-iam = %d", code)
	}
}

// The generated client accepts ONE status for each of these PUTs, create
// and update alike (azure-mgmt-eventgrid inside az 2.90.0): 201 for topics,
// domains, domain topics and partner namespaces, and 200 or 202 for a
// partner registration's create.
func TestEventGridWritesAnswerWhatTheirClientAccepts(t *testing.T) {
	f := newEventGridFixture(t)
	eg := f.rg + "/providers/Microsoft.EventGrid/"
	for _, c := range []struct {
		path       string
		body       map[string]any
		first, sec int
	}{
		{eg + "topics/t", map[string]any{"location": "eastus"}, 201, 201},
		{eg + "domains/d", map[string]any{"location": "eastus"}, 201, 201},
		{eg + "domains/d/topics/x", nil, 201, 201},
		{eg + "partnerNamespaces/p", map[string]any{"location": "eastus"}, 201, 201},
		{eg + "partnerRegistrations/r", map[string]any{"location": "global"}, 200, 200},
	} {
		for i, want := range []int{c.first, c.sec} {
			if code, b := do(t, f.srv, "PUT", c.path, c.body); code != want {
				t.Errorf("PUT %d of %s = %d, want %d: %v", i+1, c.path, code, want, b)
			}
		}
	}
}

func TestASystemTopicCannotBeOverADomain(t *testing.T) {
	f := newEventGridFixture(t)
	id, _, _ := f.putDomain(t, "dom", nil)
	st := f.rg + "/providers/Microsoft.EventGrid/systemTopics/st"
	do(t, f.srv, "PUT", st, map[string]any{"location": "eastus", "properties": map[string]any{
		"source": id, "topicType": "Microsoft.EventGrid.Domains"}})
	code, _ := do(t, f.srv, "PUT", st+"/eventSubscriptions/s", map[string]any{"properties": map[string]any{"destination": queueDest(f.acct, "kv")}})
	if code != 400 {
		t.Errorf("a subscription under a system topic over a domain = %d, want 400", code)
	}
}

// A JSON null body is no body: it panicked the PUT handler before.
func TestANullBodyIsNoBody(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := sub + "/resourceGroups/rg-null"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	var none map[string]any
	if code, b := do(t, srv, "PUT", rg+"/providers/Microsoft.EventGrid/domains/d", map[string]any{"location": "eastus"}); code != 201 {
		t.Fatalf("domain = %d %v", code, b)
	}
	if code, b := do(t, srv, "PUT", rg+"/providers/Microsoft.EventGrid/domains/d/topics/x", none); code != 201 {
		t.Errorf("a null body = %d %v", code, b)
	}
}
