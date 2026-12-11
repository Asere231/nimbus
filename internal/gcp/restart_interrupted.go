package gcp

import (
	"encoding/json"
	"errors"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/vm"
)

// Settling, after a --persist restart, what a creation left unfinished.
//
// With --persist the containers outlive the process deliberately, so a
// goroutine that was bringing something up is abandoned where it stands and
// nothing records how far it got. Each engine's reattach adopts the
// containers it finds; these helpers then settle every resource still in a
// state that means "coming up", from what was found:
//
//   - a container that is running: the work finished;
//   - a container that is stopped or restarting: it failed;
//   - no container at all: it was interrupted before one was made.
//
// That is Azure's rule (internal/azure/restart_interrupted.go, 2026-12-06),
// applied to AWS on 2026-12-10 (internal/aws/restart_interrupted.go) and
// approved for GCP the same day. A restarting container counts as NOT
// running, because Docker reports one as Running with Status "restarting".
//
// Measured 2026-12-10 with gcloud 592.0.0 against a --persist scratch
// server. A GCE instance created with a non-local image and SIGTERMed
// during the pull, so no container was ever made, read PROVISIONING
// immediately after the restart and PROVISIONING sixty seconds later, with
// no container -- `gcloud compute instances list` showing it beside a
// healthy RUNNING one. Cloud Run and Cloud Functions are in
// restart_interrupted_run.go, which records their own measurements.
//
// Only a transient state is touched. A TERMINATED instance somebody
// switched off has no container running and that is not a failed create;
// measured in the same run, it read TERMINATED before the restart and
// TERMINATED after it.

// errSettled abandons a store.Update without storing anything, for a
// resource that turned out not to need settling. Azure's arm.go and AWS's
// restart_interrupted.go have the same sentinel for the same reason.
var errSettled = errors.New("nothing to settle")

// containerUp reports whether an adopted container is really up. Docker
// reports a container in a restart loop as Running with Status
// "restarting", so Running alone would call a crash loop a success.
func containerUp(running bool, status string) bool {
	if status == "" {
		return running
	}
	return running && status == "running"
}

// instanceSettleReason is what a settled failure records. GCE has no status
// for "the create failed" -- the states are PROVISIONING, STAGING, RUNNING,
// STOPPING, TERMINATED and a few more, none of them a failure -- so the
// reason is a field of Nimbus's own, named like nimbusContainer and
// nimbusSSHPort, which clients ignore. The wording is AWS's, because the
// advice is the same: a failed instance is startable here and starting it
// boots it again.
// bootSettleReason is what an interrupted start or reset reads when it
// could not be finished (Nimbus's wording).
const bootSettleReason = "Nimbus restarted while this instance was starting, and could not start it " +
	"again. Start it again (Nimbus's wording)."

const instanceSettleReason = "Nimbus restarted while this instance was starting, and a restart does not " +
	"resume one. Start it again (Nimbus's wording)."

// settleInstances settles every instance a restart left mid-creation.
//
// PROVISIONING is settled from the container: it is what a create writes, the
// GCE twin of EC2's `pending`. STOPPING (a stop) and STAGING (a start or a
// reset) are finished below, both measured 2026-12-11.
func (s *Server) settleInstances(found []vm.Found) {
	up := make(map[string]bool, len(found))
	for _, f := range found {
		up[f.ResourceID] = containerUp(f.Running, f.Status)
	}
	// A stop the restart interrupted is FINISHED rather than left STOPPING.
	// Measured 2026-12-11: a SIGTERM 0.3 s after `POST .../stop` answered
	// left the instance STOPPING for good with its container exited. The
	// user asked for it and the cloud accepted it, so the stop is
	// completed -- a container still running is stopped -- Bryan's choice,
	// as for EC2. applyInstanceVerb alone would not do: with no container
	// registered it returns without recording anything. After the loop,
	// because it takes s.vmMu and does container work.
	//
	// A start or a reset (STAGING) is finished the same way, by booting
	// again. Measured 2026-12-11: a SIGTERM 0.2 s after `POST .../reset`
	// answered left the instance STAGING for good with its container
	// exited. With no container there is nothing to boot, so it reads
	// TERMINATED with a reason, as a failed create does; a boot that fails
	// is given the reason too, since bootAgain records none.
	var stopping, booting []string
	defer func() {
		for _, link := range stopping {
			if s.vms.Get(link) == nil {
				s.setInstanceStatus(link, "TERMINATED", "")
				continue
			}
			s.applyInstanceVerb(link, "stop", "")
		}
		for _, link := range booting {
			if s.vms.Get(link) != nil {
				// A container still running is stopped and started again
				// -- a reset -- rather than merely started. Measured
				// 2026-12-11: a plain start was a no-op on the running
				// container, and the OLD process's orphaned `docker stop`
				// (the reset it had begun; a docker CLI child outlives its
				// parent) finished seconds later and left it Exited under
				// RUNNING. Stopping it here waits that stop out. An
				// interrupted START whose container is already up is
				// rebooted too, which costs a boot and tells no lie.
				verb := "start"
				if up[link] {
					verb = "reset"
				}
				s.applyInstanceVerb(link, verb, "")
			}
			_ = s.store.Update(link, func(body map[string]any) error {
				if str(body["status"]) == "RUNNING" {
					return errSettled
				}
				body["status"] = "TERMINATED"
				body["nimbusStateReason"] = bootSettleReason
				return nil
			})
		}
	}()
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "gcp" && r.Type == TypeInstance
	}) {
		id := r.ID
		var peek struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(r.Body, &peek) == nil && peek.Status == "STOPPING" {
			stopping = append(stopping, id)
			continue
		}
		if peek.Status == "STAGING" {
			booting = append(booting, id)
			continue
		}
		_ = s.store.Update(id, func(body map[string]any) error {
			if str(body["status"]) != "PROVISIONING" {
				return errSettled
			}
			if up[id] {
				body["status"] = "RUNNING"
				delete(body, "nimbusStateReason")
				return nil
			}
			// TERMINATED rather than a status GCE does not have. It is what
			// a machine that is not running reads as, and it keeps the
			// instance startable, which is the state the retry decision
			// needs. The status and the reason go in ONE write, so no
			// reader sees a stopped instance with no explanation -- the
			// invariant Azure's failProvision needed and CI's -race leg
			// found.
			body["status"] = "TERMINATED"
			body["nimbusStateReason"] = instanceSettleReason
			return nil
		})
	}
}
