package azure

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// EVENT GRID CUSTOM TOPICS: publishing your own events to a topic's
// endpoint, delivered to the topic's subscriptions by the same machinery as
// the system sources (eventgrid_delivery.go).
//
// From post-to-custom-topic.md, authenticate-with-access-keys-shared-access-
// signatures.md, event-schema.md, cloud-event-schema.md,
// event-schema-compatibility.md and input-mappings.md (read 2026-12-18),
// and from azure-eventgrid 4.22.1, the publisher SDK, recorded against a
// listener the same day:
//
//   - ENDPOINT: `https://{topic}.{region}-1.eventgrid.azure.net/api/events`
//     in Azure; here `{topic}.{region}-1.eventgrid.nimbus.localhost:{port}`,
//     carrying our port as every Azure data plane here does. The topic name
//     is one label and the region another, so the certificate is a wildcard
//     per region, issued at handshake time for a region that holds a topic
//     (GetCertificate), as a container app environment's is.
//   - REQUEST: POST, with `api-version=2018-01-01` in the query from the SDK
//     and nothing from Microsoft's curl sample, so it is not required.
//     EventGridSchema is a JSON ARRAY (`application/json`); CloudEvents a
//     batch array (`application/cloudevents-batch+json`, what the SDK sends)
//     or one object (`application/cloudevents+json`); a CustomEventSchema
//     topic takes an array of whatever the publisher writes.
//   - AUTH: the `aeg-sas-key` header or query parameter, holding key1 or
//     key2; or a SAS token in `aeg-sas-token` or
//     `Authorization: SharedAccessSignature`. The token is
//     `r={resource}&e={expiry}&s={signature}`, the signature HMAC-SHA256
//     with the base64-decoded key over `r=...&e=...` exactly as sent -- the
//     SDK's generate_sas and Microsoft's C# and Python samples agree, and the
//     page's prose ("SHA-256 over the resource URI and expiry separated by
//     CRLF") does not, so the code is what is followed. "A SAS token is
//     valid for all resources prefixed with the resource URI", so the topic
//     endpoint must start with `r` (its query, which the SDK fills with
//     `apiVersion`, is not part of that). The signature is checked BEFORE
//     the clock, as Nimbus does everywhere: a token whose expiry was moved
//     is not a question about time. disableLocalAuth refuses both, leaving
//     a Microsoft Entra bearer token (eventgrid_entra.go). A domain is
//     published to the same way (eventgrid_domains.go).
//   - ANSWERS: 200 with no body; 400 for an event of the wrong shape; 401 for
//     a bad key; 404 for a wrong endpoint; 413 past 1 MB or 5,000 events.
//     The error document is `{"error":{"code","message"}}`, Microsoft's
//     shape; the codes' spelling is Nimbus's, as the page gives only
//     "<HTTP status code>".
//
// What an EventGridSchema event must carry is event-schema.md's table: id,
// subject, eventType, eventTime and data; `topic`, if sent, must be the
// topic's ARM id "exactly"; `metadataVersion`, if sent, "1"; `dataVersion`
// is stamped empty when absent. A CloudEvent needs CloudEvents 1.0's
// required attributes: id, source, type and specversion "1.0". A custom
// event is mapped through the topic's inputSchemaMapping: id and eventTime
// generated when unmapped, subject, eventType and dataVersion from a mapped
// field or the default, and `data` the whole original event, as Microsoft's
// example output shows.
//
// Delivery follows event-schema-compatibility.md: Event Grid input goes out
// as Event Grid or CloudEvents; CloudEvents input as CloudEvents only;
// custom input as any of the three, CustomInputSchema being the event as it
// arrived. A subscription asking for anything else is refused at create.
// The Event Grid to CloudEvents mapping is Nimbus's (id, topic as source,
// subject, eventType as type, eventTime as time, data), the one the system
// sources already use, since no page read gives one.

