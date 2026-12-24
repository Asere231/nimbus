package gcp

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/batch"
)

// Jobs, executions and tasks as gcloud has them: Kubernetes-shaped, in the
// group run.googleapis.com/v1. A job is stored as the Admin API has it
// (run_jobs.go), and this turns the one shape into the other, as knative.go
// does for services.

const (
	runGroup       = "run.googleapis.com/v1"
	labelJob       = runNS + "job"
	labelExecution = runNS + "execution"
	labelState     = runNS + "runningState"
)

// serveKnativeJobs is /apis/run.googleapis.com/v1/namespaces/{p}/{collection}[/{name}[:verb]].
func (s *Server) serveKnativeJobs(w http.ResponseWriter, r *http.Request, parts []string) string {
	collection := partAt(parts, 5)
	name, verb := trimVerb(partAt(parts, 6))
	var aerr *apiError
	if len(parts) > 7 || partAt(parts, 3) != "namespaces" || !slices.Contains([]string{"jobs", "executions", "tasks"}, collection) {
		aerr = notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
	} else if name == "" && verb == "" {
		switch {
		case r.Method == http.MethodGet:
			s.knativeJobList(w, r, collection)
			return ""
		case r.Method == http.MethodPost && collection == "jobs":
			aerr = s.knativeCreateJob(w, r)
		default:
			aerr = notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
		}
	} else {
		aerr = s.knativeJobItem(w, r, collection, name, verb)
	}
	if aerr != nil {
		writeError(w, aerr)
		return "run jobs " + r.Method + ": " + aerr.Code
	}
	return ""
}

func (s *Server) knativeJobItem(w http.ResponseWriter, r *http.Request, collection, name, verb string) *apiError {
	what := r.Method
	if verb != "" {
		what = verb
	}
	if collection == "tasks" && what == http.MethodGet {
		for _, doc := range s.knativeJobItems(r, collection) {
			if str(mapOf(doc["metadata"])["name"]) == name {
				writeJSON(w, http.StatusOK, doc)
				return nil
			}
		}
		return notFound("Task %q not found", name)
	}
	typ, kind := TypeRunJob, "Job"
	if collection == "executions" {
		typ, kind = TypeRunExecution, "Execution"
	}
	res := s.knativeFind(r, typ, name)
	if res == nil {
		return notFound("%s %q not found", kind, name)
	}
	answer := func() {
		if now, aerr := s.runItem(res.ID, typ); aerr == nil {
			res = now
		}
		if kind == "Job" {
			writeJSON(w, http.StatusOK, s.jobToKnative(res))
			return
		}
		writeJSON(w, http.StatusOK, s.executionToKnative(res))
	}
	switch {
	case what == http.MethodGet:
		answer()
	case what == http.MethodDelete:
		s.deleteRunning(res.ID)
		writeJSON(w, http.StatusOK, map[string]any{"apiVersion": "v1", "kind": "Status", "status": "Success",
			"details": map[string]any{"name": name, "kind": collection}})
	case what == http.MethodPut && kind == "Job":
		return s.knativeReplaceJob(w, r, res)
	case what == "run" && kind == "Job" && r.Method == http.MethodPost:
		return s.knativeRunJob(w, r, res)
	case what == "cancel" && kind == "Execution" && r.Method == http.MethodPost:
		if aerr := s.cancelExecution(res.ID); aerr != nil {
			return aerr
		}
		answer()
	default:
		return notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
	}
	return nil
}

func (s *Server) knativeRunJob(w http.ResponseWriter, r *http.Request, job *core.Resource) *apiError {
	var req struct {
		Overrides map[string]any `json:"overrides"`
	}
	if err := readJSON(r, &req); err != nil {
		return badRequest("%v", err)
	}
	over := cloneMap(req.Overrides)
	delete(over, "delayExecution") // there is always room to start one here
	if n := asDecimal(over["timeoutSeconds"]); n != "" {
		over["timeout"] = n + "s"
	}
	delete(over, "timeoutSeconds")
	x, aerr := s.runAs(r, job, "", over, false, func(string, batch.Result) {})
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.executionToKnative(x))
	return nil
}

