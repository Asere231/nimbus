package azure

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/mqtt/mqtttest"
)

type mqttFixture struct {
	*egFixture
	id, host string
	port     int
	ca       *testCA
}

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T, name string) *testCA {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &testCA{cert, key}
}

func (c *testCA) pem() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.cert.Raw}))
}

// issue makes a client's certificate. adjust may add names to it.
func (c *testCA) issue(t *testing.T, cn string, adjust func(*x509.Certificate)) *tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	if adjust != nil {
		adjust(tpl)
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func testTLS(t *testing.T, az *Server) *tls.Config {
	t.Helper()
	certs, err := core.EnsureCerts(t.TempDir(), DNSNames()...)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := certs.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	minter, err := core.NewMinter(certs)
	if err != nil {
		t.Fatal(err)
	}
	cfg.GetCertificate = az.GetCertificate(minter)
	return cfg
}

func newMQTTFixture(t *testing.T, config map[string]any, adjust func(*Config)) *mqttFixture {
	t.Helper()
	f := &mqttFixture{port: freeTestPort(t), ca: newTestCA(t, "fleet")}
	srv, _ := newTestServerWith(t, func(c *Config) {
		c.MQTTPort = f.port
		if adjust != nil {
			adjust(c)
		}
	})
	f.egFixture = newEventGridFixtureOn(t, srv)
	f.az.SetTLS(testTLS(t, f.az))
	t.Cleanup(f.az.closeMessaging)
	f.id = f.rg + "/providers/Microsoft.EventGrid/namespaces/ns1"
	f.configure(t, config)
	f.put(t, "caCertificates/fleet", map[string]any{"encodedCertificate": f.ca.pem()})
	return f
}

func (f *mqttFixture) namespace(config map[string]any) map[string]any {
	c := map[string]any{"state": "Enabled"}
	for k, v := range config {
		c[k] = v
	}
	return map[string]any{"location": "East US", "identity": map[string]any{"type": "SystemAssigned"}, "properties": map[string]any{"topicSpacesConfiguration": c}}
}

func (f *mqttFixture) configure(t *testing.T, config map[string]any) {
	t.Helper()
	mustPut(t, f.srv, f.id, f.namespace(config))
	_, got := do(t, f.srv, "GET", f.id, nil)
	f.host = str(got["properties"].(map[string]any)["topicSpacesConfiguration"].(map[string]any)["hostname"])
}

func (f *mqttFixture) put(t *testing.T, child string, props map[string]any) {
	t.Helper()
	mustPut(t, f.srv, f.id+"/"+child, map[string]any{"properties": props})
}

// client makes a client whose certificate's subject is its name.
func (f *mqttFixture) client(t *testing.T, name string, attributes map[string]any) {
	t.Helper()
	f.put(t, "clients/"+name, map[string]any{"attributes": attributes,
		"clientCertificateAuthentication": map[string]any{"validationScheme": "SubjectMatchesAuthenticationName"}})
}

// open lets every client use a topic space of these templates.
func (f *mqttFixture) open(t *testing.T, templates ...any) {
	t.Helper()
	f.put(t, "topicSpaces/all", map[string]any{"topicTemplates": templates})
	for _, p := range []string{"Publisher", "Subscriber"} {
		f.put(t, "permissionBindings/"+p, map[string]any{"clientGroupName": "$all", "topicSpaceName": "all", "permission": p})
	}
}

func (f *mqttFixture) dial(t *testing.T, version byte, cert *tls.Certificate) *mqtttest.Conn {
	t.Helper()
	cfg := &tls.Config{ServerName: f.host, InsecureSkipVerify: true}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	c, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", f.port), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return mqtttest.New(t, c, version)
}

// join connects a client that proves itself with its certificate.
func (f *mqttFixture) join(t *testing.T, name string) *mqtttest.Conn {
	t.Helper()
	c := f.dial(t, 5, f.ca.issue(t, name, nil))
	if p := c.Connect(mqtttest.Login{ID: name, Clean: true, Username: name}); p.Code != 0 || p.Type != mqtttest.Connack {
		t.Fatalf("%s: %+v", name, p)
	}
	return c
}

func (f *mqttFixture) token(who string) string {
	return entraToken("https://eventgrid.azure.net/", who, time.Now().Add(time.Hour))
}

func entraLogin(token string) []mqtttest.Prop {
	return []mqtttest.Prop{{ID: 0x15, Value: "OAUTH2-JWT"}, {ID: 0x16, Value: []byte(token)}}
}

func (f *mqttFixture) joinWithToken(t *testing.T, who string) *mqtttest.Conn {
	t.Helper()
	c := f.dial(t, 5, nil)
	if p := c.Connect(mqtttest.Login{ID: who, Clean: true, Props: entraLogin(f.token(who))}); p.Code != 0 || p.Type != mqtttest.Connack {
		t.Fatalf("%s: %+v", who, p)
	}
	return c
}

func suback(t *testing.T, p mqtttest.Packet, code byte) {
	t.Helper()
	if p.Type != mqtttest.Suback || p.Codes[0] != code {
		t.Fatalf("SUBACK %+v, wanted 0x%02X", p, code)
	}
}

// sent publishes with quality of service 1 and answers the reason code.
func sent(c *mqtttest.Conn, topic, body string, props ...mqtttest.Prop) byte {
	c.T.Helper()
	c.Publish(topic, body, 2, props...)
	p := c.Next()
	if p.Type != mqtttest.Puback {
		c.T.Fatalf("no PUBACK: %+v", p)
	}
	return p.Code
}

func gets(t *testing.T, c *mqtttest.Conn, topic, body string) mqtttest.Packet {
	t.Helper()
	p := c.Next()
	if p.Type != mqtttest.Publish || p.Topic != topic || string(p.Payload) != body {
		t.Fatalf("%+v %q", p, p.Payload)
	}
	return p
}

func TestTwoDevicesTalkThroughANamespace(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	if f.host != "ns1.eastus-1.ts.eventgrid.nimbus.localhost" {
		t.Fatal(f.host)
	}
	f.client(t, "car1", nil)
	f.client(t, "car2", nil)
	f.open(t, "cars/#")
	one, two := f.join(t, "car1"), f.join(t, "car2")
	state := two.Net.(*tls.Conn).ConnectionState()
	if err := state.PeerCertificates[0].VerifyHostname(f.host); err != nil {
		t.Error(err)
	}
	suback(t, two.Subscribe("cars/+/speed", 1), 1)
	if code := sent(one, "cars/car1/speed", "88"); code != 0 {
		t.Fatalf("0x%02X", code)
	}
	gets(t, two, "cars/car1/speed", "88")
	if code := sent(one, "boats/1", "x"); code != 0x87 {
		t.Errorf("a topic in no topic space: 0x%02X", code)
	}
	suback(t, two.Subscribe("#", 1), 0x87) // more than the topic space has
	// Without the hostname in the handshake there is no telling whose it is.
	c, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", f.port), &tls.Config{ServerName: "other.eastus-1.ts.eventgrid.nimbus.localhost", InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	if p := mqtttest.New(t, c, 5).Connect(mqtttest.Login{ID: "x"}); p.Type != 0 {
		t.Errorf("%+v", p)
	}
	for _, h := range f.az.DataPlaneHosts() {
		if h == f.host {
			return
		}
	}
	t.Error("containers cannot resolve the broker's name")
}

