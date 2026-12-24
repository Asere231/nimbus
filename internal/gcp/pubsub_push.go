package gcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Push delivery: the first thing Nimbus does OUTBOUND.
//
// Everything in this project so far has answered requests. A push
// subscription inverts that: Nimbus becomes an HTTP client, posting to a
// URL that came out of a Terraform config. That is worth being careful
// about, so three things are deliberate here.
//
//  1. **The endpoint must be local.** A push URL is configuration, and a
//     local emulator has no business reaching the internet on its own --
//     it is the same line "never call real cloud endpoints" draws. A
//     message for a non-local endpoint stays in the backlog, and the
//     activity feed says why.
//  2. **A push is a pull that Nimbus makes itself.** The message waits in
//     the subscription's queue like any other, is acknowledged when the
//     endpoint answers a success and is tried again when it does not, for
//     as long as the subscription keeps it. Until 2026-12-24 it was sent
//     three times and then lost.
//  3. **A delivery is an event on the bus**, so the feed shows the whole
//     chain: the publish, the POST to the service, and the service's own
//     request. That is the thing a visualizer can show and a log cannot.

const (
	pushBatch      = 10 // sent side by side
	minPushBackoff = 100 * time.Millisecond
	maxPushBackoff = time.Minute
)

// wakePusher has a subscription's messages sent, starting its worker if it has
// none.
func (s *Server) wakePusher(sub string) {
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	if s.pushCtx.Err() != nil {
		return
	}
	if wake, ok := s.pushers[sub]; ok {
		select {
		case wake <- struct{}{}:
		default:
		}
		return
	}
	wake := make(chan struct{}, 1)
	s.pushers[sub] = wake
	s.pushing.Add(1)
	go s.runPusher(sub, wake)
}

// runPusher sends a subscription's messages until it has none left to send, or
// is no longer a push subscription.
func (s *Server) runPusher(sub string, wake chan struct{}) {
	defer s.pushing.Done()
	backoff := time.Duration(0)
	for {
		select {
		case <-wake: // whatever it was for, this round sees it
		default:
		}
		sent, failed := s.pushSome(sub)
		if failed {
			// Applies to all of the subscription's messages, whichever failed
			// (docs.cloud.google.com/pubsub/docs/push).
			backoff = min(max(2*backoff, minPushBackoff), maxPushBackoff)
		} else if sent {
			backoff = 0
		}
		wait := backoff
		if !sent {
			next := s.messages.wakeAt(sub)
			s.pushMu.Lock()
			if len(wake) == 0 && (next.IsZero() || !s.isPushed(sub)) {
				delete(s.pushers, sub) // under the lock wakePusher takes
				s.pushMu.Unlock()
				return
			}
			s.pushMu.Unlock()
			wait = max(wait, time.Until(next))
		}
		if wait <= 0 {
			if s.pushCtx.Err() != nil {
				return
			}
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-s.pushCtx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
			if failed {
				// A new message does not end the wait after a failure.
				select {
				case <-s.pushCtx.Done():
					return
				case <-time.After(backoff):
				}
			}
		case <-timer.C:
		}
	}
}

func (s *Server) isPushed(sub string) bool {
	body, aerr := s.loadPubSub("subscriptions", lastSegment(sub))
	return aerr == nil && pushEndpoint(body) != "" && body["detached"] != true
}

// pushSome sends one batch and waits for the answers.
func (s *Server) pushSome(sub string) (sent, failed bool) {
	body, aerr := s.loadPubSub("subscriptions", lastSegment(sub))
	if aerr != nil || pushEndpoint(body) == "" || body["detached"] == true {
		return false, false
	}
	p := policyOf(body)
	batch := s.lease(sub, body, pushBatch, true)
	refused := make([]bool, len(batch))
	var wg sync.WaitGroup
	for i, q := range batch {
		wg.Add(1)
		go func(i int, q queued) {
			defer wg.Done()
			status, err := s.push(sub, body, q, p.deadline)
			if s.pushCtx.Err() != nil {
				return // Nimbus is stopping; the message is still there
			}
			s.notePush(sub, pushEndpoint(body), status, err)
			if err == nil {
				s.messages.ack(sub, []string{q.ackID}, p)
				return
			}
			refused[i] = true
			s.messages.modifyAckDeadline(sub, []string{q.ackID}, 0, p)
		}(i, q)
	}
	wg.Wait()
	for _, r := range refused {
		failed = failed || r
	}
	return len(batch) > 0, failed
}

