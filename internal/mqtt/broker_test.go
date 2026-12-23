package mqtt

import (
	"context"
	"crypto/x509"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/mqtt/mqtttest"
)

type rules struct {
	mu        sync.Mutex
	set       Settings
	invalid   string // an authentication name that is no longer valid
	until     time.Time
	noPub     string // topics that start so may not be published to
	noSub     string
	published []string
	events    []string
	refused   []string
	logins    []Login
}

func (r *rules) with(f func()) { r.mu.Lock(); defer r.mu.Unlock(); f() }

func (r *rules) Settings() Settings { r.mu.Lock(); defer r.mu.Unlock(); return r.set }
func (r *rules) Authenticate(l *Login) (Client, *Fault) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logins = append(r.logins, *l)
	name := l.Username
	if l.Method != "" {
		name = string(l.Data)
	}
	if name == "nobody" {
		return Client{}, &Fault{Code: NotAuthorized, Text: "nobody is not a client", Kind: "ClientAuthenticationError"}
	}
	return Client{Name: name, Token: l.Method != "", Until: r.until}, nil
}
func (r *rules) Valid(c Client) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return c.Name != r.invalid
}
func (r *rules) MayPublish(_ Client, t string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.noPub == "" || !strings.HasPrefix(t, r.noPub)
}
func (r *rules) MaySubscribe(_ Client, f string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.noSub == "" || !strings.HasPrefix(f, r.noSub)
}
func (r *rules) Published(c Client, m *Message) {
	r.with(func() { r.published = append(r.published, c.Name+" "+m.Topic+" "+string(m.Payload)) })
}
func (r *rules) Session(c Client, s string, n int, on bool, why string) {
	r.with(func() { r.events = append(r.events, fmt.Sprint(c.Name, " ", s, " ", n, " ", on, " ", why)) })
}
func (r *rules) Refused(who, why string) {
	r.with(func() { r.refused = append(r.refused, who+": "+why) })
}

type bench struct {
	t     *testing.T
	b     *Broker
	r     *rules
	ln    net.Listener
	certs []*x509.Certificate
}

func newBench(t *testing.T, path string) *bench {
	r := &rules{set: Settings{MaxSessions: 100, MaxExpiry: time.Hour}}
	return benchOn(t, path, r)
}

func benchOn(t *testing.T, path string, r *rules) *bench {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, b: New(path, r), r: r, ln: ln}
	t.Cleanup(func() { b.b.Close(); _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go b.b.Serve(context.Background(), c, nil)
		}
	}()
	return b
}

func (b *bench) dial(version byte) *mqtttest.Conn {
	b.t.Helper()
	c, err := net.Dial("tcp", b.ln.Addr().String())
	if err != nil {
		b.t.Fatal(err)
	}
	return mqtttest.New(b.t, c, version)
}

// join connects a client of its own name, cleanly.
func (b *bench) join(version byte, id string, props ...mqtttest.Prop) *mqtttest.Conn {
	b.t.Helper()
	c := b.dial(version)
	if p := c.Connect(mqtttest.Login{ID: id, Clean: true, Username: id, Props: props}); p.Type != mqtttest.Connack || p.Code != 0 {
		b.t.Fatalf("%s: %+v", id, p)
	}
	return c
}

func (b *bench) stays(version byte, id string, clean bool, props ...mqtttest.Prop) (*mqtttest.Conn, bool) {
	b.t.Helper()
	c := b.dial(version)
	if version == 5 {
		props = append(props, mqtttest.Prop{ID: 0x11, Value: uint32(600)})
	}
	p := c.Connect(mqtttest.Login{ID: id, Clean: clean, Username: id, Props: props})
	if p.Type != mqtttest.Connack || p.Code != 0 {
		b.t.Fatalf("%s: %+v", id, p)
	}
	return c, p.Session
}

func (b *bench) until(what string, is func() bool) {
	b.t.Helper()
	for end := time.Now().Add(10 * time.Second); !is(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			b.t.Fatalf("never: %s", what)
		}
	}
}

func (b *bench) gone(id string) {
	b.t.Helper()
	b.until(id+" is offline", func() bool {
		b.b.mu.Lock()
		defer b.b.mu.Unlock()
		s := b.b.sessions[id]
		return s == nil || s.conn == nil
	})
}

func (b *bench) event(want string) {
	b.t.Helper()
	b.until("the event "+want, func() bool {
		b.r.mu.Lock()
		defer b.r.mu.Unlock()
		for _, e := range b.r.events {
			if e == want {
				return true
			}
		}
		return false
	})
}

func granted(t *testing.T, p mqtttest.Packet, code byte) {
	t.Helper()
	if p.Type != mqtttest.Suback || len(p.Codes) != 1 || p.Codes[0] != code {
		t.Fatalf("SUBACK %+v, wanted the code 0x%02X", p, code)
	}
}

func message(t *testing.T, c *mqtttest.Conn, topic, payload string) mqtttest.Packet {
	t.Helper()
	p := c.Next()
	if p.Type != mqtttest.Publish || p.Topic != topic || string(p.Payload) != payload {
		t.Fatalf("got %+v (%q), wanted %q on %s", p, p.Payload, payload, topic)
	}
	return p
}

