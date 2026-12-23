package azure

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/core"
)

// WHERE AN EVENT SUBSCRIPTION DELIVERS, and as whom.
//
// A destination is given plainly (`destination`) or wrapped with the
// identity that delivers to it (`deliveryWithResourceIdentity`), and a
// dead-letter container the same way. The identity is one of the topic's own:
// Microsoft's pages have you turn it on for the topic, the system topic, the
// domain or the namespace first, so one the resource does not have is refused
// at create. With --enforce-iam its role assignments then decide each
// delivery, on the action the destination's own API asks for; without it a
// delivery is as unrestricted as everything else.

// egDestination is a destination block, unwrapped.
type egDestination struct {
	endpointType string
	props        map[string]any // its properties, never nil
	withIdentity bool
	principal    string // the identity's object id
}

// readDestination takes the plain block, or the wrapped one when it is
// given. holder is the resource whose identities may be used, nil when the
// subscription's source has none. key is where the wrapped block keeps the
// destination.
func (s *Server) readDestination(plain, wrapped any, key string, holder *core.Resource) (out egDestination, err error) {
	d, _ := plain.(map[string]any)
	if w, _ := wrapped.(map[string]any); w != nil {
		d, _ = w[key].(map[string]any)
		out.withIdentity = true
		ident, _ := w["identity"].(map[string]any)
		out.principal, err = identityOf(holder, ident)
	}
	out.endpointType = str(d["endpointType"])
	if out.props, _ = d["properties"].(map[string]any); out.props == nil {
		out.props = map[string]any{}
		if d != nil {
			d["properties"] = out.props
		}
	}
	return out, err
}

// identityOf is the object id of the identity a subscription names, on the
// resource that has it.
func identityOf(holder *core.Resource, ident map[string]any) (string, error) {
	if holder == nil {
		return "", fmt.Errorf("delivery with a managed identity needs a topic, a system topic, a domain or a namespace that has one, and this subscription is on none of them")
	}
	var b map[string]any
	_ = json.Unmarshal(holder.Body, &b)
	has, _ := b["identity"].(map[string]any)
	if eq(str(ident["type"]), "UserAssigned") {
		want := str(ident["userAssignedIdentity"])
		entries, _ := has["userAssignedIdentities"].(map[string]any)
		for id, v := range entries {
			if e, _ := v.(map[string]any); strings.EqualFold(id, want) && str(e["principalId"]) != "" {
				return str(e["principalId"]), nil
			}
		}
		return "", fmt.Errorf("%s does not have the user-assigned identity %q; assign it there first", holder.Name, want)
	}
	if !strings.Contains(strings.ToLower(str(has["type"])), "systemassigned") || str(has["principalId"]) == "" {
		return "", fmt.Errorf("%s has no system-assigned identity; turn it on there first", holder.Name)
	}
	return str(has["principalId"]), nil
}

// identityHolder is the resource whose identities a subscription may
// deliver with: the custom topic, the domain (for its topics too), the system
// topic or the namespace it is under.
func (s *Server) identityHolder(subID, parentID string) *core.Resource {
	id := parentID
	if i := strings.Index(strings.ToLower(subID), eventGridScopedSubscriptionSeg); i > 0 {
		id = subID[:i]
	}
	low := strings.ToLower(id)
	for _, seg := range []string{"/providers/microsoft.eventgrid/domains/", "/providers/microsoft.eventgrid/namespaces/"} {
		if i := strings.Index(low, seg); i > 0 {
			name, _, _ := strings.Cut(id[i+len(seg):], "/")
			id = id[:i+len(seg)] + name
		}
	}
	res, err := s.store.Get(id)
	if err != nil || !strings.HasPrefix(strings.ToLower(res.Type), "microsoft.eventgrid/") {
		return nil
	}
	return res
}

// identityMay asks whether the identity a delivery is made with holds one of
// the data actions on its destination. "" is yes.
func (s *Server) identityMay(principal string, actions []string, resource string) string {
	if !s.cfg.EnforceIAM {
		return ""
	}
	why := ""
	for _, action := range actions {
		facts := s.partialFacts(action, resource)
		facts.Partial = false // a delivery is a request, and one with no suboperation
		d := authz.Evaluate(authz.Request{
			Principal: authz.Principal{ID: principal, Name: principal, Kind: "service principal"},
			Action:    action, Resource: resource, Context: map[string]string{PlaneKey: DataPlane},
		}, withFacts(s.rulesFor(principal), facts))
		if d.Allowed {
			return ""
		}
		if why == "" {
			why = fmt.Sprintf("the identity %s may not perform %s on %s. %s", principal, action, resource, d.Reason)
		}
	}
	return why
}

