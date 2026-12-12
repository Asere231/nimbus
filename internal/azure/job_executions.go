package azure

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/cron"
	"github.com/Asere231/nimbus/internal/engines/batch"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// The executions of a job: one record each, under the job, in the shape
// Microsoft.App/jobs/executions has in the 2025-07-01 spec.
//
// # What a restart finds
//
// The rule every type here follows since 2026-12-12: what was accepted is
// saved before anything runs, and a restart finishes it. An execution is
// saved as Running, with how far each replica has got, before its first
// container is made; a stop saves Stopped before it stops anything. Until
// that is carried out the record has `nimbusUnfinished`, and a restart takes
// up every one that does. internal/engines/batch says what it does with the
// containers it finds.

const (
	executionRunning   = "Running"
	executionSucceeded = "Succeeded"
	executionFailed    = "Failed"
	executionStopped   = "Stopped"
)

// maxExecutionHistory is how many ended executions a job keeps. The jobs page
// gives "the most recent 100 successful and failed job executions" for
// scheduled and event-based jobs; the same for a manual one is Nimbus's
// choice.
const maxExecutionHistory = 100

// execution is an execution's stored body. Microsoft's shape has nowhere to
// say why one failed, so that is beside it, as nimbusError.
type execution struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	Properties struct {
		Status    string         `json:"status"`
		StartTime string         `json:"startTime"`
		EndTime   string         `json:"endTime,omitempty"`
		Template  map[string]any `json:"template"`
	} `json:"properties"`
	Error string `json:"nimbusError,omitempty"`
	// Unfinished is true until what Status says is so: a Running execution
	// has to end, and a Stopped one's containers have to have stopped.
	Unfinished bool `json:"nimbusUnfinished,omitempty"`
	// Number counts a job's executions from 1, and is their order. The time
	// is not: Windows's clock moves in steps that two starts fit in, and any
	// clock can be set back.
	Number int `json:"nimbusNumber"`
	// Replicas and Limits are what a restart goes on from. The limits are
	// the job's as they were: updating a job does not change what is running.
	Replicas []batch.Replica `json:"nimbusReplicas"`
	Limits   executionLimits `json:"nimbusLimits"`
}

type executionLimits struct {
	Timeout     int `json:"replicaTimeout"`
	Retries     int `json:"replicaRetryLimit"`
	Completions int `json:"replicaCompletionCount"`
}

func readExecution(r *core.Resource) execution {
	var x execution
	_ = json.Unmarshal(r.Body, &x)
	return x
}

// updateExecution changes a stored execution in one step.
func (s *Server) updateExecution(id string, change func(x *execution) error) error {
	return s.store.Update(id, func(body map[string]any) error {
		raw, _ := json.Marshal(body)
		var x execution
		if err := json.Unmarshal(raw, &x); err != nil {
			return err
		}
		if err := change(&x); err != nil {
			return err
		}
		raw, _ = json.Marshal(x)
		clear(body)
		return json.Unmarshal(raw, &body)
	})
}

// executionsOf is a job's executions, newest first.
func (s *Server) executionsOf(jobID string) []*core.Resource {
	list := s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeJobExecution) && eq(r.ParentID, jobID) })
	number := make(map[*core.Resource]int, len(list))
	for _, r := range list {
		number[r] = readExecution(r).Number
	}
	sort.Slice(list, func(i, j int) bool { return number[list[i]] > number[list[j]] })
	return list
}

// executionWanted is what the engine asks before running one.
func (s *Server) executionWanted(id string) bool {
	r, err := s.store.Get(id)
	return err == nil && !r.Deleting && s.store.Wanted(r.ParentID) && readExecution(r).Properties.Status == executionRunning
}

func jobNow() string { return time.Now().UTC().Format(time.RFC3339) }

// --- starting ----------------------------------------------------------------

func (s *Server) startJob(w http.ResponseWriter, r *http.Request, job *core.Resource) string {
	override, err := readBody(r)
	if err != nil {
		writeError(w, 400, "InvalidRequestContent", "%v", err)
		return ""
	}
	dropNulls(override)
	body := appBody(job)
	props, _ := body["properties"].(map[string]any)
	template, _ := props["template"].(map[string]any)
	if len(override) > 0 {
		// The jobs page: "the job's entire template configuration is
		// replaced with the new configuration", for this execution only.
		if aerr := checkJobTemplate(override, body); aerr != nil {
			writeError(w, aerr.Status, aerr.Code, "%s", aerr.Message)
			return ""
		}
		template = override
	}
	// Named as Microsoft's example is: testcontainerappsjob0-pjxhsye.
	x, err := s.startExecution(job, job.Name+"-"+strings.ToLower(rand.Text()[:7]), template)
	if err != nil {
		writeError(w, 409, "OperationNotAllowed", "%v (Nimbus's wording).", err)
		return ""
	}
	writeJSON(w, 200, map[string]any{"id": x.ID, "name": x.Name})
	return "job execution started"
}