func ended(t *testing.T, c *mqtttest.Conn, code byte) mqtttest.Packet {
	t.Helper()
	p := c.Next()
	if p.Type != mqtttest.Disconnect || p.Code != code {
		t.Fatalf("got %+v, wanted a DISCONNECT with 0x%02X", p, code)
	}
	if q := c.Next(); q.Type != 0 {
		t.Fatalf("the connection stayed open: %+v", q)
	}
	return p
}

func TestAMessageReachesWhoSubscribed(t *testing.T) {
	t.Parallel()
	for _, v := range []byte{4, 5} {
		b := newBench(t, "")
		sub, pub := b.join(v, "sub"), b.join(v, "pub")
		granted(t, sub.Subscribe("rooms/+/heat", 1), 1)
		id := pub.Publish("rooms/a/heat", "21", 2)
		if p := pub.Next(); p.Type != mqtttest.Puback || p.ID != id || p.Code != 0 {
			t.Fatalf("PUBACK %+v", p)
		}
		pub.Publish("rooms/a/light", "on", 0)
		pub.Publish("rooms/b/heat", "22", 0)
		p := message(t, sub, "rooms/a/heat", "21")
		if p.QoS() != 1 || p.ID == 0 || p.Dup() || p.Retain() {
			t.Fatalf("%+v", p)
		}
		sub.Ack(p.ID)
		if p := message(t, sub, "rooms/b/heat", "22"); p.QoS() != 0 {
			t.Fatalf("%+v", p)
		}
		if p := sub.Unsubscribe("rooms/+/heat"); p.Type != mqtttest.Unsuback || v == 5 && (len(p.Codes) != 1 || p.Codes[0] != 0) || v == 4 && len(p.Codes) != 0 {
			t.Fatalf("%+v", p)
		}
		pub.Publish("rooms/b/heat", "23", 0)
		pub.Quiet()
		sub.Quiet()
		b.r.with(func() {
			if got := strings.Join(b.r.published, ","); got != "pub rooms/a/heat 21,pub rooms/a/light on,pub rooms/b/heat 22,pub rooms/b/heat 23" {
				t.Errorf("published: %s", got)
			}
		})
	}
}

func TestTheConnackSaysWhatTheBrokerHas(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	c := b.dial(5)
	p := c.Connect(mqtttest.Login{Clean: true, Username: "a", Props: []mqtttest.Prop{{ID: 0x11, Value: uint32(99999)}}})
	id, _ := p.Props[0x12].(string)
	if p.Props[0x24] != byte(1) || p.Props[0x27] != uint32(1<<20) || p.Props[0x22] != uint16(10) || p.Props[0x13] != uint16(1160) || p.Props[0x11] != uint32(3600) || id == "" {
		t.Fatalf("%+v", p)
	}
	p = b.dial(5).Connect(mqtttest.Login{ID: "b", Clean: true, Username: "b", KeepAlive: 30, Props: []mqtttest.Prop{{ID: 0x11, Value: uint32(60)}}})
	for _, id := range []byte{0x12, 0x13, 0x11} {
		if p.Props[id] != nil {
			t.Errorf("0x%02X is %v, and the client's own value holds", id, p.Props[id])
		}
	}
}

func TestAConnectThatIsRefused(t *testing.T) {
	t.Parallel()
	user := []mqtttest.Prop{{ID: 0x26, Value: [2]string{"a", "b"}}}
	for name, c := range map[string]struct {
		version, code byte
		login         mqtttest.Login
	}{
		"nobody, v5":         {5, 0x87, mqtttest.Login{ID: "x", Username: "nobody"}},
		"nobody, v3":         {4, 5, mqtttest.Login{ID: "x", Username: "nobody"}},
		"no client id, v3":   {4, 2, mqtttest.Login{Clean: true, Username: "x"}},
		"user properties":    {5, 0x83, mqtttest.Login{ID: "x", Username: "x", Props: user}},
		"a will of QoS 2":    {5, 0x9B, mqtttest.Login{ID: "x", Username: "x", Will: &mqtttest.Will{Topic: "t", QoS: 2}}},
		"a will on $x":       {5, 0x90, mqtttest.Login{ID: "x", Username: "x", Will: &mqtttest.Will{Topic: "$x"}}},
		"a receive max of 0": {5, 0x82, mqtttest.Login{ID: "x", Username: "x", Props: []mqtttest.Prop{{ID: 0x21, Value: uint16(0)}}}},
		"a foreign property": {5, 0x82, mqtttest.Login{ID: "x", Username: "x", Props: []mqtttest.Prop{{ID: 0x23, Value: uint16(1)}}}},
		"a property twice":   {5, 0x82, mqtttest.Login{ID: "x", Username: "x", Props: []mqtttest.Prop{{ID: 0x21, Value: uint16(1)}, {ID: 0x21, Value: uint16(1)}}}},
	} {
		b := newBench(t, "")
		k := b.dial(c.version)
		if p := k.Connect(c.login); p.Type != mqtttest.Connack || p.Code != c.code {
			t.Errorf("%s: %+v", name, p)
		}
		if p := k.Next(); p.Type != 0 {
			t.Errorf("%s: still open: %+v", name, p)
		}
		b.r.with(func() {
			if len(b.r.refused) != 1 || len(b.r.events) != 0 {
				t.Errorf("%s: %v %v", name, b.r.refused, b.r.events)
			}
		})
	}
	// A version that is not served.
	k := newBench(t, "").dial(4)
	k.Send(1<<4, append([]byte{0, 6}, "MQIsdp\x03\x02\x00\x00\x00\x01x"...))
	if p := k.Next(); p.Type != mqtttest.Connack || p.Code != 1 {
		t.Errorf("3.1: %+v", p)
	}
}

