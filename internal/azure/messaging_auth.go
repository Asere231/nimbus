package azure

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/mqtt"
	"github.com/Asere231/nimbus/internal/ws"
)

// AMQP 1.0, on the port Service Bus and Event Hubs clients use whatever a
// connection string says: 5671, over TLS. Nimbus listens there only while a
// namespace of either exists. The same protocol is served inside a WebSocket
// at /$servicebus/websocket on Nimbus's own Azure port, which is what a client
// told to use AMQP over WebSockets asks for.
//
// A client opens the connection anonymously and then proves itself for each
// entity: it puts a token to the node $cbs, naming what the token is for, and
// may then attach a link there. A token that expires ends its links.

const (
	defaultAMQPPort = 5671
	serviceBusAud   = "https://servicebus.azure.net"
	eventHubsAud    = "https://eventhubs.azure.net"
	relayAud        = "https://relay.azure.net"
)

// messagingDataActions are what the roles of the messaging services and of
// Event Grid grant on the data plane, for the explainer (isDataAction).
var messagingDataActions = []string{
	"Microsoft.ServiceBus/namespaces/messages/send/action", "Microsoft.ServiceBus/namespaces/messages/receive/action",
	"Microsoft.EventHub/namespaces/messages/send/action", "Microsoft.EventHub/namespaces/messages/receive/action",
	"Microsoft.Relay/namespaces/messages/send/action", "Microsoft.Relay/namespaces/messages/listen/action",
	eventGridSendAction, "Microsoft.EventGrid/events/receive/action",
	"Microsoft.EventGrid/topicSpaces/publish/action", "Microsoft.EventGrid/topicSpaces/subscribe/action",
}

func (s *Server) amqpPort() int {
	if s.cfg.AMQPPort != 0 {
		return s.cfg.AMQPPort
	}
	return defaultAMQPPort
}

// tlsPort is a port of its own that is open only while something needs it.
type tlsPort struct {
	mu     sync.Mutex
	lns    []net.Listener
	cancel context.CancelFunc
	conns  sync.WaitGroup
}

// open listens on a port, on every address as the other Azure port does, and
// gives each connection to serve. It does nothing when it is open already.
func (p *tlsPort) open(cfg *tls.Config, port int, serve func(ctx context.Context, c *tls.Conn)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.lns) > 0 || cfg == nil {
		return nil
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.lns, p.cancel = []net.Listener{ln}, cancel
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.conns.Add(1)
			go func() {
				defer p.conns.Done()
				tc := tls.Server(c, cfg)
				hs, done := context.WithTimeout(ctx, 20*time.Second)
				err := tc.HandshakeContext(hs)
				done()
				if err != nil {
					_ = c.Close()
					return
				}
				serve(ctx, tc)
			}()
		}
	}()
	return nil
}

func (p *tlsPort) close() { p.closeUnless(func() bool { return false }) }

// closeUnless closes the port, waiting for its connections to end, when
// nothing needs it at that moment: by the time a close has its turn, what it
// was asked for may be out of date.
func (p *tlsPort) closeUnless(needed func() bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if needed() {
		return
	}
	for _, ln := range p.lns {
		_ = ln.Close()
	}
	if p.cancel != nil {
		p.cancel()
	}
	p.lns, p.cancel = nil, nil
	p.conns.Wait()
}

// SetTLS gives the server the certificates its own TLS ports are served with,
// and opens those that what a --persist run left needs. It is called once,
// before the server takes requests. Without it no such port is ever opened.
func (s *Server) SetTLS(cfg *tls.Config) {
	s.tlsCfg = cfg
	if cfg != nil && cfg.GetConfigForClient == nil {
		// Only an MQTT broker's hostname is asked for a client certificate:
		// a browser would show its user a question for every other one.
		cfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if !isMQTTHost(hello.ServerName) {
				return nil, nil
			}
			c := mqttTLS(cfg)
			c.NextProtos = []string{"http/1.1"} // a WebSocket is upgraded from it
			return c, nil
		}
	}
	s.keepAMQPPort("")
	s.keepMQTTPort("")
}

// openAMQP opens the port, or says why a namespace that needs it cannot be.
func (s *Server) openAMQP(kind string) *armError {
	err := s.amqpLn.open(s.tlsCfg, s.amqpPort(), func(ctx context.Context, c *tls.Conn) {
		_ = amqp.Serve(ctx, c, c.ConnectionState().ServerName, busHandler{s})
	})
	if err == nil {
		return nil
	}
	return &armError{http.StatusConflict, "PortUnavailable", fmt.Sprintf(
		"%s clients connect to port %d, and Nimbus cannot listen there: %v. Stop what holds the port, or start Nimbus with --azure-amqp-port and tell your clients that port.",
		kind, s.amqpPort(), err)}
}

