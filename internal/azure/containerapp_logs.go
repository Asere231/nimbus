package azure

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// What `az containerapp logs show` needs, and what Nimbus answers.
//
// Read from az 2.90.0's containerapp module (_validators.py, custom.py,
// _clients.py) and measured on 2026-12-05. For the default console logs,
// az:
//
//  1. reads the app, then its environment;
//  2. lists GET .../revisions/{latestRevisionName}/replicas and takes
//     replicas[0].name, refusing "Could not find a replica for this app"
//     on an empty list;
//  3. reads GET .../revisions/{name} for properties.template.containers[0].name;
//  4. POSTs .../getAuthToken and reads properties.token;
//  5. cuts eventStreamEndpoint at /subscriptions/ and GETs
//     {base}/subscriptions/{sub}/resourceGroups/{rg}/containerApps/{app}/
//     revisions/{rev}/replicas/{replica}/containers/{container}/logstream
//     with follow, output (json by default) and tailLines (20 by default),
//     the token as a bearer, and prints each line -- through json.loads
//     unless --format text.
//
// `--type system` skips steps 2 and 3 and GETs .../containerApps/{app}/
// eventstream instead.
//
// Before this, step 2 answered `{"value":[]}` (az exit 3) and step 4
// answered `{}` (KeyError: 'properties').

const containerAppStreamPrefix = "/_nimbus/containerapps/"

// revisionsType and replicasType are what parseTarget makes of a revision
// read and of a revision's replica list.
const (
	typeContainerAppRevision = typeContainerApp + "/revisions"
	typeContainerAppReplicas = typeContainerApp + "/revisions/replicas"
)

// isContainerAppRevisionView says whether a request is one of the two
// revision reads az makes. Neither is a stored resource: a revision is the
// app's template as it is running, and a replica is a running container.
func isContainerAppRevisionView(r *http.Request, t target) bool {
	if r.Method != http.MethodGet {
		return false
	}
	return (t.Kind == "resource" && eq(t.Type, typeContainerAppRevision)) ||
		(t.Kind == "collection" && eq(t.Type, typeContainerAppRevision)) ||
		(t.Kind == "resource" && eq(t.Type, typeContainerAppReplicas)) ||
		(t.Kind == "collection" && eq(t.Type, typeContainerAppReplicas) && eq(t.Action, "replicas"))
}

func (s *Server) handleContainerAppRevisionView(w http.ResponseWriter, t target) string {
	// A revision's id is the app's id plus /revisions/{name}; a replica's
	// parent is its revision; the replica list's target carries the
	// revision's id.
	if t.Kind == "collection" && eq(t.Type, typeContainerAppRevision) {
		s.listRevisions(w, t)
		return "container app revisions"
	}
	revID := t.ID
	replicaRead := t.Kind == "resource" && eq(t.Type, typeContainerAppReplicas)
	switch {
	case replicaRead:
		revID = t.ParentID
	case t.Kind == "resource":
		revID = t.ParentID + "/revisions/" + t.Name
	}
	app, rev, ok := s.containerAppRevision(revID)
	if !ok {
		writeError(w, 404, "ResourceNotFound", "The container app revision %q was not found.", revID)
		return "container app revision not found"
	}
	revisionID := app.ID + "/revisions/" + rev
	if replicaRead {
		// az reads the replica it picked to check it exists and to match
		// the container name (_validators.py _validate_replica_exists,
		// _validate_container_exists), with a trailing slash.
		for _, rep := range s.containerAppReplicas(app, rev) {
			if eq(rep.name, t.Name) {
				writeJSON(w, 200, replicaJSON(app, revisionID, rep))
				return "container app replica"
			}
		}
		writeError(w, 404, "ResourceNotFound", "The revision %s has no running replica %q.", rev, t.Name)
		return "container app replica not found"
	}
	if t.Kind == "resource" {
		writeJSON(w, 200, s.revisionJSON(app, rev, revisionID))
		return "container app revision"
	}
	value := []any{}
	for _, rep := range s.containerAppReplicas(app, rev) {
		value = append(value, replicaJSON(app, revisionID, rep))
	}
	writeJSON(w, 200, map[string]any{"value": value})
	return "container app replicas"
}

