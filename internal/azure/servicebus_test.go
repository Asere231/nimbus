package azure

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/amqp/amqptest"
	"github.com/Asere231/nimbus/internal/core"
)

// busFixture is a namespace with a queue, a queue of sessions and a topic.
type busFixture struct {
	srv *httptest.Server
	az  *Server
	rg  string
	ns  string
}

const busHost = "nsbus1." + MessagingSuffix

func newBusFixture(t *testing.T, adjust func(*Config)) *busFixture {
	t.Helper()
	if adjust == nil {
		adjust = func(*Config) {}
	}
	srv, _ := newTestServerWith(t, adjust)
	return busFixtureOn(t, srv, "Microsoft.ServiceBus")
}

func busFixtureOn(t *testing.T, srv *httptest.Server, provider string) *busFixture {
	t.Helper()
	f := &busFixture{srv: srv, az: serverOf(t, srv), rg: sub + "/resourceGroups/rg-bus"}
	mustPut(t, srv, f.rg, map[string]any{"location": "eastus"})
	f.ns = f.rg + "/providers/" + provider + "/namespaces/nsbus1"
	mustPut(t, srv, f.ns, map[string]any{"location": "eastus", "sku": map[string]any{"name": "Standard"}})
	return f
}

func (f *busFixture) put(t *testing.T, path string, props map[string]any) map[string]any {
	t.Helper()
	code, out := do(t, f.srv, "PUT", f.ns+path, map[string]any{"properties": props})
	if code != 200 {
		t.Fatalf("PUT %s = %d %v; az and azurerm take only 200", path, code, out)
	}
	return out["properties"].(map[string]any)
}

func (f *busFixture) keys(t *testing.T, path string) map[string]any {
	t.Helper()
	code, out := do(t, f.srv, "POST", f.ns+path+"/listKeys", nil)
	if code != 200 {
		t.Fatalf("listKeys = %d %v", code, out)
	}
	return out
}

func sasFor(audience, rule, key string, until time.Time) string {
	sr := url.QueryEscape(audience)
	mac := hmac.New(sha256.New, []byte(key))
	fmt.Fprintf(mac, "%s\n%d", sr, until.Unix())
	return fmt.Sprintf("SharedAccessSignature sr=%s&sig=%s&se=%d&skn=%s", sr, url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil))), until.Unix(), rule)
}

func (f *busFixture) client(t *testing.T) *amqptest.Client {
	return amqptest.Pipe(t, busHost, busHandler{f.az})
}

// root is a client that may do anything.
func (f *busFixture) root(t *testing.T) *amqptest.Client {
	t.Helper()
	c := f.client(t)
	key := str(f.keys(t, "/authorizationRules/"+rootManageRule)["primaryKey"])
	if code, why := c.PutToken("jwt", "sb://"+busHost+"/", sasFor("sb://"+busHost+"/", rootManageRule, key, time.Now().Add(time.Hour))); code != 202 {
		t.Fatalf("put-token = %d %s", code, why)
	}
	return c
}

func sender(t *testing.T, c *amqptest.Client, address string) *amqptest.Link {
	t.Helper()
	l, aerr := c.Sender(address, amqptest.Options{})
	if aerr != nil {
		t.Fatalf("a sender on %s: %v", address, aerr)
	}
	return l
}

func receiver(t *testing.T, c *amqptest.Client, address string, o amqptest.Options) *amqptest.Link {
	t.Helper()
	l, aerr := c.Receiver(address, o)
	if aerr != nil {
		t.Fatalf("a receiver on %s: %v", address, aerr)
	}
	return l
}

func busMessage(body string, props ...any) *amqp.Message {
	m := &amqp.Message{Body: amqp.DataBody([]byte(body))}
	for i := 0; i+1 < len(props); i += 2 {
		m.AppProps = append(m.AppProps, amqp.Pair{Key: props[i], Value: props[i+1]})
	}
	return m
}

func bodies(list []amqptest.Received) string {
	var out []string
	for _, r := range list {
		out = append(out, string(r.Msg.Data()))
	}
	return strings.Join(out, ",")
}

