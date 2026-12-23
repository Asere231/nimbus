package servicebus

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
)

type clock struct{ t time.Time }

func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

// running is the last one to use a directory. The next stands for a restart,
// so the first lets go of its files, which Windows will not delete while open.
var running = map[string]*Broker{}

func newBroker(dir string, set *Settings, c *clock) *Broker {
	if old := running[dir]; dir != "" && old != nil {
		old.Close()
	}
	b := New(dir, func(id string) (Settings, bool) { return *set, strings.EqualFold(id, "/x/queues/q") })
	b.now = func() time.Time { return c.t }
	running[dir] = b
	return b
}

func msg(id, session, body string) *amqp.Message {
	m := &amqp.Message{Body: amqp.ValueBody(body)}
	if id != "" {
		m.SetProperty(amqp.PropMessageID, id)
	}
	if session != "" {
		m.SetProperty(amqp.PropGroupID, session)
	}
	return m
}

func base() *Settings { return &Settings{Lock: time.Minute, MaxDelivery: 3} }

const q = "/x/queues/q"

func (b *Broker) take(t *testing.T, id string) (*amqp.Delivery, *amqp.Message) {
	t.Helper()
	r, aerr := b.Receive(id, false)
	if aerr != nil {
		t.Fatal(aerr)
	}
	d, aerr := r.Next(context.Background(), false)
	if aerr != nil {
		t.Fatal(aerr)
	}
	if d == nil {
		return nil, nil
	}
	m, err := amqp.ParseMessage(d.Payload)
	if err != nil {
		t.Fatal(err)
	}
	return d, m
}

func (b *Broker) must(t *testing.T, now time.Time, list ...*amqp.Message) {
	t.Helper()
	if _, aerr := b.Send(q, list, now); aerr != nil {
		t.Fatal(aerr)
	}
}

func TestALockRunsOutAndTheLastDeliveryIsDeadLettered(t *testing.T) {
	c := &clock{time.Now()}
	b := newBroker("", base(), c)
	b.must(t, c.t, msg("m", "", "x"))
	for i := uint32(0); i < 3; i++ {
		d, m := b.take(t, q)
		if d == nil || m.Header[4] != i {
			t.Fatalf("delivery %d: %v", i, m)
		}
		if d2, _ := b.take(t, q); d2 != nil {
			t.Fatal("a locked message was given to another")
		}
		c.add(59 * time.Second)
		if d2, _ := b.take(t, q); d2 != nil {
			t.Fatal("before its lock ran out")
		}
		c.add(2 * time.Second)
		if aerr := d.Settle(amqp.Outcome{}); aerr == nil || aerr.Condition != "com.microsoft:message-lock-lost" {
			t.Fatalf("settled after the lock ran out: %v", aerr)
		}
	}
	if d, _ := b.take(t, q); d != nil {
		t.Fatal("a fourth delivery")
	}
	d, m := b.take(t, q+DeadLetter)
	if d == nil || m.AppProps.Get("DeadLetterReason") != "MaxDeliveryCountExceeded" || m.MessageAnn.Get("x-opt-deadletter-source") != "q" {
		t.Fatalf("dead letter %v", m)
	}
	if aerr := d.Settle(amqp.Outcome{}); aerr != nil || b.Counts(q, c.t).DeadLetter != 0 {
		t.Errorf("completing a dead letter: %v", aerr)
	}
}

func TestMessagesExpire(t *testing.T) {
	c := &clock{time.Now()}
	set := base()
	set.TTL = time.Hour
	b := newBroker("", set, c)
	short := msg("short", "", "x")
	short.Header = []any{nil, nil, uint32(60000)}
	long := msg("long", "", "x")
	long.Header = []any{nil, nil, uint32(7200000)} // the entity's is the most there is
	b.must(t, c.t, short, long)
	c.add(61 * time.Second)
	if n := b.Counts(q, c.t); n.Active != 1 || n.DeadLetter != 0 {
		t.Fatalf("%+v", n)
	}
	set.DeadLetterExpired = true
	d, _ := b.take(t, q) // a locked message does not expire
	c.add(59*time.Minute - 2*time.Second)
	b.must(t, c.t)
	_ = d
	c.add(2 * time.Minute)
	if n := b.Counts(q, c.t); n.Active != 0 || n.DeadLetter != 1 {
		t.Fatalf("%+v", n)
	}
	if _, m := b.take(t, q+DeadLetter); m.AppProps.Get("DeadLetterReason") != "TTLExpiredException" {
		t.Errorf("%v", m.AppProps)
	}
}

