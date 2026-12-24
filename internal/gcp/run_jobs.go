package gcp

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/batch"
)

// Cloud Run jobs: containers that run to their end.
//
// A job is a template. Running it makes an EXECUTION, which is a number of
// TASKS; a task is one container (or a group) that has to exit 0, and is tried
// again when it does not. The containers are the shared batch engine's
// (internal/engines/batch), which Azure's Container Apps jobs have too.
//
// Sources, read 2026-12-24: the v2 reference (projects.locations.jobs,
// .executions, .tasks, jobs/run) and the pages on creating and running jobs,
// retries, task timeout and parallelism. gcloud uses the Kubernetes-shaped v1
// API for all of it; see knative_jobs.go.

const (
	TypeRunJob       = "run.googleapis.com/Job"
	TypeRunExecution = "run.googleapis.com/Execution"

	jobTypeURL       = "type.googleapis.com/google.cloud.run.v2.Job"
	executionTypeURL = "type.googleapis.com/google.cloud.run.v2.Execution"
)

const maxTasks = 10000

func (s *Server) jobName(location, name string) string {
	return "projects/" + s.cfg.ProjectID + "/locations/" + location + "/jobs/" + name
}

// serveJobs is /v2/projects/{p}/locations/{l}/jobs...; rest begins after that.
func (s *Server) serveJobs(w http.ResponseWriter, r *http.Request, location string, rest []string) *apiError {
	unknown := notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
	if len(rest) == 0 {
		switch r.Method {
		case http.MethodPost:
			return s.createJob(w, r, location)
		case http.MethodGet:
			return s.listRunItems(w, TypeRunJob, "jobs", func(o *core.Resource) bool { return location == "-" || o.Location == location })
		}
		return unknown
	}
	name, verb := trimVerb(rest[0])
	id := s.jobName(location, name)
	job, aerr := s.runItem(id, TypeRunJob)
	if aerr != nil && !(verb == "testIamPermissions" || len(rest) == 1 && r.Method == http.MethodPatch && r.URL.Query().Get("allowMissing") == "true") {
		return aerr
	}
	switch {
	case len(rest) == 1 && verb == "run" && r.Method == http.MethodPost:
		return s.runJob(w, r, job)
	case len(rest) == 1 && verb != "":
		if aerr, ok := s.serveIAMVerb(w, r, resourcePolicyPlace(id), name, verb); ok {
			return aerr
		}
		return unknown
	case len(rest) == 1 && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, dropPrivate(bodyOf(job)))
		return nil
	case len(rest) == 1 && r.Method == http.MethodPatch:
		return s.patchJob(w, r, location, name)
	case len(rest) == 1 && r.Method == http.MethodDelete:
		body := bodyOf(job)
		s.deleteRunning(id)
		op := s.newLRO(location, jobTypeURL, true)
		s.lros.finish(op.Name, jobTypeURL, dropPrivate(body))
		writeJSON(w, http.StatusOK, s.lros.get(op.Name))
		return nil
	case rest[1] != "executions":
		return unknown
	case len(rest) == 2 && r.Method == http.MethodGet:
		return s.listRunItems(w, TypeRunExecution, "executions", func(o *core.Resource) bool { return o.ParentID == id })
	case len(rest) == 2:
		return unknown
	}

	name, verb = trimVerb(rest[2])
	x, aerr := s.runItem(id+"/executions/"+name, TypeRunExecution)
	if aerr != nil {
		return aerr
	}
	done := func(id string) {
		op := s.newLRO(location, executionTypeURL, true)
		if now, aerr := s.runItem(id, TypeRunExecution); aerr == nil {
			s.lros.finish(op.Name, executionTypeURL, dropPrivate(bodyOf(now)))
		}
		writeJSON(w, http.StatusOK, s.lros.get(op.Name))
	}
	switch {
	case len(rest) == 3 && verb == "cancel" && r.Method == http.MethodPost:
		if aerr := s.cancelExecution(x.ID); aerr != nil {
			return aerr
		}
		done(x.ID)
		return nil
	case verb != "":
		return unknown
	case len(rest) == 3 && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, dropPrivate(bodyOf(x)))
		return nil
	case len(rest) == 3 && r.Method == http.MethodDelete:
		s.deleteRunning(x.ID)
		done(x.ID)
		return nil
	case rest[3] != "tasks" || r.Method != http.MethodGet:
		return unknown
	case len(rest) == 4:
		writeJSON(w, http.StatusOK, map[string]any{"tasks": s.tasksOf(x)})
		return nil
	case len(rest) == 5:
		for _, t := range s.tasksOf(x) {
			if lastSegment(str(mapOf(t)["name"])) == rest[4] {
				writeJSON(w, http.StatusOK, t)
				return nil
			}
		}
		return notFound("Resource '%s/tasks/%s' was not found", x.ID, rest[4])
	}
	return unknown
}