// listRevisions answers the one revision an app has here. Until 2026-12-19 the
// list was empty while the app named its latest revision.
func (s *Server) listRevisions(w http.ResponseWriter, t target) {
	id := t.ID
	if i := strings.LastIndex(strings.ToLower(id), "/revisions"); i > 0 {
		id = id[:i]
	}
	app, err := s.store.Get(id)
	if err != nil || !eq(app.Type, typeContainerApp) {
		writeError(w, 404, "ResourceNotFound", "The container app %q was not found.", id)
		return
	}
	rev := str(appProperties(app)["latestRevisionName"])
	writeJSON(w, 200, map[string]any{"value": []any{s.revisionJSON(app, rev, app.ID+"/revisions/"+rev)}})
}

// replicaJSON lists the replica's main container and its own sidecars, by
// their template names: az matches --container against this list before
// it asks for a stream (_validators.py _validate_container_exists), and
// refused a sidecar with "Could not find container" while only the main
// container was here.
func replicaJSON(app *core.Resource, revisionID string, rep appReplica) map[string]any {
	containers := []any{map[string]any{
		"name": mainContainerName(app), "ready": true, "runningState": "Running",
	}}
	for _, side := range rep.sidecars {
		containers = append(containers, map[string]any{
			"name": side.Name, "ready": true, "runningState": "Running",
		})
	}
	return map[string]any{
		"id":   revisionID + "/replicas/" + rep.name,
		"name": rep.name,
		"type": typeContainerAppReplicas,
		"properties": map[string]any{
			"runningState": "Running",
			"containers":   containers,
		},
	}
}

// containerAppRevision finds the app a revision id names, and the
// revision's name in the casing the app reports. Only the latest revision
// exists: Nimbus runs one revision per app (see beforeContainerAppPut).
func (s *Server) containerAppRevision(revID string) (*core.Resource, string, bool) {
	i := strings.LastIndex(strings.ToLower(revID), "/revisions/")
	if i < 0 {
		return nil, "", false
	}
	app, err := s.store.Get(revID[:i])
	if err != nil || !eq(app.Type, typeContainerApp) {
		return nil, "", false
	}
	props := appProperties(app)
	latest := str(props["latestRevisionName"])
	if latest == "" || !eq(latest, revID[i+len("/revisions/"):]) {
		return nil, "", false
	}
	return app, latest, true
}

func (s *Server) revisionJSON(app *core.Resource, rev, id string) map[string]any {
	props := appProperties(app)
	running := "Stopped"
	replicas := len(s.containerAppReplicas(app, rev))
	if replicas > 0 {
		running = "Running"
	}
	return map[string]any{
		"id":   id,
		"name": rev,
		"type": typeContainerAppRevision,
		"properties": map[string]any{
			"active":            !revisionInactive(app),
			"fqdn":              props["latestRevisionFqdn"],
			"template":          props["template"],
			"provisioningState": "Provisioned",
			"runningState":      running,
			"replicas":          replicas,
			"trafficWeight":     100,
		},
	}
}

// appBody decodes a stored app; a body that does not decode reads as empty.
func appBody(app *core.Resource) map[string]any {
	var body map[string]any
	_ = json.Unmarshal(app.Body, &body)
	return body
}

func appProperties(app *core.Resource) map[string]any {
	props, _ := appBody(app)["properties"].(map[string]any)
	return props
}

type appReplica struct {
	name      string
	container string // the Docker container behind its main container
	sidecars  []run.Sidecar
}

// containerAppReplicas is one replica per running copy of the app's
// container group. The names are DERIVED -- az lists them and then names
// one in a URL, so they must not change between the two reads -- in the
// shape real Azure uses, `{revision}-{suffix}`. An app the engine is not
// running has none, which makes az's own "Could not find a replica" true.
func (s *Server) containerAppReplicas(app *core.Resource, rev string) []appReplica {
	svc := s.apps.Get(app.ID)
	if svc == nil || svc.Container == "" {
		return nil
	}
	groups := []run.Replica{{Container: svc.Container, Sidecars: svc.Sidecars}}
	groups = append(groups, svc.Extra...)
	out := make([]appReplica, 0, len(groups))
	for _, g := range groups {
		// From the container's name, which a replica keeps while others
		// come and go, and over a restart.
		name := rev + "-" + k3s.StableHex(g.Container, 5)
		out = append(out, appReplica{name: name, container: g.Container, sidecars: g.Sidecars})
	}
	return out
}

// mainContainerName is the template's first container, the one the engine
// runs as each replica's main container; the others are its sidecars.
func mainContainerName(app *core.Resource) string {
	props := appProperties(app)
	template, _ := props["template"].(map[string]any)
	containers, _ := template["containers"].([]any)
	if len(containers) == 0 {
		return ""
	}
	c, _ := containers[0].(map[string]any)
	return str(c["name"])
}

