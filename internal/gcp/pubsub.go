package gcp

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Pub/Sub: topics, subscriptions, and messages that really move.
//
// Measured against the google provider 6.50.0 and gcloud 592.0.0:
//
//   - A topic and a subscription are created with **PUT on their own
//     URL**, not POST to a collection -- the name is in the path and not
//     in the body. That is this API's convention and not GCP's in
//     general: Compute posts to a collection, Cloud Run posts with a
//     `?serviceId=`.
//   - The verb is part of the path, after a colon:
//     `topics/{t}:publish`, `subscriptions/{s}:pull`.
//   - The provider sends explicit JSON **nulls** for the policies a config
//     left out (`"retryPolicy": null`), so anything reading a field has to
//     survive it being present and null, which is not the same as absent.
//
// A resource NAME here is `projects/{p}/topics/{t}` -- a path, not a self
// link URL. Pub/Sub is one of the newer APIs, like IAM, and does not use
// self links at all. That name is what the provider stores as the
// resource's id, so it is what goes in the store.

const (
	TypeTopic        = "pubsub.googleapis.com/Topic"
	TypeSubscription = "pubsub.googleapis.com/Subscription"
)

func (s *Server) topicName(name string) string {
	return "projects/" + s.cfg.ProjectID + "/topics/" + name
}

func (s *Server) subscriptionName(name string) string {
	return "projects/" + s.cfg.ProjectID + "/subscriptions/" + name
}

// servePubSub routes /v1/projects/{p}/{topics|subscriptions}[/{name}[:verb]].
func (s *Server) servePubSub(w http.ResponseWriter, r *http.Request, parts []string) string {
	// A path that arrived without its version prefix is one segment
	// shorter; see router.go on why both are accepted.
	if parts[0] == "projects" {
		parts = append([]string{"v1"}, parts...)
	}
	collection := parts[3]
	var name, verb string
	if len(parts) > 4 {
		name, verb = trimVerb(strings.Join(parts[4:], "/"))
	}

	var e *apiError
	switch {
	case name == "" && r.Method == http.MethodGet:
		e = s.listPubSub(w, r, collection)
	case collection == "topics" && r.Method == http.MethodGet && strings.HasSuffix(name, "/subscriptions"), collection == "topics" && r.Method == http.MethodGet && strings.HasSuffix(name, "/snapshots"):
		topic, of, _ := strings.Cut(name, "/")
		e = s.listOfTopic(w, r, topic, of)

	case verb != "":
		e = s.pubsubVerb(w, r, collection, name, verb)

	case r.Method == http.MethodPut && collection == "snapshots":
		e = s.createSnapshot(w, r, name)
	case r.Method == http.MethodPut:
		e = s.putPubSub(w, r, collection, name)
	case r.Method == http.MethodGet:
		e = s.getPubSub(w, collection, name)
	case r.Method == http.MethodPatch:
		e = s.patchPubSub(w, r, collection, name)
	case r.Method == http.MethodDelete:
		e = s.deletePubSub(w, collection, name)

	default:
		e = notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
	}
	if e != nil {
		writeError(w, e)
		return "pubsub " + r.Method + " " + collection + ": " + e.Code
	}
	return ""
}

// pubsubKind maps a collection to what Nimbus calls it and how it nests.
func (s *Server) pubsubKind(collection string) (resourceType string, nameFor func(string) string, ok bool) {
	switch collection {
	case "topics":
		return TypeTopic, s.topicName, true
	case "subscriptions":
		return TypeSubscription, s.subscriptionName, true
	case "snapshots":
		return TypeSnapshot, s.snapshotName, true
	}
	return "", nil, false
}

// pubsubID is the store id for a topic or a subscription, which is also
// its full resource name.
func (s *Server) pubsubID(collection, name string) string {
	if _, nameFor, ok := s.pubsubKind(collection); ok {
		return nameFor(name)
	}
	return name
}

func (s *Server) loadPubSub(collection, name string) (map[string]any, *apiError) {
	resourceType, nameFor, ok := s.pubsubKind(collection)
	if !ok {
		return nil, notFound("Nimbus does not emulate Pub/Sub %s yet", collection)
	}
	res, err := s.store.Get(nameFor(name))
	if err != nil || res.Type != resourceType {
		return nil, notFound("Resource not found (resource=%s).", name)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		return nil, internalError(err)
	}
	return body, nil
}