const (
	// EventGridSuffix is the DNS suffix of a topic's endpoint. Real
	// Azure's is {topic}.{region}-1.eventgrid.azure.net/api/events.
	EventGridSuffix = "eventgrid.nimbus.localhost"

	customTopicType  = "Microsoft.EventGrid.Topics"
	maxPublishBytes  = 1 << 20
	maxPublishEvents = 5000
)

func (s *Server) eventGridSuffix() string { return withPort(EventGridSuffix, s.cfg.PublicURL) }

func topicRegionLabel(body map[string]any) string {
	return strings.ToLower(strings.ReplaceAll(str(body["location"]), " ", "")) + "-1"
}

// topicHost is a topic's endpoint hostname, without a port.
func topicHost(name string, body map[string]any) string {
	return strings.ToLower(name) + "." + topicRegionLabel(body) + "." + EventGridSuffix
}

// topicForHost is the custom topic a data-plane request addresses.
func (s *Server) topicForHost(host string) (*core.Resource, bool) {
	h := strings.ToLower(hostOnly(host))
	if !strings.HasSuffix(h, "."+EventGridSuffix) {
		return nil, false
	}
	for _, r := range s.store.List(func(r *core.Resource) bool { return isPublisherType(r.Type) }) {
		var b map[string]any
		if json.Unmarshal(r.Body, &b) == nil && topicHost(r.Name, b) == h {
			return r, true
		}
	}
	// A name under the suffix that no topic owns is still ours to answer:
	// it is a wrong endpoint, not a request for ARM.
	return nil, true
}

// topicRegionDomain reports whether `{region}-1.eventgrid...` belongs to a
// live topic, domain or namespace, or `{region}-1.ts.eventgrid...` to a
// namespace's MQTT broker, for GetCertificate.
func (s *Server) topicRegionDomain(parent string) bool {
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return isPublisherType(r.Type) || eq(r.Type, typeEventGridNamespace)
	}) {
		var b map[string]any
		if json.Unmarshal(r.Body, &b) != nil {
			continue
		}
		if topicRegionLabel(b)+"."+EventGridSuffix == parent {
			return true
		}
		if _, on := mqttSettings(r); on && topicRegionLabel(b)+mqttLabel+EventGridSuffix == parent {
			return true
		}
	}
	return false
}

// --- keys --------------------------------------------------------------------

// topicKeys are a topic's two access keys. Derived from its id, as they
// always were, with a generation per key that regenerateKey moves on, kept
// in the body's nimbusKeyGeneration so a restart keeps the regenerated one.
func topicKeys(res *core.Resource) [2]string {
	var b map[string]any
	_ = json.Unmarshal(res.Body, &b)
	gens, _ := b["nimbusKeyGeneration"].(map[string]any)
	var out [2]string
	for i, name := range []string{"key1", "key2"} {
		label := "eventgrid-" + name
		if g, _ := gens[name].(float64); g > 0 {
			label = fmt.Sprintf("%s/%d", label, int(g))
		}
		out[i] = workspaceKey(res.ID, label)
	}
	return out
}

// eventGridAction answers listKeys and regenerateKey on a topic: azurerm
// stores primary_access_key and compares it on every refresh, and az's
// `topic key regenerate` reads both keys from the answer. regenerateKey
// fell through to the generic empty answer until 2026-12-18 (measured:
// both keys null).
func (s *Server) eventGridAction(t target, body map[string]any) (int, any, bool) {
	if !eq(t.Action, "listKeys") && !eq(t.Action, "regenerateKey") {
		return 0, nil, false
	}
	res, err := s.store.Get(t.ID)
	if err != nil || !hasEventGridKeys(res.Type) {
		return 0, nil, false
	}
	if eq(t.Action, "regenerateKey") {
		which := strings.ToLower(str(body["keyName"]))
		if which != "key1" && which != "key2" {
			return 400, armErrorBody("InvalidRequest", fmt.Sprintf("keyName must be key1 or key2; got %q.", str(body["keyName"]))), true
		}
		if err := s.store.Update(t.ID, func(b map[string]any) error {
			gens, _ := b["nimbusKeyGeneration"].(map[string]any)
			if gens == nil {
				gens = map[string]any{}
			}
			g, _ := gens[which].(float64)
			gens[which] = g + 1
			b["nimbusKeyGeneration"] = gens
			return nil
		}); err != nil {
			return 0, nil, false
		}
		if res, err = s.store.Get(t.ID); err != nil {
			return 0, nil, false
		}
	}
	k := topicKeys(res)
	return 200, map[string]any{"key1": k[0], "key2": k[1]}, true
}