// getAuthToken answers the token the log stream is read with. It is an
// HMAC of the app's id under a key made when this process started, so it
// is stable for as long as the process lives -- az asks for a fresh one
// on every command, so a restart costs nothing -- and cannot be computed
// by anyone who has not been handed it by ARM. The expiry is a real time
// an hour out; nothing checks it, as nothing here checks an Entra token's.
func (s *Server) logStreamAuthToken(app *core.Resource) map[string]any {
	return map[string]any{
		"id":       app.ID + "/getAuthToken",
		"name":     app.Name,
		"type":     app.Type + "/getAuthToken",
		"location": appBody(app)["location"],
		"properties": map[string]any{
			"token":   s.logStreamToken(app.ID),
			"expires": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		},
	}
}

var (
	logTokenOnce sync.Once
	logTokenKey  []byte
)

func (s *Server) logStreamToken(appID string) string {
	logTokenOnce.Do(func() {
		logTokenKey = make([]byte, 32)
		if _, err := rand.Read(logTokenKey); err != nil {
			panic("azure: no randomness for the log stream key: " + err.Error())
		}
	})
	mac := hmac.New(sha256.New, logTokenKey)
	mac.Write([]byte(strings.ToLower(appID)))
	return hex.EncodeToString(mac.Sum(nil))
}

// serveContainerAppStream answers what az reads at eventStreamEndpoint.
// It is routed ahead of ARM authorization, because its credential is the
// getAuthToken bearer rather than an Entra token -- and getAuthToken
// itself is an ordinary ARM action, authorized like any other.
func (s *Server) serveContainerAppStream(w http.ResponseWriter, r *http.Request) string {
	if r.Method != http.MethodGet {
		writeError(w, 405, "MethodNotAllowed", "The log stream answers GET only.")
		return "container app stream: method"
	}
	// subscriptions/{sub}/resourceGroups/{rg}/containerApps/{app}/...
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, containerAppStreamPrefix), "/"), "/")
	typ := typeContainerApp
	if len(parts) == 7 && eq(parts[4], "managedEnvironments") && eq(parts[6], "eventstream") {
		typ = typeManagedEnvironment
	}
	if len(parts) < 7 || !eq(parts[0], "subscriptions") || !eq(parts[2], "resourceGroups") ||
		typ == typeContainerApp && !eq(parts[4], "containerApps") {
		writeError(w, 404, "ResourceNotFound", "Nimbus does not recognise the log stream path %q.", r.URL.Path)
		return "container app stream: path"
	}
	appID := "/subscriptions/" + parts[1] + "/resourceGroups/" + parts[3] + "/providers/" + typ + "/" + parts[5]
	app, err := s.store.Get(appID)
	if err != nil || !eq(app.Type, typ) {
		writeError(w, 404, "ResourceNotFound", "The resource %q was not found.", appID)
		return "container app stream: no app"
	}
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(bearer), []byte(s.logStreamToken(app.ID))) != 1 {
		writeError(w, 401, "Unauthorized", "The log stream needs the token from POST %s/getAuthToken as a bearer.", app.ID)
		return "container app stream: token"
	}
	rest := parts[6:]

	// --type system, or a whole environment's: what the platform did. See
	// containerapp_syslog.go.
	if typ == typeManagedEnvironment {
		return s.serveSystemLog(w, r, app.ID, "", app.ID)
	}
	if len(rest) == 1 && eq(rest[0], "eventstream") {
		return s.serveSystemLog(w, r, systemLogKey(app), app.ID, app.ID)
	}

	// revisions/{rev}/replicas/{replica}/containers/{container}/logstream
	if len(rest) != 7 || !eq(rest[0], "revisions") || !eq(rest[2], "replicas") || !eq(rest[4], "containers") || !eq(rest[6], "logstream") {
		writeError(w, 404, "ResourceNotFound", "Nimbus does not recognise the log stream path %q.", r.URL.Path)
		return "container app stream: path"
	}
	_, rev, ok := s.containerAppRevision(app.ID + "/revisions/" + rest[1])
	if !ok {
		writeError(w, 404, "ResourceNotFound", "The container app %s has no revision %q.", app.Name, rest[1])
		return "container app stream: no revision"
	}
	var replica *appReplica
	for _, rep := range s.containerAppReplicas(app, rev) {
		if eq(rep.name, rest[3]) {
			replica = &rep
			break
		}
	}
	if replica == nil {
		writeError(w, 404, "ResourceNotFound", "The revision %s has no running replica %q.", rev, rest[3])
		return "container app stream: no replica"
	}
	container := ""
	if eq(rest[5], mainContainerName(app)) {
		container = replica.container
	}
	for _, side := range replica.sidecars {
		if container == "" && eq(rest[5], side.Name) {
			container = side.Container
		}
	}
	if container == "" {
		writeError(w, 404, "ResourceNotFound", "The replica %s has no container %q.", replica.name, rest[5])
		return "container app stream: no container"
	}

	out, err := s.apps.Docker().Logs(r.Context(), container, time.Time{})
	var nf *docker.NotFoundError
	switch {
	case errors.As(err, &nf):
		writeError(w, 404, "ResourceNotFound", "The replica %s is no longer running.", replica.name)
		return "container app stream: container gone"
	case err != nil:
		writeError(w, 500, "InternalServerError", "Reading the replica's logs failed: %v", err)
		return "container app stream: logs failed"
	}
	q := r.URL.Query()
	text := eq(q.Get("output"), "text")
	lines := logLines(out)
	sent := len(lines)
	if n, err := strconv.Atoi(q.Get("tailLines")); err == nil && n > 0 && n < len(lines) {
		lines = lines[len(lines)-n:]
	}
	if text {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(200)
	writeLogLines(w, lines, text)
	if !eq(q.Get("follow"), "true") {
		return "container app console logs"
	}
	s.followLogs(w, r, container, sent, text)
	return "container app console logs (followed)"
}

