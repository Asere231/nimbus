package azure

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/amqp/amqptest"
	"github.com/Asere231/nimbus/internal/core"
)

func newHubFixture(t *testing.T, adjust func(*Config)) *busFixture {
	t.Helper()
	if adjust == nil {
		adjust = func(*Config) {}
	}
	srv, _ := newTestServerWith(t, adjust)
	return busFixtureOn(t, srv, "Microsoft.EventHub")
}

func selectorFilter(expr string) amqp.Map {
	return amqp.Map{{Key: amqp.Symbol("apache.org:selector-filter:string"), Value: amqp.Described{Descriptor: amqp.Symbol("apache.org:selector-filter:string"), Value: expr}}}
}

func TestAnEventHubInARM(t *testing.T) {
	f := newHubFixture(t, nil)
	p := f.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 3, "messageRetentionInDays": 2})
	kept := p["retentionDescription"].(map[string]any)
	if ids := p["partitionIds"].([]any); len(ids) != 3 || ids[2] != "2" || kept["retentionTimeInHours"] != 48.0 || kept["cleanupPolicy"] != "Delete" || p["status"] != "Active" || p["createdAt"] == nil {
		t.Errorf("a hub: %v", p)
	}
	if p := f.put(t, "/eventhubs/h2", map[string]any{"retentionDescription": map[string]any{"cleanupPolicy": "Delete", "retentionTimeInHours": 25}}); p["messageRetentionInDays"] != 2.0 || p["partitionCount"] != 4.0 {
		t.Errorf("25 hours: %v", p)
	}
	if code, out := do(t, f.srv, "GET", f.ns+"/eventhubs/h1/consumergroups/$Default", nil); code != 200 || out["name"] != "$Default" {
		t.Errorf("the group every hub has: %d %v", code, out)
	}
	f.put(t, "/eventhubs/h1/consumergroups/cg", map[string]any{"userMetadata": "m"})
	if _, out := do(t, f.srv, "GET", f.ns+"/eventhubs/h1/consumergroups", nil); len(out["value"].([]any)) != 2 {
		t.Errorf("groups: %v", out)
	}
	if code, out := do(t, f.srv, "GET", f.ns, nil); code != 200 || out["properties"].(map[string]any)["kafkaEnabled"] != false || out["sku"].(map[string]any)["capacity"] != 1.0 {
		t.Errorf("azurerm 4.81.0 reads both with no look at whether they are there: %v", out)
	}
	for path, one := range map[string]struct {
		props map[string]any
		want  string
	}{
		"/eventhubs/h1":                       {map[string]any{"partitionCount": 5}, "cannot be changed"},
		"/eventhubs/many":                     {map[string]any{"partitionCount": 33}, "partitionCount"},
		"/eventhubs/long":                     {map[string]any{"messageRetentionInDays": 8}, "messageRetentionInDays"},
		"/eventhubs/hours":                    {map[string]any{"retentionDescription": map[string]any{"retentionTimeInHours": 169}}, "retentionTimeInHours"},
		"/eventhubs/compact":                  {map[string]any{"retentionDescription": map[string]any{"cleanupPolicy": "Compact"}}, "Compact"},
		"/eventhubs/capture":                  {map[string]any{"captureDescription": map[string]any{"enabled": true}}, "captureDescription"},
		"/eventhubs/state":                    {map[string]any{"status": "Creating"}, "status"},
		"/eventhubs/h1/consumergroups/a%20b":  {nil, "consumer group"},
		"/eventhubs/h1/consumergroups/longer": {map[string]any{"userMetadata": strings.Repeat("x", 1025)}, "1024"},
		"/schemagroups/s":                     {nil, "schema registry"},
		"/applicationGroups/a":                {nil, "applicationGroups"},
		"/disasterRecoveryConfigs/a":          {nil, "one region"},
	} {
		if code, out := do(t, f.srv, "PUT", f.ns+path, map[string]any{"properties": one.props}); code != 400 || !strings.Contains(message(out), one.want) {
			t.Errorf("%s: %d %s; want %q", path, code, message(out), one.want)
		}
	}
	for prop, value := range map[string]any{"kafkaEnabled": true, "clusterArmId": "/x", "alternateName": "other"} {
		if code, out := do(t, f.srv, "PUT", f.rg+"/providers/Microsoft.EventHub/namespaces/nsother", map[string]any{"location": "eastus", "properties": map[string]any{prop: value}}); code != 400 || !strings.Contains(message(out), prop) {
			t.Errorf("%s: %d %s", prop, code, message(out))
		}
	}
	basic := f.rg + "/providers/Microsoft.EventHub/namespaces/nsbasic"
	mustPut(t, f.srv, basic, map[string]any{"location": "eastus", "sku": map[string]any{"name": "Basic"}})
	do(t, f.srv, "PUT", basic+"/eventhubs/h", map[string]any{"properties": map[string]any{}})
	if code, _ := do(t, f.srv, "PUT", basic+"/eventhubs/h/consumergroups/cg", map[string]any{"properties": map[string]any{}}); code != 400 {
		t.Errorf("a second group in Basic: %d", code)
	}
	if code, _ := do(t, f.srv, "PUT", basic+"/eventhubs/h", map[string]any{"properties": map[string]any{"messageRetentionInDays": 2}}); code != 400 {
		t.Errorf("two days in Basic: %d", code)
	}
}