func (s *Server) knativeJobList(w http.ResponseWriter, r *http.Request, collection string) {
	kind := map[string]string{"jobs": "JobList", "executions": "ExecutionList", "tasks": "TaskList"}[collection]
	items := []any{}
	for _, doc := range s.knativeJobItems(r, collection) {
		if labelsMatch(stringMap(mapOf(doc["metadata"])["labels"]), r.URL.Query().Get("labelSelector")) {
			items = append(items, doc)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"apiVersion": runGroup, "kind": kind, "metadata": map[string]any{}, "items": items})
}

func (s *Server) knativeJobItems(r *http.Request, collection string) []map[string]any {
	region := knativeRegion(r)
	typ := TypeRunExecution
	if collection == "jobs" {
		typ = TypeRunJob
	}
	list := s.store.List(func(o *core.Resource) bool { return o.Type == typ && (region == "" || o.Location == region) })
	var out []map[string]any
	for _, res := range list {
		switch collection {
		case "jobs":
			out = append(out, s.jobToKnative(res))
		case "executions":
			out = append(out, s.executionToKnative(res))
		default:
			for _, t := range s.tasksOf(res) {
				out = append(out, s.taskToKnative(res, mapOf(t)))
			}
		}
	}
	return out
}

func (s *Server) knativeCreateJob(w http.ResponseWriter, r *http.Request) *apiError {
	name, body, _, aerr := s.readKnativeJob(r)
	if aerr != nil {
		return aerr
	}
	region := orDefaultString(knativeRegion(r), s.cfg.Region)
	made, _, aerr := s.newJob(r, region, name, body, isDryRun(r))
	if aerr != nil {
		return aerr
	}
	return s.writeKnativeJob(w, made, &core.Resource{ID: s.jobName(region, name), Name: name, Location: region})
}

func (s *Server) knativeReplaceJob(w http.ResponseWriter, r *http.Request, job *core.Resource) *apiError {
	name, body, version, aerr := s.readKnativeJob(r)
	if aerr != nil {
		return aerr
	}
	if name != job.Name {
		return badRequest("metadata.name is %q and the URL says %q", name, job.Name)
	}
	now, _, aerr := s.changeJob(r, job.Location, name, version, body, isDryRun(r), func(stored map[string]any) {
		for _, k := range []string{"template", "labels", "annotations", "launchStage", "client", "clientVersion", "binaryAuthorization",
			"startExecutionToken", "runExecutionToken", knativeField} {
			delete(stored, k)
		}
		for k, v := range body {
			stored[k] = v
		}
	})
	if aerr != nil {
		return aerr
	}
	return s.writeKnativeJob(w, now, job)
}

func (s *Server) writeKnativeJob(w http.ResponseWriter, body map[string]any, job *core.Resource) *apiError {
	raw, err := json.Marshal(body)
	if err != nil {
		return internalError(err)
	}
	made := *job
	made.Body = raw
	writeJSON(w, http.StatusOK, s.jobToKnative(&made))
	return nil
}