func TestAQueueOverAMQP(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/q1", map[string]any{"maxDeliveryCount": 2, "lockDuration": "PT30S"})
	c := f.root(t)
	tx := sender(t, c, "sb://"+busHost+"/q1")
	if aerr := tx.Send(busMessage("one", "n", int32(1))); aerr != nil {
		t.Fatal(aerr)
	}
	batch := append(amqp.DataBody(busMessage("two").Bytes()), amqp.DataBody(busMessage("three").Bytes())...)
	if aerr := tx.SendRaw(amqp.BatchFormat, batch); aerr != nil {
		t.Fatal(aerr)
	}
	rx := receiver(t, c, "q1", amqptest.Options{})
	got := rx.Receive(3, 5*time.Second)
	if bodies(got) != "one,two,three" || got[0].Msg.AppProps.Get("n") != int32(1) || len(got[0].Tag) != 16 || got[0].Settled ||
		got[2].Msg.MessageAnn.Get("x-opt-sequence-number") != int64(3) || amqp.Text(got[1].Msg.Property(amqp.PropMessageID)) == "" {
		t.Fatalf("received %s %+v", bodies(got), got)
	}
	until := got[0].Msg.MessageAnn.Get("x-opt-locked-until").(time.Time)
	if d := time.Until(until); d < 25*time.Second || d > 31*time.Second {
		t.Errorf("locked for %s, not lockDuration", d)
	}
	for i, code := range []int{0x24, 0x27, 0x25} {
		if aerr := rx.Settle(got[i], code); aerr != nil {
			t.Errorf("settling with 0x%x: %v", code, aerr)
		}
	}
	if again := rx.Receive(1, 5*time.Second); bodies(again) != "two" || again[0].Msg.Header[4] != uint32(1) || rx.Settle(again[0], 0x27) != nil {
		t.Errorf("abandoned: %s", bodies(again))
	}
	_, res := do(t, f.srv, "GET", f.ns+"/queues/q1", nil)
	p := res["properties"].(map[string]any)
	if n := p["countDetails"].(map[string]any); n["activeMessageCount"] != 0.0 || n["deadLetterMessageCount"] != 2.0 || p["messageCount"] != 2.0 || p["sizeInBytes"].(float64) < 10 {
		t.Errorf("counts %v", p)
	}
	dead := receiver(t, c, "q1/$DeadLetterQueue", amqptest.Options{Settled: true})
	if list := dead.Receive(2, 5*time.Second); bodies(list) != "three,two" || !list[0].Settled {
		t.Errorf("dead letters %s", bodies(list))
	}
}

func ask(op string, body amqp.Map) *amqp.Message {
	return &amqp.Message{AppProps: amqp.Map{{Key: "operation", Value: "com.microsoft:" + op}}, Body: amqp.ValueBody(body)}
}

func status(m *amqp.Message) int64 { n, _ := amqp.Int(m.AppProps.Get("statusCode")); return n }

func TestTheManagementNode(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/q1", nil)
	c := f.root(t)
	tx := sender(t, c, "q1")
	_ = tx.Send(busMessage("a"))
	_ = tx.Send(busMessage("b"))
	rx := receiver(t, c, "q1", amqptest.Options{})
	got := rx.Receive(2, 5*time.Second)
	peek := c.Ask("q1/$management", ask("peek-message", amqp.Map{{Key: "from-sequence-number", Value: int64(2)}, {Key: "message-count", Value: int32(10)}}))
	list := amqp.List(peek.Value().(amqp.Map).Get("messages"))
	if status(peek) != 200 || len(list) != 1 {
		t.Fatalf("peek %v %v", peek.AppProps, peek.Value())
	}
	m, _ := amqp.ParseMessage(list[0].(amqp.Map).Get("message").([]byte))
	if string(m.Data()) != "b" || m.MessageAnn.Get("x-opt-locked-until") != nil {
		t.Errorf("peeked %v", m)
	}
	token := func(tag []byte) amqp.UUID { // a .NET Guid's bytes
		return amqp.UUID{tag[3], tag[2], tag[1], tag[0], tag[5], tag[4], tag[7], tag[6], tag[8], tag[9], tag[10], tag[11], tag[12], tag[13], tag[14], tag[15]}
	}
	was := got[0].Msg.MessageAnn.Get("x-opt-locked-until").(time.Time)
	time.Sleep(5 * time.Millisecond)
	renewed := c.Ask("q1/$management", ask("renew-lock", amqp.Map{{Key: "lock-tokens", Value: amqp.Array{token(got[0].Tag)}}}))
	if exp := amqp.List(renewed.Value().(amqp.Map).Get("expirations")); status(renewed) != 200 || !exp[0].(time.Time).After(was) {
		t.Errorf("renewed %v", renewed.Value())
	}
	if e := c.Ask("q1/$management", ask("renew-lock", amqp.Map{{Key: "lock-tokens", Value: amqp.Array{amqp.UUID{1}}}})); status(e) != 410 || e.AppProps.Get("errorCondition") != amqp.Symbol("com.microsoft:message-lock-lost") {
		t.Errorf("a lock nobody holds: %v", e.AppProps)
	}
	// Settled by token, as a client does whose link has gone; and deferred,
	// after which only its number finds it.
	if s := c.Ask("q1/$management", ask("update-disposition", amqp.Map{{Key: "disposition-status", Value: "completed"}, {Key: "lock-tokens", Value: amqp.Array{token(got[0].Tag)}}})); status(s) != 200 {
		t.Errorf("completed by token: %v", s.AppProps)
	}
	if aerr := rx.Settle(got[1], 0x27, nil, true); aerr != nil {
		t.Fatal(aerr)
	}
	if left := rx.Receive(1, 50*time.Millisecond); len(left) != 0 {
		t.Errorf("a deferred message came by itself: %s", bodies(left))
	}
	byNumber := amqp.Map{{Key: "sequence-numbers", Value: amqp.Array{int64(2)}}, {Key: "receiver-settle-mode", Value: uint32(1)}}
	d := c.Ask("q1/$management", ask("receive-by-sequence-number", byNumber))
	one := amqp.List(d.Value().(amqp.Map).Get("messages"))[0].(amqp.Map)
	if e := c.Ask("q1/$management", ask("receive-by-sequence-number", byNumber)); status(e) != 404 {
		t.Errorf("a deferred message locked twice: %v", e.AppProps)
	}
	if s := c.Ask("q1/$management", ask("update-disposition", amqp.Map{{Key: "disposition-status", Value: "suspended"}, {Key: "lock-tokens", Value: amqp.Array{one.Get("lock-token")}}, {Key: "deadletter-reason", Value: "R"}})); status(s) != 200 {
		t.Errorf("dead-lettered by token: %v", s.AppProps)
	}
	// Scheduling and calling it off.
	later := busMessage("later")
	later.MessageAnn = amqp.Map{{Key: amqp.Symbol("x-opt-scheduled-enqueue-time"), Value: time.Now().Add(time.Hour)}}
	sch := c.Ask("q1/$management", ask("schedule-message", amqp.Map{{Key: "messages", Value: []any{amqp.Map{{Key: "message", Value: later.Bytes()}}}}}))
	seqs := amqp.List(sch.Value().(amqp.Map).Get("sequence-numbers"))
	if status(sch) != 200 || len(seqs) != 1 || f.az.busBroker.Counts(f.ns+"/queues/q1", time.Now()).Scheduled != 1 {
		t.Fatalf("scheduled %v", sch.Value())
	}
	cancel := ask("cancel-scheduled-message", amqp.Map{{Key: "sequence-numbers", Value: amqp.Array{seqs[0]}}})
	if s := c.Ask("q1/$management", cancel); status(s) != 200 || f.az.busBroker.Counts(f.ns+"/queues/q1", time.Now()).Scheduled != 0 {
		t.Errorf("cancelled: %v", s.AppProps)
	}
	if e := c.Ask("q1/$management", ask("cancel-scheduled-message", amqp.Map{{Key: "sequence-numbers", Value: amqp.Array{int64(99)}}})); status(e) != 404 {
		t.Errorf("cancelling nothing: %v", e.AppProps)
	}
	_ = tx.Send(busMessage("now")) // number 4, and not scheduled
	if e := c.Ask("q1/$management", ask("cancel-scheduled-message", amqp.Map{{Key: "sequence-numbers", Value: amqp.Array{int64(4)}}})); status(e) != 404 {
		t.Errorf("cancelling a message that has arrived: %v", e.AppProps)
	}
	if e := c.Ask("q1/$management", ask("add-rule", nil)); status(e) != 501 || !strings.Contains(amqp.Text(e.AppProps.Get("statusDescription")), "add-rule") {
		t.Errorf("an operation that is not there: %v", e.AppProps)
	}
}

