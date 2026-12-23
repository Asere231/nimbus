package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/azure/eventhubs"
	"github.com/Asere231/nimbus/internal/core"
)

// EVENT HUBS: namespaces, hubs and consumer groups in ARM, and the events over
// AMQP on the port Service Bus shares (messaging_auth.go). The events are in
// internal/azure/eventhubs.
//
// From azure-mgmt-eventhub in az 2.90.0, whose operations accept only 200 for
// every child's create, from azurerm 4.81.0 and from Microsoft's "Event Hubs
// quotas and limits" (all read 2026-12-23). A client's addresses are
//
//	{hub}                                                send, any partition
//	{hub}/Partitions/{n}                                 send, that one
//	{hub}/ConsumerGroups/{group}/Partitions/{n}          receive
//	$management                                          what a hub looks like
//
// Capture, Kafka, the schema registry, application groups, dedicated clusters
// and geo-recovery are refused by name.

const (
	typeHub           = "Microsoft.EventHub/namespaces/eventhubs"
	typeConsumerGroup = "Microsoft.EventHub/namespaces/eventhubs/consumergroups"

	defaultGroup = "$Default"
)

var (
	ehSend   = messagingRight{"Send", "Microsoft.EventHub/namespaces/messages/send/action"}
	ehListen = messagingRight{"Listen", "Microsoft.EventHub/namespaces/messages/receive/action"}
)

func registerEventHubs(s *Server) {
	s.registerHook(typeEventHubs, Hook{
		BeforePut:   beforeEventHubsPut,
		AfterPut:    func(s *Server, t target, _ map[string]any) { s.addRootRule(t); s.keepAMQPPort("") },
		AfterDelete: func(s *Server, t target, _ map[string]any) { s.hubs.RemoveUnder(t.ID); s.keepAMQPPort(t.ID) },
	})
	s.registerHook(typeHub, Hook{CreateStatus: 200, DeleteStatus: 200, SkipSpecDefaults: true, BeforePut: beforeHubPut,
		AfterPut: func(s *Server, t target, body map[string]any) {
			s.addConsumerGroup(t)
			s.hubs.Changed(t.ID)
		},
		AfterDelete: func(s *Server, t target, _ map[string]any) { s.hubs.RemoveUnder(t.ID) }})
	s.registerHook(typeConsumerGroup, Hook{CreateStatus: 200, DeleteStatus: 200, SkipSpecDefaults: true, BeforePut: beforeConsumerGroupPut,
		BeforeDelete: func(s *Server, t target) *armError {
			if eq(t.Name, defaultGroup) {
				return badRequest("The consumer group $Default is every event hub's and cannot be deleted.")
			}
			return nil
		}})
	s.registerMessagingRules(typeEventHubs)
	s.registerNetworkRuleSet(typeEventHubs)
}

func (s *Server) stampTimes(props, existing map[string]any) {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.0000000Z")
	props["createdAt"], props["updatedAt"] = now, now
	if was, _ := existing["properties"].(map[string]any); str(was["createdAt"]) != "" {
		props["createdAt"] = was["createdAt"]
	}
}

func beforeEventHubsPut(s *Server, t target, body, existing map[string]any) *armError {
	if aerr := s.beforeMessagingNamespacePut(t, body, existing, "Basic", "Standard", "Premium"); aerr != nil {
		return aerr
	}
	sku := body["sku"].(map[string]any)
	setDefault(sku, "capacity", float64(1))
	props := body["properties"].(map[string]any)
	if on, _ := props["kafkaEnabled"].(bool); on {
		return badRequest("properties.kafkaEnabled is not supported: Nimbus serves Event Hubs over AMQP and not to Kafka clients. Leave it out.")
	}
	props["kafkaEnabled"] = false
	for k, why := range map[string]string{
		"clusterArmId":  "Nimbus has no dedicated Event Hubs clusters",
		"alternateName": "it is a name geo-recovery gives, and Nimbus has one region",
	} {
		if str(props[k]) != "" {
			return badRequest("properties.%s is not supported: %s.", k, why)
		}
	}
	setDefault(props, "isAutoInflateEnabled", false)
	setDefault(props, "maximumThroughputUnits", float64(0))
	setDefault(props, "zoneRedundant", false)
	setDefault(props, "disableLocalAuth", false)
	setDefault(props, "minimumTlsVersion", "1.2")
	s.stampTimes(props, existing)
	return s.openAMQP("Event Hubs")
}

