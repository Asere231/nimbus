package azure

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/amqp/amqptest"
	"github.com/Asere231/nimbus/internal/core"
)

// What an attached client may do follows what has changed since it attached:
// its token, the entity's status, who holds a session.

func TestAManagementLinkIsHeldToItsToken(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/q1", nil)
	f.put(t, "/topics/t1", nil)
	key := str(f.keys(t, "/authorizationRules/"+rootManageRule)["primaryKey"])
	c := f.client(t)
	prove := func(d time.Duration) {
		t.Helper()
		if code, why := c.PutToken("jwt", "sb://"+busHost+"/", sasFor("sb://"+busHost+"/", rootManageRule, key, time.Now().Add(d))); code != 202 {
			t.Fatalf("put-token = %d %s", code, why)
		}
	}
	prove(1500 * time.Millisecond)
	type node struct {
		in, out *amqptest.Link
		op      *amqp.Message
	}
	nodes := map[string]node{}
	for address, op := range map[string]*amqp.Message{"q1/$management": ask("peek-message", amqp.Map{{Key: "message-count", Value: int32(1)}}), "t1/$management": ask("schedule-message", nil)} {
		nodes[address] = node{receiver(t, c, address, amqptest.Options{Address: "r-" + address}), sender(t, c, address), op}
	}
	try := func(want ...int64) {
		t.Helper()
		for address, n := range nodes {
			n.op.SetProperty(amqp.PropMessageID, "x")
			n.op.SetProperty(amqp.PropReplyTo, "r-"+address)
			if aerr := n.out.Send(n.op); aerr != nil {
				t.Fatal(aerr)
			}
			got := n.in.Receive(1, 5*time.Second)
			if len(got) != 1 {
				t.Fatalf("no reply from %s", address)
			}
			if s := status(got[0].Msg); s != want[0] && s != want[len(want)-1] {
				t.Errorf("%s answered %v, want %v", address, got[0].Msg.AppProps, want)
			}
		}
	}
	try(200, 204)
	time.Sleep(1600 * time.Millisecond)
	try(401)
	prove(time.Hour)
	try(200, 204)
}

func TestDisablingAnEntityReachesWhoIsAttached(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/q1", nil)
	f.put(t, "/queues/qs", map[string]any{"requiresSession": true})
	f.put(t, "/topics/t1", nil)
	f.put(t, "/topics/t1/subscriptions/s1", nil)
	c := f.root(t)
	if aerr := sender(t, c, "q1").Send(busMessage("a")); aerr != nil {
		t.Fatal(aerr)
	}
	waiting := map[string]*amqptest.Link{}
	for _, address := range []string{"q1", "q1/$DeadLetterQueue", "t1/Subscriptions/s1"} {
		waiting[address] = receiver(t, c, address, amqptest.Options{})
	}
	held := waiting["q1"].Receive(1, 5*time.Second)
	if len(held) != 1 {
		t.Fatal("nothing received")
	}
	ended := make(chan *amqp.Error, len(waiting)+1)
	for _, l := range waiting {
		go func() { l.Receive(1, 5*time.Second); ended <- l.Ended(0) }()
	}
	go func() {
		_, aerr := f.root(t).Receiver("qs", amqptest.Options{Filter: amqp.Map{{Key: amqp.Symbol("com.microsoft:session-filter")}},
			Properties: amqp.Map{{Key: amqp.Symbol("com.microsoft:timeout"), Value: uint32(5000)}}})
		ended <- aerr
	}()
	time.Sleep(100 * time.Millisecond) // until they wait
	f.put(t, "/queues/q1", map[string]any{"status": "Disabled"})
	f.put(t, "/queues/qs", map[string]any{"requiresSession": true, "status": "ReceiveDisabled"})
	f.put(t, "/topics/t1/subscriptions/s1", map[string]any{"status": "ReceiveDisabled"})
	for i := 0; i < cap(ended); i++ {
		if aerr := <-ended; aerr == nil || aerr.Condition != "com.microsoft:entity-disabled" {
			t.Errorf("one that waited heard %v", aerr)
		}
	}
	token := tokenOf(held[0].Tag)
	for op, body := range map[string]amqp.Map{
		"schedule-message":           {{Key: "messages", Value: []any{amqp.Map{{Key: "message", Value: busMessage("b").Bytes()}}}}},
		"receive-by-sequence-number": {{Key: "sequence-numbers", Value: amqp.Array{int64(1)}}},
		"peek-message":               {{Key: "message-count", Value: int32(1)}},
		"get-message-sessions":       nil,
	} {
		if e := c.Ask("q1/$management", ask(op, body)); e.AppProps.Get("errorCondition") != amqp.Symbol("com.microsoft:entity-disabled") {
			t.Errorf("%s: %v", op, e.AppProps)
		}
	}
	// What was received before can still be finished with.
	if e := c.Ask("q1/$management", ask("update-disposition", amqp.Map{{Key: "disposition-status", Value: "completed"}, {Key: "lock-tokens", Value: amqp.Array{token}}})); status(e) != 200 {
		t.Errorf("completing: %v", e.AppProps)
	}
	f.put(t, "/queues/q1", map[string]any{"status": "ReceiveDisabled"})
	if e := c.Ask("q1/$management", ask("schedule-message", amqp.Map{{Key: "messages", Value: []any{amqp.Map{{Key: "message", Value: busMessage("b").Bytes()}}}}})); status(e) != 200 {
		t.Errorf("sending to one that only does not give: %v", e.AppProps)
	}
}

