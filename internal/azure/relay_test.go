package azure

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/ws/wstest"
)

type relayFixture struct {
	*busFixture
	key string
}

func newRelayFixture(t *testing.T, adjust func(*Config)) *relayFixture {
	t.Helper()
	if adjust == nil {
		adjust = func(*Config) {}
	}
	srv, _ := newTestServerWith(t, adjust)
	return relayOn(t, busFixtureOn(t, srv, "Microsoft.Relay"))
}

func relayOn(t *testing.T, b *busFixture) *relayFixture {
	b.put(t, "/hybridConnections/hc1", map[string]any{})
	return &relayFixture{b, str(b.keys(t, "/authorizationRules/"+rootManageRule)["primaryKey"])}
}

func (f *relayFixture) token(path string) string {
	return sasFor("http://"+busHost+"/"+path, rootManageRule, f.key, time.Now().Add(time.Hour))
}

func (f *relayFixture) addr() string { return f.srv.Listener.Addr().String() }

func (f *relayFixture) dial(t *testing.T, action, path, token string, h http.Header) *wstest.Conn {
	t.Helper()
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	u := "wss://" + busHost + ":4701/$hc/" + path + sep + "sb-hc-action=" + action
	if token != "" {
		u += "&sb-hc-token=" + url.QueryEscape(token)
	}
	return wstest.Dial(t, f.addr(), u, h)
}

func (f *relayFixture) listener(t *testing.T) *wstest.Conn {
	t.Helper()
	n := f.count(t)
	c := f.dial(t, "listen", "hc1", f.token("hc1"), nil)
	if !c.Open() {
		t.Fatalf("a listener: %d", c.Response.StatusCode)
	}
	for f.count(t) == n {
		time.Sleep(time.Millisecond)
	}
	return c
}

func (f *relayFixture) count(t *testing.T) float64 {
	_, out := do(t, f.srv, "GET", f.ns+"/hybridConnections/hc1", nil)
	return out["properties"].(map[string]any)["listenerCount"].(float64)
}

func (f *relayFixture) http(t *testing.T, method, path string, h http.Header, body []byte) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, f.srv.URL+path, bytes.NewReader(body))
	req.Host = busHost
	for k, v := range h {
		req.Header[k] = v
	}
	res, err := f.srv.Client().Do(req)
	if err != nil {
		t.Error(err)
		return &http.Response{Header: http.Header{}}, ""
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Errorf("reading the answer to %s: %v", path, err)
	}
	return res, string(b)
}

func TestARequestThroughAHybridConnection(t *testing.T) {
	f := newRelayFixture(t, nil)
	l := f.listener(t)
	type answer struct {
		res  *http.Response
		body string
	}
	got := make(chan answer, 1)
	send := func(path string, h http.Header, body []byte) {
		go func() { res, b := f.http(t, "POST", path, h, body); got <- answer{res, b} }()
	}
	send("/hc1/a%20b?x=%31&sb-hc-id=9&sb-hc-token="+url.QueryEscape(f.token("hc1")), http.Header{"Authorization": {"mine"}, "X-A": {"1", "2"}, "Servicebusauthorization": {"no"}, "Te": {"x"}}, []byte("hello"))
	q := l.JSON()["request"].(map[string]any)
	heads := q["requestHeaders"].(map[string]any)
	if q["method"] != "POST" || q["requestTarget"] != "/hc1/a%20b?x=%31" || q["body"] != true || heads["Authorization"] != "mine" || heads["X-A"] != "1, 2" || heads["Via"] != "1.1 "+busHost {
		t.Errorf("the request: %v", q)
	}
	for _, h := range []string{"Servicebusauthorization", "Te", "Content-Length", "Connection", "Host"} {
		if heads[h] != nil {
			t.Errorf("%s went to the listener", h)
		}
	}
	if a := str(q["address"]); !strings.HasPrefix(a, "wss://"+busHost+":4701/$hc/hc1/a%20b?x=%31&") || strings.Contains(a, "SharedAccess") {
		t.Errorf("the address: %s", a)
	}
	if b, _ := l.Read(); string(b) != "hello" {
		t.Errorf("the body: %q", b)
	}
	l.Text(map[string]any{"response": map[string]any{"requestId": q["id"], "statusCode": 418, "body": true,
		"responseHeaders": map[string]any{"X-B": "b", "Set-Cookie": []string{"a=1", "b=2"}, "Content-Length": "99"}}})
	l.Binary([]byte("short"))
	if a := <-got; a.res.StatusCode != 418 || a.body != "short" || a.res.Header.Get("X-B") != "b" || len(a.res.Header["Set-Cookie"]) != 2 || a.res.Header.Get("Via") != "1.1 "+busHost {
		t.Errorf("the answer: %d %q %v", a.res.StatusCode, a.body, a.res.Header)
	}
	// A large request is only announced; the listener comes for it.
	big := bytes.Repeat([]byte("y"), 70<<10)
	send("/hc1", http.Header{"Authorization": {f.token("hc1")}}, big)
	q = l.JSON()["request"].(map[string]any)
	if q["method"] != nil || q["address"] == nil {
		t.Fatalf("a large request: %v", q)
	}
	if c := wstest.Dial(t, f.addr(), strings.Replace(str(q["address"]), "sb-hc-action=request", "sb-hc-action=accept", 1), nil); c.Response.StatusCode != 403 {
		t.Errorf("an address for a request, used to accept: %d", c.Response.StatusCode)
	}
	meet := wstest.Dial(t, f.addr(), str(q["address"]), nil)
	if c := wstest.Dial(t, f.addr(), str(q["address"]), nil); c.Response.StatusCode != 403 {
		t.Errorf("an address used twice: %d", c.Response.StatusCode)
	}
	full := meet.JSON()["request"].(map[string]any)
	if b, _ := meet.Read(); full["method"] != "POST" || !bytes.Equal(b, big) || full["requestHeaders"].(map[string]any)["Authorization"] != nil {
		t.Errorf("at the rendezvous: %v and %d bytes", full, len(b))
	}
	meet.Text(map[string]any{"response": map[string]any{"requestId": full["id"], "statusCode": 200, "body": true}})
	meet.Binary(big)
	if a := <-got; a.res.StatusCode != 200 || a.body != string(big) {
		t.Errorf("a large answer: %d, %d bytes", a.res.StatusCode, len(a.body))
	}
}

