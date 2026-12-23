package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/azure/eventhubs"
	"github.com/Asere231/nimbus/internal/azure/keyvault"
	"github.com/Asere231/nimbus/internal/azure/relay"
	"github.com/Asere231/nimbus/internal/azure/servicebus"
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
//   - SOURCE: a custom topic (eventgrid_topics.go), a Key Vault, a storage
//     account (blob events, see eventgrid_sources.go), a resource group or
//     a subscription (resource events). A subscription scoped to the source
//     (`{source}/providers/Microsoft.EventGrid/eventSubscriptions/{n}`),
//     under a custom topic (`topics/{t}/eventSubscriptions/{n}`, az's
//     `topic event-subscription`), or under a system topic whose `source`
//     is it and whose `topicType` names its kind. A subscription on any
//     other source is REFUSED at create, domains, domain topics, partner
//     topics and namespace topics by name.
//   - DESTINATION: a storage queue in a Nimbus storage account, a webhook on
//     a hostname Nimbus serves, or an Azure Function in a Nimbus function
//     app (eventgrid_webhook.go, eventgrid_function.go). A webhook
//     anywhere else would be the network and is refused at create; Service
//     Bus, Event Hubs, Hybrid Connections, Monitor alerts and namespace
//     topics are not served, and each is refused at create, naming its
//     endpointType.
//   - FILTERS: includedEventTypes, subjectBeginsWith, subjectEndsWith and
//     isSubjectCaseSensitive decide, and advancedFilters with all eighteen
//     of Microsoft's operators (eventgrid_filters.go).
//   - RETRIES and DEAD-LETTERING follow the subscription's retryPolicy and
//     its StorageBlob deadLetterDestination (eventgrid_retry.go).
//   - SCHEMAS follow event-schema-compatibility.md (checkDeliverySchema);
//     CustomInputSchema only from a custom topic of CustomEventSchema.
//   - Both can be made with a managed identity of the topic's own
//     (deliveryWithResourceIdentity, deadLetterWithResourceIdentity) and carry
//     custom headers (eventgrid_destinations.go).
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
	typeEventGridTopicSub          = "Microsoft.EventGrid/topics/eventSubscriptions"
	keyVaultTopicType              = "Microsoft.KeyVault.vaults"
	eventGridScopedSubscriptionSeg = "/providers/microsoft.eventgrid/eventsubscriptions/"
)

func registerEventGridDelivery(s *Server) {
	// 201 for an update too: azure-mgmt-eventgrid (inside az 2.90.0)
	// accepts only 201 from both create_or_update and update, on both
	// subscription types, so a 200 made `az eventgrid event-subscription
	// update` -- and a second create -- fail with "Operation returned an
	// invalid status 'OK'" (measured 2026-12-18).
	hook := Hook{BeforePut: beforeEventSubscriptionPut, UpdateStatus: http.StatusCreated}
	s.registerHook(typeEventGridSystemTopicSub, hook)
	s.registerHook(typeEventGridTopicSub, hook)
	// A domain's and a domain topic's own subscriptions, and the domain
	// topic they manage: created with the first, removed with the last
	// (eventgrid_domains.go). A scoped subscription on a domain topic is
	// typeEventGridSubscription, so that hook does the same.
	domainHook := hook
	domainHook.AfterPut = func(s *Server, t target, _ map[string]any) { s.ensureDomainTopic(t) }
	domainHook.AfterDelete = func(s *Server, t target, _ map[string]any) { s.retireDomainTopic(t) }
	s.registerHook(typeEventGridSubscription, domainHook)
	s.registerHook(typeEventGridDomainSub, domainHook)
	s.registerHook(typeEventGridDomainTopicSub, domainHook)
	// A subscription under a partner topic went through as a plain ARM resource with no check at all: measured
	// 2026-12-18, az created domain and domain-topic subscriptions to a
	// webhook at https://example.com before domains were delivered. Nimbus
	// publishes to neither (ROADMAP), so each is refused by name.
	for typ, what := range unservedSubscriptionParents {
		what := what
		s.registerHook(typ, Hook{BeforePut: func(*Server, target, map[string]any, map[string]any) *armError {
			return badSubscription("Nimbus does not deliver events from %s, so a subscription on one is refused; "+
				"it delivers from a custom topic, a Key Vault, a storage account, a resource group or a subscription.", what)
		}})
	}
	s.keyvault.Store().SetEventSink(s.deliverKeyVaultEvent)
	s.storage.OnBlobEvent = s.deliverBlobEvent
	path := ""
	if s.cfg.DataDir != "" {
		path = filepath.Join(s.cfg.DataDir, "eventgrid-retries.json")
	}
	s.egRetry = newEgRetryQueue(path)
	s.dropOrphans("eventgrid-queues", "servicebus", "eventhubs", "mqtt")
	queues := ""
	if s.cfg.DataDir != "" {
		queues = filepath.Join(s.cfg.DataDir, "eventgrid-queues")
	}
	s.egQueues = newEgQueues(queues)
	registerEventGridNamespaces(s)
	messages, events := "", ""
	if s.cfg.DataDir != "" {
		messages, events = filepath.Join(s.cfg.DataDir, "servicebus"), filepath.Join(s.cfg.DataDir, "eventhubs")
	}
	s.hubs = eventhubs.New(events, s.hubSettings)
	registerEventHubs(s)
	s.relay = relay.New()
	registerRelay(s)
	s.busBroker = servicebus.New(messages, s.busSettings)
	registerServiceBus(s)
}

