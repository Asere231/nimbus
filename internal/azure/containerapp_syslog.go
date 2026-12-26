package azure

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/datadir"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// Container Apps system logs: what the platform did to an app (2026-12-19).
//
// Read with `az containerapp logs show --type system`, with `az containerapp
// env logs show` for a whole environment, and as ContainerAppSystemLogs_CL in
// the environment's workspace.
//
// The messages about revisions and traffic, and the columns of the table, are
// those of Microsoft's "Monitor logs in Azure Container Apps"; the line of the
// stream is the one its scaling tutorial shows (both read 2026-12-19):
//
//	{"TimeStamp":"2023-08-01 18:09:52 +0000 UTC","Type":"Normal",
//	 "ContainerAppName":"...","RevisionName":"...","ReplicaName":"...",
//	 "Msg":"Replica '...' has been scheduled to run on a node.",
//	 "Reason":"AssigningReplica","EventSource":"ContainerAppController","Count":0}
//
// No page lists the reasons, or any message about scaling. Every Reason but
// AssigningReplica, and those messages, are Nimbus's wording. Dapr, volume,
// domain and authentication messages are not sent, as Nimbus does none of it.

const (
	tableContainerAppSystem = "ContainerAppSystemLogs_CL"
	sourceController        = "ContainerAppController"
	sourceKEDA              = "KEDA"
	// maxSystemEvents is how many an environment keeps.
	maxSystemEvents = 2000
	// defaultSystemTail is az's --tail default.
	defaultSystemTail = 20
)

// systemEvent is one line. Seq orders them, and tells a follower where it is.
type systemEvent struct {
	Seq      int64
	At       time.Time
	AppID    string
	App      string
	Revision string
	Replica  string
	Type     string
	Reason   string
	Msg      string
	Source   string
}

func (e systemEvent) line() []byte {
	b, _ := json.Marshal(struct {
		TimeStamp, Type, ContainerAppName, RevisionName, ReplicaName, Msg, Reason, EventSource string
		Count                                                                                  int
	}{e.At.UTC().Format("2006-01-02 15:04:05 -0700 MST"), e.Type, e.App, e.Revision, e.Replica, e.Msg, e.Reason, e.Source, 0})
	return append(b, '\n')
}

// systemLog holds every environment's events, by its id in lower case. An app
// whose environment is not here has them under its own id.
type systemLog struct {
	mu     sync.Mutex
	seq    int64
	events map[string][]systemEvent
	dir    string // empty = memory only

	// disk is held over a whole write, so that two cannot finish in the
	// wrong order. Events are few: one or two for each thing that happens.
	disk sync.Mutex
}

// savedEvents is one environment's file. Its name is a digest of whose it is,
// because a resource id can be longer than a file name may be.
type savedEvents struct {
	Of     string
	Events []systemEvent
}

func systemFileName(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16]) + ".json"
}

func (l *systemLog) Persist(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dir = dir
	l.events = map[string][]systemEvent{}
	ignored := 0
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if strings.HasSuffix(e.Name(), ".tmp") {
			_ = os.Remove(path)
			continue
		}
		raw, err := os.ReadFile(path)
		var saved savedEvents
		if err != nil || json.Unmarshal(raw, &saved) != nil || systemFileName(saved.Of) != e.Name() {
			ignored++
			continue
		}
		l.events[saved.Of] = saved.Events
		for _, ev := range saved.Events {
			l.seq = max(l.seq, ev.Seq)
		}
	}
	datadir.ReportIgnored("container app system log", dir, ignored)
	return nil
}

func (l *systemLog) add(key string, e systemEvent) {
	key = strings.ToLower(key)
	l.disk.Lock()
	defer l.disk.Unlock()
	l.mu.Lock()
	if l.events == nil {
		l.events = map[string][]systemEvent{}
	}
	l.seq++
	e.Seq = l.seq
	kept := append(l.events[key], e)
	if len(kept) > maxSystemEvents {
		kept = append([]systemEvent{}, kept[len(kept)-maxSystemEvents:]...)
	}
	l.events[key] = kept
	l.mu.Unlock()
	l.write(key)
}

// drop forgets the events keep says no to, and the file when none is left.
func (l *systemLog) drop(key string, keep func(systemEvent) bool) {
	key = strings.ToLower(key)
	l.disk.Lock()
	defer l.disk.Unlock()
	l.mu.Lock()
	var kept []systemEvent
	for _, e := range l.events[key] {
		if keep(e) {
			kept = append(kept, e)
		}
	}
	if len(kept) == 0 {
		delete(l.events, key)
	} else {
		l.events[key] = kept
	}
	l.mu.Unlock()
	l.write(key)
}

