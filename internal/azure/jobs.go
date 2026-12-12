package azure

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/cron"
	"github.com/Asere231/nimbus/internal/engines/batch"
)

// Container Apps jobs: containers that run to completion, on demand or on a
// schedule. This file is the job itself, as ARM has it; job_executions.go is
// what happens when one runs, and internal/engines/batch does the running.
//
// Sources, all read 2026-12-12: learn.microsoft.com/azure/container-apps/jobs
// ("the jobs page"), the Microsoft.App 2025-07-01 spec and its examples, az
// 2.90.0's containerapp module, and azurerm 4.81.0. What none of them says is
// marked as Nimbus's choice where it is made.
//
// A job is only a definition: creating one starts nothing and pulls nothing,
// so its PUT is done when it is answered.

const (
	typeJob          = "Microsoft.App/jobs"
	typeJobExecution = typeJob + "/executions"
)

// DefaultReplicaRetryLimit is for a job that names none. The spec gives no
// default, so not retrying is Nimbus's choice. az insists on a value, and
// azurerm sends 0.
const defaultReplicaRetryLimit = 0

func registerJobHooks(s *Server) {
	s.registerHook(typeJob, Hook{
		Backing:   "real",
		BeforePut: beforeJobPut,
		AfterPut:  afterJobPut,
		Teardown:  teardownJob,
	})
}

// jobSpec is what Nimbus reads out of a job's properties.
type jobSpec struct {
	trigger                  string // "Manual", "Schedule" or "Event"
	timeout, retries         int
	parallelism, completions int
	cron                     string
}

// triggerConfigs is where each trigger type keeps its settings.
var triggerConfigs = map[string]string{
	"Manual": "manualTriggerConfig", "Schedule": "scheduleTriggerConfig", "Event": "eventTriggerConfig",
}

func readJobSpec(props map[string]any) jobSpec {
	cfg, _ := props["configuration"].(map[string]any)
	spec := jobSpec{
		timeout: intOr(cfg["replicaTimeout"], 0), retries: intOr(cfg["replicaRetryLimit"], defaultReplicaRetryLimit),
	}
	for name := range triggerConfigs {
		if eq(str(cfg["triggerType"]), name) {
			spec.trigger = name
		}
	}
	trigger, _ := cfg[triggerConfigs[spec.trigger]].(map[string]any)
	spec.parallelism = intOr(trigger["parallelism"], 1)
	spec.completions = intOr(trigger["replicaCompletionCount"], 1)
	spec.cron = str(trigger["cronExpression"])
	return spec
}

// intOr is a JSON number as an int, or def when there is none. A number set in
// Go is an int and one read from JSON a float64.
func intOr(v any, def int) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return def
}

func badJob(format string, args ...any) *armError {
	return &armError{400, "InvalidParameterValue", fmt.Sprintf(format, args...) + " (Nimbus's wording)."}
}

func beforeJobPut(s *Server, t target, body, existing map[string]any) *armError {
	dropNulls(body) // az sends every field it does not set, and iterates what comes back
	props, _ := body["properties"].(map[string]any)
	cfg, _ := props["configuration"].(map[string]any)
	if cfg == nil {
		return badJob("A job needs properties.configuration")
	}
	if str(cfg["triggerType"]) == "" {
		cfg["triggerType"] = "Manual" // the spec's default
	}
	spec := readJobSpec(props)
	switch {
	case spec.trigger == "":
		return badJob("'%v' is not a triggerType: it is Manual, Schedule or Event", cfg["triggerType"])
	case spec.timeout < 1:
		return badJob("A job needs a replicaTimeout of at least one second")
	case spec.retries < 0:
		return badJob("replicaRetryLimit is %d, and cannot be less than 0", spec.retries)
	case spec.parallelism < 1 || spec.completions < 1:
		return badJob("parallelism is %d and replicaCompletionCount %d, and neither can be less than 1",
			spec.parallelism, spec.completions)
	case spec.completions > spec.parallelism:
		// The jobs page: "[Must] be equal to or less than the parallelism."
		return badJob("replicaCompletionCount is %d, and must be equal to or less than parallelism, which is %d",
			spec.completions, spec.parallelism)
	case spec.parallelism > batch.MaxReplicas:
		return badJob("parallelism is %d, and Nimbus runs at most %d replicas of one execution, each a real container",
			spec.parallelism, batch.MaxReplicas)
	}
	if spec.trigger == "Schedule" {
		if _, err := cron.Parse(spec.cron); err != nil {
			return badJob("%v", err)
		}
	}
	// "would be set to 1 by default", of the manual and schedule settings in
	// the spec. Only where the client sent the object they are in.
	if trigger, ok := cfg[triggerConfigs[spec.trigger]].(map[string]any); ok {
		setDefault(trigger, "parallelism", 1)
		setDefault(trigger, "replicaCompletionCount", 1)
	}
	setDefault(cfg, "replicaRetryLimit", defaultReplicaRetryLimit)

	template, _ := props["template"].(map[string]any)
	if aerr := checkJobTemplate(template, body); aerr != nil {
		return aerr
	}
	props["outboundIpAddresses"] = []any{"127.0.0.1"}
	return nil
}

