package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// Running as many replicas of a container app as its rules ask for, and none
// for one that is stopped (2026-12-19). What they ask for is in
// containerapp_scale.go.

const (
	appRunning = "Running"
	appStopped = "Stopped"
	// wakeTimeout is how long a request waits for an app at zero. Azure's
	// ingress gives up on a request after 240 seconds.
	wakeTimeout = 240 * time.Second
)

// appLoads is every app's load, by id.
type appLoads struct {
	mu sync.Mutex
	m  map[string]*appLoad
}

func (a *appLoads) of(id string) *appLoad {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.m == nil {
		a.m = map[string]*appLoad{}
	}
	if a.m[id] == nil {
		a.m[id] = &appLoad{}
	}
	return a.m[id]
}

func (a *appLoads) forget(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.m, id)
}

// runScaling looks at every app once a second; each is evaluated at its own
// times.
func (s *Server) runScaling(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.pollScaling(time.Now())
		}
	}
}

func (s *Server) pollScaling(now time.Time) {
	for _, app := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeContainerApp) && !r.Deleting }) {
		s.evaluateScale(app, now)
	}
	s.reconcileTCP()
}

// settledApp is an app that has been provisioned and not stopped, as it is
// stored now. Anything else is somebody else's to start or stop.
func (s *Server) settledApp(id string) (*core.Resource, map[string]any) {
	app, err := s.store.Get(id)
	if err != nil || app.Deleting {
		return nil, nil
	}
	props := appProperties(app)
	if str(props["provisioningState"]) != "Succeeded" || eq(str(props["runningStatus"]), appStopped) || revisionInactive(app) {
		return nil, nil
	}
	return app, props
}

// evaluateScale reads the rules that are due and starts the change they ask
// for, if any, in the background.
func (s *Server) evaluateScale(app *core.Resource, now time.Time) {
	app, props := s.settledApp(app.ID)
	if app == nil {
		return
	}
	scale := readAppScale(props)
	current := s.apps.Get(app.ID).Count()
	load := s.appLoads.of(app.ID)
	load.mu.Lock()
	first := load.since.IsZero()
	load.mu.Unlock()
	if first { // found by a restart
		load.restart(now)
	}

	load.mu.Lock()
	defer load.mu.Unlock()
	if load.changing {
		return
	}
	httpDue, pollDue := !now.Before(load.http), !now.Before(load.poll)
	if !httpDue && !pollDue {
		return
	}
	if pollDue {
		load.poll = now.Add(scale.interval)
		var failed []error
		load.polled, failed = s.readRules(app, props, scale, now)
		load.broken = len(failed) > 0
		for _, err := range failed {
			s.sayOnce(load, app, "Warning", "ScaleRuleNotEvaluated",
				fmt.Sprintf("%v. At least one replica is kept.", err))
		}
	}
	all := load.polled
	if httpDue {
		load.http = now.Add(httpScaleWindow)
	}
	for _, rule := range scale.rules {
		if rule.is("http") {
			all = all.or(httpAsks(rule, load.requests(now)))
		}
	}
	floor := scale.min
	if load.broken {
		floor = max(floor, 1)
	}
	want := load.decide(now, scale, current, all, floor)
	if min(all.want, scale.max) > run.MaxReplicas {
		s.sayOnce(load, app, "Warning", "ReplicaLimit", fmt.Sprintf(
			"The scale rule '%s' asks for %d replicas. Nimbus runs at most %d of one app.",
			all.rule, min(all.want, scale.max), run.MaxReplicas))
	}
	if want == current {
		return
	}
	why := fmt.Sprintf("scale rule '%s' asks for %d", all.rule, all.want)
	switch {
	case want == 0:
		why = fmt.Sprintf("nothing to run for in the last %s", scale.cooldown)
	case all.want < want:
		why = fmt.Sprintf("at least %d are kept", want)
	}
	load.changing = true
	s.provisions.Add(1)
	go func() {
		defer s.provisions.Done()
		s.changeReplicas(app.ID, current, want, why)
		load.mu.Lock()
		defer load.mu.Unlock()
		load.changing = false
	}()
}

