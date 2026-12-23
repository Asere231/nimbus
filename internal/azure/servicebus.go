package azure

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/azure/servicebus"
	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/sqlfilter"
)

// SERVICE BUS: the ARM side of namespaces, queues, topics, subscriptions and
// their rules. The messages are in internal/azure/servicebus and reach a
// client over AMQP (servicebus_data.go).
//
// From azure-mgmt-servicebus in az 2.90.0, whose operations accept only 200
// for every child's create and 200 or 204 for its delete, from azurerm 4.81.0
// and from Microsoft's "Service Bus quotas" and "SQLFilter syntax" (all read
// 2026-12-23).
//
// Forwarding, partitioning, sessions' neighbours geo-recovery and migration,
// customer-managed keys, SQL rule actions and an entity that deletes itself
// when idle are refused by name: each would be stored and do nothing.

const (
	typeSBQueue        = "Microsoft.ServiceBus/namespaces/queues"
	typeSBTopic        = "Microsoft.ServiceBus/namespaces/topics"
	typeSBSubscription = "Microsoft.ServiceBus/namespaces/topics/subscriptions"
	typeSBRule         = "Microsoft.ServiceBus/namespaces/topics/subscriptions/rules"

	// forEver is .NET's TimeSpan.MaxValue, how Azure writes "no limit".
	forEver = "P10675199DT2H48M5.4775807S"
)

func registerServiceBus(s *Server) {
	s.registerHook(typeServiceBus, Hook{
		BeforePut:   beforeServiceBusPut,
		AfterPut:    func(s *Server, t target, _ map[string]any) { s.addRootRule(t); s.keepAMQPPort("") },
		AfterDelete: func(s *Server, t target, _ map[string]any) { s.forgetBusQueues(t.ID); s.keepAMQPPort(t.ID) },
	})
	child := func(before func(*Server, target, map[string]any, map[string]any) *armError) Hook {
		return Hook{CreateStatus: 200, DeleteStatus: 200, SkipSpecDefaults: true, BeforePut: before,
			AfterPut:    func(s *Server, t target, _ map[string]any) { s.busBroker.Changed(t.ID) },
			AfterDelete: func(s *Server, t target, _ map[string]any) { s.forgetBusQueues(t.ID) }}
	}
	s.registerHook(typeSBQueue, child(beforeSBQueuePut))
	s.registerHook(typeSBTopic, child(beforeSBTopicPut))
	sub := child(beforeSBSubscriptionPut)
	sub.AfterPut = afterSBSubscriptionPut
	s.registerHook(typeSBSubscription, sub)
	s.registerHook(typeSBRule, Hook{CreateStatus: 200, DeleteStatus: 200, SkipSpecDefaults: true, BeforePut: beforeSBRulePut})
	s.registerMessagingRules(typeServiceBus)
	s.registerNetworkRuleSet(typeServiceBus)
	registerRefusedMessagingChildren(s)
}

func beforeServiceBusPut(s *Server, t target, body, existing map[string]any) *armError {
	if aerr := s.beforeMessagingNamespacePut(t, body, existing, "Basic", "Standard", "Premium"); aerr != nil {
		return aerr
	}
	props := body["properties"].(map[string]any)
	if str(props["alternateName"]) != "" {
		return badRequest("properties.alternateName is not supported: it is a name geo-recovery gives, and Nimbus has one region.")
	}
	setDefault(props, "disableLocalAuth", false)
	setDefault(props, "zoneRedundant", false)
	setDefault(props, "minimumTlsVersion", "1.2")
	return s.openAMQP("Service Bus")
}

func (s *Server) busTier(id string) string {
	ns, _, _ := cutSegment(id, "/providers/microsoft.servicebus/namespaces/")
	return s.skuName(ns)
}

// cutSegment splits an id after the name that follows a provider and type.
func cutSegment(id, seg string) (head, rest string, ok bool) {
	i := strings.Index(strings.ToLower(id), seg)
	if i < 0 {
		return id, "", false
	}
	name, rest, _ := strings.Cut(id[i+len(seg):], "/")
	return id[:i+len(seg)] + name, rest, true
}

