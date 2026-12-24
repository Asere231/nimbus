package gcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Snapshots and seek (docs.cloud.google.com/pubsub/docs/replay-overview, read
// 2026-12-24). A snapshot holds what was unacknowledged on a subscription when
// it was taken and everything published to the topic since, so it is a queue
// of its own that nobody pulls from.

const (
	TypeSnapshot = "pubsub.googleapis.com/Snapshot"

	snapshotLife    = 7 * day
	snapshotMinLife = time.Hour
)

func (s *Server) snapshotName(name string) string {
	return "projects/" + s.cfg.ProjectID + "/snapshots/" + name
}

func (s *Server) createSnapshot(w http.ResponseWriter, r *http.Request, name string) *apiError {
	var req map[string]any
	if err := readJSON(r, &req); err != nil {
		return badRequest("%v", err)
	}
	sub := str(req["subscription"])
	id := s.snapshotName(name)
	s.pubsubMu.Lock()
	defer s.pubsubMu.Unlock()
	if s.store.Exists(id) {
		return errorf(http.StatusConflict, "alreadyExists", "ALREADY_EXISTS", "Resource already exists in the project (resource=%s).", name)
	}
	from, aerr := s.loadPubSub("subscriptions", lastSegment(sub))
	if aerr != nil {
		return aerr
	}
	if from["detached"] == true || str(from["topic"]) == deletedTopic {
		return detachedError(sub)
	}
	// Nothing is published between the backlog being read and the snapshot
	// being there to receive.
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	backlog := s.messages.unacked(s.subscriptionName(lastSegment(sub)), policyOf(from))
	now := time.Now()
	expires := now.Add(snapshotLife)
	if len(backlog) > 0 {
		oldest, _ := parsedTime(backlog[0].PublishTime)
		expires = oldest.Add(snapshotLife)
	}
	if expires.Before(now.Add(snapshotMinLife)) {
		return errorf(http.StatusBadRequest, "failedPrecondition", "FAILED_PRECONDITION",
			"The backlog of %s is too old: the snapshot would expire in less than an hour", lastSegment(sub))
	}
	body := map[string]any{"name": id, "topic": from["topic"], "expireTime": expires.UTC().Format("2006-01-02T15:04:05.000Z")}
	if req["labels"] != nil {
		body["labels"] = req["labels"]
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return internalError(err)
	}
	s.messages.set(id, backlog)
	s.store.Put(&core.Resource{Cloud: "gcp", ID: id, Type: TypeSnapshot, Name: name, ParentID: str(from["topic"]), Backing: "real", Body: raw})
	writeJSON(w, http.StatusOK, body)
	return nil
}

// seek rewinds a subscription, or winds it on, to a time or to a snapshot.
func (s *Server) seek(r *http.Request, sub string, body, req map[string]any) *apiError {
	if body["detached"] == true {
		return detachedError(sub)
	}
	p, filter := policyOf(body), filterOf(body)
	if name := str(req["snapshot"]); name != "" {
		snapshot, aerr := s.loadPubSub("snapshots", lastSegment(name))
		if aerr != nil {
			return aerr
		}
		if aerr := s.mayAlso(r, "pubsub.snapshots.seek", lastSegment(name)); aerr != nil {
			return aerr
		}
		if snapshot["topic"] != body["topic"] {
			return badRequest("The snapshot %s is of another topic than the subscription %s", lastSegment(name), lastSegment(sub))
		}
		held := s.messages.unacked(s.snapshotName(lastSegment(name)), leasePolicy{})
		pending := map[string]bool{}
		for _, msg := range held {
			pending[msg.ID] = filter.matches(msg.Attributes)
		}
		s.messages.seek(sub, p, held, func(msg message) bool { return pending[msg.ID] })
	} else {
		at, ok := parsedTime(req["time"])
		if !ok {
			return badRequest("A seek needs a time or a snapshot")
		}
		s.messages.seek(sub, p, s.messages.unacked(str(body["topic"]), leasePolicy{}), func(msg message) bool {
			t, _ := parsedTime(msg.PublishTime)
			return !t.Before(at) && filter.matches(msg.Attributes)
		})
	}
	s.wakePusher(sub)
	return nil
}

// detach takes a subscription off its topic, with its backlog.
func (s *Server) detach(sub string) *apiError {
	if aerr := s.updateSubscription(sub, func(body map[string]any) { body["detached"] = true }); aerr != nil {
		return aerr
	}
	s.messages.set(sub, nil)
	return nil
}

func (s *Server) updateSubscription(sub string, change func(body map[string]any)) *apiError {
	err := s.store.Update(sub, func(body map[string]any) error { change(body); return nil })
	if errors.Is(err, core.ErrNotFound) {
		return notFound("Resource not found (resource=%s).", lastSegment(sub))
	}
	if err != nil {
		return internalError(err)
	}
	return nil
}

// sweepPubSub drops snapshots that have expired and messages a topic or a
// subscription no longer keeps.
func (s *Server) sweepPubSub(now time.Time) {
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Type == TypeSnapshot || r.Type == TypeTopic || r.Type == TypeSubscription
	}) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) != nil {
			continue
		}
		if res.Type == TypeSnapshot {
			if at, ok := parsedTime(body["expireTime"]); ok && !now.Before(at) {
				_, _ = s.store.Delete(res.ID)
				s.messages.drop(res.ID)
			}
			continue
		}
		if res.Type == TypeTopic && str(body["messageRetentionDuration"]) == "" {
			s.messages.drop(res.ID)
			continue
		}
		s.messages.tidy(res.ID, policyOf(body), now)
	}
}