func beforeHubPut(s *Server, t target, body, existing map[string]any) *armError {
	if aerr := badEntityName("event hub", t.Name, 256); aerr != nil {
		return aerr
	}
	props := body["properties"].(map[string]any)
	if c, _ := props["captureDescription"].(map[string]any); c != nil {
		if on, _ := c["enabled"].(bool); on {
			return badRequest("captureDescription is not supported: Nimbus does not write a hub's events to storage as Avro files.")
		}
		delete(props, "captureDescription")
	}
	tier := s.hubTier(t.ID)
	most, days := 32.0, 7.0
	switch {
	case eq(tier, "Basic"):
		days = 1
	case eq(tier, "Premium"):
		most, days = 100, 90
	}
	was, _ := existing["properties"].(map[string]any)
	setDefault(props, "partitionCount", 4.0)
	if was != nil && was["partitionCount"] != props["partitionCount"] {
		old, _ := was["partitionCount"].(float64)
		if n, _ := props["partitionCount"].(float64); !eq(tier, "Premium") || n < old {
			return badRequest("The partition count of an event hub cannot be changed after it is made, only raised in a Premium namespace; it is %v.", was["partitionCount"])
		}
	}
	if aerr := sbInt(props, "partitionCount", 4, 1, most); aerr != nil {
		return aerr
	}
	// One retention in two forms: whole days, and hours in a newer one.
	kept, _ := props["retentionDescription"].(map[string]any)
	if policy := str(kept["cleanupPolicy"]); policy != "" && !eq(policy, "Delete") {
		return badRequest("retentionDescription.cleanupPolicy %s is not supported: Nimbus drops events by age and does not compact them by key.", policy)
	}
	if h, ok := kept["retentionTimeInHours"].(float64); ok {
		if h < 1 || h > days*24 {
			return badRequest("retentionDescription.retentionTimeInHours must be from 1 to %v in a %s namespace; got %v.", days*24, tier, h)
		}
		props["messageRetentionInDays"] = float64(int((h + 23) / 24))
	} else {
		if aerr := sbInt(props, "messageRetentionInDays", 1, 1, days); aerr != nil {
			return aerr
		}
		props["retentionDescription"] = map[string]any{"cleanupPolicy": "Delete", "retentionTimeInHours": props["messageRetentionInDays"].(float64) * 24}
	}
	setDefault(props, "status", "Active")
	switch strings.ToLower(str(props["status"])) {
	case "active", "disabled", "senddisabled":
	default:
		return badRequest("status must be Active, Disabled or SendDisabled; got %q.", str(props["status"]))
	}
	ids := []any{}
	for i := 0; i < int(props["partitionCount"].(float64)); i++ {
		ids = append(ids, strconv.Itoa(i))
	}
	props["partitionIds"] = ids
	s.stampTimes(props, existing)
	return nil
}

func (s *Server) hubTier(id string) string {
	ns, _, _ := cutSegment(id, "/providers/microsoft.eventhub/namespaces/")
	return s.skuName(ns)
}

func (s *Server) skuName(id string) string {
	res, err := s.store.Get(id)
	if err != nil {
		return ""
	}
	var b struct {
		SKU struct {
			Name string `json:"name"`
		} `json:"sku"`
	}
	_ = json.Unmarshal(res.Body, &b)
	return b.SKU.Name
}

// addConsumerGroup gives a new hub the group every hub has.
func (s *Server) addConsumerGroup(hub target) {
	id := hub.ID + "/consumergroups/" + defaultGroup
	if s.store.Exists(id) {
		return
	}
	props := map[string]any{}
	s.stampTimes(props, nil)
	raw, _ := json.Marshal(map[string]any{"id": id, "name": defaultGroup, "type": typeConsumerGroup, "properties": props})
	s.store.Put(&core.Resource{ID: id, Name: defaultGroup, Type: typeConsumerGroup, Cloud: "azure", ParentID: hub.ID, Body: raw})
}

func beforeConsumerGroupPut(s *Server, t target, body, existing map[string]any) *armError {
	if eq(t.Name, defaultGroup) {
		if existing == nil {
			return badRequest("Every event hub has the consumer group $Default already.")
		}
	} else if aerr := badEntityName("consumer group", t.Name, 50); aerr != nil {
		return aerr
	}
	if eq(s.hubTier(t.ID), "Basic") && existing == nil {
		return badRequest("A Basic namespace has the consumer group $Default and no other. Use sku Standard or Premium.")
	}
	props := body["properties"].(map[string]any)
	if len(str(props["userMetadata"])) > 1024 {
		return badRequest("userMetadata is at most 1024 characters.")
	}
	s.stampTimes(props, existing)
	return nil
}

