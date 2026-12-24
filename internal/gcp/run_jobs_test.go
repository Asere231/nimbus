package gcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

const (
	jobsPath = "/v2/projects/nimbus-local/locations/us-central1/jobs"
	jobID    = regionUC1 + "/jobs/job"
	knJobs   = "http://us-central1-run.nimbus.localhost:4703/apis/run.googleapis.com/v1/namespaces/nimbus-local/"
)

// jobServer is a server whose containers exit with what code says, or run on
// for -1.
func jobServer(t *testing.T, code func(o docker.RunOptions) int) (*Server, *docker.Fake) {
	t.Helper()
	s, f, _ := runServer(t)
	t.Cleanup(func() { s.jobs.Shutdown(context.Background()) })
	f.SetExitOnRun(func(o docker.RunOptions) (int, bool) { n := code(o); return max(n, 0), n >= 0 })
	return s, f
}

func always(n int) func(docker.RunOptions) int { return func(docker.RunOptions) int { return n } }

func makeJob(t *testing.T, s *Server, tmpl string) map[string]any {
	t.Helper()
	op := must(t, s, http.MethodPost, jobsPath+"?jobId=job", `{"template":`+tmpl+`}`)
	if op["done"] != true {
		t.Fatalf("%v", op)
	}
	return mapOf(op["response"])
}

const oneTask = `{"template":{"containers":[{"image":"nginx:1"}]}}`

func runOf(t *testing.T, s *Server, body string) (name string, op map[string]any) {
	t.Helper()
	op = must(t, s, http.MethodPost, jobsPath+"/job:run", body)
	latest := mapOf(must(t, s, http.MethodGet, jobsPath+"/job", "")["latestCreatedExecution"])
	return str(latest["name"]), op
}

func TestAJobIsMadeAndRun(t *testing.T) {
	s, f := jobServer(t, always(0))
	job := makeJob(t, s, `{"taskCount":3,"parallelism":2,"labels":{"a":"b"},"template":{"maxRetries":1,"timeout":"30s","containers":[
		{"image":"nginx:1","command":["sh","-c"],"args":["x"],"env":[{"name":"A","value":"1"}],"workingDir":"/w","resources":{"limits":{"cpu":"2","memory":"1Gi"}}}]}}`)
	if job["name"] != jobID || job["generation"] != "1" || job["observedGeneration"] != "1" || job["executionCount"] != 0.0 ||
		mapOf(job["terminalCondition"])["state"] != "CONDITION_SUCCEEDED" || job["latestCreatedExecution"] != nil {
		t.Errorf("%v", job)
	}
	if n := len(f.AllRuns()); n != 0 {
		t.Errorf("making a job ran %d containers", n)
	}
	name, op := runOf(t, s, "")
	if !strings.HasPrefix(name, "job-") {
		t.Errorf("the execution is called %q", name)
	}
	s.waitForStarts()
	done := must(t, s, http.MethodGet, "/v2/"+str(op["name"]), "")
	x := mapOf(done["response"])
	if done["done"] != true || x["name"] != jobID+"/executions/"+name || x["succeededCount"] != 3.0 || x["failedCount"] != 0.0 || x["runningCount"] != 0.0 ||
		x["taskCount"] != 3.0 || x["parallelism"] != 2.0 || x["job"] != "job" || x["completionTime"] == nil || x["reconciling"] != false || mapOf(x["labels"])["a"] != "b" {
		t.Errorf("%v", done)
	}
	if x[executionField] != nil {
		t.Error("Nimbus's own state is in the answer")
	}
	var index []string
	for _, o := range f.AllRuns() {
		index = append(index, o.Env["CLOUD_RUN_TASK_INDEX"])
		if o.Env["CLOUD_RUN_JOB"] != "job" || o.Env["CLOUD_RUN_EXECUTION"] != name || o.Env["CLOUD_RUN_TASK_COUNT"] != "3" || o.Env["CLOUD_RUN_TASK_ATTEMPT"] != "0" || o.Env["A"] != "1" ||
			o.Entrypoint != "sh" || o.WorkDir != "/w" || o.CPUs != 2 || o.Memory != 1<<30 || len(o.Ports) != 0 {
			t.Errorf("%+v", o)
		}
	}
	if slices.Sort(index); !reflect.DeepEqual(index, []string{"0", "1", "2"}) {
		t.Errorf("tasks %v", index)
	}
	job = must(t, s, http.MethodGet, jobsPath+"/job", "")
	if latest := mapOf(job["latestCreatedExecution"]); job["executionCount"] != 1.0 || latest["completionStatus"] != executionSucceeded || latest["completionTime"] == nil {
		t.Errorf("%v", job)
	}
	tasks := must(t, s, http.MethodGet, jobsPath+"/job/executions/"+name+"/tasks", "")["tasks"].([]any)
	second := mapOf(tasks[1])
	if len(tasks) != 3 || second["index"] != 1.0 || second["maxRetries"] != 1.0 || second["completionTime"] == nil || mapOf(second["lastAttemptResult"])["exitCode"] != 0.0 {
		t.Errorf("%v", tasks)
	}
	if one := must(t, s, http.MethodGet, "/v2/"+str(second["name"]), ""); !reflect.DeepEqual(one, second) {
		t.Errorf("%v", one)
	}
	if list := must(t, s, http.MethodGet, jobsPath+"/job/executions", "")["executions"].([]any); len(list) != 1 {
		t.Errorf("%v", list)
	}
	if list := must(t, s, http.MethodGet, jobsPath, "")["jobs"].([]any); len(list) != 1 {
		t.Errorf("%v", list)
	}
}

