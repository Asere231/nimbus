package azure

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
)

// EVENT GRID DESTINATIONS beyond a storage queue -- a webhook on a Nimbus
// hostname and an Azure Function -- and the retries and dead-lettering
// every destination shares. Sources: delivery-and-retry.md,
// manage-event-delivery.md, end-point-validation-*-schema.md and
// handler-functions.md, all read 2026-12-18.

// fakeLocal stands in for the HTTPS endpoints Nimbus serves, so a test can
// say what a webhook or a Functions host answers. Every call is recorded.
type fakeLocal struct {
	mu     sync.Mutex
	calls  []*http.Request
	bodies []string
	answer func(r *http.Request, body string) localReply
}

func (f *fakeLocal) serve(r *http.Request) localReply {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, r)
	f.bodies = append(f.bodies, string(raw))
	answer := f.answer
	f.mu.Unlock()
	return answer(r, string(raw))
}

func (f *fakeLocal) posts(path string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for i, r := range f.calls {
		if r.Method == http.MethodPost && r.URL.Path == path {
			out = append(out, f.bodies[i])
		}
	}
	return out
}

// echoValidation answers the EventGridSchema handshake correctly and every
// other request with ok.
func echoValidation(ok int) func(r *http.Request, body string) localReply {
	return func(r *http.Request, body string) localReply {
		if r.Header.Get("aeg-event-type") == "SubscriptionValidation" {
			var evs []map[string]any
			_ = json.Unmarshal([]byte(body), &evs)
			code := str(evs[0]["data"].(map[string]any)["validationCode"])
			return localReply{status: 200, body: []byte(`{"validationResponse":"` + code + `"}`)}
		}
		return localReply{status: ok}
	}
}

func (f *egFixture) hookURL(path string) string {
	return "https://hook.azurewebsites." + f.az.functionsSuffix() + path
}

func webhookDest(url string) map[string]any {
	return map[string]any{"endpointType": "WebHook", "properties": map[string]any{"endpointUrl": url}}
}

func deadLetterTo(acct, container string) map[string]any {
	return map[string]any{"endpointType": "StorageBlob",
		"properties": map[string]any{"resourceId": acct, "blobContainerName": container}}
}

func (f *egFixture) deadLetters(t *testing.T, container string) map[string][]map[string]any {
	t.Helper()
	c := f.az.storage.Store().Account("stevents").Container(container)
	if c == nil {
		t.Fatalf("container %s is gone", container)
	}
	out := map[string][]map[string]any{}
	for _, b := range c.Blobs("") {
		var evs []map[string]any
		if err := json.Unmarshal(b.Content, &evs); err != nil {
			t.Fatalf("dead-letter blob %s is not a JSON array: %v", b.Name, err)
		}
		out[b.Name] = evs
	}
	return out
}

// --- retry schedule ---------------------------------------------------------

func TestRetriesFollowMicrosoftsSchedule(t *testing.T) {
	want := []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute,
		10 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour,
		12 * time.Hour, 12 * time.Hour, 12 * time.Hour}
	for i, w := range want {
		if got := (egSubscription{}).retryDelay(i + 1); got != w {
			t.Errorf("after attempt %d: wait %v, want %v", i+1, got, w)
		}
	}
}

func TestAMissingQueueIsRetriedAndThenDelivered(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("late"), map[string]any{"destination": queueDest(f.acct, "late")})
	start := time.Now()
	f.setSecret(t, "db", `{"value":"x"}`)
	if n := f.az.egRetry.len(); n != 1 {
		t.Fatalf("%d held for retry, want 1", n)
	}
	do(t, f.srv, "PUT", f.acct+"/queueServices/default/queues/late", map[string]any{"properties": map[string]any{}})
	// Not yet due: the first retry is ten seconds after the first attempt.
	f.az.sweepEventGrid(start.Add(5 * time.Second))
	if got := f.messages(t, "late"); len(got) != 0 {
		t.Fatalf("delivered before the retry was due: %d", len(got))
	}
	f.az.sweepEventGrid(start.Add(11 * time.Second))
	got := f.messages(t, "late")
	if len(got) != 1 || str(got[0]["eventType"]) != "Microsoft.KeyVault.SecretNewVersionCreated" {
		t.Fatalf("after the retry: %v", got)
	}
	if n := f.az.egRetry.len(); n != 0 {
		t.Errorf("%d still held after delivery", n)
	}
}