func armErrorBody(code, message string) map[string]any {
	return map[string]any{"error": map[string]any{"code": code, "message": message}}
}

// --- the data plane ------------------------------------------------------------

func topicError(w http.ResponseWriter, status int, code, format string, args ...any) string {
	msg := fmt.Sprintf(format, args...)
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": msg}})
	return msg
}

// serveTopic is a POST to a custom topic's endpoint.
func (s *Server) serveTopic(w http.ResponseWriter, r *http.Request, res *core.Resource) string {
	if res == nil {
		return topicError(w, 404, "NotFound", "No Event Grid topic answers at %s.", hostOnly(r.Host))
	}
	if !strings.EqualFold(strings.TrimSuffix(r.URL.Path, "/"), "/api/events") {
		return topicError(w, 404, "NotFound", "An Event Grid topic takes events at /api/events, not %s.", r.URL.Path)
	}
	if r.Method != http.MethodPost {
		return topicError(w, 405, "MethodNotAllowed", "Events are published to a topic with POST, not %s.", r.Method)
	}
	var topic map[string]any
	_ = json.Unmarshal(res.Body, &topic)
	props, _ := topic["properties"].(map[string]any)
	if why := networkRefusal(props, r.RemoteAddr); why != "" {
		return topicError(w, 403, "Forbidden", "The request is not authorized: %s", why)
	}
	if status, msg := s.topicAuthorized(r, res, props, time.Now()); msg != "" {
		code := "Unauthorized"
		if status == http.StatusForbidden {
			code = "Forbidden"
		}
		return topicError(w, status, code, "%s", msg)
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPublishBytes+1))
	if err != nil {
		return topicError(w, 400, "BadRequest", "The request body could not be read: %v.", err)
	}
	if len(raw) > maxPublishBytes {
		return topicError(w, 413, "PayloadTooLarge", "The events exceed Event Grid's 1 MB limit for one request.")
	}
	domainID := ""
	if eq(res.Type, typeEventGridDomain) {
		domainID = res.ID
	}
	events, err := parseTopicEvents(raw, r.Header.Get("Content-Type"), res.ID, props, s.domainTopicID(domainID))
	if err != nil {
		if err == errTooManyEvents {
			return topicError(w, 413, "PayloadTooLarge", "%s", err)
		}
		return topicError(w, 400, "BadRequest", "%s", err)
	}
	now := time.Now().UTC()
	for _, ev := range events {
		if domainID == "" {
			s.publish(res.ID, customTopicType, ev.eventType, ev.subject, now, ev.build)
			continue
		}
		// A domain event goes to its domain topic's subscriptions and to
		// the domain-scope ones, which Microsoft says receive "all events
		// sent to the event domain, regardless of which topic".
		s.publish(ev.domainTopic, domainTopicType, ev.eventType, ev.subject, now, ev.build)
		s.publish(res.ID, domainTopicType, ev.eventType, ev.subject, now, ev.build)
	}
	w.WriteHeader(200)
	return fmt.Sprintf("published %d event(s) to %s", len(events), res.Name)
}