func bodyOf(r *core.Resource) map[string]any {
	var body map[string]any
	_ = json.Unmarshal(r.Body, &body)
	return body
}

func (s *Server) runItem(id, typ string) (*core.Resource, *apiError) {
	r, err := s.store.Get(id)
	if err != nil || r.Type != typ {
		return nil, notFound("Resource '%s' was not found", id)
	}
	return r, nil
}

func (s *Server) listRunItems(w http.ResponseWriter, typ, field string, keep func(*core.Resource) bool) *apiError {
	out := []any{}
	list := s.store.List(func(r *core.Resource) bool { return r.Type == typ && keep(r) })
	if typ == TypeRunExecution {
		newestFirst(list)
	}
	for _, r := range list {
		out = append(out, dropPrivate(bodyOf(r)))
	}
	writeJSON(w, http.StatusOK, map[string]any{field: out})
	return nil
}

func (s *Server) createJob(w http.ResponseWriter, r *http.Request, location string) *apiError {
	name := r.URL.Query().Get("jobId")
	if name == "" {
		return badRequest("the jobId query parameter is required")
	}
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	_, op, aerr := s.newJob(r, location, name, body, r.URL.Query().Get("validateOnly") == "true")
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, op)
	return nil
}

func (s *Server) newJob(r *http.Request, location, name string, body map[string]any, dry bool) (map[string]any, *lro, *apiError) {
	if body == nil {
		body = map[string]any{}
	}
	if aerr := s.mayWriteJob(r, body, location, name); aerr != nil {
		return nil, nil, aerr
	}
	s.runWrites.Lock()
	defer s.runWrites.Unlock()
	id := s.jobName(location, name)
	if s.store.Exists(id) {
		return nil, nil, alreadyExists("job "+name, s.cfg.ProjectID)
	}
	for _, k := range []string{"createTime", "uid", "executionCount", "latestCreatedExecution"} {
		delete(body, k)
	}
	if aerr := s.settleJob(body, location, name, 1); aerr != nil {
		return nil, nil, aerr
	}
	if dry {
		return body, s.newLRO(location, jobTypeURL, true), nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, nil, internalError(err)
	}
	s.store.Put(&core.Resource{Cloud: "gcp", ID: id, Type: TypeRunJob, Name: name, ParentID: s.projectSelfLink(),
		Location: location, Backing: "real", Body: raw})
	return s.jobWritten(id, location)
}

func (s *Server) patchJob(w http.ResponseWriter, r *http.Request, location, name string) *apiError {
	var patch map[string]any
	if err := readJSON(r, &patch); err != nil {
		return badRequest("%v", err)
	}
	q := r.URL.Query()
	dry := q.Get("validateOnly") == "true"
	var op *lro
	var aerr *apiError
	if !s.store.Exists(s.jobName(location, name)) {
		_, op, aerr = s.newJob(r, location, name, patch, dry)
	} else {
		mask := maskFields(q.Get("updateMask"))
		for k := range patch {
			if !mask.allows(k) && k != "etag" {
				delete(patch, k)
			}
		}
		_, op, aerr = s.changeJob(r, location, name, str(patch["etag"]), patch, dry, func(body map[string]any) {
			for k, v := range patch {
				if !slices.Contains([]string{"name", "uid", "createTime", "executionCount", "latestCreatedExecution", "etag"}, k) {
					body[k] = v
				}
			}
		})
	}
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, op)
	return nil
}