// tokenOf is a delivery tag, a .NET Guid's bytes, as the lock token it is.
func tokenOf(tag []byte) amqp.UUID {
	return amqp.UUID{tag[3], tag[2], tag[1], tag[0], tag[5], tag[4], tag[7], tag[6], tag[8], tag[9], tag[10], tag[11], tag[12], tag[13], tag[14], tag[15]}
}

func TestDisablingAHubReachesItsReaders(t *testing.T) {
	f := newHubFixture(t, nil)
	f.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 1})
	r := receiver(t, f.root(t), "h1/ConsumerGroups/$Default/Partitions/0", amqptest.Options{})
	ended := make(chan *amqp.Error, 1)
	go func() { r.Receive(1, 5*time.Second); ended <- r.Ended(0) }()
	time.Sleep(50 * time.Millisecond)
	f.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 1, "status": "SendDisabled"})
	time.Sleep(50 * time.Millisecond)
	select {
	case aerr := <-ended:
		t.Fatalf("a hub that takes nothing more still gives: %v", aerr)
	default:
	}
	f.put(t, "/eventhubs/h1", map[string]any{"partitionCount": 1, "status": "Disabled"})
	if aerr := <-ended; aerr == nil || aerr.Condition != "com.microsoft:entity-disabled" {
		t.Errorf("its reader heard %v", aerr)
	}
}

func TestOnlyTheHolderOfASessionMayChangeIt(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/q1", nil)
	f.put(t, "/queues/qs", map[string]any{"requiresSession": true})
	c := f.root(t)
	named := amqptest.Options{Filter: amqp.Map{{Key: amqp.Symbol("com.microsoft:session-filter"), Value: "A"}}}
	first := receiver(t, c, "qs", named)
	was := amqp.Text(first.Attached[0])
	first.Close()
	c2 := f.root(t)
	_ = receiver(t, c2, "q1", amqptest.Options{}) // so that the next link has another name
	now := amqp.Text(receiver(t, c2, "qs", named).Attached[0])
	if was == now {
		t.Fatalf("both links are called %s", was)
	}
	try := func(op, link string) *amqp.Message {
		m := ask(op, amqp.Map{{Key: "session-id", Value: "A"}, {Key: "session-state", Value: []byte(link)}})
		if link != "" {
			m.AppProps = m.AppProps.Set("associated-link-name", link)
		}
		return c.Ask("qs/$management", m)
	}
	for _, op := range []string{"set-session-state", "get-session-state", "renew-session-lock"} {
		if e := try(op, was); status(e) != 410 || e.AppProps.Get("errorCondition") != amqp.Symbol("com.microsoft:session-lock-lost") {
			t.Errorf("%s by the one before: %v", op, e.AppProps)
		}
		if e := try(op, now); status(e) != 200 {
			t.Errorf("%s by the holder: %v", op, e.AppProps)
		}
	}
	if e := try("get-session-state", now); string(e.Value().(amqp.Map).Get("session-state").([]byte)) != now {
		t.Errorf("the state is %v", e.Value())
	}
	if e := try("renew-session-lock", ""); status(e) != 200 { // a client need not say
		t.Errorf("without a name: %v", e.AppProps)
	}
}