var unservedSubscriptionParents = map[string]string{
	"Microsoft.EventGrid/partnerTopics/eventSubscriptions": "a partner topic",
}

func badSubscription(format string, args ...any) *armError {
	return &armError{Status: 400, Code: "InvalidRequest", Message: fmt.Sprintf(format, args...)}
}

// beforeEventSubscriptionPut refuses what cannot be delivered and fills the
// subject filter's empty strings.
func beforeEventSubscriptionPut(s *Server, t target, body, _ map[string]any) *armError {
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		body["properties"] = props
	}
	// An UPDATE's body is EventSubscriptionUpdateParameters, whose fields
	// sit at the TOP level, not under properties: az 2.90.0's
	// `event-subscription update` PATCHes
	// {"destination": ..., "filter": ..., "retryPolicy": ...} (measured
	// 2026-12-18). Merged as they came, they landed beside properties and
	// the update changed nothing. They are moved to where they belong.
	for _, k := range []string{"destination", "filter", "labels", "expirationTimeUtc", "eventDeliverySchema",
		"retryPolicy", "deadLetterDestination", "deliveryWithResourceIdentity", "deadLetterWithResourceIdentity"} {
		if v, ok := body[k]; ok {
			props[k] = v
			delete(body, k)
		}
	}
	source, ok := s.subscriptionSource(t)
	if !ok {
		return badSubscription("Nimbus delivers Event Grid events from a custom topic, a Key Vault, a storage account, an Event Grid namespace, a resource group or a subscription, "+
			"and %s is not a subscription on one: scope it to one of those, or put it under a system topic whose source is one "+
			"and whose topicType is %s, %s, %s, %s or %s.", t.ID,
			keyVaultTopicType, storageTopicType, namespaceTopicType, resourceGroupTopicType, subscriptionTopicType)
	}
	holder := s.identityHolder(t.ID, t.ParentID)
	if aerr := checkRetryPolicy(props); aerr != nil {
		return aerr
	}
	if aerr := s.checkDeadLetter(props["deadLetterDestination"], props["deadLetterWithResourceIdentity"], holder); aerr != nil {
		return aerr
	}
	if aerr := s.checkDeliverySchema(source, props); aerr != nil {
		return aerr
	}
	if props["destination"] == nil && props["deliveryWithResourceIdentity"] == nil {
		return badSubscription("The subscription has no destination; Nimbus delivers to %s.", basicDestinations.describe())
	}
	dest, err := s.readDestination(props["destination"], props["deliveryWithResourceIdentity"], "destination", holder)
	if err != nil {
		return badSubscription("deliveryWithResourceIdentity: %s.", err)
	}
	if aerr := s.checkDestination(dest, basicDestinations, props); aerr != nil {
		return aerr
	}
	if eq(dest.endpointType, "MonitorAlert") {
		if aerr := s.checkMonitorAlert(dest.props, str(props["eventDeliverySchema"]), source); aerr != nil {
			return aerr
		}
	}
	if filt, _ := props["filter"].(map[string]any); filt != nil {
		if _, err := parseAdvancedFilters(asSlice(filt["advancedFilters"])); err != nil {
			return badSubscription("filter.advancedFilters: %s.", err)
		}
		// azurerm hides its subject_filter block only when both come back
		// as EMPTY STRINGS (FlattenEventSubscriptionSubjectFilter); absent,
		// every plan wants to remove a block nobody wrote. A filter the
		// client did not send is not invented.
		setDefault(filt, "subjectBeginsWith", "")
		setDefault(filt, "subjectEndsWith", "")
		setDefault(filt, "isSubjectCaseSensitive", false)
	}
	// azurerm sends "expirationTimeUtc": "" for a subscription that does
	// not expire; echoed back, az's deserializer fails every show on it
	// ("Invalid datetime string: ", measured with az 2.90.0 2026-12-18).
	// Absent is what means "never".
	if e, ok := props["expirationTimeUtc"].(string); ok && e == "" {
		delete(props, "expirationTimeUtc")
	}
	// Last: the handshake calls the endpoint, which should not happen for a
	// subscription refused for another reason.
	if eq(dest.endpointType, "WebHook") {
		return s.checkWebhook(t, str(props["eventDeliverySchema"]), dest.props, source)
	}
	return nil
}