// topicAuthorized is "" when the request may publish, else the status and
// the reason. A key or SAS token is "local auth"; a bearer token is
// Microsoft Entra (eventgrid_entra.go). disableLocalAuth leaves Entra only.
func (s *Server) topicAuthorized(r *http.Request, res *core.Resource, props map[string]any, now time.Time) (int, string) {
	key := r.Header.Get("aeg-sas-key")
	if key == "" {
		key = r.URL.Query().Get("aeg-sas-key")
	}
	token := r.Header.Get("aeg-sas-token")
	if a := r.Header.Get("Authorization"); token == "" && len(a) > 22 && strings.EqualFold(a[:22], "SharedAccessSignature ") {
		token = strings.TrimSpace(a[22:])
	}
	if key == "" && token == "" {
		if a := r.Header.Get("Authorization"); len(a) > 7 && strings.EqualFold(a[:7], "bearer ") {
			return s.entraPublishAuthorized(r, res, now)
		}
		return 401, "The request carries no aeg-sas-key, aeg-sas-token, SharedAccessSignature or Microsoft Entra bearer token; publishing to Event Grid needs one of them."
	}
	if b, _ := props["disableLocalAuth"].(bool); b {
		return 401, "This " + publisherNoun(res) + " has disableLocalAuth set, which refuses keys and SAS tokens: publish with a Microsoft Entra token instead."
	}
	keys := topicKeys(res)
	if key != "" {
		for _, k := range keys {
			if subtle.ConstantTimeCompare([]byte(key), []byte(k)) == 1 {
				return 0, ""
			}
		}
		return 401, "The aeg-sas-key matches neither of the " + publisherNoun(res) + "'s keys."
	}
	if msg := verifyTopicSAS(token, str(props["endpoint"]), keys, now); msg != "" {
		return 401, msg
	}
	return 0, ""
}

func publisherNoun(res *core.Resource) string {
	if eq(res.Type, typeEventGridDomain) {
		return "domain"
	}
	return "topic"
}

// verifyTopicSAS checks `r=...&e=...&s=...`: the signature, then that the
// token names a resource the endpoint lies under, then its expiry.
func verifyTopicSAS(token, endpoint string, keys [2]string, now time.Time) string {
	var rRaw, eRaw, sRaw string
	var haveR, haveE, haveS bool
	for _, part := range strings.Split(token, "&") {
		k, v, _ := strings.Cut(part, "=")
		switch {
		case k == "r" && !haveR:
			rRaw, haveR = v, true
		case k == "e" && !haveE:
			eRaw, haveE = v, true
		case k == "s" && !haveS:
			sRaw, haveS = v, true
		}
	}
	if !haveR || !haveE || !haveS {
		return "The SAS token must carry r=, e= and s=."
	}
	sig, err := url.QueryUnescape(sRaw)
	if err != nil {
		return "The SAS token's s= is not URL-encoded correctly."
	}
	given, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return "The SAS token's signature is not base64."
	}
	signed := false
	for _, k := range keys {
		kb, _ := base64.StdEncoding.DecodeString(k)
		m := hmac.New(sha256.New, kb)
		m.Write([]byte("r=" + rRaw + "&e=" + eRaw))
		if hmac.Equal(m.Sum(nil), given) {
			signed = true
		}
	}
	if !signed {
		return "The SAS token's signature does not match either of the keys."
	}
	resource, err := url.QueryUnescape(rRaw)
	if err != nil {
		return "The SAS token's r= is not URL-encoded correctly."
	}
	resource, _, _ = strings.Cut(resource, "?")
	if resource == "" || !strings.HasPrefix(strings.ToLower(endpoint), strings.ToLower(resource)) {
		return fmt.Sprintf("The SAS token was signed for %s, and this topic's endpoint %s does not lie under it.", resource, endpoint)
	}
	expRaw, err := url.QueryUnescape(eRaw)
	if err != nil {
		return "The SAS token's e= is not URL-encoded correctly."
	}
	exp, ok := parseSASExpiry(expRaw)
	if !ok {
		return fmt.Sprintf("The SAS token's expiry %q is not a date Nimbus can read.", expRaw)
	}
	if now.After(exp) {
		return fmt.Sprintf("The SAS token expired at %s.", exp.UTC().Format(time.RFC3339))
	}
	return ""
}