// startExecution saves a new execution, and only then runs it.
func (s *Server) startExecution(job *core.Resource, name string, template map[string]any) (*execution, error) {
	props, _ := appBody(job)["properties"].(map[string]any)
	spec := readJobSpec(props)
	x := &execution{
		ID: job.ID + "/executions/" + name, Name: name, Type: typeJobExecution, Unfinished: true,
		Replicas: make([]batch.Replica, spec.parallelism),
		Limits:   executionLimits{Timeout: spec.timeout, Retries: spec.retries, Completions: spec.completions},
	}
	x.Properties.Status, x.Properties.StartTime, x.Properties.Template = executionRunning, jobNow(), template

	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if !s.store.Wanted(job.ID) {
		return nil, fmt.Errorf("the job '%s' is being deleted", job.Name)
	}
	if s.store.Exists(x.ID) {
		return nil, fmt.Errorf("the job '%s' has an execution '%s' already", job.Name, name)
	}
	x.Number = 1
	if before := s.executionsOf(job.ID); len(before) > 0 {
		x.Number = readExecution(before[0]).Number + 1
	}
	s.store.Put(&core.Resource{
		Cloud: "azure", ID: x.ID, Type: typeJobExecution, Name: name, ParentID: job.ID,
		Location: job.Location, Backing: "real", Body: mustJSON(x),
	})
	if !s.store.Exists(job.ID) {
		// Deleted in between, so this one was too late for the cascade.
		_, _ = s.store.Delete(x.ID)
		return nil, fmt.Errorf("the job '%s' is being deleted", job.Name)
	}
	s.carryOut(x.ID)
	return x, nil
}

// carryOut runs a saved execution in the background, from wherever it is.
func (s *Server) carryOut(id string) {
	s.jobRuns.Add(1)
	go func() {
		defer s.jobRuns.Done()
		res, err := s.store.Get(id)
		if err != nil {
			return
		}
		x := readExecution(res)
		secrets := s.secretsOf(res.ParentID)
		job, err := s.store.Get(res.ParentID)
		if err != nil {
			return
		}
		result, err := s.jobs.Run(context.Background(), batch.Execution{
			ID: id, Job: job.Name,
			Init:        jobContainers(x.Properties.Template["initContainers"], secrets),
			Containers:  jobContainers(x.Properties.Template["containers"], secrets),
			Completions: x.Limits.Completions, Retries: x.Limits.Retries,
			Timeout: time.Duration(x.Limits.Timeout) * time.Second, Replicas: x.Replicas,
			Save: func(rs []batch.Replica) {
				_ = s.updateExecution(id, func(x *execution) error { x.Replicas = rs; return nil })
			},
			// Before the outcome is saved: whoever waits for that finds
			// the output there.
			Ended: func(cs []docker.Container) { s.ingestJobLogs(context.Background(), id, cs) },
		})
		if errors.Is(err, batch.ErrStopped) {
			return // whoever stopped it has said so
		}
		_ = s.updateExecution(id, func(x *execution) error {
			if x.Properties.Status != executionRunning {
				return errNoChange
			}
			x.Properties.Status, x.Properties.EndTime, x.Unfinished = executionSucceeded, jobNow(), false
			if !result.OK {
				x.Properties.Status, x.Error = executionFailed, result.Reason
			}
			return nil
		})
		if !result.OK {
			s.bus.Publish(core.Event{
				Kind: "resource", Action: "update", Cloud: "azure", ResourceID: id, ResourceType: typeJobExecution,
				Name: res.Name, Status: 500, Note: "job execution failed: " + result.Reason,
			})
		}
		s.tidyHistory(context.Background(), res.ParentID)
	}()
}

func jobContainers(v any, secrets map[string]string) []batch.Container {
	list, _ := v.([]any)
	out := make([]batch.Container, 0, len(list))
	for _, raw := range list {
		c, _ := raw.(map[string]any)
		out = append(out, batch.Container{
			Name: str(c["name"]), Image: str(c["image"]),
			Command: stringsFrom(c["command"]), Args: stringsFrom(c["args"]), Env: envFrom(c, secrets),
		})
	}
	return out
}

// tidyHistory keeps the containers of the latest ended execution alone, for
// `docker logs`, and the records of the latest hundred.
func (s *Server) tidyHistory(ctx context.Context, jobID string) {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if s.docker.Available(ctx) != nil {
		return
	}
	ended := 0
	for _, r := range s.executionsOf(jobID) {
		if readExecution(r).Unfinished {
			continue
		}
		if ended++; ended == 1 {
			continue
		}
		if s.jobs.Remove(ctx, r.ID) == nil && ended > maxExecutionHistory {
			_, _ = s.store.Delete(r.ID)
		}
	}
}