// putPubSub creates or replaces a topic or a subscription.
func (s *Server) putPubSub(w http.ResponseWriter, r *http.Request, collection, name string) *apiError {
	resourceType, nameFor, ok := s.pubsubKind(collection)
	if !ok {
		return notFound("Nimbus does not emulate Pub/Sub %s yet", collection)
	}
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	if body == nil {
		body = map[string]any{}
	}
	resourceName := nameFor(name)
	// Held from the check that the topic exists to the write, or a topic
	// deleted in between leaves a subscription naming a topic that is gone.
	s.pubsubMu.Lock()
	defer s.pubsubMu.Unlock()
	if s.store.Exists(resourceName) {
		return errorf(http.StatusConflict, "alreadyExists", "ALREADY_EXISTS",
			"Resource already exists in the project (resource=%s).", name)
	}
	// The name comes from the PATH. A client that also put one in the body
	// agrees with it; one that did not still gets the right answer.
	body["name"] = resourceName
	delete(body, "detached")
	delete(body, "topicMessageRetentionDuration")

	parent := s.projectSelfLink()
	if resourceType == TypeTopic {
		if aerr := s.settleTopic(body); aerr != nil {
			return aerr
		}
	} else {
		if aerr := s.checkSubscription(r, body); aerr != nil {
			return aerr
		}
		// A subscription nests under its topic, so the graph shows what
		// feeds what.
		if topic := str(body["topic"]); topic != "" && s.store.Exists(topic) {
			parent = topic
		}
	}

	raw, err := json.Marshal(body)
	if err != nil {
		return internalError(err)
	}
	s.store.Put(&core.Resource{
		Cloud: "gcp", ID: resourceName, Type: resourceType, Name: name,
		ParentID: parent, Backing: "real", Body: raw,
	})
	writeJSON(w, http.StatusOK, body)
	return nil
}

// checkSubscription refuses a subscription to a topic that does not exist --
// as Pub/Sub does, and because a subscription on a mistyped topic is silence
// that looks like a broken publisher -- and settles the rest of it.
func (s *Server) checkSubscription(r *http.Request, body map[string]any) *apiError {
	topic := str(body["topic"])
	if topic == "" {
		return badRequest("subscription.topic is required")
	}
	if !s.store.Exists(topic) {
		return notFound("Resource not found (resource=%s).", lastSegment(topic))
	}
	if aerr := settleSubscription(body); aerr != nil {
		return aerr
	}
	if aerr := s.mayDeadLetterTo(r, body); aerr != nil {
		return aerr
	}
	return s.mayPushAs(r, mapOf(body["pushConfig"]))
}

// shownPubSub is a resource as a client reads it.
func (s *Server) shownPubSub(body map[string]any) map[string]any {
	out := dropPrivate(cloneMap(body))
	if kept := str(s.topicBody(body)["messageRetentionDuration"]); kept != "" {
		out["topicMessageRetentionDuration"] = kept
	}
	return out
}

func (s *Server) getPubSub(w http.ResponseWriter, collection, name string) *apiError {
	body, aerr := s.loadPubSub(collection, name)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.shownPubSub(body))
	return nil
}

func (s *Server) listPubSub(w http.ResponseWriter, r *http.Request, collection string) *apiError {
	resourceType, _, ok := s.pubsubKind(collection)
	if !ok {
		return notFound("Nimbus does not emulate Pub/Sub %s yet", collection)
	}
	return s.pagePubSub(w, r, collection, resourceType, "")
}

// listOfTopic is the names of a topic's subscriptions or snapshots.
func (s *Server) listOfTopic(w http.ResponseWriter, r *http.Request, topic, of string) *apiError {
	if _, aerr := s.loadPubSub("topics", topic); aerr != nil {
		return aerr
	}
	resourceType, _, _ := s.pubsubKind(of)
	return s.pagePubSub(w, r, of, resourceType, s.topicName(topic))
}

