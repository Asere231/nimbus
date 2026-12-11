package aws

import (
	"encoding/json"
	"errors"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/funcs"
	"github.com/Asere231/nimbus/internal/engines/vm"
)

// Settling, after a --persist restart, what a creation left unfinished.
//
// With --persist the containers outlive the process deliberately, so a
// goroutine that was bringing something up is abandoned where it stands
// and nothing records how far it got. Each engine's reattach adopts the
// containers it finds; these helpers then settle every resource still in a
// state that means "coming up", from what was found:
//
//   - a container that is running: the work finished;
//   - a container that is stopped or restarting: it failed;
//   - no container at all: it was interrupted before one was made.
//
// That is Azure's rule (internal/azure/restart_interrupted.go, 2026-12-06),
// approved for AWS on 2026-12-10. A restarting container counts as NOT
// running, because Docker reports one as Running with Status "restarting".
//
// Measured 2026-12-10, a Lambda whose start was in flight at SIGTERM: the
// function read `Pending` after the restart and stayed there, with its
// container running. Reattach adopts that container, so lambda.Get is not
// nil and the Pending gate in the invoke path is bypassed -- `aws lambda
// invoke` answered `ServiceException ... EOF` after four retries, having
// reached a container that never finished starting. Settling the state is
// where that is fixed; a guard around the invoke would leave the state
// lying.
//
// Only a transient state is touched. A stopped instance somebody switched
// off has no container running and that is not a failed create.

// errNoChange abandons a store.Update without storing anything, for the
// case where the body turned out not to be the shape the caller needs.
// Azure's arm.go has the same sentinel for the same reason.
var errNoChange = errors.New("nothing to change")

// containerUp reports whether an adopted container is really up. Docker
// reports a container in a restart loop as Running with Status
// "restarting", so Running alone would call a crash loop a success.
func containerUp(running bool, status string) bool {
	if status == "" {
		return running
	}
	return running && status == "running"
}

// settleInstances settles every instance a restart left mid-creation.
func (s *Server) settleInstances(found []vm.Found) {
	up := make(map[string]bool, len(found))
	for _, f := range found {
		up[f.ResourceID] = containerUp(f.Running, f.Status)
	}
	// A stop or terminate the restart interrupted is FINISHED rather than
	// left in its transient state. Measured 2026-12-11 with aws-cli
	// 1.40.33: a SIGTERM 0.3 s after stop-instances answered left the
	// instance `stopping` for good with its container exited, and one the
	// instant terminate-instances answered left it `shutting-down` with its
	// container gone. The user asked for it and the cloud accepted it, so
	// applyInstanceChange does what the abandoned goroutine would have:
	// stops or removes a container that is still there, and records the
	// state either way -- Bryan's choice over reporting a still-running
	// container as running, which would bring back a machine somebody
	// deliberately stopped. After the loop, because it takes s.vmMu and
	// does container work.
	var finish [][2]string
	defer func() {
		for _, f := range finish {
			s.applyInstanceChange(f[0], f[1])
		}
	}()
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "aws" && r.Type == typeInstance
	}) {
		id := r.ID
		if b := instanceStateOf(r.Body); b == stateStopping {
			finish = append(finish, [2]string{id, "StopInstances"})
			continue
		} else if b == stateShuttingDown {
			finish = append(finish, [2]string{id, "TerminateInstances"})
			continue
		}
		_ = s.store.Update(id, func(body map[string]any) error {
			state, _ := body["instanceState"].(map[string]any)
			if state == nil || str(state["name"]) != statePending {
				return errNoChange
			}
			if up[id] {
				body["instanceState"] = map[string]any{
					"code": stateCode(stateRunning), "name": stateRunning,
				}
				delete(body, "stateReason")
				return nil
			}
			// Stopped rather than terminated, the same divergence a
			// failed launch already takes: real EC2 would say terminated,
			// and Nimbus keeps a machine that never came up startable --
			// which since 2026-12-10 boots it again.
			body["instanceState"] = map[string]any{
				"code": stateCode(stateStopped), "name": stateStopped,
			}
			body["stateReason"] = map[string]any{
				"code": "Server.InternalError",
				"message": "Server.InternalError: Nimbus restarted while this instance was starting, " +
					"and a restart does not resume one. Start it again (Nimbus's wording).",
			}
			return nil
		})
	}
}

// settleFunctions settles every function a restart left mid-start.
func (s *Server) settleFunctions(found []funcs.Found) {
	up := make(map[string]bool, len(found))
	for _, f := range found {
		up[f.ResourceID] = containerUp(f.Running, f.Status)
	}
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "aws" && r.Type == typeLambdaFunction
	}) {
		arn := r.ID
		_ = s.store.Update(arn, func(body map[string]any) error {
			if str(body["State"]) != "Pending" {
				return errNoChange
			}
			if up[arn] {
				body["State"] = "Active"
				body["LastUpdateStatus"] = "Successful"
				delete(body, "StateReason")
				delete(body, "StateReasonCode")
				return nil
			}
			// State and reason in one write, so no reader sees a Failed
			// function with no reason -- the invariant failProvision needed
			// and CI's -race leg found.
			body["State"] = "Failed"
			body["StateReasonCode"] = "InternalError"
			body["StateReason"] = "Nimbus restarted while this function was starting, and a restart " +
				"does not resume one. Update the function, or re-apply it, to start it again " +
				"(Nimbus's wording)."
			return nil
		})
	}
}

// instanceStateOf reads an instance body's state name, or "" if it has none.
func instanceStateOf(raw []byte) string {
	var body struct {
		InstanceState struct {
			Name string `json:"name"`
		} `json:"instanceState"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	return body.InstanceState.Name
}
