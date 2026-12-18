package azure

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/azure/keyvault"
	"github.com/Asere231/nimbus/internal/core"
)

// EVENT GRID DELIVERY: Key Vault, storage blob and resource events to a
// storage queue, and nothing else.
//
// Until 2026-12-17 a system topic and an event subscription were stored as
// plain ARM resources and nothing was ever delivered -- az and azurerm both
// created them cleanly, so a configuration said events flowed and none did,
// and a webhook to a URL off this machine was accepted in silence. What is
// delivered now, and what is refused:
//
//   - SOURCE: a Key Vault, a storage account (blob events, see
//     eventgrid_sources.go), a resource group or a subscription (resource
//     events). A subscription scoped to the source
//     (`{source}/providers/Microsoft.EventGrid/eventSubscriptions/{n}`) or
//     under a system topic whose `source` is it and whose `topicType`
//     names its kind. A subscription on any other source is REFUSED at
//     create; custom-topic publishing is recorded in ROADMAP Intake.
//   - DESTINATION: a storage queue in a Nimbus storage account. A webhook
//     would mean calling a URL, and a URL off this machine is the network;
//     an Azure Function needs the Functions host's system key, which Nimbus
//     does not model; Service Bus, Event Hubs and Hybrid Connections are not
//     served. Each is refused at create, naming its endpointType. A
//     queue-triggered function is the offline route to a function.
//   - FILTERS: includedEventTypes, subjectBeginsWith, subjectEndsWith and
//     isSubjectCaseSensitive decide. advancedFilters are REFUSED by name:
//     ignoring one would deliver what it was written to exclude.
//   - Refused too, each by name: deadLetterDestination (a local queue
//     delivery fails only when the queue is gone, and the loss is reported
//     in the activity feed instead), deliveryWithResourceIdentity, and
//     CustomInputSchema.
//
// The message is the event as ONE JSON object, base64-encoded. Neither half
// is stated on any Microsoft page read (handler-storage-queues.md shows only
// the subscription's shape): base64 is what the Functions host's queue
// trigger decodes -- a plain-text message is poisoned on its first dequeue,
// measured 2026-12-08 -- and one object rather than the one-element array a
// webhook receives is what that trigger binds an EventGridEvent from. Both
// are Nimbus's reading, stated.

const (
	typeEventGridSubscription      = "Microsoft.EventGrid/eventSubscriptions"
	typeEventGridSystemTopic       = "Microsoft.EventGrid/systemTopics"
	typeEventGridSystemTopicSub    = "Microsoft.EventGrid/systemTopics/eventSubscriptions"
	keyVaultTopicType              = "Microsoft.KeyVault.vaults"
	eventGridScopedSubscriptionSeg = "/providers/microsoft.eventgrid/eventsubscriptions/"
)

func registerEventGridDelivery(s *Server) {
	hook := Hook{BeforePut: beforeEventSubscriptionPut}
	s.registerHook(typeEventGridSubscription, hook)
	s.registerHook(typeEventGridSystemTopicSub, hook)
	s.keyvault.Store().SetEventSink(s.deliverKeyVaultEvent)
	s.storage.OnBlobEvent = s.deliverBlobEvent
}

func badSubscription(format string, args ...any) *armError {
	return &armError{Status: 400, Code: "InvalidRequest", Message: fmt.Sprintf(format, args...)}
}