func TestHowAClientProvesItself(t *testing.T) {
	many := map[string]any{"maximumClientSessionsPerAuthenticationName": 100}
	f := newMQTTFixture(t, many, nil)
	try := func(cert *tls.Certificate, username string) byte {
		t.Helper()
		p := f.dial(t, 5, cert).Connect(mqtttest.Login{ID: "s" + newUUID(), Clean: true, Username: username})
		if p.Type != mqtttest.Connack {
			t.Fatalf("%+v", p)
		}
		return p.Code
	}
	ip := net.ParseIP("10.1.2.3")
	uri, _ := url.Parse("urn:dev:1")
	good := map[string]struct {
		scheme string
		cert   *tls.Certificate
	}{
		"cn1":            {"SubjectMatchesAuthenticationName", f.ca.issue(t, "cn1", nil)},
		"CN=full":        {"SubjectMatchesAuthenticationName", f.ca.issue(t, "full", nil)},
		"a.example.com":  {"DnsMatchesAuthenticationName", f.ca.issue(t, "x", func(c *x509.Certificate) { c.DNSNames = []string{"b.example.com", "a.example.com"} })},
		"urn:dev:1":      {"UriMatchesAuthenticationName", f.ca.issue(t, "x", func(c *x509.Certificate) { c.URIs = []*url.URL{uri} })},
		"10.1.2.3":       {"IpMatchesAuthenticationName", f.ca.issue(t, "x", func(c *x509.Certificate) { c.IPAddresses = []net.IP{ip} })},
		"me@example.com": {"EmailMatchesAuthenticationName", f.ca.issue(t, "x", func(c *x509.Certificate) { c.EmailAddresses = []string{"me@example.com"} })},
	}
	n := 0
	for name, c := range good {
		n++
		f.put(t, fmt.Sprintf("clients/c%d", n), map[string]any{"authenticationName": name, "clientCertificateAuthentication": map[string]any{"validationScheme": c.scheme}})
		if code := try(c.cert, strings.ToUpper(name)); code != 0 {
			t.Errorf("%s: 0x%02X", c.scheme, code)
		}
		if code := try(f.ca.issue(t, "another", nil), name); code != 0x87 {
			t.Errorf("%s, with another name in the certificate: 0x%02X", c.scheme, code)
		}
	}
	if code := try(newTestCA(t, "fleet").issue(t, "cn1", nil), "cn1"); code != 0x87 {
		t.Errorf("signed by a CA the namespace does not have: 0x%02X", code)
	}
	if code := try(f.ca.issue(t, "cn1", func(c *x509.Certificate) { c.NotAfter = time.Now().Add(-time.Minute) }), "cn1"); code != 0x87 {
		t.Errorf("expired: 0x%02X", code)
	}
	if code := try(nil, "cn1"); code != 0x87 {
		t.Errorf("no certificate: 0x%02X", code)
	}
	if code := try(f.ca.issue(t, "cn1", nil), ""); code != 0x87 {
		t.Errorf("no username, and nowhere else to look: 0x%02X", code)
	}

	// Thumbprints, of a certificate nobody has to have signed.
	self := newTestCA(t, "self").issue(t, "whatever", nil)
	one, two := sha1.Sum(self.Certificate[0]), sha256.Sum256(self.Certificate[0])
	for _, print := range []string{strings.ToUpper(hex.EncodeToString(one[:])), hex.EncodeToString(two[:])} {
		f.put(t, "clients/thumb", map[string]any{"clientCertificateAuthentication": map[string]any{"validationScheme": "ThumbprintMatch", "allowedThumbprints": []any{"00", print}}})
		if code := try(self, "thumb"); code != 0 {
			t.Errorf("0x%02X", code)
		}
	}
	old := f.ca.issue(t, "x", func(c *x509.Certificate) { c.NotAfter = time.Now().Add(-time.Minute) })
	two = sha256.Sum256(old.Certificate[0])
	f.put(t, "clients/old", map[string]any{"clientCertificateAuthentication": map[string]any{"validationScheme": "ThumbprintMatch", "allowedThumbprints": []any{hex.EncodeToString(two[:])}}})
	if code := try(old, "old"); code != 0x87 {
		t.Errorf("expired, by its thumbprint: 0x%02X", code)
	}
	mustPatch(t, f, "clients/thumb", map[string]any{"state": "Disabled"})
	if code := try(self, "thumb"); code != 0x87 {
		t.Errorf("disabled: 0x%02X", code)
	}
	mustPatch(t, f, "clients/thumb", map[string]any{"state": "Enabled"})
	if code := try(f.ca.issue(t, "thumb", nil), "thumb"); code != 0x87 {
		t.Errorf("another thumbprint: 0x%02X", code)
	}
	// The name in the certificate, when the namespace says so.
	f.configure(t, map[string]any{"maximumClientSessionsPerAuthenticationName": 100, "clientAuthentication": map[string]any{"alternativeAuthenticationNameSources": []any{"ClientCertificateDns", "ClientCertificateSubject"}}})
	if code := try(good["a.example.com"].cert, ""); code != 0 {
		t.Errorf("a name in the certificate: 0x%02X", code)
	}
	if code := try(good["cn1"].cert, ""); code != 0 {
		t.Errorf("a name in its second source: 0x%02X", code)
	}
}