func TestMaxDeliveryAttemptsDeadLetters(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "dl")
	f.subscribe(t, f.scoped("My-Sub"), map[string]any{"destination": queueDest(f.acct, "absent"),
		"retryPolicy":           map[string]any{"maxDeliveryAttempts": 2, "eventTimeToLiveInMinutes": 1440},
		"deadLetterDestination": deadLetterTo(f.acct, "dl")})
	start := time.Now()
	f.setSecret(t, "db", `{"value":"x"}`)
	if got := f.deadLetters(t, "dl"); len(got) != 0 {
		t.Fatalf("dead-lettered after one of two attempts: %v", got)
	}
	f.az.sweepEventGrid(start.Add(11 * time.Second))
	got := f.deadLetters(t, "dl")
	if len(got) != 1 {
		t.Fatalf("dead-letter blobs: %v", got)
	}
	for name, evs := range got {
		// {SUBSCRIPTION NAME UPPER-CASED}/{yyyy}/{M}/{d}/{H}/{guid}.json,
		// not zero-padded (manage-event-delivery.md).
		parts := strings.Split(name, "/")
		now := time.Now().UTC()
		if len(parts) != 6 || parts[0] != "MY-SUB" || !strings.HasSuffix(parts[5], ".json") ||
			parts[1] != itoaInt(now.Year()) || parts[2] != itoaInt(int(now.Month())) {
			t.Errorf("blob name %q", name)
		}
		if len(evs) != 1 {
			t.Fatalf("events in the blob: %d", len(evs))
		}
		e := evs[0]
		if str(e["eventType"]) != "Microsoft.KeyVault.SecretNewVersionCreated" ||
			str(e["deadLetterReason"]) != "MaxDeliveryAttemptsExceeded" ||
			e["deliveryAttempts"] != float64(2) || str(e["lastDeliveryOutcome"]) != "NotFound" ||
			str(e["publishTime"]) == "" || str(e["lastDeliveryAttemptTime"]) == "" {
			t.Errorf("dead-letter event %v", e)
		}
	}
	if n := f.az.egRetry.len(); n != 0 {
		t.Errorf("%d still held after dead-lettering", n)
	}
}

func itoaInt(n int) string { return strconv.Itoa(n) }

// "The time-to-live expiration is checked only at the next scheduled
// delivery attempt."
func TestTimeToLiveIsCheckedAtTheNextAttempt(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "dl")
	f.subscribe(t, f.scoped("ttl"), map[string]any{"destination": queueDest(f.acct, "absent"),
		"retryPolicy":           map[string]any{"maxDeliveryAttempts": 30, "eventTimeToLiveInMinutes": 1},
		"deadLetterDestination": deadLetterTo(f.acct, "dl")})
	start := time.Now()
	f.setSecret(t, "db", `{"value":"x"}`)
	f.az.sweepEventGrid(start.Add(11 * time.Second)) // attempt 2, inside the minute
	if got := f.deadLetters(t, "dl"); len(got) != 0 {
		t.Fatalf("dead-lettered inside the TTL: %v", got)
	}
	f.az.sweepEventGrid(start.Add(2 * time.Minute)) // attempt 3 is due, past the TTL
	got := f.deadLetters(t, "dl")
	if len(got) != 1 {
		t.Fatalf("dead-letter blobs: %v", got)
	}
	for _, evs := range got {
		if str(evs[0]["deadLetterReason"]) != "TimeToLiveExceeded" || evs[0]["deliveryAttempts"] != float64(2) {
			t.Errorf("dead-letter event %v", evs[0])
		}
	}
}

// The CloudEvents dead-letter fields are lower-case, as Microsoft's example
// shows them.
func TestACloudEventDeadLettersInLowerCase(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "dl")
	f.subscribe(t, f.scoped("ce"), map[string]any{"destination": queueDest(f.acct, "absent"),
		"eventDeliverySchema":   "CloudEventSchemaV1_0",
		"retryPolicy":           map[string]any{"maxDeliveryAttempts": 1, "eventTimeToLiveInMinutes": 1440},
		"deadLetterDestination": deadLetterTo(f.acct, "dl")})
	f.setSecret(t, "db", `{"value":"x"}`)
	got := f.deadLetters(t, "dl")
	if len(got) != 1 {
		t.Fatalf("dead-letter blobs: %v", got)
	}
	for _, evs := range got {
		e := evs[0]
		if str(e["type"]) != "Microsoft.KeyVault.SecretNewVersionCreated" || str(e["deadletterreason"]) != "MaxDeliveryAttemptsExceeded" ||
			e["deliveryattempts"] != float64(1) || str(e["lastdeliveryoutcome"]) != "NotFound" || e["deadLetterReason"] != nil {
			t.Errorf("dead-letter event %v", e)
		}
	}
}

