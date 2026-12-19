package azure

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// EVENT GRID DOMAINS: one publishing endpoint for many topics.
//
// From event-domains.md and how-to-event-domains.md (MicrosoftDocs/azure-
// docs, read 2026-12-18), and what az 2.90.0 and azurerm 4.81.0 send
// (measured the same day):
//
//   - A domain is published to "the same way you would for a custom topic",
//     at an endpoint of the same shape and with the same keys, SAS tokens
//     and disableLocalAuth -- so the handler is the topic's
//     (eventgrid_topics.go). "The only difference is that you must specify
//     the topic": the event's `topic` in the Event Grid schema, its
//     `source` in CloudEvents, the mapped `topic` field in a custom schema.
//     There is no broadcast.
//   - A subscription is on a DOMAIN TOPIC (`domains/{d}/topics/{t}`), or on
//     the DOMAIN itself, which "receives all events sent to the event
//     domain, regardless of which topic the events are sent to". Each is
//     reachable two ways: scoped (`.../providers/Microsoft.EventGrid/
//     eventSubscriptions/{n}`, what azurerm and `az eventgrid
//     event-subscription create --source-resource-id` send) and as a child
//     (`domains/{d}/eventSubscriptions/{n}`, `domains/{d}/topics/{t}/
//     eventSubscriptions/{n}`, what `az eventgrid domain [topic]
//     event-subscription create` sends).
//   - "A domain topic is an auto-managed resource": a subscription on one
//     that does not exist creates it, and "When the last subscription to a
//     domain topic is deleted, the domain topic is also deleted, regardless
//     of whether the domain topic was manually created or auto-created" --
//     the domain's autoCreateTopicWithFirstSubscription and
//     autoDeleteTopicWithLastSubscription, both true unless set false.
//     With creation off, a subscription on a missing topic is the ordinary
//     ParentResourceNotFound.
//
// Three readings are Nimbus's, as no page read gives them: a delivered
// Event Grid event's `topic` is the domain topic's full ARM id, as a custom
// topic's is its id; a CloudEvent's `source` is delivered as published; and
// an event for a domain topic that does not exist reaches the domain-scope
// subscriptions and creates nothing.

const (
	domainTopicType             = "Microsoft.EventGrid.Domains"
	typeEventGridDomainSub      = "Microsoft.EventGrid/domains/eventSubscriptions"
	typeEventGridDomainTopicSub = "Microsoft.EventGrid/domains/topics/eventSubscriptions"
)

// domainOf is the domain a domain or domain-topic id belongs to, or "".
func domainOf(id string) string {
	segs := strings.Split(strings.Trim(id, "/"), "/")
	for i := len(segs) - 3; i >= 0; i-- {
		if eq(segs[i], "Microsoft.EventGrid") && eq(segs[i+1], "domains") && i > 0 && eq(segs[i-1], "providers") {
			return "/" + strings.Join(segs[:i+3], "/")
		}
	}
	return ""
}

// isDomainTopicID reports whether id is exactly a domain topic.
func isDomainTopicID(id string) bool {
	d := domainOf(id)
	if d == "" {
		return false
	}
	rest := strings.Split(strings.Trim(id[len(d):], "/"), "/")
	return len(rest) == 2 && eq(rest[0], "topics") && rest[1] != ""
}

func isDomainID(id string) bool {
	d := domainOf(id)
	return d != "" && len(strings.Trim(id[len(d):], "/")) == 0
}

// domainTopicID turns the topic an event names into that domain topic's
// id, in the casing it was created with when it exists. nil for "" -- a
// custom topic, where events name no domain topic.
func (s *Server) domainTopicID(domainID string) func(string) (string, error) {
	if domainID == "" {
		return nil
	}
	return func(name string) (string, error) {
		if name == "" {
			return "", fmt.Errorf("an event published to a domain must name its domain topic: in topic for the Event Grid schema, in source for CloudEvents, or in the field the domain's inputSchemaMapping maps to topic")
		}
		if strings.ContainsAny(name, "/?#") {
			return "", fmt.Errorf("the domain topic an event names is a topic NAME, not a path; got topic %q", name)
		}
		id := domainID + "/topics/" + name
		if res, err := s.store.Get(id); err == nil {
			id = res.ID
		}
		return id, nil
	}
}

// domainFlag reads one of a domain's two auto-management flags; absent is
// true, the default azurerm and az both show.
func (s *Server) domainFlag(domainID, flag string) (bool, bool) {
	res, err := s.store.Get(domainID)
	if err != nil {
		return false, false
	}
	var b map[string]any
	_ = json.Unmarshal(res.Body, &b)
	props, _ := b["properties"].(map[string]any)
	v, set := props[flag].(bool)
	return !set || v, true
}

// subscriptionDomainTopic is the domain topic a subscription is on, or "".
func subscriptionDomainTopic(t target) string {
	switch {
	case eq(t.Type, typeEventGridDomainTopicSub):
		return t.ParentID
	case eq(t.Type, typeEventGridSubscription):
		low := strings.ToLower(t.ID)
		if i := strings.Index(low, eventGridScopedSubscriptionSeg); i > 0 && isDomainTopicID(t.ID[:i]) {
			return t.ID[:i]
		}
	}
	return ""
}

// autoCreatesDomainTopic reports whether a PUT of this subscription will
// create the missing domain topic it is on, so the generic parent check
// must let it through.
func (s *Server) autoCreatesDomainTopic(t target) bool {
	tp := subscriptionDomainTopic(t)
	if tp == "" || s.store.Exists(tp) {
		return false
	}
	on, ok := s.domainFlag(domainOf(tp), "autoCreateTopicWithFirstSubscription")
	return ok && on
}

// ensureDomainTopic creates the domain topic a subscription was just put
// on, if it is missing. Bookkeeping, like a mirror: it raises no resource
// event, as no client asked for it.
func (s *Server) ensureDomainTopic(t target) {
	tp := subscriptionDomainTopic(t)
	if tp == "" || s.store.Exists(tp) {
		return
	}
	name := tp[strings.LastIndex(tp, "/")+1:]
	id := domainOf(tp) + "/topics/" + name
	body, _ := json.Marshal(map[string]any{"id": id, "name": name, "type": typeEventGridDomainTopic,
		"properties": map[string]any{"provisioningState": "Succeeded"}})
	s.store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeEventGridDomainTopic, Name: name,
		ParentID: domainOf(tp), Backing: "state", Body: body})
}

// retireDomainTopic deletes a domain topic whose last subscription has just
// gone, when its domain says to.
func (s *Server) retireDomainTopic(t target) {
	tp := subscriptionDomainTopic(t)
	if tp == "" || !s.store.Exists(tp) {
		return
	}
	if on, ok := s.domainFlag(domainOf(tp), "autoDeleteTopicWithLastSubscription"); !ok || !on {
		return
	}
	if len(s.store.List(func(r *core.Resource) bool { return subscribesTo(r, tp) })) > 0 {
		return
	}
	_, _ = s.store.Delete(tp)
}

// subscribesTo reports whether r is a subscription on source, by either
// path.
func subscribesTo(r *core.Resource, source string) bool {
	switch {
	case eq(r.Type, typeEventGridSubscription):
		return strings.HasPrefix(strings.ToLower(r.ID), strings.ToLower(source)+eventGridScopedSubscriptionSeg)
	case eq(r.Type, typeEventGridTopicSub), eq(r.Type, typeEventGridDomainSub), eq(r.Type, typeEventGridDomainTopicSub):
		return strings.EqualFold(r.ParentID, source)
	}
	return false
}