// write saves one environment's events. The caller holds disk.
func (l *systemLog) write(key string) {
	l.mu.Lock()
	dir, events := l.dir, l.events[key]
	l.mu.Unlock()
	if dir == "" {
		return
	}
	path := filepath.Join(dir, systemFileName(key))
	if len(events) == 0 {
		_ = os.Remove(path)
		return
	}
	data, err := json.Marshal(savedEvents{key, events})
	if err == nil {
		if err = os.WriteFile(path+".tmp", data, 0o600); err == nil {
			err = os.Rename(path+".tmp", path)
		}
	}
	if err != nil {
		log.Printf("nimbus: could not save the system log of %s: %v", key, err)
	}
}

// keepOnly forgets the events of every environment live does not know.
func (l *systemLog) keepOnly(live func(key string) bool) {
	l.mu.Lock()
	keys := slices.Collect(maps.Keys(l.events))
	l.mu.Unlock()
	for _, key := range keys {
		if !live(key) {
			l.drop(key, func(systemEvent) bool { return false })
		}
	}
}

// after is an environment's events past seq, of one app or, for "", of all.
func (l *systemLog) after(key, appID string, seq int64) []systemEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []systemEvent
	for _, e := range l.events[strings.ToLower(key)] {
		if e.Seq > seq && (appID == "" || eq(e.AppID, appID)) {
			out = append(out, e)
		}
	}
	return out
}

// systemLogKey is whose log an app's events are in.
func systemLogKey(app *core.Resource) string {
	props := appProperties(app)
	if env := str(props["managedEnvironmentId"]); env != "" {
		return env
	}
	if env := str(props["environmentId"]); env != "" {
		return env
	}
	return app.ID
}

// logAppEvent writes a line in an app's system log and its row in the
// workspace.
func (s *Server) logAppEvent(app *core.Resource, replica, typ, reason, source, msg string) {
	if fresh, err := s.store.Get(app.ID); err == nil {
		app = fresh
	}
	e := systemEvent{At: time.Now(), AppID: app.ID, App: app.Name, Replica: replica,
		Revision: str(appProperties(app)["latestRevisionName"]),
		Type:     typ, Reason: reason, Source: source, Msg: msg}
	s.systemLog.add(systemLogKey(app), e)
	env := ""
	if t, ok := parseTarget(systemLogKey(app)); ok && eq(t.Type, typeManagedEnvironment) {
		env = t.Name
	}
	s.logs.append(s.workspaceForApp(app.ID), logLine{
		Time: e.At.UTC().Format(time.RFC3339), Table: tableContainerAppSystem,
		App: e.App, Revision: e.Revision, Message: e.Msg,
		Fields: map[string]string{"EnvironmentName_s": env, "ReplicaName_s": e.Replica,
			"Type_s": e.Type, "Reason_s": e.Reason, "EventSource_s": e.Source},
	})
}

// systemColumns are ContainerAppSystemLogs_CL's. The first four and
// TimeGenerated are Microsoft's "most commonly used"; the others are the
// stream's fields, with the suffix a custom log's text column has.
var systemColumns = []queryColumn{
	{Name: "TimeGenerated", Type: "datetime"},
	{Name: "ContainerAppName_s", Type: "string"},
	{Name: "EnvironmentName_s", Type: "string"},
	{Name: "Log_s", Type: "string"},
	{Name: "RevisionName_s", Type: "string"},
	{Name: "ReplicaName_s", Type: "string"},
	{Name: "Type_s", Type: "string"},
	{Name: "Reason_s", Type: "string"},
	{Name: "EventSource_s", Type: "string"},
	{Name: "_timestamp_d", Type: "real"},
}

// --- what is said about a revision ------------------------------------------------

func (s *Server) reportNewRevision(app *core.Resource, props map[string]any) {
	rev := str(props["latestRevisionName"])
	if stored, err := s.store.Get(app.ID); err == nil {
		for _, e := range s.systemLog.after(systemLogKey(stored), app.ID, 0) {
			if e.Reason == "RevisionCreation" && e.Revision == rev {
				return // a start, or a change that made no new revision
			}
		}
	}
	s.logAppEvent(app, "", "Normal", "RevisionCreation", sourceController, "Creating a new revision: "+rev)
	if ingress := appIngress(props); ingress != nil {
		weight := 100
		if traffic := toList(ingress["traffic"]); len(traffic) > 0 {
			t, _ := traffic[0].(map[string]any)
			weight = intOr(t["weight"], weight)
		}
		s.logAppEvent(app, "", "Normal", "TrafficWeight", sourceController,
			fmt.Sprintf("Setting a traffic weight of %d%% for revision %s", weight, rev))
	}
}

