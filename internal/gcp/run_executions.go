package gcp

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/batch"
)

// The executions of a Cloud Run job: started, carried out, cancelled, and
// finished after a restart. An execution's record says how far each task is
// before anything is done about it, so carrying one out again after a restart
// is the same call as the first time.

// executionState is what Nimbus keeps of an execution besides its document,
// whose counts and conditions follow from it.
type executionState struct {
	Number     int             `json:"number"` // of the job's executions, in order
	Status     string          `json:"status"`
	Reason     string          `json:"reason,omitempty"`
	Unfinished bool            `json:"unfinished,omitempty"` // containers may still run
	Tasks      []batch.Replica `json:"tasks"`
}

const (
	executionField = "nimbusState"

	executionRunning   = "EXECUTION_RUNNING"
	executionSucceeded = "EXECUTION_SUCCEEDED"
	executionFailed    = "EXECUTION_FAILED"
	executionCancelled = "EXECUTION_CANCELLED"

	// keptExecutions is how many that have ended a job keeps. NIMBUS'S CHOICE.
	keptExecutions = 100
)

// parentOf is the resource a name of the kind a/{a}/b/{b} is in.
func parentOf(id string) string {
	parts := strings.Split(id, "/")
	return strings.Join(parts[:max(0, len(parts)-2)], "/")
}

func stateOf(body map[string]any) executionState {
	raw, _ := json.Marshal(body[executionField])
	var st executionState
	_ = json.Unmarshal(raw, &st)
	return st
}

func (s *Server) executionsOf(jobID string) []*core.Resource {
	list := s.store.List(func(r *core.Resource) bool { return r.Type == TypeRunExecution && r.ParentID == jobID })
	newestFirst(list)
	return list
}

func newestFirst(list []*core.Resource) {
	number := map[string]int{}
	for _, r := range list {
		number[r.ID] = stateOf(bodyOf(r)).Number
	}
	slices.SortStableFunc(list, func(a, b *core.Resource) int { return number[b.ID] - number[a.ID] })
}

func (s *Server) executionWanted(id string) bool {
	r, err := s.store.Get(id)
	return err == nil && !r.Deleting && s.store.Wanted(r.ParentID) && stateOf(bodyOf(r)).Status == executionRunning
}

// startExecution makes an execution of a job and begins it. tmpl is the job's
// ExecutionTemplate with a run's overrides, or nil. ended is told how it went,
// unless Nimbus stops first.
func (s *Server) startExecution(job *core.Resource, name string, tmpl map[string]any, ended func(batch.Result)) (*core.Resource, *apiError) {
	jobBody := bodyOf(job)
	if tmpl == nil {
		tmpl = mapOf(jobBody["template"])
	}
	tasks, _ := wholeNumber(tmpl["taskCount"])
	parallel, _ := wholeNumber(tmpl["parallelism"])
	if parallel == 0 {
		parallel = tasks // "the maximum possible value will be used"
	}
	id := job.ID + "/executions/" + name
	now := timestamp()
	body := map[string]any{
		"name": id, "uid": hexID(32), "job": job.Name, "generation": "1", "observedGeneration": "1",
		"creator": "nimbus@nimbus.localhost", "createTime": now, "startTime": now, "updateTime": now,
		"launchStage": jobBody["launchStage"], "etag": etagOf(id),
		"taskCount": tasks, "parallelism": parallel, "template": tmpl["template"],
		"labels": tmpl["labels"], "annotations": tmpl["annotations"], "client": tmpl["client"], "clientVersion": tmpl["clientVersion"],
		knativeField: mapOf(jobBody[knativeField])["template"],
	}
	for k, v := range body {
		if v == nil {
			delete(body, k)
		}
	}

	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if !s.store.Wanted(job.ID) {
		return nil, notFound("Resource '%s' was not found", job.ID)
	}
	if s.store.Exists(id) {
		return nil, alreadyExists("execution "+name, s.cfg.ProjectID)
	}
	st := executionState{Number: 1, Status: executionRunning, Unfinished: true, Tasks: make([]batch.Replica, tasks)}
	if before := s.executionsOf(job.ID); len(before) > 0 {
		st.Number = stateOf(bodyOf(before[0])).Number + 1
	}
	settleExecutionBody(body, st)
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, internalError(err)
	}
	x := &core.Resource{Cloud: "gcp", ID: id, Type: TypeRunExecution, Name: name, ParentID: job.ID,
		Location: job.Location, Backing: "real", Body: raw}
	s.store.Put(x)
	err = s.store.Update(job.ID, func(jobBody map[string]any) error {
		jobBody["executionCount"] = atoiOr(asDecimal(jobBody["executionCount"]), 0) + 1
		jobBody["latestCreatedExecution"] = map[string]any{"name": name, "createTime": now, "completionStatus": executionRunning}
		return nil
	})
	if err != nil { // a delete was between the two
		_, _ = s.store.Delete(id)
		return nil, notFound("Resource '%s' was not found", job.ID)
	}
	s.carryOut(id, ended)
	return x, nil
}

