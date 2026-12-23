package azure

import (
	"context"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/azure/servicebus"
	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/sqlfilter"
)

// SERVICE BUS over AMQP: what each address is, and how a topic's messages
// reach its subscriptions.
//
//	{queue}                                   send and receive
//	{topic}                                   send
//	{topic}/Subscriptions/{subscription}      receive
//	{either}/$DeadLetterQueue                 receive
//	{any of them}/$management                 request and response

var (
	sbSend   = messagingRight{"Send", "Microsoft.ServiceBus/namespaces/messages/send/action"}
	sbListen = messagingRight{"Listen", "Microsoft.ServiceBus/namespaces/messages/receive/action"}
)

const dotNetEpoch = 621355968000000000 // 1970 in .NET's ticks of 100 ns

func cutSuffixFold(s, suffix string) (string, bool) {
	if len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix) {
		return s[:len(s)-len(suffix)], true
	}
	return s, false
}

func (s *Server) attachServiceBus(ctx context.Context, ns *core.Resource, state *busConn, path string, a *amqp.Attach) (amqp.Node, *amqp.Error) {
	none := amqp.Node{}
	asked := path // which a token may be for, down to $DeadLetterQueue or $management
	path, management := cutSuffixFold(path, "/$management")
	if _, transfer := cutSuffixFold(path, "/$Transfer"+servicebus.DeadLetter); transfer {
		return none, amqpError("amqp:not-implemented", "There is no transfer dead-letter queue: Nimbus does not forward messages.")
	}
	base, dead := cutSuffixFold(path, servicebus.DeadLetter)
	entity, rest := s.messagingEntity(ns, base)
	if entity != nil && eq(entity.Type, typeSBTopic) && rest != "" {
		seg, name, _ := strings.Cut(rest, "/")
		sub, err := s.store.Get(entity.ID + "/subscriptions/" + name)
		if !strings.EqualFold(seg, "subscriptions") || err != nil {
			return none, amqpError("amqp:not-found", "The messaging entity '%s' could not be found.", path)
		}
		entity, rest = sub, ""
	}
	if entity == nil || rest != "" {
		return none, amqpError("amqp:not-found", "The messaging entity '%s' could not be found.", path)
	}
	id := entity.ID
	if dead {
		id += servicebus.DeadLetter
	}
	if management {
		// Asked again at each request: a token may end or come while the link
		// stays open.
		rights := func() (servicebus.Rights, string) {
			grants, now := state.all(), time.Now()
			_, send := s.messagingAllowed(grants, asked, entity, sbSend, now)
			_, listen := s.messagingAllowed(grants, asked, entity, sbListen, now)
			return servicebus.Rights{Send: send == "", Listen: listen == ""}, listen
		}
		if have, why := rights(); !have.Send && !have.Listen {
			return none, amqpError("amqp:unauthorized-access", "%s", why)
		}
		return amqp.Node{Service: func(req *amqp.Message) *amqp.Message {
			have, _ := rights()
			if eq(entity.Type, typeSBTopic) {
				return s.manageTopic(entity, have, req)
			}
			return s.busBroker.Manage(id, have, req)
		}}, nil
	}
	need := sbListen
	if a.ClientSends {
		need = sbSend
	}
	if aerr := s.authorizeLink(ctx, state, asked, entity, need, a); aerr != nil {
		return none, aerr
	}
	if why := sbStatusRefusal(entity, need.name); why != "" {
		return none, amqpError("com.microsoft:entity-disabled", "%s", why)
	}
	if a.ClientSends {
		if dead || eq(entity.Type, typeSBSubscription) {
			return none, amqpError("amqp:not-allowed", "Messages cannot be sent to %s: they arrive there by themselves.", path)
		}
		if a.Properties.Get("com.microsoft:transfer-destination-address") != nil {
			return none, amqpError("amqp:not-implemented", "Sending by way of another entity is not supported: Nimbus does not forward messages.")
		}
		kb, _ := resourceProps(entity)["maxMessageSizeInKilobytes"].(float64)
		return amqp.Node{Sink: busSink{s, entity.ID}, MaxMessageSize: uint64(kb) << 10}, nil
	}
	if eq(entity.Type, typeSBTopic) {
		return none, amqpError("amqp:not-allowed", "Messages are received from a topic's subscriptions and not from the topic '%s'.", path)
	}
	want, sessions := sessionFilter(a.Filter)
	if !sessions {
		r, aerr := s.busBroker.Receive(id, a.Settled)
		if aerr != nil {
			return none, aerr
		}
		return amqp.Node{Source: r}, nil
	}
	name, named := want.(string)
	if !named { // any session, for as long as the client says it waits
		limit := 60 * time.Second
		if ms, ok := amqp.Int(a.Properties.Get("com.microsoft:timeout")); ok && ms > 0 && ms < 24*3600*1000 {
			limit = time.Duration(ms) * time.Millisecond
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	r, aerr := s.busBroker.AcceptSession(ctx, id, a.Name, name, !named, a.Settled)
	if aerr != nil {
		return none, aerr
	}
	name, until := r.Session()
	return amqp.Node{Source: r, Filter: a.Filter.Set(amqp.Symbol("com.microsoft:session-filter"), name),
		Properties: amqp.Map{{Key: amqp.Symbol("com.microsoft:locked-until-utc"), Value: until.UnixMilli()*10000 + dotNetEpoch}}}, nil
}

// sessionFilter is the session a receiver asks for: its name, or nil for any.
func sessionFilter(m amqp.Map) (any, bool) {
	for _, p := range m {
		if amqp.Text(p.Key) == "com.microsoft:session-filter" {
			v := p.Value
			if d, ok := v.(amqp.Described); ok {
				v = d.Value
			}
			return v, true
		}
	}
	return nil, false
}

type busSink struct {
	s  *Server
	id string
}

func (b busSink) Close() {}

func (b busSink) Receive(format uint32, payload []byte) *amqp.Error {
	list, err := amqp.Unpack(format, payload)
	if err != nil {
		return amqpError("amqp:decode-error", "%s", err)
	}
	_, aerr := b.s.sendToBus(b.id, list, time.Now())
	return aerr
}

// sendToBus puts messages in a queue, or in every subscription of a topic
// whose rules let them through.
func (s *Server) sendToBus(id string, list []*amqp.Message, now time.Time) ([]int64, *amqp.Error) {
	res, err := s.store.Get(id)
	if err != nil {
		return nil, amqpError("amqp:not-found", "The messaging entity %s could not be found.", id)
	}
	if why := sbStatusRefusal(res, "Send"); why != "" {
		return nil, amqpError("com.microsoft:entity-disabled", "%s", why)
	}
	if !eq(res.Type, typeSBTopic) {
		return s.busBroker.Send(id, list, now)
	}
	props := resourceProps(res)
	var window time.Duration
	if on, _ := props["requiresDuplicateDetection"].(bool); on {
		window, _ = parseISODuration(str(props["duplicateDetectionHistoryTimeWindow"]))
	}
	var copies []servicebus.Copy
	for _, sub := range s.topicSubscriptions(id) {
		if sbStatusRefusal(sub, "Send") != "" {
			continue
		}
		rules := s.subscriptionRules(sub.ID)
		one := servicebus.Copy{ID: sub.ID}
		for _, m := range list {
			for _, rule := range rules {
				if rule(m) {
					one.Messages = append(one.Messages, m)
					break
				}
			}
		}
		copies = append(copies, one)
	}
	if aerr := s.busBroker.Publish(id, window, list, copies, now); aerr != nil {
		return nil, aerr
	}
	for _, c := range copies {
		if c.Left > 0 {
			s.egNoteAMQP(res, entityName(res.Name)+"/Subscriptions/"+c.ID[strings.LastIndex(c.ID, "/")+1:], amqpError("amqp:not-allowed",
				"%d message(s) without a SessionId were left out: the subscription requires sessions.", c.Left))
		}
	}
	return make([]int64, len(list)), nil
}

// manageTopic is a topic's management node: only scheduling is asked of it.
func (s *Server) manageTopic(topic *core.Resource, have servicebus.Rights, req *amqp.Message) *amqp.Message {
	return s.busBroker.ManageTopic(have, req, func(list []*amqp.Message, now time.Time) ([]int64, *amqp.Error) {
		return s.sendToBus(topic.ID, list, now)
	})
}

// subscriptionRules are a subscription's filters. One that lets a message
// through is enough, and it arrives once however many do: Microsoft sends a
// copy for each rule with an action, which Nimbus refuses.
func (s *Server) subscriptionRules(subID string) []func(*amqp.Message) bool {
	var out []func(*amqp.Message) bool
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeSBRule) && strings.EqualFold(r.ParentID, subID)
	}) {
		p := resourceProps(r)
		if corr, _ := p["correlationFilter"].(map[string]any); eq(str(p["filterType"]), "CorrelationFilter") {
			out = append(out, func(m *amqp.Message) bool { return correlates(corr, m) })
			continue
		}
		sql, _ := p["sqlFilter"].(map[string]any)
		if f, err := sqlfilter.Parse(sqlfilter.ServiceBus, str(sql["sqlExpression"])); err == nil {
			out = append(out, func(m *amqp.Message) bool { return f.Match(messageProperty(m)) })
		}
	}
	return out
}