var sbEntityName = regexp.MustCompile(`^[A-Za-z0-9]$|^[A-Za-z0-9][A-Za-z0-9_.~-]*[A-Za-z0-9]$`)

func badEntityName(kind, name string, max int) *armError {
	if len(name) > max || !sbEntityName.MatchString(name) {
		return badRequest("%q is not a valid %s name: up to %d letters, digits, periods, hyphens and underscores (and ~ for a slash), starting and ending with a letter or a digit.", name, kind, max)
	}
	return nil
}

// sbDuration reads a TimeSpan property, giving it a default. An amount of
// time past ~290 years, which .NET's maximum is, means for ever and is 0.
func sbDuration(props map[string]any, key, def string, min, max time.Duration) (time.Duration, *armError) {
	setDefault(props, key, def)
	text := str(props[key])
	if strings.HasPrefix(text, "P10675199D") {
		if max > 0 {
			return 0, badRequest("%s is at most %s; got %s.", key, max, text)
		}
		return 0, nil
	}
	d, err := parseISODuration(text)
	if err != nil {
		return 0, badRequest("%s: %v.", key, err)
	}
	if d < min || max > 0 && d > max {
		return 0, badRequest("%s must be at least %s%s; got %s.", key, min, map[bool]string{true: " and at most " + max.String()}[max > 0], text)
	}
	return d, nil
}

func sbInt(props map[string]any, key string, def, min, max float64) *armError {
	setDefault(props, key, def)
	n, ok := props[key].(float64)
	if !ok || n != math.Trunc(n) || n < min || n > max {
		return badRequest("%s must be a whole number from %v to %v; got %v.", key, min, max, props[key])
	}
	return nil
}