// readKnativeJob reads a Job document as the body the Admin API would have.
func (s *Server) readKnativeJob(r *http.Request) (name string, body map[string]any, version string, aerr *apiError) {
	var doc map[string]any
	if err := readJSON(r, &doc); err != nil {
		return "", nil, "", badRequest("%v", err)
	}
	if str(doc["kind"]) != "Job" || str(doc["apiVersion"]) != runGroup {
		return "", nil, "", badRequest("it takes a Job of %s", runGroup)
	}
	meta, spec := mapOf(doc["metadata"]), mapOf(doc["spec"])
	if ns := str(meta["namespace"]); ns != "" && ns != s.cfg.ProjectID && ns != DefaultProjectNumber {
		return "", nil, "", badRequest("metadata.namespace is %q, and the project is %s", ns, s.cfg.ProjectID)
	}
	body = map[string]any{}
	notes, own := map[string]any{}, map[string]any{}
	for k, v := range mapOf(meta["annotations"]) {
		switch ns, _, _ := strings.Cut(k, "/"); {
		case k == runNS+"launch-stage":
			body["launchStage"] = v
		case k == runNS+"client-name":
			body["client"] = v
		case k == runNS+"client-version":
			body["clientVersion"] = v
		case k == runNS+"binary-authorization":
			body["binaryAuthorization"] = map[string]any{"policy": v}
		case k == servingNS+"creator" || k == servingNS+"lastModifier" || k == runNS+"creator" || k == runNS+"lastModifier" ||
			k == runNS+"operation-id" || k == runNS+"lastUpdatedTime": // the server's own
		case ns == "run.googleapis.com":
			notes[k] = v
		default:
			own[k] = v
		}
	}
	labels, reserved := splitLabels(meta["labels"])
	delete(reserved, runNS+"lastUpdatedTime")
	for field, m := range map[string]map[string]any{"annotations": own, "labels": labels} {
		if len(m) > 0 {
			body[field] = m
		}
	}
	for _, k := range []string{"startExecutionToken", "runExecutionToken"} {
		if token := str(spec[k]); token != "" {
			body[k] = token
		}
	}
	// spec.template is an ExecutionTemplateSpec, whose metadata holds the
	// annotations of the tasks, and whose spec.template.spec is the task.
	execution := mapOf(spec["template"])
	execSpec := mapOf(execution["spec"])
	taskSpec := cloneMap(mapOf(mapOf(execSpec["template"])["spec"]))
	if n := asDecimal(taskSpec["timeoutSeconds"]); n != "" {
		taskSpec["timeoutSeconds"] = float64(atoiOr(n, -1)) // an int64, so text
	}
	task, kept, aerr := templateFromKnative(map[string]any{"metadata": execution["metadata"], "spec": taskSpec})
	if aerr != nil {
		return "", nil, "", aerr
	}
	delete(task, "revision")
	for _, c := range containersOf(task) {
		delete(mapOf(c["resources"]), "cpuIdle")
	}
	if n := taskSpec["maxRetries"]; n != nil {
		task["maxRetries"] = n
	}
	tmpl := map[string]any{"template": task}
	for _, k := range []string{"labels", "annotations", "client", "clientVersion"} {
		if task[k] != nil {
			tmpl[k] = task[k]
			delete(task, k)
		}
	}
	for _, k := range []string{"parallelism", "taskCount"} {
		if execSpec[k] != nil {
			tmpl[k] = execSpec[k]
		}
	}
	body["template"] = tmpl
	body[knativeField] = map[string]any{"annotations": notes, "labels": reserved, "template": kept}
	return str(meta["name"]), body, str(meta["resourceVersion"]), nil
}

// taskToSpec is a task template as a TaskSpec and the annotations that say
// the rest of it.
func taskToSpec(task, tmpl, kept map[string]any) (meta, spec map[string]any) {
	all := cloneMap(task)
	for _, k := range []string{"labels", "annotations", "client", "clientVersion"} {
		all[k] = tmpl[k]
	}
	doc := templateToKnative(all, kept)
	meta, spec = mapOf(doc["metadata"]), mapOf(doc["spec"])
	spec["maxRetries"] = task["maxRetries"]
	if spec["timeoutSeconds"] != nil {
		spec["timeoutSeconds"] = asDecimal(spec["timeoutSeconds"])
	}
	return meta, spec
}

func (s *Server) jobMeta(res *core.Resource, collection string, body map[string]any, labels, notes map[string]any) map[string]any {
	note(notes, runNS+"client-name", body["client"])
	note(notes, runNS+"client-version", body["clientVersion"])
	for _, k := range []string{"creator", "lastModifier"} {
		note(notes, runNS+k, body[k])
		note(notes, servingNS+k, body[k])
	}
	if stage := str(body["launchStage"]); stage != "GA" {
		note(notes, runNS+"launch-stage", stage)
	}
	labels["cloud.googleapis.com/location"] = res.Location
	if collection == "jobs" {
		labels[runNS+"lastUpdatedTime"] = body["updateTime"] // which gcloud reads from a label
	}
	name := lastSegment(str(body["name"]))
	return map[string]any{
		"name": name, "namespace": s.cfg.ProjectID, "uid": str(body["uid"]),
		"selfLink":        "/apis/" + runGroup + "/namespaces/" + s.cfg.ProjectID + "/" + collection + "/" + name,
		"resourceVersion": str(body["etag"]), "generation": atoiOr(str(body["generation"]), 1),
		"creationTimestamp": str(body["createTime"]), "labels": labels, "annotations": notes,
	}
}

