package azure

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"
)

// EVENT GRID WEBHOOKS, on hostnames Nimbus serves and nowhere else.
//
// Microsoft (event-handlers.md, read 2026-12-18): "Event Grid only supports
// HTTPS webhook endpoints", and a self-signed certificate is not accepted
// for validation. A URL off this machine would be the network, which Nimbus
// never reaches, so a webhook must be `https://` on a `*.nimbus.localhost`
// name at Nimbus's own port -- a web app, a function app's HTTP trigger, a
// container app -- and anything else is refused at create by name.
//
// The validation handshake is SYNCHRONOUS, at create and whenever the URL
// is sent again (end-point-validation-event-grid-events-schema.md): an
// EventGridSchema subscription POSTs a
// `Microsoft.EventGrid.SubscriptionValidationEvent` with
// `aeg-event-type: SubscriptionValidation`, and wants 200 -- "HTTP 202
// Accepted isn't recognized" -- echoing `validationResponse`; a
// CloudEventSchemaV1_0 subscription sends the CloudEvents abuse-protection
// OPTIONS with `WebHook-Request-Origin` and wants `WebHook-Allowed-Origin`
// back (end-point-validation-cloud-events-schema.md). A failure refuses the
// subscription with 400; the wording is Nimbus's. The asynchronous handshake
// through `validationUrl` is not offered: the event carries no
// validationUrl, since nothing here would answer it.
//
// The URL can carry a secret in its query, so it is kept beside the body
// as ARM keeps it: a read answers `endpointBaseUrl` without the query, and
// POST .../getFullUrl answers `endpointUrl`, which is how azurerm reads it
// back (FlattenEventSubscriptionWebhookEndpoint).
//
// Requests to the endpoint are served by Nimbus's own handler in process --
// the hostname is Nimbus's -- rather than over a socket to itself.

const webhookSecret = "endpointUrl"

// localReply is what one of Nimbus's own HTTPS endpoints answered.
type localReply struct {
	status   int
	header   http.Header
	body     []byte
	timedOut bool
}

// eventGridTimeout is how long Event Grid waits for an answer: "Event Grid
// waits 30 seconds for a response after delivering a message."
const eventGridTimeout = 30 * time.Second

// localCall sends a request to a URL Nimbus serves and waits for it.
func (s *Server) localCall(method, rawURL string, header http.Header, body []byte) localReply {
	u, err := url.Parse(rawURL)
	if err != nil {
		return localReply{status: 400}
	}
	req := httptest.NewRequest(method, u.RequestURI(), bytes.NewReader(body))
	req.Host = u.Host
	req.TLS = &tls.ConnectionState{ServerName: u.Hostname()}
	for k, vs := range header {
		req.Header[k] = append([]string(nil), vs...)
	}
	if s.egLocal != nil {
		return s.egLocal(req)
	}
	ctx, cancel := context.WithTimeout(context.Background(), eventGridTimeout)
	defer cancel()
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.ServeHTTP(rec, req)
	}()
	select {
	case <-done:
		return localReply{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
	case <-ctx.Done():
		return localReply{timedOut: true}
	}
}

// webhookAllowed refuses a URL that is not Nimbus's own.
func (s *Server) webhookAllowed(raw string) error {
	u, err := url.Parse(raw)
	ours := ""
	if pu, perr := url.Parse(s.cfg.PublicURL); perr == nil {
		ours = pu.Port()
	}
	if err != nil || u.Scheme != "https" || !strings.HasSuffix(strings.ToLower(u.Hostname()), ".nimbus.localhost") || u.Port() != ours {
		return fmt.Errorf("Nimbus delivers to a webhook only on a hostname it serves: https://{name}.nimbus.localhost:%s/..., "+
			"such as a web app, a function app's HTTP trigger or a container app. %s is refused, as anything else would be "+
			"the network (Event Grid also accepts only HTTPS)", ours, raw)
	}
	return nil
}

// webhookBase is the URL without its query, which is what a read shows.
func webhookBase(raw string) string {
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		return raw[:i]
	}
	return raw
}

// isEventSubscriptionType is every type of event subscription there is. Until
// 2026-12-23 only the scoped and the system-topic ones were here, so a webhook
// subscribed under a topic, a domain or a domain topic had its URL left in the
// body, query and all, and was delivered to no URL.
func isEventSubscriptionType(typ string) bool {
	for _, t := range []string{typeEventGridSubscription, typeEventGridSystemTopicSub, typeEventGridTopicSub,
		typeEventGridDomainSub, typeEventGridDomainTopicSub, typeNamespaceTopicSub} {
		if eq(typ, t) {
			return true
		}
	}
	return false
}

// checkWebhook holds a webhook to Nimbus's hostnames and runs the
// validation handshake when the URL is sent.
func (s *Server) checkWebhook(t target, schema string, dp map[string]any, source string) *armError {
	raw := str(dp["endpointUrl"])
	if raw == "" {
		if s.secretsOf(t.ID)[webhookSecret] != "" {
			return nil // an update that does not resend the URL keeps it
		}
		return badSubscription("A WebHook destination needs properties.endpointUrl.")
	}
	if err := s.webhookAllowed(raw); err != nil {
		return badSubscription("%s.", err.Error())
	}
	var why string
	if eq(schema, "CloudEventSchemaV1_0") {
		why = s.cloudEventsHandshake(raw)
	} else {
		why = s.eventGridHandshake(raw, source)
	}
	if why != "" {
		return badSubscription("Webhook validation handshake failed for %s: %s.", webhookBase(raw), why)
	}
	return nil
}