// --- custom delivery properties ----------------------------------------------

// egHeader is one deliveryAttributeMappings entry: a header Event Grid adds
// to every delivery, with a fixed value or one read from the event.
type egHeader struct {
	name, value, source string
	secret              bool
}

const (
	maxDeliveryHeaders     = 10
	maxDeliveryHeaderValue = 4096
	// hiddenHeader is what a read shows for a secret header.
	hiddenHeader = "Hidden"
	// headerSecret prefixes the store's own copy of a secret header.
	headerSecret = "header:"
)

// checkDeliveryHeaders holds the mappings to delivery-properties.md: at most
// ten, a value of at most 4 KB, and no name starting `aeg-`, which is Event
// Grid's own.
func checkDeliveryHeaders(props map[string]any) error {
	list := asSlice(props["deliveryAttributeMappings"])
	if len(list) > maxDeliveryHeaders {
		return fmt.Errorf("a subscription may have at most %d deliveryAttributeMappings; got %d", maxDeliveryHeaders, len(list))
	}
	for i, raw := range list {
		m, _ := raw.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		name := str(m["name"])
		switch {
		case name == "":
			return fmt.Errorf("deliveryAttributeMappings[%d] has no name", i)
		case strings.HasPrefix(strings.ToLower(name), "aeg-"):
			return fmt.Errorf("deliveryAttributeMappings[%d]: %q starts with aeg-, which is reserved for Event Grid's own headers", i, name)
		case strings.ContainsAny(name, " \t\r\n:") || strings.ContainsAny(str(p["value"]), "\r\n"):
			return fmt.Errorf("deliveryAttributeMappings[%d]: %q is not a header", i, name)
		}
		switch {
		case eq(str(m["type"]), "Static"):
			if len(str(p["value"])) > maxDeliveryHeaderValue {
				return fmt.Errorf("deliveryAttributeMappings[%d] (%s): the value is longer than %d bytes", i, name, maxDeliveryHeaderValue)
			}
		case eq(str(m["type"]), "Dynamic"):
			if str(p["sourceField"]) == "" {
				return fmt.Errorf("deliveryAttributeMappings[%d] (%s) is Dynamic and has no sourceField", i, name)
			}
		default:
			return fmt.Errorf("deliveryAttributeMappings[%d] (%s): type must be Static or Dynamic; got %q", i, name, str(m["type"]))
		}
	}
	return nil
}

// takeSecretHeaders moves the values marked secret out of a destination and
// leaves "Hidden", which is what a client that read it sends back.
func takeSecretHeaders(props map[string]any, had, out map[string]string) {
	for _, raw := range asSlice(props["deliveryAttributeMappings"]) {
		m, _ := raw.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		if secret, _ := p["isSecret"].(bool); !secret {
			continue
		}
		key := headerSecret + strings.ToLower(str(m["name"]))
		out[key] = str(p["value"])
		if had[key] != "" && (out[key] == hiddenHeader || out[key] == "") {
			out[key] = had[key]
		}
		p["value"] = hiddenHeader
	}
}

func readDeliveryHeaders(props map[string]any, secrets map[string]string) []egHeader {
	var out []egHeader
	for _, raw := range asSlice(props["deliveryAttributeMappings"]) {
		m, _ := raw.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		h := egHeader{name: str(m["name"]), value: str(p["value"]), source: str(p["sourceField"])}
		if h.secret, _ = p["isSecret"].(bool); h.secret {
			h.value = secrets[headerSecret+strings.ToLower(h.name)]
		}
		out = append(out, h)
	}
	return out
}

// headersFor is the subscription's headers for one event. A dynamic one
// whose field is missing, or is not a string, a number or a boolean, is left
// out: "Only JSON values of string, number and boolean are supported."
func (sub egSubscription) headersFor(event []byte) []egHeader {
	var ev map[string]any
	var out []egHeader
	for _, h := range sub.headers {
		if h.source != "" {
			if ev == nil {
				_ = decodeExact(event, &ev)
			}
			v, ok := lookupKey(ev, strings.TrimPrefix(h.source, "$."))
			if !ok {
				continue
			}
			switch x := v.(type) {
			case string:
				h.value = x
			case bool:
				h.value = strconv.FormatBool(x)
			case json.Number:
				h.value = plainNumber(x)
			default:
				continue
			}
		}
		if len(h.value) > maxDeliveryHeaderValue || strings.ContainsAny(h.value, "\r\n") {
			continue
		}
		out = append(out, h)
	}
	return out
}

