package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// PUBLISHING TO A NAMESPACE TOPIC, and what becomes of an event after.
//
// Whoever publishes -- a client over HTTP, a basic event subscription whose
// destination is the topic, the MQTT broker routing a message -- comes through
// publishToNamespaceTopic, which filters the event against every subscription
// and puts it in the queue of a Queue one or hands it to the retry worker for
// a Push one. A subscription hears only what is published while it exists.
//
// Push delivery follows namespace-delivery-retry.md, which is not the basic
// tier's schedule: attempts after 0 s, 10 s, 30 s, 1 min and 5 min, then every
// 5 min, up to maxDeliveryCount (10) or eventTimeToLive; and no retry for 400,
// 401, 403, 404, 413, 414 or a timeout, which its first table lists. (A second
// table on the same page retries 404 and 401 after five minutes. The list is
// followed, since it is the one that says what is dead-lettered.)
//
// A dead-lettered event is one JSON object, the CloudEvent with
// `deadletterProperties` added and the subscription's custom headers as
// `customDeliveryProperties`, secrets left out:
// dead-letter-event-subscriptions-namespace-topics.md, whose example of the
// blob's content this is. (namespace-delivery-retry.md shows an array of
// {deadLetterProperties, event} instead; the page about dead-lettering wins.)
// Its reasons are free text in Microsoft's examples; "Maximum delivery
// attempts was exceeded." is theirs and the rest are Nimbus's.

var namespaceRetrySchedule = []time.Duration{0, 10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute}

var namespaceReasons = map[string]string{
	"MaxDeliveryAttemptsExceeded": "Maximum delivery attempts was exceeded.",
	"TimeToLiveExceeded":          "Event time to live was exceeded.",
	"NonRetriableError":           "Undeliverable due to client error",
	"Rejected":                    "Event was rejected by the client.",
}

// namespaceNoRetry is the page's list of answers a push is not tried again for.
func namespaceNoRetry(o egOutcome) bool {
	switch o.name {
	case "TimedOut", "NotFound", "Unauthorized", "Forbidden", "BadRequest":
		return true
	}
	return o.status == http.StatusRequestURITooLong
}

type namespaceDeadLetter struct {
	Reason                 string
	Attempts               int
	Result                 string
	Published, LastAttempt time.Time
}

// namespaceSubscription is what a topic's subscription asks for.
type namespaceSubscription struct {
	id      string
	queue   bool
	rules   egQueueRules // Queue
	match   egSubscription
	expires *time.Time
}

func (s *Server) readNamespaceSubscription(r *core.Resource) (out namespaceSubscription, block map[string]any) {
	var b map[string]any
	_ = json.Unmarshal(r.Body, &b)
	p, _ := b["properties"].(map[string]any)
	dc, _ := p["deliveryConfiguration"].(map[string]any)
	out.id = r.ID
	out.queue = eq(str(dc["deliveryMode"]), "Queue")
	if out.queue {
		block, _ = dc["queue"].(map[string]any)
	} else {
		block, _ = dc["push"].(map[string]any)
	}
	out.rules = egQueueRules{lock: time.Minute, maxCount: 10, ttl: s.topicRetention(r.ParentID)}
	if v, ok := block["receiveLockDurationInSeconds"].(float64); ok {
		out.rules.lock = time.Duration(v) * time.Second
	}
	if v, ok := block["maxDeliveryCount"].(float64); ok {
		out.rules.maxCount = int(v)
	}
	if ttl, err := parseISODuration(str(block["eventTimeToLive"])); err == nil && ttl < out.rules.ttl {
		out.rules.ttl = ttl
	}
	fc, _ := p["filtersConfiguration"].(map[string]any)
	for _, t := range asSlice(fc["includedEventTypes"]) {
		out.match.types = append(out.match.types, str(t))
	}
	out.match.filters, _ = parseAdvancedFilters(asSlice(fc["filters"]))
	if at, err := time.Parse(time.RFC3339, str(p["expirationTimeUtc"])); err == nil {
		out.match.expires = &at
	}
	return out, block
}

// parseNamespacePush is a push subscription as the retry worker sees it.
func (s *Server) parseNamespacePush(r *core.Resource) (egSubscription, bool) {
	ns, block := s.readNamespaceSubscription(r)
	sub := ns.match
	sub.id, sub.name, sub.schema, sub.namespaced = r.ID, r.Name, "CloudEventSchemaV1_0", true
	sub.maxAttempts, sub.eventTTL = ns.rules.maxCount, ns.rules.ttl
	holder := s.identityHolder(r.ID, r.ParentID)
	if ns.queue || !s.fillDestination(&sub, block, holder, r.Secrets) {
		return egSubscription{}, false
	}
	s.fillDeadLetter(&sub, nil, block["deadLetterDestinationWithResourceIdentity"], holder)
	return sub, true
}