func TestSessionsOverAMQP(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/qs", map[string]any{"requiresSession": true})
	c := f.root(t)
	tx := sender(t, c, "qs")
	if aerr := tx.Send(busMessage("none")); aerr == nil {
		t.Error("a message without a session was taken")
	}
	for _, s := range []string{"A", "B", "A"} {
		m := busMessage(s)
		m.SetProperty(amqp.PropGroupID, s)
		if aerr := tx.Send(m); aerr != nil {
			t.Fatal(aerr)
		}
	}
	filter := func(v any) amqp.Map { return amqp.Map{{Key: amqp.Symbol("com.microsoft:session-filter"), Value: v}} }
	rx := receiver(t, c, "qs", amqptest.Options{Filter: filter(nil)})
	src := rx.Attached[5].(amqp.Described).Value.([]any)
	ticks, _ := amqp.Int(rx.Attached[13].(amqp.Map).Get("com.microsoft:locked-until-utc"))
	if src[7].(amqp.Map).Get("com.microsoft:session-filter") != "A" || time.Until(time.UnixMilli((ticks-dotNetEpoch)/10000)) < 50*time.Second {
		t.Fatalf("the session: %v until %d", src[7], ticks)
	}
	if got := rx.Receive(5, 200*time.Millisecond); bodies(got) != "A,A" {
		t.Errorf("session A has %s", bodies(got))
	}
	c2 := f.root(t)
	if _, aerr := c2.Receiver("qs", amqptest.Options{Filter: filter("A")}); aerr == nil || aerr.Condition != "com.microsoft:session-cannot-be-locked" {
		t.Errorf("a session somebody has: %v", aerr)
	}
	if s := c.Ask("qs/$management", ask("set-session-state", amqp.Map{{Key: "session-id", Value: "A"}, {Key: "session-state", Value: []byte("st")}})); status(s) != 200 {
		t.Errorf("set state: %v", s.AppProps)
	}
	if s := c.Ask("qs/$management", ask("get-session-state", amqp.Map{{Key: "session-id", Value: "A"}})); string(s.Value().(amqp.Map).Get("session-state").([]byte)) != "st" {
		t.Errorf("get state: %v", s.Value())
	}
	if s := c.Ask("qs/$management", ask("renew-session-lock", amqp.Map{{Key: "session-id", Value: "A"}})); s.Value().(amqp.Map).Get("expiration") == nil {
		t.Errorf("renew: %v", s.Value())
	}
	if s := c.Ask("qs/$management", ask("get-message-sessions", amqp.Map{{Key: "last-updated-time", Value: time.Date(1, 1, 2, 0, 0, 0, 0, time.UTC)}, {Key: "skip", Value: int32(0)}, {Key: "top", Value: int32(10)}})); len(amqp.List(s.Value().(amqp.Map).Get("sessions-ids"))) != 2 {
		t.Errorf("sessions: %v", s.Value())
	}
	rx.Close()
	start := time.Now()
	limit := amqp.Map{{Key: amqp.Symbol("com.microsoft:timeout"), Value: uint32(100)}}
	_ = receiver(t, c2, "qs", amqptest.Options{Filter: filter("A")}) // free now
	_ = receiver(t, c2, "qs", amqptest.Options{Filter: filter(nil), Properties: limit})
	if _, aerr := c2.Receiver("qs", amqptest.Options{Filter: filter(nil), Properties: limit}); aerr == nil || aerr.Condition != "com.microsoft:timeout" || time.Since(start) > 3*time.Second {
		t.Errorf("no session free: %v after %s", aerr, time.Since(start))
	}
}