func TestAWebSocketThroughAHybridConnection(t *testing.T) {
	f := newRelayFixture(t, nil)
	l := f.listener(t)
	open := make(chan *wstest.Conn, 1)
	connect := func() {
		go func() {
			open <- f.dial(t, "connect", "hc1/sub?a=1", f.token("hc1"), http.Header{"Sec-Websocket-Protocol": {"one, two"}, "Sec-Websocket-Extensions": {"permessage-deflate"}, "X-A": {"1"}})
		}()
	}
	connect()
	a := l.JSON()["accept"].(map[string]any)
	heads := a["connectHeaders"].(map[string]any)
	if heads["X-A"] != "1" || heads["Sec-Websocket-Protocol"] != "one, two" || heads["Sec-Websocket-Extensions"] != nil || !strings.Contains(str(a["address"]), "/$hc/hc1/sub?a=1&") {
		t.Errorf("the offer: %v", a)
	}
	mine := wstest.Dial(t, f.addr(), str(a["address"]), http.Header{"Sec-Websocket-Protocol": {"two"}})
	c := <-open
	if !mine.Open() || !c.Open() || c.Response.Header.Get("Sec-Websocket-Protocol") != "two" {
		t.Fatalf("%d, %d %v", mine.Response.StatusCode, c.Response.StatusCode, c.Response.Header)
	}
	c.Text("ping")
	if b, _ := mine.Read(); string(b) != "ping" {
		t.Errorf("to the listener: %q", b)
	}
	mine.Binary([]byte{1, 2})
	if b, _ := c.Read(); !bytes.Equal(b, []byte{1, 2}) {
		t.Errorf("to the sender: %v", b)
	}
	c.Close(4001)
	if _, code := mine.Read(); code != 4001 {
		t.Errorf("the sender's close: %d", code)
	}
	// A listener may refuse, with a status of its own.
	connect()
	a = l.JSON()["accept"].(map[string]any)
	if no := wstest.Dial(t, f.addr(), str(a["address"])+"&sb-hc-statusCode=409&sb-hc-statusDescription=Not%20now", nil); no.Response.StatusCode != 410 {
		t.Errorf("a refusal: %d", no.Response.StatusCode)
	}
	c = <-open
	if b, _ := io.ReadAll(c.Response.Body); c.Response.StatusCode != 409 || !strings.Contains(string(b), "Not now") {
		t.Errorf("the refused sender: %d %q", c.Response.StatusCode, b)
	}
	// Deleting the hybrid connection ends what goes through it.
	connect()
	a = l.JSON()["accept"].(map[string]any)
	mine = wstest.Dial(t, f.addr(), str(a["address"]), nil)
	c = <-open
	c.Text("x")
	mine.Read()
	do(t, f.srv, "DELETE", f.ns+"/hybridConnections/hc1", nil)
	for name, one := range map[string]*wstest.Conn{"listener": l, "sender": c, "accepted": mine} {
		if _, code := one.Read(); code != 1001 {
			t.Errorf("the %s after the delete: %d", name, code)
		}
	}
}

