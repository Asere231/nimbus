package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/batch"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Container Apps jobs, with the requests az 2.90.0 and azurerm 4.81.0 send
// (both measured 2026-12-12 against a recording build).

const jobID = delRG + "/providers/Microsoft.App/jobs/j"

// azJobCreateBody is `az containerapp job create`'s, every unset field null.
const azJobCreateBody = `{"location":"eastus","identity":{"type":"None","userAssignedIdentities":null},"properties":{
	"environmentId":"` + envPath + `","configuration":{"secrets":null,"triggerType":"Manual","replicaTimeout":60,
	"replicaRetryLimit":0,"manualTriggerConfig":{"replicaCompletionCount":1,"parallelism":1},"scheduleTriggerConfig":null,
	"eventTriggerConfig":null,"registries":null,"dapr":null},"template":{"containers":[{"image":"img","name":"main",
	"command":null,"args":null,"env":null,"resources":null,"volumeMounts":null}],"initContainers":null,"volumes":null},
	"workloadProfileName":null},"tags":null}`

func jobBody(change func(cfg, tmpl map[string]any)) map[string]any {
	var b map[string]any
	if err := json.Unmarshal([]byte(azJobCreateBody), &b); err != nil {
		panic(err)
	}
	if change != nil {
		p := b["properties"].(map[string]any)
		change(p["configuration"].(map[string]any), p["template"].(map[string]any))
	}
	return b
}

func scheduled(expr string) func(cfg, tmpl map[string]any) {
	return func(cfg, _ map[string]any) {
		delete(cfg, "manualTriggerConfig")
		cfg["triggerType"] = "Schedule"
		cfg["scheduleTriggerConfig"] = map[string]any{"cronExpression": expr}
	}
}

