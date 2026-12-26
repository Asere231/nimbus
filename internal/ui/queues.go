package ui

import (
	"net/http"

	"github.com/Asere231/nimbus/internal/core"
)

// QueueCounter is a cloud that knows how many messages wait in its queues.
type QueueCounter interface{ QueuesNow() []core.Waiting }

// registerQueueRoutes serves /api/queues: every queue and subscription with
// what it holds now, the empty ones too. One that is not in the list has no
// number, and the page must not show it as empty.
func registerQueueRoutes(mux *http.ServeMux, clouds map[string]Explainer) {
	mux.HandleFunc("/api/queues", func(w http.ResponseWriter, _ *http.Request) {
		out := []core.Waiting{}
		for _, c := range clouds {
			if q, ok := c.(QueueCounter); ok {
				out = append(out, q.QueuesNow()...)
			}
		}
		writeJSON(w, out)
	})
}