func TestAJobsDefaults(t *testing.T) {
	s, _ := jobServer(t, always(0))
	job := makeJob(t, s, oneTask)
	want := jsonMap(t, `{"taskCount":1,"template":{"maxRetries":3,"timeout":"600s","containers":[{"image":"nginx:1","resources":{"limits":{"cpu":"1000m","memory":"512Mi"}}}]}}`)
	if !reflect.DeepEqual(job["template"], want) {
		t.Errorf("%v", job["template"])
	}
}

func TestATaskIsTriedAgain(t *testing.T) {
	s, f := jobServer(t, func(o docker.RunOptions) int {
		if o.Env["CLOUD_RUN_TASK_INDEX"] == "1" && o.Env["CLOUD_RUN_TASK_ATTEMPT"] != "2" {
			return 7
		}
		return 0
	})
	makeJob(t, s, `{"taskCount":2,"template":{"maxRetries":2,"containers":[{"image":"nginx:1"}]}}`)
	name, _ := runOf(t, s, "")
	s.waitForStarts()
	x := must(t, s, http.MethodGet, jobsPath+"/job/executions/"+name, "")
	if x["succeededCount"] != 2.0 || x["retriedCount"] != 1.0 || len(f.AllRuns()) != 4 {
		t.Errorf("%v after %d containers", x, len(f.AllRuns()))
	}

	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 7, true })
	name, op := runOf(t, s, `{"overrides":{"taskCount":1}}`)
	s.waitForStarts()
	x = must(t, s, http.MethodGet, jobsPath+"/job/executions/"+name, "")
	cond := mapOf(x["conditions"].([]any)[0])
	if x["failedCount"] != 1.0 || cond["type"] != "Completed" || cond["state"] != "CONDITION_FAILED" || cond["executionReason"] != "NON_ZERO_EXIT_CODE" || !strings.Contains(str(cond["message"]), "code 7") {
		t.Errorf("%v", x)
	}
	if failed := mapOf(must(t, s, http.MethodGet, "/v2/"+str(op["name"]), "")["error"]); !strings.Contains(str(failed["message"]), "code 7") {
		t.Errorf("the operation says %v", failed)
	}
	task := mapOf(must(t, s, http.MethodGet, jobsPath+"/job/executions/"+name+"/tasks", "")["tasks"].([]any)[0])
	if result := mapOf(task["lastAttemptResult"]); result["exitCode"] != 7.0 || mapOf(result["status"])["code"] != 2.0 || task["retried"] != 2.0 {
		t.Errorf("%v", task)
	}
}

func TestARunsOverrides(t *testing.T) {
	s, f := jobServer(t, always(0))
	makeJob(t, s, `{"taskCount":3,"parallelism":2,"template":{"containers":[{"name":"m","image":"nginx:1","args":["a"],"env":[{"name":"A","value":"1"},{"name":"B","value":"1"}]},{"name":"n","image":"redis:7"}]}}`)
	name, _ := runOf(t, s, `{"overrides":{"taskCount":1,"timeout":"5s","containerOverrides":[{"name":"m","args":["b","c"],"env":[{"name":"B","value":"2"},{"name":"C","value":"3"}]}]}}`)
	s.waitForStarts()
	x := must(t, s, http.MethodGet, jobsPath+"/job/executions/"+name, "")
	if x["taskCount"] != 1.0 || x["parallelism"] != 1.0 || mapOf(x["template"])["timeout"] != "5s" {
		t.Errorf("%v", x)
	}
	runs := f.AllRuns()
	if o := runs[len(runs)-1]; len(runs) != 2 || o.Image != "nginx:1" || !reflect.DeepEqual(o.Args, []string{"b", "c"}) || o.Env["A"] != "1" || o.Env["B"] != "2" || o.Env["C"] != "3" {
		t.Errorf("%+v", runs)
	}
	if job := must(t, s, http.MethodGet, jobsPath+"/job", ""); mapOf(job["template"])["taskCount"] != 3.0 || !strings.Contains(mustJSON(job), `"value":"1"},{"name":"B","value":"1"}`) {
		t.Errorf("the job itself has changed: %v", job)
	}
	runOf(t, s, `{"overrides":{"containerOverrides":[{"name":"m","clearArgs":true}]}}`)
	s.waitForStarts()
	runs = f.AllRuns()
	if o := runs[len(runs)-1]; len(o.Args) != 0 {
		t.Errorf("%+v", o)
	}
	for body, says := range map[string]string{
		`{"overrides":{"containerOverrides":[{"name":"x"}]}}`: `"x"`, `{"overrides":{"containerOverrides":[{}]}}`: "does not have",
		`{"overrides":{"timeout":"700000s"}}`: "timeout", `{"overrides":{"taskCount":-1}}`: "taskCount",
	} {
		if code, out := askFor(t, s, http.MethodPost, jobsPath+"/job:run", body); code != 400 || !strings.Contains(mustJSON(out), strings.Trim(says, `"`)) {
			t.Errorf("%s: %d %v", body, code, out)
		}
	}
	if code, _ := askFor(t, s, http.MethodPost, jobsPath+"/job:run", `{"etag":"old"}`); code != 409 {
		t.Errorf("a stale etag: %d", code)
	}
	before := len(f.AllRuns())
	must(t, s, http.MethodPost, jobsPath+"/job:run", `{"validateOnly":true}`)
	s.waitForStarts()
	if len(f.AllRuns()) != before {
		t.Error("validateOnly ran it")
	}
}

