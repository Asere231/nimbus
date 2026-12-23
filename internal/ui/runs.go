package ui

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/Asere231/nimbus/internal/core"
)

// maxRunName is far more than a command's first words, and stops a request
// from filling the journal.
const maxRunName = 200

// RunMarkRequest is what `nimbus run` posts to /api/runs: once before the
// command starts, and once after it with the mark the first call answered and
// the exit status in it.
type RunMarkRequest struct {
	Action string       `json:"action"` // start or end
	Run    core.RunMark `json:"run"`
}

func markRun(w http.ResponseWriter, r *http.Request, bus *core.Bus) {
	var req RunMarkRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "bad run mark: "+err.Error(), 400)
		return
	}
	m := req.Run
	switch {
	case m.Name == "" || len(m.Name) > maxRunName:
		http.Error(w, "a run needs a name of 1 to 200 characters", 400)
	case req.Action == "start":
		writeJSON(w, bus.StartRun(m.Name))
	case req.Action != "end":
		http.Error(w, "action must be start or end", 400)
	case m.ID == "" || len(m.ID) > maxRunName || m.Start.IsZero() || m.Exit == nil:
		http.Error(w, "the end of a run needs the id and start it was given, and an exit status", 400)
	default:
		bus.EndRun(m, *m.Exit)
		writeJSON(w, m)
	}
}