// parseSASExpiry reads the expiry the clients write: Python's
// str(datetime) (the SDK), its isoformat() (Microsoft's sample, naive and
// so UTC), RFC 3339, and .NET's en-US ToString() (Microsoft's C# sample).
func parseSASExpiry(s string) (time.Time, bool) {
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999Z07:00",
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"1/2/2006 3:04:05 PM",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// --- the events ------------------------------------------------------------------

type topicEvent struct {
	eventType, subject string
	build              func(schema string) []byte
	// domainTopic is the domain topic a domain event is for: the ARM id of
	// the topic it names, whether or not that topic exists.
	domainTopic string
}

var errTooManyEvents = fmt.Errorf("A request may carry at most %d events.", maxPublishEvents)

// parseTopicEvents reads a publish request's events. domainTopic is nil for
// a custom topic; for a domain it turns the topic an event names into that
// domain topic's id, and every event must name one.
func parseTopicEvents(raw []byte, contentType, topicID string, props map[string]any, domainTopic func(string) (string, error)) ([]topicEvent, error) {
	var any_ any
	if err := json.Unmarshal(raw, &any_); err != nil {
		return nil, fmt.Errorf("The body is not JSON: %v.", err)
	}
	schema := str(props["inputSchema"])
	var items []any
	switch v := any_.(type) {
	case []any:
		items = v
	case map[string]any:
		// Only CloudEvents has a single-event form.
		if !eq(schema, "CloudEventSchemaV1_0") {
			return nil, fmt.Errorf("Events are published to this topic as a JSON array, even when there is one.")
		}
		items = []any{v}
	default:
		return nil, fmt.Errorf("Events are published as a JSON array of objects.")
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("The array holds no events.")
	}
	if len(items) > maxPublishEvents {
		return nil, errTooManyEvents
	}
	var out []topicEvent
	for i, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Event %d is not a JSON object.", i)
		}
		var ev topicEvent
		var err error
		switch {
		case eq(schema, "CloudEventSchemaV1_0"):
			ev, err = cloudInputEvent(m)
			if err == nil && domainTopic != nil {
				// Microsoft: "specify the name of the Event Grid topic in
				// the event domain as the value of the source property".
				// Delivered as sent: the page gives no rewritten source.
				ev.domainTopic, err = domainTopic(str(m["source"]))
			}
		case eq(schema, "CustomEventSchema"):
			ev, err = customInputEvent(m, topicID, props, domainTopic)
		default:
			ev, err = gridInputEvent(m, topicID, domainTopic)
		}
		if err != nil {
			return nil, fmt.Errorf("Event %d: %v", i, err)
		}
		out = append(out, ev)
	}
	return out, nil
}

func gridInputEvent(m map[string]any, topicID string, domainTopic func(string) (string, error)) (topicEvent, error) {
	for _, f := range []string{"id", "subject", "eventType", "eventTime"} {
		if s, ok := m[f].(string); !ok || s == "" {
			return topicEvent{}, fmt.Errorf("%s is required and must be a string.", f)
		}
	}
	if _, ok := m["data"]; !ok {
		return topicEvent{}, fmt.Errorf("data is required.")
	}
	if _, ok := parseEventTime(str(m["eventTime"])); !ok {
		return topicEvent{}, fmt.Errorf("eventTime %q is not a date and time.", str(m["eventTime"]))
	}
	target := ""
	if domainTopic != nil {
		// Microsoft: "specify the name of the Event Grid topic in the
		// event domain as the value of the topic property".
		t, err := domainTopic(str(m["topic"]))
		if err != nil {
			return topicEvent{}, err
		}
		topicID, target = t, t
	} else if t, ok := m["topic"]; ok && str(t) != topicID {
		return topicEvent{}, fmt.Errorf("topic, when sent, must be this topic's id %s exactly; got %v.", topicID, t)
	}
	if v, ok := m["metadataVersion"]; ok && str(v) != "1" {
		return topicEvent{}, fmt.Errorf("metadataVersion, when sent, must be \"1\"; got %v.", v)
	}
	eg := map[string]any{}
	for k, v := range m {
		eg[k] = v
	}
	eg["topic"], eg["metadataVersion"] = topicID, "1"
	if _, ok := eg["dataVersion"]; !ok {
		eg["dataVersion"] = ""
	}
	ev := gridEvent(eg, nil)
	ev.domainTopic = target
	return ev, nil
}