func TestAnExecutionIsCancelled(t *testing.T) {
	s, f := jobServer(t, func(o docker.RunOptions) int {
		if o.Env["CLOUD_RUN_TASK_INDEX"] == "0" {
			return 0
		}
		return -1
	})
	makeJob(t, s, `{"taskCount":3,"parallelism":1,"template":{"containers":[{"image":"nginx:1"}]}}`)
	name, op := runOf(t, s, "")
	path := jobsPath + "/job/executions/" + name
	until(t, "the second task", func() bool {
		x := must(t, s, http.MethodGet, path, "")
		return x["runningCount"] == 1.0 && x["succeededCount"] == 1.0 && len(f.AllRuns()) == 2
	})
	if x := must(t, s, http.MethodGet, path, ""); x["reconciling"] != true || x["completionTime"] != nil || mapOf(x["conditions"].([]any)[0])["state"] != "CONDITION_RECONCILING" {
		t.Errorf("%v", x)
	}
	must(t, s, http.MethodPost, path+":cancel", "{}")
	s.waitForStarts()
	x := must(t, s, http.MethodGet, path, "")
	if x["cancelledCount"] != 2.0 || x["succeededCount"] != 1.0 || x["runningCount"] != 0.0 || mapOf(x["conditions"].([]any)[0])["executionReason"] != "CANCELLED" || x["completionTime"] == nil {
		t.Errorf("%v", x)
	}
	for _, c := range f.Containers() {
		if c.Running {
			t.Errorf("%s still runs", c.Name)
		}
	}
	if failed := mapOf(must(t, s, http.MethodGet, "/v2/"+str(op["name"]), "")["error"]); !strings.Contains(str(failed["message"]), "cancelled") {
		t.Errorf("the run's operation: %v", failed)
	}
	if code, _ := askFor(t, s, http.MethodPost, path+":cancel", "{}"); code != 400 {
		t.Errorf("cancelling it twice: %d", code)
	}
	var states []string
	_, list := kn(t, s, "GET", knJobs+"tasks", "")
	for _, item := range list["items"].([]any) {
		states = append(states, str(mapOf(mapOf(mapOf(item)["metadata"])["labels"])[labelState]))
	}
	if !reflect.DeepEqual(states, []string{"Succeeded", "Cancelled", "Abandoned"}) {
		t.Errorf("%v", states)
	}
}

func TestWhatRunsGoesWithItsJobAndItsExecution(t *testing.T) {
	s, f := jobServer(t, always(-1))
	makeJob(t, s, oneTask)
	first, _ := runOf(t, s, "")
	second, _ := runOf(t, s, "")
	until(t, "two containers", func() bool { return len(f.Containers()) == 2 })
	must(t, s, http.MethodDelete, jobsPath+"/job/executions/"+second, "")
	if cs := f.Containers(); len(cs) != 1 || !strings.HasSuffix(cs[0].Labels[docker.LabelResource], first) {
		t.Errorf("%v", cs)
	}
	if latest := mapOf(must(t, s, http.MethodGet, jobsPath+"/job", "")["latestCreatedExecution"]); latest["deleteTime"] == nil {
		t.Errorf("%v", latest)
	}
	must(t, s, http.MethodDelete, jobsPath+"/job", "")
	s.waitForStarts()
	if n := len(f.Containers()); n != 0 || s.store.Exists(jobID+"/executions/"+first) {
		t.Errorf("%d containers, and the execution is there: %v", n, s.store.Exists(jobID+"/executions/"+first))
	}
	if code, _ := askFor(t, s, http.MethodGet, jobsPath+"/job", ""); code != 404 {
		t.Errorf("%d", code)
	}
}

