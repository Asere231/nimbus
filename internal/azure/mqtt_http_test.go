package azure

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/mqtt/mqtttest"
	"github.com/Asere231/nimbus/internal/ws/wstest"
)

const mqttUser = "11111111-2222-3333-4444-555555555555"

func (f *mqttFixture) http(t *testing.T, method, path, token, body string, header map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, f.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = f.host + ":4701"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res, string(raw)
}

func TestAMessagePublishedOverHTTP(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	f.put(t, "topicSpaces/all", map[string]any{"topicTemplates": []any{"a/#"}})
	c := f.joinWithToken(t, mqttUser)
	suback(t, c.Subscribe("a/#", 1|8), 1)
	tok := f.token(mqttUser)
	user := base64.StdEncoding.EncodeToString([]byte(`[{"k":"1"},{"k":"2"}]`))
	res, body := f.http(t, "POST", "/mqtt/messages?topic=a%2Fb%20c&api-version=2025-02-15-preview", tok, "hi", map[string]string{
		"Content-Type": "text/plain", "mqtt-response-topic": "a%2Fr", "mqtt-correlation-data": "aWQ=", "mqtt-user-properties": user,
		"mqtt-message-expiry-interval": "100", "mqtt-payload-format-indicator": "1"})
	if res.StatusCode != 204 || body != "" {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	p := gets(t, c, "a/b c", "hi")
	if p.QoS() != 1 || p.Retain() || p.Props[0x03] != "text/plain" || p.Props[0x08] != "a/r" || p.Props[0x09] != "id" || p.Props[0x01] != byte(1) || p.Props[0x02] == nil || len(p.User) != 2 || p.User[1][1] != "2" {
		t.Errorf("%+v", p)
	}
	c.Ack(p.ID)
	// The query is asked before the header.
	f.http(t, "POST", "/mqtt/messages?topic=a/q&qos=0&retain=1", tok, "x", map[string]string{"mqtt-qos": "1", "mqtt-retain": "0"})
	if p := gets(t, c, "a/q", "x"); p.QoS() != 0 || !p.Retain() {
		t.Errorf("%+v", p)
	}
	f.http(t, "POST", "/mqtt/messages?topic=a/q", tok, "x", map[string]string{"mqtt-qos": "0", "mqtt-retain": "1"})
	if p := gets(t, c, "a/q", "x"); p.QoS() != 0 || !p.Retain() {
		t.Errorf("%+v", p)
	}
	for _, bad := range []struct {
		status      int
		path, token string
		header      map[string]string
	}{
		{401, "/mqtt/messages?topic=a/b", "", nil},
		{401, "/mqtt/messages?topic=a/b", entraToken("https://management.azure.com/", mqttUser, time.Now().Add(time.Hour)), nil},
		{403, "/mqtt/messages?topic=b", tok, nil},
		{400, "/mqtt/messages", tok, nil},
		{400, "/mqtt/messages?topic=a/%23", tok, nil},
		{400, "/mqtt/messages?topic=a&qos=2", tok, nil},
		{400, "/mqtt/messages?topic=a&retain=yes", tok, nil},
		{400, "/mqtt/messages?topic=a", tok, map[string]string{"mqtt-payload-format-indicator": "2"}},
		{400, "/mqtt/messages?topic=a", tok, map[string]string{"mqtt-correlation-data": "!"}},
		{400, "/mqtt/messages?topic=a", tok, map[string]string{"mqtt-user-properties": "e30="}},
		{400, "/mqtt/messages?topic=a", tok, map[string]string{"mqtt-message-expiry-interval": "-1"}},
		{400, "/mqtt/messages?topic=a", tok, map[string]string{"mqtt-response-topic": "a/+"}},
		{404, "/mqtt/other", tok, nil},
	} {
		if res, body := f.http(t, "POST", bad.path, bad.token, "x", bad.header); res.StatusCode != bad.status {
			t.Errorf("%s %v: %d %s", bad.path, bad.header, res.StatusCode, body)
		}
	}
	if res, _ := f.http(t, "POST", "/mqtt/messages?topic=a", tok, strings.Repeat("x", 1<<20+1), nil); res.StatusCode != 413 {
		t.Errorf("over 1 MB: %d", res.StatusCode)
	}
	c.Quiet()
}

func TestRetainedMessagesAreReadOverHTTP(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	f.put(t, "topicSpaces/all", map[string]any{"topicTemplates": []any{"r/#"}})
	tok := f.token(mqttUser)
	for _, n := range []string{"3", "1", "2"} {
		f.http(t, "POST", "/mqtt/messages?retain=1&topic=r/"+n, tok, "body "+n, map[string]string{"mqtt-message-expiry-interval": "1000"})
	}
	res, body := f.http(t, "GET", "/mqtt/retainedMessages/message?topic=r%2F1", tok, "", nil)
	h := res.Header
	if res.StatusCode != 200 || body != "body 1" || h.Get("x-ms-mqtt-topic") != "r/1" || h.Get("x-ms-mqtt-qos") != "1" || h.Get("x-ms-mqtt-size") == "" || h.Get("x-ms-mqtt-expiry") == "" || h.Get("x-ms-mqtt-last-modified") == "" {
		t.Errorf("%d %q %v", res.StatusCode, body, h)
	}
	var topics []string
	next := "/mqtt/retainedMessages?maxResults=2&topicFilter=" + url.QueryEscape("r/+")
	for pages := 0; next != ""; pages++ {
		if pages == 3 {
			t.Fatal("the pages do not end")
		}
		res, body := f.http(t, "GET", next, tok, "", nil)
		var out struct {
			NextLink         *string
			RetainedMessages []map[string]any
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil || res.StatusCode != 200 {
			t.Fatalf("%d %s", res.StatusCode, body)
		}
		for _, m := range out.RetainedMessages {
			topics = append(topics, str(m["topic"]))
			if m["qos"] != 1.0 || m["size"] == nil || m["expiry"] == nil || m["lastModifiedTime"] == nil {
				t.Errorf("%v", m)
			}
		}
		next = ""
		if out.NextLink != nil {
			u, _ := url.Parse(*out.NextLink)
			if u.Host != f.host+":4701" {
				t.Errorf("nextLink %s", *out.NextLink)
			}
			next = u.RequestURI()
		}
	}
	if strings.Join(topics, " ") != "r/1 r/2 r/3" {
		t.Errorf("%v", topics)
	}
	for path, want := range map[string]int{
		"/mqtt/retainedMessages/message?topic=r/9": 404, "/mqtt/retainedMessages/message?topic=r/%2B": 400, "/mqtt/retainedMessages/message?topic=x": 403,
		"/mqtt/retainedMessages?topicFilter=x": 403, "/mqtt/retainedMessages": 400, "/mqtt/retainedMessages?topicFilter=r/1&maxResults=101": 400, "/mqtt/retainedMessages?continuationToken=!": 400,
	} {
		if res, body := f.http(t, "GET", path, tok, "", nil); res.StatusCode != want {
			t.Errorf("%s: %d %s", path, res.StatusCode, body)
		}
	}
}

// overWebSocket is a client's end of a stream carried in binary frames.
func overWebSocket(c *wstest.Conn) net.Conn {
	near, far := net.Pipe()
	go func() {
		buf := make([]byte, 1000)
		for {
			n, err := far.Read(buf)
			if err != nil {
				c.Close(1000)
				return
			}
			c.Binary(buf[:n])
		}
	}()
	go func() {
		defer far.Close()
		for {
			data, closed := c.Read()
			if closed != 0 {
				return
			}
			if _, err := far.Write(data); err != nil {
				return
			}
		}
	}()
	return near
}

func TestMQTTOverAWebSocket(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	f.put(t, "topicSpaces/all", map[string]any{"topicTemplates": []any{"a"}})
	c := wstest.Dial(t, f.srv.Listener.Addr().String(), "wss://"+f.host+":4701/mqtt", http.Header{"Sec-WebSocket-Protocol": {"mqtt"}})
	if !c.Open() || c.Response.Header.Get("Sec-WebSocket-Protocol") != "mqtt" {
		t.Fatalf("%v", c.Response)
	}
	m := mqtttest.New(t, overWebSocket(c), 5)
	if p := m.Connect(mqtttest.Login{ID: "w", Clean: true, Props: entraLogin(f.token(mqttUser))}); p.Type != mqtttest.Connack || p.Code != 0 {
		t.Fatalf("%+v", p)
	}
	suback(t, m.Subscribe("a", 0), 0)
	m.Publish("a", "over a WebSocket", 0)
	gets(t, m, "a", "over a WebSocket")
	f.configure(t, map[string]any{"state": "Disabled"}) // which closes no port here
	if p := m.Next(); p.Type != mqtttest.Disconnect || p.Code != 0x8B {
		t.Errorf("%+v", p)
	}
}

// What the namespace's own rules on where a request may come from say holds
// for its broker as well.
func TestTheBrokerHoldsToTheNamespacesNetworkRules(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	f.put(t, "topicSpaces/all", map[string]any{"topicTemplates": []any{"a"}})
	ns := f.namespace(nil)
	ns["properties"].(map[string]any)["publicNetworkAccess"] = "Disabled"
	mustPut(t, f.srv, f.id, ns)
	if p := f.dial(t, 5, nil).Connect(mqtttest.Login{ID: "w", Clean: true, Props: entraLogin(f.token(mqttUser))}); p.Code != 0x87 {
		t.Errorf("%+v", p)
	}
	if res, _ := f.http(t, "POST", "/mqtt/messages?topic=a", f.token(mqttUser), "x", nil); res.StatusCode != 403 {
		t.Errorf("%d", res.StatusCode)
	}
}

func TestWhatANamespaceIsMadeWithCannotBeDeleted(t *testing.T) {
	f := newBusFixture(t, nil)
	if code, out := do(t, f.srv, "DELETE", f.ns+"/authorizationRules/"+rootManageRule, nil); code != 400 {
		t.Errorf("the root rule: %d %v", code, out)
	}
	srv, _ := newTestServer(t)
	h := busFixtureOn(t, srv, "Microsoft.EventHub")
	h.put(t, "/eventhubs/h1", map[string]any{})
	if code, out := do(t, srv, "DELETE", h.ns+"/eventhubs/h1/consumergroups/$Default", nil); code != 400 {
		t.Errorf("$Default: %d %v", code, out)
	}
}