func TestADisabledOrDeletedClientIsDisconnected(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	for i, change := range []func(){
		func() {
			mustPatch(t, f, "clients/dev", map[string]any{"state": "Disabled"})
		},
		func() { do(t, f.srv, "DELETE", f.id+"/clients/dev", nil) },
		func() { do(t, f.srv, "DELETE", f.id+"/permissionBindings/Subscriber", nil) },
		func() { f.configure(t, map[string]any{"state": "Disabled"}) },
	} {
		f.open(t, "a/#")
		do(t, f.srv, "DELETE", f.id+"/clients/dev", nil)
		f.client(t, "dev", nil)
		c := f.join(t, "dev")
		suback(t, c.Subscribe("a/1", 0), 0)
		change()
		want := byte(0x87)
		if i == 3 {
			want = 0x8B
		}
		if p := c.Next(); p.Type != mqtttest.Disconnect || p.Code != want {
			t.Errorf("change %d: %+v", i, p)
		}
	}
}

func mustPatch(t *testing.T, f *mqttFixture, child string, props map[string]any) {
	t.Helper()
	if code, out := do(t, f.srv, "PATCH", f.id+"/"+child, map[string]any{"properties": props}); code >= 300 {
		t.Fatalf("%d %v", code, out)
	}
}

func TestGroupsAndTemplatesDecide(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	f.client(t, "a1", map[string]any{"floor": 3, "sensors": []any{"heat", "motion"}, "bad": "x/y"})
	f.client(t, "a2", map[string]any{"floor": 7})
	f.put(t, "clientGroups/low", map[string]any{"query": "attributes.floor < 5"})
	f.put(t, "topicSpaces/own", map[string]any{"topicTemplates": []any{
		"own/${client.authenticationName}/#", "floors/${client.attributes.floor}/x", "s/${client.attributes.sensors|-raw}", "bad/${client.attributes.bad}/#", "none/${client.attributes.none}"}})
	f.put(t, "permissionBindings/own-pub", map[string]any{"clientGroupName": "low", "topicSpaceName": "own", "permission": "Publisher"})
	one, two := f.join(t, "a1"), f.join(t, "a2")
	for topic, want := range map[string]byte{
		"own/a1/deep/er": 0, "own/a2/x": 0x87, "floors/3/x": 0, "floors/7/x": 0x87, "s/heat-raw": 0, "s/motion-raw": 0, "s/cold-raw": 0x87, "s/heat": 0x87, "bad/x/y": 0x87, "none/": 0x87,
	} {
		if got := sent(one, topic, "m"); got != want {
			t.Errorf("%s: 0x%02X, wanted 0x%02X", topic, got, want)
		}
	}
	if got := sent(two, "own/a2/x", "m"); got != 0x87 {
		t.Errorf("a client outside the group: 0x%02X", got)
	}
	suback(t, one.Subscribe("own/a1/x", 0), 0x87) // it may publish, not subscribe
}

