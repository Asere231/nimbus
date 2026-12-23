package azure

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/mqtt"
)

// EVENT GRID'S MQTT BROKER: the ARM side. A namespace whose
// topicSpacesConfiguration is Enabled serves MQTT 3.1.1 and 5.0 at
// {namespace}.{region}-1.ts.eventgrid..., on port 8883 over TLS and in a
// WebSocket on Nimbus's own Azure port. Its clients, client groups, topic
// spaces, permission bindings and CA certificates are children of it, and they
// decide who may connect and what each may do (mqtt_policy.go). The protocol
// is internal/mqtt.
//
// From Microsoft's MQTT pages (azure-docs commit 2fb52f07, read 2026-12-23)
// and azure-mgmt-eventgrid 10.4.0. Not built, and refused by name: custom
// domains, a webhook that authenticates, and tokens of another issuer.

const (
	typeMQTTClient      = "Microsoft.EventGrid/namespaces/clients"
	typeMQTTClientGroup = "Microsoft.EventGrid/namespaces/clientGroups"
	typeMQTTTopicSpace  = "Microsoft.EventGrid/namespaces/topicSpaces"
	typeMQTTBinding     = "Microsoft.EventGrid/namespaces/permissionBindings"
	typeMQTTCA          = "Microsoft.EventGrid/namespaces/caCertificates"

	allClients      = "$all"
	defaultMQTTPort = 8883
	maxClientGroups = 10
	maxTemplates    = 10
	maxEnrichments  = 20
	maxAttributes   = 4 << 10

	// mqttLabel comes between the region and the suffix of a broker's name.
	mqttLabel = ".ts."
)

func registerMQTT(s *Server) {
	s.mqtt = map[string]*mqtt.Broker{}
	child := func(before func(*Server, target, map[string]any, map[string]any) *armError, after, gone func(s *Server, t target, body map[string]any)) Hook {
		h := Hook{BeforePut: before, SkipSpecDefaults: true}
		h.AfterPut = func(s *Server, t target, body map[string]any) {
			if after != nil {
				after(s, t, body)
			}
			s.recheckMQTT(t.ParentID)
		}
		h.AfterDelete = func(s *Server, t target, body map[string]any) {
			if gone != nil {
				gone(s, t, body)
			}
			go s.recheckMQTT(mqttNamespaceOf(t.ID))
		}
		return h
	}
	s.registerHook(typeMQTTClient, child(beforeMQTTClientPut, mqttClientChanged, mqttClientDeleted))
	group := child(beforeMQTTGroupPut, nil, nil)
	group.BeforeDelete = func(s *Server, t target) *armError {
		if t.Name == allClients {
			return badSubscription("The client group $all, which has every client, cannot be deleted.")
		}
		return nil
	}
	s.registerHook(typeMQTTClientGroup, group)
	s.registerHook(typeMQTTTopicSpace, child(beforeMQTTTopicSpacePut, nil, nil))
	s.registerHook(typeMQTTBinding, child(beforeMQTTBindingPut, nil, nil))
	s.registerHook(typeMQTTCA, child(beforeMQTTCAPut, nil, nil))
}

func mqttNamespaceOf(childID string) string {
	id, _, _ := cutSegment(childID, "/providers/microsoft.eventgrid/namespaces/")
	return id
}

// --- the namespace ---------------------------------------------------------------

func mqttHost(name string, body map[string]any) string {
	return strings.ToLower(name) + "." + topicRegionLabel(body) + mqttLabel + EventGridSuffix
}

func isMQTTHost(host string) bool {
	return strings.HasSuffix(strings.ToLower(hostOnly(host)), mqttLabel+EventGridSuffix)
}

func mqttSettings(ns *core.Resource) (map[string]any, bool) {
	c, _ := resourceProps(ns)["topicSpacesConfiguration"].(map[string]any)
	return c, c != nil && eq(str(c["state"]), "Enabled")
}