func TestEventsOverAMQP(t *testing.T) {
	f := newHubFixture(t, nil)
	f.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 2})
	c := f.root(t)
	if aerr := sender(t, c, "sb://"+busHost+"/h1/Partitions/1").Send(busMessage("a", "n", int32(1))); aerr != nil {
		t.Fatal(aerr)
	}
	batch := &amqp.Message{Body: append(amqp.DataBody(busMessage("k1").Bytes()), amqp.DataBody(busMessage("k2").Bytes())...)}
	batch.MessageAnn = batch.MessageAnn.Set("x-opt-partition-key", "key")
	if aerr := sender(t, c, "h1").SendRaw(amqp.BatchFormat, batch.Bytes()); aerr != nil {
		t.Fatal(aerr)
	}
	if aerr := sender(t, c, "h1/Partitions/0").SendRaw(amqp.BatchFormat, batch.Bytes()); aerr == nil || aerr.Condition != "amqp:not-allowed" {
		t.Errorf("a key and a partition: %v", aerr)
	}
	const group = "h1/ConsumerGroups/$Default/Partitions/"
	all := map[string][]amqptest.Received{}
	for _, p := range []string{"0", "1"} {
		all[p] = receiver(t, c, group+p, amqptest.Options{Filter: selectorFilter("amqp.annotation.x-opt-offset > '-1'")}).Receive(3, 200*time.Millisecond)
	}
	if got := bodies(all["1"]) + "|" + bodies(all["0"]); got != "a|k1,k2" && got != "a,k1,k2|" {
		t.Fatalf("read %s", got)
	}
	first := all["1"][0].Msg
	if at, _ := first.MessageAnn.Get("x-opt-enqueued-time").(time.Time); first.AppProps.Get("n") != int32(1) || time.Since(at) > time.Minute || first.MessageAnn.Get("x-opt-offset") != "0" {
		t.Errorf("an event: %v %v", first.AppProps, first.MessageAnn)
	}
	for _, m := range append(all["0"], all["1"][1:]...) {
		if m.Msg.MessageAnn.Get("x-opt-partition-key") != "key" {
			t.Errorf("without its key: %v", m.Msg.MessageAnn)
		}
	}
	// An owner level comes in the attach's properties.
	own := func(n int64) amqptest.Options {
		return amqptest.Options{Properties: amqp.Map{{Key: amqp.Symbol("com.microsoft:epoch"), Value: n}}}
	}
	r := receiver(t, c, group+"0", own(1))
	if _, aerr := c.Receiver(group+"0", own(0)); aerr == nil || aerr.Condition != "amqp:link:stolen" {
		t.Errorf("a lower owner: %v", aerr)
	}
	_ = receiver(t, c, group+"0", own(2))
	if aerr := r.Ended(5 * time.Second); aerr == nil || aerr.Condition != "amqp:link:stolen" {
		t.Errorf("the owner before: %v", aerr)
	}
	for address, want := range map[string]string{
		"h1":                                  "amqp:not-allowed",
		group + "2":                           "com.microsoft:argument-out-of-range",
		"none":                                "amqp:not-found",
		"h1/ConsumerGroups/none/Partitions/0": "amqp:not-found",
	} {
		if _, aerr := c.Receiver(address, amqptest.Options{}); aerr == nil || aerr.Condition != want {
			t.Errorf("a receiver on %s: %v", address, aerr)
		}
	}
	for address, want := range map[string]string{"h1/Partitions/7": "com.microsoft:argument-out-of-range", "h1/Publishers/p": "amqp:not-implemented", "h1/x": "amqp:not-found"} {
		if _, aerr := c.Sender(address, amqptest.Options{}); aerr == nil || aerr.Condition != want {
			t.Errorf("a sender on %s: %v", address, aerr)
		}
	}
	if _, aerr := c.Receiver(group+"1", amqptest.Options{Filter: amqp.Map{{Key: amqp.Symbol("other"), Value: "x"}}}); aerr == nil {
		t.Error("a filter Nimbus does not know was accepted")
	}
	f.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 2, "status": "SendDisabled"})
	if _, aerr := c.Sender("h1", amqptest.Options{}); aerr == nil || aerr.Condition != "com.microsoft:entity-disabled" {
		t.Errorf("sending when it is off: %v", aerr)
	}
	_ = receiver(t, c, group+"1", amqptest.Options{})
}

