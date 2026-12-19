package azure

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// EVENT GRID DELIVERY of Key Vault events to a storage queue. Until this
// change a system topic and an event subscription were stored as plain ARM
// resources and nothing was ever delivered; az and azurerm both created them
// cleanly (measured 2026-12-17), so a configuration said events flowed and
// none did. Now a subscription on a vault -- scoped to the vault, or under a
// system topic whose source is the vault -- delivers that vault's events to
// the storage queue it names, and every destination Nimbus cannot deliver to
// is refused at create rather than accepted and left inert.

type egFixture struct {
	srv      *httptest.Server
	az       *Server
	rg       string
	vault    string
	vaultURI string
	acct     string
}

func newEventGridFixture(t *testing.T) *egFixture {
	t.Helper()
	srv, _ := newTestServer(t)
	return newEventGridFixtureOn(t, srv)
}

func newEventGridFixtureOn(t *testing.T, srv *httptest.Server) *egFixture {
	t.Helper()
	f := &egFixture{srv: srv, az: serverOf(t, srv), rg: sub + "/resourceGroups/rg-eg"}
	do(t, srv, "PUT", f.rg, map[string]any{"location": "eastus"})
	f.acct = f.rg + "/providers/Microsoft.Storage/storageAccounts/stevents"
	do(t, srv, "PUT", f.acct, map[string]any{"location": "eastus", "kind": "StorageV2",
		"sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{}})
	for _, q := range []string{"kv", "kv2"} {
		if code, b := do(t, srv, "PUT", f.acct+"/queueServices/default/queues/"+q,
			map[string]any{"properties": map[string]any{}}); code != 200 {
			t.Fatalf("queue %s = %d: %v", q, code, b)
		}
	}
	f.vault = f.rg + "/providers/Microsoft.KeyVault/vaults/kv-events"
	_, body := do(t, srv, "PUT", f.vault, map[string]any{"location": "eastus", "properties": map[string]any{}})
	f.vaultURI = str(body["properties"].(map[string]any)["vaultUri"])
	return f
}

func queueDest(acct, queue string) map[string]any {
	return map[string]any{"endpointType": "StorageQueue",
		"properties": map[string]any{"resourceId": acct, "queueName": queue}}
}

func (f *egFixture) subscribe(t *testing.T, id string, props map[string]any) {
	t.Helper()
	if code, b := do(t, f.srv, "PUT", id, map[string]any{"properties": props}); code != 200 && code != 201 {
		t.Fatalf("PUT %s = %d: %v", id, code, b)
	}
}

func (f *egFixture) scoped(name string) string {
	return f.vault + "/providers/Microsoft.EventGrid/eventSubscriptions/" + name
}

// messages takes every message off a queue and decodes it: base64, then
// JSON -- the encoding the Functions host's queue trigger expects.
func (f *egFixture) messages(t *testing.T, queue string) []map[string]any {
	t.Helper()
	q := f.az.storage.Store().Account("stevents").Queue(queue)
	if q == nil {
		t.Fatalf("queue %s is gone", queue)
	}
	var out []map[string]any
	for _, m := range q.Get(32, time.Minute, false) {
		raw, err := base64.StdEncoding.DecodeString(m.Text)
		if err != nil {
			t.Fatalf("message %q is not base64: %v", m.Text, err)
		}
		var ev map[string]any
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("message %s is not one JSON object: %v", raw, err)
		}
		out = append(out, ev)
	}
	return out
}

func (f *egFixture) host(t *testing.T) string {
	u, err := url.Parse(f.vaultURI)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}

func (f *egFixture) setSecret(t *testing.T, name, body string) string {
	t.Helper()
	code, out, _ := vaultCall(t, f.srv, f.host(t), "PUT", "/secrets/"+name+"?api-version=7.4", body, true)
	if code != 200 {
		t.Fatalf("set %s = %d: %v", name, code, out)
	}
	return str(out["id"])
}

func (f *egFixture) createKey(t *testing.T, name string) {
	t.Helper()
	if code, out, _ := vaultCall(t, f.srv, f.host(t), "POST", "/keys/"+name+"/create?api-version=7.4", `{"kty":"EC","crv":"P-256"}`, true); code != 200 {
		t.Fatalf("create key %s = %d: %v", name, code, out)
	}
}

func subjects(evs []map[string]any) []string {
	var out []string
	for _, e := range evs {
		out = append(out, str(e["subject"]))
	}
	return out
}

func TestAKeyVaultEventReachesAStorageQueue(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("to-queue"), map[string]any{"destination": queueDest(f.acct, "kv")})
	id := f.setSecret(t, "db", `{"value":"hunter2","attributes":{"exp":1900000000}}`)

	evs := f.messages(t, "kv")
	if len(evs) != 1 {
		t.Fatalf("delivered %d events, want 1: %v", len(evs), evs)
	}
	e := evs[0]
	if str(e["eventType"]) != "Microsoft.KeyVault.SecretNewVersionCreated" || str(e["subject"]) != "db" {
		t.Errorf("eventType %v subject %v", e["eventType"], e["subject"])
	}
	if !strings.EqualFold(str(e["topic"]), f.vault) {
		t.Errorf("topic %v, want the vault's id %s", e["topic"], f.vault)
	}
	if str(e["dataVersion"]) != "1" || str(e["metadataVersion"]) != "1" || str(e["id"]) == "" {
		t.Errorf("envelope fields missing: %v", e)
	}
	if _, err := time.Parse(time.RFC3339Nano, str(e["eventTime"])); err != nil {
		t.Errorf("eventTime %v: %v", e["eventTime"], err)
	}
	d, _ := e["data"].(map[string]any)
	if str(d["Id"]) != id || str(d["VaultName"]) != "kv-events" || str(d["ObjectType"]) != "Secret" ||
		str(d["ObjectName"]) != "db" || str(d["Version"]) != id[strings.LastIndex(id, "/")+1:] {
		t.Errorf("data %v does not describe secret %s", d, id)
	}
	if exp, _ := d["EXP"].(float64); exp != 1900000000 {
		t.Errorf("data.EXP = %v, want 1900000000", d["EXP"])
	}
	if strings.Contains(string(mustJSONBytes(e)), "hunter2") {
		t.Error("the event carries the secret's VALUE")
	}
}

