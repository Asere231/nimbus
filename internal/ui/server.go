// Package ui serves the visualizer: a small JSON API over the store plus a
// Server-Sent Events stream, and the static web app embedded in the binary
// (so it works fully offline, with no CDN).
package ui

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

//go:embed static
var static embed.FS

// Info describes the running emulators, shown in the UI header.
type Info struct {
	Version string            `json:"version"`
	Clouds  map[string]string `json:"clouds"` // cloud -> endpoint
	DataDir string            `json:"dataDir"`
}

// Handler returns the visualizer's HTTP handler. blobs and secrets may be
// nil, in which case those endpoints are simply not registered.
func Handler(store *core.Store, bus *core.Bus, info Info, blobs BlobBrowser, secrets SecretBrowser,
	logs LogBrowser, explainers map[string]Explainer) http.Handler {
	mux := http.NewServeMux()
	registerBlobRoutes(mux, blobs)
	registerSecretRoutes(mux, secrets)
	registerLogRoutes(mux, logs)
	registerAuthzRoutes(mux, store, explainers)
	registerQueueRoutes(mux, explainers)

	// The plan overlay, pushed in by `nimbus plan-view`. One at a time, in
	// memory: it describes what is about to happen, so it is worthless the
	// moment the apply runs and there is nothing to persist.
	var planMu sync.Mutex
	var plan *Overlay

	mux.HandleFunc("/api/plan", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			planMu.Lock()
			current := plan
			planMu.Unlock()
			if current == nil {
				writeJSON(w, map[string]any{"changes": []PlanChange{}})
				return
			}
			writeJSON(w, current)
		case http.MethodPost:
			var incoming Overlay
			if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
				http.Error(w, "bad plan: "+err.Error(), 400)
				return
			}
			planMu.Lock()
			plan = &incoming
			planMu.Unlock()
			writeJSON(w, map[string]any{"status": "loaded", "changes": len(incoming.Changes)})
		case http.MethodDelete:
			planMu.Lock()
			plan = nil
			planMu.Unlock()
			writeJSON(w, map[string]any{"status": "cleared"})
		default:
			http.Error(w, "GET, POST or DELETE", 405)
		}
	})

	sub, _ := fs.Sub(static, "static")
	mux.Handle("/", http.FileServer(http.FS(sub)))

	mux.HandleFunc("/api/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, info)
	})

	mux.HandleFunc("/api/resources", func(w http.ResponseWriter, r *http.Request) {
		cloud := r.URL.Query().Get("cloud")
		system := wantsSystem(r)
		list := store.List(func(res *core.Resource) bool {
			return (cloud == "" || res.Cloud == cloud) && (system || !res.System)
		})
		for i, res := range list {
			list[i] = res.Redacted()
		}
		writeJSON(w, list)
	})

	mux.HandleFunc("/api/resource", func(w http.ResponseWriter, r *http.Request) {
		res, err := store.Get(r.URL.Query().Get("id"))
		if err != nil {
			http.Error(w, "not found", 404)
			return
		}
		writeJSON(w, res.Redacted())
	})

	// Runs: the activity so far, grouped into bursts. The summaries are what
	// fills the timeline's run picker; a single run carries its events, which
	// is everything the browser needs to replay it.
	mux.HandleFunc("/api/runs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			markRun(w, r, bus)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "GET or POST", 405)
			return
		}
		runs := core.Runs(bus.AllEvents())
		out := make([]core.Run, 0, len(runs))
		for _, run := range runs {
			run.Events = nil
			out = append(out, run)
		}
		writeJSON(w, out)
	})

	mux.HandleFunc("/api/run", func(w http.ResponseWriter, r *http.Request) {
		events := bus.AllEvents()
		run, ok := core.FindRun(events, r.URL.Query().Get("id"))
		if !ok {
			http.Error(w, "no such run", 404)
			return
		}
		if wantsSystem(r) {
			run = run.WithSystem(events)
		}
		writeJSON(w, run)
	})

	mux.HandleFunc("/api/reset", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", 405)
			return
		}
		store.Reset()
		writeJSON(w, map[string]string{"status": "reset"})
	})

	// Live stream: replays recent history, then pushes every new event.
	// feedBacklog is how much history a newly connected browser is shown.
	// Enough to cover a `terraform apply` of any example -- the biggest is
	// about sixty events -- and small enough that a long-lived journal does
	// not flood a page that has just opened. The timeline is where the rest
	// of the history lives.
	const feedBacklog = 200

	mux.HandleFunc("/api/events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		// Subscribe FIRST, then seed: an event published between the two
		// is queued on the channel rather than lost, so the worst case is
		// a line shown twice instead of one missing.
		ch, _, cancel := bus.Subscribe()
		defer cancel()

		// Seeded from the journal when there is one, not from the bus's
		// in-memory ring, which a new process starts empty -- the feed used
		// to say nothing had ever happened after a restart while the
		// timeline beside it replayed everything. Snapshots are excluded by
		// RecentEvents: a restart is not something that happened.
		//
		// Seeded from ONE source. Every published event is in both the ring
		// and the journal, so sending both would double every line.
		system := wantsSystem(r)
		history := bus.RecentWithoutSystem
		if system {
			history = bus.RecentEvents
		}
		for _, e := range history(feedBacklog) {
			send(w, e)
		}
		flusher.Flush()

		ping := time.NewTicker(20 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case e := <-ch:
				if e.System && !system {
					continue
				}
				send(w, e)
				flusher.Flush()
			case <-ping.C:
				fmt.Fprint(w, ": ping\n\n")
				flusher.Flush()
			}
		}
	})

	return sameSiteWrites(mux)
}

// sameSiteWrites refuses a write that another web page made the browser send.
// Any page can POST to localhost, and a Reset deletes everything and stops what
// runs. A browser says where a request comes from, in Sec-Fetch-Site or, on
// plain http to another machine, only in Origin. curl and the nimbus commands
// send neither, and are let through.
func sameSiteWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			site, origin := r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin")
			foreign := site != "" && site != "same-origin" && site != "none"
			if origin != "" {
				u, err := url.Parse(origin)
				foreign = foreign || err != nil || !strings.EqualFold(u.Host, r.Host)
			}
			if foreign {
				http.Error(w, "this request came from another web page, and only Nimbus's own page may change anything here", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// wantsSystem is whether a page asked for the clusters' own machinery too:
// kube-system and its two neighbours. It is left out everywhere otherwise, so
// that a count is of what somebody made.
func wantsSystem(r *http.Request) bool { return r.URL.Query().Get("system") == "1" }

func send(w http.ResponseWriter, e core.Event) {
	data, _ := json.Marshal(e)
	fmt.Fprintf(w, "id: %d\ndata: %s\n\n", e.Seq, data)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
