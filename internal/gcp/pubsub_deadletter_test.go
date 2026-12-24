package gcp

import (
	"net/http"
	"testing"
)

// A dead-letter policy, honoured.
//
// `deadLetterPolicy` round-tripped through the generic resource body from
// the day subscriptions existed and no delivery ever consulted it, so a
// subscription configured to give up after three attempts retried for
// ever and its dead-letter topic stayed empty. The configuration said one
// thing and the emulator did another -- the shape this pass exists to
// remove, and the worse half of it, because nothing errored.
//
// What it means, from Google's own wording: after maxDeliveryAttempts
// attempts the message is FORWARDED to the dead-letter topic instead of
// being delivered again. So the count is attempts already made, the
// forward is a publish like any other, and the message leaves this
// subscription -- a message that was both dead-lettered and still pending
// would be delivered twice over.

const dlTopic = "/v1/projects/nimbus-local/topics/dead-letters"

// deliverOnce pulls without acknowledging, so the lease expires and the
// message becomes available again -- which is how a redelivery happens
// and therefore the only honest way to drive the attempt count up.
func deliverOnce(t *testing.T, s *Server, sub string) []any {
	t.Helper()
	doc := must(t, s, http.MethodPost, sub+":pull", `{"maxMessages":10,"returnImmediately":true}`)
	got, _ := doc["receivedMessages"].([]any)
	// Expire the lease at once: a nack is what a consumer that could not
	// process the message really sends.
	for _, m := range got {
		e, _ := m.(map[string]any)
		must(t, s, http.MethodPost, sub+":modifyAckDeadline",
			`{"ackIds":["`+str(e["ackId"])+`"],"ackDeadlineSeconds":0}`)
	}
	return got
}

func TestAMessageIsDeadLetteredAfterItsAttemptsRunOut(t *testing.T) {
	s := newTestServer(t)
	must(t, s, http.MethodPut, topicPath, `{}`)
	must(t, s, http.MethodPut, dlTopic, `{}`)
	must(t, s, http.MethodPut, subPath, `{
		"topic": "projects/nimbus-local/topics/nimbus-events",
		"deadLetterPolicy": {
			"deadLetterTopic": "projects/nimbus-local/topics/dead-letters",
			"maxDeliveryAttempts": 5
		}}`)
	// A subscription ON the dead-letter topic, or the forwarded message
	// has nowhere to be seen: a publish to a topic with no subscription
	// is dropped, in Pub/Sub exactly as here.
	must(t, s, http.MethodPut, "/v1/projects/nimbus-local/subscriptions/dl-sub",
		`{"topic":"projects/nimbus-local/topics/dead-letters"}`)

	must(t, s, http.MethodPost, topicPath+":publish",
		`{"messages":[{"data":"aGVsbG8="}]}`)

	// Five attempts, each nacked.
	for i := 1; i <= 5; i++ {
		got := deliverOnce(t, s, subPath)
		if len(got) != 1 {
			t.Fatalf("attempt %d: got %d messages, want 1", i, len(got))
		}
		e, _ := got[0].(map[string]any)
		if n, _ := e["deliveryAttempt"].(float64); int(n) != i {
			t.Errorf("attempt %d reported deliveryAttempt %v", i, e["deliveryAttempt"])
		}
	}

	// The sixth pull does not deliver it: the attempts are spent.
	if got := deliverOnce(t, s, subPath); len(got) != 0 {
		t.Errorf("a message past maxDeliveryAttempts was delivered again: %v", got)
	}
	// And it is on the dead-letter topic, with its payload intact.
	dl := must(t, s, http.MethodPost, "/v1/projects/nimbus-local/subscriptions/dl-sub:pull",
		`{"maxMessages":10,"returnImmediately":true}`)
	msgs, _ := dl["receivedMessages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("the dead-letter topic has %d messages, want 1: %v", len(msgs), dl)
	}
	e, _ := msgs[0].(map[string]any)
	m, _ := e["message"].(map[string]any)
	if a := mapOf(m["attributes"]); a["CloudPubSubDeadLetterSourceDeliveryCount"] != "5" || a["CloudPubSubDeadLetterSourceSubscription"] != "nimbus-sub" || a["CloudPubSubDeadLetterSourceSubscriptionProject"] != "nimbus-local" || a["CloudPubSubDeadLetterSourceTopicPublishTime"] == nil {
		t.Errorf("where it came from: %v", a)
	}
	if str(m["data"]) != "aGVsbG8=" {
		t.Errorf("the forwarded payload changed: %v", m)
	}

	// It LEFT the subscription, which is the invariant rather than a
	// consequence of one. A message that was forwarded and left pending
	// is never delivered, so every assertion above still passes, and it
	// is forwarded again each time its lease expires -- the dead-letter
	// topic quietly filling with copies. Two attempts at an end-to-end
	// assertion could not see it, because the leftover's own LEASE
	// suppresses the next pull, so the backlog is read directly: the
	// claim is "the message leaves this subscription", and that is the
	// thing to look at.
	if n := len(s.messages.bySub[s.subscriptionName("nimbus-sub")]); n != 0 {
		t.Errorf("the dead-lettered message is still on the subscription (%d queued), "+
			"so it will be forwarded again when its lease expires", n)
	}
}

