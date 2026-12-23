package azure

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/core"
)

// EVENTS TO SERVICE BUS AND EVENT HUBS. handler-service-bus.md,
// handler-event-hubs.md and delivery-properties.md (azure-docs commit
// 2fb52f07, read 2026-12-23): one message per event, the event as its body,
// Event Grid's own aeg- headers as application properties, and the
// subscription's delivery properties either as the message's own field, when
// the name is one of those the pages list, or as an application property.

// brokerDestination is a kind of entity events are sent to.
type brokerDestination struct{ typ, what string }

var brokerDestinations = map[string]brokerDestination{
	"servicebusqueue":  {typeSBQueue, "a Service Bus queue"},
	"servicebustopic":  {typeSBTopic, "a Service Bus topic"},
	"eventhub":         {typeHub, "an event hub"},
	"hybridconnection": {typeHybrid, "a Relay hybrid connection"},
}

func (s *Server) checkBrokerDestination(d egDestination) *armError {
	want, ok := brokerDestinations[strings.ToLower(d.endpointType)]
	if !ok {
		return nil
	}
	id := str(d.props["resourceId"])
	if res, err := s.store.Get(id); err != nil || !eq(res.Type, want.typ) {
		return badSubscription("A %s destination's resourceId must be %s Nimbus has; got %q.", d.endpointType, want.what, id)
	}
	has := map[string]bool{}
	for _, raw := range asSlice(d.props["deliveryAttributeMappings"]) {
		m, _ := raw.(map[string]any)
		name := strings.ToLower(str(m["name"]))
		has[name] = true
		if want.typ == typeHub || want.typ == typeHybrid {
			continue // where neither name means anything
		}
		if name == "messageid" && eq(str(m["type"]), "Static") {
			return badSubscription("MessageId can only be a Dynamic delivery property: every message needs its own.")
		}
	}
	if want.typ != typeHub && want.typ != typeHybrid && has["messageid"] && has["sessionid"] {
		return badSubscription("Only one of the delivery properties SessionId and MessageId can be set.")
	}
	return nil
}

// brokerMessage is an event as a message.
func brokerMessage(sub egSubscription, p *egPending) *amqp.Message {
	m := &amqp.Message{Body: amqp.DataBody(p.Event)}
	m.SetProperty(amqp.PropContentType, amqp.Symbol("application/json; charset=utf-8"))
	var ev map[string]any
	_ = json.Unmarshal(p.Event, &ev)
	id := str(ev["id"])
	if id != "" {
		m.SetProperty(amqp.PropMessageID, id)
	}
	for k, v := range sub.aegHeaders(p) {
		m.AppProps = m.AppProps.Set(k, v)
	}
	m.AppProps = m.AppProps.Set("aeg-output-event-id", id)
	annotate := func(k, v string) { m.MessageAnn = m.MessageAnn.Set(amqp.Symbol(k), v) }
	for _, h := range sub.headersFor(p.Event) {
		if sub.kind == "eventhub" && !eq(h.name, "PartitionKey") {
			m.AppProps = m.AppProps.Set(h.name, h.value)
			continue
		}
		switch strings.ToLower(h.name) {
		case "messageid":
			m.SetProperty(amqp.PropMessageID, h.value)
		case "partitionkey":
			annotate("x-opt-partition-key", h.value)
		case "viapartitionkey":
			annotate("x-opt-via-partition-key", h.value)
		case "sessionid":
			m.SetProperty(amqp.PropGroupID, h.value)
		case "correlationid":
			m.SetProperty(amqp.PropCorrelationID, h.value)
		case "label":
			m.SetProperty(amqp.PropSubject, h.value)
		case "replyto":
			m.SetProperty(amqp.PropReplyTo, h.value)
		case "replytosessionid":
			m.SetProperty(amqp.PropReplyToGroupID, h.value)
		case "to":
			m.SetProperty(amqp.PropTo, h.value)
		default:
			m.AppProps = m.AppProps.Set(h.name, h.value)
		}
	}
	return m
}

// toServiceBus sends one event to a queue or a topic.
func (s *Server) toServiceBus(sub egSubscription, p *egPending) egOutcome {
	return s.toBroker(sub, p, func(res *core.Resource, m *amqp.Message, now time.Time) *amqp.Error {
		_, aerr := s.sendToBus(res.ID, []*amqp.Message{m}, now)
		return aerr
	})
}

// toEventHub sends one event to a hub. Its partition key, when the
// subscription maps one, decides the partition.
func (s *Server) toEventHub(sub egSubscription, p *egPending) egOutcome {
	return s.toBroker(sub, p, func(res *core.Resource, m *amqp.Message, _ time.Time) *amqp.Error {
		return s.sendToHub(res.ID, -1, "", []*amqp.Message{m})
	})
}

func (s *Server) toBroker(sub egSubscription, p *egPending, send func(*core.Resource, *amqp.Message, time.Time) *amqp.Error) egOutcome {
	res, err := s.store.Get(sub.resource)
	if err != nil {
		s.egNote(sub, 404, p.EventType+" not delivered: "+sub.resource+" does not exist")
		return egOutcome{retry: true, name: "NotFound"}
	}
	nsID, _, _ := cutSegment(res.ID, "/namespaces/")
	if ns, err := s.store.Get(nsID); err == nil {
		if why := s.trustedServiceRefusal(ns, sub.withIdentity); why != "" {
			s.egNote(sub, 403, p.EventType+" not delivered: "+why)
			return egOutcome{name: "Forbidden"}
		}
	}
	if aerr := send(res, brokerMessage(sub, p), time.Now()); aerr != nil {
		s.egNote(sub, 400, fmt.Sprintf("%s not delivered to %s: %s", p.EventType, res.Name, aerr.Description))
		switch aerr.Condition {
		case "amqp:not-allowed", "amqp:link:message-size-exceeded":
			return egOutcome{name: "BadRequest"}
		case "amqp:not-found":
			return egOutcome{retry: true, name: "NotFound"}
		}
		return egOutcome{retry: true, name: "Busy"}
	}
	s.egNote(sub, 201, "delivered "+p.EventType+" to "+res.Name)
	return egOutcome{ok: true}
}

// trustedServiceRefusal is why Event Grid may not reach a namespace whose
// network is closed: it is a trusted service, let in by
// trustedServiceAccessEnabled and only with a managed identity.
func (s *Server) trustedServiceRefusal(ns *core.Resource, identity bool) string {
	set := map[string]any{}
	if res, err := s.store.Get(ns.ID + "/networkRuleSets/default"); err == nil {
		set = resourceProps(res)
	}
	closed := eq(str(resourceProps(ns)["publicNetworkAccess"]), "Disabled") || eq(str(set["publicNetworkAccess"]), "Disabled") || eq(str(set["defaultAction"]), "Deny")
	if on, _ := set["trustedServiceAccessEnabled"].(bool); !closed || on && identity {
		return ""
	}
	return ns.Name + "'s network is closed: Event Grid gets in with trustedServiceAccessEnabled on its network rule set and deliveryWithResourceIdentity on the subscription."
}