// updateExecution changes an execution's state, and its document and its job's
// word on it with that. change returns false for no change.
func (s *Server) updateExecution(id string, change func(st *executionState) bool) bool {
	var now map[string]any
	err := s.store.Update(id, func(body map[string]any) error {
		st := stateOf(body)
		if !change(&st) {
			return errNoChange
		}
		settleExecutionBody(body, st)
		now = asRead(body)
		return nil
	})
	if err != nil {
		return false
	}
	if status := stateOf(now).Status; status != executionRunning {
		s.noteLatest(id, map[string]any{"completionStatus": status, "completionTime": now["completionTime"]})
	}
	return true
}

// noteLatest writes into a job what became of its newest execution, if id is
// that one.
func (s *Server) noteLatest(id string, fields map[string]any) {
	_ = s.store.Update(parentOf(id), func(job map[string]any) error {
		latest := mapOf(job["latestCreatedExecution"])
		if latest == nil || str(latest["name"]) != lastSegment(id) {
			return errNoChange
		}
		for k, v := range fields {
			latest[k] = v
		}
		return nil
	})
}

// settleExecutionBody writes what follows from an execution's state.
func settleExecutionBody(body map[string]any, st executionState) {
	var running, succeeded, failed, cancelled, retried int
	for _, t := range st.Tasks {
		switch {
		case t.OK:
			succeeded++
		case t.Done:
			failed++
		case st.Status == executionCancelled:
			cancelled++
		case !t.Started.IsZero():
			running++
		}
		if t.Attempt > 0 {
			retried++
		}
	}
	body["runningCount"], body["succeededCount"], body["failedCount"] = running, succeeded, failed
	body["cancelledCount"], body["retriedCount"] = cancelled, retried
	body["updateTime"] = timestamp()
	state, over := "CONDITION_RECONCILING", st.Status != executionRunning
	if over {
		body["completionTime"] = orDefault(body["completionTime"], timestamp())
		state = "CONDITION_FAILED"
		if st.Status == executionSucceeded {
			state = "CONDITION_SUCCEEDED"
		}
	}
	body["reconciling"] = !over
	done := condition("Completed", state, st.Reason, body["updateTime"])
	switch st.Status {
	case executionCancelled:
		done["executionReason"] = "CANCELLED"
	case executionFailed:
		done["executionReason"] = "NON_ZERO_EXIT_CODE"
	}
	// The container is Nimbus's to find out about only as a task runs, so
	// these are said at once.
	body["conditions"] = []any{done,
		condition("Started", "CONDITION_SUCCEEDED", "", body["createTime"]),
		condition("ResourcesAvailable", "CONDITION_SUCCEEDED", "", body["createTime"]),
		condition("ContainerReady", "CONDITION_SUCCEEDED", "", body["createTime"])}
	body[executionField] = st
}

func condition(kind, state, message string, at any) map[string]any {
	c := map[string]any{"type": kind, "state": state, "lastTransitionTime": at}
	if message != "" {
		c["message"] = message
	}
	return c
}