// With no dead-letter destination, an event that runs out of attempts is
// dropped -- "Event Grid drops events" -- and the feed says so.
func TestWithNoDeadLetterTheEventIsDroppedAndSaysSo(t *testing.T) {
	srv, _, bus := newTestServerWithBus(t)
	f := &egFixture{srv: srv, az: serverOf(t, srv), rg: sub + "/resourceGroups/rg-eg"}
	do(t, srv, "PUT", f.rg, map[string]any{"location": "eastus"})
	f.acct = f.rg + "/providers/Microsoft.Storage/storageAccounts/stevents"
	do(t, srv, "PUT", f.acct, map[string]any{"location": "eastus", "kind": "StorageV2",
		"sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{}})
	f.vault = f.rg + "/providers/Microsoft.KeyVault/vaults/kv-events"
	_, body := do(t, srv, "PUT", f.vault, map[string]any{"location": "eastus", "properties": map[string]any{}})
	f.vaultURI = str(body["properties"].(map[string]any)["vaultUri"])
	f.subscribe(t, f.scoped("once"), map[string]any{"destination": queueDest(f.acct, "absent"),
		"retryPolicy": map[string]any{"maxDeliveryAttempts": 1, "eventTimeToLiveInMinutes": 1440}})
	f.setSecret(t, "db", `{"value":"x"}`)
	if n := f.az.egRetry.len(); n != 0 {
		t.Errorf("%d held after the last attempt", n)
	}
	found := false
	for _, e := range bus.History() {
		if strings.Contains(e.Note, "dropped") && strings.Contains(e.Note, "MaxDeliveryAttemptsExceeded") {
			found = true
		}
	}
	if !found {
		t.Error("the dropped event is not reported in the activity feed")
	}
}

// A retry outlives a restart with --persist: the queue is read back from
// the data directory it was written to.
func TestTheRetryQueueIsReadBackFromDisk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "eventgrid-retries.json")
	q := newEgRetryQueue(path)
	at := time.Now().UTC().Truncate(time.Second)
	q.add(&egPending{Sub: "/s/x", Event: json.RawMessage(`{"id":"1"}`), EventType: "T",
		Attempts: 2, Published: at, Next: at.Add(time.Minute), LastOutcome: "NotFound", LastAttempt: at})
	again := newEgRetryQueue(path)
	if again.len() != 1 {
		t.Fatalf("read back %d", again.len())
	}
	p := again.items[0]
	if p.Sub != "/s/x" || p.Attempts != 2 || !p.Next.Equal(at.Add(time.Minute)) || p.LastOutcome != "NotFound" || string(p.Event) != `{"id":"1"}` {
		t.Errorf("read back %+v", p)
	}
}

func TestRetryPolicyAndDeadLetterAreValidated(t *testing.T) {
	f := newEventGridFixture(t)
	cases := []struct {
		name  string
		props map[string]any
		want  string
	}{
		{"attempts 0", map[string]any{"retryPolicy": map[string]any{"maxDeliveryAttempts": 0}}, "maxDeliveryAttempts"},
		{"attempts 31", map[string]any{"retryPolicy": map[string]any{"maxDeliveryAttempts": 31}}, "maxDeliveryAttempts"},
		{"ttl 0", map[string]any{"retryPolicy": map[string]any{"eventTimeToLiveInMinutes": 0}}, "eventTimeToLiveInMinutes"},
		{"ttl 1441", map[string]any{"retryPolicy": map[string]any{"eventTimeToLiveInMinutes": 1441}}, "eventTimeToLiveInMinutes"},
		{"dead-letter type", map[string]any{"deadLetterDestination": map[string]any{"endpointType": "WebHook"}}, "got WebHook"},
		{"dead-letter container", map[string]any{"deadLetterDestination": map[string]any{"endpointType": "StorageBlob",
			"properties": map[string]any{"resourceId": f.acct}}}, "blobContainerName"},
	}
	for _, c := range cases {
		c.props["destination"] = queueDest(f.acct, "kv")
		code, body := do(t, f.srv, "PUT", f.scoped("v"), map[string]any{"properties": c.props})
		if code != 400 || !strings.Contains(string(mustJSON(body)), c.want) {
			t.Errorf("%s: %d %v", c.name, code, body)
		}
	}
	// The defaults az sends are accepted.
	f.subscribe(t, f.scoped("ok"), map[string]any{"destination": queueDest(f.acct, "kv"),
		"retryPolicy": map[string]any{"maxDeliveryAttempts": 30, "eventTimeToLiveInMinutes": 1440}})
}

// --- webhook ----------------------------------------------------------------

func TestAWebhookOffThisMachineIsRefused(t *testing.T) {
	f := newEventGridFixture(t)
	f.az.egLocal = (&fakeLocal{answer: echoValidation(200)}).serve
	for _, url := range []string{
		"http://hook.azurewebsites." + f.az.functionsSuffix() + "/api/x",
		"https://example.com/hook",
		"https://hook.nimbus.localhost:9/hook",
		"https://localhost:" + ourPort(t, f) + "/hook",
		"https://example.com:" + ourPort(t, f) + "/hook",
	} {
		code, body := do(t, f.srv, "PUT", f.scoped("wh"), map[string]any{"properties": map[string]any{"destination": webhookDest(url)}})
		if code != 400 || !strings.Contains(string(mustJSON(body)), "nimbus.localhost") {
			t.Errorf("%s: %d %v", url, code, body)
		}
	}
}

