package azure

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/core"
)

// A NAMESPACE'S HTTP ENDPOINT: publishing to its topics and pulling from its
// queue subscriptions, at https://{namespace}.{region}-1.eventgrid....
//
// From publisher-operations.md, subscriber-operations.md and
// namespaces-cloud-events.md (read 2026-12-23) and azure-eventgrid 4.22.1,
// whose client sends `POST /topics/{t}:publish` and
// `/topics/{t}/eventsubscriptions/{s}:receive`, `:acknowledge`, `:release`,
// `:reject` and `:renewLock` with `Authorization: SharedAccessKey {key}` or a
// Microsoft Entra bearer token, and accepts only 200.
//
//   - A body is one event (application/cloudevents+json), several
//     (application/cloudevents-batch+json) or, in binary mode, the data alone
//     with the attributes in `ce-` headers. A pulled event is always the JSON
//     form: data that is JSON as it is, text as a string, and anything else
//     base64 in `data_base64`.
//   - A receive waits up to maxWaitTime, 10 to 120 seconds and 60 by
//     default, for the FIRST event, and answers what there is as soon as
//     there is something. maxEvents is 1 to 100.
//   - An operation on lock tokens answers 200 however many of them failed,
//     and names each failure.
//   - Either of the namespace's keys, or of the topic's, opens the topic.

const eventGridReceiveAction = "Microsoft.EventGrid/events/receive/action"

const (
	maxPullEvents   = 100
	defaultPullWait = 60 * time.Second
	minPullWait     = 10
	maxPullWait     = 120
)

var releaseDelays = map[string]bool{"0": true, "10": true, "60": true, "600": true, "3600": true}

// namespaceForHost is the namespace a hostname belongs to.
func (s *Server) namespaceForHost(host string) *core.Resource {
	h := strings.ToLower(hostOnly(host))
	if !strings.HasSuffix(h, "."+EventGridSuffix) {
		return nil
	}
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeEventGridNamespace) }) {
		var b map[string]any
		if json.Unmarshal(r.Body, &b) == nil && topicHost(r.Name, b) == h {
			return r
		}
	}
	return nil
}

// isNamespacePath tells a namespace's requests from those of a custom topic,
// which may have the same name in the same region and then the same hostname.
func isNamespacePath(p string) bool {
	low := strings.ToLower(p)
	return strings.HasPrefix(low, "/topics/") || strings.HasPrefix(low, "/mqtt/")
}

func (s *Server) serveNamespace(w http.ResponseWriter, r *http.Request, ns *core.Resource) string {
	var body map[string]any
	_ = json.Unmarshal(ns.Body, &body)
	props, _ := body["properties"].(map[string]any)
	if why := networkRefusal(props, r.RemoteAddr); why != "" {
		return topicError(w, 403, "Forbidden", "The request is not authorized: %s", why)
	}
	segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	last, verb, _ := strings.Cut(segs[len(segs)-1], ":")
	segs[len(segs)-1] = last
	isPublish := len(segs) == 2 && eq(segs[0], "topics") && (eq(verb, "publish") || verb == "")
	isPull := len(segs) == 4 && eq(segs[0], "topics") && eq(segs[2], "eventsubscriptions") && verb != ""
	if !isPublish && !isPull {
		return topicError(w, 404, "NotFound", "An Event Grid namespace has no operation at %s.", r.URL.Path)
	}
	if r.Method != http.MethodPost {
		return topicError(w, 405, "MethodNotAllowed", "%s takes POST, not %s.", r.URL.Path, r.Method)
	}
	topic, err := s.store.Get(ns.ID + "/topics/" + segs[1])
	// The caller is checked before the topic is, so that a refusal says
	// nothing about which topics there are.
	scope, action := ns.ID+"/topics/"+segs[1], eventGridSendAction
	if isPull {
		scope, action = scope+"/eventSubscriptions/"+segs[3], eventGridReceiveAction
	}
	keyed := []*core.Resource{ns}
	if err == nil {
		keyed = append(keyed, topic)
	}
	if status, msg := s.namespaceAuthorized(r, keyed, action, scope, time.Now()); msg != "" {
		code := "Unauthorized"
		if status == 403 {
			code = "Forbidden"
		}
		return topicError(w, status, code, "%s", msg)
	}
	if err != nil {
		return topicError(w, 404, "NotFound", "The namespace %s has no topic %s.", ns.Name, segs[1])
	}
	raw, rerr := io.ReadAll(io.LimitReader(r.Body, maxPublishBytes+1))
	if rerr != nil {
		return topicError(w, 400, "BadRequest", "The request body could not be read: %v.", rerr)
	}
	if len(raw) > maxPublishBytes {
		return topicError(w, 413, "PayloadTooLarge", "The request exceeds Event Grid's 1 MB limit.")
	}
	if isPublish {
		return s.servePublish(w, r, topic, raw)
	}
	res, err := s.store.Get(scope)
	if err != nil {
		return topicError(w, 404, "NotFound", "The topic %s has no event subscription %s.", topic.Name, segs[3])
	}
	sub, _ := s.readNamespaceSubscription(res)
	if !sub.queue {
		return topicError(w, 400, "BadRequest", "The event subscription %s is a Push one; events are received from a Queue subscription.", res.Name)
	}
	if eq(verb, "receive") {
		return s.serveReceive(w, r, res)
	}
	return s.serveSettle(w, r, res, sub.rules, verb, raw)
}