func TestASessionOutlivesItsConnection(t *testing.T) {
	t.Parallel()
	for _, v := range []byte{4, 5} {
		b := newBench(t, "")
		pub := b.join(v, "pub")
		c, was := b.stays(v, "c", false)
		if was {
			t.Fatal("a session was there")
		}
		granted(t, c.Subscribe("a/#", 1), 1)
		pub.Publish("a/1", "one", 2)
		pub.Next()
		first := message(t, c, "a/1", "one") // and is not acknowledged
		c.Bye(0)
		b.gone("c")
		pub.Publish("a/2", "two", 2)
		pub.Publish("a/3", "lost: quality of service 0", 0)
		pub.Next()
		pub.Quiet()
		if c, was = b.stays(v, "c", false); !was {
			t.Fatal("the session is gone")
		}
		again := message(t, c, "a/1", "one")
		if !again.Dup() || again.ID != first.ID {
			t.Errorf("sent again as %+v, first as %+v", again, first)
		}
		c.Ack(again.ID)
		if p := message(t, c, "a/2", "two"); p.Dup() {
			t.Errorf("%+v was never sent before", p)
		} else {
			c.Ack(p.ID)
		}
		c.Quiet()
		// Taken over while a message is out, it is sent again as well.
		pub.Publish("a/5", "five", 2)
		pub.Next()
		message(t, c, "a/5", "five")
		c, _ = b.stays(v, "c", false)
		if p := message(t, c, "a/5", "five"); !p.Dup() {
			t.Errorf("after a takeover: %+v", p)
		} else {
			c.Ack(p.ID)
		}
		// A clean start forgets it.
		c.Bye(0)
		b.gone("c")
		if c, was = b.stays(v, "c", true); was {
			t.Fatal("a clean start resumed a session")
		}
		pub.Publish("a/4", "four", 0)
		pub.Quiet()
		c.Quiet()
	}
}

func TestASessionEndsWhenItsTimeIsUp(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	c := b.join(5, "c", mqtttest.Prop{ID: 0x11, Value: uint32(1)})
	c.Bye(0)
	b.gone("c")
	k, was := b.stays(5, "c", false)
	if !was {
		t.Fatal("it ended at once")
	}
	// A DISCONNECT may shorten it.
	k.Bye(0, mqtttest.Prop{ID: 0x11, Value: uint32(1)})
	b.until("the session ends", func() bool { b.b.mu.Lock(); defer b.b.mu.Unlock(); return len(b.b.sessions) == 0 })
	// One that ends with its connection cannot be kept by its DISCONNECT.
	c = b.join(5, "d")
	c.Send(14<<4, []byte{0, 5, 0x11, 0, 0, 0, 9})
	ended(t, c, 0x82)
}

func TestTheOfflineQueueHasALimit(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 300<<10)
	for name, n := range map[string]struct {
		body string
		most int
	}{"messages": {"m", 100}, "bytes": {big, 3}} {
		b := newBench(t, "")
		c, _ := b.stays(5, "c", true)
		granted(t, c.Subscribe("a", 1), 1)
		c.Bye(0)
		b.gone("c")
		pub := b.join(5, "pub")
		for i := 0; i < n.most; i++ {
			pub.Publish("a", n.body, 2)
			pub.Next()
		}
		there := func() bool { b.b.mu.Lock(); defer b.b.mu.Unlock(); return b.b.sessions["c"] != nil }
		if !there() {
			t.Fatalf("%s: the session ended too early", name)
		}
		pub.Publish("a", n.body, 2)
		pub.Next()
		if there() {
			t.Fatalf("%s: the session is still there", name)
		}
	}
}

func TestOneClientsSessions(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	b.r.set.MaxSessions = 2
	login := func(v byte, id string) mqtttest.Packet {
		return b.dial(v).Connect(mqtttest.Login{ID: id, Clean: true, Username: "Same", Props: nil})
	}
	first := b.dial(5)
	first.Connect(mqtttest.Login{ID: "one", Clean: true, Username: "same"})
	if p := login(5, "two"); p.Code != 0 {
		t.Fatalf("%+v", p)
	}
	if p := login(5, "three"); p.Code != 0x97 {
		t.Errorf("a third session: %+v", p)
	}
	if p := login(4, "three"); p.Code != 3 {
		t.Errorf("a third session, v3: %+v", p)
	}
	// Its own session is taken over, another client's is not.
	if p := b.dial(5).Connect(mqtttest.Login{ID: "one", Username: "other"}); p.Code != 0x87 {
		t.Errorf("another client's session: %+v", p)
	}
	first.Quiet()
	if p := login(5, "one"); p.Code != 0 {
		t.Errorf("%+v", p)
	}
	ended(t, first, 0x8E)
	b.event("same one 1 false SessionTakenOver")
}

