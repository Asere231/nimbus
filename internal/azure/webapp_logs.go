package azure

import (
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// The log stream of a site, which is what `az webapp log tail` reads:
// GET {site}.scm.{suffix}/logstream, for a code site, a container site and a
// function app.
//
// What it sends is the container's own output. On App Service that is what a
// Linux app's log is too; Nimbus does not read /home/LogFiles, has no archive
// for `az webapp log download`, and does not send the minute's "No new trace".
// The first two lines are Kudu's, and ten lines of what there was before is
// Kudu's number.

const logTailLines = 10

// isLogStream reports the paths az asks for: /logstream, and under it the
// provider that --provider names. There is one log here whatever it names.
func isLogStream(path string) bool {
	p := strings.ToLower(strings.TrimPrefix(path, "/api"))
	return p == "/logstream" || strings.HasPrefix(p, "/logstream/")
}

// serveLogStream sends a site's log until the client leaves, the site goes or
// is stopped, or Nimbus stops. A deploy or a restart puts a new container in
// the old one's place, and the stream goes on with that one.
func (s *Server) serveLogStream(w http.ResponseWriter, r *http.Request, site *core.Resource) string {
	if r.Method != http.MethodGet {
		writeError(w, 405, "MethodNotAllowed", "The log stream answers GET only.")
		return "log stream of " + site.Name + ": method"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(200)
	rc := http.NewResponseController(w)
	say := func(lines ...string) {
		writeLogLines(w, lines, true)
		_ = rc.Flush()
	}
	say(time.Now().UTC().Format("2006-01-02T15:04:05")+"  Welcome, you are now connected to log-streaming service.",
		"Starting Log Tail -n 10 of existing logs ----")

	container := s.funcapps.ContainerName(site.ID, site.Name)
	docker := s.funcapps.Docker()
	following, sent := "", 0
	stopping := s.streamsStopping()
	tick := time.NewTicker(logStreamPoll)
	defer tick.Stop()
	for first := true; ; first = false {
		now, err := s.store.Get(site.ID)
		if err != nil {
			say("The site was deleted.")
			return "log stream of " + site.Name
		}
		// Before the stopped line: what the app said last is still there
		// while a stop is being carried out.
		if c, err := docker.Inspect(r.Context(), container); err == nil {
			if c.ID != following {
				following, sent = c.ID, 0
			}
			if out, err := docker.Logs(r.Context(), container, time.Time{}); err == nil {
				lines := logLines(out)
				if first {
					sent = max(len(lines)-logTailLines, 0)
				}
				if len(lines) > sent {
					say(lines[sent:]...)
					sent = len(lines)
				}
			}
		}
		if siteStopped(appBody(now)) {
			// App Service's own behaviour here was not found written down:
			// saying so and ending is Nimbus's choice.
			say("The site is stopped. `az webapp start` starts it.")
			return "log stream of " + site.Name + ": stopped"
		}
		select {
		case <-r.Context().Done():
			return "log stream of " + site.Name
		case <-stopping:
			return "log stream of " + site.Name
		case <-tick.C:
		}
	}
}
