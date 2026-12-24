package gcp

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Pub/Sub notifications for Cloud Storage: a rule on a bucket that publishes a
// message when its objects change
// (docs.cloud.google.com/storage/docs/pubsub-notifications, read 2026-12-24).

const (
	eventFinalize = "OBJECT_FINALIZE"
	eventMetadata = "OBJECT_METADATA_UPDATE"
	eventDelete   = "OBJECT_DELETE"
	eventArchive  = "OBJECT_ARCHIVE"
)

// notificationsField holds a bucket's rules, and notificationSeq the last
// number one was given: numbers are not used again.
const (
	notificationsField = "nimbusNotifications"
	notificationSeq    = "nimbusNotificationSeq"
)

type objectEvent struct {
	kind  string
	meta  map[string]any
	other string // the generation that replaced it, or that it replaced
}

// goneKind is the event of a live version that is out of the way: archived
// where versions are kept, and deleted otherwise. A soft-deleted object is a
// deleted one.
func goneKind(b bucketRules) string {
	if b.versioned {
		return eventArchive
	}
	return eventDelete
}

// emit records an event under the store's lock, and deliver sends what was
// recorded once the lock is gone: a push subscription may read the object.
func (s *objectStore) emit(e objectEvent) {
	if s.notify != nil {
		s.events = append(s.events, e)
	}
}

func (s *objectStore) deliver() {
	s.mu.Lock()
	events := s.events
	s.events = nil
	s.mu.Unlock()
	for _, e := range events {
		s.notify(e)
	}
}

// storageAgent is the identity Cloud Storage publishes as.
func storageAgent() string {
	return "service-" + DefaultProjectNumber + "@gs-project-accounts.iam.gserviceaccount.com"
}

func (s *Server) mayPublish(topic string) *apiError {
	if !s.cfg.EnforceIAM {
		return nil
	}
	denial, _ := s.decide("serviceAccount:"+storageAgent(), "pubsub.topics.publish", topic, nil)
	return denial
}

// notifyObject publishes one event to every rule that asks for it.
func (s *Server) notifyObject(e objectEvent) {
	bucket, name := str(e.meta["bucket"]), str(e.meta["name"])
	b, doc, aerr := s.rulesOf(bucket)
	if aerr != nil {
		return
	}
	rules, _ := doc[notificationsField].([]any)
	for _, raw := range rules {
		rule := mapOf(raw)
		if kinds := stringList(rule["event_types"]); len(kinds) > 0 && !contains(kinds, e.kind) || !strings.HasPrefix(name, str(rule["object_name_prefix"])) {
			continue
		}
		attrs := map[string]string{}
		for k, v := range stringMap(rule["custom_attributes"]) {
			attrs[k] = v
		}
		attrs["notificationConfig"] = "projects/_/buckets/" + bucket + "/notificationConfigs/" + str(rule["id"])
		attrs["eventType"], attrs["payloadFormat"] = e.kind, str(rule["payload_format"])
		attrs["bucketId"], attrs["objectId"], attrs["objectGeneration"] = bucket, name, str(e.meta["generation"])
		attrs["eventTime"] = time.Now().UTC().Format("2006-01-02T15:04:05.000000Z")
		switch {
		case e.other == "":
		case e.kind == eventFinalize:
			attrs["overwroteGeneration"] = e.other
		default:
			attrs["overwrittenByGeneration"] = e.other
		}
		msg := message{Attributes: attrs}
		if attrs["payloadFormat"] == "JSON_API_V1" {
			shown := dropPrivate(cloneMap(e.meta))
			delete(shown, "acl")
			withoutHashes(shown)
			payload, _ := json.MarshalIndent(shown, "", "  ")
			msg.Data = base64.StdEncoding.EncodeToString(payload)
		}
		topic := lastSegment(str(rule["topic"]))
		if _, aerr := s.loadPubSub("topics", topic); aerr != nil || s.mayPublish(topic) != nil {
			s.noteNotification(b.name, topic)
			continue
		}
		s.fanOut(s.topicName(topic), msg, "")
	}
}

// noteNotification says in the feed why a rule published nothing.
func (s *Server) noteNotification(bucket, topic string) {
	s.bus.Publish(core.Event{Kind: "request", Action: "notify", Cloud: "gcp", Method: "POST", Path: s.topicName(topic),
		Note: "the notification of gs://" + bucket + " could not be published: the topic is gone, or " + storageAgent() + " may not publish to it"})
}