func TestWhatAHubLooksLike(t *testing.T) {
	f := newHubFixture(t, nil)
	f.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 2})
	c := f.root(t)
	_ = sender(t, c, "h1/Partitions/1").Send(busMessage("a"))
	read := func(c *amqptest.Client, kind string, more ...any) (int64, amqp.Map) {
		m := &amqp.Message{AppProps: amqp.Map{{Key: "operation", Value: "READ"}, {Key: "type", Value: kind}, {Key: "name", Value: "h1"}}}
		for i := 0; i+1 < len(more); i += 2 {
			m.AppProps = m.AppProps.Set(more[i], more[i+1])
		}
		out := c.Ask("$management", m)
		n, _ := amqp.Int(out.AppProps.Get("status-code"))
		body, _ := out.Value().(amqp.Map)
		return n, body
	}
	if n, m := read(c, "com.microsoft:eventhub"); n != 200 || len(amqp.List(m.Get("partition_ids"))) != 2 || m.Get("created_at") == nil {
		t.Errorf("the hub: %d %v", n, m)
	}
	if n, m := read(c, "com.microsoft:partition", "partition", "1"); n != 200 || m.Get("last_enqueued_offset") != "0" || m.Get("last_enqueued_sequence_number") != int64(0) || m.Get("is_partition_empty") != false {
		t.Errorf("a partition: %d %v", n, m)
	}
	if n, m := read(c, "com.microsoft:partition", "partition", "0"); n != 200 || m.Get("last_enqueued_offset") != "-1" || m.Get("is_partition_empty") != true {
		t.Errorf("an empty one: %d %v", n, m)
	}
	for want, more := range map[int64][]any{404: {"name", "none"}, 501: {"operation", "DELETE"}} {
		if n, _ := read(c, "com.microsoft:eventhub", more...); n != want {
			t.Errorf("%v: %d", more, n)
		}
	}
	if n, _ := read(c, "com.microsoft:partition", "partition", "9"); n != 404 {
		t.Errorf("partition 9: %d", n)
	}
	// The token comes with the question in some clients.
	stranger := f.client(t)
	if n, _ := read(stranger, "com.microsoft:eventhub"); n != 401 {
		t.Errorf("with no token: %d", n)
	}
	f.put(t, "/eventhubs/h1/authorizationRules/tx", map[string]any{"rights": []string{"Send"}})
	key := str(f.keys(t, "/eventhubs/h1/authorizationRules/tx")["primaryKey"])
	uri := "sb://" + busHost + "/h1"
	if n, _ := read(stranger, "com.microsoft:eventhub", "security_token", sasFor(uri, "tx", key, time.Now().Add(time.Hour))); n != 200 {
		t.Errorf("with a sender's token: %d", n)
	}
	if n, _ := read(stranger, "com.microsoft:eventhub", "security_token", sasFor(uri, "tx", "wrong", time.Now().Add(time.Hour))); n != 401 {
		t.Errorf("with a bad one: %d", n)
	}
}