func TestATopicsRulesDecideWhoHears(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/topics/t1", nil)
	for name, rule := range map[string]map[string]any{
		"every": nil,
		"sql":   {"filterType": "SqlFilter", "sqlFilter": map[string]any{"sqlExpression": "sys.Label = 'x' AND n > 1"}},
		"corr":  {"filterType": "CorrelationFilter", "correlationFilter": map[string]any{"label": "x", "properties": map[string]any{"n": 1}}},
		"none":  {},
	} {
		f.put(t, "/topics/t1/subscriptions/"+name, nil)
		if rule == nil {
			continue
		}
		if code, _ := do(t, f.srv, "DELETE", f.ns+"/topics/t1/subscriptions/"+name+"/rules/$Default", nil); code != 200 {
			t.Fatalf("deleting $Default = %d", code)
		}
		if len(rule) > 0 {
			f.put(t, "/topics/t1/subscriptions/"+name+"/rules/r1", rule)
		}
	}
	c := f.root(t)
	tx := sender(t, c, "t1")
	for i, label := range []string{"x", "x", "y", "y"} {
		m := busMessage(fmt.Sprint(label, i+1), "n", int32(i%3+1))
		m.SetProperty(amqp.PropSubject, label)
		if aerr := tx.Send(m); aerr != nil {
			t.Fatal(aerr)
		}
	}
	for name, want := range map[string]string{"every": "x1,x2,y3,y4", "sql": "x2", "corr": "x1", "none": ""} {
		rx := receiver(t, c, "t1/Subscriptions/"+name, amqptest.Options{Settled: true})
		if got := bodies(rx.Receive(5, 150*time.Millisecond)); got != want {
			t.Errorf("%s heard %q, want %q", name, got, want)
		}
	}
	for address, sends := range map[string]bool{"t1": false, "t1/Subscriptions/every": true, "t1/Subscriptions/nobody": false, "q9": true} {
		var aerr *amqp.Error
		if sends {
			_, aerr = c.Sender(address, amqptest.Options{})
		} else {
			_, aerr = c.Receiver(address, amqptest.Options{})
		}
		if aerr == nil {
			t.Errorf("%s was attached to", address)
		}
	}
	_, res := do(t, f.srv, "GET", f.ns+"/topics/t1", nil)
	if n := res["properties"].(map[string]any)["subscriptionCount"]; n != 4.0 {
		t.Errorf("subscriptionCount %v", n)
	}
	// An update keeps the rules as they are.
	f.put(t, "/topics/t1/subscriptions/sql", map[string]any{"maxDeliveryCount": 4})
	if code, _ := do(t, f.srv, "GET", f.ns+"/topics/t1/subscriptions/sql/rules/$Default", nil); code != 404 {
		t.Errorf("an update brought $Default back: %d", code)
	}
}

