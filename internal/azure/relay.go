package azure

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/azure/relay"
	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/ws"
)

// AZURE RELAY: namespaces and hybrid connections in ARM, and the connections
// themselves on Nimbus's own Azure port, at the namespace's hostname:
//
//	wss://{namespace}/$hc/{path}?sb-hc-action=listen    a listener
//	wss://{namespace}/$hc/{path}?sb-hc-action=connect   a sender's WebSocket
//	https://{namespace}/{path}                          a sender's request
//
// The joining is in internal/azure/relay. A caller proves itself with a
// shared access signature or a Microsoft Entra token, in the query, in the
// ServiceBusAuthorization header or, for a request, in Authorization.
//
// From Microsoft's protocol guide, az 2.90.0's relay commands, whose creates
// accept only 200, and azurerm 4.81.0 (read 2026-12-23). The guide gives no
// status for a sender's WebSocket when nobody listens, and gives an HTTP
// request 502 in its text and 503 in its table; Nimbus answers both with 502.
// WCF relays, which .NET Framework clients reach over net.tcp, are refused by
// name.

const typeHybrid = "Microsoft.Relay/namespaces/hybridConnections"

var (
	relaySend   = messagingRight{"Send", "Microsoft.Relay/namespaces/messages/send/action"}
	relayListen = messagingRight{"Listen", "Microsoft.Relay/namespaces/messages/listen/action"}
)

func registerRelay(s *Server) {
	s.registerHook(typeRelay, Hook{
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			aerr := s.beforeMessagingNamespacePut(t, body, existing, "Standard")
			if aerr == nil {
				s.stampTimes(body["properties"].(map[string]any), existing)
			}
			return aerr
		},
		AfterPut:    func(s *Server, t target, _ map[string]any) { s.addRootRule(t) },
		AfterDelete: func(s *Server, t target, _ map[string]any) { s.relay.Remove(t.ID) },
	})
	s.registerHook(typeHybrid, Hook{CreateStatus: 200, DeleteStatus: 200, SkipSpecDefaults: true, BeforePut: beforeHybridPut,
		AfterDelete: func(s *Server, t target, _ map[string]any) { s.relay.Remove(t.ID) }})
	s.registerMessagingRules(typeRelay)
	s.registerNetworkRuleSet(typeRelay)
}

func beforeHybridPut(s *Server, t target, body, existing map[string]any) *armError {
	if aerr := badEntityName("hybrid connection", t.Name, 260); aerr != nil {
		return aerr
	}
	props := body["properties"].(map[string]any)
	if len(str(props["userMetadata"])) > 1024 {
		return badRequest("userMetadata is at most 1024 characters.")
	}
	setDefault(props, "requiresClientAuthorization", true)
	was, _ := existing["properties"].(map[string]any)
	if was != nil && was["requiresClientAuthorization"] != props["requiresClientAuthorization"] {
		return badRequest("requiresClientAuthorization cannot be changed after a hybrid connection is made.")
	}
	delete(props, "listenerCount")
	s.stampTimes(props, existing)
	return nil
}

func (s *Server) withListenerCount(res *core.Resource) json.RawMessage {
	var b map[string]any
	if json.Unmarshal(res.Body, &b) != nil {
		return res.Body
	}
	if props, _ := b["properties"].(map[string]any); props != nil {
		props["listenerCount"] = s.relay.Listeners(res.ID)
	}
	raw, _ := json.Marshal(b)
	return raw
}

// serveRelay is a request to a Relay namespace's hostname.
func (s *Server) serveRelay(w http.ResponseWriter, r *http.Request, ns *core.Resource) string {
	path, control := strings.CutPrefix(r.URL.Path, "/$hc/")
	path = strings.Trim(path, "/")
	q := r.URL.Query()
	action := q.Get("sb-hc-action")
	if control && (action == "accept" || action == "request") {
		if err := s.relay.Meet(w, r); err != nil { // its address is its proof
			return topicError(w, 403, "Forbidden", "%s.", err)
		}
		return "a listener met a sender of " + ns.Name
	}
	hc, _ := s.messagingEntity(ns, path)
	if hc == nil {
		return topicError(w, 404, "NotFound", "The endpoint was not found: %s has no hybrid connection at %q.", ns.Name, path)
	}
	if why := s.messagingNetworkRefusal(ns, r.RemoteAddr); why != "" {
		return topicError(w, 403, "Forbidden", "%s", why)
	}
	switch {
	case !control:
		return s.relayRequest(w, r, ns, hc, path)
	case !ws.Is(r):
		return topicError(w, 400, "BadRequest", "/$hc/ is for WebSockets. An HTTP request goes to /%s.", path)
	case action == "listen":
		until, aerr := s.relayAllowed(r, ns, hc, path, relayListen)
		if aerr != nil {
			return topicError(w, aerr.Status, aerr.Code, "%s", aerr.Message)
		}
		err := s.relay.Listen(w, r, hc.ID, until, func(token string) (time.Time, bool) {
			until, aerr := s.relayTokenAllows(token, ns, hc, path, relayListen)
			return until, aerr == nil
		})
		if errors.Is(err, relay.ErrTooMany) {
			return topicError(w, 403, "QuotaExceeded", "%s.", err)
		}
		if err != nil {
			return topicError(w, 400, "BadRequest", "%s.", err)
		}
		return "a listener on " + ns.Name + "/" + path + " has gone"
	case action == "connect":
		if _, aerr := s.relayAllowed(r, ns, hc, path, relaySend); aerr != nil {
			return topicError(w, aerr.Status, aerr.Code, "%s", aerr.Message)
		}
		if err := s.relay.Connect(w, r, hc.ID, strings.Trim(strings.TrimPrefix(r.URL.EscapedPath(), "/$hc/"), "/")); err != nil {
			return relayFailed(w, err)
		}
		return "a sender's WebSocket through " + ns.Name + "/" + path
	}
	return topicError(w, 400, "BadRequest", "sb-hc-action must be listen or connect; got %q.", action)
}