func TestEntraRolesOnEventHubs(t *testing.T) {
	f := newHubFixture(t, func(c *Config) { c.EnforceIAM = true })
	f.put(t, "/eventhubs/h1", nil)
	const who = "11111111-2222-3333-4444-555555555555"
	try := func() (send, listen *amqp.Error) {
		c := f.client(t)
		if code, why := c.PutToken("jwt", "sb://"+busHost+"/h1", entraToken(eventHubsAud, who, time.Now().Add(time.Hour))); code != 202 {
			t.Fatalf("%d %s", code, why)
		}
		_, send = c.Sender("h1", amqptest.Options{})
		_, listen = c.Receiver("h1/ConsumerGroups/$Default/Partitions/0", amqptest.Options{})
		return
	}
	if s, l := try(); s == nil || l == nil || !strings.Contains(l.Description, ehListen.action) {
		t.Fatalf("with no role: %v, %v", s, l)
	}
	assign(t, f.srv, f.ns+"/eventhubs/h1", "a638d3c7-ab3a-418d-83e6-5f17a39d4fde", who) // Azure Event Hubs Data Receiver
	if s, l := try(); s == nil || l != nil {
		t.Errorf("a receiver: %v, %v", s, l)
	}
}

func TestHubsSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	open := func() (*Server, *httptest.Server) {
		bus := core.NewBus(10)
		store, err := core.NewStore(bus, dir)
		if err != nil {
			t.Fatal(err)
		}
		az := New(Config{PublicURL: "https://localhost:4701", DataDir: dir}, store, bus)
		srv := httptest.NewServer(az)
		testServers[srv] = az
		t.Cleanup(func() { az.closeMessaging(); delete(testServers, srv); srv.Close() })
		return az, srv
	}
	was, srv := open()
	f := busFixtureOn(t, srv, "Microsoft.EventHub")
	f.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 1})
	_ = sender(t, f.root(t), "h1").Send(busMessage("a"))
	was.closeMessaging() // Windows will not delete a file that is still open
	az, srv2 := open()
	f = &busFixture{srv: srv2, az: az, rg: f.rg, ns: f.ns}
	if got := bodies(receiver(t, f.root(t), "h1/ConsumerGroups/$Default/Partitions/0", amqptest.Options{}).Receive(1, 5*time.Second)); got != "a" {
		t.Errorf("after a restart: %q", got)
	}
	do(t, srv2, "DELETE", f.ns+"/eventhubs/h1", nil)
	f.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 1})
	if i, _ := az.hubs.Partition(f.ns+"/eventhubs/h1", 0); !i.Empty {
		t.Errorf("events outlived their hub: %+v", i)
	}
}

// EVENT GRID into Event Hubs, from a topic and from a namespace topic.
func TestEventsArriveInAnEventHub(t *testing.T) {
	f := newEventGridFixture(t)
	b := busFixtureOn(t, f.srv, "Microsoft.EventHub")
	b.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 1})
	dest := func(path string) map[string]any {
		return map[string]any{"destination": map[string]any{"endpointType": "EventHub", "properties": map[string]any{"resourceId": b.ns + path, "deliveryAttributeMappings": []any{
			map[string]any{"name": "PartitionKey", "type": "Dynamic", "properties": map[string]any{"sourceField": "subject"}},
			map[string]any{"name": "team", "type": "Static", "properties": map[string]any{"value": "blue", "isSecret": false}}}}}}
	}
	f.subscribe(t, f.scoped("tohub"), dest("/eventhubs/h1"))
	f.setSecret(t, "db", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	got := receiver(t, b.root(t), "h1/ConsumerGroups/$Default/Partitions/0", amqptest.Options{}).Receive(1, 5*time.Second)
	if len(got) != 1 {
		t.Fatal("nothing in the hub")
	}
	m := got[0].Msg
	var ev map[string]any
	if json.Unmarshal(m.Data(), &ev) != nil || ev["subject"] != "db" || m.MessageAnn.Get("x-opt-partition-key") != "db" || m.AppProps.Get("team") != "blue" || m.AppProps.Get("aeg-event-type") == nil {
		t.Errorf("%s %v %v", m.Data(), m.MessageAnn, m.AppProps)
	}
	if code, out := do(t, f.srv, "PUT", f.scoped("bad"), map[string]any{"properties": dest("/eventhubs/none")}); code != 400 || !strings.Contains(message(out), "must be an event hub") {
		t.Errorf("a hub that is not there: %d %s", code, message(out))
	}
}