func TestAWill(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	watch := b.join(5, "watch")
	granted(t, watch.Subscribe("gone/#", 1), 1)
	with := func(id string, expiry uint32, props ...mqtttest.Prop) *mqtttest.Conn {
		c := b.dial(5)
		if p := c.Connect(mqtttest.Login{ID: id, Username: id, Props: []mqtttest.Prop{{ID: 0x11, Value: expiry}},
			Will: &mqtttest.Will{Topic: "gone/" + id, Payload: "bye", QoS: 1, Props: props}}); p.Code != 0 {
			t.Fatalf("%+v", p)
		}
		return c
	}
	with("polite", 0).Bye(0)
	b.gone("polite")
	watch.Quiet()
	with("asked", 0).Bye(4)
	watch.Ack(message(t, watch, "gone/asked", "bye").ID)
	_ = with("lost", 0).Net.Close()
	watch.Ack(message(t, watch, "gone/lost", "bye").ID)
	b.event("lost lost 1 false ConnectionLost")
	// Delayed, and cancelled by the client coming back.
	delay := mqtttest.Prop{ID: 0x18, Value: uint32(1)}
	_ = with("back", 60, delay).Net.Close()
	b.gone("back")
	start := time.Now()
	with("back", 60)
	_ = with("late", 60, delay).Net.Close()
	watch.Ack(message(t, watch, "gone/late", "bye").ID)
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Errorf("the will came after %s, not a second", d)
	}
	watch.Quiet()
	// "The lesser of the will delay and the session expiry."
	_ = with("short", 0, mqtttest.Prop{ID: 0x18, Value: uint32(3600)}).Net.Close()
	message(t, watch, "gone/short", "bye")
	// One it may not publish.
	b.r.with(func() { b.r.noPub = "gone/not" })
	_ = with("not", 0).Net.Close()
	b.until("it is said", func() bool {
		b.r.mu.Lock()
		defer b.r.mu.Unlock()
		return strings.Contains(strings.Join(b.r.refused, " "), "its will was not sent")
	})
}

func TestRetainedMessages(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	pub, live := b.join(5, "pub"), b.join(5, "live")
	granted(t, live.Subscribe("r/#", 1), 1)
	pub.Publish("r/1", "old", 3)
	pub.Next()
	pub.Publish("r/1", "new", 3)
	pub.Next()
	if p := message(t, live, "r/1", "old"); p.Retain() {
		t.Error("a message to a subscription that was there came with retain set")
	}
	if p := message(t, live, "r/1", "new"); p.Retain() {
		t.Error("retain set")
	}
	c := b.join(5, "c")
	granted(t, c.Subscribe("r/+", 1, mqtttest.Prop{ID: 0x0B, Value: 300}), 1)
	if p := message(t, c, "r/1", "new"); !p.Retain() || p.QoS() != 1 || len(p.SubIDs) != 1 || p.SubIDs[0] != 300 {
		t.Errorf("%+v", p)
	}
	// Retain handling: 1 for a new subscription only, 2 never.
	granted(t, c.Subscribe("r/+", 1|1<<4), 1)
	c.Quiet()
	granted(t, c.Subscribe("r/1", 0|1<<4), 0)
	if p := message(t, c, "r/1", "new"); p.QoS() != 0 {
		t.Errorf("%+v", p)
	}
	d := b.join(5, "d")
	granted(t, d.Subscribe("r/#", 0|2<<4|8), 0)
	d.Quiet()
	pub.Publish("r/2", "as written", 1)
	if p := message(t, d, "r/2", "as written"); !p.Retain() {
		t.Error("retain as published was not kept")
	}
	// An empty one deletes it, and is delivered.
	pub.Publish("r/1", "", 1)
	message(t, d, "r/1", "")
	if got := b.b.Retained("r/#"); len(got) != 1 || got[0].Topic != "r/2" {
		t.Errorf("%+v", got)
	}
	pub.Publish("r/3", strings.Repeat("x", 64<<10+1), 3)
	if p := pub.Next(); p.Type != mqtttest.Puback || p.Code != 0x97 {
		t.Errorf("one over 64 KB: %+v", p)
	}
	pub.Publish("r/3", strings.Repeat("x", 64<<10), 3)
	if p := pub.Next(); p.Code != 0 {
		t.Errorf("64 KB: %+v", p)
	}
	pub.Publish("r/4", "short", 3, mqtttest.Prop{ID: 0x02, Value: uint32(1)})
	pub.Next()
	if n := len(b.b.Retained("r/4")); n != 1 {
		t.Fatal(n)
	}
	b.until("it expires", func() bool { return len(b.b.Retained("r/4")) == 0 })
}

