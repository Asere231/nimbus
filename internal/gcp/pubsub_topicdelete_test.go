package gcp

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// Google's reference for projects.topics.delete (read 2026-12-12): "Existing
// subscriptions to this topic are not deleted, but their `topic` field is set
// to `_deleted-topic_`", and a topic created again under the name is "an
// entirely new topic with none of the old configuration or subscriptions".
// The delete-topic guide adds that the backlog "is available for subscribers".
// Nimbus deleted the subscriptions with the topic, because the graph nests
// them under it and a delete takes what is nested.
func TestASubscriptionOutlivesItsTopic(t *testing.T) {
	dir := t.TempDir()
	s, store := newPubsubServer(t, dir, nil)
	makeTopicAndSub(t, s)
	must(t, s, http.MethodPost, subPath+":setIamPolicy",
		`{"policy":{"bindings":[{"role":"roles/pubsub.subscriber","members":["user:a@example.com"]}]}}`)
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages":[{"data":"b2xk"}]}`)
	before := must(t, s, http.MethodGet, subPath, "")
	must(t, s, http.MethodDelete, topicPath, "")

	if rec, _ := call(t, s, http.MethodGet, topicPath, ""); rec.Code != http.StatusNotFound {
		t.Errorf("the topic answers %d", rec.Code)
	}
	after := must(t, s, http.MethodGet, subPath, "")
	if after["topic"] != "_deleted-topic_" {
		t.Errorf("topic = %v, want _deleted-topic_", after["topic"])
	}
	// `detached` is another thing, with no backlog and refused pulls.
	if _, there := after["detached"]; there {
		t.Errorf("the subscription says it is detached: %v", after)
	}
	before["topic"], after["topic"] = nil, nil
	if a, b := asJSON(t, before), asJSON(t, after); a != b {
		t.Errorf("more than the topic changed:\n%s\n%s", a, b)
	}

	// Its place in the graph is the project, which is there.
	subID := "projects/nimbus-local/subscriptions/" + lastSegment(subPath)
	r, err := store.Get(subID)
	if err != nil || r.ParentID != s.projectSelfLink() || r.Deleting {
		t.Fatalf("stored as %+v (%v), want it under the project", r, err)
	}
	if list := must(t, s, http.MethodGet, "/v1/projects/nimbus-local/subscriptions", ""); len(list["subscriptions"].([]any)) != 1 {
		t.Errorf("the list says %v", list)
	}

	// A new topic of that name does not have it back, and what was already
	// there can still be pulled, by a later Nimbus too.
	must(t, s, http.MethodPut, topicPath, `{}`)
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages":[{"data":"bmV3"}]}`)
	s.messages.flush()
	again, _ := newPubsubServer(t, dir, store)
	got := pullMessages(t, again)
	if len(got) != 1 || got[0].(map[string]any)["message"].(map[string]any)["data"] != "b2xk" {
		t.Fatalf("pulled %v, want the one message from before", got)
	}

	// Deleting the new topic leaves it alone, and it can be deleted itself.
	must(t, again, http.MethodDelete, topicPath, "")
	must(t, again, http.MethodDelete, subPath, "")
	if rec, _ := call(t, again, http.MethodGet, subPath, ""); rec.Code != http.StatusNotFound {
		t.Errorf("the deleted subscription answers %d", rec.Code)
	}
}

// The graph hears that the subscription moved, before its topic goes.
func TestATopicDeleteAnnouncesWhatItKept(t *testing.T) {
	s, _ := newPubsubServer(t, "", nil)
	makeTopicAndSub(t, s)
	must(t, s, http.MethodDelete, topicPath, "")
	var last []core.Event
	for _, e := range s.bus.History() {
		if e.Kind == "resource" {
			last = append(last, e)
		}
	}
	last = last[len(last)-2:]
	if last[0].Action != "update" || last[0].ResourceType != TypeSubscription || last[0].ParentID != s.projectSelfLink() ||
		last[1].Action != "delete" || last[1].ResourceType != TypeTopic {
		t.Errorf("announced %+v", last)
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