func (s *Server) eventGridHandshake(raw, source string) string {
	code := newUUID()
	ev := []map[string]any{{
		"id": newUUID(), "topic": source, "subject": "", "eventType": "Microsoft.EventGrid.SubscriptionValidationEvent",
		"eventTime": time.Now().UTC().Format(time.RFC3339Nano), "data": map[string]any{"validationCode": code},
		"dataVersion": "2", "metadataVersion": "1",
	}}
	h := http.Header{}
	h.Set("aeg-event-type", "SubscriptionValidation")
	h.Set("Content-Type", "application/json")
	rep := s.localCall(http.MethodPost, raw, h, mustJSON(ev))
	switch {
	case rep.timedOut:
		return "the endpoint did not answer within 30 seconds"
	case rep.status != 200:
		return fmt.Sprintf("the validation POST answered %d; it must answer 200 with the validationResponse", rep.status)
	}
	var out map[string]any
	if json.Unmarshal(rep.body, &out) != nil || str(out["validationResponse"]) != code {
		return "the answer did not echo the validationCode as validationResponse"
	}
	return ""
}

func (s *Server) cloudEventsHandshake(raw string) string {
	const origin = "eventgrid.azure.net"
	h := http.Header{}
	h.Set("WebHook-Request-Origin", origin)
	rep := s.localCall(http.MethodOptions, raw, h, nil)
	switch {
	case rep.timedOut:
		return "the endpoint did not answer within 30 seconds"
	case rep.status != 200:
		return fmt.Sprintf("the CloudEvents validation OPTIONS answered %d; it must answer 200 with WebHook-Allowed-Origin", rep.status)
	}
	if got := rep.header.Get("WebHook-Allowed-Origin"); got != origin && got != "*" {
		return "the answer carried no WebHook-Allowed-Origin for " + origin
	}
	return ""
}

// notification posts events the way Event Grid does: an array for
// EventGridSchema, one event for CloudEvents.
func (s *Server) notification(rawURL string, sub egSubscription, p *egPending) localReply {
	h, body := sub.httpEvent(p)
	return s.localCall(http.MethodPost, rawURL, h, body)
}

// httpEvent is one event as the HTTP request that carries it.
func (sub egSubscription) httpEvent(p *egPending) (http.Header, []byte) {
	schema, event := sub.schema, p.Event
	h := http.Header{}
	for _, c := range sub.headersFor(event) {
		switch strings.ToLower(c.name) {
		case "content-type", "content-length", "host", "connection", "transfer-encoding":
			continue // the request's own framing
		}
		h.Set(c.name, c.value)
	}
	for k, v := range sub.aegHeaders(p) {
		h.Set(k, v)
	}
	body := append(append([]byte("["), event...), ']')
	h.Set("Content-Type", "application/json")
	if eq(schema, "CloudEventSchemaV1_0") {
		body = event
		h.Set("Content-Type", "application/cloudevents+json; charset=utf-8")
	}
	return h, body
}

func (s *Server) toWebhook(sub egSubscription, p *egPending) egOutcome {
	eventType := p.EventType
	rep := s.notification(sub.url, sub, p)
	o := outcomeOf(rep.status, rep.timedOut, true)
	o.status = rep.status
	if o.ok {
		s.egNote(sub, rep.status, "delivered "+eventType+" to webhook "+webhookBase(sub.url))
	} else {
		s.egNote(sub, rep.status, fmt.Sprintf("%s not delivered to webhook %s: %s", eventType, webhookBase(sub.url), o.name))
	}
	return o
}

// eventSubscriptionAction answers POST .../getFullUrl, a webhook's full URL,
// and .../getDeliveryAttributes, the custom headers with their secrets.
func (s *Server) eventSubscriptionAction(t target) (map[string]any, bool) {
	typ := strings.TrimSuffix(t.Type, "/"+t.Action)
	if !isEventSubscriptionType(typ) || (!eq(t.Action, "getFullUrl") && !eq(t.Action, "getDeliveryAttributes")) {
		return nil, false
	}
	res, err := s.store.Get(t.ID)
	if err != nil {
		return nil, false
	}
	if eq(t.Action, "getFullUrl") {
		return map[string]any{"endpointUrl": res.Secrets[webhookSecret]}, true
	}
	var b map[string]any
	_ = json.Unmarshal(res.Body, &b)
	props, _ := b["properties"].(map[string]any)
	dp, _ := subscriptionDestinationBlock(props)["properties"].(map[string]any)
	list := asSlice(dp["deliveryAttributeMappings"])
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		if secret, _ := p["isSecret"].(bool); secret {
			p["value"] = res.Secrets[headerSecret+strings.ToLower(str(m["name"]))]
		}
	}
	if list == nil {
		list = []any{}
	}
	return map[string]any{"value": list}, true
}
