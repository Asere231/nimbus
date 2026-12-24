package gcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/Asere231/nimbus/internal/core"
)

// The verbs: publish, pull, acknowledge and what goes with them.

func (s *Server) pubsubVerb(w http.ResponseWriter, r *http.Request, collection, name, verb string) *apiError {
	body, aerr := s.loadPubSub(collection, name)
	if aerr != nil {
		return aerr
	}
	var req map[string]any
	if err := readJSON(r, &req); err != nil {
		return badRequest("%v", err)
	}
	id := s.pubsubID(collection, name)
	done := func(aerr *apiError) *apiError {
		if aerr == nil {
			writeJSON(w, http.StatusOK, map[string]any{})
		}
		return aerr
	}

	switch verb {
	case "getIamPolicy", "setIamPolicy", "testIamPermissions":
		// The body was read above; hand it on.
		raw, _ := json.Marshal(req)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		aerr, _ := s.serveIAMVerb(w, r, resourcePolicyPlace(id), name, verb)
		return aerr
	}
	switch collection + ":" + verb {
	case "topics:publish":
		return s.publish(w, id, body, req)
	case "subscriptions:pull":
		return s.pull(w, id, body, req)
	case "subscriptions:acknowledge":
		return done(s.acknowledge(id, body, req))
	case "subscriptions:modifyAckDeadline":
		return done(s.moveDeadline(id, body, req))
	case "subscriptions:modifyPushConfig":
		return done(s.modifyPushConfig(r, id, req))
	case "subscriptions:seek":
		return done(s.seek(r, id, body, req))
	case "subscriptions:detach":
		return done(s.detach(id))
	}
	// Refused with the construct named, rather than silently doing nothing.
	return notFound("Nimbus does not emulate the Pub/Sub %s verb on %s", verb, collection)
}

// Limits of a message (docs.cloud.google.com/pubsub/quotas, read 2026-12-24).
const (
	maxMessageBytes = 10_000_000
	maxAttributes   = 100
	maxAttributeKey = 256
	maxAttribute    = 1024
	maxOrderingKey  = 1024
	maxPerPublish   = 1000
)

// readMessage is one message of a publish request.
func readMessage(raw any) (message, *apiError) {
	var msg message
	sent := mapOf(raw)
	if sent == nil {
		return msg, badRequest("a message must be an object")
	}
	// The payload is base64 on the wire and is stored exactly as it arrived.
	// Nothing re-encodes it, for the reason DynamoDB's numbers taught: a round
	// trip through a different representation is where values change silently.
	msg.Data, msg.OrderingKey = str(sent["data"]), str(sent["orderingKey"])
	data, err := decodeData(msg.Data)
	switch {
	case err != nil:
		return msg, badRequest("Invalid value at 'messages.data': it is not base64")
	case len(data) > maxMessageBytes:
		return msg, badRequest("A message holds at most %d bytes of data", maxMessageBytes)
	case len(msg.OrderingKey) > maxOrderingKey:
		return msg, badRequest("An ordering key has at most %d bytes", maxOrderingKey)
	}
	attributes := mapOf(sent["attributes"])
	if msg.Data == "" && len(attributes) == 0 {
		return msg, badRequest("Some messages in the call to publish are empty. Each message must have either non-empty data, or at least one attribute.")
	}
	if len(attributes) > maxAttributes {
		return msg, badRequest("A message has at most %d attributes", maxAttributes)
	}
	for k, v := range attributes {
		value, ok := v.(string)
		if !ok || k == "" || len(k) > maxAttributeKey || len(value) > maxAttribute {
			return msg, badRequest("The attribute %q is not a string of at most %d bytes under a key of 1 to %d", k, maxAttribute, maxAttributeKey)
		}
	}
	msg.Attributes = stringMap(sent["attributes"])
	return msg, nil
}