// beforeEventSubscriptionPut refuses what cannot be delivered and fills the
// subject filter's empty strings.
func beforeEventSubscriptionPut(s *Server, t target, body, existing map[string]any) *armError {
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
	}
	if _, ok := s.subscriptionSource(t); !ok {
		return badSubscription("Nimbus delivers Event Grid events from a Key Vault, a storage account, a resource group or a subscription, "+
			"and %s is not a subscription on one: scope it to one of those, or put it under a system topic whose source is one "+
			"and whose topicType is %s, %s, %s or %s.", t.ID,
			keyVaultTopicType, storageTopicType, resourceGroupTopicType, subscriptionTopicType)
	}
	if props["deliveryWithResourceIdentity"] != nil {
		return badSubscription("deliveryWithResourceIdentity is not supported by Nimbus; give the storage queue as 'destination'.")
	}
	if props["deadLetterDestination"] != nil || props["deadLetterWithResourceIdentity"] != nil {
		return badSubscription("deadLetterDestination is not supported by Nimbus: a queue delivery is lost only when the queue is gone, and the loss is reported in the activity feed.")
	}
	switch schema := str(props["eventDeliverySchema"]); {
	case schema == "", eq(schema, "EventGridSchema"), eq(schema, "CloudEventSchemaV1_0"):
	default:
		return badSubscription("eventDeliverySchema %s is not supported by Nimbus; use EventGridSchema or CloudEventSchemaV1_0.", schema)
	}
	dest, _ := props["destination"].(map[string]any)
	if dest == nil {
		return badSubscription("The subscription has no destination; Nimbus delivers to a storage queue (endpointType StorageQueue).")
	}
	if et := str(dest["endpointType"]); !eq(et, "StorageQueue") {
		return badSubscription("Nimbus delivers Event Grid events to a storage queue only; destination endpointType %s is not delivered. "+
			"A queue-triggered function is the offline route to a function.", et)
	}
	dp, _ := dest["properties"].(map[string]any)
	if str(dp["resourceId"]) == "" || str(dp["queueName"]) == "" {
		return badSubscription("A StorageQueue destination needs properties.resourceId (the storage account) and properties.queueName.")
	}
	if filt, _ := props["filter"].(map[string]any); filt != nil {
		if af, _ := filt["advancedFilters"].([]any); len(af) > 0 {
			return badSubscription("filter.advancedFilters is not supported by Nimbus; ignoring it would deliver events it was written to exclude.")
		}
		// azurerm hides its subject_filter block only when both come back
		// as EMPTY STRINGS (FlattenEventSubscriptionSubjectFilter); absent,
		// every plan wants to remove a block nobody wrote. A filter the
		// client did not send is not invented.
		setDefault(filt, "subjectBeginsWith", "")
		setDefault(filt, "subjectEndsWith", "")
		setDefault(filt, "isSubjectCaseSensitive", false)
	}
	return nil
}

// subscriptionSource is the source a subscription's events come from, or
// false when Nimbus delivers nothing from it.
func (s *Server) subscriptionSource(t target) (string, bool) {
	low := strings.ToLower(t.ID)
	if i := strings.Index(low, eventGridScopedSubscriptionSeg); i > 0 && eq(t.Type, typeEventGridSubscription) {
		scope := t.ID[:i]
		return scope, sourceTopicType(scope) != ""
	}
	if eq(t.Type, typeEventGridSystemTopicSub) {
		res, err := s.store.Get(t.ParentID)
		if err != nil {
			return "", false
		}
		var topic map[string]any
		_ = json.Unmarshal(res.Body, &topic)
		props, _ := topic["properties"].(map[string]any)
		src := str(props["source"])
		tt := sourceTopicType(src)
		return src, tt != "" && eq(str(props["topicType"]), tt)
	}
	return "", false
}

func isVaultID(id string) bool {
	segs := strings.Split(strings.Trim(id, "/"), "/")
	n := len(segs)
	return n >= 4 && eq(segs[n-4], "providers") && eq(segs[n-3], "Microsoft.KeyVault") && eq(segs[n-2], "vaults")
}

// deliverKeyVaultEvent is the Key Vault store's event sink.
func (s *Server) deliverKeyVaultEvent(ev keyvault.Event) {
	vaults := s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "azure" && eq(r.Type, typeKeyVault) && strings.EqualFold(r.Name, ev.Vault)
	})
	if len(vaults) == 0 {
		return
	}
	var vb map[string]any
	_ = json.Unmarshal(vaults[0].Body, &vb)
	vaultID := str(vb["id"])
	if vaultID == "" {
		vaultID = vaults[0].ID
	}
	vprops, _ := vb["properties"].(map[string]any)
	s.publishVaultEvent(vaultID, str(vprops["vaultUri"]), ev)
}

