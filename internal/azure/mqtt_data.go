package azure

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/mqtt"
	"github.com/Asere231/nimbus/internal/ws"
)

// WHAT LEAVES THE MQTT BROKER, and its HTTP operations.
//
// Every message clients publish is routed, when the namespace says where, as a
// CloudEvent (mqtt-routing-event-schema.md), with the enrichments added. A
// client that connects, disconnects, is written or deleted raises an event of
// the namespace's own (mqtt-client-life-cycle-events.md). Over HTTP a
// Microsoft Entra principal publishes a message (mqtt-http-publish.md) and
// reads what is retained (mqtt-retain.md). That last page names no permission
// but "to invoke retained message read operations"; here it is the one to
// subscribe to the topic.

const namespaceTopicType = "Microsoft.EventGrid.Namespaces"

func (p *mqttPolicy) Published(c mqtt.Client, m *mqtt.Message) {
	ns, cfg := p.namespace()
	id := str(cfg["routeTopicResourceId"])
	if ns == nil || id == "" {
		return
	}
	note := func(status int, format string, args ...any) {
		p.s.bus.Publish(core.Event{Kind: "request", Action: "push", Cloud: "azure", Method: "MQTT", Path: ns.ID, Status: status, Note: fmt.Sprintf(format, args...)})
	}
	topic, err := p.s.store.Get(id)
	if err != nil {
		note(404, "the message on %s was not routed: %s does not exist", m.Topic, id)
		return
	}
	ev := routedEvent(ns.Name, m)
	p.enrich(ev, cfg, c, m)
	now := time.Now()
	if eq(topic.Type, typeNamespaceTopic) {
		p.s.publishToNamespaceTopic(topic.ID, []map[string]any{ev}, now)
		return
	}
	if info, _ := cfg["routingIdentityInfo"].(map[string]any); info != nil && !eq(str(info["type"]), "None") && str(info["type"]) != "" {
		who, err := identityOf(ns, info)
		why := ""
		if err != nil {
			why = err.Error()
		} else {
			why = p.s.identityMay(who, []string{eventGridSendAction}, topic.ID)
		}
		if why != "" {
			note(403, "the message on %s was not routed: %s", m.Topic, why)
			return
		}
	}
	if te, err := cloudInputEvent(ev); err == nil {
		p.s.publish(topic.ID, customTopicType, te.eventType, te.subject, now, te.build)
	} else {
		note(400, "the message on %s was not routed: %s", m.Topic, err)
	}
}

// routedEvent is a message as a CloudEvent: itself, when it is one already, in
// either mode of the CloudEvents MQTT binding.
func routedEvent(namespace string, m *mqtt.Message) map[string]any {
	kind := strings.ToLower(strings.TrimSpace(strings.Split(m.ContentType, ";")[0]))
	if kind == "application/cloudevents+json" {
		var ev map[string]any
		if json.Unmarshal(m.Payload, &ev) == nil && checkCloudEvent(ev, 0) == nil {
			return ev
		}
	}
	ev := map[string]any{}
	for _, u := range m.User {
		if ceAttribute(u[0]) {
			ev[u[0]] = u[1]
		}
	}
	if str(ev["specversion"]) == "" || checkCloudEvent(ev, 0) != nil {
		ev = map[string]any{"specversion": "1.0", "id": newUUID(), "time": m.At.UTC().Format(time.RFC3339Nano), "type": "MQTT.EventPublished",
			"source": namespace, "subject": m.Topic}
	}
	if m.ContentType != "" {
		ev["datacontenttype"] = m.ContentType
	}
	if kind != "application/json" && (m.UTF8 == nil || !*m.UTF8) {
		ev["data_base64"] = base64.StdEncoding.EncodeToString(m.Payload)
		return ev
	}
	var v any
	if json.Unmarshal(m.Payload, &v) != nil {
		v = string(m.Payload)
	}
	ev["data"] = v
	return ev
}

// ceAttribute is a name a CloudEvents attribute may have.
func ceAttribute(name string) bool {
	return enrichmentKey.MatchString(name) && name != "data" && name != "datacontenttype"
}