// sbCommon is what queues, topics and subscriptions share. fixed are the
// settings an entity keeps for life.
func sbCommon(props, existing map[string]any, fixed ...string) *armError {
	for _, k := range []string{"forwardTo", "forwardDeadLetteredMessagesTo"} {
		if str(props[k]) != "" {
			return badRequest("%s is not supported: Nimbus does not forward messages from one entity to another.", k)
		}
		delete(props, k)
	}
	idle, aerr := sbDuration(props, "autoDeleteOnIdle", forEver, 0, 0)
	if aerr != nil {
		return aerr
	}
	if idle != 0 {
		return badRequest("autoDeleteOnIdle is not supported: Nimbus does not delete an entity nobody uses. Leave it out, or send %s.", forEver)
	}
	setDefault(props, "status", "Active")
	switch strings.ToLower(str(props["status"])) {
	case "active", "disabled", "senddisabled", "receivedisabled":
	default:
		return badRequest("status must be Active, Disabled, SendDisabled or ReceiveDisabled; got %q.", str(props["status"]))
	}
	setDefault(props, "enableBatchedOperations", true)
	was, _ := existing["properties"].(map[string]any)
	for _, k := range fixed {
		setDefault(props, k, false)
		if was != nil && was[k] != nil && was[k] != props[k] {
			return badRequest("%s cannot be changed after the entity is made; it is %v.", k, was[k])
		}
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.0000000Z")
	props["createdAt"] = now
	if was != nil && str(was["createdAt"]) != "" {
		props["createdAt"] = was["createdAt"]
	}
	props["updatedAt"] = now
	props["accessedAt"] = "0001-01-01T00:00:00Z"
	return nil
}

func (s *Server) sbSized(t target, props map[string]any) *armError {
	// azurerm 4.81.0 sends 0 for a size nobody set.
	for _, k := range []string{"maxSizeInMegabytes", "maxMessageSizeInKilobytes"} {
		if props[k] == 0.0 {
			delete(props, k)
		}
	}
	max := 5120.0
	if eq(s.busTier(t.ID), "Premium") {
		max = 81920
	}
	if aerr := sbInt(props, "maxSizeInMegabytes", 1024, 1, max); aerr != nil {
		return aerr
	}
	limit := 256.0
	if max > 5120 {
		limit = 102400
	}
	if props["maxMessageSizeInKilobytes"] != nil && limit == 256 && props["maxMessageSizeInKilobytes"] != 256.0 {
		return badRequest("maxMessageSizeInKilobytes can be set in a Premium namespace only.")
	}
	def := 256.0
	if limit > 256 {
		def = 1024
	}
	if aerr := sbInt(props, "maxMessageSizeInKilobytes", def, 1, limit); aerr != nil {
		return aerr
	}
	if on, _ := props["enablePartitioning"].(bool); on {
		return badRequest("enablePartitioning is not supported: Nimbus keeps an entity's messages in one place.")
	}
	setDefault(props, "enablePartitioning", false)
	setDefault(props, "enableExpress", false)
	_, aerr := sbDuration(props, "duplicateDetectionHistoryTimeWindow", "PT10M", 20*time.Second, 7*24*time.Hour)
	return aerr
}

func (s *Server) sbConsumed(t target, props map[string]any) *armError {
	if _, aerr := sbDuration(props, "lockDuration", "PT1M", 5*time.Second, 5*time.Minute); aerr != nil {
		return aerr
	}
	setDefault(props, "deadLetteringOnMessageExpiration", false)
	if on, _ := props["requiresSession"].(bool); on && eq(s.busTier(t.ID), "Basic") {
		return badRequest("requiresSession needs a Standard or Premium namespace.")
	}
	return sbInt(props, "maxDeliveryCount", 10, 1, 2000)
}

func beforeSBQueuePut(s *Server, t target, body, existing map[string]any) *armError {
	props := body["properties"].(map[string]any)
	if aerr := badEntityName("queue", t.Name, 260); aerr != nil {
		return aerr
	}
	if other, err := s.store.Get(t.ParentID + "/topics/" + t.Name); err == nil {
		return badRequest("The name %s is taken by the topic %s: queues and topics share their names.", t.Name, other.ID)
	}
	if aerr := sbCommon(props, existing, "requiresSession", "requiresDuplicateDetection"); aerr != nil {
		return aerr
	}
	if _, aerr := sbDuration(props, "defaultMessageTimeToLive", forEver, time.Second, 0); aerr != nil {
		return aerr
	}
	if aerr := s.sbConsumed(t, props); aerr != nil {
		return aerr
	}
	return s.sbSized(t, props)
}

func beforeSBTopicPut(s *Server, t target, body, existing map[string]any) *armError {
	props := body["properties"].(map[string]any)
	if aerr := badEntityName("topic", t.Name, 260); aerr != nil {
		return aerr
	}
	if eq(s.busTier(t.ID), "Basic") {
		return badRequest("A Basic namespace has queues and no topics. Use sku Standard or Premium.")
	}
	if other, err := s.store.Get(t.ParentID + "/queues/" + t.Name); err == nil {
		return badRequest("The name %s is taken by the queue %s: queues and topics share their names.", t.Name, other.ID)
	}
	if aerr := sbCommon(props, existing, "requiresDuplicateDetection"); aerr != nil {
		return aerr
	}
	setDefault(props, "supportOrdering", true)
	if _, aerr := sbDuration(props, "defaultMessageTimeToLive", forEver, time.Second, 0); aerr != nil {
		return aerr
	}
	return s.sbSized(t, props)
}

func beforeSBSubscriptionPut(s *Server, t target, body, existing map[string]any) *armError {
	props := body["properties"].(map[string]any)
	if aerr := badEntityName("subscription", t.Name, 50); aerr != nil {
		return aerr
	}
	if on, _ := props["isClientAffine"].(bool); on {
		return badRequest("isClientAffine is not supported: it is for JMS clients, which Nimbus does not serve.")
	}
	setDefault(props, "isClientAffine", false)
	delete(props, "clientAffineProperties")
	if aerr := sbCommon(props, existing, "requiresSession"); aerr != nil {
		return aerr
	}
	if _, aerr := sbDuration(props, "defaultMessageTimeToLive", forEver, time.Second, 0); aerr != nil {
		return aerr
	}
	setDefault(props, "deadLetteringOnFilterEvaluationExceptions", true)
	return s.sbConsumed(t, props)
}

// afterSBSubscriptionPut gives a new subscription the rule that lets every
// message through.
func afterSBSubscriptionPut(s *Server, t target, body map[string]any) {
	s.busBroker.Changed(t.ID)
	props, _ := body["properties"].(map[string]any)
	if props["createdAt"] != props["updatedAt"] {
		return
	}
	id := t.ID + "/rules/$Default"
	raw, _ := json.Marshal(map[string]any{"id": id, "name": "$Default", "type": typeSBRule, "properties": map[string]any{
		"action": map[string]any{}, "filterType": "SqlFilter", "sqlFilter": map[string]any{"sqlExpression": "1=1", "compatibilityLevel": 20}}})
	s.store.Put(&core.Resource{ID: id, Name: "$Default", Type: typeSBRule, Cloud: "azure", ParentID: t.ID, Body: raw})
}

func beforeSBRulePut(s *Server, t target, body, _ map[string]any) *armError {
	if t.Name != "$Default" {
		if aerr := badEntityName("rule", t.Name, 50); aerr != nil {
			return aerr
		}
	}
	props := body["properties"].(map[string]any)
	if action, _ := props["action"].(map[string]any); str(action["sqlExpression"]) != "" {
		return badRequest("action.sqlExpression is not supported: Nimbus filters messages and does not rewrite them.")
	}
	props["action"] = map[string]any{}
	sql, _ := props["sqlFilter"].(map[string]any)
	corr, _ := props["correlationFilter"].(map[string]any)
	if str(props["filterType"]) == "" {
		props["filterType"] = "SqlFilter"
		if corr != nil && sql == nil {
			props["filterType"] = "CorrelationFilter"
		}
	}
	switch {
	case eq(str(props["filterType"]), "CorrelationFilter"):
		delete(props, "sqlFilter")
		n := 0
		for k, v := range corr {
			if _, known := sbSystemProperties[strings.ToLower(k)]; !known && !eq(k, "properties") && !eq(k, "requiresPreprocessing") || eq(k, "subject") {
				return badRequest("correlationFilter.%s is not a field a correlation filter has: contentType, correlationId, label, messageId, replyTo, replyToSessionId, sessionId and to, and properties for the sender's own.", k)
			}
			if m, isMap := v.(map[string]any); isMap && len(m) > 0 || str(v) != "" {
				n++
			}
		}
		if n == 0 {
			return badRequest("A correlation filter needs at least one property to match.")
		}
	case eq(str(props["filterType"]), "SqlFilter"):
		delete(props, "correlationFilter")
		if sql == nil {
			sql = map[string]any{}
			props["sqlFilter"] = sql
		}
		setDefault(sql, "sqlExpression", "1=1")
		setDefault(sql, "compatibilityLevel", float64(20))
		expr := str(sql["sqlExpression"])
		if len(expr) > 1024 {
			return badRequest("A SQL filter is at most 1024 characters.")
		}
		f, err := sqlfilter.Parse(sqlfilter.ServiceBus, expr)
		if err != nil {
			return badRequest("The SQL filter %q is not one Nimbus can evaluate: %v.", expr, err)
		}
		for _, name := range f.Names {
			// One that is not there would make the rule match nothing, and
			// say nothing.
			scope, prop, scoped := strings.Cut(name, ".")
			if _, known := sbSystemProperties[strings.ToLower(prop)]; scoped && eq(scope, "sys") && !known {
				return badRequest("The SQL filter reads %s, which is not a system property Nimbus has: ContentType, CorrelationId, Label, MessageId, ReplyTo, ReplyToSessionId, SessionId, Subject and To.", name)
			}
		}
	default:
		return badRequest("filterType must be SqlFilter or CorrelationFilter; got %q.", str(props["filterType"]))
	}
	return nil
}

// busSettings are a queue's or a subscription's, for the broker.
func (s *Server) busSettings(id string) (servicebus.Settings, bool) {
	res, err := s.store.Get(id)
	if err != nil || !eq(res.Type, typeSBQueue) && !eq(res.Type, typeSBSubscription) {
		return servicebus.Settings{}, false
	}
	p := resourceProps(res)
	out := servicebus.Settings{NoSend: sbStatusRefusal(res, "Send"), NoReceive: sbStatusRefusal(res, "Listen")}
	out.Lock, _ = parseISODuration(str(p["lockDuration"]))
	out.TTL, _ = parseISODuration(str(p["defaultMessageTimeToLive"])) // for ever is an error, and 0
	out.DeadLetterExpired, _ = p["deadLetteringOnMessageExpiration"].(bool)
	out.Sessions, _ = p["requiresSession"].(bool)
	n, _ := p["maxDeliveryCount"].(float64)
	out.MaxDelivery = int(n)
	owner := p
	if eq(res.Type, typeSBSubscription) { // its topic has the size
		if topic, err := s.store.Get(res.ParentID); err == nil {
			owner = resourceProps(topic)
			if ttl, _ := parseISODuration(str(owner["defaultMessageTimeToLive"])); ttl > 0 && (out.TTL == 0 || ttl < out.TTL) {
				out.TTL = ttl
			}
		}
	} else if on, _ := p["requiresDuplicateDetection"].(bool); on {
		out.DuplicateWindow, _ = parseISODuration(str(p["duplicateDetectionHistoryTimeWindow"]))
	}
	mb, _ := owner["maxSizeInMegabytes"].(float64)
	out.MaxBytes = int64(mb) << 20
	return out, true
}

// forgetBusQueues drops the messages of a deleted entity and of what was under
// it.
func (s *Server) forgetBusQueues(id string) { s.busBroker.RemoveUnder(id) }

// withMessageCounts fills in what a queue, a subscription or a topic holds
// now, and how many listeners a hybrid connection has.
func (s *Server) withMessageCounts(res *core.Resource) json.RawMessage {
	if eq(res.Type, typeHybrid) {
		return s.withListenerCount(res)
	}
	queue, topic := eq(res.Type, typeSBQueue) || eq(res.Type, typeSBSubscription), eq(res.Type, typeSBTopic)
	if !queue && !topic {
		return res.Body
	}
	var b map[string]any
	if json.Unmarshal(res.Body, &b) != nil {
		return res.Body
	}
	props, _ := b["properties"].(map[string]any)
	now := time.Now()
	count := func(c servicebus.Counts) map[string]any {
		return map[string]any{"activeMessageCount": c.Active, "deadLetterMessageCount": c.DeadLetter, "scheduledMessageCount": c.Scheduled,
			"transferMessageCount": 0, "transferDeadLetterMessageCount": 0}
	}
	if queue {
		c := s.busBroker.Counts(res.ID, now)
		props["countDetails"] = count(c)
		props["messageCount"] = c.Active + c.Scheduled + c.DeadLetter
		if eq(res.Type, typeSBQueue) {
			props["sizeInBytes"] = c.Bytes
		}
	} else {
		subs := s.topicSubscriptions(res.ID)
		var bytes int64
		for _, sub := range subs {
			bytes += s.busBroker.Counts(sub.ID, now).Bytes
		}
		props["subscriptionCount"] = len(subs)
		props["sizeInBytes"] = bytes
		props["countDetails"] = count(servicebus.Counts{})
	}
	raw, _ := json.Marshal(b)
	return raw
}

func (s *Server) topicSubscriptions(topicID string) []*core.Resource {
	return s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeSBSubscription) && strings.EqualFold(r.ParentID, topicID)
	})
}

func sbStatusRefusal(res *core.Resource, right string) string {
	st := strings.ToLower(str(resourceProps(res)["status"]))
	if st == "disabled" || st == "senddisabled" && right == "Send" || st == "receivedisabled" && right == "Listen" {
		return fmt.Sprintf("Messaging entity '%s' is currently disabled (status %s).", entityName(res.Name), str(resourceProps(res)["status"]))
	}
	return ""
}
