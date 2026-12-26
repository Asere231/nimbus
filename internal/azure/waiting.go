package azure

import (
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// QueuesNow is what every storage queue, Service Bus queue and Service Bus
// subscription holds, for the visualizer. ARM's activeMessageCount counts a
// message somebody has locked as active; here it is held.
func (s *Server) QueuesNow() []core.Waiting {
	out, now := []core.Waiting{}, time.Now()
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeStorageQueue) || eq(r.Type, typeSBQueue) || eq(r.Type, typeSBSubscription)
	}) {
		w := core.Waiting{ID: r.ID}
		if eq(r.Type, typeStorageQueue) {
			account := s.storage.Store().Account(segmentAfter(r.ID, "storageAccounts"))
			if account == nil {
				continue
			}
			q := account.Queue(r.Name)
			if q == nil {
				continue // nothing keeps its messages, so there is no number
			}
			w.Ready, w.Held = q.Counts(now)
		} else {
			c := s.busBroker.Counts(r.ID, now)
			w.Ready, w.Held, w.Dead = c.Active-c.Held, c.Held+c.Scheduled, c.DeadLetter
		}
		out = append(out, w)
	}
	return out
}

// segmentAfter is the part of an ID that follows a name, in any casing.
func segmentAfter(id, name string) string {
	parts := strings.Split(id, "/")
	for i := 0; i+1 < len(parts); i++ {
		if eq(parts[i], name) {
			return parts[i+1]
		}
	}
	return ""
}