func TestATokensClientHasTheRolesOfItsPrincipal(t *testing.T) {
	const pub, both = "11111111-2222-3333-4444-555555555555", "22222222-2222-3333-4444-555555555555"
	f := newMQTTFixture(t, nil, func(c *Config) { c.EnforceIAM = true })
	f.put(t, "topicSpaces/one", map[string]any{"topicTemplates": []any{"one/#"}})
	f.put(t, "topicSpaces/two", map[string]any{"topicTemplates": []any{"two/#"}})
	const publisher, subscriber = "a12b0b94-b317-4dcd-84a8-502ce99884c6", "4b0f2fd7-60b4-4eca-896f-4435034f8bf5"
	assign(t, f.srv, f.id+"/topicSpaces/one", publisher, pub)
	assign(t, f.srv, f.id, publisher, both)
	assign(t, f.srv, f.id, subscriber, both)
	p, b := f.joinWithToken(t, pub), f.joinWithToken(t, both)
	if a, z := sent(p, "one/x", "m"), sent(p, "two/x", "m"); a != 0 || z != 0x87 {
		t.Errorf("0x%02X 0x%02X", a, z)
	}
	suback(t, p.Subscribe("one/x", 0), 0x87)
	suback(t, b.Subscribe("two/+", 0), 0)
	if a := sent(b, "two/x", "m"); a != 0 {
		t.Errorf("0x%02X", a)
	}
	gets(t, b, "two/x", "m")
	if a := sent(b, "three/x", "m"); a != 0x87 {
		t.Errorf("in no topic space: 0x%02X", a)
	}
	for name, token := range map[string]string{
		"another audience": entraToken("https://management.azure.com/", pub, time.Now().Add(time.Hour)),
		"expired":          entraToken("https://eventgrid.azure.net", pub, time.Now().Add(-time.Hour)),
		"nonsense":         "junk",
	} {
		if p := f.dial(t, 5, nil).Connect(mqtttest.Login{ID: "x", Props: entraLogin(token)}); p.Code != 0x87 {
			t.Errorf("%s: %+v", name, p)
		}
	}
	if p := f.dial(t, 5, nil).Connect(mqtttest.Login{ID: "x", Props: []mqtttest.Prop{{ID: 0x15, Value: "CUSTOM-JWT"}, {ID: 0x16, Value: []byte("x")}}}); p.Code != 0x8C {
		t.Errorf("%+v", p)
	}
	// Without --enforce-iam it needs no role, and a topic space all the same.
	f = newMQTTFixture(t, nil, nil)
	f.put(t, "topicSpaces/one", map[string]any{"topicTemplates": []any{"one/#"}})
	c := f.joinWithToken(t, pub)
	if a, z := sent(c, "one/x", "m"), sent(c, "two/x", "m"); a != 0 || z != 0x87 {
		t.Errorf("0x%02X 0x%02X", a, z)
	}
}