func TestWhoMayUseAHybridConnection(t *testing.T) {
	f := newRelayFixture(t, nil)
	f.put(t, "/hybridConnections/open", map[string]any{"requiresClientAuthorization": false})
	f.put(t, "/hybridConnections/hc1/authorizationRules/rx", map[string]any{"rights": []string{"Listen"}})
	rx := str(f.keys(t, "/hybridConnections/hc1/authorizationRules/rx")["primaryKey"])
	sas := func(d time.Duration) string { return sasFor("http://"+busHost+"/hc1", "rx", rx, time.Now().Add(d)) }
	for _, one := range []struct {
		action, path, token string
		want                int
	}{
		{"listen", "hc1", "", 401}, {"listen", "hc1", sas(-time.Second), 401}, {"listen", "hc1", "x", 401},
		{"listen", "open", sas(time.Hour), 403}, {"connect", "hc1", sas(time.Hour), 403}, {"connect", "hc1", "", 401},
		{"listen", "none", f.token("none"), 404}, {"wave", "hc1", f.token("hc1"), 400},
		{"listen", "open", "", 401}, {"connect", "open", "", 502}, {"connect", "hc1", f.token("hc1"), 502}, {"listen", "hc1", sas(time.Hour), 101},
	} {
		if c := f.dial(t, one.action, one.path, one.token, nil); c.Response.StatusCode != one.want {
			t.Errorf("%s on %s: %d, want %d", one.action, one.path, c.Response.StatusCode, one.want)
		}
	}
	if res, _ := f.http(t, "GET", "/hc1", http.Header{"Servicebusauthorization": {sas(time.Hour)}}, nil); res.StatusCode != 403 {
		t.Errorf("a listener's token sends: %d", res.StatusCode)
	}
	if res, _ := f.http(t, "GET", "/$hc/hc1?sb-hc-action=listen", nil, nil); res.StatusCode != 400 {
		t.Errorf("no WebSocket: %d", res.StatusCode)
	}
	// With no proof asked for, Authorization is the sender's own.
	l := f.dial(t, "listen", "open", f.token("open"), nil)
	done := make(chan int, 1)
	go func() {
		res, _ := f.http(t, "GET", "/open", http.Header{"Authorization": {"mine"}}, nil)
		done <- res.StatusCode
	}()
	q := l.JSON()["request"].(map[string]any)
	if q["requestHeaders"].(map[string]any)["Authorization"] != "mine" || q["body"] != false {
		t.Errorf("an anonymous request: %v", q)
	}
	l.Text(map[string]any{"response": map[string]any{"requestId": q["id"], "statusCode": 200}})
	if code := <-done; code != 200 {
		t.Error(code)
	}
	// A listener's token ends its channel, unless it is renewed.
	a, b, c := f.dial(t, "listen", "hc1", sas(1500*time.Millisecond), nil), f.dial(t, "listen", "hc1", sas(1500*time.Millisecond), nil), f.dial(t, "listen", "hc1", sas(time.Hour), nil)
	b.Text(map[string]any{"renewToken": map[string]any{"token": sas(time.Hour)}})
	c.Text(map[string]any{"renewToken": map[string]any{"token": "x"}})
	if _, code := c.Read(); code != 1008 {
		t.Errorf("a bad renewal: %d", code)
	}
	if _, code := a.Read(); code != 1008 {
		t.Errorf("after the token ended: %d", code)
	}
	time.Sleep(300 * time.Millisecond)
	b.Close(1000)
	if _, code := b.Read(); code != 1000 {
		t.Errorf("a renewed one was ended: %d", code)
	}
	f.put(t, "/networkRuleSets/default", map[string]any{"defaultAction": "Deny"})
	if c := f.dial(t, "listen", "hc1", f.token("hc1"), nil); c.Response.StatusCode != 403 {
		t.Errorf("a closed network: %d", c.Response.StatusCode)
	}
}