func TestTheSubscriptionFiltersDecideWhatIsDelivered(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("keys-app"), map[string]any{
		"destination": queueDest(f.acct, "kv"),
		"filter": map[string]any{
			"includedEventTypes": []any{"Microsoft.KeyVault.KeyNewVersionCreated"},
			"subjectBeginsWith":  "app-",
		},
	})
	f.subscribe(t, f.scoped("keys-app-cs"), map[string]any{
		"destination": queueDest(f.acct, "kv2"),
		"filter": map[string]any{
			"subjectBeginsWith": "app-", "subjectEndsWith": "-1", "isSubjectCaseSensitive": true,
		},
	})
	f.createKey(t, "app-1")
	f.createKey(t, "other")
	f.setSecret(t, "app-2", `{"value":"x"}`)
	f.createKey(t, "APP-1")

	if got := strings.Join(subjects(f.messages(t, "kv")), ","); got != "app-1,APP-1" {
		t.Errorf("type and case-insensitive prefix filter delivered %q, want app-1,APP-1", got)
	}
	if got := strings.Join(subjects(f.messages(t, "kv2")), ","); got != "app-1" {
		t.Errorf("case-sensitive prefix and suffix filter delivered %q, want app-1", got)
	}
}

func TestASystemTopicsSubscriptionIsDeliveredAndOnlyForItsSource(t *testing.T) {
	f := newEventGridFixture(t)
	other := f.rg + "/providers/Microsoft.KeyVault/vaults/kv-other"
	do(t, f.srv, "PUT", other, map[string]any{"location": "eastus", "properties": map[string]any{}})
	for name, src := range map[string]string{"st-kv": f.vault, "st-other": other} {
		topic := f.rg + "/providers/Microsoft.EventGrid/systemTopics/" + name
		do(t, f.srv, "PUT", topic, map[string]any{"location": "eastus",
			"properties": map[string]any{"source": src, "topicType": "Microsoft.KeyVault.vaults"}})
		q := "kv"
		if name == "st-other" {
			q = "kv2"
		}
		f.subscribe(t, topic+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, q)})
	}
	f.setSecret(t, "db", `{"value":"x"}`)
	if got := subjects(f.messages(t, "kv")); len(got) != 1 || got[0] != "db" {
		t.Errorf("the vault's system topic delivered %v", got)
	}
	if got := f.messages(t, "kv2"); len(got) != 0 {
		t.Errorf("another vault's system topic delivered %v", got)
	}
}