func TestMessagesAreRouted(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	f.client(t, "car1", map[string]any{"type": "van", "tags": []any{"a", "b"}})
	f.open(t, "cars/#")
	custom := f.rg + "/providers/Microsoft.EventGrid/topics/routed"
	mustPut(t, f.srv, custom, map[string]any{"location": "eastus", "properties": map[string]any{"inputSchema": "CloudEventSchemaV1_0"}})
	f.subscribe(t, custom+"/providers/Microsoft.EventGrid/eventSubscriptions/s", map[string]any{"eventDeliverySchema": "CloudEventSchemaV1_0", "destination": queueDest(f.acct, "kv")})
	f.configure(t, map[string]any{"routeTopicResourceId": custom, "routingEnrichments": map[string]any{
		"static": []any{map[string]any{"key": "ns", "valueType": "String", "value": "prod"}},
		"dynamic": []any{map[string]any{"key": "who", "value": "${client.authenticationName}"}, map[string]any{"key": "kind", "value": "${client.attributes.type}"},
			map[string]any{"key": "tags", "value": "${client.attributes.tags}"}, map[string]any{"key": "none", "value": "${client.attributes.none}"},
			map[string]any{"key": "topic", "value": "${mqtt.message.topicName}"}, map[string]any{"key": "resp", "value": "${mqtt.message.responseTopic}"},
			map[string]any{"key": "corr", "value": "${mqtt.message.correlationData}"}, map[string]any{"key": "pfi", "value": "${mqtt.message.pfi}"},
			map[string]any{"key": "up", "value": "${mqtt.message.userProperties.k}"}, map[string]any{"key": "upq", "value": "${mqtt.message.userProperties['a b\\'c']}"}}}})
	c := f.join(t, "car1")
	event := func() map[string]any {
		t.Helper()
		got := f.messages(t, "kv")
		if len(got) != 1 {
			t.Fatalf("%d events: %v", len(got), got)
		}
		return got[0]
	}
	sent(c, "cars/1", "\x00\x01", mqtttest.Prop{ID: 0x08, Value: "cars/r"}, mqtttest.Prop{ID: 0x09, Value: []byte("id")},
		mqtttest.Prop{ID: 0x26, Value: [2]string{"k", "1"}}, mqtttest.Prop{ID: 0x26, Value: [2]string{"k", "2"}}, mqtttest.Prop{ID: 0x26, Value: [2]string{"a b'c", "q"}})
	ev := event()
	for k, want := range map[string]any{"type": "MQTT.EventPublished", "source": "ns1", "subject": "cars/1", "data_base64": "AAE=", "specversion": "1.0", "ns": "prod", "who": "car1", "kind": "van",
		"tags": "a,b", "none": "", "topic": "cars/1", "resp": "cars/r", "corr": "aWQ=", "pfi": 0.0, "up": "1,2", "upq": "q"} {
		if ev[k] != want {
			t.Errorf("%s = %v, wanted %v", k, ev[k], want)
		}
	}
	if ev["data"] != nil || str(ev["id"]) == "" || str(ev["time"]) == "" {
		t.Errorf("%v", ev)
	}
	sent(c, "cars/1", `{"speed":88}`, mqtttest.Prop{ID: 0x03, Value: "application/json"})
	if ev = event(); fmt.Sprint(ev["data"]) != "map[speed:88]" || ev["datacontenttype"] != "application/json" || ev["data_base64"] != nil {
		t.Errorf("JSON: %v", ev)
	}
	sent(c, "cars/1", "héllo", mqtttest.Prop{ID: 0x01, Value: byte(1)})
	if ev = event(); ev["data"] != "héllo" || ev["pfi"] != 1.0 {
		t.Errorf("text: %v", ev)
	}
	// A message that is a CloudEvent already stays the one it is.
	sent(c, "cars/1", `{"specversion":"1.0","id":"7","source":"/car","type":"moved","data":1}`, mqtttest.Prop{ID: 0x03, Value: "application/cloudevents+json; charset=utf-8"})
	if ev = event(); ev["type"] != "moved" || ev["id"] != "7" || ev["who"] != "car1" {
		t.Errorf("structured: %v", ev)
	}
	up := func(k, v string) mqtttest.Prop { return mqtttest.Prop{ID: 0x26, Value: [2]string{k, v}} }
	sent(c, "cars/1", `1`, mqtttest.Prop{ID: 0x03, Value: "application/json"}, up("specversion", "1.0"), up("id", "8"), up("source", "/car"), up("type", "stopped"))
	if ev = event(); ev["type"] != "stopped" || ev["id"] != "8" || ev["data"] != 1.0 {
		t.Errorf("binary: %v", ev)
	}

	// To a topic of the namespace, and to one that has gone.
	f.put(t, "topics/inbox", map[string]any{})
	mustPut(t, f.srv, f.id+"/topics/inbox/eventSubscriptions/sub1", map[string]any{"properties": map[string]any{"deliveryConfiguration": map[string]any{"deliveryMode": "Queue"}}})
	f.configure(t, map[string]any{"routeTopicResourceId": f.id + "/topics/inbox"})
	sent(c, "cars/2", "x")
	sub := f.id + "/topics/inbox/eventSubscriptions/sub1"
	res, err := f.az.store.Get(sub)
	if err != nil {
		t.Fatal(err)
	}
	rules, _ := f.az.readNamespaceSubscription(res)
	if got, _ := f.az.egQueues.receive(sub, rules.rules, 10, time.Now()); len(got) != 1 {
		t.Errorf("a namespace topic's subscription holds %v", got)
	}
	do(t, f.srv, "DELETE", f.id+"/topics/inbox", nil)
	if code := sent(c, "cars/2", "x"); code != 0 {
		t.Errorf("a routing topic that is gone: 0x%02X", code)
	}
}

func TestRoutingWithAnIdentityNeedsItsRole(t *testing.T) {
	f := newMQTTFixture(t, nil, func(c *Config) { c.EnforceIAM = true })
	f.client(t, "car1", nil)
	f.open(t, "cars/#")
	custom := f.rg + "/providers/Microsoft.EventGrid/topics/routed"
	mustPut(t, f.srv, custom, map[string]any{"location": "eastus", "properties": map[string]any{"inputSchema": "CloudEventSchemaV1_0"}})
	f.subscribe(t, custom+"/providers/Microsoft.EventGrid/eventSubscriptions/s", map[string]any{"eventDeliverySchema": "CloudEventSchemaV1_0", "destination": queueDest(f.acct, "kv")})
	f.configure(t, map[string]any{"routeTopicResourceId": custom, "routingIdentityInfo": map[string]any{"type": "SystemAssigned"}})
	c := f.join(t, "car1")
	sent(c, "cars/1", "x")
	if got := f.messages(t, "kv"); len(got) != 0 {
		t.Fatalf("routed with no role: %v", got)
	}
	_, ns := do(t, f.srv, "GET", f.id, nil)
	assign(t, f.srv, custom, "d5a91429-5739-47e2-a06b-3470a27159e7", str(ns["identity"].(map[string]any)["principalId"]))
	sent(c, "cars/1", "x")
	if got := f.messages(t, "kv"); len(got) != 1 {
		t.Fatalf("with it: %v", got)
	}
}