// aegHeaders are Event Grid's own, on every delivery that has headers:
// handler-service-bus.md, handler-event-hubs.md and
// namespace-handler-event-hubs.md list them.
func (sub egSubscription) aegHeaders(p *egPending) map[string]string {
	out := map[string]string{
		"aeg-subscription-name": strings.ToUpper(sub.name),
		"aeg-delivery-count":    strconv.Itoa(p.Attempts),
		"aeg-event-type":        "Notification",
	}
	var ev map[string]any
	_ = json.Unmarshal(p.Event, &ev)
	if v := str(ev["specversion"]); v != "" {
		out["aeg-metadata-version"] = v
		out["aeg-data-version"] = ""
	} else {
		out["aeg-metadata-version"] = str(ev["metadataVersion"])
		out["aeg-data-version"] = str(ev["dataVersion"])
	}
	if sub.namespaced {
		out["aeg-compatibility-mode-enabled"] = "false"
		delete(out, "aeg-data-version")
	}
	return out
}

// --- secrets -------------------------------------------------------------------

// subscriptionDestinationBlock is the destination object inside a
// subscription's properties, wherever it sits.
func subscriptionDestinationBlock(props map[string]any) map[string]any {
	if dc, _ := props["deliveryConfiguration"].(map[string]any); dc != nil {
		push, _ := dc["push"].(map[string]any)
		props = push
	}
	if w, _ := props["deliveryWithResourceIdentity"].(map[string]any); w != nil {
		d, _ := w["destination"].(map[string]any)
		return d
	}
	d, _ := props["destination"].(map[string]any)
	return d
}