// serveNotifications is notificationConfigs.
func (s *Server) serveNotifications(w http.ResponseWriter, r *http.Request, bucket, id string) *apiError {
	doc, aerr := s.loadBucket(bucket)
	if aerr != nil {
		return aerr
	}
	rules, _ := doc[notificationsField].([]any)
	switch {
	case id == "" && r.Method == http.MethodGet:
		items := []any{}
		for _, raw := range rules {
			items = append(items, s.notificationDoc(bucket, mapOf(raw)))
		}
		writeJSON(w, http.StatusOK, map[string]any{"kind": "storage#notifications", "items": items})
		return nil
	case id == "" && r.Method == http.MethodPost:
		return s.addNotification(w, r, bucket)
	case id == "":
	case r.Method == http.MethodGet:
		for _, raw := range rules {
			if str(mapOf(raw)["id"]) == id {
				writeJSON(w, http.StatusOK, s.notificationDoc(bucket, mapOf(raw)))
				return nil
			}
		}
		return notFound("Notification %s not found", id)
	case r.Method == http.MethodDelete:
		_, aerr := s.rewriteBucket(bucket, func(doc map[string]any) *apiError {
			rules, _ := doc[notificationsField].([]any)
			kept := []any{}
			for _, raw := range rules {
				if str(mapOf(raw)["id"]) != id {
					kept = append(kept, raw)
				}
			}
			if len(kept) == len(rules) {
				return notFound("Notification %s not found", id)
			}
			doc[notificationsField] = kept
			return nil
		})
		if aerr == nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return aerr
	}
	return notFound("Nimbus does not implement %s on a notification", r.Method)
}

func (s *Server) addNotification(w http.ResponseWriter, r *http.Request, bucket string) *apiError {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	// Terraform sends the topic's plain name, and reads the long one back.
	topic := strings.TrimPrefix(str(body["topic"]), "//pubsub.googleapis.com/")
	name := lastSegment(topic)
	if topic != "projects/"+s.cfg.ProjectID+"/topics/"+name {
		return badRequest("Invalid topic %q: it is //pubsub.googleapis.com/projects/%s/topics/{name}", str(body["topic"]), s.cfg.ProjectID)
	}
	if _, aerr := s.loadPubSub("topics", name); aerr != nil {
		return aerr
	}
	if denial := s.mayPublish(name); denial != nil {
		return forbidden("The service account '%s' does not have permission to publish messages to the Cloud Pub/Sub topic '%s'", storageAgent(), str(body["topic"]))
	}
	format := str(body["payload_format"])
	if format != "JSON_API_V1" && format != "NONE" {
		return badRequest("payload_format is JSON_API_V1 or NONE, and not %q", format)
	}
	kinds := stringList(body["event_types"])
	for _, k := range kinds {
		switch k {
		case eventFinalize, eventMetadata, eventDelete, eventArchive:
		default:
			return badRequest("%q is not an event type", k)
		}
	}
	if len(mapOf(body["custom_attributes"])) > 10 {
		return badRequest("A notification has up to 10 custom attributes")
	}
	rule := map[string]any{"topic": "//pubsub.googleapis.com/" + topic, "payload_format": format}
	for _, field := range []string{"event_types", "custom_attributes", "object_name_prefix"} {
		if body[field] != nil {
			rule[field] = body[field]
		}
	}
	_, aerr := s.rewriteBucket(bucket, func(doc map[string]any) *apiError {
		rules, _ := doc[notificationsField].([]any)
		if len(rules) >= 100 {
			return badRequest("A bucket has up to 100 notification configurations")
		}
		for _, k := range []string{eventFinalize, eventMetadata, eventDelete, eventArchive} {
			n := 0
			for _, other := range append(rules[:len(rules):len(rules)], rule) {
				if of := stringList(mapOf(other)["event_types"]); len(of) == 0 || contains(of, k) {
					n++
				}
			}
			if n > 10 {
				return badRequest("A bucket has up to 10 notification configurations for %s", k)
			}
		}
		seq := decimalOf(doc[notificationSeq]) + 1
		rule["id"] = strconv.FormatInt(seq, 10)
		doc[notificationSeq] = rule["id"]
		doc[notificationsField] = append(rules[:len(rules):len(rules)], rule)
		return nil
	})
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.notificationDoc(bucket, rule))
	return nil
}

func (s *Server) notificationDoc(bucket string, rule map[string]any) map[string]any {
	doc := cloneMap(rule)
	id := str(rule["id"])
	doc["kind"] = "storage#notification"
	doc["selfLink"] = s.bucketLink(bucket) + "/notificationConfigs/" + id
	doc["etag"] = id
	return doc
}