func TestWhoMayUseAnEntity(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/q1", nil)
	f.put(t, "/queues/q2", nil)
	f.put(t, "/queues/q1/authorizationRules/reader", map[string]any{"rights": []string{"Listen"}})
	keys := f.keys(t, "/queues/q1/authorizationRules/reader")
	if want := "Endpoint=sb://" + busHost + "/;SharedAccessKeyName=reader;SharedAccessKey=" + str(keys["primaryKey"]) + ";EntityPath=q1"; keys["primaryConnectionString"] != want {
		t.Errorf("connection string %v", keys["primaryConnectionString"])
	}
	good := time.Now().Add(time.Hour)
	q1 := "sb://" + busHost + "/q1"
	c := f.client(t)
	if _, aerr := c.Receiver("q1", amqptest.Options{}); aerr == nil || aerr.Condition != "amqp:unauthorized-access" {
		t.Fatalf("with no token: %v", aerr)
	}
	for why, token := range map[string]string{
		"key":      sasFor(q1, "reader", "nonsense", good),
		"expired":  sasFor(q1, "reader", str(keys["primaryKey"]), time.Now().Add(-time.Second)),
		"entity":   sasFor("sb://"+busHost+"/q2", "reader", str(keys["primaryKey"]), good),
		"wider":    sasFor("sb://"+busHost+"/", "reader", str(keys["primaryKey"]), good),
		"host":     sasFor("sb://other."+MessagingSuffix+"/q1", "reader", str(keys["primaryKey"]), good),
		"nonsense": "SharedAccessSignature sr=x",
		"neither":  "hello",
	} {
		if code, _ := c.PutToken("servicebus.windows.net:sastoken", q1, token); code != 401 {
			t.Errorf("%s: put-token = %d", why, code)
		}
	}
	for _, k := range []string{"primaryKey", "secondaryKey"} {
		c := f.client(t)
		if code, why := c.PutToken("servicebus.windows.net:sastoken", q1, sasFor(q1, "reader", str(keys[k]), good)); code != 202 {
			t.Fatalf("%s: %d %s", k, code, why)
		}
		_ = receiver(t, c, "q1", amqptest.Options{})
		if _, aerr := c.Sender("q1", amqptest.Options{}); aerr == nil {
			t.Error("Listen let it send")
		}
		if _, aerr := c.Receiver("q2", amqptest.Options{}); aerr == nil {
			t.Error("a token for q1 opened q2")
		}
		if e := c.Ask("q1/$management", ask("schedule-message", nil)); status(e) != 401 {
			t.Errorf("Listen let it schedule: %v", e.AppProps)
		}
	}
	// A regenerated key ends the old one, and only that one.
	if code, out := do(t, f.srv, "POST", f.ns+"/queues/q1/authorizationRules/reader/regenerateKeys", map[string]any{"keyType": "PrimaryKey"}); code != 200 || out["primaryKey"] == keys["primaryKey"] || out["secondaryKey"] != keys["secondaryKey"] {
		t.Errorf("regenerated: %d %v", code, out)
	}
	if code, _ := c.PutToken("jwt", q1, sasFor(q1, "reader", str(keys["primaryKey"]), good)); code != 401 {
		t.Errorf("the old key still works: %d", code)
	}
	// A token that ends takes its links with it, unless there is a newer one.
	short := func(c *amqptest.Client, d time.Duration) {
		c.PutToken("jwt", q1, sasFor(q1, "reader", str(keys["secondaryKey"]), time.Now().Add(d)))
	}
	c, c2 := f.client(t), f.client(t)
	short(c, 1500*time.Millisecond)
	short(c2, 1500*time.Millisecond)
	a, b := receiver(t, c, "q1", amqptest.Options{}), receiver(t, c2, "q1", amqptest.Options{})
	short(c2, time.Hour)
	if aerr := a.Ended(5 * time.Second); aerr == nil || !strings.Contains(aerr.Description, "expired") {
		t.Errorf("after the token ended: %v", aerr)
	}
	if aerr := b.Ended(100 * time.Millisecond); aerr != nil {
		t.Errorf("with a renewed token: %v", aerr)
	}
	// disableLocalAuth leaves Microsoft Entra only.
	mustPut(t, f.srv, f.ns, map[string]any{"location": "eastus", "properties": map[string]any{"disableLocalAuth": true}})
	if code, _ := c2.PutToken("jwt", q1, sasFor(q1, "reader", str(keys["secondaryKey"]), good)); code != 401 {
		t.Errorf("disableLocalAuth: %d", code)
	}
}

func entraToken(aud, oid string, until time.Time) string {
	part := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	return part(map[string]any{"alg": "none"}) + "." + part(map[string]any{"aud": aud, "oid": oid, "exp": until.Unix()}) + ".x"
}

func TestEntraRolesOnServiceBus(t *testing.T) {
	f := newBusFixture(t, func(c *Config) { c.EnforceIAM = true })
	f.put(t, "/queues/q1", nil)
	const who = "11111111-2222-3333-4444-555555555555"
	try := func() (send, listen *amqp.Error) {
		c := f.client(t)
		if code, why := c.PutToken("jwt", "sb://"+busHost+"/q1", entraToken(serviceBusAud, who, time.Now().Add(time.Hour))); code != 202 {
			t.Fatalf("%d %s", code, why)
		}
		_, send = c.Sender("q1", amqptest.Options{})
		_, listen = c.Receiver("q1", amqptest.Options{})
		return
	}
	if s, l := try(); s == nil || l == nil || !strings.Contains(s.Description, sbSend.action) {
		t.Fatalf("with no role: %v, %v", s, l)
	}
	assign(t, f.srv, f.ns+"/queues/q1", "69a216fc-b8fb-44d8-bc22-1f3c2cd27a39", who) // Azure Service Bus Data Sender
	if s, l := try(); s != nil || l == nil {
		t.Errorf("a sender: %v, %v", s, l)
	}
	c := f.client(t)
	if code, why := c.PutToken("jwt", "sb://"+busHost+"/q1", entraToken("https://storage.azure.com", who, time.Now().Add(time.Hour))); code != 401 || !strings.Contains(why, "audience") {
		t.Errorf("a token for something else: %d %s", code, why)
	}
}