func TestSharedSubscriptions(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	pub, one, two, all := b.join(5, "pub"), b.join(5, "one"), b.join(5, "two"), b.join(5, "all")
	pub.Publish("s/1", "kept", 1)
	pub.Quiet()
	granted(t, one.Subscribe("$share/g/s/+", 0), 0)
	granted(t, two.Subscribe("$share/g/s/+", 0), 0)
	granted(t, all.Subscribe("$share/h/s/+", 0), 0)
	one.Quiet() // nothing retained goes to a shared subscription
	for i := 0; i < 4; i++ {
		pub.Publish("s/1", fmt.Sprint(i), 0)
	}
	message(t, one, "s/1", "0")
	message(t, two, "s/1", "1")
	message(t, one, "s/1", "2")
	message(t, two, "s/1", "3")
	for i := 0; i < 4; i++ {
		message(t, all, "s/1", fmt.Sprint(i))
	}
	for _, bad := range []string{"$share/g", "$share//s", "$share/a+/s"} {
		granted(t, one.Subscribe(bad, 0), 0x8F)
	}
	if p := one.Subscribe("$share/g/x", 4); p.Type != mqtttest.Disconnect || p.Code != 0x82 {
		t.Errorf("no-local and shared: %+v", p)
	}
	// A member that is offline is passed over while another is not.
	off, _ := b.stays(5, "off", true)
	granted(t, off.Subscribe("$share/k/s/+", 1), 1)
	granted(t, two.Subscribe("$share/k/s/+", 1), 1)
	off.Bye(0)
	b.gone("off")
	for i := 0; i < 2; i++ {
		pub.Publish("s/9", "m", 2)
		pub.Next()
		_ = two.Next()
		_ = two.Next() // as g's member that is left, and as k's
	}
}

func TestSubscriptionOptions(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	c, other := b.join(5, "c"), b.join(5, "other")
	granted(t, c.Subscribe("x/#", 4|1, mqtttest.Prop{ID: 0x0B, Value: 7}), 1)
	granted(t, c.Subscribe("x/y", 4|0, mqtttest.Prop{ID: 0x0B, Value: 8}), 0)
	granted(t, c.Subscribe("z", 2), 1) // the most there is
	c.Publish("x/y", "mine", 0)
	c.Quiet()
	other.Publish("x/y", "theirs", 2)
	p := message(t, c, "x/y", "theirs") // once, for both, at the higher quality
	if len(p.SubIDs) != 2 || p.SubIDs[0]+p.SubIDs[1] != 15 || p.QoS() != 1 {
		t.Errorf("%+v", p)
	}
	c.Ack(p.ID)
	c.Quiet()
	for _, bad := range []string{"a#", "a/#/b", "+a", ""} {
		granted(t, c.Subscribe(bad, 0), 0x8F)
	}
	b.r.with(func() { b.r.noSub = "secret" })
	granted(t, c.Subscribe("secret/1", 0), 0x87)
	v3 := b.join(4, "v3")
	granted(t, v3.Subscribe("secret/1", 0), 0x80)
	if p := c.Unsubscribe("never"); p.Codes[0] != 0x11 {
		t.Errorf("%+v", p)
	}
	if p := c.Subscribe("a", 0, mqtttest.Prop{ID: 0x26, Value: [2]string{"a", "b"}}); p.Type != mqtttest.Disconnect || p.Code != 0x83 {
		t.Errorf("user properties: %+v", p)
	}
}

func TestAPublishThatIsRefused(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	b.r.noPub = "secret"
	ack := func(c *mqtttest.Conn, topic string, code byte, props ...mqtttest.Prop) {
		t.Helper()
		id := c.Publish(topic, "x", 2, props...)
		if p := c.Next(); p.Type != mqtttest.Puback || p.ID != id || p.Code != code {
			t.Errorf("%s: %+v", topic, p)
		}
	}
	c := b.join(5, "c")
	ack(c, "secret", 0x87)
	ack(c, "$sys", 0x90)
	ack(c, "a/+", 0x90)
	ack(c, "a", 0x90, mqtttest.Prop{ID: 0x08, Value: "b/#"})
	c.Publish("secret", "x", 0)
	ended(t, c, 0x87)
	b.event("c c 1 false ClientAuthorizationError")
	c = b.join(5, "c")
	c.Publish("a", "x", 4)
	ended(t, c, 0x9B)
	c = b.join(4, "c")
	c.Publish("secret", "x", 2)
	if p := c.Next(); p.Type != 0 {
		t.Errorf("v3: %+v", p)
	}
	b.r.with(func() {
		if len(b.r.published) != 0 {
			t.Errorf("published: %v", b.r.published)
		}
	})
}