// mqttForHost is the namespace whose broker a hostname names.
func (s *Server) mqttForHost(host string) *core.Resource {
	h := strings.ToLower(hostOnly(host))
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeEventGridNamespace) }) {
		var b map[string]any
		if _, on := mqttSettings(r); on && json.Unmarshal(r.Body, &b) == nil && mqttHost(r.Name, b) == h {
			return r
		}
	}
	return nil
}

var alternativeNames = map[string]bool{"clientcertificatesubject": true, "clientcertificatedns": true, "clientcertificateuri": true,
	"clientcertificateip": true, "clientcertificateemail": true}

// checkTopicSpacesConfiguration is the broker's part of a namespace's PUT.
func (s *Server) checkTopicSpacesConfiguration(t target, body map[string]any) *armError {
	props := body["properties"].(map[string]any)
	c, _ := props["topicSpacesConfiguration"].(map[string]any)
	if c == nil {
		return nil
	}
	setDefault(c, "state", "Disabled")
	switch {
	case eq(str(c["state"]), "Enabled"):
		c["hostname"] = mqttHost(t.Name, body)
	case eq(str(c["state"]), "Disabled"):
		delete(c, "hostname")
	default:
		return badSubscription("topicSpacesConfiguration.state must be Enabled or Disabled; got %q.", str(c["state"]))
	}
	if len(asSlice(c["customDomains"])) > 0 {
		return badSubscription("topicSpacesConfiguration.customDomains is not supported: Azure proves a custom domain with a public DNS record, which Nimbus does not look up.")
	}
	for _, one := range []struct {
		key  string
		most float64
	}{{"maximumSessionExpiryInHours", 8}, {"maximumClientSessionsPerAuthenticationName", 100}} {
		setDefault(c, one.key, float64(1))
		if n, ok := c[one.key].(float64); !ok || n < 1 || n > one.most || n != float64(int(n)) {
			return badSubscription("topicSpacesConfiguration.%s must be 1 to %v; got %v.", one.key, one.most, c[one.key])
		}
	}
	auth, _ := c["clientAuthentication"].(map[string]any)
	for _, raw := range asSlice(auth["alternativeAuthenticationNameSources"]) {
		if !alternativeNames[strings.ToLower(str(raw))] {
			return badSubscription("alternativeAuthenticationNameSources: %q is not one of ClientCertificateSubject, ClientCertificateDns, ClientCertificateUri, ClientCertificateIp and ClientCertificateEmail.", str(raw))
		}
	}
	for k, why := range map[string]string{
		"webhookAuthentication":   "a client proves itself to Nimbus with a certificate or a Microsoft Entra token",
		"customJwtAuthentication": "Nimbus checks the tokens of Microsoft Entra only",
	} {
		if m, _ := auth[k].(map[string]any); len(m) > 0 {
			return badSubscription("clientAuthentication.%s is not supported: %s.", k, why)
		}
	}
	if aerr := checkEnrichments(c); aerr != nil {
		return aerr
	}
	return s.checkRouting(t, body, c)
}

// checkRouting looks at where every message is routed to: a topic of this
// namespace, or a custom topic in its region that takes CloudEvents.
func (s *Server) checkRouting(t target, body, c map[string]any) *armError {
	id := str(c["routeTopicResourceId"])
	if id == "" {
		delete(c, "routeTopicResourceId")
		return nil
	}
	res, err := s.store.Get(id)
	if err != nil || !eq(res.Type, typeEventGridTopic) && !eq(res.Type, typeNamespaceTopic) {
		return badSubscription("routeTopicResourceId must be an Event Grid topic, or a topic of this namespace, that Nimbus has; got %q.", id)
	}
	if eq(res.Type, typeNamespaceTopic) {
		if !strings.EqualFold(res.ParentID, t.ID) {
			return badSubscription("routeTopicResourceId is a topic of another namespace, %s. Messages are routed to a topic of the same namespace, or to a custom topic.", res.ParentID)
		}
		return nil
	}
	var topic map[string]any
	_ = json.Unmarshal(res.Body, &topic)
	if schema := str(resourceProps(res)["inputSchema"]); !eq(schema, "CloudEventSchemaV1_0") {
		return badSubscription("The topic %s that messages are routed to must have inputSchema CloudEventSchemaV1_0; it has %q.", res.Name, schema)
	}
	if topicRegionLabel(topic) != topicRegionLabel(body) {
		return badSubscription("The topic %s that messages are routed to is in another region than the namespace.", res.Name)
	}
	if info, _ := c["routingIdentityInfo"].(map[string]any); info != nil && !eq(str(info["type"]), "None") && str(info["type"]) != "" {
		if _, err := identityOf(&core.Resource{Name: t.Name, Body: mustJSON(body)}, info); err != nil {
			return badSubscription("routingIdentityInfo: %s.", err)
		}
	}
	return nil
}