func TestCloudEventSchemaDeliversACloudEvent(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("ce"), map[string]any{
		"destination": queueDest(f.acct, "kv"), "eventDeliverySchema": "CloudEventSchemaV1_0",
	})
	f.setSecret(t, "db", `{"value":"x"}`)
	evs := f.messages(t, "kv")
	if len(evs) != 1 {
		t.Fatalf("delivered %d", len(evs))
	}
	e := evs[0]
	if str(e["specversion"]) != "1.0" || str(e["type"]) != "Microsoft.KeyVault.SecretNewVersionCreated" ||
		!strings.EqualFold(str(e["source"]), f.vault) || str(e["subject"]) != "db" || str(e["time"]) == "" {
		t.Errorf("not a CloudEvent: %v", e)
	}
	if _, has := e["eventType"]; has {
		t.Error("a CloudEvent carries the Event Grid schema's eventType")
	}
}

// Every destination and option Nimbus cannot honour is refused at create,
// naming itself, and nothing is stored -- rather than accepted and inert,
// which is what a webhook to a URL off this machine was until now.
func TestWhatCannotBeDeliveredIsRefusedAtCreate(t *testing.T) {
	f := newEventGridFixture(t)
	vnet := f.rg + "/providers/Microsoft.Network/virtualNetworks/vnet-src"
	do(t, f.srv, "PUT", vnet, vnetBody())
	topicOnAccount := f.rg + "/providers/Microsoft.EventGrid/systemTopics/st-web"
	do(t, f.srv, "PUT", topicOnAccount, map[string]any{"location": "eastus",
		"properties": map[string]any{"source": vnet, "topicType": "Microsoft.Web.Sites"}})
	cases := []struct {
		name, id, want string
		props          map[string]any
	}{
		{"webhook", f.scoped("a"), "nimbus.localhost", map[string]any{"destination": map[string]any{
			"endpointType": "WebHook", "properties": map[string]any{"endpointUrl": "https://example.invalid/hook"}}}},
		{"function", f.scoped("b"), "function app", map[string]any{"destination": map[string]any{
			"endpointType": "AzureFunction", "properties": map[string]any{"resourceId": f.rg + "/providers/Microsoft.Web/sites/fn/functions/f"}}}},
		{"service bus", f.scoped("c"), "ServiceBusQueue", map[string]any{"destination": map[string]any{
			"endpointType": "ServiceBusQueue", "properties": map[string]any{"resourceId": "x"}}}},
		{"advanced filter", f.scoped("d"), "StringRegex", map[string]any{"destination": queueDest(f.acct, "kv"),
			"filter": map[string]any{"advancedFilters": []any{map[string]any{"operatorType": "StringRegex", "key": "subject", "values": []any{"x"}}}}}},
		{"dead letter", f.scoped("e"), "blobContainerName", map[string]any{"destination": queueDest(f.acct, "kv"),
			"deadLetterDestination": map[string]any{"endpointType": "StorageBlob"}}},
		{"custom schema", f.scoped("g"), "CustomInputSchema", map[string]any{"destination": queueDest(f.acct, "kv"),
			"eventDeliverySchema": "CustomInputSchema"}},
		{"identity delivery", f.scoped("h"), "deliveryWithResourceIdentity", map[string]any{
			"deliveryWithResourceIdentity": map[string]any{"destination": queueDest(f.acct, "kv")}}},
		{"no destination", f.scoped("i"), "destination", map[string]any{}},
		{"not a source", vnet + "/providers/Microsoft.EventGrid/eventSubscriptions/j", "Key Vault", map[string]any{"destination": queueDest(f.acct, "kv")}},
		{"other system topic", topicOnAccount + "/eventSubscriptions/k", "Key Vault", map[string]any{"destination": queueDest(f.acct, "kv")}},
	}
	for _, c := range cases {
		code, body := do(t, f.srv, "PUT", c.id, map[string]any{"properties": c.props})
		if code != 400 {
			t.Errorf("%s: PUT = %d, want 400: %v", c.name, code, body)
			continue
		}
		if msg := string(mustJSON(body)); !strings.Contains(msg, c.want) {
			t.Errorf("%s: refusal %s does not name %q", c.name, msg, c.want)
		}
		if code, _ := do(t, f.srv, "GET", c.id, nil); code != 404 {
			t.Errorf("%s: a refused subscription was stored (GET = %d)", c.name, code)
		}
	}
}