func TestTheNamespacesFirewall(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/q1", nil)
	_, set := do(t, f.srv, "GET", f.ns+"/networkRuleSets/default", nil)
	if p := set["properties"].(map[string]any); p["defaultAction"] != "Allow" || p["ipRules"] == nil {
		t.Fatalf("a namespace nobody closed: %v", set)
	}
	c := f.root(t)
	_ = receiver(t, c, "q1", amqptest.Options{})
	for _, one := range []struct {
		rules []any
		open  bool
	}{{nil, false}, {[]any{map[string]any{"ipMask": "10.0.0.0/8"}}, false}, {[]any{map[string]any{"ipMask": "127.0.0.1"}}, true}} {
		f.put(t, "/networkRuleSets/default", map[string]any{"defaultAction": "Deny", "ipRules": one.rules})
		if _, aerr := c.Receiver("q1", amqptest.Options{}); (aerr == nil) != one.open {
			t.Errorf("rules %v: %v", one.rules, aerr)
		}
	}
}

func TestWhatServiceBusRefuses(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/q1", map[string]any{"requiresSession": false})
	f.put(t, "/topics/t1", nil)
	f.put(t, "/topics/t1/subscriptions/s1", nil)
	basic := f.rg + "/providers/Microsoft.ServiceBus/namespaces/nsbasic1"
	mustPut(t, f.srv, basic, map[string]any{"location": "eastus", "sku": map[string]any{"name": "Basic"}})
	pr := func(p map[string]any) map[string]any { return map[string]any{"properties": p} }
	for _, c := range []struct {
		path string
		body map[string]any
		want string
	}{
		{f.ns + "/queues/q2", pr(map[string]any{"forwardTo": "q1"}), "forwardTo"},
		{f.ns + "/queues/q2", pr(map[string]any{"forwardDeadLetteredMessagesTo": "q1"}), "forwardDeadLettered"},
		{f.ns + "/queues/q2", pr(map[string]any{"autoDeleteOnIdle": "PT10M"}), "autoDeleteOnIdle"},
		{f.ns + "/queues/q2", pr(map[string]any{"enablePartitioning": true}), "enablePartitioning"},
		{f.ns + "/queues/q2", pr(map[string]any{"lockDuration": "PT6M"}), "lockDuration"},
		{f.ns + "/queues/q2", pr(map[string]any{"maxDeliveryCount": 0}), "maxDeliveryCount"},
		{f.ns + "/queues/q2", pr(map[string]any{"maxMessageSizeInKilobytes": 1024}), "Premium"},
		{f.ns + "/queues/q2", pr(map[string]any{"status": "Sleeping"}), "status"},
		{f.ns + "/queues/q1", pr(map[string]any{"requiresSession": true}), "cannot be changed"},
		{f.ns + "/queues/-q", pr(nil), "valid queue name"},
		{f.ns + "/queues/t1", pr(nil), "taken by the topic"},
		{f.ns + "/topics/q1", pr(nil), "taken by the queue"},
		{basic + "/topics/t1", pr(nil), "Basic"},
		{f.ns + "/topics/t1/subscriptions/s1/rules/r", pr(map[string]any{"sqlFilter": map[string]any{"sqlExpression": "a + 1 = 2"}}), "SQL filter"},
		{f.ns + "/topics/t1/subscriptions/s1/rules/r", pr(map[string]any{"action": map[string]any{"sqlExpression": "SET a = 1"}}), "action"},
		{f.ns + "/topics/t1/subscriptions/s1/rules/r", pr(map[string]any{"filterType": "CorrelationFilter"}), "correlation"},
		{f.ns + "/authorizationRules/r", pr(map[string]any{"rights": []string{"Manage"}}), "Manage"},
		{f.ns + "/disasterRecoveryConfigs/d", pr(nil), "disasterRecoveryConfigs"},
		{f.ns + "/privateEndpointConnections/d", pr(nil), "private endpoints"},
		{f.ns + "/networkRuleSets/default", pr(map[string]any{"virtualNetworkRules": []any{map[string]any{}}}), "virtualNetworkRules"},
		{f.rg + "/providers/Microsoft.ServiceBus/namespaces/abc", map[string]any{"location": "eastus"}, "valid namespace name"},
		{f.rg + "/providers/Microsoft.ServiceBus/namespaces/nsfree1", map[string]any{"location": "eastus", "sku": map[string]any{"name": "Gold"}}, "sku.name"},
		{f.rg + "/providers/Microsoft.ServiceBus/namespaces/nsfree1", map[string]any{"location": "eastus", "properties": map[string]any{"encryption": map[string]any{}}}, "encryption"},
	} {
		if code, out := do(t, f.srv, "PUT", c.path, c.body); code != 400 || !strings.Contains(message(out), c.want) {
			t.Errorf("%s %v = %d %s, want %q", c.path[len(f.rg):], c.body["properties"], code, message(out), c.want)
		}
	}
	other := sub + "/resourceGroups/rg-other"
	mustPut(t, f.srv, other, map[string]any{"location": "eastus"})
	if code, out := do(t, f.srv, "PUT", other+"/providers/Microsoft.ServiceBus/namespaces/NSBUS1", map[string]any{"location": "eastus"}); code != 409 {
		t.Errorf("a name taken: %d %v", code, out)
	}
	for name, want := range map[string]any{"nsbus1": false, "nsfree1": true, "x": false} {
		if _, out := do(t, f.srv, "POST", sub+"/providers/Microsoft.ServiceBus/CheckNameAvailability", map[string]any{"name": name}); out["nameAvailable"] != want {
			t.Errorf("%s: %v", name, out)
		}
	}
	f.put(t, "/queues/q1", map[string]any{"status": "SendDisabled"})
	c := f.root(t)
	if _, aerr := c.Sender("q1", amqptest.Options{}); aerr == nil || aerr.Condition != "com.microsoft:entity-disabled" {
		t.Errorf("a disabled queue: %v", aerr)
	}
	_ = receiver(t, c, "q1", amqptest.Options{})
}