func TestLifeCycleEvents(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	f.subscribe(t, f.id+"/providers/Microsoft.EventGrid/eventSubscriptions/life", map[string]any{"destination": queueDest(f.acct, "kv")})
	f.client(t, "dev", map[string]any{"a": 1})
	one := f.messages(t, "kv")
	if len(one) != 1 || one[0]["eventType"] != "Microsoft.EventGrid.MQTTClientCreatedOrUpdated" || one[0]["subject"] != "clients/dev" || one[0]["topic"] != f.id {
		t.Fatalf("%v", one)
	}
	data := one[0]["data"].(map[string]any)
	if data["namespaceName"] != "ns1" || data["clientName"] != "dev" || data["clientAuthenticationName"] != "dev" || data["state"] != "Enabled" || fmt.Sprint(data["attributes"]) != "map[a:1]" ||
		str(data["createdOn"]) == "" || str(data["updatedOn"]) == "" {
		t.Errorf("%v", data)
	}
	c := f.join(t, "dev")
	c.Quiet()
	on := f.messages(t, "kv")
	if len(on) != 1 || on[0]["eventType"] != "Microsoft.EventGrid.MQTTClientSessionConnected" || on[0]["subject"] != "clients/dev/sessions/dev" {
		t.Fatalf("%v", on)
	}
	if d := on[0]["data"].(map[string]any); d["clientSessionName"] != "dev" || d["sequenceNumber"] != 1.0 || d["disconnectionReason"] != nil {
		t.Errorf("%v", d)
	}
	c.Bye(0)
	var off []map[string]any
	for end := time.Now().Add(5 * time.Second); len(off) == 0 && time.Now().Before(end); time.Sleep(time.Millisecond) {
		off = f.messages(t, "kv")
	}
	if len(off) != 1 || off[0]["eventType"] != "Microsoft.EventGrid.MQTTClientSessionDisconnected" || off[0]["data"].(map[string]any)["disconnectionReason"] != "ClientInitiatedDisconnect" {
		t.Fatalf("%v", off)
	}
	do(t, f.srv, "DELETE", f.id+"/clients/dev", nil)
	if gone := f.messages(t, "kv"); len(gone) != 1 || gone[0]["eventType"] != "Microsoft.EventGrid.MQTTClientDeleted" {
		t.Errorf("%v", gone)
	}
	// Also from a system topic on the namespace.
	st := f.rg + "/providers/Microsoft.EventGrid/systemTopics/st"
	mustPut(t, f.srv, st, map[string]any{"location": "eastus", "properties": map[string]any{"source": f.id, "topicType": "Microsoft.EventGrid.Namespaces"}})
	mustPut(t, f.srv, st+"/eventSubscriptions/s", map[string]any{"properties": map[string]any{"destination": queueDest(f.acct, "kv2")}})
	f.client(t, "dev2", nil)
	if got := f.messages(t, "kv2"); len(got) != 1 {
		t.Errorf("%v", got)
	}
}

