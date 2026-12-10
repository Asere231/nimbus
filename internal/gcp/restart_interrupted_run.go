package gcp

import (
	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// Cloud Run services and Cloud Functions, settled after a --persist restart
// that interrupted a create. The rule is the one restart_interrupted.go
// records; what differs between the two kinds is what counts as "still
// coming up", and they are not the same shape at all.
//
// Measured 2026-12-10 against a --persist scratch server.
//
// A Cloud Run service created with `command: ["sleep"], args: ["3600"]`, so
// its readiness probe can never succeed, SIGTERMed with the start in
// flight, read `reconciling: true` with terminalCondition
// CONDITION_RECONCILING immediately after the restart and the same fifty
// seconds later, its container still running. So Run DOES have a transient
// state and `reconciling` is it: the provisioning goroutine writes
// `reconciling: false` with CONDITION_SUCCEEDED or CONDITION_FAILED when it
// finishes, so the resource itself records whether the deploy completed.
//
// A Cloud Function has no transient state, and that is worse.
// `fillFunction` writes `state: "ACTIVE"` at the CREATE, before anything is
// built, and provisionFunction writes nothing to the body on success -- it
// calls lros.finish, and operations live in memory, so after a restart
// there is no operation record either. Measured, a function whose create
// was SIGTERMed during the build: `state` ACTIVE right after the create
// with nothing built, ACTIVE again after the restart with its container
// exited, and a 502 from its own url. It keeps a false SUCCESS, so a client
// is told the function is ready and every call fails.
//
// Which is why the function settle has THREE conditions rather than two,
// approved on 2026-12-10: ACTIVE, no running container, AND no
// nimbusDeployed marker. The marker is written by provisionFunction once
// Start succeeds -- it IS the transient/settled distinction this kind
// lacks. Without it the settle would have to fire on "ACTIVE and nothing
// running", which would call a function that deployed fine and whose
// container later crashed a FAILED DEPLOYMENT: rewriting history, and
// touching a settled state on a runtime condition, which the rule does not
// do anywhere else. A function deployed by an older Nimbus carries no
// marker, so it is settled only if its container is also not running --
// and then its url really does 502, so FAILED is true of it.

// serviceSettleMessage is what a settled Cloud Run failure carries. Run has
// a message field on its terminalCondition, which is where a failed deploy
// already puts the reason, so this needs no field of Nimbus's own.
const serviceSettleMessage = "Nimbus restarted while this revision was being deployed, and a restart does " +
	"not resume one. Deploy it again (Nimbus's wording)."

// functionSettleMessage is what a settled Cloud Function failure carries,
// in the stateMessages shape failFunction already writes.
const functionSettleMessage = "Nimbus restarted while this function was being deployed, and a restart does " +
	"not resume one. Deploy it again (Nimbus's wording)."

// functionDeployedField marks a function whose deploy really finished.
//
// Top-level and Nimbus-named, the convention nimbusContainer, nimbusSSHPort
// and nimbusSubscriptions follow: an extra field there is ignored by every
// client measured, where one invented under `buildConfig` or
// `serviceConfig` would sit among fields the Cloud Functions API defines.
const functionDeployedField = "nimbusDeployed"

// settleServices settles every Cloud Run service a restart left mid-deploy.
func (s *Server) settleServices(found []run.Found) {
	up := upByResource(found)
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "gcp" && r.Type == TypeRunService
	}) {
		id := r.ID
		_ = s.store.Update(id, func(body map[string]any) error {
			if recon, _ := body["reconciling"].(bool); !recon {
				return errSettled
			}
			// A service's container is labelled with its REVISION's
			// resource id, not the service's: run.go starts one container
			// per revision. So the adoption's Found carries
			// `.../services/svcbad/revisions/svcbad-00001-942`, and asking
			// `up[serviceID]` could never be true -- measured live, a
			// service whose container was plainly running settled to
			// CONDITION_FAILED. The unit test had labelled its container
			// with the service id and so could not see it.
			//
			// The revision asked about is `latestCreatedRevision`, the one
			// the interrupted deploy was bringing up; with traffic split
			// across revisions an older one may also be running, and that
			// says nothing about whether THIS deploy finished. A body with
			// no latest revision -- one written before revisions existed --
			// falls back to the service's own id.
			target := id
			if rev := str(body["latestCreatedRevision"]); rev != "" {
				target = rev
			}
			state, message := "CONDITION_SUCCEEDED", ""
			if !up[target] {
				state, message = "CONDITION_FAILED", serviceSettleMessage
			}
			cond := map[string]any{
				"type": "Ready", "state": state, "lastTransitionTime": timestamp(),
			}
			if message != "" {
				cond["message"] = message
			}
			// The condition and `reconciling` in ONE write, so no reader
			// sees a finished condition still claiming to be in progress.
			body["terminalCondition"] = cond
			body["reconciling"] = false
			return nil
		})
	}
}

// settleFunctions settles every Cloud Function a restart left mid-deploy.
func (s *Server) settleFunctions(found []run.Found) {
	up := upByResource(found)
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "gcp" && r.Type == TypeFunction
	}) {
		id := r.ID
		_ = s.store.Update(id, func(body map[string]any) error {
			if str(body["state"]) != "ACTIVE" {
				// A function already FAILED keeps its own reason: the
				// settle must not overwrite a recorded cause with its own.
				return errSettled
			}
			if deployed, _ := body[functionDeployedField].(bool); deployed {
				return errSettled
			}
			if up[id] {
				// It came up, so the deploy finished after all -- and the
				// marker is recorded now, so a later restart that finds the
				// container gone leaves it alone.
				body[functionDeployedField] = true
				return nil
			}
			// State and reason in one write, in the shape failFunction
			// already uses, so a client reads one document rather than a
			// FAILED function with no cause.
			body["state"] = "FAILED"
			body["stateMessages"] = []any{map[string]any{
				"severity": "ERROR", "type": "DEPLOYMENT_FAILED", "message": functionSettleMessage,
			}}
			return nil
		})
	}
}

// upByResource indexes what an adoption found by resource id.
func upByResource(found []run.Found) map[string]bool {
	up := make(map[string]bool, len(found))
	for _, f := range found {
		up[f.ResourceID] = containerUp(f.Running, f.Status)
	}
	return up
}