func (s *Server) hubSettings(id string) (eventhubs.Settings, bool) {
	res, err := s.store.Get(id)
	if err != nil || !eq(res.Type, typeHub) {
		return eventhubs.Settings{}, false
	}
	p := resourceProps(res)
	n, _ := p["partitionCount"].(float64)
	kept, _ := p["retentionDescription"].(map[string]any)
	h, _ := kept["retentionTimeInHours"].(float64)
	return eventhubs.Settings{Partitions: max(int(n), 1), Retention: time.Duration(max(h, 1)) * time.Hour, NoReceive: sbStatusRefusal(res, "Listen")}, true
}

// --- over AMQP -----------------------------------------------------------------

func partitionOf(set eventhubs.Settings, text string) (int, *amqp.Error) {
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 || n >= set.Partitions {
		return 0, amqpError("com.microsoft:argument-out-of-range", "The specified partition %q is invalid for an event hub whose partitions are 0 to %d.", text, set.Partitions-1)
	}
	return n, nil
}

func (s *Server) attachEventHubs(ctx context.Context, ns *core.Resource, state *busConn, path string, a *amqp.Attach) (amqp.Node, *amqp.Error) {
	none := amqp.Node{}
	if strings.EqualFold(path, "$management") {
		return amqp.Node{Service: func(req *amqp.Message) *amqp.Message { return s.manageHub(ns, state, req, time.Now()) }}, nil
	}
	hub, rest := s.messagingEntity(ns, path)
	if hub == nil {
		return none, amqpError("amqp:not-found", "The messaging entity '%s' could not be found.", path)
	}
	set, _ := s.hubSettings(hub.ID)
	parts := strings.Split(rest, "/")
	name := entityName(hub.Name)
	if a.ClientSends {
		if aerr := s.authorizeLink(ctx, state, path, hub, ehSend, a); aerr != nil {
			return none, aerr
		}
		if why := sbStatusRefusal(hub, "Send"); why != "" {
			return none, amqpError("com.microsoft:entity-disabled", "%s", why)
		}
		part := -1
		switch {
		case rest == "":
		case len(parts) == 2 && eq(parts[0], "Partitions"):
			var aerr *amqp.Error
			if part, aerr = partitionOf(set, parts[1]); aerr != nil {
				return none, aerr
			}
		case eq(parts[0], "Publishers"):
			return none, amqpError("amqp:not-implemented", "Publisher policies are not supported: send to %s with a partition key instead.", name)
		default:
			return none, amqpError("amqp:not-found", "The messaging entity '%s' could not be found.", path)
		}
		size := uint64(1 << 20)
		if eq(s.hubTier(hub.ID), "Basic") {
			size = 256 << 10
		}
		return amqp.Node{Sink: hubSink{s, hub.ID, part}, MaxMessageSize: size}, nil
	}
	if len(parts) != 4 || !eq(parts[0], "ConsumerGroups") || !eq(parts[2], "Partitions") {
		return none, amqpError("amqp:not-allowed", "Events are received from {hub}/ConsumerGroups/{group}/Partitions/{partition}, not from '%s'.", path)
	}
	group, err := s.store.Get(hub.ID + "/consumergroups/" + parts[1])
	if err != nil {
		return none, amqpError("amqp:not-found", "The consumer group '%s' of the event hub '%s' could not be found.", parts[1], name)
	}
	if aerr := s.authorizeLink(ctx, state, path, group, ehListen, a); aerr != nil {
		return none, aerr
	}
	if why := sbStatusRefusal(hub, "Listen"); why != "" {
		return none, amqpError("com.microsoft:entity-disabled", "%s", why)
	}
	part, aerr := partitionOf(set, parts[3])
	if aerr != nil {
		return none, aerr
	}
	filter := ""
	for _, f := range a.Filter {
		d, _ := f.Value.(amqp.Described)
		if amqp.Text(f.Key) != "apache.org:selector-filter:string" {
			return none, amqpError("amqp:not-implemented", "The receiver's filter %s is not supported.", amqp.Text(f.Key))
		}
		filter = amqp.Text(d.Value)
	}
	var level *int64
	if n, ok := amqp.Int(a.Properties.Get("com.microsoft:epoch")); ok {
		level = &n
	}
	r, aerr := s.hubs.Read(hub.ID, group.Name, part, filter, level, a.Detach)
	if aerr != nil {
		return none, aerr
	}
	r.Settle = !a.Settled
	for _, c := range a.Capabilities {
		r.Metric = r.Metric || c == "com.microsoft:enable-receiver-runtime-metric"
	}
	return amqp.Node{Source: r, Filter: a.Filter}, nil
}