var (
	enrichmentKey     = regexp.MustCompile(`^[a-z0-9]{1,20}$`)
	reservedAttribute = map[string]bool{"specversion": true, "id": true, "time": true, "type": true, "source": true, "subject": true,
		"datacontenttype": true, "dataschema": true, "data": true, "data_base64": true}
	dynamicValue = regexp.MustCompile(`^\$\{(client\.authenticationName|client\.attributes\.[A-Za-z0-9_]+|mqtt\.message\.(topicName|responseTopic|correlationData|pfi)|mqtt\.message\.userProperties(\.[^.\[\]{}']+|\['(?:[^'\\]|\\.)+'\]))\}$`)
)

func checkEnrichments(c map[string]any) *armError {
	e, _ := c["routingEnrichments"].(map[string]any)
	seen := map[string]bool{}
	for _, kind := range []string{"static", "dynamic"} {
		for i, raw := range asSlice(e[kind]) {
			m, _ := raw.(map[string]any)
			key, value := str(m["key"]), str(m["value"])
			label := fmt.Sprintf("routingEnrichments.%s[%d]", kind, i)
			switch {
			case !enrichmentKey.MatchString(key) || reservedAttribute[key] || strings.HasPrefix(key, "azsp"):
				return badSubscription("%s: the key %q must be 1 to 20 lower-case letters and digits, no CloudEvents attribute, and not start with azsp.", label, key)
			case seen[key]:
				return badSubscription("%s: the key %s is given twice.", label, key)
			case len(value) > 128:
				return badSubscription("%s: the value is longer than 128 characters.", label)
			case kind == "static" && !eq(str(m["valueType"]), "String"):
				return badSubscription("%s: valueType must be String; got %q.", label, str(m["valueType"]))
			case kind == "dynamic" && !dynamicValue.MatchString(value):
				return badSubscription("%s: %q is not a value Event Grid has: ${client.authenticationName}, ${client.attributes.x}, or ${mqtt.message.x} of userProperties, topicName, responseTopic, correlationData and pfi.", label, value)
			}
			seen[key] = true
		}
	}
	if len(seen) > maxEnrichments {
		return badSubscription("routingEnrichments has %d entries, and the most is %d.", len(seen), maxEnrichments)
	}
	return nil
}

// mqttNamespaceChanged follows a namespace that was written.
func (s *Server) mqttNamespaceChanged(t target) {
	ns, err := s.store.Get(t.ID)
	if err != nil {
		return
	}
	if _, on := mqttSettings(ns); !on {
		s.closeMQTT(t.ID, false)
		s.keepMQTTPort("")
		return
	}
	if id := t.ID + "/clientGroups/" + allClients; !s.store.Exists(id) {
		s.store.Put(&core.Resource{ID: id, Name: allClients, Type: typeMQTTClientGroup, Cloud: "azure", ParentID: t.ID,
			Body: mustJSON(map[string]any{"id": id, "name": allClients, "type": typeMQTTClientGroup,
				"properties": map[string]any{"description": "Every client of the namespace.", "provisioningState": "Succeeded"}})})
	}
	s.recheckMQTT(t.ID)
	s.keepMQTTPort("")
}

// --- the brokers and their port ----------------------------------------------------

func (s *Server) mqttPort() int {
	if s.cfg.MQTTPort != 0 {
		return s.cfg.MQTTPort
	}
	return defaultMQTTPort
}