// Only the newest execution that has ended keeps its containers.
func TestOldExecutionsAreTidied(t *testing.T) {
	s, f := jobServer(t, always(0))
	makeJob(t, s, oneTask)
	var last string
	for range 3 {
		last, _ = runOf(t, s, "")
		s.waitForStarts()
	}
	if cs := f.Containers(); len(cs) != 1 || !strings.HasSuffix(cs[0].Labels[docker.LabelResource], last) {
		t.Errorf("%v", cs)
	}
	list := must(t, s, http.MethodGet, jobsPath+"/job/executions", "")["executions"].([]any)
	if len(list) != 3 || lastSegment(str(mapOf(list[0])["name"])) != last {
		t.Errorf("%v", list)
	}
}

func TestAJobIsChanged(t *testing.T) {
	s, _ := jobServer(t, always(0))
	job := makeJob(t, s, oneTask)
	op := must(t, s, http.MethodPatch, jobsPath+"/job?updateMask=labels", `{"labels":{"a":"b"},"template":{"template":{"containers":[{"image":"nginx:2"}]}}}`)
	now := mapOf(op["response"])
	if now["generation"] != "2" || now["etag"] == job["etag"] || mapOf(now["labels"])["a"] != "b" || strings.Contains(mustJSON(now), "nginx:2") || now["createTime"] != job["createTime"] || now["uid"] != job["uid"] {
		t.Errorf("%v", now)
	}
	delete(now, "@type")
	if code, _ := askFor(t, s, http.MethodPatch, jobsPath+"/job", `{"etag":`+mustJSON(job["etag"])+`,`+oneTask[1:]); code != 409 {
		t.Errorf("a stale etag: %d", code)
	}
	must(t, s, http.MethodPatch, jobsPath+"/job?validateOnly=true", `{"template":{"template":{"containers":[{"image":"nginx:2"}]}}}`)
	if got := must(t, s, http.MethodGet, jobsPath+"/job", ""); !reflect.DeepEqual(got, now) {
		t.Errorf("%v", got)
	}
	if code, _ := askFor(t, s, http.MethodPatch, jobsPath+"/new", `{"template":`+oneTask+`}`); code != 404 {
		t.Errorf("a job that is not there: %d", code)
	}
	must(t, s, http.MethodPatch, jobsPath+"/new?allowMissing=true", `{"template":`+oneTask+`}`)
	if code, _ := askFor(t, s, http.MethodPost, jobsPath+"?jobId=job", `{"template":`+oneTask+`}`); code != 409 {
		t.Errorf("a second of one name: %d", code)
	}
	must(t, s, http.MethodPost, jobsPath+"?jobId=dry&validateOnly=true", `{"template":`+oneTask+`}`)
	if s.store.Exists(regionUC1 + "/jobs/dry") {
		t.Error("validateOnly made it")
	}
}

func TestAJobIsChecked(t *testing.T) {
	s, _ := jobServer(t, always(0))
	task := func(rest string) string {
		return `{"template":{"template":{"containers":[{"image":"a"}]` + rest + `}}}`
	}
	exec := func(rest string) string {
		return `{"template":{"template":{"containers":[{"image":"a"}]}` + rest + `}}`
	}
	top := func(rest string) string { return `{"template":` + oneTask + rest + `}` }
	one := func(rest string) string {
		return `{"template":{"template":{"containers":[{"name":"m","image":"a"` + rest + `},{"name":"n","image":"b"}]}}}`
	}
	for _, c := range []struct{ name, doc, says string }{
		{"ok", task(``), ""}, {"Bad", task(``), "Invalid job name"}, {"ok", `{}`, "container image"}, {"ok", `{"template":{}}`, "container image"},
		{"ok", exec(`,"taskCount":10000`), ""}, {"ok", exec(`,"taskCount":10001`), "taskCount"}, {"ok", exec(`,"taskCount":2,"parallelism":3`), "parallelism"}, {"ok", exec(`,"parallelism":-1`), "parallelism"},
		{"ok", task(`,"maxRetries":10`), ""}, {"ok", task(`,"maxRetries":11`), "maxRetries"}, {"ok", task(`,"maxRetries":0`), ""},
		{"ok", task(`,"timeout":"604800s"`), ""}, {"ok", task(`,"timeout":"604801s"`), "timeout"},
		{"ok", one(`,"ports":[{"containerPort":80}]`), "no ports"}, {"ok", one(``), ""}, {"ok", one(`,"env":[{"name":"PORT","value":"1"}]`), ""}, {"ok", one(`,"env":[{"name":"CLOUD_RUN_JOB","value":"1"}]`), "reserved"},
		{"ok", one(`,"resources":{"limits":{"memory":"256Mi"}}`), "512 MiB"},
		{"ok", top(`,"binaryAuthorization":{"useDefault":true}`), "attests"}, {"ok", top(`,"labels":{"run.googleapis.com/x":"y"}`), "namespace"}, {"ok", exec(`,"labels":{"run.googleapis.com/x":"y"}`), "namespace"},
		{"ok", top(`,"startExecutionToken":"a","runExecutionToken":"b"`), "not both"}, {"ok", top(`,"startExecutionToken":"A B"`), "Invalid startExecutionToken"},
		{"ok", top(`,"runExecutionToken":"` + strings.Repeat("a", 61) + `"`), "63"},
	} {
		code, out := askFor(t, s, http.MethodPost, jobsPath+"?validateOnly=true&jobId="+c.name, c.doc)
		if c.says == "" && code != 200 || c.says != "" && (code != 400 || !strings.Contains(mustJSON(out), c.says)) {
			t.Errorf("%s: %d %v, want %q", c.doc, code, out, c.says)
		}
	}
}