// newJobServer has a group, an environment and the job j. Containers never
// end unless the test ends them.
func newJobServer(t *testing.T, change func(cfg, tmpl map[string]any)) (*httptest.Server, *Server, *docker.Fake) {
	t.Helper()
	srv, f := newAppServer(t)
	f.Images["img"] = true
	s := serverOf(t, srv)
	t.Cleanup(func() { s.jobs.Shutdown(context.Background()); s.waitForJobs() })
	mustPut(t, srv, delRG, map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	mustPut(t, srv, jobID, jobBody(change))
	return srv, s, f
}

func ends(f *docker.Fake, code int) {
	f.ExitOnRun = func(docker.RunOptions) (int, bool) { return code, true }
}

func startJob(t *testing.T, srv *httptest.Server, body any) string {
	t.Helper()
	code, out := do(t, srv, "POST", jobID+"/start", body)
	name := str(out["name"])
	if code != 200 || !strings.HasPrefix(name, "j-") || str(out["id"]) != jobID+"/executions/"+name {
		t.Fatalf("start: %d %v", code, out)
	}
	return name
}

func executionStatus(t *testing.T, srv *httptest.Server, name string) (string, map[string]any) {
	t.Helper()
	code, x := do(t, srv, "GET", jobID+"/executions/"+name, nil)
	if code != 200 {
		t.Fatalf("execution %s: %d %v", name, code, x)
	}
	return str(x["properties"].(map[string]any)["status"]), x
}

func poll(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

func TestAzCreatesAndStartsAJob(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	ends(f, 0)
	code, job := do(t, srv, "GET", jobID, nil)
	raw, _ := json.Marshal(job)
	if code != 200 || strings.Contains(string(raw), "null") {
		t.Errorf("az iterates what it is sent back, and this has nulls: %s", raw)
	}
	if props := job["properties"].(map[string]any); props["provisioningState"] != "Succeeded" {
		t.Errorf("reads %v", props["provisioningState"])
	}
	if len(f.Runs) != 0 {
		t.Error("creating a job ran something")
	}
	name := startJob(t, srv, nil)
	s.waitForJobs()
	status, x := executionStatus(t, srv, name)
	props := x["properties"].(map[string]any)
	if status != "Succeeded" || str(props["startTime"]) == "" || str(props["endTime"]) == "" || props["template"] == nil {
		t.Errorf("got %v", x)
	}
	if len(f.Runs) != 1 || f.Runs[0].Image != "img" {
		t.Errorf("ran %+v", f.Runs)
	}
	if code, _ := do(t, srv, "GET", jobID+"/executions/nope", nil); code != 404 {
		t.Errorf("an execution there is not: %d", code)
	}
	if code, _ := do(t, srv, "POST", delRG+"/providers/Microsoft.App/jobs/nope/start", nil); code != 404 {
		t.Errorf("starting a job there is not: %d", code)
	}
	for _, m := range []string{"PUT", "DELETE"} {
		if code, _ := do(t, srv, m, jobID+"/executions/"+name, map[string]any{}); code != 405 {
			t.Errorf("%s of an execution: %d", m, code)
		}
	}
}

func TestExecutionsAreListedNewestFirstAndAreNotResources(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	ends(f, 0)
	var want []string
	for range 3 {
		want = append([]string{startJob(t, srv, nil)}, want...)
		s.waitForJobs()
	}
	_, out := do(t, srv, "GET", jobID+"/executions", nil)
	var got []string
	for _, x := range out["value"].([]any) {
		got = append(got, str(x.(map[string]any)["name"]))
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	_, out = do(t, srv, "GET", delRG+"/resources", nil)
	_, all := do(t, srv, "GET", sub+"/resources", nil)
	if raw, _ := json.Marshal([]any{out, all}); strings.Contains(string(raw), "executions") {
		t.Errorf("a resource listing has executions in it: %s", raw)
	}
	// Only the newest keeps its containers.
	if cs := f.Containers(); len(cs) != 1 || !strings.HasSuffix(cs[0].Labels[docker.LabelResource], want[0]) {
		t.Errorf("containers left: %+v", cs)
	}
}

// Two starts can have one time: on Windows they did, in CI.
func TestExecutionsOfOneInstantKeepTheirOrder(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	ends(f, 0)
	names := []string{startJob(t, srv, nil), startJob(t, srv, nil), startJob(t, srv, nil)}
	s.waitForJobs()
	// Loaded into another store in the wrong order, all at one time.
	store, _ := core.NewStore(core.NewBus(10), "")
	at := time.Now()
	for _, i := range []int{1, 2, 0} {
		r, err := s.store.Get(jobID + "/executions/" + names[i])
		if err != nil {
			t.Fatal(err)
		}
		r.CreatedAt = at
		store.Put(r)
	}
	s.store = store
	for i, r := range s.executionsOf(jobID) {
		if want := names[2-i]; r.Name != want {
			t.Errorf("number %d is %s, want %s", i, r.Name, want)
		}
	}
}

func TestAFailedExecutionSaysWhyAndHasUsedItsRetries(t *testing.T) {
	srv, s, f := newJobServer(t, func(cfg, _ map[string]any) { cfg["replicaRetryLimit"] = 2 })
	ends(f, 3)
	name := startJob(t, srv, nil)
	s.waitForJobs()
	status, x := executionStatus(t, srv, name)
	if status != "Failed" || x["nimbusError"] != "container main exited with code 3" || len(f.Runs) != 3 {
		t.Errorf("after %d runs: %v", len(f.Runs), x)
	}
}

func TestAStartCanReplaceTheTemplateForItself(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	f.Images["other"] = true
	ends(f, 0)
	startJob(t, srv, map[string]any{"containers": []any{map[string]any{
		"image": "other", "name": "main", "command": nil, "args": nil, "env": []any{map[string]any{"name": "A", "value": "1"}}}},
		"initContainers": nil})
	s.waitForJobs()
	startJob(t, srv, nil)
	s.waitForJobs()
	if len(f.Runs) != 2 || f.Runs[0].Image != "other" || f.Runs[0].Env["A"] != "1" || f.Runs[1].Image != "img" {
		t.Errorf("ran %+v", f.Runs)
	}
	if code, _ := do(t, srv, "POST", jobID+"/start", map[string]any{"containers": []any{}}); code != 400 {
		t.Errorf("a template with nothing in it: %d", code)
	}
}

func TestStoppingExecutions(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	a, b, c := startJob(t, srv, nil), startJob(t, srv, nil), startJob(t, srv, nil)
	poll(t, "three running", func() bool { return len(f.Containers()) == 3 })
	// az's path and the spec's.
	for _, path := range []string{jobID + "/stop/" + a, jobID + "/executions/" + b + "/stop"} {
		if code, out := do(t, srv, "POST", path, nil); code != 200 {
			t.Errorf("POST %s: %d %v", path, code, out)
		}
	}
	if st, _ := executionStatus(t, srv, c); st != "Running" {
		t.Errorf("the one not stopped is %s", st)
	}
	code, out := do(t, srv, "POST", jobID+"/stop", nil)
	if list, _ := out["value"].([]any); code != 200 || len(list) != 1 {
		t.Errorf("stopping the rest: %d %v", code, out)
	}
	s.waitForJobs()
	for _, name := range []string{a, b, c} {
		if st, x := executionStatus(t, srv, name); st != "Stopped" || x["nimbusUnfinished"] != nil {
			t.Errorf("%s: %v", name, x)
		}
	}
	for _, c := range f.Containers() {
		if c.Running {
			t.Errorf("%s still runs", c.Name)
		}
	}
	if code, _ := do(t, srv, "POST", jobID+"/stop/nope", nil); code != 404 {
		t.Errorf("stopping one there is not: %d", code)
	}
}

func TestAStopLeavesAnOutcomeAlone(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	ends(f, 0)
	name := startJob(t, srv, nil)
	s.waitForJobs()
	do(t, srv, "POST", jobID+"/stop/"+name, nil)
	if st, _ := executionStatus(t, srv, name); st != "Succeeded" {
		t.Errorf("a stop made it %s", st)
	}
}

// The stop was accepted as the last container ended.
func TestAnOutcomeDoesNotUndoAStop(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) {
		_ = s.updateExecution(o.Labels[docker.LabelResource], func(x *execution) error {
			x.Properties.Status = executionStopped
			return nil
		})
		return 0, true
	}
	name := startJob(t, srv, nil)
	s.waitForJobs()
	if st, _ := executionStatus(t, srv, name); st != "Stopped" {
		t.Errorf("it reads %s", st)
	}
}

func TestDeletingAJobLeavesNothing(t *testing.T) {
	for _, path := range []string{jobID, delRG} {
		srv, s, f := newJobServer(t, nil)
		startJob(t, srv, nil)
		poll(t, "one running", func() bool { return len(f.Containers()) == 1 })
		res := del(t, srv, path)
		if res.StatusCode != 202 {
			t.Errorf("DELETE %s: %d", path, res.StatusCode)
		}
		s.waitForJobs()
		if cs := f.Containers(); len(cs) != 0 {
			t.Errorf("DELETE %s left %+v", path, cs)
		}
		if left := s.store.List(func(r *core.Resource) bool { return strings.HasPrefix(r.ID, jobID) }); len(left) != 0 {
			t.Errorf("DELETE %s left %d records", path, len(left))
		}
	}
}

// az's containerapp commands read Location after a 202 and nothing else.
func TestAContainerAppsDeleteHasALocationToPoll(t *testing.T) {
	srv, s, _ := newJobServer(t, nil)
	mustPut(t, srv, appPath("web"), containerAppBody("nginx:alpine"))
	for _, path := range []string{jobID, appPath("web"), envPath} {
		res := del(t, srv, path)
		loc := res.Header.Get("Location")
		if res.StatusCode != 202 || loc == "" || res.Header.Get("Azure-AsyncOperation") == "" {
			t.Errorf("DELETE %s: %d, Location %q", path, res.StatusCode, loc)
			continue
		}
		if res, err := srv.Client().Get(loc); err != nil || res.StatusCode != 204 {
			t.Errorf("polling it: %v %v", res, err)
		}
	}
	op := s.ops.start(jobID)
	rec := httptest.NewRecorder()
	s.markDelete(rec, target{Type: typeJob}, op)
	if res, err := srv.Client().Get(rec.Header().Get("Location")); err != nil || res.StatusCode != 202 || res.Header.Get("Location") == "" {
		t.Errorf("polling one in progress: %v %v", res, err)
	}
	// Every other delete is as it was.
	vnet := delRG + "/providers/Microsoft.Network/virtualNetworks/v"
	mustPut(t, srv, vnet, map[string]any{"location": "eastus", "properties": map[string]any{
		"addressSpace": map[string]any{"addressPrefixes": []any{"10.0.0.0/16"}}}})
	if loc := del(t, srv, vnet).Header.Get("Location"); loc != "" {
		t.Errorf("a virtual network's delete has a Location: %s", loc)
	}
}

func TestWhatAJobMayNotSay(t *testing.T) {
	srv, _, _ := newJobServer(t, nil)
	manual := func(p, c any) func(cfg, tmpl map[string]any) {
		return func(cfg, _ map[string]any) {
			cfg["manualTriggerConfig"] = map[string]any{"parallelism": p, "replicaCompletionCount": c}
		}
	}
	for what, change := range map[string]func(cfg, tmpl map[string]any){
		"completions over parallelism": manual(1, 2),
		"parallelism 0":                manual(0, 0),
		"more replicas than the limit": manual(9, 1),
		"no timeout":                   func(cfg, _ map[string]any) { delete(cfg, "replicaTimeout") },
		"negative retries":             func(cfg, _ map[string]any) { cfg["replicaRetryLimit"] = -1 },
		"an unknown trigger":           func(cfg, _ map[string]any) { cfg["triggerType"] = "Weekly" },
		"a bad cron":                   scheduled("99 * * * *"),
		"no cron":                      scheduled(""),
		"no containers":                func(_, tmpl map[string]any) { tmpl["containers"] = []any{} },
		"a secretRef to nothing": func(_, tmpl map[string]any) {
			tmpl["containers"].([]any)[0].(map[string]any)["env"] = []any{map[string]any{"name": "A", "secretRef": "gone"}}
		},
	} {
		if code, out := do(t, srv, "PUT", jobID+"x", jobBody(change)); code != 400 {
			t.Errorf("%s: %d %v", what, code, out)
		}
	}
	mustPut(t, srv, jobID+"x", jobBody(manual(8, 8)))
}

func TestAnEventJobIsKeptAndSaysItWillNotFire(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	ends(f, 0)
	mustPut(t, srv, jobID, jobBody(func(cfg, _ map[string]any) {
		delete(cfg, "manualTriggerConfig")
		cfg["triggerType"] = "Event"
		cfg["eventTriggerConfig"] = map[string]any{"scale": map[string]any{"rules": []any{}}}
	}))
	s.pollEvents(time.Now())
	said := false
	for _, e := range s.bus.RecentEvents(50) {
		said = said || strings.Contains(e.Note, "not started by its events")
	}
	if !said {
		t.Error("nothing says that it will not fire")
	}
	startJob(t, srv, nil)
	s.waitForJobs()
	if len(f.Runs) != 1 {
		t.Errorf("started by hand it ran %d containers", len(f.Runs))
	}
}

// --- the schedule ---------------------------------------------------------------

func TestAScheduleFiresOnceInItsMinute(t *testing.T) {
	_, s, f := newJobServer(t, scheduled("*/5 * * * *"))
	ends(f, 0)
	at := time.Now().UTC().Truncate(time.Hour).Add(2 * time.Hour)
	for _, m := range []time.Time{at, at, at.Add(time.Minute), at.Add(5 * time.Minute)} {
		s.fireSchedules(m)
	}
	s.waitForJobs()
	xs := s.executionsOf(jobID)
	if len(f.Runs) != 2 {
		t.Errorf("ran %d containers", len(f.Runs))
	}
	if len(xs) != 2 || xs[1].Name != fmt.Sprintf("j-%d", at.Unix()/60) {
		t.Errorf("fired %d times: %v", len(xs), xs)
	}
	s.fireSchedules(at)
	s.waitForJobs()
	if again, _ := s.store.Get(xs[1].ID); again == nil || !again.UpdatedAt.Equal(xs[1].UpdatedAt) {
		t.Error("asked again, the minute's execution was written again")
	}
	// Not for a minute that began before there was a job.
	s.fireSchedules(at.Add(-24 * time.Hour))
	if n := len(s.executionsOf(jobID)); n != 2 {
		t.Errorf("%d executions after a minute in the past", n)
	}
}

func TestMissedFiringsAreSkippedAndCounted(t *testing.T) {
	_, s, _ := newJobServer(t, scheduled("0 * * * *"))
	logged := captureLog(t)
	s.reportMissedSchedules(time.Now().Add(-time.Minute))
	if logged.Len() != 0 {
		t.Errorf("nothing was missed: %s", logged)
	}
	s.reportMissedSchedules(time.Now().Truncate(time.Hour).Add(3*time.Hour + time.Minute))
	if !strings.Contains(logged.String(), "missed 3 scheduled run(s)") || len(s.executionsOf(jobID)) != 0 {
		t.Errorf("logged %q, %d executions", logged, len(s.executionsOf(jobID)))
	}
}

func TestHistoryIsKeptToAHundred(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	ends(f, 0)
	for i := range 103 {
		x := execution{ID: fmt.Sprintf("%s/executions/old-%d", jobID, i), Number: i + 1}
		x.Properties.Status = executionSucceeded
		s.store.Put(&core.Resource{Cloud: "azure", ID: x.ID, Type: typeJobExecution, Name: fmt.Sprintf("old-%d", i),
			ParentID: jobID, Body: mustJSON(x)})
	}
	name := startJob(t, srv, nil)
	s.waitForJobs()
	xs := s.executionsOf(jobID)
	if len(xs) != 100 || xs[0].Name != name || s.store.Exists(jobID+"/executions/old-3") || !s.store.Exists(jobID+"/executions/old-4") {
		t.Errorf("%d kept, newest %s", len(xs), xs[0].Name)
	}
}

// --- restarts --------------------------------------------------------------------

// killed is the store and the Docker of a Nimbus that was killed with an
// execution running, and another Nimbus on them.
func killed(t *testing.T) (*httptest.Server, *Server, *docker.Fake, string) {
	t.Helper()
	srv, s, f := newJobServer(t, nil)
	name := startJob(t, srv, nil)
	poll(t, "one running", func() bool { return len(f.Containers()) == 1 })
	res, _ := s.store.Get(jobID + "/executions/" + name)
	store, _ := core.NewStore(core.NewBus(100), "")
	for _, r := range s.store.List(nil) {
		store.Put(r)
	}
	store.Put(res)
	next := New(Config{PublicURL: srv.URL}, store, core.NewBus(100))
	next.useDocker(f)
	srv2 := httptest.NewTLSServer(http.HandlerFunc(next.ServeHTTP))
	testServers[srv2] = next
	t.Cleanup(func() { delete(testServers, srv2); srv2.Close(); next.waitForJobs() })
	// The first goes on polling what it started, as no killed process would;
	// what it saves goes to its own store.
	return srv2, next, f, name
}

func TestARestartTakesUpAnExecution(t *testing.T) {
	for what, c := range map[string]struct {
		before, after int // the exit code before the restart, or after it; -1 is neither
		gone          bool
		want          string
		runs          int
	}{
		"running, then ends":     {-1, 0, false, "Succeeded", 1},
		"running, then fails":    {-1, 4, false, "Failed", 1},
		"ended while it was off": {0, -1, false, "Succeeded", 1},
		"failed while it was off": {
			4, -1, false, "Failed", 1},
		"its container is gone": {-1, 0, true, "Succeeded", 2},
	} {
		t.Run(what, func(t *testing.T) {
			srv, s, f, name := killed(t)
			ctr := f.Containers()[0].Name
			if c.before >= 0 {
				f.Exit(ctr, c.before)
			}
			if c.gone {
				_ = f.Remove(context.Background(), ctr)
			}
			s.reattach(context.Background())
			if c.after >= 0 {
				poll(t, "it runs", func() bool { return len(f.Containers()) == 1 })
				if st, _ := executionStatus(t, srv, name); st != "Running" {
					t.Errorf("after the restart it is %s", st)
				}
				f.Exit(ctr, c.after)
			}
			s.waitForJobs()
			if st, x := executionStatus(t, srv, name); st != c.want || len(f.Runs) != c.runs {
				t.Errorf("after %d runs: %v", len(f.Runs), x)
			}
		})
	}
}

func TestARestartFinishesAStop(t *testing.T) {
	srv, s, f, name := killed(t)
	_ = s.updateExecution(jobID+"/executions/"+name, func(x *execution) error {
		x.Properties.Status = executionStopped
		return nil
	})
	s.reattach(context.Background())
	s.waitForJobs()
	if st, x := executionStatus(t, srv, name); st != "Stopped" || x["nimbusUnfinished"] != nil || f.Containers()[0].Running {
		t.Errorf("%v, container running %v", x, f.Containers()[0].Running)
	}
}

func TestARestartFinishesDeletingAJob(t *testing.T) {
	_, s, f, _ := killed(t)
	s.store.MarkDeleting(jobID)
	s.reattach(context.Background())
	s.waitForJobs()
	if len(f.Containers()) != 0 || s.store.Exists(jobID) {
		t.Errorf("left %+v, the job %v", f.Containers(), s.store.Exists(jobID))
	}
}

// Without --persist nothing outlives Nimbus, of its own. Found by hand: one
// stopping took the containers of another on the same machine.
func TestShuttingDownLeavesAnotherNimbussContainers(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	startJob(t, srv, nil)
	poll(t, "one running", func() bool { return len(f.Containers()) == 1 })
	_, _ = f.Run(context.Background(), docker.RunOptions{Name: "theirs", Labels: map[string]string{
		docker.LabelRole: batch.Role, docker.LabelResource: jobID + "x/executions/e"}})
	s.Shutdown(context.Background())
	if cs := f.Containers(); len(cs) != 1 || cs[0].Name != "theirs" {
		t.Errorf("left %+v", cs)
	}
}

// An execution is on record before its container is made.
func TestAnExecutionIsSavedBeforeItRuns(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	var mu sync.Mutex
	saved := false
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) {
		r, err := s.store.Get(o.Labels[docker.LabelResource])
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			x := readExecution(r)
			saved = x.Unfinished && !x.Replicas[0].Started.IsZero()
		}
		return 0, true
	}
	startJob(t, srv, nil)
	s.waitForJobs()
	if !saved {
		t.Error("the container was made with nothing saved")
	}
}