func TestTopicAliases(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	c, w := b.join(5, "c"), b.join(5, "w")
	granted(t, w.Subscribe("#", 0), 0)
	alias := func(n uint16) mqtttest.Prop { return mqtttest.Prop{ID: 0x23, Value: n} }
	c.Publish("long/topic", "1", 0, alias(10))
	c.Publish("", "2", 0, alias(10))
	message(t, w, "long/topic", "1")
	if p := message(t, w, "long/topic", "2"); p.Props[0x23] != nil {
		t.Errorf("another client was sent the alias: %+v", p)
	}
	c.Publish("t", "3", 0, alias(11))
	ended(t, c, 0x94)
	c = b.join(5, "c")
	c.Publish("", "4", 0, alias(1)) // they are a connection's own
	ended(t, c, 0x82)
}

func TestFlowControl(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	pub := b.join(5, "pub")
	for name, k := range map[string]struct {
		props []mqtttest.Prop
		most  int
	}{"sixteen": {nil, 16}, "the client's": {[]mqtttest.Prop{{ID: 0x21, Value: uint16(3)}}, 3}, "no more than sixteen": {[]mqtttest.Prop{{ID: 0x21, Value: uint16(500)}}, 16}} {
		c := b.join(5, "c", k.props...)
		granted(t, c.Subscribe("f", 1), 1)
		for i := 0; i < 20; i++ {
			pub.Publish("f", fmt.Sprint(i), 2)
			pub.Next()
		}
		var ids []uint16
		for i := 0; i < k.most; i++ {
			ids = append(ids, message(t, c, "f", fmt.Sprint(i)).ID)
		}
		c.Quiet()
		pub.Publish("f", "quick", 0) // which nothing holds up
		message(t, c, "f", "quick")
		c.Ack(ids[1])
		message(t, c, "f", fmt.Sprint(k.most))
		c.Quiet()
		c.Bye(0)
		b.gone("c")
		if name == "" {
			t.Fatal()
		}
	}
	// A message bigger than the client takes is dropped, and the rest go on.
	c := b.join(5, "c", mqtttest.Prop{ID: 0x27, Value: uint32(50)})
	granted(t, c.Subscribe("f", 1), 1)
	pub.Publish("f", strings.Repeat("x", 60), 2)
	pub.Publish("f", "small", 2)
	message(t, c, "f", "small")
	// One the client refuses ends its connection.
	c.Send(4<<4, []byte{0, 1, 0x80})
	ended(t, c, 0x80)
}

func TestMessageProperties(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	pub, c, old := b.join(5, "pub"), b.join(5, "c"), b.join(4, "old")
	granted(t, c.Subscribe("p", 0), 0)
	granted(t, old.Subscribe("p", 0), 0)
	pub.Publish("p", "x", 0, mqtttest.Prop{ID: 0x01, Value: byte(1)}, mqtttest.Prop{ID: 0x02, Value: uint32(100)}, mqtttest.Prop{ID: 0x03, Value: "text/plain"},
		mqtttest.Prop{ID: 0x08, Value: "answers"}, mqtttest.Prop{ID: 0x09, Value: []byte{0, 1}}, mqtttest.Prop{ID: 0x26, Value: [2]string{"k", "1"}}, mqtttest.Prop{ID: 0x26, Value: [2]string{"k", "2"}})
	p := message(t, c, "p", "x")
	left, _ := p.Props[0x02].(uint32)
	if p.Props[0x01] != byte(1) || left < 98 || left > 100 || p.Props[0x03] != "text/plain" || p.Props[0x08] != "answers" || p.Props[0x09] != "\x00\x01" ||
		len(p.User) != 2 || p.User[1] != [2]string{"k", "2"} {
		t.Errorf("%+v", p)
	}
	message(t, old, "p", "x")
	// One that waited longer than it lasts is not delivered.
	k, _ := b.stays(5, "k", true)
	granted(t, k.Subscribe("p", 1), 1)
	k.Bye(0)
	b.gone("k")
	pub.Publish("p", "brief", 2, mqtttest.Prop{ID: 0x02, Value: uint32(1)})
	pub.Next()
	pub.Publish("p", "lasting", 2)
	pub.Next()
	time.Sleep(1100 * time.Millisecond)
	k, _ = b.stays(5, "k", false)
	message(t, k, "p", "lasting")
}