func (s *Server) jobToKnative(res *core.Resource) map[string]any {
	body := bodyOf(res)
	kept := mapOf(body[knativeField])
	tmpl := mapOf(body["template"])
	meta, spec := taskToSpec(mapOf(tmpl["template"]), tmpl, mapOf(kept["template"]))
	jobSpec := map[string]any{"template": map[string]any{"metadata": meta,
		"spec": map[string]any{"parallelism": tmpl["parallelism"], "taskCount": tmpl["taskCount"], "template": map[string]any{"spec": spec}}}}
	for _, k := range []string{"startExecutionToken", "runExecutionToken"} {
		if body[k] != nil {
			jobSpec[k] = body[k]
		}
	}
	status := map[string]any{"observedGeneration": atoiOr(str(body["observedGeneration"]), 1), "executionCount": body["executionCount"],
		"conditions": conditionsToKnative([]any{body["terminalCondition"]})}
	if latest := mapOf(body["latestCreatedExecution"]); latest != nil {
		out := map[string]any{"name": latest["name"], "completionStatus": latest["completionStatus"]}
		for k, field := range map[string]string{"creationTimestamp": "createTime", "completionTimestamp": "completionTime", "deletionTimestamp": "deleteTime"} {
			if latest[field] != nil {
				out[k] = latest[field]
			}
		}
		status["latestCreatedExecution"] = out
	}
	return map[string]any{"apiVersion": runGroup, "kind": "Job", "spec": jobSpec, "status": status,
		"metadata": s.jobMeta(res, "jobs", body, merged(body["labels"], kept["labels"]), merged(body["annotations"], kept["annotations"]))}
}

func conditionsToKnative(list []any) []any {
	out := []any{}
	for _, item := range list {
		c := mapOf(item)
		one := map[string]any{"type": c["type"], "status": knativeStatus(str(c["state"])), "lastTransitionTime": c["lastTransitionTime"]}
		if m := str(c["message"]); m != "" {
			one["message"] = m
		}
		if reason := str(c["executionReason"]); reason != "" {
			one["reason"] = map[string]string{"CANCELLED": "Cancelled", "NON_ZERO_EXIT_CODE": "NonZeroExitCode"}[reason]
		}
		out = append(out, one)
	}
	return out
}

func (s *Server) executionToKnative(res *core.Resource) map[string]any {
	body := bodyOf(res)
	meta, spec := taskToSpec(mapOf(body["template"]), body, mapOf(body[knativeField]))
	list, _ := body["conditions"].([]any)
	status := map[string]any{"observedGeneration": 1, "conditions": conditionsToKnative(list)}
	for _, k := range []string{"runningCount", "succeededCount", "failedCount", "cancelledCount", "retriedCount", "startTime", "completionTime"} {
		if body[k] != nil {
			status[k] = body[k]
		}
	}
	job := lastSegment(parentOf(res.ID))
	out := s.jobMeta(res, "executions", body, merged(meta["labels"], map[string]any{labelJob: job}), merged(meta["annotations"]))
	out["ownerReferences"] = []any{map[string]any{"apiVersion": runGroup, "kind": "Job", "name": job, "controller": true, "blockOwnerDeletion": true}}
	return map[string]any{"apiVersion": runGroup, "kind": "Execution", "metadata": out, "status": status,
		"spec": map[string]any{"parallelism": body["parallelism"], "taskCount": body["taskCount"], "template": map[string]any{"spec": spec}}}
}

func (s *Server) taskToKnative(x *core.Resource, task map[string]any) map[string]any {
	meta, spec := taskToSpec(task, task, nil)
	i := atoiOr(asDecimal(task["index"]), 0)
	st := stateOf(bodyOf(x))
	state, _ := taskStatus(st, st.Tasks[i])
	list, _ := task["conditions"].([]any)
	status := map[string]any{"observedGeneration": 1, "index": i, "retried": task["retried"], "conditions": conditionsToKnative(list)}
	for _, k := range []string{"startTime", "completionTime", "lastAttemptResult"} {
		if task[k] != nil {
			status[k] = task[k]
		}
	}
	labels := merged(meta["labels"], map[string]any{labelJob: task["job"], labelExecution: x.Name, labelState: state})
	return map[string]any{"apiVersion": runGroup, "kind": "Task", "spec": spec, "status": status,
		"metadata": s.jobMeta(x, "tasks", task, labels, merged(meta["annotations"]))}
}