// A job's containers share a volume whoever starts first, and a sidecar that
// runs on does not keep the task.
func TestAJobWithSidecars(t *testing.T) {
	s, f := jobServer(t, func(o docker.RunOptions) int { return map[string]int{"nginx:1": 0, "redis:7": -1}[o.Image] })
	makeJob(t, s, `{"template":{"volumes":[{"name":"v","emptyDir":{}}],"containers":[{"name":"m","image":"nginx:1","dependsOn":["n"],"volumeMounts":[{"name":"v","mountPath":"/v"}]},
		{"name":"n","image":"redis:7","volumeMounts":[{"name":"v","mountPath":"/v"}]}]}}`)
	name, _ := runOf(t, s, "")
	s.waitForStarts()
	if x := must(t, s, http.MethodGet, jobsPath+"/job/executions/"+name, ""); x["succeededCount"] != 1.0 {
		t.Errorf("%v", x)
	}
	runs := f.AllRuns()
	if side, main := runs[0], runs[1]; side.Image != "redis:7" || !reflect.DeepEqual(side.Anonymous, []string{"/v"}) || len(main.Anonymous) != 0 ||
		!reflect.DeepEqual(main.VolumesFrom, []string{side.Name}) || main.Network != docker.NamespaceOf(side.Name) {
		t.Errorf("%+v", runs)
	}
}

func TestAnExecutionTokenRunsTheJobOnce(t *testing.T) {
	s, f := jobServer(t, always(0))
	op := must(t, s, http.MethodPost, jobsPath+"?jobId=job", `{"runExecutionToken":"one","template":`+oneTask+`}`)
	s.waitForStarts()
	if done := s.lros.get(str(op["name"])); !done.Done || done.Error != nil || mapOf(done.Response["latestCreatedExecution"])["name"] != "job-one" {
		t.Errorf("%+v", done)
	}
	must(t, s, http.MethodPatch, jobsPath+"/job?updateMask=labels", `{"labels":{"a":"b"}}`)
	s.waitForStarts()
	must(t, s, http.MethodDelete, jobsPath+"/job/executions/job-one", "")
	must(t, s, http.MethodPatch, jobsPath+"/job?updateMask=labels", `{"labels":{"a":"c"}}`)
	s.waitForStarts()
	if n := len(f.AllRuns()); n != 1 {
		t.Errorf("ran %d times with one token", n)
	}
	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 1, true })
	op = must(t, s, http.MethodPatch, jobsPath+"/job", `{"runExecutionToken":"two","template":{"template":{"maxRetries":0,"containers":[{"image":"nginx:1"}]}}}`)
	s.waitForStarts()
	if done := s.lros.get(str(op["name"])); done.Error == nil {
		t.Errorf("%+v", done)
	}
}

func TestARestartFinishesExecutions(t *testing.T) {
	s, f := jobServer(t, always(-1))
	makeJob(t, s, `{"taskCount":2,"template":{"containers":[{"image":"nginx:1"}]}}`)
	name, _ := runOf(t, s, "")
	until(t, "both tasks", func() bool { return len(f.Containers()) == 2 })
	id := jobID + "/executions/" + name
	// The record a killed Nimbus leaves: one task over, and one whose
	// container has ended since.
	r, _ := s.store.Get(id)
	s.jobs.Stop(context.Background(), id)
	s.store.Put(r)
	for _, c := range f.Containers() {
		f.Exit(c.Name, 0)
	}
	if w := s.savedWork(); !reflect.DeepEqual(w.executions, []string{id}) || w.unfinished() != 1 {
		t.Fatalf("%+v", w)
	}
	s.reattach(context.Background())
	s.waitForStarts()
	if x := must(t, s, http.MethodGet, jobsPath+"/job/executions/"+name, ""); x["succeededCount"] != 2.0 || len(f.AllRuns()) != 2 {
		t.Errorf("%v after %d containers", x, len(f.AllRuns()))
	}
	if w := s.savedWork(); len(w.executions) != 0 {
		t.Errorf("%v", w.executions)
	}
	// One cancelled with its containers still up is stopped.
	s.updateExecution(id, func(st *executionState) bool { st.Status, st.Unfinished = executionCancelled, true; return true })
	_ = f.Start(context.Background(), f.Containers()[0].Name)
	s.reattach(context.Background())
	s.waitForStarts()
	for _, c := range f.Containers() {
		if c.Running {
			t.Errorf("%s still runs", c.Name)
		}
	}
	if w := s.savedWork(); len(w.executions) != 0 {
		t.Errorf("%v", w.executions)
	}
}