// sbSystemProperties are a message's own fields by the names a filter uses.
var sbSystemProperties = map[string]int{
	"messageid": amqp.PropMessageID, "to": amqp.PropTo, "label": amqp.PropSubject, "subject": amqp.PropSubject, "replyto": amqp.PropReplyTo,
	"correlationid": amqp.PropCorrelationID, "contenttype": amqp.PropContentType, "sessionid": amqp.PropGroupID, "replytosessionid": amqp.PropReplyToGroupID,
}

// messageProperty reads a property for a SQL filter: sys.Name is the message's
// own, Name and user.Name are the sender's. Names are case-insensitive.
func messageProperty(m *amqp.Message) sqlfilter.Lookup {
	return func(name string) (any, bool) {
		scope, rest, scoped := strings.Cut(name, ".")
		if scoped && strings.EqualFold(scope, "sys") {
			i, known := sbSystemProperties[strings.ToLower(rest)]
			if !known {
				return nil, false
			}
			return filterValue(m.Property(i))
		}
		if scoped && strings.EqualFold(scope, "user") {
			name = rest
		}
		for _, p := range m.AppProps {
			if strings.EqualFold(amqp.Text(p.Key), name) {
				return filterValue(p.Value)
			}
		}
		return nil, false
	}
}

func filterValue(v any) (any, bool) {
	if n, ok := amqp.Int(v); ok {
		return n, true
	}
	switch x := v.(type) {
	case nil:
		return nil, false
	case float32:
		return float64(x), true
	case amqp.Symbol:
		return string(x), true
	case amqp.UUID:
		return x.String(), true
	}
	return v, true
}

// correlates matches a correlation filter: every property it names, exactly.
func correlates(f map[string]any, m *amqp.Message) bool {
	for k, want := range f {
		if custom, ok := want.(map[string]any); ok && eq(k, "properties") {
			for name, w := range custom {
				got, _ := messageProperty(m)("user." + name)
				if jsonNumber(got) != jsonNumber(w) {
					return false
				}
			}
			continue
		}
		if str(want) == "" {
			continue
		}
		i, known := sbSystemProperties[strings.ToLower(k)]
		if got, _ := filterValue(m.Property(i)); !known || got != str(want) {
			return false
		}
	}
	return true
}

// jsonNumber makes a message's whole number comparable with one from JSON.
func jsonNumber(v any) any {
	if n, ok := v.(int64); ok {
		return float64(n)
	}
	return v
}