// vaultAccessPolicyChanged reports an access-policy write, which is an ARM
// operation and so the one event the keyvault package cannot see.
func (s *Server) vaultAccessPolicyChanged(vaultID string) {
	res, err := s.store.Get(vaultID)
	if err != nil {
		return
	}
	var vb map[string]any
	_ = json.Unmarshal(res.Body, &vb)
	vprops, _ := vb["properties"].(map[string]any)
	id := str(vb["id"])
	if id == "" {
		id = res.ID
	}
	s.publishVaultEvent(id, str(vprops["vaultUri"]), keyvault.Event{
		Type: "Microsoft.KeyVault.VaultAccessPolicyChanged", Vault: res.Name,
		ObjectType: "Vault", ObjectName: res.Name, Time: time.Now().UTC(),
	})
}

type egSubscription struct {
	id, account, queue, schema string
	ttl                        time.Duration
	types                      []string
	begins, ends               string
	caseSensitive              bool
	expires                    *time.Time
}

func (s *Server) publishVaultEvent(vaultID, vaultURI string, ev keyvault.Event) {
	s.publish(vaultID, keyVaultTopicType, ev.Type, ev.ObjectName, ev.Time, func(schema string) []byte {
		return keyVaultEventJSON(schema, vaultID, vaultURI, ev)
	})
}

// publish delivers one event from a source to every subscription that
// hears it. build makes the message in a subscription's schema, so an
// event nobody hears is never built.
func (s *Server) publish(sourceID, topicType, eventType, subject string, at time.Time, build func(schema string) []byte) {
	for _, sub := range s.sourceSubscriptions(sourceID, topicType) {
		if sub.matches(eventType, subject, at) {
			s.toQueue(sub, build(sub.schema), eventType)
		}
	}
}

// sourceSubscriptions is every subscription on a source: scoped to it, or
// under a system topic of its kind whose source it is.
func (s *Server) sourceSubscriptions(sourceID, topicType string) []egSubscription {
	scoped := strings.ToLower(sourceID) + eventGridScopedSubscriptionSeg
	topics := map[string]bool{}
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeEventGridSystemTopic) }) {
		var b map[string]any
		_ = json.Unmarshal(r.Body, &b)
		p, _ := b["properties"].(map[string]any)
		if eq(str(p["topicType"]), topicType) && strings.EqualFold(str(p["source"]), sourceID) {
			topics[strings.ToLower(r.ID)] = true
		}
	}
	var out []egSubscription
	for _, r := range s.store.List(func(r *core.Resource) bool {
		switch {
		case eq(r.Type, typeEventGridSubscription):
			return strings.HasPrefix(strings.ToLower(r.ID), scoped)
		case eq(r.Type, typeEventGridSystemTopicSub):
			return topics[strings.ToLower(r.ParentID)]
		}
		return false
	}) {
		if sub, ok := parseSubscription(r); ok {
			out = append(out, sub)
		}
	}
	return out
}