// keepAMQPPort closes the port once no namespace needs it, and opens it for
// one that does. except is one being deleted. It is called again once a
// namespace is stored: the port its create opened may have been closed for the
// one before it in the meantime.
func (s *Server) keepAMQPPort(except string) {
	needs := func() []*core.Resource {
		return s.store.List(func(r *core.Resource) bool {
			return (eq(r.Type, typeServiceBus) || eq(r.Type, typeEventHubs)) && !strings.EqualFold(r.ID, except)
		})
	}
	need := needs()
	if len(need) == 0 {
		go s.amqpLn.closeUnless(func() bool { return len(needs()) > 0 })
		return
	}
	if aerr := s.openAMQP(need[0].Name); aerr != nil {
		log.Printf("nimbus: %s", aerr.Message)
		s.bus.Publish(core.Event{Kind: "request", Cloud: "azure", Method: "AMQP", Path: need[0].ID, Status: aerr.Status, Note: aerr.Message})
	}
}

// closeMessaging ends every connection to a broker, as Nimbus stops.
func (s *Server) closeMessaging() {
	s.mqttMu.Lock()
	brokers := s.mqtt
	s.mqtt = map[string]*mqtt.Broker{}
	s.mqttMu.Unlock()
	for _, b := range brokers {
		b.Close()
	}
	s.amqpLn.close()
	s.mqttLn.close()
	s.busBroker.Close()
	s.hubs.Close()
}

// serveMessagingHost is a request to {namespace}.servicebus...
func (s *Server) serveMessagingHost(w http.ResponseWriter, r *http.Request) string {
	ns := s.messagingForHost(r.Host)
	if ns == nil {
		return topicError(w, 404, "NotFound", "No Service Bus, Event Hubs or Relay namespace answers at %s.", hostOnly(r.Host))
	}
	if strings.EqualFold(strings.TrimSuffix(r.URL.Path, "/"), "/$servicebus/websocket") && !eq(ns.Type, typeRelay) {
		c, err := ws.Accept(w, r, "AMQPWSB10")
		if err != nil {
			return topicError(w, 400, "BadRequest", "%s", err)
		}
		_ = amqp.Serve(r.Context(), c.Stream(), hostOnly(r.Host), busHandler{s})
		return "AMQP over a WebSocket to " + ns.Name
	}
	if eq(ns.Type, typeRelay) {
		return s.serveRelay(w, r, ns)
	}
	return topicError(w, 501, "NotImplemented",
		"Nimbus serves %s over AMQP 1.0, on port %d and at /$servicebus/websocket; its HTTP operations are not implemented.", ns.Name, s.amqpPort())
}

// busConn is what a connection has proved.
type busConn struct {
	mu     sync.Mutex
	grants []busGrant
}

func (b *busConn) add(g busGrant) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.grants = append(b.grants, g)
}

func (b *busConn) all() []busGrant {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]busGrant(nil), b.grants...)
}

type busHandler struct{ s *Server }

func (h busHandler) Login(c *amqp.Conn, mechanism, user, password string) bool {
	state := &busConn{}
	c.State = state
	if mechanism != "PLAIN" {
		return true // and nothing more until a token is put
	}
	ns := h.s.messagingForHost(c.Host())
	if ns == nil {
		return false
	}
	g, ok := h.s.checkRuleKey(ns, user, password)
	if ok {
		state.add(g)
	}
	return ok
}

func amqpError(condition, format string, args ...any) *amqp.Error {
	return &amqp.Error{Condition: condition, Description: fmt.Sprintf(format, args...)}
}

func (h busHandler) Attach(ctx context.Context, c *amqp.Conn, a *amqp.Attach) (amqp.Node, *amqp.Error) {
	ns := h.s.messagingForHost(c.Host())
	if ns == nil {
		return amqp.Node{}, amqpError("amqp:not-found", "No Service Bus or Event Hubs namespace answers at %s.", c.Host())
	}
	if why := h.s.messagingNetworkRefusal(ns, c.RemoteAddr()); why != "" {
		return amqp.Node{}, amqpError("amqp:unauthorized-access", "%s", why)
	}
	state := c.State.(*busConn)
	_, path := resourcePath(a.Address)
	if !strings.Contains(a.Address, "://") {
		path = strings.Trim(a.Address, "/")
	}
	if path == "$cbs" {
		return amqp.Node{Service: func(req *amqp.Message) *amqp.Message { return h.s.putToken(ns, state, req, time.Now()) }}, nil
	}
	var node amqp.Node
	var aerr *amqp.Error
	switch {
	case eq(ns.Type, typeServiceBus):
		node, aerr = h.s.attachServiceBus(ctx, ns, state, path, a)
	case eq(ns.Type, typeEventHubs):
		node, aerr = h.s.attachEventHubs(ctx, ns, state, path, a)
	default:
		aerr = amqpError("amqp:not-implemented", "%s is a Relay namespace, which AMQP clients do not use.", ns.Name)
	}
	if aerr != nil {
		h.s.egNoteAMQP(ns, path, aerr)
	}
	return node, aerr
}