func TestWhatANamespacesMQTTChildrenRefuse(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	f.client(t, "dev", nil)
	f.put(t, "topicSpaces/space", map[string]any{"topicTemplates": []any{"a"}})
	auth := map[string]any{"validationScheme": "SubjectMatchesAuthenticationName"}
	eleven := []any{}
	for i := 0; i < 11; i++ {
		eleven = append(eleven, fmt.Sprint("t", i))
	}
	leaf := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.ca.issue(t, "x", nil).Certificate[0]}))
	client := func(more map[string]any) map[string]any {
		p := map[string]any{"clientCertificateAuthentication": auth}
		for k, v := range more {
			p[k] = v
		}
		return p
	}
	for _, c := range []struct {
		child string
		props map[string]any
		says  string
	}{
		{"clients/a~b", client(nil), "client name"},
		{"clients/x", client(map[string]any{"authenticationName": "DEV"}), "authentication name"},
		{"clients/dev", client(map[string]any{"authenticationName": "other"}), "cannot be changed"},
		{"clients/x", client(map[string]any{"state": "Off"}), "state"},
		{"clients/x", map[string]any{}, "validationScheme"},
		{"clients/x", map[string]any{"clientCertificateAuthentication": map[string]any{"validationScheme": "ThumbprintMatch"}}, "allowedThumbprints"},
		{"clients/x", map[string]any{"clientCertificateAuthentication": map[string]any{"validationScheme": "ThumbprintMatch", "allowedThumbprints": []any{"a", "b", "c"}}}, "allowedThumbprints"},
		{"clients/x", map[string]any{"clientCertificateAuthentication": map[string]any{"validationScheme": "DnsMatchesAuthenticationName", "allowedThumbprints": []any{"a"}}}, "allowedThumbprints"},
		{"clients/x", client(map[string]any{"attributes": map[string]any{"a-b": "x"}}), "attribute"},
		{"clients/x", client(map[string]any{"attributes": map[string]any{"a": 1.5}}), "attribute"},
		{"clients/x", client(map[string]any{"attributes": map[string]any{"a": []any{1}}}), "attribute"},
		{"clients/x", client(map[string]any{"attributes": map[string]any{"a": true}}), "attribute"},
		{"clients/x", client(map[string]any{"attributes": map[string]any{"a": strings.Repeat("x", 4096)}}), "4 KB"},
		{"clientGroups/$all", map[string]any{"query": "attributes.a = 1"}, "$all"},
		{"clientGroups/g1", map[string]any{"query": "attributes.a = 1"}, "client group"},
		{"clientGroups/group", map[string]any{"query": "attributes.a LIKE 'x'"}, "query"},
		{"topicSpaces/s1", map[string]any{"topicTemplates": []any{"a"}}, "topic space"},
		{"topicSpaces/other", map[string]any{"topicTemplates": []any{}}, "topicTemplates"},
		{"topicSpaces/other", map[string]any{"topicTemplates": eleven}, "topicTemplates"},
		{"topicSpaces/other", map[string]any{"topicTemplates": []any{"a#"}}, "topicTemplates[0]"},
		{"topicSpaces/other", map[string]any{"topicTemplates": []any{"a", "$sys/#"}}, "topicTemplates[1]"},
		{"topicSpaces/other", map[string]any{"topicTemplates": []any{"a/${client.name}"}}, "topicTemplates[0]"},
		{"permissionBindings/bind", map[string]any{"clientGroupName": "$all", "topicSpaceName": "space", "permission": "Both"}, "permission"},
		{"permissionBindings/bind", map[string]any{"clientGroupName": "none", "topicSpaceName": "space", "permission": "Publisher"}, "clientGroupName"},
		{"permissionBindings/bind", map[string]any{"clientGroupName": "$all", "topicSpaceName": "none", "permission": "Publisher"}, "topicSpaceName"},
		{"permissionBindings/bind", map[string]any{"clientGroupName": "$all", "topicSpaceName": "$all", "permission": "Publisher"}, "topicSpaceName"},
		{"caCertificates/other", map[string]any{"encodedCertificate": "x"}, "PEM"},
		{"caCertificates/other", map[string]any{"encodedCertificate": leaf}, "authority"},
	} {
		code, out := do(t, f.srv, "PUT", f.id+"/"+c.child, map[string]any{"properties": c.props})
		if code != 400 || !strings.Contains(message(out), c.says) {
			t.Errorf("%s %v: %d %s", c.child, c.props, code, message(out))
		}
	}
	for i := 0; i < 10; i++ {
		f.put(t, fmt.Sprintf("clientGroups/group%d", i), map[string]any{"query": "attributes.a = 1"})
	}
	if code, out := do(t, f.srv, "PUT", f.id+"/clientGroups/eleventh", map[string]any{"properties": map[string]any{"query": "attributes.a = 1"}}); code != 400 {
		t.Errorf("%d %v", code, out)
	}
	f.put(t, "clientGroups/group9", map[string]any{"query": "attributes.a = 2"}) // an update is not one more
	if code, out := do(t, f.srv, "DELETE", f.id+"/clientGroups/$all", nil); code != 400 {
		t.Errorf("deleting $all: %d %v", code, out)
	}
	_, ca := do(t, f.srv, "GET", f.id+"/caCertificates/fleet", nil)
	if p := ca["properties"].(map[string]any); p["expiryTimeInUtc"] != f.ca.cert.NotAfter.UTC().Format(time.RFC3339) || p["issueTimeInUtc"] == nil {
		t.Errorf("%v", p)
	}
}

func TestWhatATopicSpacesConfigurationRefuses(t *testing.T) {
	f := newMQTTFixture(t, nil, nil)
	topic := func(name, region, schema string) string {
		id := f.rg + "/providers/Microsoft.EventGrid/topics/" + name
		mustPut(t, f.srv, id, map[string]any{"location": region, "properties": map[string]any{"inputSchema": schema}})
		return id
	}
	other := f.rg + "/providers/Microsoft.EventGrid/namespaces/ns2"
	mustPut(t, f.srv, other, map[string]any{"location": "eastus", "properties": map[string]any{}})
	mustPut(t, f.srv, other+"/topics/ttt", map[string]any{"properties": map[string]any{}})
	static := func(key, value string) map[string]any {
		return map[string]any{"routingEnrichments": map[string]any{"static": []any{map[string]any{"key": key, "valueType": "String", "value": value}}}}
	}
	dynamic := func(value string) map[string]any {
		return map[string]any{"routingEnrichments": map[string]any{"dynamic": []any{map[string]any{"key": "k", "value": value}}}}
	}
	many := []any{}
	for i := 0; i < 21; i++ {
		many = append(many, map[string]any{"key": fmt.Sprint("k", i), "valueType": "String", "value": "v"})
	}
	good := topic("good", "eastus", "CloudEventSchemaV1_0")
	for _, c := range []struct {
		config map[string]any
		says   string
	}{
		{map[string]any{"state": "On"}, "state"},
		{map[string]any{"customDomains": []any{map[string]any{}}}, "customDomains"},
		{map[string]any{"maximumSessionExpiryInHours": 9}, "maximumSessionExpiryInHours"},
		{map[string]any{"maximumClientSessionsPerAuthenticationName": 101}, "maximumClientSessionsPerAuthenticationName"},
		{map[string]any{"clientAuthentication": map[string]any{"alternativeAuthenticationNameSources": []any{"Password"}}}, "Password"},
		{map[string]any{"clientAuthentication": map[string]any{"customJwtAuthentication": map[string]any{"tokenIssuer": "x"}}}, "customJwtAuthentication"},
		{map[string]any{"clientAuthentication": map[string]any{"webhookAuthentication": map[string]any{"endpointUrl": "x"}}}, "webhookAuthentication"},
		{map[string]any{"routeTopicResourceId": f.rg + "/providers/Microsoft.EventGrid/topics/none"}, "routeTopicResourceId"},
		{map[string]any{"routeTopicResourceId": topic("grid", "eastus", "EventGridSchema")}, "CloudEventSchemaV1_0"},
		{map[string]any{"routeTopicResourceId": topic("far", "westus", "CloudEventSchemaV1_0")}, "region"},
		{map[string]any{"routeTopicResourceId": other + "/topics/ttt"}, "another namespace"},
		{map[string]any{"routeTopicResourceId": good, "routingIdentityInfo": map[string]any{"type": "UserAssigned", "userAssignedIdentity": "/x"}}, "routingIdentityInfo"},
		{static("Upper", "v"), "key"}, {static("source", "v"), "key"}, {static("azspx", "v"), "key"}, {static("k", strings.Repeat("x", 129)), "128"},
		{map[string]any{"routingEnrichments": map[string]any{"static": many}}, "21"},
		{map[string]any{"routingEnrichments": map[string]any{"static": many[:1], "dynamic": []any{map[string]any{"key": "k0", "value": "${mqtt.message.pfi}"}}}}, "twice"},
		{dynamic("plain"), "not a value"}, {dynamic("${client.name}"), "not a value"},
	} {
		code, out := do(t, f.srv, "PUT", f.id, f.namespace(c.config))
		if code != 400 || !strings.Contains(message(out), c.says) {
			t.Errorf("%v: %d %s", c.config, code, message(out))
		}
	}
	f.configure(t, map[string]any{"routeTopicResourceId": good, "routingIdentityInfo": map[string]any{"type": "SystemAssigned"}, "clientAuthentication": map[string]any{}})
}