// checkRetryPolicy holds a retry policy to Microsoft's ranges.
func checkRetryPolicy(props map[string]any) *armError {
	if rp, _ := props["retryPolicy"].(map[string]any); rp != nil {
		if v, ok := rp["maxDeliveryAttempts"].(float64); ok && (v < 1 || v > 30) {
			return badSubscription("retryPolicy.maxDeliveryAttempts must be between 1 and 30; got %v.", v)
		}
		if v, ok := rp["eventTimeToLiveInMinutes"].(float64); ok && (v < 1 || v > 1440) {
			return badSubscription("retryPolicy.eventTimeToLiveInMinutes must be between 1 and 1440; got %v.", v)
		}
	}
	return nil
}

// checkDeadLetter holds a dead-letter destination to the one shape there is.
func (s *Server) checkDeadLetter(plain, wrapped any, holder *core.Resource) *armError {
	if plain == nil && wrapped == nil {
		return nil
	}
	dl, err := s.readDestination(plain, wrapped, "deadLetterDestination", holder)
	if err != nil {
		return badSubscription("The dead-letter destination: %s.", err)
	}
	if !eq(dl.endpointType, "StorageBlob") {
		return badSubscription("deadLetterDestination must be endpointType StorageBlob; got %s.", dl.endpointType)
	}
	if str(dl.props["resourceId"]) == "" || str(dl.props["blobContainerName"]) == "" {
		return badSubscription("A StorageBlob deadLetterDestination needs properties.resourceId (the storage account) and properties.blobContainerName.")
	}
	return nil
}

// checkDeliverySchema holds eventDeliverySchema to what the source's input
// schema can be delivered as: event-schema-compatibility.md's table. A
// system source is Event Grid input; a custom topic's is its inputSchema.
// A CloudEvents topic's subscription that names no schema is given
// CloudEvents, the one it can have.
func (s *Server) checkDeliverySchema(source string, props map[string]any) *armError {
	input := "EventGridSchema"
	publisher := ""
	switch sourceTopicType(source) {
	case customTopicType:
		publisher = source
	case domainTopicType:
		publisher = domainOf(source)
	}
	if publisher != "" {
		if res, err := s.store.Get(publisher); err == nil {
			var b map[string]any
			_ = json.Unmarshal(res.Body, &b)
			tp, _ := b["properties"].(map[string]any)
			if v := str(tp["inputSchema"]); v != "" {
				input = v
			}
		}
	}
	schema := str(props["eventDeliverySchema"])
	if schema == "" && eq(input, "CloudEventSchemaV1_0") {
		props["eventDeliverySchema"] = "CloudEventSchemaV1_0"
		return nil
	}
	switch {
	case schema == "", eq(schema, "EventGridSchema"):
		if eq(input, "CloudEventSchemaV1_0") {
			return badSubscription("A topic whose inputSchema is CloudEventSchemaV1_0 can only deliver CloudEventSchemaV1_0; EventGridSchema was asked for.")
		}
	case eq(schema, "CloudEventSchemaV1_0"):
	case eq(schema, "CustomInputSchema"):
		if !eq(input, "CustomEventSchema") {
			return badSubscription("eventDeliverySchema CustomInputSchema is only for a custom topic whose inputSchema is CustomEventSchema; this source's input is %s.", input)
		}
	default:
		return badSubscription("eventDeliverySchema %s is not supported by Nimbus; use EventGridSchema, CloudEventSchemaV1_0 or CustomInputSchema.", schema)
	}
	return nil
}