func TestAWebhookIsValidatedAtCreateAndItsURLIsHidden(t *testing.T) {
	f := newEventGridFixture(t)
	fake := &fakeLocal{answer: echoValidation(200)}
	f.az.egLocal = fake.serve
	url := f.hookURL("/api/hook?code=SECRET")
	f.subscribe(t, f.scoped("wh"), map[string]any{"destination": webhookDest(url)})
	if got := fake.posts("/api/hook"); len(got) != 1 || !strings.Contains(got[0], "Microsoft.EventGrid.SubscriptionValidationEvent") {
		t.Fatalf("validation POSTs: %v", got)
	}
	_, read := do(t, f.srv, "GET", f.scoped("wh"), nil)
	raw := string(mustJSON(read))
	if strings.Contains(raw, "SECRET") || !strings.Contains(raw, `"endpointBaseUrl":"`+f.hookURL("/api/hook")+`"`) {
		t.Errorf("the read: %s", raw)
	}
	code, full := do(t, f.srv, "POST", f.scoped("wh")+"/getFullUrl", nil)
	if code != 200 || str(full["endpointUrl"]) != url {
		t.Errorf("getFullUrl: %d %v", code, full)
	}
	// An update that does not resend the URL keeps it.
	do(t, f.srv, "PATCH", f.scoped("wh"), map[string]any{"properties": map[string]any{"labels": []any{"x"}}})
	if _, full := do(t, f.srv, "POST", f.scoped("wh")+"/getFullUrl", nil); str(full["endpointUrl"]) != url {
		t.Errorf("after an update: %v", full)
	}
}