func TestAFullSubscriptionRefusesTheMessage(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/topics/t1", map[string]any{"maxSizeInMegabytes": 1, "requiresDuplicateDetection": true})
	f.put(t, "/topics/t1/subscriptions/s1", nil)
	f.put(t, "/topics/t1/subscriptions/s2", nil)
	c := f.root(t)
	tx := sender(t, c, "t1")
	big := func(id string) *amqp.Message {
		m := busMessage(strings.Repeat("x", 200000))
		m.SetProperty(amqp.PropMessageID, id)
		return m
	}
	for _, id := range []string{"1", "2", "3", "4", "5"} {
		if aerr := tx.Send(big(id)); aerr != nil {
			t.Fatal(aerr)
		}
	}
	empty := func(name string) {
		t.Helper()
		if n := len(receiver(t, c, "t1/Subscriptions/"+name, amqptest.Options{Settled: true}).Receive(5, 10*time.Second)); n != 5 {
			t.Fatalf("%s gave %d", name, n)
		}
	}
	count := func(name string) int {
		return f.az.busBroker.Counts(f.ns+"/topics/t1/subscriptions/"+name, time.Now()).Active
	}
	empty("s1")
	if aerr := tx.Send(big("6")); aerr == nil || aerr.Condition != "amqp:resource-limit-exceeded" {
		t.Errorf("with one subscription full: %v", aerr)
	}
	if count("s1") != 0 {
		t.Error("a message that was refused reached the other subscription")
	}
	empty("s2")
	if aerr := tx.Send(big("6")); aerr != nil { // and is no duplicate of itself
		t.Fatal(aerr)
	}
	if count("s1") != 1 || count("s2") != 1 {
		t.Errorf("sent again: %d and %d", count("s1"), count("s2"))
	}
	if aerr := tx.Send(big("6")); aerr != nil || count("s1") != 1 {
		t.Errorf("a duplicate: %v, %d", aerr, count("s1"))
	}
}

func TestAMessageWithoutASessionIsLeftOutAlone(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/topics/t1", nil)
	f.put(t, "/topics/t1/subscriptions/plain", nil)
	f.put(t, "/topics/t1/subscriptions/inorder", map[string]any{"requiresSession": true})
	c := f.root(t)
	in := func(body, session string) []byte {
		m := busMessage(body)
		if session != "" {
			m.SetProperty(amqp.PropGroupID, session)
		}
		return m.Bytes()
	}
	batch := append(append(amqp.DataBody(in("a", "S")), amqp.DataBody(in("b", ""))...), amqp.DataBody(in("c", "S"))...)
	if aerr := sender(t, c, "t1").SendRaw(amqp.BatchFormat, batch); aerr != nil {
		t.Fatal(aerr)
	}
	if got := bodies(receiver(t, c, "t1/Subscriptions/plain", amqptest.Options{Settled: true}).Receive(3, 5*time.Second)); got != "a,b,c" {
		t.Errorf("plain has %s", got)
	}
	session := amqptest.Options{Settled: true, Filter: amqp.Map{{Key: amqp.Symbol("com.microsoft:session-filter"), Value: "S"}}}
	if got := bodies(receiver(t, c, "t1/Subscriptions/inorder", session).Receive(3, 500*time.Millisecond)); got != "a,c" {
		t.Errorf("inorder has %s", got)
	}
	noted := false
	for _, e := range f.az.bus.RecentEvents(200) {
		noted = noted || strings.Contains(e.Note, "SessionId") && strings.Contains(e.Path, "inorder")
	}
	if !noted {
		t.Error("the activity feed does not say that a message was left out")
	}
}