// --- stopping ----------------------------------------------------------------

// stopJob stops one execution, or every running one when name is "".
func (s *Server) stopJob(w http.ResponseWriter, job *core.Resource, name string) string {
	var ids []string
	for _, r := range s.executionsOf(job.ID) {
		if name != "" && !eq(r.Name, name) {
			continue
		}
		ids = append(ids, r.ID)
	}
	if name != "" && len(ids) == 0 {
		writeError(w, 404, "ResourceNotFound", "The job '%s' has no execution '%s'.", job.Name, name)
		return ""
	}
	var wg sync.WaitGroup
	stopped := make([]bool, len(ids))
	for i, id := range ids {
		wg.Add(1)
		go func() { defer wg.Done(); stopped[i] = s.stopExecution(id) }()
	}
	wg.Wait()
	if name != "" {
		w.WriteHeader(200) // no body in the spec, and az reads none
		return "job execution stopped"
	}
	value := []any{}
	for i, id := range ids {
		if r, err := s.store.Get(id); err == nil && stopped[i] {
			value = append(value, r.Body)
		}
	}
	writeJSON(w, 200, map[string]any{"value": value})
	return "job executions stopped"
}

// stopExecution reports whether there was anything to stop. One that has ended
// keeps the outcome it has.
func (s *Server) stopExecution(id string) bool {
	err := s.updateExecution(id, func(x *execution) error {
		if x.Properties.Status != executionRunning {
			return errNoChange
		}
		x.Properties.Status, x.Properties.EndTime = executionStopped, jobNow()
		return nil
	})
	if err != nil {
		return false
	}
	s.finishStop(id)
	return true
}

func (s *Server) finishStop(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
	defer cancel()
	if err := s.jobs.Stop(ctx, id); err != nil {
		log.Printf("nimbus: the containers of job execution %s could not be stopped, and have to wait: %v", id, err)
		return
	}
	if cs, err := s.jobs.Containers(ctx, id); err == nil {
		s.ingestJobLogs(ctx, id, cs)
	}
	_ = s.updateExecution(id, func(x *execution) error { x.Unfinished = false; return nil })
	if r, err := s.store.Get(id); err == nil {
		s.tidyHistory(ctx, r.ParentID)
	}
}

// --- after a restart -----------------------------------------------------------

func (s *Server) unfinishedExecutions() []string {
	var ids []string
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeJobExecution) }) {
		if readExecution(r).Unfinished {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// finishExecutions takes up what the last process left unfinished. It answers
// at once, as a start does.
func (s *Server) finishExecutions(ctx context.Context, ids []string) {
	for _, id := range ids {
		r, err := s.store.Get(id)
		if err != nil || r.Deleting {
			continue
		}
		log.Printf("nimbus: job execution %s was unfinished when Nimbus stopped; finishing it", r.Name)
		if readExecution(r).Properties.Status == executionRunning {
			s.carryOut(id)
			continue
		}
		s.jobRuns.Add(1)
		go func() { defer s.jobRuns.Done(); s.finishStop(id) }()
	}
	// A kill between an outcome and the tidying after it.
	for _, job := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeJob) }) {
		s.tidyHistory(ctx, job.ID)
	}
}

// waitForJobs waits for every execution this process is carrying out, for
// tests; see waitForProvisions.
func (s *Server) waitForJobs() { s.jobRuns.Wait() }

// --- the schedule ----------------------------------------------------------------

// scheduledJobs calls f with every job on a schedule.
func (s *Server) scheduledJobs(f func(job *core.Resource, sched cron.Schedule)) {
	for _, job := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeJob) && !r.Deleting }) {
		props, _ := appBody(job)["properties"].(map[string]any)
		spec := readJobSpec(props)
		if spec.trigger != "Schedule" {
			continue
		}
		if sched, err := cron.Parse(spec.cron); err == nil {
			f(job, sched)
		}
	}
}

// runSchedules starts scheduled jobs, at the start of each minute.
//
// A minute nobody was there for is not made up for: not the ones while Nimbus
// was down, nor those the machine slept through. Microsoft's pages do not say
// what happens to a firing that is missed, so that is Nimbus's choice: a
// laptop opened in the morning does not run the night's jobs.
func (s *Server) runSchedules(ctx context.Context) {
	last := time.Now().Truncate(time.Minute)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(last.Add(time.Minute))):
		}
		// The wall clock, read again: a sleep ends late after a suspend.
		now := time.Now().Truncate(time.Minute)
		if !now.After(last) {
			time.Sleep(50 * time.Millisecond) // woken early, or the clock went back
			if now.Before(last) {
				last = now
			}
			continue
		}
		if now.Sub(last) > time.Minute {
			s.reportMissedSchedules(now)
		}
		last = now
		s.fireSchedules(now)
	}
}

