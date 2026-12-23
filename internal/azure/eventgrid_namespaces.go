package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// EVENT GRID NAMESPACES: the ARM side. A namespace holds topics whose events
// are pulled from queues (eventgrid_namespace_queue.go, _data.go) or pushed
// (eventgrid_namespace_push.go).
//
// From concepts-event-grid-namespaces.md, subscriber-operations.md,
// namespace-delivery-retry.md and quotas-limits.md (azure-docs commit
// 2fb52f07, read 2026-12-23), and azure-mgmt-eventgrid 10.4.0, whose
// operations accept 200 or 201 for a create, 200 or 202 for an update and
// 200, 202 or 204 for a delete.
//
// Two values azurerm and az read into configuration are the hostnames. The
// HTTP one, `topicsConfiguration.hostname`, carries Nimbus's port, as every
// Azure data plane's address here does, because azure-eventgrid joins it to
// https:// as it is.

const (
	typeEventGridNamespace = "Microsoft.EventGrid/namespaces"
	typeNamespaceTopic     = "Microsoft.EventGrid/namespaces/topics"
	typeNamespaceTopicSub  = "Microsoft.EventGrid/namespaces/topics/eventSubscriptions"
)

func registerEventGridNamespaces(s *Server) {
	s.registerHook(typeEventGridNamespace, Hook{BeforePut: beforeNamespacePut,
		AfterPut:    func(s *Server, t target, _ map[string]any) { s.mqttNamespaceChanged(t) },
		AfterDelete: func(s *Server, t target, _ map[string]any) { s.closeMQTT(t.ID, true); s.keepMQTTPort(t.ID) }})
	registerMQTT(s)
	s.registerHook(typeNamespaceTopic, Hook{BeforePut: beforeNamespaceTopicPut})
	s.registerHook(typeNamespaceTopicSub, Hook{
		BeforePut: beforeNamespaceSubscriptionPut,
		// So that one made again under the same name starts empty.
		AfterDelete: func(s *Server, t target, _ map[string]any) { s.egQueues.remove(t.ID) },
	})
	s.registerHook("Microsoft.EventGrid/namespaces/privateEndpointConnections", Hook{
		BeforePut: func(*Server, target, map[string]any, map[string]any) *armError {
			return badSubscription("Nimbus has no private endpoints, so a namespace's private endpoint connection is refused.")
		}})
}

var namespaceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{1,48}[A-Za-z0-9]$`)

func badNamespaceName(kind, name string) *armError {
	if namespaceName.MatchString(name) {
		return nil
	}
	return badSubscription("%q is not a valid %s name: 3 to 50 letters, digits and hyphens, not starting or ending with a hyphen.", name, kind)
}

func beforeNamespacePut(s *Server, t target, body, existing map[string]any) *armError {
	if aerr := badNamespaceName("namespace", t.Name); aerr != nil {
		return aerr
	}
	loc := topicRegionLabel(body)
	if loc == "-1" {
		return badSubscription("An Event Grid namespace needs a location.")
	}
	// The name is a hostname in its region, so it has one owner there.
	if existing == nil {
		for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeEventGridNamespace) }) {
			var b map[string]any
			_ = json.Unmarshal(r.Body, &b)
			if strings.EqualFold(r.Name, t.Name) && !strings.EqualFold(r.ID, t.ID) && topicRegionLabel(b) == loc {
				return &armError{http.StatusConflict, "Conflict", fmt.Sprintf(
					"The namespace name %s is taken in this region by %s: it is part of the hostname its events are published to.", t.Name, r.ID)}
			}
		}
	}
	sku, _ := body["sku"].(map[string]any)
	if sku == nil {
		sku = map[string]any{}
		body["sku"] = sku
	}
	setDefault(sku, "name", "Standard")
	if !eq(str(sku["name"]), "Standard") {
		return badSubscription("sku.name must be Standard; got %q.", str(sku["name"]))
	}
	setDefault(sku, "capacity", float64(1))
	if c, ok := sku["capacity"].(float64); !ok || c < 1 || c > 40 {
		return badSubscription("sku.capacity must be 1 to 40 throughput units; got %v.", sku["capacity"])
	}
	props := body["properties"].(map[string]any)
	tc, _ := props["topicsConfiguration"].(map[string]any)
	if tc == nil {
		tc = map[string]any{}
		props["topicsConfiguration"] = tc
	}
	if len(asSlice(tc["customDomains"])) > 0 {
		return badSubscription("topicsConfiguration.customDomains is not supported: Azure proves a custom domain with a public DNS record, which Nimbus does not look up.")
	}
	tc["hostname"] = withPort(topicHost(t.Name, body), s.cfg.PublicURL)
	if aerr := pickOne(props, "publicNetworkAccess", "Enabled", "Disabled"); aerr != nil {
		return aerr
	}
	setDefault(props, "isZoneRedundant", false)
	setDefault(props, "minimumTlsVersionAllowed", "1.2")
	if aerr := checkInboundRules(props); aerr != nil {
		return aerr
	}
	carryKeyGenerations(body, existing)
	if aerr := s.checkTopicSpacesConfiguration(t, body); aerr != nil {
		return aerr
	}
	if c, _ := props["topicSpacesConfiguration"].(map[string]any); c != nil && eq(str(c["state"]), "Enabled") {
		return s.openMQTT()
	}
	return nil
}

// carryKeyGenerations keeps regenerated keys across a re-apply.
func carryKeyGenerations(body, existing map[string]any) {
	if g, ok := existing["nimbusKeyGeneration"]; ok {
		body["nimbusKeyGeneration"] = g
	}
}

func checkInboundRules(props map[string]any) *armError {
	for i, raw := range asSlice(props["inboundIpRules"]) {
		m, _ := raw.(map[string]any)
		if _, err := parseIPMask(str(m["ipMask"])); err != nil {
			return badSubscription("inboundIpRules[%d].ipMask %q is not an address or a CIDR range.", i, str(m["ipMask"]))
		}
	}
	return nil
}

func parseIPMask(s string) (netip.Prefix, error) {
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	return netip.ParsePrefix(s)
}

// networkRefusal is why a request may not reach a topic, a domain or a
// namespace: publicNetworkAccess Disabled leaves only private endpoints,
// which Nimbus does not have, and inboundIpRules, when there are any, list
// who may call. "" lets it through. A caller on this machine is 127.0.0.1 or
// ::1, which is what a rule has to name here.
func networkRefusal(props map[string]any, remoteAddr string) string {
	if eq(str(props["publicNetworkAccess"]), "Disabled") {
		return "publicNetworkAccess is Disabled, which leaves only private endpoints, and Nimbus has none."
	}
	rules := asSlice(props["inboundIpRules"])
	if len(rules) == 0 {
		return ""
	}
	ap, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return "the caller's address could not be read, and inboundIpRules are set."
	}
	from := ap.Addr().Unmap()
	for _, raw := range rules {
		m, _ := raw.(map[string]any)
		if p, err := parseIPMask(str(m["ipMask"])); err == nil && p.Contains(from) {
			return ""
		}
	}
	return "the request came from " + from.String() + ", which none of the inboundIpRules allows."
}

func beforeNamespaceTopicPut(s *Server, t target, body, existing map[string]any) *armError {
	if aerr := badNamespaceName("namespace topic", t.Name); aerr != nil {
		return aerr
	}
	props := body["properties"].(map[string]any)
	setDefault(props, "publisherType", "Custom")
	setDefault(props, "inputSchema", "CloudEventSchemaV1_0")
	setDefault(props, "eventRetentionInDays", float64(1))
	if !eq(str(props["publisherType"]), "Custom") {
		return badSubscription("publisherType must be Custom; got %q.", str(props["publisherType"]))
	}
	if !eq(str(props["inputSchema"]), "CloudEventSchemaV1_0") {
		return badSubscription("A namespace topic's inputSchema must be CloudEventSchemaV1_0; got %q.", str(props["inputSchema"]))
	}
	if d, ok := props["eventRetentionInDays"].(float64); !ok || d < 1 || d > 7 || d != float64(int(d)) {
		return badSubscription("eventRetentionInDays must be 1 to 7; got %v.", props["eventRetentionInDays"])
	}
	carryKeyGenerations(body, existing)
	return nil
}

// topicRetention is how long a namespace topic keeps an event.
func (s *Server) topicRetention(topicID string) time.Duration {
	days := 1.0
	if res, err := s.store.Get(topicID); err == nil {
		var b map[string]any
		_ = json.Unmarshal(res.Body, &b)
		p, _ := b["properties"].(map[string]any)
		if d, ok := p["eventRetentionInDays"].(float64); ok && d >= 1 {
			days = d
		}
	}
	return time.Duration(days * 24 * float64(time.Hour))
}

func beforeNamespaceSubscriptionPut(s *Server, t target, body, existing map[string]any) *armError {
	if aerr := badNamespaceName("event subscription", t.Name); aerr != nil {
		return aerr
	}
	props := body["properties"].(map[string]any)
	setDefault(props, "eventDeliverySchema", "CloudEventSchemaV1_0")
	if !eq(str(props["eventDeliverySchema"]), "CloudEventSchemaV1_0") {
		return badSubscription("A namespace topic delivers CloudEventSchemaV1_0 only; got %q.", str(props["eventDeliverySchema"]))
	}
	fc, _ := props["filtersConfiguration"].(map[string]any)
	if _, err := parseAdvancedFilters(asSlice(fc["filters"])); err != nil {
		return badSubscription("filtersConfiguration.%s.", strings.ReplaceAll(err.Error(), "advancedFilters", "filters"))
	}
	if e, ok := props["expirationTimeUtc"].(string); ok && e == "" {
		delete(props, "expirationTimeUtc")
	}
	dc, _ := props["deliveryConfiguration"].(map[string]any)
	if dc == nil {
		return badSubscription("A namespace topic's event subscription needs a deliveryConfiguration, with a deliveryMode of Queue or Push.")
	}
	mode := str(dc["deliveryMode"])
	if had := subscriptionMode(existing); had != "" && !eq(had, mode) {
		return badSubscription("The deliveryMode of an event subscription cannot be changed from %s to %s: delete the subscription and create it again (Nimbus's rule).", had, mode)
	}
	holder := s.identityHolder(t.ID, t.ParentID)
	retention := s.topicRetention(t.ParentID)
	common := func(block map[string]any, label string) *armError {
		setDefault(block, "maxDeliveryCount", float64(10))
		if v, ok := block["maxDeliveryCount"].(float64); !ok || v < 1 || v > 10 {
			return badSubscription("%s.maxDeliveryCount must be 1 to 10; got %v.", label, block["maxDeliveryCount"])
		}
		if raw := str(block["eventTimeToLive"]); raw != "" {
			ttl, err := parseISODuration(raw)
			if err != nil || ttl < time.Minute || ttl > retention {
				return badSubscription("%s.eventTimeToLive must be an ISO 8601 duration from PT1M to the topic's retention of %d day(s); got %q.",
					label, int(retention.Hours()/24), raw)
			}
		} else {
			block["eventTimeToLive"] = "P" + strconv.Itoa(int(retention.Hours()/24)) + "D"
		}
		return s.checkDeadLetter(nil, block["deadLetterDestinationWithResourceIdentity"], holder)
	}
	switch {
	case eq(mode, "Queue"):
		q, _ := dc["queue"].(map[string]any)
		if q == nil {
			q = map[string]any{}
			dc["queue"] = q
		}
		setDefault(q, "receiveLockDurationInSeconds", float64(60))
		if v, ok := q["receiveLockDurationInSeconds"].(float64); !ok || v < 60 || v > 300 {
			return badSubscription("queue.receiveLockDurationInSeconds must be 60 to 300; got %v.", q["receiveLockDurationInSeconds"])
		}
		return common(q, "queue")
	case eq(mode, "Push"):
		p, _ := dc["push"].(map[string]any)
		if p == nil || (p["destination"] == nil && p["deliveryWithResourceIdentity"] == nil) {
			return badSubscription("A Push subscription needs push.destination; Nimbus delivers to %s.", namespaceDestinations.describe())
		}
		if aerr := common(p, "push"); aerr != nil {
			return aerr
		}
		dest, err := s.readDestination(p["destination"], p["deliveryWithResourceIdentity"], "destination", holder)
		if err != nil {
			return badSubscription("deliveryWithResourceIdentity: %s.", err)
		}
		if aerr := s.checkDestination(dest, namespaceDestinations, props); aerr != nil {
			return aerr
		}
		if eq(dest.endpointType, "WebHook") {
			return s.checkWebhook(t, "CloudEventSchemaV1_0", dest.props, t.ParentID)
		}
		return nil
	}
	return badSubscription("deliveryConfiguration.deliveryMode must be Queue or Push; got %q.", mode)
}

func subscriptionMode(body map[string]any) string {
	props, _ := body["properties"].(map[string]any)
	dc, _ := props["deliveryConfiguration"].(map[string]any)
	return str(dc["deliveryMode"])
}

var isoDuration = regexp.MustCompile(`^P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+(?:\.\d+)?)S)?)?$`)

// parseISODuration reads the durations Azure's APIs take. Years and months
// have no fixed length and nothing here is that long, so they are refused.
func parseISODuration(s string) (time.Duration, error) {
	m := isoDuration.FindStringSubmatch(s)
	if m == nil || strings.HasSuffix(s, "T") || s == "P" {
		return 0, fmt.Errorf("%q is not an ISO 8601 duration", s)
	}
	var d time.Duration
	for i, unit := range []time.Duration{7 * 24 * time.Hour, 24 * time.Hour, time.Hour, time.Minute, time.Second} {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.ParseFloat(m[i+1], 64)
		if err != nil || n*float64(unit) > float64(100*365*24*time.Hour) {
			return 0, fmt.Errorf("%q is too long a duration", s)
		}
		d += time.Duration(n * float64(unit))
	}
	return d, nil
}