// checkJobTemplate checks what a job, or one start of it, is to run.
func checkJobTemplate(template, job map[string]any) *armError {
	containers, _ := template["containers"].([]any)
	if len(containers) == 0 {
		return badJob("A job needs at least one container in its template")
	}
	inits, _ := template["initContainers"].([]any)
	for _, raw := range append(append([]any(nil), inits...), containers...) {
		c, _ := raw.(map[string]any)
		if str(c["image"]) == "" {
			return badJob("The container '%s' needs an image", str(c["name"]))
		}
	}
	return checkSecretRefs(template, job)
}

// afterJobPut says that an event job will not fire. Nothing here evaluates a
// scale rule, and a job that is accepted and never runs, with nothing saying
// so, is the state this project is most careful about.
func afterJobPut(s *Server, t target, body map[string]any) {
	props, _ := body["properties"].(map[string]any)
	if readJobSpec(props).trigger != "Event" {
		return
	}
	s.bus.Publish(core.Event{
		Kind: "resource", Action: "update", Cloud: "azure",
		ResourceID: t.ID, ResourceType: typeJob, Name: t.Name, Status: 501,
		Note: "event job stored, and never started by its events: Nimbus evaluates no scale rules. Start it by hand.",
	})
}

func teardownJob(ctx context.Context, s *Server, t target) error {
	var ids []string
	for _, r := range s.executionsOf(t.ID) {
		ids = append(ids, r.ID)
	}
	return s.jobs.DeleteUnder(ctx, t.ID+"/executions/", ids)
}

// isJobExecutionPath reports a request about a job's executions: the list,
// one of them, and starting and stopping.
func isJobExecutionPath(t target) bool {
	return len(t.Type) > len(typeJob) && strings.EqualFold(t.Type[:len(typeJob)+1], typeJob+"/") &&
		!(t.Kind == "collection" && eq(t.Action, "listSecrets"))
}

func (s *Server) handleJobExecutions(w http.ResponseWriter, r *http.Request, t target) string {
	i := strings.Index(strings.ToLower(t.ID)+"/", "/providers/microsoft.app/jobs/")
	rest := strings.Split(strings.Trim(t.ID[min(len(t.ID), i+len("/providers/Microsoft.App/jobs/")):], "/"), "/")
	job, err := s.store.Get(t.ID[:i] + "/providers/" + typeJob + "/" + rest[0])
	if err != nil {
		writeError(w, 404, "ResourceNotFound", "The job '%s' was not found.", rest[0])
		return ""
	}
	op, name := strings.ToLower(strings.TrimPrefix(t.Type[len(typeJob):], "/")), ""
	if len(rest) > 2 {
		name = rest[2]
	}
	post, get := r.Method == http.MethodPost, r.Method == http.MethodGet
	switch {
	case post && op == "start":
		return s.startJob(w, r, job)
	case post && op == "stop" && name == "":
		return s.stopJob(w, job, "")
	// az 2.90.0 sends /stop/{execution}; the spec has /executions/{execution}/stop.
	case post && (op == "stop" || op == "executions/stop"):
		return s.stopJob(w, job, name)
	case get && op == "executions" && name == "":
		// Newest first. The documented way to find the latest run is
		// `az containerapp job execution list --query "[0].name"`.
		value := []any{}
		for _, r := range s.executionsOf(job.ID) {
			value = append(value, r.Body)
		}
		writeJSON(w, 200, map[string]any{"value": value})
	case get && op == "executions":
		res, err := s.store.Get(job.ID + "/executions/" + name)
		if err != nil {
			writeError(w, 404, "ResourceNotFound", "The job '%s' has no execution '%s'.", job.Name, name)
			return ""
		}
		writeRaw(w, 200, res.Body)
	default:
		writeError(w, 405, "MethodNotAllowed", "%s is not supported on %s", r.Method, t.Type)
	}
	return ""
}