// What gcloud run jobs create and execute send (592.0.0).
const knativeJob = `{"apiVersion":"run.googleapis.com/v1","kind":"Job","metadata":{"name":"job","namespace":"nimbus-local","labels":{"team":"a"},
  "annotations":{"run.googleapis.com/client-name":"gcloud","run.googleapis.com/client-version":"592.0.0","run.googleapis.com/novel":"x","mine":"m"}},
 "spec":{"template":{"metadata":{"labels":{"client.knative.dev/nonce":"abc","tier":"t"},"annotations":{"run.googleapis.com/execution-environment":"gen2","run.googleapis.com/client-name":"gcloud"}},
  "spec":{"parallelism":1,"taskCount":2,"template":{"spec":{"maxRetries":1,"timeoutSeconds":"60","serviceAccountName":"a@nimbus-local.iam.gserviceaccount.com",
   "containers":[{"image":"nginx:1","args":["x"],"env":[{"name":"A","value":"1"}],"resources":{"limits":{"cpu":"2","memory":"1Gi"}}}]}}}}}}`

func TestGcloudRunsJobs(t *testing.T) {
	s, f := jobServer(t, always(0))
	if code, out := kn(t, s, "POST", knJobs+"jobs?dryRun=all", knativeJob); code != 200 || s.store.Exists(jobID) {
		t.Errorf("%d %v", code, out)
	}
	code, out := kn(t, s, "POST", knJobs+"jobs", knativeJob)
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	v2 := must(t, s, http.MethodGet, jobsPath+"/job", "")
	tmpl := mapOf(v2["template"])
	task := mapOf(tmpl["template"])
	if v2["client"] != "gcloud" || mapOf(v2["annotations"])["mine"] != "m" || mapOf(v2["labels"])["team"] != "a" || tmpl["taskCount"] != 2.0 || tmpl["parallelism"] != 1.0 || mapOf(tmpl["labels"])["tier"] != "t" || tmpl["client"] != "gcloud" ||
		task["timeout"] != "60s" || task["maxRetries"] != 1.0 || task["executionEnvironment"] != "EXECUTION_ENVIRONMENT_GEN2" || task["serviceAccount"] != "a@nimbus-local.iam.gserviceaccount.com" ||
		task["labels"] != nil || task["client"] != nil || mapOf(containersOf(task)[0]["resources"])["cpuIdle"] != nil {
		t.Errorf("%v", v2)
	}
	_, got := kn(t, s, "GET", knJobs+"jobs/job", "")
	if !reflect.DeepEqual(got, out) {
		t.Errorf("read %v\nmade %v", got, out)
	}
	if when := mapOf(mapOf(got["metadata"])["labels"])["run.googleapis.com/lastUpdatedTime"]; when != v2["updateTime"] || when == nil {
		t.Errorf("last updated %v", when)
	}
	sent := jsonMap(t, knativeJob)
	for _, k := range []string{"labels", "annotations"} {
		for key, v := range mapOf(mapOf(sent["metadata"])[k]) {
			if mapOf(mapOf(got["metadata"])[k])[key] != v {
				t.Errorf("metadata.%s has lost %s", k, key)
			}
		}
	}
	if a, b := mapOf(got["spec"])["template"], mapOf(sent["spec"])["template"]; !reflect.DeepEqual(a, b) {
		t.Errorf("read %v\nsent %v", a, b)
	}
	// A replace takes what was read.
	mapOf(mapOf(mapOf(got["spec"])["template"])["spec"])["taskCount"] = 1
	if code, out := kn(t, s, "PUT", knJobs+"jobs/job", mustJSON(got)); code != 200 || mapOf(out["metadata"])["generation"] != 2.0 {
		t.Errorf("%d %v", code, out)
	}
	if code, _ := kn(t, s, "PUT", knJobs+"jobs/job", mustJSON(got)); code != 409 {
		t.Errorf("a stale resourceVersion: %d", code)
	}

	code, x := kn(t, s, "POST", knJobs+"jobs/job:run", `{"overrides":{"taskCount":2,"timeoutSeconds":9,"containerOverrides":[{"args":["y"]}]}}`)
	name := str(mapOf(x["metadata"])["name"])
	if code != 200 || x["kind"] != "Execution" || mapOf(mapOf(x["metadata"])["labels"])[labelJob] != "job" || mapOf(x["spec"])["taskCount"] != 2.0 {
		t.Fatalf("%d %v", code, x)
	}
	_, x = kn(t, s, "GET", knJobs+"executions/"+name, "")
	status := mapOf(x["status"])
	conds := map[string]any{}
	for _, c := range status["conditions"].([]any) {
		conds[str(mapOf(c)["type"])] = mapOf(c)["status"]
	}
	if status["succeededCount"] != 2.0 || conds["Completed"] != "True" || conds["Started"] != "True" || mapOf(mapOf(mapOf(mapOf(x["spec"])["template"])["spec"]))["timeoutSeconds"] != "9" {
		t.Errorf("%v", x)
	}
	if o := f.AllRuns()[0]; !reflect.DeepEqual(o.Args, []string{"y"}) {
		t.Errorf("%+v", o)
	}
	for selector, want := range map[string]int{"": 2, labelExecution + "%20=%20" + name: 2, labelState + "%20in%20(Running,Succeeded)": 2, labelState + "%20in%20(Failed)": 0, labelState + "%20notin%20(Failed)," + labelExecution + "=" + name: 2} {
		if _, list := kn(t, s, "GET", knJobs+"tasks?labelSelector="+selector, ""); len(list["items"].([]any)) != want {
			t.Errorf("%s: %v", selector, list)
		}
	}
	if code, one := kn(t, s, "GET", knJobs+"tasks/"+name+"-task1", ""); code != 200 || mapOf(one["status"])["index"] != 1.0 || mapOf(mapOf(one["status"])["lastAttemptResult"])["exitCode"] != 0.0 {
		t.Errorf("%d %v", code, one)
	}
	if code, out := kn(t, s, "POST", knJobs+"executions/"+name+":cancel", "{}"); code != 400 {
		t.Errorf("%d %v", code, out)
	}
	if code, _ := kn(t, s, "DELETE", knJobs+"executions/"+name, ""); code != 200 {
		t.Errorf("%d", code)
	}
	if code, _ := kn(t, s, "DELETE", knJobs+"jobs/job", ""); code != 200 || len(f.Containers()) != 0 {
		t.Errorf("%d, and %d containers", code, len(f.Containers()))
	}
	for _, bad := range []string{"jobs/job", "executions/x", "tasks/x", "things", "jobs/a/b"} {
		if code, _ := kn(t, s, "GET", knJobs+bad, ""); code != 404 {
			t.Errorf("%s: %d", bad, code)
		}
	}
}