func TestMalformedPackets(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	for name, c := range map[string]struct {
		first byte
		body  []byte
		code  byte
	}{
		"a SUBSCRIBE's flags":     {8 << 4, []byte{0, 1, 0, 0, 1, 'a', 0}, 0x81},
		"a SUBSCRIBE of nothing":  {8<<4 | 2, []byte{0, 1, 0}, 0x82},
		"an UNSUBSCRIBE of none":  {10<<4 | 2, []byte{0, 1, 0}, 0x82},
		"reserved options":        {8<<4 | 2, []byte{0, 1, 0, 0, 1, 'a', 0xC0}, 0x82},
		"quality of service 3":    {8<<4 | 2, []byte{0, 1, 0, 0, 1, 'a', 3}, 0x82},
		"a packet id of 0":        {3<<4 | 2, []byte{0, 1, 'a', 0, 0, 0}, 0x82},
		"a second CONNECT":        {1 << 4, nil, 0x82},
		"a PUBREL":                {6<<4 | 0, []byte{0, 1}, 0x82},
		"a string cut short":      {3 << 4, []byte{0, 9, 'a'}, 0x81},
		"a string not UTF-8":      {3 << 4, []byte{0, 1, 0xff, 0}, 0x81},
		"a subscription id in it": {3 << 4, []byte{0, 1, 'a', 2, 0x0B, 1}, 0x82},
		"user properties of ack":  {4 << 4, []byte{0, 1, 0, 7, 0x26, 0, 1, 'a', 0, 1, 'b'}, 0x83},
		"and of a DISCONNECT":     {14 << 4, []byte{0, 7, 0x26, 0, 1, 'a', 0, 1, 'b'}, 0x83},
		"an AUTH out of the blue": {15 << 4, []byte{0x19, 0}, 0x82},
	} {
		k := b.join(5, "m")
		k.Send(c.first, c.body)
		if p := k.Next(); p.Type != mqtttest.Disconnect || p.Code != c.code || p.Props[0x1F] == nil {
			t.Errorf("%s: %+v", name, p)
		}
		b.gone("m")
	}
	k := b.join(5, "m")
	_, _ = k.Net.Write([]byte{3 << 4, 0xff, 0xff, 0x7f}) // two megabytes to come
	ended(t, k, 0x95)
	b.gone("m")
	k = b.join(5, "m")
	_, _ = k.Net.Write([]byte{3 << 4, 0xff, 0xff, 0xff, 0xff, 0x7f})
	ended(t, k, 0x81)
}

func TestAClientThatFallsSilent(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	c := b.dial(5)
	c.Connect(mqtttest.Login{ID: "c", Clean: true, Username: "c", KeepAlive: 1})
	start := time.Now()
	ended(t, c, 0x8D)
	if d := time.Since(start); d < 1400*time.Millisecond {
		t.Errorf("after %s", d)
	}
	b.event("c c 1 false ConnectionLost")
}

func TestAuthenticatingAgain(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	method := mqtttest.Prop{ID: 0x15, Value: "OAUTH2-JWT"}
	data := func(s string) mqtttest.Prop { return mqtttest.Prop{ID: 0x16, Value: []byte(s)} }
	b.r.until = time.Now().Add(1500 * time.Millisecond)
	join := func() *mqtttest.Conn {
		c := b.dial(5)
		if p := c.Connect(mqtttest.Login{ID: "c", Clean: true, Props: []mqtttest.Prop{method, data("who")}}); p.Code != 0 || p.Props[0x15] != "OAUTH2-JWT" {
			t.Fatalf("%+v", p)
		}
		return c
	}
	c := join()
	b.r.with(func() { b.r.until = time.Now().Add(time.Hour) })
	if p := c.Auth(0x19, method, data("who")); p.Type != mqtttest.Auth || p.Code != 0 || p.Props[0x15] != "OAUTH2-JWT" {
		t.Fatalf("%+v", p)
	}
	time.Sleep(1600 * time.Millisecond)
	c.Quiet() // though its first token has ended
	if p := c.Auth(0x19, method, data("else")); p.Type != mqtttest.Disconnect || p.Code != 0x87 {
		t.Errorf("as somebody else: %+v", p)
	}
	b.gone("c")
	b.r.with(func() { b.r.until = time.Now().Add(100 * time.Millisecond) })
	c = join()
	ended(t, c, 0x87)
	b.event("who c 1 false ClientAuthenticationError")
	b.r.with(func() {
		if l := b.r.logins; !l[1].Again || l[0].Again || l[0].HasUsername {
			t.Errorf("%+v", l)
		}
	})
}

func TestTheRulesChange(t *testing.T) {
	t.Parallel()
	b := newBench(t, "")
	stays, sub, off := b.join(5, "stays"), b.join(5, "sub"), b.join(5, "off")
	granted(t, stays.Subscribe("b", 0), 0)
	granted(t, sub.Subscribe("a", 0), 0)
	b.r.with(func() { b.r.invalid, b.r.noSub = "off", "a" })
	b.b.Recheck()
	ended(t, off, 0x87)
	ended(t, sub, 0x87)
	stays.Quiet()
	b.event("off off 1 false ClientAuthenticationError")
	b.event("sub sub 1 false ClientAuthorizationError")
}