func decodeData(s string) ([]byte, error) {
	if data, err := base64.StdEncoding.DecodeString(s); err == nil {
		return data, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

// publish accepts messages and fans them out to every subscription of the
// topic. A topic with no subscriptions accepts and discards, exactly as
// Pub/Sub does -- there is nowhere for the message to go.
func (s *Server) publish(w http.ResponseWriter, topic string, body, req map[string]any) *apiError {
	raw, _ := req["messages"].([]any)
	if len(raw) == 0 || len(raw) > maxPerPublish {
		return badRequest("A publish request has 1 to %d messages", maxPerPublish)
	}
	// All of them are read before any is published.
	msgs := make([]message, 0, len(raw))
	for _, item := range raw {
		msg, aerr := readMessage(item)
		if aerr != nil {
			return aerr
		}
		if len(msgs) > 0 && msg.OrderingKey != msgs[0].OrderingKey {
			return badRequest("All messages in a publish request must have the same ordering key")
		}
		msgs = append(msgs, msg)
	}
	if aerr := s.topicKeyWorks(body, "useToEncrypt"); aerr != nil {
		return aerr
	}
	ids := make([]string, 0, len(msgs))
	for _, msg := range msgs {
		ids = append(ids, s.fanOut(topic, msg, ""))
	}
	writeJSON(w, http.StatusOK, map[string]any{"messageIds": ids})
	return nil
}

// fanOut gives every subscription of a topic its own copy of a message, but
// for the one named, and answers the message's id.
func (s *Server) fanOut(topic string, msg message, except string) string {
	// One at a time, so that every subscription gets the messages in the
	// order of their numbers, which a seek relies on.
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	if msg.ID == "" {
		msg.ID = s.messages.nextID("msg")
	}
	msg.PublishTime = timestamp()
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.ID == topic || r.Type == TypeSnapshot || r.Type == TypeSubscription
	}) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) != nil {
			continue
		}
		switch {
		case res.Type == TypeTopic:
			if str(body["messageRetentionDuration"]) != "" {
				s.messages.publish(topic, msg)
			}
		case str(body["topic"]) != topic || res.ID == except || body["detached"] == true || !filterOf(body).matches(msg.Attributes):
		default:
			s.messages.publish(res.ID, msg)
			if pushEndpoint(body) != "" {
				s.wakePusher(res.ID)
			}
		}
	}
	return msg.ID
}

// pushEndpoint reads a subscription's push URL, tolerating the explicit
// null the provider sends for a pull subscription.
func pushEndpoint(body map[string]any) string {
	return str(mapOf(body["pushConfig"])["pushEndpoint"])
}

func detachedError(sub string) *apiError {
	return errorf(http.StatusBadRequest, "failedPrecondition", "FAILED_PRECONDITION", "The subscription %s is detached from its topic", lastSegment(sub))
}

func (s *Server) pull(w http.ResponseWriter, sub string, body, req map[string]any) *apiError {
	max := decimalOf(req["maxMessages"])
	if max <= 0 {
		return badRequest("The value for max_messages must be greater than 0")
	}
	if body["detached"] == true {
		return detachedError(sub)
	}
	if aerr := s.topicKeyWorks(s.topicBody(body), "useToDecrypt"); aerr != nil {
		return aerr
	}
	received := []any{}
	for _, q := range s.lease(sub, body, int(min(max, maxQueued)), false) {
		one := map[string]any{"ackId": q.ackID, "message": q.msg}
		if mapOf(body["deadLetterPolicy"]) != nil {
			one["deliveryAttempt"] = q.deliveries
		}
		received = append(received, one)
	}
	// Always present, even when empty: a client reads the field before
	// checking it, which is the lesson DynamoDB's UnprocessedItems taught.
	writeJSON(w, http.StatusOK, map[string]any{"receivedMessages": received})
	return nil
}

func (s *Server) topicBody(sub map[string]any) map[string]any {
	body, _ := s.loadPubSub("topics", lastSegment(str(sub["topic"])))
	return body
}

// staleAckID is what exactly-once delivery answers for an ack id that has run
// out (docs.cloud.google.com/pubsub/docs/exactly-once-delivery, read
// 2026-12-24). Without it the same request is OK.
func staleAckID() *apiError {
	return badRequest("Some acknowledgement ids in the request were invalid. This could be because the acknowledgement ids have expired or the acknowledgement ids were malformed.")
}

func ackIDs(req map[string]any) ([]string, *apiError) {
	ids := stringList(req["ackIds"])
	if len(ids) == 0 {
		return nil, badRequest("No ack ids specified.")
	}
	return ids, nil
}

func (s *Server) acknowledge(sub string, body, req map[string]any) *apiError {
	ids, aerr := ackIDs(req)
	if aerr != nil {
		return aerr
	}
	if p := policyOf(body); s.messages.ack(sub, ids, p) && p.exactlyOnce {
		return staleAckID()
	}
	return nil
}

func (s *Server) moveDeadline(sub string, body, req map[string]any) *apiError {
	ids, aerr := ackIDs(req)
	if aerr != nil {
		return aerr
	}
	seconds := decimalOf(req["ackDeadlineSeconds"])
	if seconds < 0 || seconds > 600 {
		return badRequest("ackDeadlineSeconds is 0 to 600, and not %d", seconds)
	}
	if p := policyOf(body); s.messages.modifyAckDeadline(sub, ids, int(seconds), p) && p.exactlyOnce {
		return staleAckID()
	}
	return nil
}

