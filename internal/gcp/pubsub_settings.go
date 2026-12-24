package gcp

import (
	"net/http"
	"strings"
	"time"
)

// What a topic, a subscription and a push configuration may say
// (docs.cloud.google.com/pubsub/docs/reference/rest/v1, read 2026-12-24). A
// setting Nimbus cannot honour is refused by name.

const (
	minRetained = 10 * time.Minute
	maxRetained = 31 * day
)

func durationIn(body map[string]any, field string, low, high time.Duration) *apiError {
	if str(body[field]) == "" {
		return nil
	}
	if d, ok := secondsOf(body[field]); !ok || d < low || d > high {
		return badRequest("Invalid %s %q: it is %.0fs to %.0fs", field, str(body[field]), low.Seconds(), high.Seconds())
	}
	return nil
}

func refuseSettings(body map[string]any, what string, fields ...string) *apiError {
	for _, field := range fields {
		switch v := body[field].(type) {
		case nil:
			continue
		case []any:
			if len(v) == 0 {
				continue
			}
		case map[string]any:
			if len(v) == 0 {
				continue
			}
		}
		return badRequest("Nimbus does not serve %s on a %s", field, what)
	}
	return nil
}

func (s *Server) settleTopic(body map[string]any) *apiError {
	if aerr := refuseSettings(body, "topic", "schemaSettings", "ingestionDataSourceSettings", "messageTransforms"); aerr != nil {
		return aerr
	}
	if aerr := durationIn(body, "messageRetentionDuration", minRetained, maxRetained); aerr != nil {
		return aerr
	}
	body["state"] = "ACTIVE"
	if key := str(body["kmsKeyName"]); key != "" {
		if _, aerr := s.sealingVersion(key, "", pubsubAgent()); aerr != nil {
			return aerr
		}
	}
	return nil
}

// settleSubscription fills in the defaults a client reads back and refuses
// what Pub/Sub refuses.
func settleSubscription(body map[string]any) *apiError {
	if aerr := refuseSettings(body, "subscription", "bigqueryConfig", "cloudStorageConfig", "bigtableConfig", "messageTransforms"); aerr != nil {
		return aerr
	}
	deadline := decimalOf(body["ackDeadlineSeconds"])
	if deadline == 0 {
		deadline = defaultAckDeadline
	}
	if deadline < 10 || deadline > 600 {
		return badRequest("ackDeadlineSeconds is 10 to 600, and not %d", deadline)
	}
	body["ackDeadlineSeconds"] = deadline
	if str(body["messageRetentionDuration"]) == "" {
		body["messageRetentionDuration"] = "604800s"
	}
	if aerr := durationIn(body, "messageRetentionDuration", minRetained, maxRetained); aerr != nil {
		return aerr
	}
	if _, ok := body["expirationPolicy"]; !ok {
		body["expirationPolicy"] = map[string]any{"ttl": "2678400s"}
	}
	if ttl := str(mapOf(body["expirationPolicy"])["ttl"]); ttl != "" {
		d, ok := secondsOf(ttl)
		kept, _ := secondsOf(body["messageRetentionDuration"])
		if !ok || d < day || d < kept {
			return badRequest("Invalid expirationPolicy.ttl %q: it is at least a day, and at least the messageRetentionDuration", ttl)
		}
	}
	if retry := mapOf(body["retryPolicy"]); retry != nil {
		for _, field := range []string{"minimumBackoff", "maximumBackoff"} {
			if aerr := durationIn(retry, field, 0, 600*time.Second); aerr != nil {
				return aerr
			}
		}
		if p := policyOf(body); p.minBackoff > p.maxBackoff {
			return badRequest("The minimumBackoff of a retry policy is not more than its maximumBackoff")
		}
	}
	if dead := mapOf(body["deadLetterPolicy"]); dead != nil {
		n := decimalOf(dead["maxDeliveryAttempts"])
		if n == 0 {
			n = 5
		}
		if n < 5 || n > 100 {
			return badRequest("maxDeliveryAttempts is 5 to 100, and not %d", n)
		}
		dead["maxDeliveryAttempts"] = n
	}
	if _, why := parseMessageFilter(str(body["filter"])); str(body["filter"]) != "" && why != "" {
		return badRequest("Invalid filter %q: %s", str(body["filter"]), why)
	}
	body["state"] = "ACTIVE"
	return nil
}

// policyOf reads a subscription's settings.
func policyOf(body map[string]any) leasePolicy {
	p := leasePolicy{
		deadline: time.Duration(decimalOf(body["ackDeadlineSeconds"])) * time.Second,
		ordered:  body["enableMessageOrdering"] == true, retainAcked: body["retainAckedMessages"] == true,
		exactlyOnce: body["enableExactlyOnceDelivery"] == true,
	}
	if p.deadline <= 0 {
		p.deadline = defaultAckDeadline * time.Second
	}
	p.retention, _ = secondsOf(body["messageRetentionDuration"])
	if retry := mapOf(body["retryPolicy"]); retry != nil {
		p.minBackoff, p.maxBackoff = 10*time.Second, 600*time.Second
		if d, ok := secondsOf(retry["minimumBackoff"]); ok {
			p.minBackoff = d
		}
		if d, ok := secondsOf(retry["maximumBackoff"]); ok {
			p.maxBackoff = d
		}
	}
	return p
}

// mayPushAs checks a push configuration: a subscription may name a service
// account only for somebody who may act as it.
func (s *Server) mayPushAs(r *http.Request, cfg map[string]any) *apiError {
	endpoint := str(cfg["pushEndpoint"])
	if endpoint != "" && !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		return badRequest("Invalid push endpoint given (endpoint=%s).", endpoint)
	}
	if cfg["noWrapper"] != nil && cfg["pubsubWrapper"] != nil {
		return badRequest("A push configuration has a pubsubWrapper or a noWrapper, and not both")
	}
	token := mapOf(cfg["oidcToken"])
	if token == nil {
		return nil
	}
	email := str(token["serviceAccountEmail"])
	if !strings.Contains(email, "@") {
		return badRequest("An oidcToken needs a serviceAccountEmail")
	}
	return s.mayAlso(r, "iam.serviceAccounts.actAs", email)
}

// mayDeadLetterTo checks the topic of a dead-letter policy.
func (s *Server) mayDeadLetterTo(r *http.Request, body map[string]any) *apiError {
	topic := str(mapOf(body["deadLetterPolicy"])["deadLetterTopic"])
	if mapOf(body["deadLetterPolicy"]) == nil {
		return nil
	}
	if !s.store.Exists(topic) {
		return notFound("Resource not found (resource=%s).", lastSegment(topic))
	}
	return s.mayAlso(r, "pubsub.topics.publish", lastSegment(topic))
}