func (s *Server) changeJob(r *http.Request, location, name, etag string, sent map[string]any, dry bool, change func(map[string]any)) (map[string]any, *lro, *apiError) {
	if aerr := s.mayWriteJob(r, sent, location, name); aerr != nil {
		return nil, nil, aerr
	}
	s.runWrites.Lock()
	defer s.runWrites.Unlock()
	id := s.jobName(location, name)
	var refused *apiError
	var now map[string]any
	err := s.store.Update(id, func(body map[string]any) error {
		if etag != "" && etag != str(body["etag"]) {
			refused = errorf(http.StatusConflict, "conflict", "ABORTED",
				"Conflict for resource '%s': version '%s' was specified but current version is '%s'.", name, etag, str(body["etag"]))
			return errNoChange
		}
		change(body)
		if refused = s.settleJob(body, location, name, atoiOr(str(body["generation"]), 1)+1); refused != nil {
			return errNoChange
		}
		now = cloneMap(body)
		if dry {
			return errNoChange
		}
		return nil
	})
	switch {
	case refused != nil:
		return nil, nil, refused
	case dry && now != nil:
		return now, s.newLRO(location, jobTypeURL, true), nil
	case err != nil:
		_, aerr := s.runItem(id, TypeRunJob)
		if aerr == nil {
			aerr = internalError(err)
		}
		return nil, nil, aerr
	}
	return s.jobWritten(id, location)
}

// tokenField is the execution token a job has been run for.
const tokenField = "nimbusToken"

// executionToken is the token a job is to be run with, and whether its write
// is over only when that execution is.
func executionToken(body map[string]any) (token string, wait bool) {
	if token = str(body["startExecutionToken"]); token != "" {
		return token, false
	}
	return str(body["runExecutionToken"]), true
}

// mayWriteJob is what a job's document needs besides the permission to write
// the job: what its template does, and to run it if it has a token.
func (s *Server) mayWriteJob(r *http.Request, body map[string]any, location, name string) *apiError {
	if token, _ := executionToken(body); token != "" {
		if aerr := s.mayAlso(r, "run.jobs.run", name); aerr != nil {
			return aerr
		}
	}
	return s.mayDeployTemplate(r, mapOf(mapOf(body["template"])["template"]), location)
}

// jobWritten answers a write of a job, and starts the execution it asks for:
// "The Job will become ready when the execution is successfully started", or
// completed. A token that has its execution already asks for nothing.
func (s *Server) jobWritten(id, location string) (map[string]any, *lro, *apiError) {
	job, aerr := s.runItem(id, TypeRunJob)
	if aerr != nil {
		return nil, nil, aerr
	}
	body := bodyOf(job)
	op := s.newLRO(location, jobTypeURL, false)
	finish := func(result batch.Result) {
		if !result.OK {
			s.lros.fail(op.Name, result.Reason)
			return
		}
		if now, aerr := s.runItem(id, TypeRunJob); aerr == nil {
			s.lros.finish(op.Name, jobTypeURL, dropPrivate(bodyOf(now)))
		}
	}
	token, wait := executionToken(body)
	if token == "" || token == str(body[tokenField]) {
		finish(batch.Result{OK: true})
		return body, s.lros.get(op.Name), nil
	}
	_ = s.store.Update(id, func(body map[string]any) error { body[tokenField] = token; return nil })
	var ended func(batch.Result)
	if wait {
		ended = finish
	}
	if _, aerr := s.startExecution(job, job.Name+"-"+token, nil, ended); aerr != nil {
		return nil, nil, aerr
	}
	if !wait {
		finish(batch.Result{OK: true})
	}
	return body, s.lros.get(op.Name), nil
}