func relayFailed(w http.ResponseWriter, err error) string {
	switch {
	case errors.Is(err, relay.ErrNoListener):
		return topicError(w, 502, "BadGateway", "%s.", err)
	case errors.Is(err, relay.ErrTimeout):
		return topicError(w, 504, "GatewayTimeout", "%s.", err)
	}
	return topicError(w, 400, "BadRequest", "%s.", err)
}

// relayToken takes the relay's own proof out of a request. Authorization is
// the relay's only when nothing else is there and the relay asks for proof.
func relayToken(r *http.Request, required bool) string {
	token := r.URL.Query().Get("sb-hc-token")
	head := r.Header.Get("ServiceBusAuthorization")
	r.Header.Del("ServiceBusAuthorization")
	if token == "" {
		token = head
	}
	if token == "" && required {
		token = r.Header.Get("Authorization")
		r.Header.Del("Authorization")
	}
	return token
}

// relayAllowed decides who may listen on or send through a hybrid connection,
// and until when.
func (s *Server) relayAllowed(r *http.Request, ns, hc *core.Resource, path string, need messagingRight) (time.Time, *armError) {
	required := need == relayListen
	if !required {
		required, _ = resourceProps(hc)["requiresClientAuthorization"].(bool)
	}
	token := relayToken(r, required)
	if !required {
		return time.Time{}, nil
	}
	return s.relayTokenAllows(token, ns, hc, path, need)
}

func (s *Server) relayTokenAllows(token string, ns, hc *core.Resource, path string, need messagingRight) (time.Time, *armError) {
	if token == "" {
		return time.Time{}, &armError{401, "MissingToken", "The security token is missing: a shared access signature or a Microsoft Entra token in sb-hc-token or the ServiceBusAuthorization header."}
	}
	now := time.Now()
	if b, ok := strings.CutPrefix(token, "Bearer "); ok {
		token = b
	}
	g, why := s.readToken(ns, "/"+path, token, now)
	if why != "" {
		return time.Time{}, &armError{401, "InvalidToken", why}
	}
	until, why := s.messagingAllowed([]busGrant{g}, path, hc, need, now)
	if why != "" {
		return time.Time{}, &armError{403, "Forbidden", why}
	}
	return until, nil
}

func (s *Server) relayRequest(w http.ResponseWriter, r *http.Request, ns, hc *core.Resource, path string) string {
	if _, aerr := s.relayAllowed(r, ns, hc, path, relaySend); aerr != nil {
		return topicError(w, aerr.Status, aerr.Code, "%s", aerr.Message)
	}
	target := r.URL.EscapedPath()
	if q := relay.OwnQuery(r.URL.RawQuery); q != "" {
		target += "?" + q
	}
	p, err := s.relay.Do(hc.ID, relay.Request{Method: r.Method, Target: target, Path: strings.Trim(r.URL.EscapedPath(), "/"), Headers: r.Header, Body: r.Body, Host: hostOnly(r.Host)}, r.Context().Done())
	if err != nil {
		return relayFailed(w, err)
	}
	p.Write(w, hostOnly(r.Host))
	return fmt.Sprintf("a listener on %s/%s answered %d", ns.Name, path, p.Status())
}

// toHybridConnection gives an event to a listener as an HTTP request, the
// same one a webhook gets. Microsoft's page does not say which of the two
// gestures Event Grid uses; an event needs an answer, and only this one has
// it.
func (s *Server) toHybridConnection(sub egSubscription, p *egPending) egOutcome {
	hc, err := s.store.Get(sub.resource)
	if err != nil {
		s.egNote(sub, 404, p.EventType+" not delivered: "+sub.resource+" does not exist")
		return egOutcome{retry: true, name: "NotFound"}
	}
	nsID, _, _ := cutSegment(hc.ID, "/namespaces/")
	host, path := "", entityName(hc.Name)
	if ns, err := s.store.Get(nsID); err == nil {
		host = strings.ToLower(ns.Name) + "." + MessagingSuffix
		if why := s.trustedServiceRefusal(ns, sub.withIdentity); why != "" {
			s.egNote(sub, 403, p.EventType+" not delivered: "+why)
			return egOutcome{name: "Forbidden"}
		}
	}
	h, body := sub.httpEvent(p)
	limit := make(chan struct{})
	t := time.AfterFunc(eventGridTimeout, func() { close(limit) })
	defer t.Stop()
	got, err := s.relay.Do(hc.ID, relay.Request{Method: "POST", Target: "/" + path, Path: path, Headers: h, Body: bytes.NewReader(body), Host: host}, limit)
	if err != nil {
		s.egNote(sub, 502, fmt.Sprintf("%s not delivered to the hybrid connection %s: %s", p.EventType, path, err))
		return outcomeOf(502, errors.Is(err, relay.ErrTimeout), false)
	}
	o := outcomeOf(got.Status(), false, false)
	o.status = got.Status()
	if o.ok {
		s.egNote(sub, o.status, "delivered "+p.EventType+" to the hybrid connection "+path)
	} else {
		s.egNote(sub, o.status, fmt.Sprintf("%s not delivered to the hybrid connection %s: %s", p.EventType, path, o.name))
	}
	return o
}