// azurerm hides its subject_filter block only when the read carries
// subjectBeginsWith and subjectEndsWith as EMPTY STRINGS
// (FlattenEventSubscriptionSubjectFilter, helpers/event_subscription_funcs.go,
// read 2026-12-17). Absent, every plan after a clean apply wanted to remove a
// block nobody wrote -- measured with azurerm 4.x against Nimbus.
func TestTheSubjectFilterComesBackEmptyNotAbsent(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("typed"), map[string]any{"destination": queueDest(f.acct, "kv"),
		"filter": map[string]any{"includedEventTypes": []any{"Microsoft.KeyVault.SecretNewVersionCreated"}}})
	_, got := do(t, f.srv, "GET", f.scoped("typed"), nil)
	filt, _ := got["properties"].(map[string]any)["filter"].(map[string]any)
	for _, k := range []string{"subjectBeginsWith", "subjectEndsWith"} {
		if v, ok := filt[k]; !ok || v != "" {
			t.Errorf("filter.%s = %v (present %v), want \"\"", k, v, ok)
		}
	}
	if v, ok := filt["isSubjectCaseSensitive"]; !ok || v != false {
		t.Errorf("filter.isSubjectCaseSensitive = %v, want false", v)
	}

	f.subscribe(t, f.scoped("bare"), map[string]any{"destination": queueDest(f.acct, "kv")})
	_, got = do(t, f.srv, "GET", f.scoped("bare"), nil)
	if _, has := got["properties"].(map[string]any)["filter"]; has {
		t.Error("a filter was invented for a subscription that sent none")
	}
}

func TestAnAccessPolicyChangeIsDelivered(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("ap"), map[string]any{"destination": queueDest(f.acct, "kv")})
	do(t, f.srv, "PUT", f.vault+"/accessPolicies/add", map[string]any{"properties": map[string]any{
		"accessPolicies": []any{map[string]any{"tenantId": "00000000-0000-0000-0000-000000000001",
			"objectId": "oid-1", "permissions": map[string]any{"secrets": []any{"Get"}}}}}})
	evs := f.messages(t, "kv")
	if len(evs) != 1 || str(evs[0]["eventType"]) != "Microsoft.KeyVault.VaultAccessPolicyChanged" || str(evs[0]["subject"]) != "kv-events" {
		t.Errorf("access policy change delivered %v", evs)
	}
}

func TestAnExpiredSubscriptionDeliversNothing(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("old"), map[string]any{"destination": queueDest(f.acct, "kv"),
		"expirationTimeUtc": time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)})
	f.setSecret(t, "db", `{"value":"x"}`)
	if got := f.messages(t, "kv"); len(got) != 0 {
		t.Errorf("an expired subscription delivered %v", got)
	}
}