func TestAFailedHandshakeRefusesTheSubscription(t *testing.T) {
	f := newEventGridFixture(t)
	for name, answer := range map[string]func(*http.Request, string) localReply{
		"wrong code": func(*http.Request, string) localReply {
			return localReply{status: 200, body: []byte(`{"validationResponse":"nope"}`)}
		},
		"404": func(*http.Request, string) localReply { return localReply{status: 404} },
		"202": func(r *http.Request, b string) localReply {
			rep := echoValidation(200)(r, b)
			rep.status = 202
			return rep
		},
	} {
		f.az.egLocal = (&fakeLocal{answer: answer}).serve
		code, body := do(t, f.srv, "PUT", f.scoped("wh"), map[string]any{"properties": map[string]any{"destination": webhookDest(f.hookURL("/api/hook"))}})
		if code != 400 || !strings.Contains(string(mustJSON(body)), "validation handshake failed") {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
}

// CloudEvents use the HTTP OPTIONS abuse protection instead.
func TestACloudEventsWebhookIsValidatedWithOPTIONS(t *testing.T) {
	f := newEventGridFixture(t)
	allow := func(r *http.Request, _ string) localReply {
		if r.Method == http.MethodOptions && r.Header.Get("WebHook-Request-Origin") != "" {
			h := http.Header{}
			h.Set("WebHook-Allowed-Origin", r.Header.Get("WebHook-Request-Origin"))
			return localReply{status: 200, header: h}
		}
		return localReply{status: 200}
	}
	f.az.egLocal = (&fakeLocal{answer: allow}).serve
	props := map[string]any{"destination": webhookDest(f.hookURL("/api/ce")), "eventDeliverySchema": "CloudEventSchemaV1_0"}
	f.subscribe(t, f.scoped("ce"), props)
	f.az.egLocal = (&fakeLocal{answer: func(*http.Request, string) localReply { return localReply{status: 200} }}).serve
	if code, body := do(t, f.srv, "PUT", f.scoped("ce2"), map[string]any{"properties": props}); code != 400 ||
		!strings.Contains(string(mustJSON(body)), "WebHook-Allowed-Origin") {
		t.Errorf("no allowed origin: %d %v", code, body)
	}
}

// The handshake reaches the URL through Nimbus's own routing, not a
// stand-in: a blob endpoint is a Nimbus hostname, and it does not answer
// a validation event.
func TestTheHandshakeReachesNimbusItself(t *testing.T) {
	f := newEventGridFixture(t)
	url := "https://stevents.blob." + f.az.storageSuffix() + "/docs/hook"
	code, body := do(t, f.srv, "PUT", f.scoped("wh"), map[string]any{"properties": map[string]any{"destination": webhookDest(url)}})
	raw := string(mustJSON(body))
	if code != 400 || !strings.Contains(raw, "validation handshake failed") || !strings.Contains(raw, "POST answered 4") {
		t.Errorf("%d %s", code, raw)
	}
}

func TestAWebhookReceivesEventsAndItsFailuresAreRetriedOrDeadLettered(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "dl")
	status := 200
	fake := &fakeLocal{answer: func(r *http.Request, b string) localReply {
		if r.Header.Get("aeg-event-type") == "SubscriptionValidation" {
			return echoValidation(200)(r, b)
		}
		return localReply{status: status}
	}}
	f.az.egLocal = fake.serve
	f.subscribe(t, f.scoped("wh"), map[string]any{"destination": webhookDest(f.hookURL("/api/hook")),
		"deadLetterDestination": deadLetterTo(f.acct, "dl")})
	start := time.Now()
	f.setSecret(t, "a", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	posts := fake.posts("/api/hook")
	if len(posts) != 2 {
		t.Fatalf("posts: %v", posts)
	}
	var evs []map[string]any
	if err := json.Unmarshal([]byte(posts[1]), &evs); err != nil || len(evs) != 1 || str(evs[0]["eventType"]) != "Microsoft.KeyVault.SecretNewVersionCreated" {
		t.Fatalf("notification body %s (%v)", posts[1], err)
	}
	last := fake.calls[len(fake.calls)-1]
	if last.Header.Get("aeg-event-type") != "Notification" || !strings.HasPrefix(last.Header.Get("Content-Type"), "application/json") {
		t.Errorf("headers %v", last.Header)
	}

	// A 500 is retried on the schedule.
	status = 500
	f.setSecret(t, "b", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	if f.az.egRetry.len() != 1 {
		t.Fatalf("a 500 is not held for retry")
	}
	status = 200
	f.az.sweepEventGrid(start.Add(11 * time.Second))
	if f.az.egRetry.len() != 0 || len(fake.posts("/api/hook")) != 4 {
		t.Fatalf("the retry did not deliver: %d posts", len(fake.posts("/api/hook")))
	}

	// A 400 is not retried: it goes straight to the dead-letter container.
	status = 400
	f.setSecret(t, "c", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	if f.az.egRetry.len() != 0 {
		t.Fatalf("a 400 was held for retry")
	}
	got := f.deadLetters(t, "dl")
	if len(got) != 1 {
		t.Fatalf("dead-letters: %v", got)
	}
	for _, evs := range got {
		if str(evs[0]["lastDeliveryOutcome"]) != "BadRequest" || evs[0]["deliveryAttempts"] != float64(1) {
			t.Errorf("dead-letter %v", evs[0])
		}
	}
}

func TestACloudEventsWebhookGetsOneEventPerRequest(t *testing.T) {
	f := newEventGridFixture(t)
	fake := &fakeLocal{answer: func(r *http.Request, _ string) localReply {
		h := http.Header{}
		h.Set("WebHook-Allowed-Origin", "*")
		return localReply{status: 200, header: h}
	}}
	f.az.egLocal = fake.serve
	f.subscribe(t, f.scoped("ce"), map[string]any{"destination": webhookDest(f.hookURL("/api/ce")), "eventDeliverySchema": "CloudEventSchemaV1_0"})
	f.setSecret(t, "a", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	posts := fake.posts("/api/ce")
	if len(posts) != 1 {
		t.Fatalf("posts %v", posts)
	}
	var ev map[string]any
	if err := json.Unmarshal([]byte(posts[0]), &ev); err != nil || str(ev["specversion"]) != "1.0" {
		t.Errorf("body %s", posts[0])
	}
	if ct := fake.calls[len(fake.calls)-1].Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/cloudevents+json") {
		t.Errorf("content type %q", ct)
	}
}

// --- Azure Function ---------------------------------------------------------

// putFunctionApp stores a function app as the Microsoft.Web hook would leave
// one, without a container behind it: the Functions host is what fakeLocal
// plays.
func (f *egFixture) putFunctionApp(t *testing.T, name string) string {
	t.Helper()
	id := f.rg + "/providers/Microsoft.Web/sites/" + name
	body := map[string]any{"kind": "functionapp,linux", "name": name, "id": id, "properties": map[string]any{
		"defaultHostName": f.az.functionAppHostname(name),
		"siteConfig": map[string]any{"appSettings": []any{map[string]any{"name": "AzureWebJobsStorage",
			"value": "DefaultEndpointsProtocol=https;AccountName=stevents;AccountKey=a2V5"}}},
	}}
	f.az.store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeFunctionApp, Name: name, ParentID: f.rg, Body: mustJSON(body)})
	return id
}

// hostSecrets writes the host's own secrets blob, where the Functions host
// keeps its keys in AzureWebJobsStorage (measured 2026-12-18).
func (f *egFixture) hostSecrets(t *testing.T, hostID string, system map[string]string) {
	t.Helper()
	a := f.az.storage.Store().Account("stevents")
	c := a.Container("azure-webjobs-secrets")
	if c == nil {
		a.CreateContainer("azure-webjobs-secrets", nil, "")
		c = a.Container("azure-webjobs-secrets")
	}
	var keys []map[string]any
	for n, v := range system {
		keys = append(keys, map[string]any{"name": n, "value": v, "encrypted": false})
	}
	doc := map[string]any{"masterKey": map[string]any{"name": "master", "value": "MASTER", "encrypted": false},
		"functionKeys": []any{map[string]any{"name": "default", "value": "FNKEY", "encrypted": false}},
		"systemKeys":   keys}
	c.PutBlob(&storage.Blob{Name: hostID + "/host.json", Content: mustJSON(doc)})
}

func functionDest(siteID, fn string) map[string]any {
	return map[string]any{"endpointType": "AzureFunction", "properties": map[string]any{"resourceId": siteID + "/functions/" + fn}}
}

func TestAFunctionDestinationMustNameAFunctionApp(t *testing.T) {
	f := newEventGridFixture(t)
	web := f.rg + "/providers/Microsoft.Web/sites/webby"
	f.az.store.Put(&core.Resource{Cloud: "azure", ID: web, Type: typeFunctionApp, Name: "webby", ParentID: f.rg,
		Body: mustJSON(map[string]any{"kind": "app,linux", "properties": map[string]any{}})})
	for _, dest := range []map[string]any{
		functionDest(f.rg+"/providers/Microsoft.Web/sites/nosuch", "egfn"),
		functionDest(web, "egfn"),
		{"endpointType": "AzureFunction", "properties": map[string]any{"resourceId": f.acct}},
	} {
		code, body := do(t, f.srv, "PUT", f.scoped("fn"), map[string]any{"properties": map[string]any{"destination": dest}})
		if code != 400 || !strings.Contains(string(mustJSON(body)), "function app") {
			t.Errorf("%v: %d %v", dest, code, body)
		}
	}
}

func TestAFunctionGetsEventsWithTheEventGridSystemKey(t *testing.T) {
	f := newEventGridFixture(t)
	site := f.putFunctionApp(t, "fn1")
	f.hostSecrets(t, "fn1", nil)
	var mu sync.Mutex
	created := false
	fake := &fakeLocal{answer: func(r *http.Request, _ string) localReply {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/admin/host/systemkeys/eventgrid_extension" && r.Method == http.MethodPost:
			if r.Header.Get("x-functions-key") != "MASTER" {
				return localReply{status: 401}
			}
			created = true
			return localReply{status: 201, body: []byte(`{"name":"eventgrid_extension","value":"EGKEY"}`)}
		case r.URL.Path == "/runtime/webhooks/eventgrid":
			if r.URL.Query().Get("code") != "EGKEY" || r.URL.Query().Get("functionName") != "egfn" || r.Header.Get("aeg-event-type") != "Notification" {
				return localReply{status: 401}
			}
			return localReply{status: 202}
		}
		return localReply{status: 404}
	}}
	f.az.egLocal = fake.serve
	f.subscribe(t, f.scoped("fn"), map[string]any{"destination": functionDest(site, "egfn")})
	f.setSecret(t, "a", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	posts := fake.posts("/runtime/webhooks/eventgrid")
	if !created || len(posts) != 1 || f.az.egRetry.len() != 0 {
		t.Fatalf("created=%v posts=%v held=%d", created, posts, f.az.egRetry.len())
	}
	last := fake.calls[len(fake.calls)-1]
	if last.Host != f.az.functionAppHostname("fn1") {
		t.Errorf("delivered to host %q", last.Host)
	}
	var evs []map[string]any
	if json.Unmarshal([]byte(posts[0]), &evs) != nil || len(evs) != 1 {
		t.Errorf("body %s", posts[0])
	}
}

// A key the host already has is used as it is; no admin call.
func TestAnExistingSystemKeyIsUsed(t *testing.T) {
	f := newEventGridFixture(t)
	site := f.putFunctionApp(t, "fn1")
	f.hostSecrets(t, "fn1", map[string]string{"eventgrid_extension": "HAVE"})
	fake := &fakeLocal{answer: func(r *http.Request, _ string) localReply {
		if r.URL.Path == "/runtime/webhooks/eventgrid" && r.URL.Query().Get("code") == "HAVE" {
			return localReply{status: 202}
		}
		return localReply{status: 401}
	}}
	f.az.egLocal = fake.serve
	f.subscribe(t, f.scoped("fn"), map[string]any{"destination": functionDest(site, "egfn")})
	f.setSecret(t, "a", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	if len(fake.posts("/admin/host/systemkeys/eventgrid_extension")) != 0 || len(fake.posts("/runtime/webhooks/eventgrid")) != 1 || f.az.egRetry.len() != 0 {
		t.Errorf("calls: %d, held %d", len(fake.calls), f.az.egRetry.len())
	}
}

// The host writes its secrets only once something asks it for a key, so a
// host that has not yet is asked once, and its keys then read.
func TestAHostWithNoSecretsYetIsNudged(t *testing.T) {
	f := newEventGridFixture(t)
	site := f.putFunctionApp(t, "fn1")
	fake := &fakeLocal{answer: func(r *http.Request, _ string) localReply {
		// Like the measured host: a request presenting any key makes it
		// write its secrets, and the wrong key is still refused.
		if r.URL.Query().Get("code") != "" && f.az.storage.Store().Account("stevents").Container("azure-webjobs-secrets") == nil {
			f.hostSecrets(t, "fn1", map[string]string{"eventgrid_extension": "LATE"})
		}
		if r.URL.Path == "/runtime/webhooks/eventgrid" && r.URL.Query().Get("code") == "LATE" {
			return localReply{status: 202}
		}
		return localReply{status: 401}
	}}
	f.az.egLocal = fake.serve
	f.subscribe(t, f.scoped("fn"), map[string]any{"destination": functionDest(site, "egfn")})
	f.setSecret(t, "a", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	delivered := 0
	for _, r := range fake.calls {
		if r.URL.Path == "/runtime/webhooks/eventgrid" && r.URL.Query().Get("code") == "LATE" {
			delivered++
		}
	}
	if delivered != 1 || f.az.egRetry.len() != 0 {
		t.Errorf("delivered %d of %d calls, held %d", delivered, len(fake.calls), f.az.egRetry.len())
	}
}

// A function the host does not have answers 404, which Event Grid calls
// InvalidAzureFunctionDestination and retries.
func TestAnUnknownFunctionIsRetried(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "dl")
	site := f.putFunctionApp(t, "fn1")
	f.hostSecrets(t, "fn1", map[string]string{"eventgrid_extension": "K"})
	f.az.egLocal = (&fakeLocal{answer: func(*http.Request, string) localReply { return localReply{status: 404} }}).serve
	f.subscribe(t, f.scoped("fn"), map[string]any{"destination": functionDest(site, "nosuch"),
		"retryPolicy":           map[string]any{"maxDeliveryAttempts": 2, "eventTimeToLiveInMinutes": 1440},
		"deadLetterDestination": deadLetterTo(f.acct, "dl")})
	start := time.Now()
	f.setSecret(t, "a", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	if f.az.egRetry.len() != 1 || len(f.deadLetters(t, "dl")) != 0 {
		t.Fatal("a 404 from the host was not held for retry")
	}
	if n := len(f.az.egRetry.items); n != 1 || f.az.egRetry.items[0].Attempts != 1 {
		t.Fatalf("the first attempt was not made: %d held", n)
	}
	f.az.sweepEventGrid(start.Add(11 * time.Second))
	for _, evs := range f.deadLetters(t, "dl") {
		if str(evs[0]["lastDeliveryOutcome"]) != "InvalidAzureFunctionDestination" {
			t.Errorf("dead-letter %v", evs[0])
		}
	}
}

func TestListKeysReadsTheHostsOwnSecrets(t *testing.T) {
	f := newEventGridFixture(t)
	site := f.putFunctionApp(t, "fn1")
	f.hostSecrets(t, "fn1", map[string]string{"eventgrid_extension": "EG"})
	f.az.egLocal = (&fakeLocal{answer: func(*http.Request, string) localReply { return localReply{status: 401} }}).serve
	code, body := do(t, f.srv, "POST", site+"/host/default/listkeys", nil)
	if code != 200 || str(body["masterKey"]) != "MASTER" {
		t.Fatalf("%d %v", code, body)
	}
	fk, _ := body["functionKeys"].(map[string]any)
	sk, _ := body["systemKeys"].(map[string]any)
	if str(fk["default"]) != "FNKEY" || str(sk["eventgrid_extension"]) != "EG" {
		t.Errorf("keys %v", body)
	}
}

// The host id is the site's name, so the keys a host writes are found under
// the same name after its container is replaced. Microsoft's rule for a
// host id: lower case, at most 32 characters, no trailing dash.
func TestAFunctionHostIsGivenAStableHostID(t *testing.T) {
	for name, want := range map[string]string{
		"fn1":     "fn1",
		"My-Func": "my-func",
		"a-very-long-function-app-name-that-goes": "a-very-long-function-app-name-th",
		"abcdefghijklmnopqrstuvwxyz01234-x":       "abcdefghijklmnopqrstuvwxyz01234",
	} {
		if got := functionHostID(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	env := functionAppEnv(map[string]any{"name": "fn1", "properties": map[string]any{}})
	if env["AzureFunctionsWebHost__hostid"] != "fn1" {
		t.Errorf("env %v", env)
	}
}

// delivery-and-retry.md's table of errors Event Grid does not retry:
// Azure resources 400, 413, 403; webhooks those and 401.
func TestOutcomesFollowMicrosoftsNoRetryTable(t *testing.T) {
	cases := []struct {
		status   int
		timedOut bool
		webhook  bool
		want     egOutcome
	}{
		{202, false, true, egOutcome{ok: true}},
		{400, false, false, egOutcome{name: "BadRequest"}},
		{413, false, true, egOutcome{name: "BadRequest"}},
		{403, false, false, egOutcome{name: "Forbidden"}},
		{401, false, true, egOutcome{name: "Unauthorized"}},
		{401, false, false, egOutcome{retry: true, name: "Unauthorized"}},
		{404, false, true, egOutcome{retry: true, name: "NotFound"}},
		{503, false, true, egOutcome{retry: true, name: "Busy"}},
		{0, true, false, egOutcome{retry: true, name: "TimedOut"}},
	}
	for _, c := range cases {
		if got := outcomeOf(c.status, c.timedOut, c.webhook); got != c.want {
			t.Errorf("%d timedOut=%v webhook=%v: %+v, want %+v", c.status, c.timedOut, c.webhook, got, c.want)
		}
	}
}

// With --persist the queue is written in the data directory.
func TestTheRetryQueueIsKeptInTheDataDirectory(t *testing.T) {
	dir := t.TempDir()
	srv, _ := newTestServerWith(t, func(c *Config) { c.DataDir = dir })
	az := serverOf(t, srv)
	if want := filepath.Join(dir, "eventgrid-retries.json"); az.egRetry.path != want {
		t.Fatalf("retry queue path %q, want %q", az.egRetry.path, want)
	}
}

// The worker started with the server makes a queued attempt without being
// asked: a webhook's first attempt is never made by the write that raised
// the event.
func TestTheRetryWorkerDeliversOnItsOwn(t *testing.T) {
	f := newEventGridFixture(t)
	fake := &fakeLocal{answer: echoValidation(200)}
	f.az.egLocal = fake.serve
	f.subscribe(t, f.scoped("wh"), map[string]any{"destination": webhookDest(f.hookURL("/api/hook"))})
	stop := f.az.Start()
	defer stop()
	f.setSecret(t, "a", `{"value":"x"}`)
	// Well inside the worker's one-second tick: an event queued kicks the
	// worker, so the attempt does not wait for the next tick.
	deadline := time.Now().Add(700 * time.Millisecond)
	for len(fake.posts("/api/hook")) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("the worker made no attempt: %d posts", len(fake.posts("/api/hook")))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func ourPort(t *testing.T, f *egFixture) string {
	t.Helper()
	u, err := url.Parse(f.az.cfg.PublicURL)
	if err != nil || u.Port() == "" {
		t.Fatalf("public URL %q", f.az.cfg.PublicURL)
	}
	return u.Port()
}

// azurerm sends an empty expirationTimeUtc; az cannot read one back.
func TestAnEmptyExpiryIsNotStored(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("e"), map[string]any{"destination": queueDest(f.acct, "kv"), "expirationTimeUtc": ""})
	_, read := do(t, f.srv, "GET", f.scoped("e"), nil)
	if _, ok := read["properties"].(map[string]any)["expirationTimeUtc"]; ok {
		t.Errorf("the read carries expirationTimeUtc: %v", read["properties"])
	}
}

// An event whose attempt is under way is still on disk, so a kill
// mid-attempt makes it again on restart instead of losing it.
func TestAnAttemptInFlightStaysOnDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eventgrid-retries.json")
	q := newEgRetryQueue(path)
	at := time.Now()
	q.add(&egPending{Sub: "/s/x", Event: json.RawMessage(`{}`), Published: at, Next: at})
	if got := q.due(at); len(got) != 1 {
		t.Fatalf("due: %d", len(got))
	}
	if again := newEgRetryQueue(path); again.len() != 1 || again.items[0].inFlight {
		t.Fatalf("on disk while in flight: %d", again.len())
	}
	if got := q.due(at); len(got) != 0 {
		t.Errorf("an attempt in flight was handed out twice")
	}
}

// az's SDK accepts only 201 from an update or a second create.
func TestAnUpdateAnswers201(t *testing.T) {
	f := newEventGridFixture(t)
	props := map[string]any{"properties": map[string]any{"destination": queueDest(f.acct, "kv")}}
	f.subscribe(t, f.scoped("u"), props["properties"].(map[string]any))
	if code, _ := do(t, f.srv, "PUT", f.scoped("u"), props); code != 201 {
		t.Errorf("second PUT = %d, want 201", code)
	}
	if code, _ := do(t, f.srv, "PATCH", f.scoped("u"), map[string]any{"properties": map[string]any{"labels": []any{"a"}}}); code != 201 {
		t.Errorf("PATCH = %d, want 201", code)
	}
}

// az's update sends EventSubscriptionUpdateParameters, unwrapped.
func TestAnUpdateWithTopLevelFieldsChangesTheSubscription(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("u"), map[string]any{"destination": queueDest(f.acct, "kv"),
		"filter": map[string]any{"subjectBeginsWith": "old"}})
	code, _ := do(t, f.srv, "PATCH", f.scoped("u"), map[string]any{
		"destination": queueDest(f.acct, "kv2"),
		"filter":      map[string]any{"subjectBeginsWith": "new", "subjectEndsWith": "", "isSubjectCaseSensitive": false},
		"retryPolicy": map[string]any{"maxDeliveryAttempts": 3, "eventTimeToLiveInMinutes": 60}})
	if code != 201 {
		t.Fatalf("PATCH = %d", code)
	}
	_, read := do(t, f.srv, "GET", f.scoped("u"), nil)
	p, _ := read["properties"].(map[string]any)
	filt, _ := p["filter"].(map[string]any)
	dp, _ := p["destination"].(map[string]any)["properties"].(map[string]any)
	rp, _ := p["retryPolicy"].(map[string]any)
	if str(filt["subjectBeginsWith"]) != "new" || str(dp["queueName"]) != "kv2" || rp["maxDeliveryAttempts"] != float64(3) || read["filter"] != nil {
		t.Errorf("after the update: %v", read)
	}
}
