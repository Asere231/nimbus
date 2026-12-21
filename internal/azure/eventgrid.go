package azure

import (
	"fmt"
	"net/http"
	"strings"
)

// Event Grid topics and domains: the ARM resources. Their endpoint and
// access keys are what a configuration passes along -- spec-only, the
// endpoint was never filled and listKeys was the generic empty answer, so
// the NovaBank function app's EVENTGRID_TOPIC_ENDPOINT came out as an
// empty string while the apply reported success. Publishing to the endpoint
// is eventgrid_topics.go; a domain's own rules are eventgrid_domains.go.

const (
	typeEventGridTopic       = "Microsoft.EventGrid/topics"
	typeEventGridDomain      = "Microsoft.EventGrid/domains"
	typeEventGridDomainTopic = "Microsoft.EventGrid/domains/topics"
)

// isPublisherType is a resource with an endpoint events are POSTed to.
func isPublisherType(typ string) bool {
	return eq(typ, typeEventGridTopic) || eq(typ, typeEventGridDomain)
}

func registerEventGridHooks(s *Server) {
	// azure-mgmt-eventgrid (inside az 2.90.0) accepts ONLY 201 from these
	// PUTs, and az sends the same PUT to update one, so a 200 made a second
	// `az eventgrid topic create` (and domain, domain topic, partner
	// namespace) fail with "Operation returned an invalid status 'OK'"
	// (measured 2026-12-18). A partner registration's create accepts only
	// 200 or 202, so its 201 failed the FIRST create the same way.
	s.registerHook(typeEventGridTopic, Hook{BeforePut: beforeEventGridPublisherPut, UpdateStatus: http.StatusCreated})
	s.registerHook(typeEventGridDomain, Hook{BeforePut: beforeEventGridPublisherPut, UpdateStatus: http.StatusCreated})
	s.registerHook(typeEventGridDomainTopic, Hook{UpdateStatus: http.StatusCreated})
	s.registerHook("Microsoft.EventGrid/partnerNamespaces", Hook{UpdateStatus: http.StatusCreated})
	s.registerHook(typeEventGridNamespace, Hook{BeforePut: refuseEventGridNamespace})
	s.registerHook("Microsoft.EventGrid/partnerRegistrations", Hook{CreateStatus: http.StatusOK})
}

func beforeEventGridPublisherPut(s *Server, t target, body, existing map[string]any) *armError {
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		body["properties"] = props
	}
	// Derived from the name and region, so a read never disagrees with the
	// one before it. Carries our port, as every Azure data plane here does.
	props["endpoint"] = "https://" + strings.ToLower(t.Name) + "." + topicRegionLabel(body) + "." + s.eventGridSuffix() + "/api/events"
	// A regenerated key outlives a re-apply.
	if g, ok := existing["nimbusKeyGeneration"]; ok {
		body["nimbusKeyGeneration"] = g
	}
	return nil
}

// An Event Grid NAMESPACE is refused by name (2026-12-20). It is a different
// service from the topics and domains above: MQTT clients, pull delivery
// over its own data-plane API, topic spaces, permission bindings, CA
// certificates. Until now a PUT was stored as a plain resource and answered
// 201, so an apply succeeded for something that could deliver nothing --
// the accepted-and-inert shape. The status and code are Nimbus's choice;
// what it needs is recorded with the rest of Event Grid's split-out work.
const typeEventGridNamespace = "Microsoft.EventGrid/namespaces"

func refuseEventGridNamespace(s *Server, t target, body, existing map[string]any) *armError {
	return &armError{400, "NamespaceNotSupported",
		fmt.Sprintf("Nimbus does not emulate Event Grid namespaces (%s): their MQTT broker, pull delivery and "+
			"namespace topics are not served. Event Grid topics, domains and system topics are (Nimbus's wording).", t.Name)}
}