// changeReplicas carries out one decision, unless the app has changed since it
// was made; the next evaluation then decides again.
func (s *Server) changeReplicas(id string, from, to int, why string) {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ClusterTimeout)
	defer cancel()
	var app *core.Resource
	before := []appReplica{}
	err := s.apps.Scale(ctx, id, func(running *run.Service) (*run.Service, int) {
		now, props := s.settledApp(id)
		if now == nil || running.Count() != from {
			return nil, 0
		}
		app = now
		before = s.containerAppReplicas(app, str(props["latestRevisionName"]))
		if to < from {
			s.ingestAppLogs(ctx, id, app.Name) // what is going can not be read after
		}
		return s.appService(app, props), to
	})
	if app == nil {
		return
	}
	if err != nil {
		if !closing(err) {
			s.appEvent(app, "Warning", "ScalingFailed", sourceKEDA, fmt.Sprintf("Could not scale from %d to %d replicas: %v", from, to, err))
		}
		return
	}
	s.appEvent(app, "Normal", "Scaled", sourceKEDA, fmt.Sprintf("Scaled from %d to %d replicas: %s.", from, to, why))
	s.reportReplicas(app, before)
}

// closing reports an error that is only Nimbus, or the app, going away.
func closing(err error) bool {
	return errors.Is(err, run.ErrCalledOff) || errors.Is(err, context.Canceled)
}

// wakeApp starts an app that has no replica because a request has come, and
// returns when it answers. Requests that come together share one start: each
// waits its turn in the engine, and all but the first find it running.
func (s *Server) wakeApp(ctx context.Context, id string) error {
	if s.adopted != nil {
		select { // a restart may be about to find it running
		case <-s.adopted:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wakeTimeout):
			return fmt.Errorf("Docker is not answering")
		}
	}
	// Not the request's own context: the start is everybody's.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wakeTimeout)
	defer cancel()
	var app *core.Resource
	n := 0
	err := s.apps.Scale(ctx, id, func(running *run.Service) (*run.Service, int) {
		now, props := s.settledApp(id)
		if now == nil || running != nil {
			return nil, 0
		}
		app, n = now, readAppScale(props).start()
		return s.appService(app, props), n
	})
	if app == nil {
		return err
	}
	if err != nil {
		s.appEvent(app, "Warning", "ScalingFailed", sourceKEDA, fmt.Sprintf("A request came and the app did not start: %v", err))
		return err
	}
	s.appLoads.of(id).restart(time.Now())
	s.appEvent(app, "Normal", "Scaled", sourceKEDA, fmt.Sprintf("Scaled from 0 to %d replicas: a request came.", n))
	s.reportReplicas(app, nil)
	return nil
}

// appEvent reports something Container Apps did to an app, in its system log
// and in the activity feed.
func (s *Server) appEvent(app *core.Resource, typ, reason, source, msg string) {
	s.logAppEvent(app, "", typ, reason, source, msg)
	status := 0
	if typ != "Normal" {
		status = 500
	}
	s.bus.Publish(core.Event{Kind: "resource", Action: "update", Cloud: "azure", Status: status,
		ResourceID: app.ID, ResourceType: typeContainerApp, Name: app.Name, Note: msg})
}

// sayOnce is appEvent for what would otherwise be said at every evaluation.
// The caller holds load's lock.
func (s *Server) sayOnce(load *appLoad, app *core.Resource, typ, reason, msg string) {
	if load.said[msg] {
		return
	}
	if load.said == nil {
		load.said = map[string]bool{}
	}
	load.said[msg] = true
	s.appEvent(app, typ, reason, sourceKEDA, msg)
}

// --- requests ------------------------------------------------------------------