func (s *Server) namespaceTopicSubscriptions(topicID string) []*core.Resource {
	return s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeNamespaceTopicSub) && strings.EqualFold(r.ParentID, topicID)
	})
}

// publishToNamespaceTopic gives CloudEvents to a topic's subscriptions.
func (s *Server) publishToNamespaceTopic(topicID string, events []map[string]any, now time.Time) {
	var raws []egPublished
	for _, ev := range events {
		raw, _ := json.Marshal(ev)
		raws = append(raws, egPublished{raw, str(ev["type"])})
	}
	for _, r := range s.namespaceTopicSubscriptions(topicID) {
		sub, _ := s.readNamespaceSubscription(r)
		var hears []egPublished
		for i, e := range raws {
			if sub.match.matches(e.eventType, str(events[i]["subject"]), now) && passesAdvancedFilters(sub.match.filters, true, e.event) {
				hears = append(hears, e)
			}
		}
		if sub.queue {
			s.egQueues.add(r.ID, hears, now)
			continue
		}
		for _, e := range hears {
			s.egRetry.add(&egPending{Sub: r.ID, Event: e.event, EventType: e.eventType, Published: now, Next: now})
		}
	}
}

// toNamespaceTopic is a basic subscription's delivery to a namespace topic.
func (s *Server) toNamespaceTopic(sub egSubscription, p *egPending) egOutcome {
	res, err := s.store.Get(sub.resource)
	if err != nil || !eq(res.Type, typeNamespaceTopic) {
		s.egNote(sub, 404, p.EventType+" not delivered: namespace topic "+sub.resource+" does not exist")
		return egOutcome{retry: true, name: "NotFound"}
	}
	var ev map[string]any
	if json.Unmarshal(p.Event, &ev) != nil || str(ev["specversion"]) != "1.0" {
		s.egNote(sub, 400, p.EventType+" not delivered to namespace topic "+res.Name+": it is not a CloudEvent")
		return egOutcome{name: "BadRequest"}
	}
	s.publishToNamespaceTopic(res.ID, []map[string]any{ev}, time.Now())
	s.egNote(sub, 200, "delivered "+p.EventType+" to namespace topic "+res.Name)
	return egOutcome{ok: true}
}

// endQueued dead-letters or drops what left a queue unacknowledged.
func (s *Server) endQueued(subID string, ended []egEnded) {
	if len(ended) == 0 {
		return
	}
	res, err := s.store.Get(subID)
	if err != nil {
		return
	}
	_, block := s.readNamespaceSubscription(res)
	sub := egSubscription{id: res.ID, name: res.Name, namespaced: true}
	s.fillDeadLetter(&sub, nil, block["deadLetterDestinationWithResourceIdentity"], s.identityHolder(res.ID, res.ParentID))
	for _, e := range ended {
		if sub.dlAccount == "" {
			s.egNote(sub, 410, fmt.Sprintf("%s dropped after %d deliveries: %s The subscription has no dead-letter destination",
				e.ev.EventType, e.ev.Count, namespaceReasons[e.reason]))
			continue
		}
		s.writeNamespaceDeadLetter(sub, e.ev.Event, namespaceDeadLetter{
			Reason: namespaceReasons[e.reason], Attempts: e.ev.Count, Result: e.result, Published: e.ev.Published, LastAttempt: e.at,
		}, time.Now())
	}
}

func (s *Server) writeNamespaceDeadLetter(sub egSubscription, event json.RawMessage, d namespaceDeadLetter, now time.Time) {
	var ev map[string]any
	_ = json.Unmarshal(event, &ev)
	props := map[string]any{
		"deadletterreason": d.Reason, "deliveryattempts": d.Attempts, "deliveryresult": d.Result,
		"publishutc": d.Published.UTC().Format(time.RFC3339Nano),
	}
	if !d.LastAttempt.IsZero() {
		props["deliveryattemptutc"] = d.LastAttempt.UTC().Format(time.RFC3339Nano)
	}
	custom := map[string]any{}
	for _, h := range sub.headersFor(event) {
		if !h.secret {
			custom[strings.ToLower(h.name)] = h.value
		}
	}
	if len(custom) > 0 {
		ev["customDeliveryProperties"] = custom
	}
	ev["deadletterProperties"] = props
	raw, _ := json.Marshal(ev)
	s.writeDeadLetter(sub, str(ev["type"]), d.Reason, raw, now)
}

// sweepNamespaceQueues ends events whose time ran out with nobody receiving.
func (s *Server) sweepNamespaceQueues(now time.Time) {
	for _, id := range s.egQueues.ids() {
		res, err := s.store.Get(id)
		if err != nil {
			continue
		}
		sub, _ := s.readNamespaceSubscription(res)
		s.endQueued(id, s.egQueues.sweep(id, sub.rules, now))
	}
}