// carryOut runs what is left of an execution, in the background.
func (s *Server) carryOut(id string, ended func(batch.Result)) {
	s.background(func() {
		r, err := s.store.Get(id)
		if err != nil {
			return
		}
		body := bodyOf(r)
		task := mapOf(body["template"])
		jobName := str(body["job"])
		tasks, _ := wholeNumber(body["taskCount"])
		parallel, _ := wholeNumber(body["parallelism"])
		retries, _ := wholeNumber(task["maxRetries"])
		timeout, _ := secondsOf(task["timeout"])
		result, err := s.jobs.Run(context.Background(), batch.Execution{
			ID: id, Job: jobName, Containers: s.taskContainers(task, regionOf(id)), MainEnds: true,
			Completions: tasks, Retries: retries, Timeout: timeout, EachAttempt: true,
			// "The actual number of tasks running" may be less.
			Parallel: min(parallel, batch.MaxReplicas),
			Replicas: stateOf(body).Tasks,
			AttemptEnv: func(task, attempt int) map[string]string {
				return map[string]string{
					"CLOUD_RUN_JOB": jobName, "CLOUD_RUN_EXECUTION": r.Name,
					"CLOUD_RUN_TASK_INDEX": strconv.Itoa(task), "CLOUD_RUN_TASK_ATTEMPT": strconv.Itoa(attempt),
					"CLOUD_RUN_TASK_COUNT": strconv.Itoa(tasks),
				}
			},
			Save: func(tasks []batch.Replica) {
				s.updateExecution(id, func(st *executionState) bool { st.Tasks = tasks; return true })
			},
		})
		if errors.Is(err, batch.ErrStopped) {
			result = batch.Result{Reason: "The execution was cancelled."} // whoever stopped it has said so
		} else {
			s.updateExecution(id, func(st *executionState) bool {
				if st.Status != executionRunning {
					return false
				}
				st.Status, st.Unfinished = executionSucceeded, false
				if !result.OK {
					st.Status, st.Reason = executionFailed, result.Reason
				}
				return true
			})
			if !result.OK {
				s.bus.Publish(core.Event{Kind: "resource", Action: "update", Cloud: "gcp", ResourceID: id, ResourceType: TypeRunExecution,
					Name: r.Name, Status: 500, Note: "job execution failed: " + result.Reason})
			}
			s.tidyExecutions(context.Background(), r.ParentID)
		}
		if ended != nil {
			ended(result)
		}
	})
}

// taskContainers is a task template as the engine runs it: the main container,
// then the others in the order they start.
func (s *Server) taskContainers(task map[string]any, region string) []batch.Container {
	meta, alias := s.metadataEnv(str(task["serviceAccount"]), region, "")
	containers := containersOf(task)
	order, _ := sidecarOrder(containers, 0)
	mounted, _ := mountsOf(task, true)
	if mounted == nil {
		mounted = make([]mounts, len(containers))
	}
	var out []batch.Container
	for _, i := range append([]int{0}, order...) {
		c := containers[i]
		cpu, memory, _ := limitsOf(c)
		spec := batch.Container{Name: orDefaultString(str(c["name"]), "job"), Image: str(c["image"]), Command: stringList(c["command"]), Args: stringList(c["args"]),
			Env: withMetadata(envOf(c), meta), HostAliases: []string{alias}, WorkDir: str(c["workingDir"]), CPUs: cpu, Memory: int64(memory), EmptyDirs: mounted[i].own}
		for _, from := range mounted[i].from {
			spec.VolumesFrom = append(spec.VolumesFrom, str(containers[from]["name"]))
		}
		out = append(out, spec)
	}
	return out
}

func (s *Server) cancelExecution(id string) *apiError {
	cancelled := s.updateExecution(id, func(st *executionState) bool {
		if st.Status != executionRunning {
			return false
		}
		st.Status, st.Reason = executionCancelled, "The execution was cancelled."
		return true
	})
	if !cancelled {
		return errorf(400, "failedPrecondition", "FAILED_PRECONDITION", "The execution %s has ended already, so it cannot be cancelled.", lastSegment(id))
	}
	s.finishCancel(id)
	return nil
}

// finishCancel stops what an execution that is cancelled still runs.
func (s *Server) finishCancel(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
	defer cancel()
	if err := s.jobs.Stop(ctx, id); err != nil {
		log.Printf("nimbus: the containers of job execution %s could not be stopped, and have to wait: %v", id, err)
		return
	}
	s.updateExecution(id, func(st *executionState) bool { st.Unfinished = false; return true })
	s.tidyExecutions(ctx, parentOf(id))
}