// subscriptionSource is the source a subscription's events come from, or
// false when Nimbus delivers nothing from it.
func (s *Server) subscriptionSource(t target) (string, bool) {
	low := strings.ToLower(t.ID)
	if i := strings.Index(low, eventGridScopedSubscriptionSeg); i > 0 && eq(t.Type, typeEventGridSubscription) {
		scope := t.ID[:i]
		if sourceTopicType(scope) == customTopicType {
			// The topic has to exist: an endpoint nothing answers would
			// leave the subscription waiting for ever.
			return scope, s.store.Exists(scope)
		}
		if sourceTopicType(scope) == domainTopicType {
			// The domain must exist; a missing domain topic was either
			// let through to be created (autoCreatesDomainTopic) or
			// refused as a missing parent before this.
			return scope, s.store.Exists(domainOf(scope))
		}
		return scope, sourceTopicType(scope) != ""
	}
	if eq(t.Type, typeEventGridTopicSub) || eq(t.Type, typeEventGridDomainSub) {
		return t.ParentID, s.store.Exists(t.ParentID)
	}
	if eq(t.Type, typeEventGridDomainTopicSub) {
		return t.ParentID, s.store.Exists(domainOf(t.ParentID))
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
		// A custom topic or a domain is not a system topic's source.
		return src, tt != "" && tt != customTopicType && tt != domainTopicType && eq(str(props["topicType"]), tt)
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
	id, name, kind, schema string
	account, queue         string        // queue
	url                    string        // webhook
	site, function         string        // function
	ttl                    time.Duration // the queue message's
	maxAttempts            int
	eventTTL               time.Duration
	dlAccount, dlContainer string
	types                  []string
	begins, ends           string
	caseSensitive          bool
	filters                []advFilter // advanced filters (eventgrid_filters.go)
	arrays                 bool        // enableAdvancedFilteringOnArrays
	expires                *time.Time

	alert        map[string]any // a monitor alert's severity, description and action groups
	resource     string         // the destination's ARM id
	headers      []egHeader
	withIdentity bool // delivered as principal, not as Event Grid
	principal    string
	dlIdentity   bool
	dlPrincipal  string
	dlResource   string
	// namespaced is a push subscription on a namespace topic, which has its
	// own retry schedule and dead-letter format (eventgrid_namespace_push.go).
	namespaced bool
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
		if !sub.matches(eventType, subject, at) {
			continue
		}
		event := build(sub.schema)
		if event == nil {
			continue // a schema this event cannot be delivered in
		}
		if len(sub.filters) > 0 {
			judged := event
			if eq(sub.schema, "CustomInputSchema") {
				judged = build("EventGridSchema")
			}
			if !passesAdvancedFilters(sub.filters, sub.arrays, judged) {
				continue
			}
		}
		now := time.Now()
		p := &egPending{Sub: sub.id, Event: event, EventType: eventType, Published: now, Next: now}
		// A queue is a local write, so its first attempt is made here. A
		// webhook or a function is an HTTP call that may take thirty
		// seconds, which must not hold up the write that raised the
		// event, so it is queued for the retry worker straight away.
		if sub.kind == "queue" {
			s.attemptAndFollowUp(sub, p, now)
		} else {
			s.egRetry.add(p)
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
		case eq(r.Type, typeEventGridTopicSub), eq(r.Type, typeEventGridDomainSub), eq(r.Type, typeEventGridDomainTopicSub):
			return strings.EqualFold(r.ParentID, sourceID)
		}
		return false
	}) {
		if sub, ok := s.parseSubscription(r); ok {
			out = append(out, sub)
		}
	}
	return out
}

func (s *Server) parseSubscription(r *core.Resource) (egSubscription, bool) {
	if eq(r.Type, typeNamespaceTopicSub) {
		return s.parseNamespacePush(r)
	}
	var b map[string]any
	_ = json.Unmarshal(r.Body, &b)
	p, _ := b["properties"].(map[string]any)
	sub := egSubscription{
		id: r.ID, name: r.Name, schema: str(p["eventDeliverySchema"]), ttl: 7 * 24 * time.Hour,
		maxAttempts: 30, eventTTL: 1440 * time.Minute,
	}
	holder := s.identityHolder(r.ID, r.ParentID)
	if !s.fillDestination(&sub, p, holder, r.Secrets) {
		return egSubscription{}, false
	}
	if rp, _ := p["retryPolicy"].(map[string]any); rp != nil {
		if v, ok := rp["maxDeliveryAttempts"].(float64); ok && v >= 1 {
			sub.maxAttempts = int(v)
		}
		if v, ok := rp["eventTimeToLiveInMinutes"].(float64); ok && v >= 1 {
			sub.eventTTL = time.Duration(v) * time.Minute
		}
	}
	s.fillDeadLetter(&sub, p["deadLetterDestination"], p["deadLetterWithResourceIdentity"], holder)
	if f, _ := p["filter"].(map[string]any); f != nil {
		filters, err := parseAdvancedFilters(asSlice(f["advancedFilters"]))
		if err != nil {
			// Checked at create; one that cannot be read delivers nothing
			// rather than everything.
			return egSubscription{}, false
		}
		sub.filters = filters
		sub.arrays, _ = f["enableAdvancedFilteringOnArrays"].(bool)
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