func TestTheMQTTPortIsOpenWhileItIsNeeded(t *testing.T) {
	held, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := held.Addr().(*net.TCPAddr).Port
	srv, _ := newTestServerWith(t, func(c *Config) { c.MQTTPort = port })
	az := serverOf(t, srv)
	az.SetTLS(testTLS(t, az))
	defer az.closeMessaging()
	f := &mqttFixture{egFixture: newEventGridFixtureOn(t, srv)}
	f.id = f.rg + "/providers/Microsoft.EventGrid/namespaces/ns1"
	code, out := do(t, srv, "PUT", f.id, f.namespace(nil))
	if code != 409 || !strings.Contains(message(out), fmt.Sprint(port)) || !strings.Contains(message(out), "--azure-mqtt-port") || az.store.Exists(f.id) {
		t.Fatalf("%d %v", code, out)
	}
	mustPut(t, srv, f.id, map[string]any{"location": "eastus", "properties": map[string]any{}}) // one with no broker needs no port
	held.Close()
	open := func() bool {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	if open() {
		t.Fatal("it listens for nobody")
	}
	f.configure(t, nil)
	if !open() {
		t.Fatal("it does not listen")
	}
	do(t, srv, "DELETE", f.id, nil)
	for end := time.Now().Add(5 * time.Second); open(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it still listens with no namespace left")
		}
	}
}

func TestABrokerSurvivesARestartAndGoesWithItsNamespace(t *testing.T) {
	dir := t.TempDir()
	f := newMQTTFixture(t, nil, func(c *Config) { c.DataDir = dir })
	f.client(t, "dev", nil)
	f.open(t, "a/#")
	c := f.dial(t, 5, f.ca.issue(t, "dev", nil))
	c.Connect(mqtttest.Login{ID: "s1", Username: "dev", Props: []mqtttest.Prop{{ID: 0x11, Value: uint32(600)}}})
	suback(t, c.Subscribe("a/1", 1), 1)
	c.Bye(0)
	other := f.joinWithToken(t, "11111111-2222-3333-4444-555555555555")
	sent(other, "a/1", "while away")
	f.az.closeMessaging()

	b := f.az.mqttBroker(f.id) // as the next process would
	f.az.keepMQTTPort("")
	c = f.dial(t, 5, f.ca.issue(t, "dev", nil))
	if p := c.Connect(mqtttest.Login{ID: "s1", Username: "dev", Props: []mqtttest.Prop{{ID: 0x11, Value: uint32(600)}}}); !p.Session {
		t.Fatalf("%+v", p)
	}
	gets(t, c, "a/1", "while away")
	do(t, f.srv, "DELETE", f.id, nil)
	if p := c.Next(); p.Type != mqtttest.Disconnect {
		t.Errorf("%+v", p)
	}
	f.configure(t, nil)
	if f.az.mqttBroker(f.id) == b {
		t.Error("the old broker serves the new namespace")
	}
	f.client(t, "dev", nil)
	f.put(t, "caCertificates/fleet", map[string]any{"encodedCertificate": f.ca.pem()})
	c = f.dial(t, 5, f.ca.issue(t, "dev", nil))
	if p := c.Connect(mqtttest.Login{ID: "s1", Username: "dev"}); p.Code != 0 || p.Session {
		t.Errorf("a new namespace of the name has the old one's sessions: %+v", p)
	}
}