// tidyExecutions removes the containers of all but a job's newest ended
// execution, which are kept to be read with docker logs, and the oldest
// records.
func (s *Server) tidyExecutions(ctx context.Context, jobID string) {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if s.jobs.Available(ctx) != nil {
		return
	}
	ended := 0
	for _, r := range s.executionsOf(jobID) {
		if stateOf(bodyOf(r)).Unfinished {
			continue
		}
		if ended++; ended == 1 {
			continue
		}
		if s.jobs.Remove(ctx, r.ID) == nil && ended > keptExecutions {
			_, _ = s.store.Delete(r.ID)
		}
	}
}

func (s *Server) teardownJob(ctx context.Context, r *core.Resource) error {
	var ids []string
	for _, x := range s.executionsOf(r.ID) {
		ids = append(ids, x.ID)
	}
	return s.jobs.DeleteUnder(ctx, r.ID+"/executions/", ids)
}

func (s *Server) teardownExecution(ctx context.Context, r *core.Resource) error {
	if err := s.jobs.Stop(ctx, r.ID); err != nil {
		return err
	}
	s.noteLatest(r.ID, map[string]any{"deleteTime": timestamp()})
	return s.jobs.Remove(ctx, r.ID)
}

// finishExecutions carries out the rest of what a restart found unfinished.
func (s *Server) finishExecutions(ids []string) {
	for _, id := range ids {
		r, err := s.store.Get(id)
		if err != nil {
			continue
		}
		log.Printf("nimbus: job execution %s was unfinished when Nimbus stopped; finishing it", r.Name)
		if stateOf(bodyOf(r)).Status == executionRunning {
			s.carryOut(id, nil)
			continue
		}
		s.background(func() { s.finishCancel(id) })
	}
}

// tasksOf is an execution's tasks, which are read out of it and are no
// resources of their own.
func (s *Server) tasksOf(x *core.Resource) []any {
	body := bodyOf(x)
	st := stateOf(body)
	template := mapOf(body["template"])
	out := []any{}
	for i, t := range st.Tasks {
		status, state := taskStatus(st, t)
		id := x.ID + "/tasks/" + x.Name + "-task" + strconv.Itoa(i)
		task := map[string]any{
			"name": id, "uid": slugOf(id), "generation": "1", "observedGeneration": "1", "job": body["job"], "execution": x.Name,
			"createTime": body["createTime"], "index": i, "retried": t.Attempt, "reconciling": status == "Running" || status == "Pending",
			"conditions": []any{condition("Completed", state, t.Reason, body["updateTime"])}, "etag": etagOf(id + strconv.Itoa(t.Attempt) + status),
		}
		for _, k := range []string{"labels", "annotations"} {
			if body[k] != nil {
				task[k] = body[k]
			}
		}
		for _, k := range []string{"containers", "volumes", "maxRetries", "timeout", "serviceAccount", "executionEnvironment", "encryptionKey", "vpcAccess"} {
			if template[k] != nil {
				task[k] = template[k]
			}
		}
		at := func(field string, when time.Time) {
			if !when.IsZero() {
				task[field] = when.UTC().Format(time.RFC3339Nano)
			}
		}
		at("scheduledTime", t.Started)
		at("startTime", t.Started)
		at("completionTime", t.Ended)
		if t.OK {
			task["lastAttemptResult"] = map[string]any{"status": map[string]any{}, "exitCode": 0}
		} else if t.Reason != "" {
			result := map[string]any{"status": map[string]any{"code": 2, "message": t.Reason}}
			if t.Exit != 0 {
				result["exitCode"] = t.Exit
			}
			task["lastAttemptResult"] = result
		}
		out = append(out, asRead(task))
	}
	return out
}

// taskStatus is a task's state as gcloud calls it, and as a condition.
func taskStatus(st executionState, t batch.Replica) (status, state string) {
	switch {
	case t.OK:
		return "Succeeded", "CONDITION_SUCCEEDED"
	case t.Done:
		return "Failed", "CONDITION_FAILED"
	case st.Status == executionCancelled && t.Started.IsZero():
		return "Abandoned", "CONDITION_FAILED"
	case st.Status == executionCancelled:
		return "Cancelled", "CONDITION_FAILED"
	case t.Started.IsZero():
		return "Pending", "CONDITION_PENDING"
	}
	return "Running", "CONDITION_RECONCILING"
}