type hubSink struct {
	s    *Server
	id   string
	part int
}

func (h hubSink) Close() {}

func (h hubSink) Receive(format uint32, payload []byte) *amqp.Error {
	list, err := amqp.Unpack(format, payload)
	if err != nil {
		return amqpError("amqp:decode-error", "%s", err)
	}
	key := ""
	if outer, err := amqp.ParseMessage(payload); err == nil {
		key = amqp.Text(outer.MessageAnn.Get("x-opt-partition-key"))
	}
	if key != "" && h.part >= 0 {
		return amqpError("amqp:not-allowed", "An event with a partition key cannot be sent to a partition: the key decides which it goes to.")
	}
	return h.s.sendToHub(h.id, h.part, key, list)
}

func (s *Server) sendToHub(id string, part int, key string, list []*amqp.Message) *amqp.Error {
	hub, err := s.store.Get(id)
	if err != nil {
		return amqpError("amqp:not-found", "The event hub %s could not be found.", id)
	}
	if why := sbStatusRefusal(hub, "Send"); why != "" {
		return amqpError("com.microsoft:entity-disabled", "%s", why)
	}
	return s.hubs.Send(id, part, key, list)
}

// manageHub answers what a client asks before it reads: a hub's partitions,
// and where each begins and ends.
func (s *Server) manageHub(ns *core.Resource, state *busConn, req *amqp.Message, now time.Time) *amqp.Message {
	answer := func(status int, why string, body any) *amqp.Message {
		return &amqp.Message{AppProps: amqp.Map{{Key: "status-code", Value: int32(status)}, {Key: "status-description", Value: why},
			{Key: "statusCode", Value: int32(status)}, {Key: "statusDescription", Value: why}}, Body: amqp.ValueBody(body)}
	}
	name, kind := amqp.Text(req.AppProps.Get("name")), amqp.Text(req.AppProps.Get("type"))
	if op := amqp.Text(req.AppProps.Get("operation")); op != "READ" || kind != "com.microsoft:eventhub" && kind != "com.microsoft:partition" {
		return answer(501, fmt.Sprintf("Nimbus does not implement the management operation %s on %s.", op, kind), nil)
	}
	hub, rest := s.messagingEntity(ns, name)
	if hub == nil || rest != "" {
		return answer(404, "The messaging entity '"+name+"' could not be found.", nil)
	}
	grants := state.all()
	if token := amqp.Text(req.AppProps.Get("security_token")); token != "" {
		if g, why := s.readToken(ns, name, token, now); why == "" {
			grants = append(grants, g)
		}
	}
	if _, why := s.messagingAllowed(grants, name, hub, ehListen, now); why != "" {
		if _, sends := s.messagingAllowed(grants, name, hub, ehSend, now); sends != "" {
			return answer(401, why, nil)
		}
	}
	set, _ := s.hubSettings(hub.ID)
	if kind == "com.microsoft:eventhub" {
		ids := amqp.Array{}
		for i := 0; i < set.Partitions; i++ {
			ids = append(ids, strconv.Itoa(i))
		}
		made, _ := time.Parse(time.RFC3339Nano, str(resourceProps(hub)["createdAt"]))
		return answer(200, "OK", amqp.Map{{Key: "name", Value: entityName(hub.Name)}, {Key: "type", Value: kind}, {Key: "created_at", Value: made},
			{Key: "partition_count", Value: int32(set.Partitions)}, {Key: "partition_ids", Value: ids}})
	}
	id := amqp.Text(req.AppProps.Get("partition"))
	part, aerr := partitionOf(set, id)
	var i eventhubs.Info
	if aerr == nil {
		i, aerr = s.hubs.Partition(hub.ID, part)
	}
	if aerr != nil {
		return answer(404, aerr.Description, nil)
	}
	last := "-1"
	if i.Last >= 0 {
		last = eventhubs.Offset(i.Last)
	}
	return answer(200, "OK", amqp.Map{{Key: "name", Value: entityName(hub.Name)}, {Key: "type", Value: kind}, {Key: "partition", Value: id},
		{Key: "begin_sequence_number", Value: i.Begin}, {Key: "last_enqueued_sequence_number", Value: i.Last}, {Key: "last_enqueued_offset", Value: last},
		{Key: "last_enqueued_time_utc", Value: i.LastAt}, {Key: "is_partition_empty", Value: i.Empty}})
}