// serveContainerApp sends a request to the app whose fqdn it came to.
func (s *Server) serveContainerApp(w http.ResponseWriter, r *http.Request, host string) string {
	name := hostOnly(host)
	app := s.appForHost(host)
	if app == nil {
		writeError(w, 404, "ContainerAppNotFound",
			"No running container app answers on %q. Check the app's ingress fqdn, or `docker ps` "+
				"if it was expected to be up.", name)
		return "container app " + name + ": not running"
	}
	if eq(str(appProperties(app)["runningStatus"]), appStopped) {
		// No page says what a stopped app's address answers. 403 is what
		// Nimbus's stopped web app answers.
		writeError(w, 403, "ContainerAppStopped",
			"The container app %q is stopped. Start it with a POST to its resource id + /start (Nimbus's wording).", app.Name)
		return "container app " + app.Name + ": stopped"
	}
	if props := appProperties(app); isTCPIngress(props) {
		writeError(w, 400, "ContainerAppTCPIngress",
			"The container app %q has TCP ingress: connect to port %d on %s, which speaks no HTTP here (Nimbus's wording).",
			app.Name, tcpPort(props), name)
		return "container app " + app.Name + ": tcp ingress"
	}
	if revisionInactive(app) {
		writeError(w, 404, "ContainerAppNotFound",
			"The container app %q has no active revision: its only one was deactivated. Activate it, or write the app (Nimbus's wording).", app.Name)
		return "container app " + app.Name + ": no active revision"
	}
	load := s.appLoads.of(app.ID)
	load.begin()
	defer func() { load.end(time.Now()) }()
	for range 3 { // it may be scaled to zero again before this request's turn
		core.Reached(r, app.ID)
		if s.apps.ProxyRunning(w, r, app.ID) {
			return ""
		}
		core.Reached(r, "")
		if settled, _ := s.settledApp(app.ID); settled == nil {
			writeError(w, 404, "ContainerAppNotFound",
				"The container app %q is not running: its provisioningState is %s.", app.Name,
				str(appProperties(app)["provisioningState"]))
			return "container app " + app.Name + ": not running"
		}
		if err := s.wakeApp(r.Context(), app.ID); err != nil {
			writeError(w, 503, "ContainerAppNotStarted", "The container app %q had no replicas, and did not start: %v", app.Name, err)
			return "container app " + app.Name + ": did not start"
		}
	}
	core.Reached(r, "")
	writeError(w, 503, "ContainerAppNotStarted", "The container app %q has no replica to answer.", app.Name)
	return "container app " + app.Name + ": no replica"
}

// --- stop and start --------------------------------------------------------------

// appLifecycle answers POST .../stop and .../start, 200 with the app.
func (s *Server) appLifecycle(app *core.Resource, verb string) any {
	status := appRunning
	if verb == "stop" {
		status = appStopped
	}
	changed := false
	_ = s.store.Update(app.ID, func(body map[string]any) error {
		props, _ := body["properties"].(map[string]any)
		if props == nil || eq(str(props["runningStatus"]), status) {
			return errNoChange
		}
		changed = true
		props["runningStatus"] = status
		return nil
	})
	if changed && verb == "stop" {
		ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
		defer cancel()
		_ = s.apps.Delete(ctx, app.ID)
		s.appEvent(app, "Normal", "Stopped", sourceController, "The container app was stopped.")
	}
	if changed && verb == "start" {
		if t, ok := parseTarget(app.ID); ok {
			s.setProvisioningState(app.ID, stateCreating)
			if res, err := s.store.Get(app.ID); err == nil {
				s.provision(s.hookFor(app.Type), t, appBody(res), s.ops.start(app.ID))
			}
		}
	}
	var out map[string]any
	if res, err := s.store.Get(app.ID); err == nil {
		_ = json.Unmarshal(res.Body, &out)
	}
	return out
}

// appWanted is what the engine asks before it starts anything.
// An app whose only revision was deactivated is not wanted either, which is
// what stops a restart of Nimbus starting it again.
func (s *Server) appWanted(id string) bool {
	if !s.store.Wanted(id) || s.appIsStopped(id) {
		return false
	}
	app, err := s.store.Get(id)
	return err != nil || !revisionInactive(app)
}

func (s *Server) appIsStopped(id string) bool {
	app, err := s.store.Get(id)
	return err == nil && eq(str(appProperties(app)["runningStatus"]), appStopped)
}