// --- logs --------------------------------------------------------------------------

func TestAnExecutionsOutputReachesTheWorkspace(t *testing.T) {
	srv, s, f := newJobServer(t, nil)
	customer, _ := newWorkspace(t, srv, "w")
	mustPut(t, srv, envPath, map[string]any{"location": "eastus", "properties": map[string]any{
		"appLogsConfiguration": map[string]any{"destination": "log-analytics",
			"logAnalyticsConfiguration": map[string]any{"customerId": customer}}}})
	name := startJob(t, srv, nil)
	poll(t, "one running", func() bool { return len(f.Containers()) == 1 })
	ctr := f.Containers()[0]
	id := jobID + "/executions/" + name
	f.LogOutput = map[string][]byte{ctr.Name: []byte("one\n\ntwo\n")}
	s.ingestJobLogs(context.Background(), id, f.Containers())
	s.ingestJobLogs(context.Background(), id, f.Containers())
	s.jobLog.mu.Lock()
	s.jobLog.read = nil // a restart
	s.jobLog.mu.Unlock()
	f.LogOutput = map[string][]byte{ctr.Name: []byte("one\n\ntwo\nthree\n")}
	f.Exit(ctr.Name, 0)
	s.waitForJobs()

	// Microsoft's query, from "Create a job with Azure Container Apps".
	q := "ContainerAppConsoleLogs_CL | where ContainerGroupName_s startswith '" + name + "' | order by _timestamp_d asc"
	table, err := runKQL(q, s.logs.all(customer))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := range table.Rows {
		got = append(got, logValue(table, i, "Log_s"))
	}
	if strings.Join(got, " ") != "one two three" {
		t.Errorf("the query answers %q", got)
	}
	if v := logValue(table, 0, "ContainerAppName_s"); v != "j" {
		t.Errorf("under the name %q", v)
	}
}