// logStreamPoll is how often a followed stream asks Docker for new output.
const logStreamPoll = time.Second

// followLogs keeps the stream open after the tail and sends each line the
// container writes afterwards, as az --follow expects: az reads with
// stream=True and iter_lines until the server closes.
//
// It re-reads the container's whole log on each poll and sends the lines
// past the count already sent. A count, because Docker's json-file log
// only appends, and because it cannot confuse a repeated line with one
// already sent -- which matching on the last line, or on `--since` (second
// granular), can. A log that SHRINKS is a different container, so the count
// starts again. Polling and the counting rule are Nimbus's choices.
//
// It ends when the client goes, when the container can no longer be read
// (it was removed), or when Nimbus begins to stop -- otherwise a follower
// would hold the HTTP server's shutdown.
func (s *Server) followLogs(w http.ResponseWriter, r *http.Request, container string, sent int, text bool) {
	rc := http.NewResponseController(w)
	flush := func() { _ = rc.Flush() }
	flush()
	stopping := s.streamsStopping()
	tick := time.NewTicker(logStreamPoll)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-stopping:
			return
		case <-tick.C:
		}
		out, err := s.apps.Docker().Logs(r.Context(), container, time.Time{})
		if err != nil {
			return
		}
		lines := logLines(out)
		if len(lines) < sent {
			sent = 0
		}
		if len(lines) > sent {
			writeLogLines(w, lines[sent:], text)
			sent = len(lines)
			flush()
		}
	}
}

// logLines splits a container's output into lines.
func logLines(out []byte) []string {
	if len(out) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(out), "\n"), "\n")
}

// writeLogLines writes lines as text, or as one JSON object per line when
// az asks for json (the default), because az passes every line through
// json.loads; the object's `Log` field is Nimbus's choice, as Microsoft
// documents no shape.
func writeLogLines(w http.ResponseWriter, lines []string, text bool) {
	if text {
		for _, line := range lines {
			_, _ = w.Write([]byte(line + "\n"))
		}
		return
	}
	enc := json.NewEncoder(w)
	for _, line := range lines {
		_ = enc.Encode(map[string]string{"Log": line})
	}
}

// streamsStopping is closed when Nimbus begins to stop.
func (s *Server) streamsStopping() <-chan struct{} {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	if s.streamStop == nil {
		s.streamStop = make(chan struct{})
	}
	return s.streamStop
}

// stopStreams ends every followed log stream. The function Start returns
// calls it, and main calls that before the HTTP server's Shutdown, which
// waits for open requests.
func (s *Server) stopStreams() {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	if s.streamStop == nil {
		s.streamStop = make(chan struct{})
	}
	if !s.streamsStopped {
		close(s.streamStop)
		s.streamsStopped = true
	}
}