// pagePubSub answers a page of one type: the resources, or with a topic the
// names of the ones attached to it.
func (s *Server) pagePubSub(w http.ResponseWriter, r *http.Request, collection, resourceType, topic string) *apiError {
	var entries []listEntry
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == resourceType }) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) != nil || topic != "" && (str(body["topic"]) != topic || body["detached"] == true) {
			continue
		}
		entries = append(entries, listEntry{key: res.ID, meta: body})
	}
	q := r.URL.Query()
	page, next, aerr := objectPage(entries, q.Get("pageSize"), q.Get("pageToken"))
	if aerr != nil {
		return aerr
	}
	items := []any{}
	for _, e := range page {
		if topic != "" {
			items = append(items, e.key)
			continue
		}
		items = append(items, s.shownPubSub(e.meta))
	}
	// The field is named after the collection: `topics`, `subscriptions`.
	out := map[string]any{collection: items}
	if next != "" {
		out["nextPageToken"] = next
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// patchPubSub applies an update. The body is `{"topic": {...},
// "updateMask": "labels,..."}` -- the resource wrapped under its own
// singular name, with the mask beside it, the way IAM does it and Compute
// does not.
func (s *Server) patchPubSub(w http.ResponseWriter, r *http.Request, collection, name string) *apiError {
	resourceType, nameFor, ok := s.pubsubKind(collection)
	if !ok {
		return notFound("Nimbus does not emulate Pub/Sub %s yet", collection)
	}
	var req map[string]any
	if err := readJSON(r, &req); err != nil {
		return badRequest("%v", err)
	}
	singular := strings.TrimSuffix(collection, "s")
	patch, _ := req[singular].(map[string]any)
	if patch == nil {
		patch = req
	}
	// gcloud sends the mask beside the resource, and a query may carry it.
	given := orDefaultString(str(req["updateMask"]), r.URL.Query().Get("updateMask"))
	if given == "" {
		return badRequest("The update_mask in the request must be set, and must contain a valid field")
	}
	mask := maskFields(given)
	for field := range mask.fields {
		if !contains(pubsubMutable[resourceType], field) {
			return badRequest("Invalid update_mask provided in the request: the field %s of a %s cannot be changed", field, singular)
		}
	}
	id := nameFor(name)
	merged, aerr := s.loadPubSub(collection, name)
	if aerr != nil {
		return aerr
	}
	apply := func(body map[string]any) *apiError {
		for field := range mask.fields {
			delete(body, field)
			if patch[field] != nil {
				body[field] = patch[field]
			}
		}
		switch resourceType {
		case TypeSubscription:
			return settleSubscription(body)
		case TypeSnapshot:
			if _, ok := parsedTime(body["expireTime"]); !ok {
				return badRequest("Invalid expireTime %q", str(body["expireTime"]))
			}
		}
		return nil
	}
	// What asks the store something is checked before the store is locked.
	aerr = apply(merged)
	if aerr == nil && resourceType == TypeTopic {
		aerr = s.settleTopic(merged)
	}
	if aerr == nil && mask.fields["deadLetterPolicy"] {
		aerr = s.mayDeadLetterTo(r, merged)
	}
	if aerr == nil && mask.fields["pushConfig"] {
		aerr = s.mayPushAs(r, mapOf(merged["pushConfig"]))
	}
	if aerr != nil {
		return aerr
	}
	var updated map[string]any
	if err := s.store.Update(id, func(body map[string]any) error {
		_ = apply(body)
		updated = cloneMap(body)
		return nil
	}); err != nil {
		return notFound("Resource not found (resource=%s).", name)
	}
	if resourceType == TypeSubscription {
		s.wakePusher(id)
	}
	writeJSON(w, http.StatusOK, s.shownPubSub(updated))
	return nil
}

// pubsubMutable is what an update may name. A subscription's topic, its
// filter and its ordering are fixed when it is made.
var pubsubMutable = map[string][]string{
	TypeTopic: {"labels", "messageStoragePolicy", "kmsKeyName", "messageRetentionDuration", "schemaSettings", "ingestionDataSourceSettings", "messageTransforms"},
	TypeSubscription: {"labels", "pushConfig", "bigqueryConfig", "cloudStorageConfig", "bigtableConfig", "ackDeadlineSeconds", "retainAckedMessages",
		"messageRetentionDuration", "expirationPolicy", "deadLetterPolicy", "retryPolicy", "enableExactlyOnceDelivery", "messageTransforms"},
	TypeSnapshot: {"labels", "expireTime"},
}

func (s *Server) deletePubSub(w http.ResponseWriter, collection, name string) *apiError {
	_, nameFor, ok := s.pubsubKind(collection)
	if !ok {
		return notFound("Nimbus does not emulate Pub/Sub %s yet", collection)
	}
	if _, aerr := s.loadPubSub(collection, name); aerr != nil {
		return aerr
	}
	resourceName := nameFor(name)
	s.pubsubMu.Lock()
	_, err := s.store.DeleteKeeping(resourceName, s.releaseSubscription)
	s.pubsubMu.Unlock()
	if err != nil {
		return internalError(err)
	}
	s.messages.drop(resourceName)
	writeJSON(w, http.StatusOK, map[string]any{})
	return nil
}

// deletedTopic is what a subscription's topic reads once the topic is gone.
const deletedTopic = "_deleted-topic_"

// releaseSubscription keeps a subscription, and a snapshot, when its topic is deleted.
//
// Google's reference for projects.topics.delete (read 2026-12-12): "Existing
// subscriptions to this topic are not deleted, but their `topic` field is set
// to `_deleted-topic_`". What was published before can still be pulled, and a
// topic created again under the name is a new one, which publish() finds no
// subscription for. `detached` is a different state and is left alone.
//
// The graph nested it under the topic, so it moves to the project.
func (s *Server) releaseSubscription(r *core.Resource) bool {
	var body map[string]any
	if r.Type != TypeSubscription && r.Type != TypeSnapshot || json.Unmarshal(r.Body, &body) != nil {
		return false
	}
	body["topic"] = deletedTopic
	raw, err := json.Marshal(body)
	if err != nil {
		return false
	}
	r.Body, r.ParentID = raw, s.projectSelfLink()
	return true
}

func stringList(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func stringMap(v any) map[string]string {
	in, _ := v.(map[string]any)
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, val := range in {
		out[k] = str(val)
	}
	return out
}

// atoiOr parses a number a client sent as a string, which Google's numbers
// often are.
func atoiOr(s string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSuffix(s, "s"))
	if err != nil {
		return fallback
	}
	return n
}