// egNoteAMQP puts a refused link in the activity feed.
func (s *Server) egNoteAMQP(ns *core.Resource, path string, e *amqp.Error) {
	status := 400
	switch e.Condition {
	case "amqp:unauthorized-access":
		status = 401
	case "amqp:not-found":
		status = 404
	}
	s.bus.Publish(core.Event{Kind: "request", Cloud: "azure", Method: "AMQP", Path: "/" + path, Status: status, Note: ns.Name + ": " + e.Description})
}

// putToken is the one operation of $cbs.
func (s *Server) putToken(ns *core.Resource, state *busConn, req *amqp.Message, now time.Time) *amqp.Message {
	answer := func(status int, why string) *amqp.Message {
		return &amqp.Message{AppProps: amqp.Map{{Key: "status-code", Value: int32(status)}, {Key: "status-description", Value: why}}, Body: amqp.ValueBody(nil)}
	}
	if op := amqp.Text(req.AppProps.Get("operation")); op != "put-token" {
		return answer(400, "$cbs has one operation, put-token; got "+op+".")
	}
	g, why := s.readToken(ns, amqp.Text(req.AppProps.Get("name")), amqp.Text(req.Value()), now)
	if why != "" {
		s.egNoteAMQP(ns, "$cbs", amqpError("amqp:unauthorized-access", "%s", why))
		return answer(401, why)
	}
	state.add(g)
	return answer(202, "Accepted")
}

// readToken is what a token allows, or why it is refused. The token says what
// it is: azure-servicebus 7.15.0 names every token a jwt, a
// SharedAccessSignature included (measured 2026-12-23).
func (s *Server) readToken(ns *core.Resource, audience, token string, now time.Time) (busGrant, string) {
	if strings.HasPrefix(token, "SharedAccessSignature ") {
		return s.checkSharedAccess(ns, token, now)
	}
	auds := []string{serviceBusAud}
	switch {
	case eq(ns.Type, typeEventHubs):
		auds = []string{eventHubsAud, serviceBusAud}
	case eq(ns.Type, typeRelay):
		auds = []string{relayAud}
	}
	header := "Bearer " + token
	if why := entraTokenRefusal(header, now, ns.Name, auds...); why != "" {
		return busGrant{}, why
	}
	path := strings.Trim(audience, "/")
	if strings.Contains(audience, "://") {
		_, path = resourcePath(audience)
	}
	g := busGrant{path: strings.ToLower(path), oid: objectIDFromToken(header)}
	g.until, _ = unixClaim(bearerClaims(header)["exp"])
	return g, ""
}

// messagingRight is one thing to do with an entity: the right a shared access
// rule needs and the data action a role needs.
type messagingRight struct {
	name   string // Send or Listen
	action string
}

func (g busGrant) has(right string) bool {
	switch right {
	case "Send":
		return g.send
	case "Listen":
		return g.listen
	}
	return g.manage
}

// allowed asks whether any of the grants lets a caller do something with an
// entity. It answers when that ends, zero for never, and why not.
func (s *Server) messagingAllowed(grants []busGrant, path string, entity *core.Resource, need messagingRight, now time.Time) (time.Time, string) {
	why := "Unauthorized access. '" + need.name + "' claim(s) are required to perform this operation on " + path + "."
	for i := len(grants) - 1; i >= 0; i-- { // the newest token first
		g := grants[i]
		if !g.covers(path, now) {
			continue
		}
		if g.oid == "" {
			if g.has(need.name) {
				return g.until, ""
			}
			continue
		}
		if s.cfg.EnforceIAM {
			p := s.principalFor(g.oid)
			if !p.Unrestricted {
				d := authz.Evaluate(authz.Request{Principal: p, Action: need.action, Resource: entity.ID,
					Context: map[string]string{PlaneKey: DataPlane}}, s.rulesFor(p.ID))
				if !d.Allowed {
					why = fmt.Sprintf("The principal '%s' does not have permission to perform action '%s' on scope '%s'. %s", g.oid, need.action, entity.ID, d.Reason)
					continue
				}
			}
		}
		return g.until, ""
	}
	return time.Time{}, why
}

// authorizeLink allows a link and ends it when what allowed it does.
func (s *Server) authorizeLink(ctx context.Context, state *busConn, path string, entity *core.Resource, need messagingRight, a *amqp.Attach) *amqp.Error {
	until, why := s.messagingAllowed(state.all(), path, entity, need, time.Now())
	if why != "" {
		return amqpError("amqp:unauthorized-access", "%s", why)
	}
	if until.IsZero() {
		return nil
	}
	go func() {
		for {
			t := time.NewTimer(time.Until(until))
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			if until, why = s.messagingAllowed(state.all(), path, entity, need, time.Now()); why != "" {
				a.Detach(amqpError("amqp:unauthorized-access", "ExpiredToken: the token for %s has expired and was not renewed.", path))
				return
			}
			if until.IsZero() {
				return
			}
		}
	}()
	return nil
}
