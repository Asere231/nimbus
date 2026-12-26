package gcp

import (
	"encoding/json"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// QueuesNow is what every Pub/Sub subscription holds, for the visualizer. A
// topic holds nothing for anybody: each subscription has a copy of its own.
func (s *Server) QueuesNow() []core.Waiting {
	out := []core.Waiting{}
	for _, r := range s.store.List(func(r *core.Resource) bool { return r.Type == TypeSubscription }) {
		var body map[string]any
		if json.Unmarshal(r.Body, &body) != nil {
			continue
		}
		ready, held := s.messages.waiting(r.ID, policyOf(body), time.Now())
		out = append(out, core.Waiting{ID: r.ID, Ready: ready, Held: held})
	}
	return out
}

// waiting counts the messages nobody has acknowledged: those a pull would find,
// and those out on a lease or waiting for a retry.
func (m *messageStore) waiting(sub string, p leasePolicy, now time.Time) (ready, held int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, q := range m.tidyLocked(sub, p, now) {
		switch {
		case q.acked:
		case q.leaseUntil.After(now) || q.retryAt.After(now):
			held++
		default:
			ready++
		}
	}
	return ready, held
}