// fireSchedules starts every job due in the minute given. The execution is
// named for the minute, as Microsoft's example is (jobExecution-27944453 is
// the minutes since 1970), so a minute fires once however often it is asked.
func (s *Server) fireSchedules(minute time.Time) {
	s.scheduledJobs(func(job *core.Resource, sched cron.Schedule) {
		if !sched.Matches(minute) || !job.CreatedAt.Before(minute) {
			return
		}
		props, _ := appBody(job)["properties"].(map[string]any)
		template, _ := props["template"].(map[string]any)
		_, _ = s.startExecution(job, scheduledName(job, minute), template)
	})
}

func scheduledName(job *core.Resource, minute time.Time) string {
	return job.Name + "-" + strconv.FormatInt(minute.Unix()/60, 10)
}

// reportMissedSchedules says, once for each job, how many firings went by
// since it last ran on its schedule or was written.
func (s *Server) reportMissedSchedules(now time.Time) {
	const most = 1000 // a year of minutes is no more use to anybody
	s.scheduledJobs(func(job *core.Resource, sched cron.Schedule) {
		since := job.UpdatedAt
		for _, r := range s.executionsOf(job.ID) {
			if r.CreatedAt.After(since) {
				since = r.CreatedAt
			}
		}
		missed := 0
		for t := sched.Next(since); !t.IsZero() && t.Before(now) && missed < most; t = sched.Next(t) {
			missed++
		}
		if missed == 0 {
			return
		}
		count := strconv.Itoa(missed)
		if missed == most {
			count += " or more"
		}
		log.Printf("nimbus: job %s missed %s scheduled run(s) while Nimbus was not there; they are skipped", job.Name, count)
	})
}

// --- logs --------------------------------------------------------------------------

// jobLogCursor is how many lines of each container have been ingested.
type jobLogCursor struct {
	mu   sync.Mutex
	read map[string]int
}

const containerGroupColumn = "ContainerGroupName_s"

// tailJobs copies the output of running executions into their workspace, as
// tailContainerApps does an app's. What has ended was read as it ended.
func (s *Server) tailJobs(ctx context.Context) {
	ticker := time.NewTicker(logTailInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		for _, id := range s.unfinishedExecutions() {
			if cs, err := s.jobs.Containers(ctx, id); err == nil {
				s.ingestJobLogs(ctx, id, cs)
			}
		}
	}
}

// ingestJobLogs appends what these containers have printed since they were
// last read. With no workspace on the environment it stays in the container.
//
// It counts lines, for the reasons followLogs gives. After a restart the count
// is how many rows the workspace has of that container, so nothing is
// repeated and what was printed meanwhile is not lost.
func (s *Server) ingestJobLogs(ctx context.Context, id string, cs []docker.Container) {
	res, err := s.store.Get(id)
	if err != nil {
		return
	}
	customerID := s.workspaceForApp(res.ParentID)
	if customerID == "" {
		return
	}
	jobName := res.ParentID[strings.LastIndex(res.ParentID, "/")+1:]
	s.jobLog.mu.Lock()
	defer s.jobLog.mu.Unlock()
	if s.jobLog.read == nil {
		s.jobLog.read = map[string]int{}
	}
	for _, c := range cs {
		raw, err := s.docker.Logs(ctx, c.Name, time.Time{})
		if err != nil {
			continue
		}
		// The group is one replica's one attempt, `{execution}-{suffix}`:
		// Microsoft's query finds an execution's by what it starts with.
		group := res.Name + "-" + k3s.StableHex(c.Labels[batch.LabelReplica]+"/"+c.Labels[batch.LabelAttempt], 3)
		container := c.Labels[batch.LabelContainer]
		done, known := s.jobLog.read[c.Name]
		if !known {
			for _, l := range s.logs.all(customerID) {
				if l.Fields[containerGroupColumn] == group && l.Fields["ContainerName_s"] == container {
					done++
				}
			}
		}
		var all []string
		for _, line := range logLines(raw) {
			if line = strings.TrimRight(line, "\r"); strings.TrimSpace(line) != "" {
				all = append(all, line)
			}
		}
		var rows []logLine
		for _, line := range all[min(done, len(all)):] {
			rows = append(rows, logLine{
				Time: jobNow(), Table: tableContainerAppConsole, App: jobName, Stream: "stdout", Message: line,
				Fields: map[string]string{containerGroupColumn: group, "ContainerName_s": container},
			})
		}
		s.logs.append(customerID, rows...)
		s.jobLog.read[c.Name] = len(all)
	}
}