func TestThePortIsOpenWhileItIsNeeded(t *testing.T) {
	certs, err := core.EnsureCerts(t.TempDir(), DNSNames()...)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := certs.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	held, _ := net.Listen("tcp", ":0")
	port := held.Addr().(*net.TCPAddr).Port
	srv, _ := newTestServerWith(t, func(c *Config) { c.AMQPPort = port })
	az := serverOf(t, srv)
	az.SetTLS(cfg)
	defer az.amqpLn.close()
	rg := sub + "/resourceGroups/rg-bus"
	mustPut(t, srv, rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ServiceBus/namespaces/nsbus1"
	code, out := do(t, srv, "PUT", id, map[string]any{"location": "eastus"})
	if code != 409 || !strings.Contains(message(out), fmt.Sprint(port)) || !strings.Contains(message(out), "--azure-amqp-port") || az.store.Exists(id) {
		t.Fatalf("a port that is taken: %d %v", code, out)
	}
	held.Close()
	mustPut(t, srv, id, map[string]any{"location": "eastus"})
	mustPut(t, srv, id+"/queues/q1", map[string]any{})
	_, keys := do(t, srv, "POST", id+"/authorizationRules/"+rootManageRule+"/listKeys", nil)
	if !strings.Contains(str(keys["primaryConnectionString"]), fmt.Sprintf("sb://%s:%d/", busHost, port)) {
		t.Errorf("another port is not in the connection string: %v", keys["primaryConnectionString"])
	}
	dialled, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port), &tls.Config{ServerName: busHost, InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := dialled.ConnectionState().PeerCertificates[0].VerifyHostname(busHost); err != nil {
		t.Error(err)
	}
	c := amqptest.Dial(t, dialled, "PLAIN", []byte("\x00"+rootManageRule+"\x00"+str(keys["primaryKey"])))
	if aerr := sender(t, c, "q1").Send(busMessage("hi")); aerr != nil {
		t.Error(aerr)
	}
	do(t, srv, "DELETE", id, nil)
	for i := 0; ; i++ {
		again, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err == nil {
			again.Close()
			break
		}
		if i > 200 {
			t.Fatal("the port is still held after the last namespace went")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMessagesSurviveARestart(t *testing.T) {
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
	f := busFixtureOn(t, srv, "Microsoft.ServiceBus")
	f.put(t, "/queues/q1", nil)
	f.put(t, "/topics/t1", nil)
	f.put(t, "/topics/t1/subscriptions/s1", nil)
	c := f.root(t)
	_ = sender(t, c, "q1").Send(busMessage("a"))
	_ = sender(t, c, "t1").Send(busMessage("b"))
	keys := f.keys(t, "/authorizationRules/"+rootManageRule)
	was.closeMessaging() // Windows will not delete a file that is still open
	az, srv2 := open()
	f = &busFixture{srv: srv2, az: az, rg: f.rg, ns: f.ns}
	if f.keys(t, "/authorizationRules/"+rootManageRule)["primaryKey"] != keys["primaryKey"] {
		t.Error("the key changed")
	}
	c = f.root(t)
	for address, want := range map[string]string{"q1": "a", "t1/Subscriptions/s1": "b"} {
		if got := bodies(receiver(t, c, address, amqptest.Options{Settled: true}).Receive(1, 5*time.Second)); got != want {
			t.Errorf("%s has %q", address, got)
		}
	}
	// A deleted topic takes its subscriptions' messages.
	_ = sender(t, c, "t1").Send(busMessage("c"))
	do(t, srv2, "DELETE", f.ns+"/topics/t1", nil)
	f.put(t, "/topics/t1", nil)
	f.put(t, "/topics/t1/subscriptions/s1", nil)
	if n := az.busBroker.Counts(f.ns+"/topics/t1/subscriptions/s1", time.Now()).Active; n != 0 {
		t.Errorf("%d messages outlived their topic", n)
	}
}

// EVENT GRID into Service Bus: one message per event, with the properties the
// subscription maps (handler-service-bus.md).
func TestEventsArriveInAQueueAndATopic(t *testing.T) {
	f := newEventGridFixture(t)
	b := busFixtureOn(t, f.srv, "Microsoft.ServiceBus")
	b.put(t, "/queues/q1", nil)
	b.put(t, "/topics/t1", nil)
	b.put(t, "/topics/t1/subscriptions/s1", nil)
	mapping := func(name, typ, value string) map[string]any {
		p := map[string]any{"value": value, "isSecret": false}
		if typ == "Dynamic" {
			p = map[string]any{"sourceField": value}
		}
		return map[string]any{"name": name, "type": typ, "properties": p}
	}
	dest := func(kind, path string, maps ...any) map[string]any {
		return map[string]any{"destination": map[string]any{"endpointType": kind, "properties": map[string]any{"resourceId": b.ns + path, "deliveryAttributeMappings": maps}}}
	}
	f.subscribe(t, f.scoped("toqueue"), dest("ServiceBusQueue", "/queues/q1", mapping("Label", "Dynamic", "eventType"), mapping("SessionId", "Static", "s"),
		mapping("CorrelationId", "Dynamic", "subject"), mapping("PartitionKey", "Static", "p"), mapping("team", "Static", "blue")))
	f.subscribe(t, f.scoped("totopic"), dest("ServiceBusTopic", "/topics/t1"))
	f.setSecret(t, "db", `{"value":"x"}`)
	f.az.sweepEventGrid(time.Now())
	c := b.root(t)
	got := receiver(t, c, "q1", amqptest.Options{Settled: true}).Receive(1, 5*time.Second)
	if len(got) != 1 {
		t.Fatal("nothing in the queue")
	}
	m := got[0].Msg
	var ev map[string]any
	if json.Unmarshal(m.Data(), &ev) != nil || ev["subject"] != "db" {
		t.Fatalf("the body: %s", m.Data())
	}
	if m.Property(amqp.PropSubject) != "Microsoft.KeyVault.SecretNewVersionCreated" || m.Property(amqp.PropGroupID) != "s" || m.Property(amqp.PropCorrelationID) != "db" ||
		m.Property(amqp.PropMessageID) != ev["id"] || m.MessageAnn.Get("x-opt-partition-key") != "p" || m.AppProps.Get("team") != "blue" ||
		m.AppProps.Get("aeg-subscription-name") != "TOQUEUE" || m.AppProps.Get("aeg-output-event-id") != ev["id"] || m.AppProps.Get("Label") != nil {
		t.Errorf("properties %v, %v", m.Properties, m.AppProps)
	}
	if n := len(receiver(t, c, "t1/Subscriptions/s1", amqptest.Options{Settled: true}).Receive(1, 5*time.Second)); n != 1 {
		t.Error("nothing at the topic")
	}
	for want, p := range map[string]map[string]any{
		"must be a Service Bus queue": dest("ServiceBusQueue", "/topics/t1"),
		"must be a Service Bus topic": dest("ServiceBusTopic", "/topics/none"),
		"only be a Dynamic":           dest("ServiceBusQueue", "/queues/q1", mapping("MessageId", "Static", "1")),
		"Only one of":                 dest("ServiceBusQueue", "/queues/q1", mapping("MessageId", "Dynamic", "id"), mapping("SessionId", "Static", "1")),
	} {
		if code, out := do(t, f.srv, "PUT", f.scoped("bad"), map[string]any{"properties": p}); code != 400 || !strings.Contains(message(out), want) {
			t.Errorf("%s: %d %s", want, code, message(out))
		}
	}
	// What cannot be put there is tried again, or dead-lettered.
	attempt := func() egOutcome {
		res, _ := f.az.store.Get(f.scoped("toqueue"))
		sub, _ := f.az.parseSubscription(res)
		return f.az.attempt(sub, &egPending{Event: []byte(`{"id":"1"}`), EventType: "x"})
	}
	b.put(t, "/queues/q1", map[string]any{"status": "Disabled"})
	if o := attempt(); o.ok || !o.retry {
		t.Errorf("a disabled queue: %+v", o)
	}
	b.put(t, "/queues/q1", nil)
	b.put(t, "/networkRuleSets/default", map[string]any{"defaultAction": "Deny"})
	if o := attempt(); o.ok || o.name != "Forbidden" {
		t.Errorf("a closed network: %+v", o)
	}
	do(t, f.srv, "DELETE", b.ns+"/queues/q1", nil)
	b.put(t, "/networkRuleSets/default", nil)
	if o := attempt(); !o.retry || o.name != "NotFound" {
		t.Errorf("a queue that is gone: %+v", o)
	}
}