func (s *Server) modifyPushConfig(r *http.Request, sub string, req map[string]any) *apiError {
	cfg := mapOf(req["pushConfig"])
	if aerr := s.mayPushAs(r, cfg); aerr != nil {
		return aerr
	}
	if aerr := s.updateSubscription(sub, func(body map[string]any) { body["pushConfig"] = cfg }); aerr != nil {
		return aerr
	}
	s.wakePusher(sub)
	return nil
}

// lease is a pull with the subscription's dead-letter policy applied.
//
// After maxDeliveryAttempts attempts a message is FORWARDED to the dead-letter
// topic, so the count is attempts already made and the message LEAVES this
// subscription: one that was both dead-lettered and still pending would be
// delivered twice over.
func (s *Server) lease(sub string, body map[string]any, max int, push bool) []queued {
	p := policyOf(body)
	leased := s.messages.pull(sub, max, p, push)
	policy := mapOf(body["deadLetterPolicy"])
	target := str(policy["deadLetterTopic"])
	if target == "" {
		return leased
	}
	attempts := decimalOf(policy["maxDeliveryAttempts"])
	kept := make([]queued, 0, len(leased))
	for _, q := range leased {
		// With nowhere to forward it to it is kept: dropping the message is
		// the one outcome a dead-letter policy exists to prevent.
		if int64(q.deliveries) > attempts && s.forwardToDeadLetter(sub, body, target, q) {
			s.messages.ack(sub, []string{q.ackID}, p)
			continue
		}
		kept = append(kept, q)
	}
	return kept
}

// forwardToDeadLetter publishes a message to the dead-letter topic,
// reporting whether it got there.
//
// The topic has to EXIST: a publish to a name nothing created would
// silently drop the message, which is the opposite of the point. The
// failure is published to the bus rather than swallowed, because an
// unreachable dead-letter topic is a configuration error somebody needs
// to see and no client is asking a question it could be the answer to.
func (s *Server) forwardToDeadLetter(sub string, body map[string]any, target string, q queued) bool {
	why := ""
	if !s.store.Exists(target) {
		why = "the topic does not exist"
	} else if !s.agentCan("pubsub.topics.publish", target) || !s.agentCan("pubsub.subscriptions.consume", sub) {
		why = pubsubAgent() + " may not publish to it, or may not acknowledge on the subscription"
	}
	if why != "" {
		s.bus.Publish(core.Event{
			Kind: "request", Action: "call", Cloud: "gcp", Status: http.StatusNotFound,
			Note: "a message of " + sub + " used up its delivery attempts and was kept: " + target + " cannot take it, because " + why,
		})
		return false
	}
	msg := q.msg
	msg.Attributes = map[string]string{
		"CloudPubSubDeadLetterSourceDeliveryCount":       strconv.Itoa(q.deliveries - 1),
		"CloudPubSubDeadLetterSourceSubscription":        lastSegment(sub),
		"CloudPubSubDeadLetterSourceSubscriptionProject": s.cfg.ProjectID,
		"CloudPubSubDeadLetterSourceTopicPublishTime":    q.msg.PublishTime,
	}
	for k, v := range q.msg.Attributes {
		if _, ours := msg.Attributes[k]; !ours {
			msg.Attributes[k] = v
		}
	}
	// A subscription whose dead-letter topic feeds itself would loop for ever,
	// resetting the attempt count each time round.
	s.fanOut(target, msg, sub)
	return true
}

// pubsubAgent is the identity Pub/Sub acts as.
func pubsubAgent() string {
	return "service-" + DefaultProjectNumber + "@gcp-sa-pubsub.iam.gserviceaccount.com"
}

// agentCan is whether Pub/Sub's own agent holds a permission on a topic, a
// subscription or a service account.
func (s *Server) agentCan(permission, resource string) bool {
	if !s.cfg.EnforceIAM {
		return true
	}
	name := lastSegment(resource)
	denial, _ := s.decide("serviceAccount:"+pubsubAgent(), permission, name, resourceAttributes(permission, name, resource))
	return denial == nil
}

// topicKeyWorks refuses to use a topic whose Cloud KMS key does not work.
func (s *Server) topicKeyWorks(topic map[string]any, use string) *apiError {
	name := str(topic["kmsKeyName"])
	if name == "" {
		return nil
	}
	key, aerr := s.loadKMS(name)
	if aerr == nil {
		_, aerr = usableVersion(key, str(key["nimbusPrimary"]))
	}
	if aerr == nil {
		aerr = s.agentMay(pubsubAgent(), use, name)
	}
	if aerr != nil {
		return errorf(http.StatusBadRequest, "failedPrecondition", "FAILED_PRECONDITION", "The topic's Cloud KMS key cannot be used: %s", aerr.Message)
	}
	return nil
}