// settleJob checks a job as it is about to be stored and fills in the rest.
func (s *Server) settleJob(body map[string]any, location, name string, generation int) *apiError {
	if !runName.MatchString(name) {
		return badRequest("Invalid job name %q: it is lowercase letters, digits and hyphens, begins with a letter, does not end with a hyphen, and has fewer than 50 characters", name)
	}
	if aerr := refuseIfSet(body, "", "nothing here attests images", "binaryAuthorization"); aerr != nil {
		return aerr
	}
	if aerr := reservedLabels(body, ""); aerr != nil {
		return aerr
	}
	if body["startExecutionToken"] != nil && body["runExecutionToken"] != nil {
		return badRequest("a job has a startExecutionToken or a runExecutionToken, and not both")
	}
	for _, k := range []string{"startExecutionToken", "runExecutionToken"} {
		if token := str(body[k]); token != "" && (len(name)+len(token) >= 63 || !revisionNamed.MatchString(name+"-"+token)) {
			return badRequest("Invalid %s %q: it is lowercase letters, digits and hyphens, and with the job's name fewer than 63 characters", k, token)
		}
	}
	tmpl := mapOf(body["template"])
	if tmpl == nil {
		return badRequest("the job's template must name a container image")
	}
	if aerr := s.settleExecution(tmpl); aerr != nil {
		return aerr
	}
	resourceName := s.jobName(location, name)
	body["name"] = resourceName
	body["uid"] = orDefault(body["uid"], hexID(32))
	body["generation"], body["observedGeneration"] = numberOf(generation), numberOf(generation)
	body["createTime"] = orDefault(body["createTime"], timestamp())
	body["updateTime"] = timestamp()
	body["creator"], body["lastModifier"] = "nimbus@nimbus.localhost", "nimbus@nimbus.localhost"
	body["launchStage"] = orDefault(body["launchStage"], "GA")
	body["etag"] = etagOf(resourceName + "@" + numberOf(generation))
	body["executionCount"] = orDefault(body["executionCount"], 0)
	body["terminalCondition"] = map[string]any{"type": "Ready", "state": "CONDITION_SUCCEEDED", "lastTransitionTime": timestamp()}
	body["conditions"], body["reconciling"] = []any{}, false
	return nil
}

// settleExecution checks an ExecutionTemplate, a job's or one with an
// execution's overrides in it, and fills in Cloud Run's defaults.
func (s *Server) settleExecution(tmpl map[string]any) *apiError {
	if aerr := reservedLabels(tmpl, "template."); aerr != nil {
		return aerr
	}
	tasks, ok1 := wholeNumber(tmpl["taskCount"])
	parallel, ok2 := wholeNumber(tmpl["parallelism"])
	if !ok1 || !ok2 || tasks > maxTasks {
		return badRequest("template.taskCount is 1 to %d and template.parallelism 0 or more, both whole", maxTasks)
	}
	if tasks = max(tasks, 1); parallel > tasks {
		return badRequest("template.parallelism %d is more than taskCount %d", parallel, tasks)
	}
	tmpl["taskCount"] = tasks
	task := mapOf(tmpl["template"])
	if task == nil {
		return badRequest("the job's template must name a container image")
	}
	if _, aerr := s.settleContainers(task, true); aerr != nil {
		return aerr
	}
	task["timeout"] = orDefault(task["timeout"], "600s")
	if aerr := durationIn(task, "timeout", time.Second, 7*24*time.Hour); aerr != nil {
		return aerr
	}
	retries, ok := wholeNumber(orDefault(task["maxRetries"], 3))
	if !ok || retries > 10 {
		return badRequest("template.template.maxRetries is 0 to 10")
	}
	task["maxRetries"] = retries
	return nil
}

