package azure

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/mqtt"
)

// An event's numbers are its publisher's: a whole number past 2^53 is already
// another one once it has been a float64, and 1.50 is not 1.5 to everybody.
const exactData = `{"id":9007199254740993,"price":1.50,"tiny":1e-7}`

func exact(t *testing.T, where string, raw []byte) {
	t.Helper()
	for _, want := range []string{"9007199254740993", "1.50", "1e-7"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("%s: %s is not in %s", where, want, raw)
		}
	}
}

func TestAnEventsNumbersAreKept(t *testing.T) {
	f := newNamespaceFixture(t)
	mustPut(t, f.srv, f.acct+"/blobServices/default/containers/dead", map[string]any{"properties": map[string]any{}})
	sub := f.queueSub(t, "sub1", map[string]any{"deadLetterDestinationWithResourceIdentity": f.dlConfig()}, map[string]any{
		"filtersConfiguration": map[string]any{"filters": []any{map[string]any{"operatorType": "NumberGreaterThan", "key": "data.id", "value": 9e15}}}})
	az := testServers[f.srv]
	structured := `{"specversion":"1.0","id":"a","source":"/s","type":"t","data":` + exactData + `}`
	binary := map[string]string{"Content-Type": "application/json", "ce-specversion": "1.0", "ce-id": "b", "ce-source": "/s", "ce-type": "t"}
	for _, one := range []struct {
		body   string
		header map[string]string
	}{{structured, nil}, {exactData, binary}, {"[" + structured + "]", map[string]string{"Content-Type": "application/cloudevents-batch+json"}}} {
		if code, out := f.call(t, "/topics/orders:publish?api-version=2024-06-01", one.body, one.header); code != 200 {
			t.Fatalf("publish = %d %v", code, out)
		}
	}
	got, _ := az.egQueues.receive(sub, f.rules(t, sub), 3, time.Now())
	if len(got) != 3 {
		t.Fatalf("%d events passed the filter", len(got))
	}
	for _, e := range got {
		exact(t, "received", e.Event)
	}
	f.settle(t, "sub1", "reject", got[0].Token)
	dead := az.storage.Store().Account("stevents").Container("dead").Blobs("")
	if len(dead) != 1 {
		t.Fatalf("%d dead letters", len(dead))
	}
	exact(t, "dead-lettered", dead[0].Content)
	// On its way from a topic of the other kind.
	pending := egPending{Event: json.RawMessage(structured), EventType: "t"}
	if o := az.toNamespaceTopic(egSubscription{resource: f.id + "/topics/orders"}, &pending); !o.ok {
		t.Fatalf("%+v", o)
	}
	got, _ = az.egQueues.receive(sub, f.rules(t, sub), 1, time.Now())
	exact(t, "forwarded", got[0].Event)

	for schema, body := range map[string]string{
		"EventGridSchema":      `[{"id":"a","subject":"s","eventType":"t","eventTime":"2026-01-01T00:00:00Z","dataVersion":"1","data":` + exactData + `}]`,
		"CloudEventSchemaV1_0": "[" + structured + "]",
		"CustomEventSchema":    "[" + exactData + "]",
	} {
		props := map[string]any{"inputSchema": schema}
		if schema == "CustomEventSchema" {
			d := map[string]any{"defaultValue": "x"}
			props["inputSchemaMapping"] = map[string]any{"properties": map[string]any{"eventType": d, "subject": d, "dataVersion": d}}
		}
		list, err := parseTopicEvents([]byte(body), "application/json", "/t", props, nil)
		if err != nil {
			t.Fatal(err)
		}
		exact(t, schema, list[0].build(schema))
	}
	utf8 := true
	for kind, payload := range map[string]string{"application/json": exactData, "application/cloudevents+json": structured} {
		raw, _ := json.Marshal(routedEvent("ns", &mqtt.Message{Topic: "a", ContentType: kind, Payload: []byte(payload), UTF8: &utf8}))
		exact(t, "routed from MQTT as "+kind, raw)
	}
	// A header made of one, and a dead letter of a basic subscription.
	headers := egSubscription{headers: []egHeader{{name: "a", source: "data.id"}, {name: "b", source: "data.price"}, {name: "c", source: "data.tiny"}}}.headersFor([]byte(structured))
	if len(headers) != 3 || headers[0].value != "9007199254740993" || headers[1].value != "1.5" || headers[2].value != "0.0000001" {
		t.Errorf("headers %+v", headers)
	}
	az.deadLetter(egSubscription{name: "basic", id: f.scoped("basic"), dlAccount: "stevents", dlContainer: "dead"}, &egPending{Event: json.RawMessage(structured), EventType: "t"}, "x", time.Now())
	n := 0
	for _, b := range az.storage.Store().Account("stevents").Container("dead").Blobs("") {
		if strings.HasPrefix(b.Name, "BASIC/") || strings.HasPrefix(b.Name, "basic/") {
			n++
			exact(t, "dead-lettered by a basic subscription", b.Content)
		}
	}
	if n != 1 {
		t.Errorf("%d dead letters of the basic subscription", n)
	}
	for bad, why := range map[string]string{structured + " x": "after the event", "{": "cut short"} {
		if code, _ := f.call(t, "/topics/orders:publish?api-version=2024-06-01", bad, nil); code != 400 {
			t.Errorf("%s: %d", why, code)
		}
	}
}
