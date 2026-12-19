package gcp

import (
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A subscription's backlog survives a restart with --persist.
//
// Before this it did not, and the failure was the quiet kind: publish,
// restart Nimbus, pull, and the subscription is empty -- which is
// indistinguishable from nothing ever having been published. Real Pub/Sub
// keeps an unacknowledged message for seven days by default.

// newPubsubServer builds a server whose message store writes to dir, and
// returns the store too, so a "restart" can share it the way a reloaded
// state file would.
func newPubsubServer(t *testing.T, dir string, store *core.Store) (*Server, *core.Store) {
	t.Helper()
	bus := core.NewBus(100)
	if store == nil {
		var err error
		store, err = core.NewStore(bus, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	s := New(Config{PublicURL: base, DataDir: dir}, store, bus)
	f := docker.NewFakeFor(t)
	f.Unavailable = true
	s.UseDocker(f)
	return s, store
}

func makeTopicAndSub(t *testing.T, s *Server) {
	t.Helper()
	must(t, s, http.MethodPut, topicPath, `{}`)
	must(t, s, http.MethodPut, subPath,
		`{"topic": "projects/nimbus-local/topics/nimbus-events"}`)
}

func pullMessages(t *testing.T, s *Server) []any {
	t.Helper()
	doc := must(t, s, http.MethodPost, subPath+":pull", `{"maxMessages": 10}`)
	received, _ := doc["receivedMessages"].([]any)
	return received
}

func TestASubscriptionsBacklogSurvivesARestart(t *testing.T) {
	dir := t.TempDir()

	s, store := newPubsubServer(t, dir, nil)
	makeTopicAndSub(t, s)
	must(t, s, http.MethodPost, topicPath+":publish",
		`{"messages": [{"data": "`+base64.StdEncoding.EncodeToString([]byte("before the restart"))+`"}]}`)

	// Driven directly: the flush is on a three-second ticker in
	// production, and a test that waited for it would be slow and still
	// be a timing guess.
	s.messages.flush()

	entries, err := os.ReadDir(filepath.Join(dir, "pubsub"))
	if err != nil {
		t.Fatalf("no pubsub directory: %v", err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), subFileSuffix) {
		t.Fatalf("expected one %s file, got %v", subFileSuffix, entries)
	}
	// A subscription name is projects/{p}/subscriptions/{s}, so without
	// fsname the file name would be a path.
	if strings.Contains(entries[0].Name(), "/") {
		t.Errorf("the file name is a path: %q", entries[0].Name())
	}

	// The restart: a second server over the same directory AND the same
	// resource store, because the backlog is only restored for a
	// subscription that still exists.
	next, _ := newPubsubServer(t, dir, store)
	received := pullMessages(t, next)
	if len(received) != 1 {
		t.Fatalf("after the restart the subscription holds %d messages, want 1", len(received))
	}
	msg, _ := received[0].(map[string]any)
	inner, _ := msg["message"].(map[string]any)
	data, _ := inner["data"].(string)
	raw, _ := base64.StdEncoding.DecodeString(data)
	if string(raw) != "before the restart" {
		t.Errorf("the message came back as %q", raw)
	}
}

// A LEASE must not survive, and a delivery count must.
//
// A lease says somebody is holding a delivery. After a restart nobody is:
// the puller's connection died with the process, which is exactly the
// case real Pub/Sub redelivers. Persisting one would hide a message for a
// client that no longer exists. The delivery COUNT is a property of the
// message rather than of whoever held it, so it carries over.
func TestALeaseDoesNotSurviveARestartButTheDeliveryCountDoes(t *testing.T) {
	dir := t.TempDir()

	s, store := newPubsubServer(t, dir, nil)
	makeTopicAndSub(t, s)
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages": [{"data": "aGk="}]}`)

	// Pull without acknowledging, so the message is leased.
	if got := pullMessages(t, s); len(got) != 1 {
		t.Fatalf("the first pull returned %d messages", len(got))
	}
	// A second pull sees nothing, because the lease is held.
	if got := pullMessages(t, s); len(got) != 0 {
		t.Fatalf("a leased message was handed out twice: %d", len(got))
	}
	s.messages.flush()

	next, _ := newPubsubServer(t, dir, store)
	got := pullMessages(t, next)
	if len(got) != 1 {
		t.Fatalf("after the restart the leased message is not available: %d", len(got))
	}
	msg, _ := got[0].(map[string]any)
	// deliveryAttempt counts this pull as the second, because the count
	// carried over while the lease did not.
	if attempt, ok := msg["deliveryAttempt"].(float64); ok && attempt < 2 {
		t.Errorf("deliveryAttempt = %v after a restart, want the count to carry over", attempt)
	}
}

// Acknowledging removes a message from disk too, or it would come back.
func TestAnAcknowledgedMessageDoesNotComeBack(t *testing.T) {
	dir := t.TempDir()

	s, store := newPubsubServer(t, dir, nil)
	makeTopicAndSub(t, s)
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages": [{"data": "aGk="}]}`)

	received := pullMessages(t, s)
	if len(received) != 1 {
		t.Fatalf("pull returned %d", len(received))
	}
	msg, _ := received[0].(map[string]any)
	ackID, _ := msg["ackId"].(string)

	// Flushed BEFORE the ack, so the message is genuinely on disk and the
	// ack is the only thing that can remove it. Without this the pull's
	// own dirty mark carried the whole change and the test passed with
	// `ack` marking nothing -- it would then have taken a flush landing
	// between the pull and the ack, which is exactly what the timer does
	// in production.
	s.messages.flush()

	must(t, s, http.MethodPost, subPath+":acknowledge", `{"ackIds": ["`+ackID+`"]}`)
	s.messages.flush()

	next, _ := newPubsubServer(t, dir, store)
	if got := pullMessages(t, next); len(got) != 0 {
		t.Errorf("an acknowledged message came back after a restart: %d", len(got))
	}
}

// Deleting a subscription takes its backlog with it, or one created again
// under the same name would inherit the previous one's messages.
func TestADeletedSubscriptionLeavesNoBacklog(t *testing.T) {
	dir := t.TempDir()

	s, _ := newPubsubServer(t, dir, nil)
	makeTopicAndSub(t, s)
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages": [{"data": "aGk="}]}`)
	s.messages.flush()

	if rec, _ := call(t, s, http.MethodDelete, subPath, ""); rec.Code != 200 {
		t.Fatalf("deleting the subscription: %d %s", rec.Code, rec.Body)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "pubsub"))
	if err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), subFileSuffix) {
				t.Errorf("deleting the subscription left %s behind", e.Name())
			}
		}
	}
}

// Nothing is written without --persist, which is what every mode used to
// do.
func TestWithoutPersistNoBacklogFilesAreWritten(t *testing.T) {
	s, _ := newPubsubServer(t, "", nil)
	makeTopicAndSub(t, s)
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages": [{"data": "aGk="}]}`)
	s.messages.flush() // a no-op, and must not panic

	if s.messages.dir != "" {
		t.Errorf("the message store has a directory without --persist: %q", s.messages.dir)
	}
	if got := pullMessages(t, s); len(got) != 1 {
		t.Errorf("in-memory Pub/Sub stopped working: %d messages", len(got))
	}
}