// takeSubscriptionSecrets moves a webhook's URL and the secret headers out
// of a body before it is stored. nil when there are none, which the store
// reads as "keep what you had".
func takeSubscriptionSecrets(body map[string]any, had map[string]string) map[string]string {
	props, _ := body["properties"].(map[string]any)
	dest := subscriptionDestinationBlock(props)
	dp, _ := dest["properties"].(map[string]any)
	if dp == nil {
		return nil
	}
	out := map[string]string{}
	if eq(str(dest["endpointType"]), "WebHook") {
		full := str(dp["endpointUrl"])
		delete(dp, "endpointUrl")
		if full == "" {
			full = had[webhookSecret]
		}
		if full != "" {
			dp["endpointBaseUrl"] = webhookBase(full)
			out[webhookSecret] = full
		}
	}
	takeSecretHeaders(dp, had, out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// --- checking and reading a destination ----------------------------------------

// destinationSet is the endpoint types one kind of subscription may name.
type destinationSet []string

// basicDestinations are those of a subscription on a topic, a system topic or
// a domain; namespaceDestinations those of a namespace topic's push
// subscription (namespace-topics-event-handlers.md).
var (
	basicDestinations     = destinationSet{"StorageQueue", "WebHook", "AzureFunction", "NamespaceTopic", "MonitorAlert", "ServiceBusQueue", "ServiceBusTopic", "EventHub", "HybridConnection"}
	namespaceDestinations = destinationSet{"WebHook", "EventHub"}
)

var destinationNames = map[string]string{
	"StorageQueue":     "a storage queue",
	"WebHook":          "a webhook on a Nimbus hostname",
	"AzureFunction":    "an Azure Function",
	"NamespaceTopic":   "an Event Grid namespace topic",
	"MonitorAlert":     "an Azure Monitor alert",
	"ServiceBusQueue":  "a Service Bus queue",
	"ServiceBusTopic":  "a Service Bus topic",
	"EventHub":         "an event hub",
	"HybridConnection": "a Relay hybrid connection",
}

func (d destinationSet) describe() string {
	var out []string
	for _, k := range d {
		out = append(out, destinationNames[k])
	}
	if len(out) == 1 {
		return out[0]
	}
	return strings.Join(out[:len(out)-1], ", ") + " or " + out[len(out)-1]
}

func (d destinationSet) has(endpointType string) bool {
	for _, k := range d {
		if eq(k, endpointType) {
			return true
		}
	}
	return false
}

// identityActions is the data action an identity needs to deliver to each
// kind, any one of them; a kind that is not here takes no identity.
var identityActions = map[string][]string{
	"queue": {"Microsoft.Storage/storageAccounts/queueServices/queues/messages/add/action",
		"Microsoft.Storage/storageAccounts/queueServices/queues/messages/write"},
	"namespacetopic":   {eventGridSendAction},
	"servicebusqueue":  {sbSend.action},
	"servicebustopic":  {sbSend.action},
	"eventhub":         {ehSend.action},
	"hybridconnection": {relaySend.action},
}

var blobWriteActions = []string{"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/write",
	"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/add/action"}

// checkDestination refuses at create what could not be delivered.
func (s *Server) checkDestination(d egDestination, allowed destinationSet, props map[string]any) *armError {
	if !allowed.has(d.endpointType) {
		return badSubscription("Nimbus delivers these events to %s; destination endpointType %s is not one of them.",
			allowed.describe(), d.endpointType)
	}
	if d.withIdentity && identityActions[destinationKind(d.endpointType)] == nil {
		return badSubscription("deliveryWithResourceIdentity cannot be used with a %s destination: give it as 'destination'.", d.endpointType)
	}
	if err := checkDeliveryHeaders(d.props); err != nil {
		return badSubscription("%s.", err)
	}
	if aerr := s.checkBrokerDestination(d); aerr != nil {
		return aerr
	}
	id := str(d.props["resourceId"])
	switch {
	case eq(d.endpointType, "StorageQueue"):
		if id == "" || str(d.props["queueName"]) == "" {
			return badSubscription("A StorageQueue destination needs properties.resourceId (the storage account) and properties.queueName.")
		}
	case eq(d.endpointType, "AzureFunction"):
		return s.checkFunctionDestination(id)
	case eq(d.endpointType, "NamespaceTopic"):
		if res, err := s.store.Get(id); err != nil || !eq(res.Type, typeNamespaceTopic) {
			return badSubscription("A NamespaceTopic destination's resourceId must be a topic in an Event Grid namespace Nimbus has; got %q.", id)
		}
		if !eq(str(props["eventDeliverySchema"]), "CloudEventSchemaV1_0") {
			return badSubscription("A NamespaceTopic destination takes CloudEvents only: set eventDeliverySchema to CloudEventSchemaV1_0.")
		}
	}
	return nil
}

func destinationKind(endpointType string) string {
	switch {
	case eq(endpointType, "StorageQueue"):
		return "queue"
	case eq(endpointType, "WebHook"):
		return "webhook"
	case eq(endpointType, "AzureFunction"):
		return "function"
	}
	return strings.ToLower(endpointType)
}

// fillDestination reads a stored subscription's destination. false is one
// that delivers nothing: stored before its destination was refused.
func (s *Server) fillDestination(sub *egSubscription, props map[string]any, holder *core.Resource, secrets map[string]string) bool {
	// An identity taken away since the create leaves an empty principal, which
	// holds no role: refused under --enforce-iam, and as unrestricted as the
	// rest without it.
	d, _ := s.readDestination(props["destination"], props["deliveryWithResourceIdentity"], "destination", holder)
	if d.endpointType == "" || (!basicDestinations.has(d.endpointType) && !namespaceDestinations.has(d.endpointType)) {
		return false
	}
	sub.withIdentity, sub.principal = d.withIdentity, d.principal
	sub.kind, sub.resource = destinationKind(d.endpointType), str(d.props["resourceId"])
	sub.headers = readDeliveryHeaders(d.props, secrets)
	switch sub.kind {
	case "queue":
		sub.account, sub.queue = sub.resource[strings.LastIndex(sub.resource, "/")+1:], str(d.props["queueName"])
		if n, ok := d.props["queueMessageTimeToLiveInSeconds"].(float64); ok && n != 0 {
			if n < 0 {
				sub.ttl = 100 * 365 * 24 * time.Hour // -1: the message never expires
			} else {
				sub.ttl = time.Duration(n) * time.Second
			}
		}
	case "monitoralert":
		sub.alert = d.props
	case "webhook":
		sub.url = secrets[webhookSecret]
	case "function":
		site, fn, ok := splitFunctionID(sub.resource)
		if !ok {
			return false
		}
		sub.site, sub.function = site, fn
	}
	return true
}

func (s *Server) fillDeadLetter(sub *egSubscription, plain, wrapped any, holder *core.Resource) {
	if plain == nil && wrapped == nil {
		return
	}
	d, _ := s.readDestination(plain, wrapped, "deadLetterDestination", holder)
	sub.dlIdentity, sub.dlPrincipal, sub.dlResource = d.withIdentity, d.principal, str(d.props["resourceId"])
	sub.dlAccount, sub.dlContainer = sub.dlResource[strings.LastIndex(sub.dlResource, "/")+1:], str(d.props["blobContainerName"])
}