func parseSubscription(r *core.Resource) (egSubscription, bool) {
	var b map[string]any
	_ = json.Unmarshal(r.Body, &b)
	p, _ := b["properties"].(map[string]any)
	dest, _ := p["destination"].(map[string]any)
	// A subscription stored before delivery existed may name a destination
	// that is refused today; it delivers nothing rather than something else.
	if !eq(str(dest["endpointType"]), "StorageQueue") {
		return egSubscription{}, false
	}
	dp, _ := dest["properties"].(map[string]any)
	acct := str(dp["resourceId"])
	sub := egSubscription{
		id: r.ID, account: acct[strings.LastIndex(acct, "/")+1:], queue: str(dp["queueName"]),
		schema: str(p["eventDeliverySchema"]), ttl: 7 * 24 * time.Hour,
	}
	if n, ok := dp["queueMessageTimeToLiveInSeconds"].(float64); ok && n != 0 {
		if n < 0 {
			sub.ttl = 100 * 365 * 24 * time.Hour // -1: the message never expires
		} else {
			sub.ttl = time.Duration(n) * time.Second
		}
	}
	if f, _ := p["filter"].(map[string]any); f != nil {
		if af, _ := f["advancedFilters"].([]any); len(af) > 0 {
			return egSubscription{}, false
		}
		for _, t := range asSlice(f["includedEventTypes"]) {
			sub.types = append(sub.types, str(t))
		}
		sub.begins, sub.ends = str(f["subjectBeginsWith"]), str(f["subjectEndsWith"])
		sub.caseSensitive, _ = f["isSubjectCaseSensitive"].(bool)
	}
	if e := str(p["expirationTimeUtc"]); e != "" {
		if at, err := time.Parse(time.RFC3339, e); err == nil {
			sub.expires = &at
		}
	}
	return sub, true
}

func asSlice(v any) []any { a, _ := v.([]any); return a }

func (sub egSubscription) matches(eventType, subject string, at time.Time) bool {
	if sub.expires != nil && !at.Before(*sub.expires) {
		return false
	}
	if len(sub.types) > 0 {
		hit := false
		for _, t := range sub.types {
			if strings.EqualFold(t, eventType) {
				hit = true
			}
		}
		if !hit {
			return false
		}
	}
	subj, b, e := subject, sub.begins, sub.ends
	if !sub.caseSensitive {
		subj, b, e = strings.ToLower(subj), strings.ToLower(b), strings.ToLower(e)
	}
	return strings.HasPrefix(subj, b) && strings.HasSuffix(subj, e)
}

// keyVaultEventJSON builds the event in the subscription's schema, from
// event-schema-key-vault.md's two examples. NBF and EXP are seconds since
// 1970 and the page's table calls them numbers, though its own example
// quotes them; they are numbers here, and absent when the object has none.
func keyVaultEventJSON(schema, vaultID, vaultURI string, ev keyvault.Event) []byte {
	data := map[string]any{
		"VaultName": ev.Vault, "ObjectType": ev.ObjectType, "ObjectName": ev.ObjectName,
	}
	if ev.Version != "" {
		data["Version"] = ev.Version
	}
	switch ev.ObjectType {
	case "Key", "Secret", "Certificate":
		data["Id"] = strings.TrimSuffix(vaultURI, "/") + "/" + strings.ToLower(ev.ObjectType) + "s/" + ev.ObjectName + "/" + ev.Version
	default:
		data["Id"] = vaultURI
	}
	if ev.NotBefore != nil {
		data["NBF"] = ev.NotBefore.Unix()
	}
	if ev.Expires != nil {
		data["EXP"] = ev.Expires.Unix()
	}
	return gridEventJSON(schema, vaultID, ev.ObjectName, ev.Type, ev.Time, "1", data)
}

// toQueue writes one event to a subscription's queue and says so in the
// activity feed. A queue that is not there drops the event, which is what
// Event Grid does with no dead-letter destination ("Event Grid drops
// events"); the write that raised it has already succeeded.
func (s *Server) toQueue(sub egSubscription, msg []byte, eventType string) {
	status, note := 201, "delivered "+eventType+" to queue "+sub.account+"/"+sub.queue
	acct := s.storage.Store().Account(sub.account)
	if acct == nil || acct.Queue(sub.queue) == nil {
		status, note = 404, eventType+" not delivered: queue "+sub.account+"/"+sub.queue+" does not exist"
	} else {
		acct.Queue(sub.queue).Put(base64.StdEncoding.EncodeToString(msg), sub.ttl, 0)
		s.storage.Store().SaveQueues(acct)
	}
	s.bus.Publish(core.Event{
		Kind: "request", Action: "push", Cloud: "azure", Method: "POST",
		Path: sub.id, Status: status, Note: note,
	})
}