func TestEntraRolesOnRelay(t *testing.T) {
	f := newRelayFixture(t, func(c *Config) { c.EnforceIAM = true })
	const who = "11111111-2222-3333-4444-555555555555"
	try := func(action, aud string) int {
		return f.dial(t, action, "hc1", "Bearer "+entraToken(aud, who, time.Now().Add(time.Hour)), nil).Response.StatusCode
	}
	if a, b := try("listen", relayAud), try("listen", "https://storage.azure.com"); a != 403 || b != 401 {
		t.Errorf("with no role %d, for something else %d", a, b)
	}
	assign(t, f.srv, f.ns+"/hybridConnections/hc1", "26e0b698-aa6d-4085-9386-aadae190014d", who) // Azure Relay Listener
	if a, b := try("connect", relayAud), try("listen", relayAud); a != 403 || b != 101 {
		t.Errorf("a listener: connect %d, listen %d", a, b)
	}
}

func TestARelayInARM(t *testing.T) {
	f := newRelayFixture(t, nil)
	p := f.put(t, "/hybridConnections/hc2", map[string]any{"userMetadata": "m", "listenerCount": 9})
	if p["requiresClientAuthorization"] != true || p["createdAt"] == nil || p["userMetadata"] != "m" {
		t.Errorf("a hybrid connection: %v", p)
	}
	if n := f.count(t); n != 0 {
		t.Errorf("%v listeners", n)
	}
	for path, one := range map[string]struct {
		props map[string]any
		want  string
	}{
		"/hybridConnections/hc2":   {map[string]any{"requiresClientAuthorization": false}, "cannot be changed"},
		"/hybridConnections/a%20b": {nil, "hybrid connection"},
		"/hybridConnections/long":  {map[string]any{"userMetadata": strings.Repeat("x", 1025)}, "1024"},
		"/wcfRelays/w":             {nil, "net.tcp"},
	} {
		if code, out := do(t, f.srv, "PUT", f.ns+path, map[string]any{"properties": one.props}); code != 400 || !strings.Contains(message(out), one.want) {
			t.Errorf("%s: %d %s", path, code, message(out))
		}
	}
	if code, _ := do(t, f.srv, "PUT", f.rg+"/providers/Microsoft.Relay/namespaces/nsother", map[string]any{"location": "eastus", "sku": map[string]any{"name": "Premium"}}); code != 400 {
		t.Errorf("a tier Relay does not have: %d", code)
	}
}

// EVENT GRID to a hybrid connection's listener.
func TestEventsArriveAtAListener(t *testing.T) {
	f := newEventGridFixture(t)
	r := relayOn(t, busFixtureOn(t, f.srv, "Microsoft.Relay"))
	dest := func(path string) map[string]any {
		return map[string]any{"destination": map[string]any{"endpointType": "HybridConnection", "properties": map[string]any{"resourceId": r.ns + path,
			"deliveryAttributeMappings": []any{map[string]any{"name": "X-Team", "type": "Static", "properties": map[string]any{"value": "blue", "isSecret": false}}}}}}
	}
	f.subscribe(t, f.scoped("torelay"), dest("/hybridConnections/hc1"))
	attempt := func() egOutcome {
		res, _ := f.az.store.Get(f.scoped("torelay"))
		sub, _ := f.az.parseSubscription(res)
		return f.az.attempt(sub, &egPending{Event: []byte(`{"id":"1"}`), EventType: "x"})
	}
	if o := attempt(); o.ok || !o.retry {
		t.Errorf("with no listener: %+v", o)
	}
	l := r.listener(t)
	for status, ok := range map[int]bool{200: true, 500: false} {
		got := make(chan egOutcome, 1)
		go func() { got <- attempt() }()
		q := l.JSON()["request"].(map[string]any)
		heads := q["requestHeaders"].(map[string]any)
		if b, _ := l.Read(); string(b) != `[{"id":"1"}]` || q["method"] != "POST" || q["requestTarget"] != "/hc1" || heads["Aeg-Event-Type"] != "Notification" || heads["X-Team"] != "blue" {
			t.Errorf("%s %v", b, q)
		}
		l.Text(map[string]any{"response": map[string]any{"requestId": q["id"], "statusCode": status}})
		if o := <-got; o.ok != ok || o.retry == ok {
			t.Errorf("answered %d: %+v", status, o)
		}
	}
	r.put(t, "/networkRuleSets/default", map[string]any{"defaultAction": "Deny"})
	if o := attempt(); o.ok || o.name != "Forbidden" {
		t.Errorf("a closed network: %+v", o)
	}
	if code, out := do(t, f.srv, "PUT", f.scoped("bad"), map[string]any{"properties": dest("/hybridConnections/none")}); code != 400 || !strings.Contains(message(out), "must be a Relay hybrid connection") {
		t.Errorf("%d %s", code, message(out))
	}
}