func TestABrokerIsReadBack(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "mqtt", "b.log")
	b := newBench(t, path)
	pub := b.join(5, "pub")
	pub.Publish("kept/1", "r1", 3)
	pub.Next()
	pub.Publish("kept/2", "r2", 3)
	pub.Next()
	pub.Publish("kept/2", "", 3)
	pub.Next()
	c, _ := b.stays(5, "c", true)
	granted(t, c.Subscribe("m/#", 1|8, mqtttest.Prop{ID: 0x0B, Value: 5}), 1)
	pub.Publish("m/1", "acked", 2)
	pub.Next()
	c.Ack(message(t, c, "m/1", "acked").ID)
	pub.Publish("m/2", "sent", 2, mqtttest.Prop{ID: 0x26, Value: [2]string{"a", "b"}})
	pub.Next()
	message(t, c, "m/2", "sent")
	c.Quiet() // so the acknowledgment was read
	b.join(5, "brief")
	b.b.Close()
	ended(t, c, 0x8B)

	b = benchOn(t, path, b.r)
	if got := b.b.Retained("#"); len(got) != 1 || string(got[0].Payload) != "r1" {
		t.Fatalf("retained: %+v", got)
	}
	b.b.mu.Lock()
	if len(b.b.sessions) != 1 || b.b.sessions["c"] == nil {
		t.Errorf("sessions: %v", b.b.sessions)
	}
	b.b.mu.Unlock()
	c, was := b.stays(5, "c", false)
	if !was {
		t.Fatal("the session is gone")
	}
	p := message(t, c, "m/2", "sent")
	if !p.Dup() || len(p.User) != 1 || len(p.SubIDs) != 1 || p.SubIDs[0] != 5 {
		t.Errorf("%+v", p)
	}
	c.Ack(p.ID)
	b.join(5, "p2").Publish("m/3", "after", 2)
	message(t, c, "m/3", "after")
	b.event("c c 2 true ")
	// One that is never taken up again ends, though nobody connected.
	c.Bye(0, mqtttest.Prop{ID: 0x11, Value: uint32(1)})
	b.gone("c")
	b.b.Close()
	b = benchOn(t, path, b.r)
	b.until("the session ends", func() bool { b.b.mu.Lock(); defer b.b.mu.Unlock(); return len(b.b.sessions) == 0 })
	b.b.Close()
	b = benchOn(t, path, b.r)
	if len(b.b.sessions) != 0 {
		t.Error("it is back")
	}
}

func TestTheFileIsRewritten(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "b.log")
	b := newBench(t, path)
	c, _ := b.stays(5, "c", true)
	granted(t, c.Subscribe("m", 1), 1)
	c.Bye(0)
	b.gone("c")
	if f := b.b.Publish(&Message{Topic: "m", Payload: []byte("waits"), QoS: 1}, ""); f != nil {
		t.Fatal(f)
	}
	for i := 0; i < 1100; i++ {
		_ = b.b.Publish(&Message{Topic: "r", Payload: []byte(fmt.Sprint(i)), Retain: true}, "")
	}
	if !b.b.log.Stale(-250 + 25) { // fewer than 100 lines
		t.Log("rewritten")
	} else {
		t.Error("the file was never rewritten")
	}
	b.b.Close()
	b = benchOn(t, path, b.r)
	if got := b.b.Retained("r"); len(got) != 1 || string(got[0].Payload) != "1099" {
		t.Errorf("%+v", got)
	}
	c, was := b.stays(5, "c", false)
	if !was {
		t.Fatal("no session")
	}
	message(t, c, "m", "waits")
}

func TestTopicFilters(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"a/#", "a", true}, {"a/#", "a/b/c", true}, {"a/+", "a/b", true}, {"a/+", "a/b/c", false}, {"a/+", "a", false}, {"a", "a/b", false},
		{"#", "+/+", true}, {"+", "#", false}, {"a/+/c", "a/#", false}, {"a/#", "a/#", true}, {"a/#", "a/+", true}, {"a", "+", false}, {"+/b", "a/b", true}, {"a//b", "a/+/b", false}, {"a/+/b", "a//b", true},
	} {
		if got := Covers(c.a, c.b); got != c.want {
			t.Errorf("Covers(%q, %q) = %v", c.a, c.b, got)
		}
	}
	if Matches("#", "$SYS/x") || Matches("+/x", "$SYS/x") || !Matches("$SYS/#", "$SYS/x") {
		t.Error("a wildcard at the start and a topic with $")
	}
}

// Whatever is sent, the parsers answer: they neither panic nor read past it.
func FuzzPackets(f *testing.F) {
	f.Add(byte(1<<4), []byte("\x00\x04MQTT\x05\xc6\x00\x0a\x05\x11\x00\x00\x00\x0a\x00\x01c\x00\x00\x01t\x00\x01p\x00\x01u\x00\x01p"))
	f.Add(byte(3<<4|2), []byte("\x00\x01a\x00\x01\x05\x26\x00\x00\x00\x00x"))
	f.Add(byte(8<<4|2), []byte("\x00\x01\x02\x0b\x07\x00\x01a\x01"))
	f.Fuzz(func(t *testing.T, first byte, body []byte) {
		_, _ = readConnect(body, time.Now())
		b := New("", &rules{set: Settings{MaxSessions: 1, MaxExpiry: time.Hour}})
		here, there := net.Pipe()
		go func() {
			buf := make([]byte, 4096)
			for {
				if _, err := there.Read(buf); err != nil {
					return
				}
			}
		}()
		for _, v := range []byte{4, 5} {
			s := &session{ID: "s", Subs: map[string]*subscription{}}
			c := &conn{b: b, nc: here, version: v, session: s, wake: make(chan struct{}, 1), done: make(chan struct{}), window: 1, aliases: map[uint16]string{}}
			s.conn = c
			_ = c.handle(first, body)
		}
		_, _ = here.Close(), there.Close()
	})
}