func TestARuleNamesPropertiesThatExist(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/topics/t1", nil)
	f.put(t, "/topics/t1/subscriptions/s1", nil)
	rule := f.ns + "/topics/t1/subscriptions/s1/rules/r"
	for expr, want := range map[string]string{
		"sys.EnqueuedTimeUtc > '2026'": "EnqueuedTimeUtc", "sys.Lable = 'x'": "Lable", "sys.[Nothing] IS NULL": "Nothing", "a = 1 OR EXISTS(sys.x)": "sys.x",
		"sys.label = 'x' AND sys.[MessageId] = 'a' AND user.Lable = 'x' AND Lable = 1": "",
	} {
		code, out := do(t, f.srv, "PUT", rule, map[string]any{"properties": map[string]any{"sqlFilter": map[string]any{"sqlExpression": expr}}})
		if want == "" && code != 200 || want != "" && (code != 400 || !strings.Contains(message(out), want)) {
			t.Errorf("%s = %d %s", expr, code, message(out))
		}
	}
	for field, want := range map[string]int{"label": 200, "Label": 200, "subject": 400, "lable": 400} {
		if code, out := do(t, f.srv, "PUT", rule, map[string]any{"properties": map[string]any{"filterType": "CorrelationFilter", "correlationFilter": map[string]any{field: "x"}}}); code != want {
			t.Errorf("a correlation filter on %s = %d %s", field, code, message(out))
		}
	}
	// A delimited name keeps its scope: sys.[Label] is not a property Label.
	do(t, f.srv, "DELETE", f.ns+"/topics/t1/subscriptions/s1/rules/$Default", nil)
	f.put(t, "/topics/t1/subscriptions/s1/rules/r", map[string]any{"sqlFilter": map[string]any{"sqlExpression": "sys.[Label] = 'x' AND user.[Label] = 'y'"}})
	c := f.root(t)
	m := busMessage("hit", "Label", "y")
	m.SetProperty(amqp.PropSubject, "x")
	tx := sender(t, c, "t1")
	_ = tx.Send(m)
	_ = tx.Send(busMessage("miss", "Label", "x"))
	if got := bodies(receiver(t, c, "t1/Subscriptions/s1", amqptest.Options{Settled: true}).Receive(2, 200*time.Millisecond)); got != "hit" {
		t.Errorf("heard %q", got)
	}
}