// A queue that does not exist fails the attempt, which the activity feed
// says, and the write that caused it still succeeds. The event is then held
// for a retry (eventgrid_retry.go) rather than dropped.
func TestAMissingQueueIsReportedAndHeldForRetry(t *testing.T) {
	srv, _, bus := newTestServerWithBus(t)
	f := &egFixture{srv: srv, az: serverOf(t, srv), rg: sub + "/resourceGroups/rg-eg"}
	do(t, srv, "PUT", f.rg, map[string]any{"location": "eastus"})
	f.acct = f.rg + "/providers/Microsoft.Storage/storageAccounts/stevents"
	do(t, srv, "PUT", f.acct, map[string]any{"location": "eastus", "kind": "StorageV2",
		"sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{}})
	f.vault = f.rg + "/providers/Microsoft.KeyVault/vaults/kv-events"
	_, body := do(t, srv, "PUT", f.vault, map[string]any{"location": "eastus", "properties": map[string]any{}})
	f.vaultURI = str(body["properties"].(map[string]any)["vaultUri"])
	f.subscribe(t, f.scoped("nowhere"), map[string]any{"destination": queueDest(f.acct, "absent")})
	f.setSecret(t, "db", `{"value":"x"}`)
	found := false
	for _, e := range bus.History() {
		if strings.Contains(e.Note, "absent") && strings.Contains(e.Note, "not delivered") {
			found = true
		}
	}
	if !found {
		t.Error("the failed attempt is not reported in the activity feed")
	}
	if n := f.az.egRetry.len(); n != 1 {
		t.Errorf("%d events held for retry, want 1", n)
	}
}

// The sweep's Near Expiry reaches a queue the same way: this is Microsoft's
// secret-rotation pattern (a SecretNearExpiry event wakes a function), with a
// queue between the two because a queue is what Nimbus delivers to.
func TestASecretsNearExpiryReachesTheQueue(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("rot"), map[string]any{"destination": queueDest(f.acct, "kv"),
		"filter": map[string]any{"includedEventTypes": []any{"Microsoft.KeyVault.SecretNearExpiry"}}})
	exp := time.Now().UTC().Add(5 * 24 * time.Hour).Unix()
	f.setSecret(t, "sqlpassword", `{"value":"x","attributes":{"exp":`+strconv.FormatInt(exp, 10)+`}}`)
	f.az.keyvault.Store().SweepExpiry(time.Now().UTC())
	evs := f.messages(t, "kv")
	if len(evs) != 1 || str(evs[0]["eventType"]) != "Microsoft.KeyVault.SecretNearExpiry" || str(evs[0]["subject"]) != "sqlpassword" {
		t.Errorf("near expiry delivered %v", evs)
	}
}

func mustJSONBytes(v any) []byte { b, _ := json.Marshal(v); return b }

// A vault UPDATE that changes its access policies, or turns RBAC on or off,
// is reported too; creating the vault and re-sending it unchanged are not.
func TestAVaultUpdateThatChangesAccessIsDelivered(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("ap"), map[string]any{"destination": queueDest(f.acct, "kv"),
		"filter": map[string]any{"includedEventTypes": []any{"Microsoft.KeyVault.VaultAccessPolicyChanged"}}})
	_, cur := do(t, f.srv, "GET", f.vault, nil)
	do(t, f.srv, "PUT", f.vault, map[string]any{"location": "eastus", "properties": cur["properties"]})
	if got := f.messages(t, "kv"); len(got) != 0 {
		t.Errorf("an unchanged vault update was reported: %v", got)
	}
	p := cur["properties"].(map[string]any)
	p["enableRbacAuthorization"] = true
	do(t, f.srv, "PUT", f.vault, map[string]any{"location": "eastus", "properties": p})
	if got := f.messages(t, "kv"); len(got) != 1 {
		t.Errorf("turning RBAC on delivered %d events, want 1", len(got))
	}
}