// A policy that names a topic but no limit must not dead-letter on the
// FIRST attempt. maxDeliveryAttempts is absent or zero in a config that
// means "forward, but I have not said when" -- and a zero limit read as a
// limit sends every message straight to the dead-letter topic, which
// looks like delivery working and is the opposite of it.
func TestAPolicyWithNoAttemptLimitDoesNotDeadLetterAtOnce(t *testing.T) {
	s := newTestServer(t)
	must(t, s, http.MethodPut, topicPath, `{}`)
	must(t, s, http.MethodPut, dlTopic, `{}`)
	must(t, s, http.MethodPut, subPath, `{
		"topic": "projects/nimbus-local/topics/nimbus-events",
		"deadLetterPolicy": {
			"deadLetterTopic": "projects/nimbus-local/topics/dead-letters"
		}}`)
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages":[{"data":"aGk="}]}`)

	for i := 1; i <= 3; i++ {
		if got := deliverOnce(t, s, subPath); len(got) != 1 {
			t.Fatalf("attempt %d: a policy with no limit dead-lettered the message", i)
		}
	}
}

// With no policy, nothing is given up on -- which is what every
// subscription in every example here relies on.
func TestWithNoDeadLetterPolicyAMessageIsRetriedForEver(t *testing.T) {
	s := newTestServer(t)
	must(t, s, http.MethodPut, topicPath, `{}`)
	must(t, s, http.MethodPut, subPath, `{"topic":"projects/nimbus-local/topics/nimbus-events"}`)
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages":[{"data":"aGk="}]}`)

	for i := 1; i <= 6; i++ {
		if got := deliverOnce(t, s, subPath); len(got) != 1 {
			t.Fatalf("attempt %d: the message stopped being delivered with no policy set", i)
		}
	}
}

// A policy naming a topic that does not exist must NOT silently drop the
// message. Dropping it is the one outcome a dead-letter policy exists to
// prevent, so the message stays on the subscription where it can still be
// seen, and the failure is published to the bus rather than swallowed.
func TestADeadLetterTopicThatDoesNotExistKeepsTheMessage(t *testing.T) {
	s := newTestServer(t)
	must(t, s, http.MethodPut, topicPath, `{}`)
	must(t, s, http.MethodPut, dlTopic, `{}`)
	must(t, s, http.MethodPut, subPath, `{
		"topic": "projects/nimbus-local/topics/nimbus-events",
		"deadLetterPolicy": {
			"deadLetterTopic": "projects/nimbus-local/topics/dead-letters"
		}}`)
	must(t, s, http.MethodDelete, dlTopic, "")
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages":[{"data":"aGk="}]}`)

	for i := 1; i <= 5; i++ {
		deliverOnce(t, s, subPath)
	}
	// Still there, rather than gone: the attempts ran out and there was
	// nowhere to forward it to.
	if got := deliverOnce(t, s, subPath); len(got) != 1 {
		t.Errorf("the message was dropped when its dead-letter topic did not exist: %v", got)
	}
}