func (s *Server) reportRevisionReady(app *core.Resource, props map[string]any) {
	s.reportReplicas(app, nil)
	s.logAppEvent(app, "", "Normal", "RevisionReady", sourceController,
		"Successfully provisioned revision "+str(props["latestRevisionName"]))
}

// reportRevisionFailed names one of the three error codes Microsoft lists,
// when the failure is one of them.
func (s *Server) reportRevisionFailed(app *core.Resource, props map[string]any, err error) {
	msg := "Error provisioning revision " + str(props["latestRevisionName"]) + ". "
	var ended *run.EndedError
	switch {
	case errors.As(err, &ended):
		msg += "ErrorCode: [ContainerCrashing]"
	case errors.Is(err, run.ErrImagePull):
		msg += "ErrorCode: [ErrImagePull]"
	case errors.Is(err, context.DeadlineExceeded):
		msg += "ErrorCode: [Timeout]"
	default:
		msg += err.Error()
	}
	s.logAppEvent(app, "", "Warning", "RevisionFailed", sourceController, msg)
}

// reportReplicas says which replicas were not there before.
func (s *Server) reportReplicas(app *core.Resource, before []appReplica) {
	had := map[string]bool{}
	for _, r := range before {
		had[r.name] = true
	}
	if fresh, err := s.store.Get(app.ID); err == nil {
		app = fresh
	}
	for _, r := range s.containerAppReplicas(app, str(appProperties(app)["latestRevisionName"])) {
		if !had[r.name] {
			s.logAppEvent(app, r.name, "Normal", "AssigningReplica", sourceController,
				"Replica '"+r.name+"' has been scheduled to run on a node.")
		}
	}
}

// --- the streams -------------------------------------------------------------------

// serveSystemLog answers an eventstream: the last tailLines events, and with
// follow whatever comes after them until the client goes, what it is about is
// deleted, or Nimbus stops. appID is "" for a whole environment.
func (s *Server) serveSystemLog(w http.ResponseWriter, r *http.Request, key, appID, about string) string {
	q := r.URL.Query()
	tail := defaultSystemTail
	if n, err := strconv.Atoi(q.Get("tailLines")); err == nil && n >= 0 {
		tail = n
	}
	events := s.systemLog.after(key, appID, 0)
	last := int64(0)
	if len(events) > 0 {
		last = events[len(events)-1].Seq
	}
	events = events[max(0, len(events)-tail):]
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	send := func() {
		for _, e := range events {
			_, _ = w.Write(e.line())
			last = e.Seq
		}
	}
	send()
	if !eq(q.Get("follow"), "true") {
		return "container app system logs"
	}
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	stopping := s.streamsStopping()
	tick := time.NewTicker(logStreamPoll)
	defer tick.Stop()
	for s.store.Exists(about) {
		select {
		case <-r.Context().Done():
			return "container app system logs (followed)"
		case <-stopping:
			return "container app system logs (followed)"
		case <-tick.C:
		}
		if events = s.systemLog.after(key, appID, last); len(events) > 0 {
			send()
			_ = rc.Flush()
		}
	}
	return "container app system logs (followed)"
}

// environmentStreamPath is where an environment's system log is read, the
// shape az builds for one that does not say.
func (s *Server) environmentStreamEndpoint(t target) string {
	return s.cfg.PublicURL + containerAppStreamPrefix + "subscriptions/" + t.Subscription +
		"/resourceGroups/" + t.ResourceGroup + "/managedEnvironments/" + t.Name + "/eventstream"
}

// adoptEnvironments gives an environment an older Nimbus stored its
// eventStreamEndpoint. Without one az makes the address up, and it is a real
// one: https://{region}.azurecontainerapps.dev/...
func (s *Server) adoptEnvironments() {
	for _, res := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeManagedEnvironment) }) {
		t, ok := parseTarget(res.ID)
		if !ok {
			continue
		}
		_ = s.store.Update(res.ID, func(body map[string]any) error {
			props, _ := body["properties"].(map[string]any)
			if props == nil || str(props["eventStreamEndpoint"]) != "" {
				return errNoChange
			}
			props["eventStreamEndpoint"] = s.environmentStreamEndpoint(t)
			return nil
		})
	}
}