func TestScheduledMessagesComeDueInTime(t *testing.T) {
	c := &clock{time.Now()}
	b := newBroker("", base(), c)
	later := msg("later", "", "x")
	later.MessageAnn = amqp.Map{{Key: amqp.Symbol("x-opt-scheduled-enqueue-time"), Value: c.t.Add(time.Hour).Truncate(time.Millisecond)}}
	b.must(t, c.t, later)
	if d, _ := b.take(t, q); d != nil || b.Counts(q, c.t).Scheduled != 1 {
		t.Fatal("early")
	}
	c.add(time.Hour)
	d, m := b.take(t, q)
	if d == nil || m.MessageAnn.Get("x-opt-message-state") != int32(0) || !m.MessageAnn.Get("x-opt-enqueued-time").(time.Time).Equal(later.MessageAnn[0].Value.(time.Time)) {
		t.Fatalf("due: %v", m)
	}
	// One that waits is woken when it is due.
	b.now = time.Now
	soon := msg("soon", "", "x")
	soon.MessageAnn = amqp.Map{{Key: amqp.Symbol("x-opt-scheduled-enqueue-time"), Value: time.Now().Add(80 * time.Millisecond)}}
	b.must(t, time.Now(), soon)
	r, _ := b.Receive(q, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if d, _ := r.Next(ctx, true); d == nil || d.Settle != nil {
		t.Errorf("receive and delete: %v", d)
	}
}

func TestDuplicatesAreDropped(t *testing.T) {
	c := &clock{time.Now()}
	set := base()
	set.DuplicateWindow = time.Minute
	b := newBroker("", set, c)
	b.must(t, c.t, msg("a", "", "1"), msg("a", "", "2"), msg("b", "", "3"))
	c.add(59 * time.Second)
	b.must(t, c.t, msg("a", "", "4"))
	if n := b.Counts(q, c.t).Active; n != 2 {
		t.Fatalf("%d messages", n)
	}
	c.add(2 * time.Second)
	b.must(t, c.t, msg("a", "", "5"))
	if n := b.Counts(q, c.t).Active; n != 3 {
		t.Errorf("%d after the window", n)
	}
}

func TestSessionsKeepTheirOrderAndTheirOwner(t *testing.T) {
	c := &clock{time.Now()}
	set := base()
	set.Sessions = true
	b := newBroker("", set, c)
	if _, aerr := b.Send(q, []*amqp.Message{msg("x", "", "1")}, c.t); aerr == nil {
		t.Error("a message without a session was taken")
	}
	if _, aerr := b.Receive(q, false); aerr == nil {
		t.Error("a receiver without a session was let in")
	}
	b.must(t, c.t, msg("1", "A", "a1"), msg("2", "B", "b1"), msg("3", "A", "a2"))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	a, aerr := b.AcceptSession(ctx, q, "l", "", true, false)
	if aerr != nil || a.session != "A" {
		t.Fatalf("%v %v", a, aerr)
	}
	if _, aerr := b.AcceptSession(ctx, q, "l", "A", false, false); aerr == nil || aerr.Condition != "com.microsoft:session-cannot-be-locked" {
		t.Errorf("A twice: %v", aerr)
	}
	d1, _ := a.Next(ctx, false)
	d2, _ := a.Next(ctx, false)
	if d3, _ := a.Next(ctx, false); d1 == nil || d2 == nil || d3 != nil {
		t.Fatal("A has two messages")
	}
	other, _ := b.AcceptSession(ctx, q, "l", "", true, false)
	if other == nil || other.session != "B" {
		t.Fatalf("the next session: %v", other)
	}
	if _, aerr := b.AcceptSession(ctx, q, "l", "", true, false); aerr == nil || aerr.Condition != "com.microsoft:timeout" {
		t.Errorf("no session left: %v", aerr)
	}
	_ = d1.Settle(amqp.Outcome{Kind: amqp.Accepted})
	a.Close() // the second goes back, delivered once
	again, _ := b.AcceptSession(context.Background(), q, "l", "A", false, false)
	d, _ := again.Next(context.Background(), false)
	if m, _ := amqp.ParseMessage(d.Payload); m.Value() != "a2" || m.Header[4] != uint32(1) {
		t.Errorf("after a close: %v", m)
	}
	// The session's lock running out takes the session and its messages.
	c.add(61 * time.Second)
	if _, aerr := again.Next(context.Background(), false); aerr != errSessionLost {
		t.Errorf("a session whose lock ran out: %v", aerr)
	}
	if aerr := d.Settle(amqp.Outcome{}); aerr != errLockLost {
		t.Errorf("a message of it: %v", aerr)
	}
}

func TestSettling(t *testing.T) {
	c := &clock{time.Now()}
	b := newBroker("", base(), c)
	b.must(t, c.t, msg("a", "", "1"))
	d, _ := b.take(t, q)
	_ = d.Settle(amqp.Outcome{Kind: amqp.Released})
	if _, m := b.take(t, q); m.Header[4] != uint32(0) {
		t.Errorf("a release counted: %v", m.Header)
	}
	d.Release() // about a lock since given again: nothing
	if d2, _ := b.take(t, q); d2 != nil {
		t.Error("an old release undid a new lock")
	}
	c.add(time.Hour)
	d, _ = b.take(t, q)
	_ = d.Settle(amqp.Outcome{Kind: amqp.Modified, Annotations: amqp.Map{{Key: amqp.Symbol("why"), Value: "busy"}}})
	d, m := b.take(t, q)
	if m.AppProps.Get("why") != "busy" || m.Header[4] != uint32(2) {
		t.Errorf("abandoned: %v %v", m.AppProps, m.Header)
	}
	_ = d.Settle(amqp.Outcome{Kind: amqp.Rejected, Info: amqp.Map{{Key: amqp.Symbol("DeadLetterReason"), Value: "R"}, {Key: "extra", Value: int32(1)}}})
	_, m = b.take(t, q+DeadLetter)
	if m.AppProps.Get("DeadLetterReason") != "R" || m.AppProps.Get("extra") != int32(1) || m.AppProps.Get("why") != "busy" {
		t.Errorf("dead-lettered: %v", m.AppProps)
	}
}

func TestAnEntityFullRefuses(t *testing.T) {
	c := &clock{time.Now()}
	set := base()
	set.MaxBytes = 300
	b := newBroker("", set, c)
	b.must(t, c.t, msg("a", "", strings.Repeat("x", 200)))
	if _, aerr := b.Send(q, []*amqp.Message{msg("b", "", strings.Repeat("x", 200))}, c.t); aerr == nil || aerr.Condition != "amqp:resource-limit-exceeded" {
		t.Errorf("%v", aerr)
	}
	d, _ := b.take(t, q)
	_ = d.Settle(amqp.Outcome{Kind: amqp.Accepted})
	b.must(t, c.t, msg("b", "", strings.Repeat("x", 200)))
}

func TestEverythingSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { running[dir].Close() })
	c := &clock{time.Now()}
	set := base()
	set.DuplicateWindow = time.Hour
	b := newBroker(dir, set, c)
	b.must(t, c.t, msg("gone", "", "1"), msg("locked", "", "2"), msg("deferred", "", "3"), msg("dead", "", "4"), msg("left", "", "5"))
	settle := func(o amqp.Outcome) { d, _ := b.take(t, q); _ = d.Settle(o) }
	settle(amqp.Outcome{Kind: amqp.Accepted})
	held, _ := b.take(t, q)
	settle(amqp.Outcome{Kind: amqp.Modified, UndeliverableHere: true})
	settle(amqp.Outcome{Kind: amqp.Rejected, Condition: "why", Description: "so"})

	b2 := newBroker(dir, set, c)
	if n := b2.Counts(q, c.t); n.Active != 3 || n.DeadLetter != 1 || n.Bytes != b.Counts(q, c.t).Bytes {
		t.Fatalf("%+v, was %+v", n, b.Counts(q, c.t))
	}
	token := b.m[q].messages[0].Token
	if aerr := b2.settle(q, token, complete, "", "", nil); aerr != nil {
		t.Errorf("the lock did not survive: %v", aerr)
	}
	_ = held
	if _, m := b2.take(t, q); m.Property(amqp.PropMessageID) != "left" {
		t.Errorf("the next is %v", m.Properties)
	}
	seqs, _ := b2.Send(q, []*amqp.Message{msg("left", "", "again"), msg("new", "", "6")}, c.t)
	if seqs[0] != 0 || seqs[1] != 6 {
		t.Errorf("sequence numbers %v: a duplicate is still one, and numbers go on", seqs)
	}
	if _, m := b2.take(t, q+DeadLetter); m.AppProps.Get("DeadLetterReason") != "why" {
		t.Errorf("the dead letter: %v", m.AppProps)
	}
	// A deleted entity made again starts empty, on disk too.
	b2.RemoveUnder("/x/queues/Q")
	if files, _ := filepath.Glob(filepath.Join(dir, "*")); len(files) != 0 {
		t.Errorf("left behind: %v", files)
	}
	if n := newBroker(dir, set, c).Counts(q, c.t); n.Active+n.DeadLetter != 0 {
		t.Errorf("after a delete: %+v", n)
	}
}