// mqttBroker is a namespace's broker, read from disk the first time.
func (s *Server) mqttBroker(nsID string) *mqtt.Broker {
	k := strings.ToLower(nsID)
	s.mqttMu.Lock()
	defer s.mqttMu.Unlock()
	b := s.mqtt[k]
	if b == nil {
		path := ""
		if s.cfg.DataDir != "" {
			path = filepath.Join(s.cfg.DataDir, "mqtt", digestOf(k)+".log")
		}
		b = mqtt.New(path, &mqttPolicy{s, nsID})
		s.mqtt[k] = b
	}
	return b
}

// closeMQTT ends a namespace's broker, with what it kept when the namespace
// is gone.
func (s *Server) closeMQTT(nsID string, gone bool) {
	k := strings.ToLower(nsID)
	if gone {
		s.mqttBroker(nsID) // so that its file is found
	}
	s.mqttMu.Lock()
	b := s.mqtt[k]
	delete(s.mqtt, k)
	s.mqttMu.Unlock()
	switch {
	case b == nil:
	case gone:
		b.Remove()
	default:
		b.Close()
	}
}

func (s *Server) recheckMQTT(nsID string) {
	s.mqttMu.Lock()
	b := s.mqtt[strings.ToLower(nsID)]
	s.mqttMu.Unlock()
	if b != nil {
		b.Recheck()
	}
}

// recheckAllMQTT is for what no hook sees: a role assignment that went.
func (s *Server) recheckAllMQTT() {
	s.mqttMu.Lock()
	var all []*mqtt.Broker
	for _, b := range s.mqtt {
		all = append(all, b)
	}
	s.mqttMu.Unlock()
	for _, b := range all {
		b.Recheck()
	}
}

// mqttTLS asks a client for its certificate, and leaves judging it to
// mqttPolicy: what is trusted is each namespace's own.
func mqttTLS(cfg *tls.Config) *tls.Config {
	c := cfg.Clone()
	c.GetConfigForClient = nil
	c.ClientAuth = tls.RequestClientCert
	c.NextProtos = nil
	return c
}

func (s *Server) openMQTT() *armError {
	if s.tlsCfg == nil {
		return nil
	}
	err := s.mqttLn.open(mqttTLS(s.tlsCfg), s.mqttPort(), func(ctx context.Context, c *tls.Conn) {
		defer c.Close()
		state := c.ConnectionState()
		ns := s.mqttForHost(state.ServerName)
		if ns == nil {
			s.bus.Publish(core.Event{Kind: "request", Cloud: "azure", Method: "MQTT", Path: "/", Status: 404,
				Note: fmt.Sprintf("no Event Grid namespace has an MQTT broker at %q: a client must send the hostname in its TLS handshake", state.ServerName)})
			return
		}
		s.mqttBroker(ns.ID).Serve(ctx, c, state.PeerCertificates)
	})
	if err == nil {
		return nil
	}
	return &armError{http.StatusConflict, "PortUnavailable", fmt.Sprintf(
		"MQTT clients connect to port %d, and Nimbus cannot listen there: %v. Stop what holds the port, or start Nimbus with --azure-mqtt-port and tell your clients that port.",
		s.mqttPort(), err)}
}

// keepMQTTPort is keepAMQPPort for the brokers.
func (s *Server) keepMQTTPort(except string) {
	needs := func() []*core.Resource {
		return s.store.List(func(r *core.Resource) bool {
			if !eq(r.Type, typeEventGridNamespace) || strings.EqualFold(r.ID, except) {
				return false
			}
			_, on := mqttSettings(r)
			return on
		})
	}
	need := needs()
	if len(need) == 0 {
		go s.mqttLn.closeUnless(func() bool { return len(needs()) > 0 })
		return
	}
	if aerr := s.openMQTT(); aerr != nil {
		log.Printf("nimbus: %s", aerr.Message)
		s.bus.Publish(core.Event{Kind: "request", Cloud: "azure", Method: "MQTT", Path: need[0].ID, Status: aerr.Status, Note: aerr.Message})
	}
	for _, ns := range need { // whose sessions' ends are counted from now
		s.mqttBroker(ns.ID)
	}
}