// gridEvent builds an event whose canonical form is Event Grid's; orig,
// for a custom topic, is the event as published.
func gridEvent(eg, orig map[string]any) topicEvent {
	return topicEvent{
		eventType: str(eg["eventType"]), subject: str(eg["subject"]),
		build: func(schema string) []byte {
			var out any = eg
			switch {
			case eq(schema, "CloudEventSchemaV1_0"):
				out = map[string]any{
					"id": eg["id"], "source": eg["topic"], "subject": eg["subject"], "type": eg["eventType"],
					"time": eg["eventTime"], "data": eg["data"], "specversion": "1.0",
				}
			case eq(schema, "CustomInputSchema"):
				if orig == nil {
					return nil
				}
				out = orig
			}
			raw, _ := json.Marshal(out)
			return raw
		},
	}
}

func cloudInputEvent(m map[string]any) (topicEvent, error) {
	for _, f := range []string{"id", "source", "type"} {
		if s, ok := m[f].(string); !ok || s == "" {
			return topicEvent{}, fmt.Errorf("%s is required and must be a string.", f)
		}
	}
	if str(m["specversion"]) != "1.0" {
		return topicEvent{}, fmt.Errorf("specversion must be \"1.0\"; got %v.", m["specversion"])
	}
	raw, _ := json.Marshal(m)
	return topicEvent{
		eventType: str(m["type"]), subject: str(m["subject"]),
		build: func(schema string) []byte {
			if !eq(schema, "CloudEventSchemaV1_0") {
				return nil // refused at create: Microsoft's compatibility table
			}
			return raw
		},
	}, nil
}

func customInputEvent(m map[string]any, topicID string, props map[string]any, domainTopic func(string) (string, error)) (topicEvent, error) {
	mapping, _ := props["inputSchemaMapping"].(map[string]any)
	mp, _ := mapping["properties"].(map[string]any)
	field := func(name string) (string, bool) {
		spec, _ := mp[name].(map[string]any)
		if f := str(spec["sourceField"]); f != "" {
			if v := str(m[f]); v != "" {
				return v, true
			}
		}
		if d := str(spec["defaultValue"]); d != "" {
			return d, true
		}
		return "", false
	}
	target := ""
	if domainTopic != nil {
		// A domain's mapping names the field holding the domain topic as
		// properties.topic (event-domains.md).
		name, _ := field("topic")
		t, err := domainTopic(name)
		if err != nil {
			return topicEvent{}, err
		}
		topicID, target = t, t
	}
	eg := map[string]any{"topic": topicID, "metadataVersion": "1", "data": m}
	if v, ok := field("id"); ok {
		eg["id"] = v
	} else {
		eg["id"] = newUUID()
	}
	if v, ok := field("eventTime"); ok {
		eg["eventTime"] = v
	} else {
		eg["eventTime"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	for _, name := range []string{"eventType", "subject"} {
		v, ok := field(name)
		if !ok {
			return topicEvent{}, fmt.Errorf("the topic's inputSchemaMapping gives no %s for this event: map a field that holds one, or give a defaultValue.", name)
		}
		eg[name] = v
	}
	eg["dataVersion"], _ = field("dataVersion")
	ev := gridEvent(eg, m)
	ev.domainTopic = target
	return ev, nil
}

func parseEventTime(s string) (time.Time, bool) {
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999Z0700", // `date +%Y-%m-%dT%H:%M:%S%z`, Microsoft's curl sample
		"2006-01-02T15:04:05.999999999",      // Get-Date -Format s, its PowerShell sample
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