func TestRunningAJobNeedsItsOwnPermissions(t *testing.T) {
	s := newEnforcingServer(t, "")
	f := docker.NewFakeFor(t)
	s.UseDocker(f)
	f.Images["nginx:1"] = true
	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 0, true })
	t.Cleanup(s.waitForStarts)
	must(t, s, http.MethodPost, jobsPath+"?jobId=job", `{"template":`+oneTask+`}`)
	const invoker, developer = "user:invoker@x.com", "user:dev@x.com"
	setProject(t, s, `{"role":"roles/run.invoker","members":["`+invoker+`"]}`, `{"role":"roles/run.developer","members":["`+developer+`"]}`)
	for _, c := range []struct {
		who, path, body string
		want            int
	}{
		{invoker, jobsPath + "/job:run", `{}`, 200}, {invoker, jobsPath + "/job:run", `{"overrides":{"taskCount":2}}`, 403},
		{developer, jobsPath + "/job:run", `{"overrides":{"taskCount":2}}`, 200},
		{invoker, knJobs + "jobs/job:run", `{"overrides":{"taskCount":2}}`, 403}, {invoker, knJobs + "jobs/job:run", `{}`, 200},
		{invoker, jobsPath + "?jobId=two", `{"template":` + oneTask + `}`, 403},
	} {
		if code, out := gcpAs(t, s, c.who, http.MethodPost, c.path, c.body); code != c.want {
			t.Errorf("%s %s %s: %d %s", c.who, c.path, c.body, code, out)
		}
	}
}

func TestAJobWithATokenIsRunByItsWriter(t *testing.T) {
	s := newEnforcingServer(t, "")
	setProject(t, s, `{"role":"roles/run.viewer","members":["user:v@x.com"]}`)
	r := httptest.NewRequest("POST", jobsPath, nil)
	r.Header.Set("Authorization", "Bearer user:v@x.com")
	for doc, want := range map[string]bool{`{}`: true, `{"startExecutionToken":"a"}`: false, `{"runExecutionToken":"a"}`: false} {
		if aerr := s.mayWriteJob(r, jsonMap(t, doc), "us-central1", "job"); (aerr == nil) != want || aerr != nil && !strings.Contains(aerr.Message, "run.jobs.run") {
			t.Errorf("%s: %v", doc, aerr)
		}
	}
}

func askFor(t *testing.T, s *Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	rec, doc := call(t, s, method, path, body)
	return rec.Code, doc
}