// push sends one message and answers what the endpoint said.
func (s *Server) push(sub string, body map[string]any, q queued, deadline time.Duration) (int, error) {
	cfg := mapOf(body["pushConfig"])
	endpoint := str(cfg["pushEndpoint"])
	if err := localEndpoint(endpoint); err != nil {
		return 0, err
	}
	if aerr := s.topicKeyWorks(s.topicBody(body), "useToDecrypt"); aerr != nil {
		return 0, errors.New(aerr.Message)
	}
	content, headers := pushRequest(sub, body, cfg, q)
	// The endpoint has the acknowledgement deadline to answer.
	ctx, cancel := context.WithTimeout(s.pushCtx, deadline)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(content))
	if err != nil {
		return 0, err
	}
	req.Header = headers
	if s.isRunURL(endpoint) {
		req.Header.Set(internalCallerHeader, s.internalCaller)
	}
	if token := mapOf(cfg["oidcToken"]); token != nil {
		email := str(token["serviceAccountEmail"])
		if !s.agentCan("iam.serviceAccounts.getOpenIdToken", email) {
			return 0, fmt.Errorf("%s may not create tokens for %s", pubsubAgent(), email)
		}
		req.Header.Set("Authorization", "Bearer "+s.mintIDToken(email, orDefaultString(str(token["audience"]), endpoint)))
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // it could lead off this machine
	}}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusProcessing, http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusNoContent:
		return resp.StatusCode, nil
	}
	return resp.StatusCode, fmt.Errorf("the endpoint answered %d", resp.StatusCode)
}

// pushRequest is a message as an endpoint receives it: in Pub/Sub's envelope,
// or bare with its description in headers
// (docs.cloud.google.com/pubsub/docs/payload-unwrapping, read 2026-12-24).
func pushRequest(sub string, body, cfg map[string]any, q queued) ([]byte, http.Header) {
	h := http.Header{}
	bare := mapOf(cfg["noWrapper"])
	if bare == nil {
		msg := map[string]any{"messageId": q.msg.ID, "message_id": q.msg.ID, "publishTime": q.msg.PublishTime, "publish_time": q.msg.PublishTime}
		if q.msg.Data != "" {
			msg["data"] = q.msg.Data
		}
		if len(q.msg.Attributes) > 0 {
			msg["attributes"] = q.msg.Attributes
		}
		if q.msg.OrderingKey != "" {
			msg["orderingKey"] = q.msg.OrderingKey
		}
		envelope := map[string]any{"message": msg, "subscription": sub}
		if mapOf(body["deadLetterPolicy"]) != nil {
			envelope["deliveryAttempt"] = q.deliveries
		}
		content, _ := json.Marshal(envelope)
		h.Set("Content-Type", "application/json")
		// Real Pub/Sub identifies itself, and a handler may log it.
		h.Set("User-Agent", "APIs-Google; (+https://developers.google.com/webmasters/APIs-Google.html)")
		return content, h
	}
	content, _ := decodeData(q.msg.Data)
	if bare["writeMetadata"] == true {
		for k, v := range q.msg.Attributes {
			if httpguts(k, v) {
				h.Set(k, v)
			}
		}
		h.Set("X-Goog-Pubsub-Subscription-Name", sub)
		h.Set("X-Goog-Pubsub-Message-Id", q.msg.ID)
		h.Set("X-Goog-Pubsub-Publish-Time", q.msg.PublishTime)
		if q.msg.OrderingKey != "" && httpguts("x", q.msg.OrderingKey) {
			h.Set("X-Goog-Pubsub-Ordering-Key", q.msg.OrderingKey)
		}
		if mapOf(body["deadLetterPolicy"]) != nil {
			h.Set("X-Goog-Pubsub-Delivery-Attempt", strconv.Itoa(q.deliveries))
		}
	}
	h.Set("User-Agent", "CloudPubSub-Google")
	return content, h
}

// httpguts reports whether an attribute can be a header. One that cannot
// would fail the whole request, every time.
func httpguts(name, value string) bool {
	for _, c := range name {
		if c <= ' ' || c >= 0x7f || strings.ContainsRune(`()<>@,;:\"/[]?={}`, c) {
			return false
		}
	}
	for _, c := range value {
		if c < ' ' && c != '\t' || c == 0x7f {
			return false
		}
	}
	return true
}

// resumePushes starts sending what a restart found waiting.
func (s *Server) resumePushes() {
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == TypeSubscription }) {
		if s.isPushed(res.ID) {
			s.wakePusher(res.ID)
		}
	}
}

// notePush records a delivery on the event bus so the activity feed shows
// it beside the requests that caused it.
func (s *Server) notePush(subscription, endpoint string, status int, err error) {
	note := "push to " + endpoint
	if err != nil {
		note = "push to " + endpoint + " failed, and will be tried again: " + err.Error()
	}
	s.bus.Publish(core.Event{
		Kind:   "request",
		Action: "push",
		Cloud:  "gcp",
		Method: "POST",
		Path:   subscription,
		Status: status,
		Note:   note,
	})
}

// localEndpoint refuses a push URL that is not on this machine.
//
// A hostname is resolved before being trusted, because a name that looks
// local is not the same as a name that IS local -- and a config is not a
// thing to take on faith. Docker's own host alias counts as local: a
// handler running in a container pushing back to the host is exactly the
// case this has to allow.
func localEndpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("the push endpoint %q is not a URL: %w", endpoint, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("the push endpoint %q is not HTTP", endpoint)
	}
	host := u.Hostname()
	if host == "host.docker.internal" {
		return nil
	}
	addrs, err := net.LookupHost(host)
	if err != nil {
		return fmt.Errorf("the push endpoint %q does not resolve: %w", endpoint, err)
	}
	for _, a := range addrs {
		ip := net.ParseIP(a)
		if ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("Nimbus only pushes to endpoints on this machine, and %q "+
				"resolves to %s. The message stays in the subscription", endpoint, a)
		}
	}
	return nil
}