// namespaceAuthorized is "" when the caller may do this.
func (s *Server) namespaceAuthorized(r *http.Request, keyed []*core.Resource, action, scope string, now time.Time) (int, string) {
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	value = strings.TrimSpace(value)
	switch {
	case eq(scheme, "SharedAccessKey") && value != "":
		for _, res := range keyed {
			for _, k := range topicKeys(res) {
				if subtle.ConstantTimeCompare([]byte(value), []byte(k)) == 1 {
					return 0, ""
				}
			}
		}
		return 401, "The SharedAccessKey is none of the namespace's or the topic's keys."
	case eq(scheme, "Bearer") && value != "":
		return s.eventGridTokenAuthorized(r, action, scope, now)
	}
	return 401, "The request carries neither `Authorization: SharedAccessKey` nor a Microsoft Entra bearer token."
}

// eventGridTokenAuthorized checks a bearer token as every Event Grid endpoint
// does (eventgrid_entra.go) and, with --enforce-iam, what its principal holds.
func (s *Server) eventGridTokenAuthorized(r *http.Request, action, scope string, now time.Time) (int, string) {
	if why := eventGridToken(r.Header.Get("Authorization"), now); why != "" {
		return 401, why
	}
	if !s.cfg.EnforceIAM {
		return 0, ""
	}
	p := s.resolvePrincipal(r)
	if p.Unrestricted {
		return 0, ""
	}
	d := authz.Evaluate(authz.Request{Principal: p, Action: action, Resource: scope,
		// The data axis: Contributor's Actions "*" does not carry it.
		Context: map[string]string{PlaneKey: DataPlane}}, s.rulesFor(p.ID))
	if d.Allowed {
		return 0, ""
	}
	return 403, fmt.Sprintf("The principal '%s' does not have permission to perform action '%s' on scope '%s'. %s",
		p.ID, action, scope, d.Reason)
}

func (s *Server) servePublish(w http.ResponseWriter, r *http.Request, topic *core.Resource, raw []byte) string {
	events, err := readCloudEvents(r.Header, raw)
	if err != nil {
		return topicError(w, 400, "BadRequest", "%s", err)
	}
	if len(events) > maxPublishEvents {
		return topicError(w, 413, "PayloadTooLarge", "%s", errTooManyEvents)
	}
	s.publishToNamespaceTopic(topic.ID, events, time.Now())
	writeJSON(w, 200, map[string]any{})
	return fmt.Sprintf("published %d event(s) to %s", len(events), topic.Name)
}

// readCloudEvents reads the three content modes.
func readCloudEvents(h http.Header, raw []byte) ([]map[string]any, error) {
	ct, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	if !strings.HasPrefix(ct, "application/cloudevents") && h.Get("ce-specversion") != "" {
		ev := map[string]any{}
		for k, vs := range h {
			if name := strings.ToLower(k); strings.HasPrefix(name, "ce-") && len(vs) > 0 {
				v, err := url.PathUnescape(vs[0]) // "MUST be percent-decoded"
				if err != nil {
					return nil, fmt.Errorf("The %s header is not percent-encoded correctly.", name)
				}
				ev[strings.TrimPrefix(name, "ce-")] = v
			}
		}
		if ct != "" {
			ev["datacontenttype"] = h.Get("Content-Type")
		}
		if err := putEventData(ev, ct, raw); err != nil {
			return nil, err
		}
		return []map[string]any{ev}, checkCloudEvent(ev, 0)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("The body is not JSON: %v.", err)
	}
	var list []any
	switch v := doc.(type) {
	case []any:
		if ct == "application/cloudevents+json" {
			return nil, fmt.Errorf("application/cloudevents+json is one event; several are application/cloudevents-batch+json.")
		}
		list = v
	case map[string]any:
		if ct == "application/cloudevents-batch+json" {
			return nil, fmt.Errorf("application/cloudevents-batch+json is an array of events.")
		}
		list = []any{v}
	default:
		return nil, fmt.Errorf("The body holds no CloudEvent.")
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("The array holds no events.")
	}
	var out []map[string]any
	for i, raw := range list {
		ev, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Event %d is not a JSON object.", i)
		}
		if err := checkCloudEvent(ev, i); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}