func TestWhatAJobRequestSays(t *testing.T) {
	s, _ := jobServer(t, always(-1))
	makeJob(t, s, oneTask)
	first, _ := runOf(t, s, "")
	second, op := runOf(t, s, `{"overrides":{"containerOverrides":[{"args":["x"]}]}}`)
	if op["done"] == true || op["error"] != nil {
		t.Errorf("a run that goes on: %v", op)
	}
	// The older one is over, which is not what became of the latest.
	out := must(t, s, http.MethodPost, jobsPath+"/job/executions/"+first+":cancel", "{}")
	if got := mapOf(out["response"]); out["done"] != true || lastSegment(str(got["name"])) != first || got["cancelledCount"] != 1.0 {
		t.Errorf("%v", out)
	}
	if latest := mapOf(must(t, s, http.MethodGet, jobsPath+"/job", "")["latestCreatedExecution"]); latest["name"] != second || latest["completionStatus"] != executionRunning {
		t.Errorf("%v", latest)
	}
	_, kjob := askFor(t, s, "GET", knJobs+"jobs/job", "")
	if latest := mapOf(mapOf(kjob["status"])["latestCreatedExecution"]); latest["name"] != second || latest["creationTimestamp"] == nil || latest["completionTimestamp"] != nil {
		t.Errorf("%v", latest)
	}
	if _, has := mapOf(mapOf(kjob["metadata"])["annotations"])["run.googleapis.com/launch-stage"]; has {
		t.Error("a launch stage of GA is said")
	}
	_, kx := askFor(t, s, "GET", knJobs+"executions/"+first, "")
	if c := mapOf(mapOf(kx["status"])["conditions"].([]any)[0]); c["status"] != "False" || c["reason"] != "Cancelled" || c["message"] == nil {
		t.Errorf("%v", c)
	}
	// The one that still runs keeps its container when the others are tidied.
	// A run is answered before its container is up, so wait for it first.
	until(t, "the second execution's container", func() bool {
		cs, _ := s.jobs.Containers(context.Background(), jobID+"/executions/"+second)
		return len(cs) == 1 && cs[0].Running
	})
	s.tidyExecutions(context.Background(), jobID)
	if cs, _ := s.jobs.Containers(context.Background(), jobID+"/executions/"+second); len(cs) != 1 || !cs[0].Running {
		t.Errorf("%v", cs)
	}

	before := must(t, s, http.MethodGet, jobsPath+"/job", "")
	for _, c := range []struct {
		method, path, body string
		code               int
		says               string
	}{
		{"POST", jobsPath, `{}`, 400, "jobId"}, {"POST", jobsPath + "?jobId=a", `{`, 400, ""}, {"PATCH", jobsPath + "/job", `{`, 400, ""}, {"POST", jobsPath + "/job:run", `{`, 400, ""},
		{"PATCH", jobsPath + "/job", `{"labels":{"run.googleapis.com/a":"b"}}`, 400, "namespace"},
		{"POST", jobsPath + "/job:dance", `{}`, 404, ""}, {"GET", jobsPath + "/job/things", ``, 404, ""}, {"POST", jobsPath + "/job/executions/" + first + ":dance", `{}`, 404, ""},
		{"POST", jobsPath + "/job/executions/none:cancel", `{}`, 404, "none"}, {"GET", jobsPath + "/job/executions/" + first + "/tasks/none", ``, 404, "none"},
		{"GET", jobsPath + "/job:getIamPolicy", ``, 200, "etag"}, {"DELETE", jobsPath, ``, 404, ""}, {"DELETE", jobsPath + "/none", ``, 404, "none"},
		{"PUT", knJobs + "jobs/job", `{"apiVersion":"run.googleapis.com/v1","kind":"Job","metadata":{"name":"other"}}`, 400, "the URL says"}, {"POST", knJobs + "jobs", `{`, 400, ""},
		{"POST", knJobs + "jobs", `{"apiVersion":"run.googleapis.com/v1","kind":"Service"}`, 400, "a Job of"}, {"POST", knJobs + "jobs", `{"apiVersion":"run.googleapis.com/v1","kind":"Job","metadata":{"name":"a","namespace":"other"}}`, 400, "namespace"},
		{"POST", knJobs + "jobs", strings.Replace(knativeJob, `"name":"job"`, `"name":"job","x":"y"`, 1), 409, "already exists"}, {"POST", knJobs + "jobs/job:run", `{`, 400, ""},
		{"POST", knJobs + "jobs/job:run", `{"overrides":{"containerOverrides":[{"name":"q"}]}}`, 400, "q"}, {"PATCH", knJobs + "jobs/job", `{}`, 404, ""}, {"DELETE", knJobs + "jobs", ``, 404, ""},
	} {
		if code, out := askFor(t, s, c.method, c.path, c.body); code != c.code || !strings.Contains(mustJSON(out), c.says) {
			t.Errorf("%s %s %s: %d %v", c.method, c.path, c.body, code, out)
		}
	}
	if after := must(t, s, http.MethodGet, jobsPath+"/job", ""); !reflect.DeepEqual(before, after) {
		t.Errorf("what was refused has changed it: %v\n%v", before, after)
	}
}

// startExecutionToken is over when the execution has begun, also from gcloud.
func TestAStartTokenDoesNotWait(t *testing.T) {
	s, _ := jobServer(t, always(-1))
	op := must(t, s, http.MethodPost, jobsPath+"?jobId=job", `{"startExecutionToken":"one","template":`+oneTask+`}`)
	if op["done"] != true || op["error"] != nil {
		t.Errorf("%v", op)
	}
	rec, _ := call(t, s, http.MethodPost, knJobs+"jobs", strings.Replace(strings.Replace(knativeJob, `"name":"job"`, `"name":"two"`, 1), `"spec":{"template"`, `"spec":{"startExecutionToken":"k","template"`, 1))
	if rec.Code != 200 || !s.store.Exists(regionUC1+"/jobs/two/executions/two-k") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
