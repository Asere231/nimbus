package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// SERVICE BUS, EVENT HUBS AND RELAY share one hostname, {namespace}.servicebus
// .windows.net, and therefore one set of names: a namespace of any of them
// takes the name from the other two. They also share how a client proves who
// it is (messaging_rules.go, messaging_auth.go). What each is, is in
// servicebus.go, eventhubs.go and relay.go.

// MessagingSuffix is where the three are served.
const MessagingSuffix = "servicebus.nimbus.localhost"

const (
	typeServiceBus = "Microsoft.ServiceBus/namespaces"
	typeEventHubs  = "Microsoft.EventHub/namespaces"
	typeRelay      = "Microsoft.Relay/namespaces"
)

func isMessagingNamespace(typ string) bool {
	return eq(typ, typeServiceBus) || eq(typ, typeEventHubs) || eq(typ, typeRelay)
}

// "The namespace name must start with a letter, and it must end with a letter
// or a number", 6 to 50 characters.
var messagingName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{4,48}[A-Za-z0-9]$`)

func badMessagingName(name string) string {
	low := strings.ToLower(name)
	if !messagingName.MatchString(name) || strings.HasSuffix(low, "-sb") || strings.HasSuffix(low, "-mgmt") {
		return fmt.Sprintf("%q is not a valid namespace name: 6 to 50 letters, digits and hyphens, starting with a letter, ending with a letter or a digit, and not with -sb or -mgmt.", name)
	}
	return ""
}

func (s *Server) messagingNamespace(name string) *core.Resource {
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return isMessagingNamespace(r.Type) && strings.EqualFold(r.Name, name)
	}) {
		return r
	}
	return nil
}

// messagingForHost is the namespace a hostname names.
func (s *Server) messagingForHost(host string) *core.Resource {
	name, suffix, _ := strings.Cut(strings.ToLower(hostOnly(host)), ".")
	if suffix != MessagingSuffix {
		return nil
	}
	return s.messagingNamespace(name)
}

func isMessagingHost(host string) bool {
	return strings.HasSuffix(strings.ToLower(hostOnly(host)), "."+MessagingSuffix)
}

func badRequest(format string, args ...any) *armError {
	return &armError{http.StatusBadRequest, "BadRequest", fmt.Sprintf(format, args...)}
}

// beforeMessagingNamespacePut is what the three kinds of namespace have in
// common. skus are the tiers the kind has.
func (s *Server) beforeMessagingNamespacePut(t target, body, existing map[string]any, skus ...string) *armError {
	if existing == nil {
		if why := badMessagingName(t.Name); why != "" {
			return badRequest("%s", why)
		}
		if other := s.messagingNamespace(t.Name); other != nil {
			return &armError{http.StatusConflict, "NamespaceUnavailable", fmt.Sprintf(
				"The namespace name %s is taken by %s. Service Bus, Event Hubs and Relay namespaces share one hostname, %s.%s.",
				t.Name, other.ID, strings.ToLower(t.Name), MessagingSuffix)}
		}
	}
	sku, _ := body["sku"].(map[string]any)
	if sku == nil {
		sku = map[string]any{}
		body["sku"] = sku
	}
	setDefault(sku, "name", "Standard")
	ok := false
	for _, one := range skus {
		if eq(str(sku["name"]), one) {
			sku["name"], ok = one, true
		}
	}
	if !ok {
		return badRequest("sku.name must be one of %s; got %q.", strings.Join(skus, ", "), str(sku["name"]))
	}
	sku["tier"] = sku["name"]
	props := body["properties"].(map[string]any)
	if props["encryption"] != nil {
		return badRequest("properties.encryption is not supported: Nimbus does not encrypt what it stores, so a customer-managed key would protect nothing.")
	}
	if len(asSlice(props["privateEndpointConnections"])) > 0 {
		return badRequest("Nimbus has no private endpoints, so properties.privateEndpointConnections is refused.")
	}
	host := strings.ToLower(t.Name) + "." + MessagingSuffix
	props["serviceBusEndpoint"] = "https://" + withPort(host, s.cfg.PublicURL) + "/"
	props["metricId"] = t.Subscription + ":" + strings.ToLower(t.Name)
	props["status"] = "Active"
	return pickOne(props, "publicNetworkAccess", "Enabled", "Disabled")
}

// pickOne gives a property its default, the first of the values it may have, and
// refuses any other: a misspelled Deny would leave a namespace open.
func pickOne(props map[string]any, key string, values ...string) *armError {
	setDefault(props, key, values[0])
	if v, ok := oneOf(str(props[key]), values...); ok {
		props[key] = v
		return nil
	}
	if eq(str(props[key]), "SecuredByPerimeter") {
		return badRequest("%s SecuredByPerimeter is not supported: Nimbus has no network security perimeters.", key)
	}
	return badRequest("%s must be %s; got %v.", key, strings.Join(values, " or "), props[key])
}

// refusedMessagingChildren are the parts of a namespace Nimbus does not have.
// Each is refused, since a stored one would do nothing.
var refusedMessagingChildren = map[string]string{
	typeServiceBus + "/privateEndpointConnections": "Nimbus has no private endpoints",
	typeServiceBus + "/disasterRecoveryConfigs":    "Nimbus has one region, so nothing could fail over",
	typeServiceBus + "/migrationConfigurations":    "there is no Premium capacity to migrate to",
	typeEventHubs + "/privateEndpointConnections":  "Nimbus has no private endpoints",
	typeEventHubs + "/disasterRecoveryConfigs":     "Nimbus has one region, so nothing could fail over",
	typeEventHubs + "/applicationGroups":           "Nimbus does not limit how fast a client sends",
	typeRelay + "/wcfRelays":                       "a WCF relay speaks net.tcp to .NET Framework clients; use a hybrid connection",
	typeRelay + "/privateEndpointConnections":      "Nimbus has no private endpoints",
	typeRelay + "/disasterRecoveryConfigs":         "Nimbus has one region, so nothing could fail over",
	typeEventHubs + "/schemagroups":                "Nimbus has no schema registry",

	// On Azure a private endpoint makes the connection and this approves or
	// rejects it, which decides whose traffic reaches the topic
	// (configure-private-endpoints, read 2026-12-26). Until then a topic, a
	// domain and a partner namespace stored one, and it decided nothing.
	typeEventGridTopic + "/privateEndpointConnections":                 noPrivateTraffic,
	"Microsoft.EventGrid/domains/privateEndpointConnections":           noPrivateTraffic,
	"Microsoft.EventGrid/partnerNamespaces/privateEndpointConnections": noPrivateTraffic,
	typeEventGridNamespace + "/privateEndpointConnections":             noPrivateTraffic,
}

const noPrivateTraffic = "Nimbus carries no private network traffic, so there is no private endpoint to approve or to keep out"

func registerRefusedMessagingChildren(s *Server) {
	for typ, why := range refusedMessagingChildren {
		s.registerHook(typ, Hook{BeforePut: func(*Server, target, map[string]any, map[string]any) *armError {
			return badRequest("%s is not supported: %s.", typ, why)
		}})
	}
}

// messagingNameAction answers the three providers' checkNameAvailability.
func (s *Server) messagingNameAction(t target, body map[string]any) (any, bool) {
	low := strings.ToLower(t.Type)
	if !eq(t.Action, "checkNameAvailability") || !strings.HasPrefix(low, "microsoft.servicebus/") &&
		!strings.HasPrefix(low, "microsoft.eventhub/") && !strings.HasPrefix(low, "microsoft.relay/") {
		return nil, false
	}
	name := str(body["name"])
	if why := badMessagingName(name); why != "" {
		return map[string]any{"nameAvailable": false, "reason": "InvalidName", "message": why}, true
	}
	if s.messagingNamespace(name) != nil {
		return map[string]any{"nameAvailable": false, "reason": "NameInUse",
			"message": "The specified service namespace is invalid. CorrelationId: The namespace name " + name + " is in use."}, true
	}
	return map[string]any{"nameAvailable": true, "reason": "None", "message": ""}, true
}

// The namespace's own firewall, one networkRuleSets/default per namespace that
// azurerm reads straight after a create.

func (s *Server) registerNetworkRuleSet(ns string) {
	s.registerHook(ns+"/networkRuleSets", Hook{CreateStatus: 200, DeleteStatus: 200, SkipSpecDefaults: true,
		BeforePut: func(s *Server, t target, body, _ map[string]any) *armError {
			if !eq(t.Name, "default") {
				return badRequest("A namespace has one network rule set, named default.")
			}
			props := body["properties"].(map[string]any)
			if len(asSlice(props["virtualNetworkRules"])) > 0 {
				return badRequest("virtualNetworkRules are not supported: Nimbus routes nothing, so no caller comes from a subnet.")
			}
			if aerr := pickOne(props, "defaultAction", "Allow", "Deny"); aerr != nil {
				return aerr
			}
			if aerr := pickOne(props, "publicNetworkAccess", "Enabled", "Disabled"); aerr != nil {
				return aerr
			}
			for _, one := range asSlice(props["ipRules"]) {
				m, _ := one.(map[string]any)
				if _, err := parseIPMask(str(m["ipMask"])); err != nil {
					return badRequest("ipRules has %q, which is not an address or a CIDR range.", str(m["ipMask"]))
				}
				if aerr := pickOne(m, "action", "Allow"); aerr != nil {
					return aerr
				}
			}
			return nil
		}})
}

// networkRuleSetDefault is the rule set a namespace has when nobody has
// written one.
func (s *Server) networkRuleSetDefault(t target) (map[string]any, bool) {
	ns, child, _ := strings.Cut(strings.ToLower(t.Type), "/networkrulesets")
	if child != "" || !strings.HasSuffix(strings.ToLower(t.Type), "/networkrulesets") || !isMessagingNamespace(ns) || !eq(t.Name, "default") || !s.store.Exists(t.ParentID) {
		return nil, false
	}
	return map[string]any{"id": t.ID, "name": "default", "type": t.Type, "properties": map[string]any{
		"publicNetworkAccess": "Enabled", "defaultAction": "Allow", "virtualNetworkRules": []any{}, "ipRules": []any{}}}, true
}

// messagingNetworkRefusal is why a caller at an address may not reach a
// namespace, or "".
func (s *Server) messagingNetworkRefusal(ns *core.Resource, remote string) string {
	props := resourceProps(ns)
	if why := networkRefusal(props, remote); why != "" {
		return why
	}
	res, err := s.store.Get(ns.ID + "/networkRuleSets/default")
	if err != nil {
		return ""
	}
	set := resourceProps(res)
	if eq(str(set["publicNetworkAccess"]), "Disabled") {
		return networkRefusal(set, remote)
	}
	if !eq(str(set["defaultAction"]), "Deny") {
		return ""
	}
	if len(asSlice(set["ipRules"])) == 0 {
		return "The namespace's network rule set denies by default and allows no address."
	}
	return networkRefusal(map[string]any{"inboundIpRules": set["ipRules"]}, remote)
}

func resourceProps(res *core.Resource) map[string]any {
	var b struct {
		Properties map[string]any `json:"properties"`
	}
	if res != nil {
		_ = json.Unmarshal(res.Body, &b)
	}
	if b.Properties == nil {
		b.Properties = map[string]any{}
	}
	return b.Properties
}