// withOverrides is a job's ExecutionTemplate with what one run changes in it.
func (s *Server) withOverrides(tmpl, over map[string]any) (map[string]any, *apiError) {
	tmpl = asRead(tmpl)
	if len(over) == 0 {
		return tmpl, nil
	}
	task := mapOf(tmpl["template"])
	if over["taskCount"] != nil {
		tmpl["taskCount"] = over["taskCount"]
		if n, _ := wholeNumber(over["taskCount"]); n < atoiOr(asDecimal(tmpl["parallelism"]), 0) {
			tmpl["parallelism"] = n
		}
	}
	if str(over["timeout"]) != "" {
		task["timeout"] = over["timeout"]
	}
	containers := containersOf(task)
	list, _ := over["containerOverrides"].([]any)
	for _, item := range list {
		o := mapOf(item)
		at := slices.IndexFunc(containers, func(c map[string]any) bool { return str(c["name"]) == str(o["name"]) })
		if str(o["name"]) == "" && len(containers) == 1 {
			at = 0
		}
		if at < 0 {
			return nil, badRequest("containerOverrides names the container %q, which the job does not have", str(o["name"]))
		}
		c := containers[at]
		if args, _ := o["args"].([]any); len(args) > 0 {
			c["args"] = args
		} else if o["clearArgs"] == true {
			delete(c, "args")
		}
		env, _ := c["env"].([]any)
		more, _ := o["env"].([]any)
		for _, e := range more {
			env = slices.DeleteFunc(env, func(old any) bool { return str(mapOf(old)["name"]) == str(mapOf(e)["name"]) })
			env = append(env, e)
		}
		if len(more) > 0 {
			c["env"] = env
		}
	}
	return tmpl, s.settleExecution(tmpl)
}

// runJob is :run. It answers an operation that ends with the execution.
func (s *Server) runJob(w http.ResponseWriter, r *http.Request, job *core.Resource) *apiError {
	var req struct {
		ValidateOnly bool           `json:"validateOnly"`
		Etag         string         `json:"etag"`
		Overrides    map[string]any `json:"overrides"`
	}
	if err := readJSON(r, &req); err != nil {
		return badRequest("%v", err)
	}
	op := s.newLRO(job.Location, executionTypeURL, req.ValidateOnly)
	x, aerr := s.runAs(r, job, req.Etag, req.Overrides, req.ValidateOnly, func(x string, result batch.Result) {
		if !result.OK {
			s.lros.fail(op.Name, result.Reason)
			return
		}
		if now, aerr := s.runItem(x, TypeRunExecution); aerr == nil {
			s.lros.finish(op.Name, executionTypeURL, dropPrivate(bodyOf(now)))
		}
	})
	if aerr != nil {
		return aerr
	}
	if x != nil {
		if now := s.lros.get(op.Name); now != nil {
			op = now
		}
	}
	writeJSON(w, http.StatusOK, op)
	return nil
}

// runAs starts an execution of a job for a caller, with overrides, which take
// a permission of their own. With dry it only says whether it could.
func (s *Server) runAs(r *http.Request, job *core.Resource, etag string, over map[string]any, dry bool, ended func(string, batch.Result)) (*core.Resource, *apiError) {
	if len(over) > 0 {
		if aerr := s.mayAlso(r, "run.jobs.runWithOverrides", job.Name); aerr != nil {
			return nil, aerr
		}
	}
	body := bodyOf(job)
	if etag != "" && etag != str(body["etag"]) {
		return nil, errorf(http.StatusConflict, "conflict", "ABORTED", "the job has been changed since: its etag is %s", str(body["etag"]))
	}
	tmpl, aerr := s.withOverrides(mapOf(body["template"]), over)
	if aerr != nil || dry {
		return nil, aerr
	}
	name := job.Name + "-" + hexID(5)
	return s.startExecution(job, name, tmpl, func(result batch.Result) { ended(job.ID+"/executions/"+name, result) })
}