// A Nimbus that stops between dropping an entity and dropping its messages
// leaves a file for an entity that is gone, which must not fill the next one
// of its name.
func TestWhatADeletedEntityHeldDoesNotComeBack(t *testing.T) {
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
	az, srv := open()
	bus := busFixtureOn(t, srv, "Microsoft.ServiceBus")
	bus.put(t, "/queues/q1", nil)
	bus.put(t, "/queues/kept", nil)
	c := bus.root(t)
	for _, q := range []string{"q1", "kept"} {
		_ = sender(t, c, q).Send(busMessage("old"))
		_ = sender(t, c, q).Send(busMessage("dead"))
		rx := receiver(t, c, q, amqptest.Options{})
		if got := rx.Receive(2, 5*time.Second); len(got) != 2 || rx.Settle(got[1], 0x25) != nil || rx.Settle(got[0], 0x26) != nil {
			t.Fatal("not dead-lettered")
		}
	}
	hub := bus.rg + "/providers/Microsoft.EventHub/namespaces/nshub1"
	mustPut(t, srv, hub, map[string]any{"location": "eastus"})
	one := map[string]any{"properties": map[string]any{"partitionCount": 1}}
	for _, h := range []string{"h1", "kept"} {
		do(t, srv, "PUT", hub+"/eventhubs/"+h, one)
		if aerr := az.hubs.Send(hub+"/eventhubs/"+h, 0, "", []*amqp.Message{busMessage("old")}); aerr != nil {
			t.Fatal(aerr)
		}
	}
	grid := bus.rg + "/providers/Microsoft.EventGrid/namespaces/nsgrid1"
	mustPut(t, srv, grid, map[string]any{"location": "eastus", "properties": map[string]any{}})
	mustPut(t, srv, grid+"/topics/orders", map[string]any{"properties": map[string]any{}})
	subs := map[string]any{"properties": map[string]any{"deliveryConfiguration": map[string]any{"deliveryMode": "Queue", "queue": map[string]any{}}}}
	for _, s := range []string{"sub1", "kept"} {
		mustPut(t, srv, grid+"/topics/orders/eventSubscriptions/"+s, subs)
		az.egQueues.add(grid+"/topics/orders/eventSubscriptions/"+s, []egPublished{{[]byte(cloudEvent("old")), "t"}}, time.Now())
	}
	mustPut(t, srv, grid+"x", map[string]any{"location": "eastus", "properties": map[string]any{}})
	broker := func(id string) string { return filepath.Join(dir, "mqtt", digestOf(id)+".log") }
	_ = os.MkdirAll(filepath.Join(dir, "mqtt"), 0o755)
	for _, f := range []string{broker(grid), broker(grid + "x"), filepath.Join(dir, "mqtt", "notes.log")} {
		if err := os.WriteFile(f, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gone := []string{bus.ns + "/queues/q1", hub + "/eventhubs/h1", grid + "/topics/orders/eventSubscriptions/sub1"}
	for _, id := range gone {
		az.store.Delete(id) // and the hook that follows is never reached
	}

	az.store.Delete(grid + "x")

	az.closeMessaging() // Windows will not delete a file that is still open
	az, srv = open()
	for f, want := range map[string]bool{broker(grid): true, broker(grid + "x"): false, filepath.Join(dir, "mqtt", "notes.log"): true} {
		if _, err := os.Stat(f); (err == nil) != want {
			t.Errorf("%s: %v", filepath.Base(f), err)
		}
	}
	for _, id := range gone {
		body := map[string]any{"properties": map[string]any{}}
		if strings.Contains(id, "eventhubs") {
			body = one
		} else if strings.Contains(id, "eventSubscriptions") {
			body = subs
		}
		mustPut(t, srv, id, body)
	}
	now := time.Now()
	hubHolds := func(id string) int64 { i, _ := az.hubs.Partition(id, 0); return i.Last + 1 }
	if n := az.busBroker.Counts(gone[0], now); n.Active+n.DeadLetter != 0 {
		t.Errorf("a new queue holds %+v", n)
	}
	if n := hubHolds(gone[1]); n != 0 {
		t.Errorf("a new hub holds %d", n)
	}
	if n := az.egQueues.count(gone[2]); n != 0 {
		t.Errorf("a new subscription holds %d", n)
	}
	if n := az.busBroker.Counts(bus.ns+"/queues/kept", now); n.Active != 1 || n.DeadLetter != 1 || hubHolds(hub+"/eventhubs/kept") != 1 || az.egQueues.count(grid+"/topics/orders/eventSubscriptions/kept") != 1 {
		t.Errorf("what is still there lost something: %+v", n)
	}
}

func TestARuleSetSaysWhatItMeans(t *testing.T) {
	f := newBusFixture(t, nil)
	for _, p := range []map[string]any{
		{"defaultAction": "Denny"}, {"defaultAction": " Deny"}, {"defaultAction": true}, {"publicNetworkAccess": "Disable"},
		{"defaultAction": "Deny", "ipRules": []any{map[string]any{"ipMask": "127.0.0.1", "action": "Deny"}}},
	} {
		if code, out := do(t, f.srv, "PUT", f.ns+"/networkRuleSets/default", map[string]any{"properties": p}); code != 400 {
			t.Errorf("%v = %d %v", p, code, out)
		}
	}
	f.put(t, "/networkRuleSets/default", map[string]any{"defaultAction": "deny"})
	if _, aerr := f.client(t).Receiver("$cbs", amqptest.Options{}); aerr == nil || !strings.Contains(aerr.Description, "denies by default") {
		t.Errorf("it is not closed: %v", aerr)
	}
}