func TestTheJournalIsRewrittenAndLosesNothing(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { running[dir].Close() })
	c := &clock{time.Now()}
	set := base()
	set.Sessions = true
	b := newBroker(dir, set, c)
	b.must(t, c.t, msg("keep", "S", "k"))
	r, _ := b.AcceptSession(context.Background(), q, "l", "S", false, true)
	b.m[q].session("S").State = []byte("state")
	b.m[q].log.Add(change{Session: "S", State: []byte("state")})
	r.Close()
	fast, _ := b.AcceptSession(context.Background(), q, "l", "T", false, true)
	for i := 0; i < 700; i++ {
		b.must(t, c.t, msg("", "T", "x"))
		if d, _ := fast.Next(context.Background(), false); d == nil {
			t.Fatal("nothing came")
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	raw, _ := os.ReadFile(files[0])
	if n := strings.Count(string(raw), "\n"); n > 700 {
		t.Errorf("%d lines for one message", n)
	}
	b2 := newBroker(dir, set, c)
	seqs, _ := b2.Send(q, []*amqp.Message{msg("", "S", "n")}, c.t)
	if b2.Counts(q, c.t).Active != 2 || seqs[0] != 702 || string(b2.m[q].session("S").State) != "state" {
		t.Errorf("%+v %v", b2.Counts(q, c.t), seqs)
	}
}