func (p *mqttPolicy) enrich(ev, cfg map[string]any, c mqtt.Client, m *mqtt.Message) {
	e, _ := cfg["routingEnrichments"].(map[string]any)
	for _, raw := range asSlice(e["static"]) {
		one, _ := raw.(map[string]any)
		ev[str(one["key"])] = str(one["value"])
	}
	for _, raw := range asSlice(e["dynamic"]) {
		one, _ := raw.(map[string]any)
		ev[str(one["key"])] = p.dynamic(strings.TrimSuffix(strings.TrimPrefix(str(one["value"]), "${"), "}"), c, m)
	}
}

func (p *mqttPolicy) dynamic(field string, c mqtt.Client, m *mqtt.Message) any {
	switch field {
	case "client.authenticationName":
		return c.Name
	case "mqtt.message.topicName":
		return m.Topic
	case "mqtt.message.responseTopic":
		return m.ResponseTopic
	case "mqtt.message.correlationData":
		return base64.StdEncoding.EncodeToString(m.Correlation)
	case "mqtt.message.pfi":
		if m.UTF8 != nil && *m.UTF8 {
			return 1
		}
		return 0
	}
	if key, ok := strings.CutPrefix(field, "client.attributes."); ok {
		if res := p.client(c.Name); res != nil && !c.Token {
			attrs, _ := resourceProps(res)["attributes"].(map[string]any)
			return strings.Join(attributeText(attrs[key]), ",")
		}
		return ""
	}
	key := strings.TrimPrefix(field, "mqtt.message.userProperties")
	if quoted, ok := strings.CutPrefix(key, "['"); ok {
		key = strings.NewReplacer(`\\`, `\`, `\'`, `'`).Replace(strings.TrimSuffix(quoted, "']"))
	} else {
		key = strings.TrimPrefix(key, ".")
	}
	var out []string
	for _, u := range m.User {
		if u[0] == key {
			out = append(out, u[1])
		}
	}
	return strings.Join(out, ",")
}

// --- life-cycle events -------------------------------------------------------------

func (s *Server) mqttEvent(nsID, kind, subject string, data map[string]any) {
	ns, err := s.store.Get(nsID)
	if err != nil {
		return
	}
	data["namespaceName"] = ns.Name
	eventType, at := "Microsoft.EventGrid."+kind, time.Now()
	s.publish(ns.ID, namespaceTopicType, eventType, subject, at, func(schema string) []byte {
		return gridEventJSON(schema, ns.ID, subject, eventType, at, "1", data)
	})
}

func (p *mqttPolicy) Session(c mqtt.Client, session string, sequence int, connected bool, reason string) {
	data := map[string]any{"clientAuthenticationName": c.Name, "clientSessionName": session, "sequenceNumber": sequence}
	kind := "MQTTClientSessionConnected"
	if !connected {
		kind = "MQTTClientSessionDisconnected"
		data["disconnectionReason"] = reason
	}
	p.s.mqttEvent(p.ns, kind, "clients/"+c.Name+"/sessions/"+session, data)
}

func mqttClientChanged(s *Server, t target, body map[string]any) {
	props, _ := body["properties"].(map[string]any)
	made, now := time.Now().UTC(), time.Now().UTC()
	if res, err := s.store.Get(t.ID); err == nil {
		made = res.CreatedAt.UTC()
	}
	attrs := props["attributes"]
	if attrs == nil {
		attrs = map[string]any{}
	}
	s.mqttEvent(t.ParentID, "MQTTClientCreatedOrUpdated", "clients/"+t.Name, map[string]any{
		"clientName": t.Name, "clientAuthenticationName": props["authenticationName"], "state": props["state"], "attributes": attrs,
		"createdOn": made.Format(time.RFC3339Nano), "updatedOn": now.Format(time.RFC3339Nano)})
}

func mqttClientDeleted(s *Server, t target, body map[string]any) {
	props, _ := body["properties"].(map[string]any)
	s.mqttEvent(mqttNamespaceOf(t.ID), "MQTTClientDeleted", "clients/"+t.Name, map[string]any{
		"clientName": t.Name, "clientAuthenticationName": props["authenticationName"]})
}

func peerCertificates(r *http.Request) []*x509.Certificate {
	if r.TLS == nil {
		return nil
	}
	return r.TLS.PeerCertificates
}

// --- HTTP ----------------------------------------------------------------------------

func (s *Server) serveMQTTHost(w http.ResponseWriter, r *http.Request) string {
	ns := s.mqttForHost(r.Host)
	if ns == nil {
		return topicError(w, 404, "NotFound", "No Event Grid namespace has an MQTT broker at %s.", hostOnly(r.Host))
	}
	b := s.mqttBroker(ns.ID)
	if ws.Is(r) {
		c, err := ws.Accept(w, r, "mqtt")
		if err != nil {
			return topicError(w, 400, "BadRequest", "%s.", err)
		}
		b.Serve(r.Context(), c.Stream(), peerCertificates(r))
		return "MQTT over a WebSocket to " + ns.Name
	}
	if why := networkRefusal(resourceProps(ns), r.RemoteAddr); why != "" {
		return topicError(w, 403, "Forbidden", "The request is not authorized: %s", why)
	}
	header := r.Header.Get("Authorization")
	if why := eventGridToken(header, time.Now()); why != "" {
		return topicError(w, 401, "Unauthorized", "%s", why)
	}
	p := &mqttPolicy{s, ns.ID}
	c := mqtt.Client{Name: objectIDFromToken(header), Token: true}
	switch path := strings.ToLower(strings.TrimSuffix(r.URL.Path, "/")); {
	case path == "/mqtt/messages" && r.Method == http.MethodPost:
		return s.mqttHTTPPublish(w, r, b, p, c)
	case path == "/mqtt/retainedmessages/message" && r.Method == http.MethodGet:
		return mqttRetainedGet(w, r, b, p, c)
	case path == "/mqtt/retainedmessages" && r.Method == http.MethodGet:
		return mqttRetainedList(w, r, b, p, c)
	}
	return topicError(w, 404, "NotFound", "The MQTT broker has no operation %s %s: it has POST /mqtt/messages, GET /mqtt/retainedMessages and GET /mqtt/retainedMessages/message, and MQTT over a WebSocket.", r.Method, r.URL.Path)
}

func (s *Server) mqttHTTPPublish(w http.ResponseWriter, r *http.Request, b *mqtt.Broker, p *mqttPolicy, c mqtt.Client) string {
	bad := func(format string, args ...any) string { return topicError(w, 400, "BadRequest", format, args...) }
	q, now := r.URL.Query(), time.Now()
	m := &mqtt.Message{Topic: q.Get("topic"), QoS: 1, ContentType: r.Header.Get("Content-Type"), At: now}
	if !mqtt.Publishable(m.Topic) {
		return bad("The query parameter topic must be a topic with no wildcard, percent-encoded; got %q.", m.Topic)
	}
	flag := func(query, header string, def bool) (bool, bool) { // the query decides, when it has one
		v := q.Get(query)
		if v == "" {
			v = r.Header.Get(header)
		}
		return v == "1" || v == "" && def, v == "" || v == "0" || v == "1"
	}
	one, ok := flag("qos", "mqtt-qos", true)
	if !ok {
		return bad("The quality of service must be 0 or 1.")
	}
	if !one {
		m.QoS = 0
	}
	if m.Retain, ok = flag("retain", "mqtt-retain", false); !ok {
		return bad("retain must be 0 or 1.")
	}
	if h := r.Header.Get("mqtt-payload-format-indicator"); h != "" {
		text := h == "1"
		if m.UTF8 = &text; !text && h != "0" {
			return bad("mqtt-payload-format-indicator must be 0 or 1.")
		}
	}
	var err error
	if m.ResponseTopic, err = url.PathUnescape(r.Header.Get("mqtt-response-topic")); err != nil || m.ResponseTopic != "" && !mqtt.ValidTopic(m.ResponseTopic) {
		return bad("mqtt-response-topic must be a percent-encoded topic.")
	}
	if h := r.Header.Get("mqtt-correlation-data"); h != "" {
		if m.Correlation, err = base64.StdEncoding.DecodeString(h); err != nil {
			return bad("mqtt-correlation-data must be Base64.")
		}
	}
	if h := r.Header.Get("mqtt-user-properties"); h != "" {
		raw, err := base64.StdEncoding.DecodeString(h)
		var list []map[string]string
		if err != nil || json.Unmarshal(raw, &list) != nil {
			return bad(`mqtt-user-properties must be a JSON array of objects, like [{"name":"value"}], in Base64.`)
		}
		for _, one := range list {
			for k, v := range one {
				m.User = append(m.User, [2]string{k, v})
			}
		}
	}
	if h := r.Header.Get("mqtt-message-expiry-interval"); h != "" {
		n, err := strconv.ParseUint(h, 10, 32)
		if err != nil {
			return bad("mqtt-message-expiry-interval must be a number of seconds.")
		}
		m.Expires = now.Add(time.Duration(n) * time.Second)
	}
	if m.Payload, err = io.ReadAll(io.LimitReader(r.Body, maxPublishBytes+1)); err != nil {
		return bad("The body could not be read: %v.", err)
	}
	if len(m.Payload) > maxPublishBytes {
		return topicError(w, 413, "PayloadTooLarge", "A message has at most 1 MB.")
	}
	if !p.MayPublish(c, m.Topic) {
		return topicError(w, 403, "Forbidden", "The principal '%s' may not publish to %s: no topic space has it, or none that a role lets it publish to.", c.Name, m.Topic)
	}
	if f := b.Publish(m, ""); f != nil {
		return topicError(w, 409, "Conflict", "%s.", f.Text)
	}
	p.Published(c, m)
	w.WriteHeader(http.StatusNoContent)
	return "published a message to " + m.Topic
}

func expiryText(m *mqtt.Message) any {
	if m.Expires.IsZero() {
		return nil
	}
	return m.Expires.UTC().Format(time.RFC3339)
}

func mqttRetainedGet(w http.ResponseWriter, r *http.Request, b *mqtt.Broker, p *mqttPolicy, c mqtt.Client) string {
	topic := r.URL.Query().Get("topic")
	if !mqtt.ValidTopic(topic) {
		return topicError(w, 400, "BadRequest", "The query parameter topic must be a topic, percent-encoded; got %q.", topic)
	}
	if !p.MaySubscribe(c, topic) {
		return topicError(w, 403, "Forbidden", "The principal '%s' may not subscribe to %s.", c.Name, topic)
	}
	list := b.Retained(topic)
	if len(list) == 0 {
		return topicError(w, 404, "NotFound", "No message is retained on %s.", topic)
	}
	m, h := list[0], w.Header()
	h.Set("x-ms-mqtt-topic", m.Topic)
	h.Set("x-ms-mqtt-qos", strconv.Itoa(int(m.QoS)))
	h.Set("x-ms-mqtt-size", strconv.Itoa(m.Size()))
	h.Set("x-ms-mqtt-last-modified", m.At.UTC().Format(time.RFC3339))
	if e, _ := expiryText(m).(string); e != "" {
		h.Set("x-ms-mqtt-expiry", e)
	}
	h.Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(m.Payload)
	return "the message retained on " + topic
}

func mqttRetainedList(w http.ResponseWriter, r *http.Request, b *mqtt.Broker, p *mqttPolicy, c mqtt.Client) string {
	q := r.URL.Query()
	filter, after := q.Get("topicFilter"), ""
	if token := q.Get("continuationToken"); token != "" {
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || filter != "" {
			return topicError(w, 400, "BadRequest", "continuationToken must be one from a nextLink, with no topicFilter.")
		}
		filter, after, _ = strings.Cut(string(raw), "\x00")
	}
	if !mqtt.ValidFilter(filter) {
		return topicError(w, 400, "BadRequest", "The query parameter topicFilter must be a topic filter, percent-encoded; got %q.", filter)
	}
	most, err := intParam(q, "maxResults", 100, 1, 100)
	if err != nil {
		return topicError(w, 400, "BadRequest", "%s", err)
	}
	if !p.MaySubscribe(c, filter) {
		return topicError(w, 403, "Forbidden", "The principal '%s' may not subscribe to %s.", c.Name, filter)
	}
	list, next := []map[string]any{}, any(nil)
	for _, m := range b.Retained(filter) {
		if m.Topic <= after {
			continue
		}
		if len(list) == most {
			last := str(list[most-1]["topic"])
			next = "https://" + r.Host + "/mqtt/retainedMessages?" + url.Values{"continuationToken": {base64.RawURLEncoding.EncodeToString([]byte(filter + "\x00" + last))},
				"maxResults": {strconv.Itoa(most)}, "api-version": {q.Get("api-version")}}.Encode()
			break
		}
		list = append(list, map[string]any{"topic": m.Topic, "qos": m.QoS, "size": m.Size(), "expiry": expiryText(m), "lastModifiedTime": m.At.UTC().Format(time.RFC3339)})
	}
	writeJSON(w, 200, map[string]any{"nextLink": next, "retainedMessages": list})
	return fmt.Sprintf("%d retained message(s)", len(list))
}