// putEventData places a binary-mode body in the JSON form.
func putEventData(ev map[string]any, ct string, raw []byte) error {
	switch {
	case len(raw) == 0:
	case ct == "" || ct == "application/json" || strings.HasSuffix(ct, "+json"):
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return fmt.Errorf("The body is not the JSON its content type says: %v.", err)
		}
		ev["data"] = v
	case strings.HasPrefix(ct, "text/"), ct == "application/xml", strings.HasSuffix(ct, "+xml"):
		ev["data"] = string(raw)
	default:
		ev["data_base64"] = base64.StdEncoding.EncodeToString(raw)
	}
	return nil
}

func checkCloudEvent(ev map[string]any, i int) error {
	for _, f := range []string{"id", "source", "type"} {
		if v, ok := ev[f].(string); !ok || v == "" {
			return fmt.Errorf("Event %d: %s is required and must be a string.", i, f)
		}
	}
	if str(ev["specversion"]) != "1.0" {
		return fmt.Errorf("Event %d: specversion must be \"1.0\"; got %v.", i, ev["specversion"])
	}
	if t, ok := ev["time"]; ok {
		if _, valid := parseEventTime(str(t)); !valid {
			return fmt.Errorf("Event %d: time %v is not an RFC 3339 date and time.", i, t)
		}
	}
	_, data := ev["data"]
	_, b64 := ev["data_base64"]
	if data && b64 {
		return fmt.Errorf("Event %d: data and data_base64 cannot both be given.", i)
	}
	return nil
}

func intParam(q url.Values, name string, def, lo, hi int) (int, error) {
	raw := q.Get(name)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s must be %d to %d; got %q.", name, lo, hi, raw)
	}
	return n, nil
}

func (s *Server) serveReceive(w http.ResponseWriter, r *http.Request, res *core.Resource) string {
	max, err := intParam(r.URL.Query(), "maxEvents", 1, 1, maxPullEvents)
	if err != nil {
		return topicError(w, 400, "BadRequest", "%s", err)
	}
	wait, err := intParam(r.URL.Query(), "maxWaitTime", int(defaultPullWait/time.Second), minPullWait, maxPullWait)
	if err != nil {
		return topicError(w, 400, "BadRequest", "%s", err)
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(wait)*time.Second)
	defer cancel()
	stop := s.streamsStopping()
	got := s.waitForEvents(ctx, stop, res.ID, max)
	value := []any{}
	for _, e := range got {
		value = append(value, map[string]any{
			"brokerProperties": map[string]any{"lockToken": e.Token, "deliveryCount": e.Count},
			"event":            e.Event,
		})
	}
	writeJSON(w, 200, map[string]any{"value": value})
	return fmt.Sprintf("%d event(s) received from %s", len(got), res.Name)
}

// waitForEvents receives as soon as there is something, or gives up with ctx.
// The settings are read again each time: they, and the subscription, may
// change while a client waits.
func (s *Server) waitForEvents(ctx context.Context, stop <-chan struct{}, id string, max int) []egQueued {
	for {
		wake := s.egQueues.woken(id) // before the look, or an event between the two is slept through
		res, err := s.store.Get(id)
		if err != nil {
			return nil
		}
		sub, _ := s.readNamespaceSubscription(res)
		got, ended := s.egQueues.receive(id, sub.rules, max, time.Now())
		s.endQueued(id, ended)
		if len(got) > 0 {
			return got
		}
		tick := time.NewTimer(time.Second) // a lock or a delay may run out
		select {
		case <-wake:
		case <-tick.C:
		case <-stop:
			tick.Stop()
			return nil
		case <-ctx.Done():
			tick.Stop()
			return nil
		}
		tick.Stop()
	}
}

func (s *Server) serveSettle(w http.ResponseWriter, r *http.Request, res *core.Resource, rules egQueueRules, verb string, raw []byte) string {
	op := ""
	for _, known := range []string{"acknowledge", "release", "reject", "renewLock"} {
		if eq(verb, known) {
			op = known
		}
	}
	if op == "" {
		return topicError(w, 404, "NotFound", "An event subscription has no operation %q.", verb)
	}
	var doc struct {
		LockTokens []string `json:"lockTokens"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.LockTokens) == 0 {
		return topicError(w, 400, "BadRequest", "The body must be {\"lockTokens\": [...]} with at least one lock token.")
	}
	var delay time.Duration
	if d := r.URL.Query().Get("releaseDelayInSeconds"); d != "" && op == "release" {
		if !releaseDelays[d] {
			return topicError(w, 400, "BadRequest", "releaseDelayInSeconds must be 0, 10, 60, 600 or 3600; got %q.", d)
		}
		n, _ := strconv.Atoi(d)
		delay = time.Duration(n) * time.Second
	}
	ok, failed, ended := s.egQueues.settle(res.ID, rules, op, doc.LockTokens, delay, time.Now())
	s.endQueued(res.ID, ended)
	writeJSON(w, 200, map[string]any{"succeededLockTokens": ok, "failedLockTokens": failed})
	return fmt.Sprintf("%s: %d of %d lock token(s) on %s", op, len(ok), len(doc.LockTokens), res.Name)
}
