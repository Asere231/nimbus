package gcp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// Handing a service over from one revision to the next.
//
// The revisions serving now go on serving until the ones a deploy asks for
// answer. Then requests go to those, and then every other container goes. A
// deploy that fails changes nothing about what is serving, and what it had
// started is removed.
//
// Until 2026-12-12 a write moved the traffic at once and nothing removed the
// old container. Measured: 503 for the 0.6 s the new container took, 503 for
// good after a failed deploy with the old container still running, and one
// more container and sidecar for each deploy.
//
// What Google says (read 2026-12-12): "When a revision does not receive any
// traffic, it is scaled in to the minimum number of instances configured (zero
// by default)" (container contract), and of a service, "If reconciliation
// failed, `trafficStatuses`, `observedGeneration`, and `latestReadyRevision`
// will have the state of the last serving revision, or empty for newly created
// Services" (v2 reference). So those three fields ARE what is serving, here
// too: the proxy routes by them, and only a takeover writes them.
//
// NIMBUS'S CHOICE: the old container goes at once. Cloud Run may keep an idle
// instance up to 15 minutes and lets a request in progress finish; here a
// request still running on the old revision is cut. `minInstanceCount` is not
// looked at.
//
// The service reads `reconciling` until the old containers are gone, so a
// --persist Nimbus killed anywhere in this does it again from the record, the
// rule every unfinished thing follows (restart_interrupted.go).

// servingFields are the server's account of what is serving.
var servingFields = []string{"trafficStatuses", "latestReadyRevision", "observedGeneration"}

func servingField(k string) bool { return slices.Contains(servingFields, k) }

// servedTargets is who gets the traffic now, which while a deploy is under way
// is not who `traffic` asks for.
func servedTargets(body map[string]any) []trafficTarget {
	list, _ := body["trafficStatuses"].([]any)
	var out []trafficTarget
	for _, raw := range list {
		t, _ := raw.(map[string]any)
		if rev := lastSegment(str(t["revision"])); rev != "" {
			out = append(out, trafficTarget{Revision: rev, Percent: atoiOr(asDecimal(t["percent"]), 0), Tag: str(t["tag"])})
		}
	}
	return out
}

// rolloutLock lets one deploy of a service run at a time: each retires what
// the one before it left.
func (s *Server) rolloutLock(id string) *sync.Mutex {
	mu, _ := s.rollouts.LoadOrStore(id, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// provisionService starts what the service asks for, hands over to it, and
// finishes the operation.
func (s *Server) provisionService(location, name, opName string) {
	id := s.serviceName(location, name)
	lock := s.rolloutLock(id)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
	defer cancel()

	body, aerr := s.loadService(location, name)
	if aerr != nil {
		s.lros.fail(opName, "the service was deleted while it was starting")
		return
	}
	if waiting, _ := body["reconciling"].(bool); !waiting {
		// Two writes close together: the deploy before this one read the
		// second write, and has carried it out.
		if cond, _ := body["terminalCondition"].(map[string]any); str(cond["state"]) == "CONDITION_FAILED" {
			s.lros.fail(opName, str(cond["message"]))
			return
		}
		s.lros.finish(opName, serviceTypeURL, body)
		return
	}
	latest := lastSegment(str(body["latestCreatedRevision"]))
	targets, aerr := trafficTargetsOf(body, latest)
	if aerr != nil {
		s.failRollout(ctx, id, opName, body["generation"], aerr.Message)
		return
	}
	wanted := servingRevisions(targets)
	served := servingRevisions(servedTargets(body))

	// ONE CONTAINER PER SERVING REVISION. A split is not honoured by
	// routing differently to one container: each revision is its own
	// image, command and environment, so each needs its own process.
	// Revisions with zero percent get nothing, which is what stops "a
	// redeploy leaves a history" from meaning "everything you ever
	// deployed is running".
	//
	// Keyed on the REVISION's resource id, so the engine holds one
	// record per revision and the proxy can pick between them.
	for _, rev := range wanted {
		if slices.Contains(served, rev) && s.revisionRunning(ctx, s.revisionName(location, name, rev)) {
			continue // a revision never changes, so this one is already right
		}
		revBody := body
		if rev != latest {
			// A named revision serves what IT was deployed as, not what
			// the service looks like now. Reading the current service
			// instead would make a canary run the new image on both
			// sides of the split, which is the one thing a canary exists
			// to avoid.
			stored, aerr := s.loadRevisionBody(location, name, rev)
			if aerr != nil {
				s.failRollout(ctx, id, opName, body["generation"], "traffic names revision "+rev+", which does not exist")
				return
			}
			revBody = stored
		}
		svc := &run.Service{
			ResourceID: s.revisionName(location, name, rev),
			// The SERVICE's name, not the revision's. `docker.Name`
			// already hashes the ResourceID into the container name, so
			// two revisions get two containers without this field
			// differing -- and `Name` is what the `nimbus.service`
			// LABEL carries, which is how everything finds a service's
			// containers: the Log Analytics tailer, `removeGroup`, and
			// a CI step reading its logs. Putting the revision here
			// made the label `echo-echo-00001-abc`, so
			// `--filter label=nimbus.service=echo` matched nothing and
			// `docker logs ""` reported "invalid container name or ID:
			// value is empty" -- a regression in a step that had
			// nothing to do with traffic splitting.
			Name:          name,
			Image:         firstImage(revBody),
			Command:       containerCommand(revBody, "command"),
			Args:          containerCommand(revBody, "args"),
			Env:           containerEnv(revBody),
			ContainerPort: containerPort(revBody),
			Sidecars:      serviceSidecars(revBody),
		}
		// Cloud Run tells a container about itself through these, and a
		// handler written for Cloud Run may read them. K_REVISION is how
		// a handler reports which side of a split served a request,
		// which is the only honest way to observe one -- Cloud Run sends
		// no response header naming the revision, and inventing one
		// would be a divergence a client could come to depend on.
		if svc.Env == nil {
			svc.Env = map[string]string{}
		}
		svc.Env["K_SERVICE"] = name
		svc.Env["K_REVISION"] = rev
		svc.Env["K_CONFIGURATION"] = name

		if err := s.services.Start(ctx, svc); err != nil {
			s.services.Forget(svc.ResourceID)
			s.failRollout(ctx, id, opName, body["generation"], s.rolloutFailure(ctx, err, svc, len(served) > 0))
			return
		}
	}

	// The takeover. One write, and the next request goes to the new ones.
	_ = s.store.Update(id, func(b map[string]any) error {
		b["trafficStatuses"] = trafficStatusesOf(targets)
		b["latestReadyRevision"] = body["latestCreatedRevision"]
		b["observedGeneration"] = body["generation"]
		return nil
	})
	s.retireRevisions(ctx, id, wanted)

	_ = s.store.Update(id, func(b map[string]any) error {
		if str(b["generation"]) != str(body["generation"]) {
			return errNoChange // written again since, and that deploy is next
		}
		b["terminalCondition"] = map[string]any{
			"type": "Ready", "state": "CONDITION_SUCCEEDED",
			"lastTransitionTime": timestamp(),
		}
		b["reconciling"] = false
		return nil
	})
	if finished, aerr := s.loadService(location, name); aerr == nil {
		s.lros.finish(opName, serviceTypeURL, finished)
	} else {
		s.lros.finish(opName, serviceTypeURL, nil)
	}
}

// failRollout ends a deploy that did not work. What was serving still is; with
// nothing serving, what failed is left for `docker logs`, until the next
// deploy or the delete.
func (s *Server) failRollout(ctx context.Context, id, opName string, generation any, message string) {
	if r, err := s.store.Get(id); err == nil {
		var body map[string]any
		if json.Unmarshal(r.Body, &body) == nil {
			if served := servingRevisions(servedTargets(body)); len(served) > 0 {
				s.retireRevisions(ctx, id, served)
			}
		}
	}
	_ = s.store.Update(id, func(b map[string]any) error {
		if str(b["generation"]) != str(generation) {
			return errNoChange // written again since, and that deploy is next
		}
		b["terminalCondition"] = map[string]any{
			"type": "Ready", "state": "CONDITION_FAILED",
			"message": message, "lastTransitionTime": timestamp(),
		}
		b["reconciling"] = false
		return nil
	})
	// The message reaches the client here, which is what makes a failed image
	// something it can read rather than a timeout.
	s.lros.fail(opName, message)
}

// rolloutFailure is what to say about a container that did not start. The
// engine's message points at `docker logs`; when the container is about to be
// removed, its last lines are said instead.
func (s *Server) rolloutFailure(ctx context.Context, err error, svc *run.Service, removed bool) string {
	before, _, points := strings.Cut(err.Error(), "\n\nCheck `docker logs")
	if !removed || !points {
		return err.Error()
	}
	raw, _ := s.services.Docker().Logs(ctx, svc.Container, time.Time{})
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) > 10 {
		lines = lines[len(lines)-10:]
	}
	if said := strings.Join(lines, "\n"); said != "" {
		return before + "\n\nThe container's last output:\n" + said
	}
	return before + "\n\nThe container printed nothing."
}

// revisionRunning reports whether a revision's container is up, which the
// engine's own record does not say: one that crashed is still in it.
func (s *Server) revisionRunning(ctx context.Context, id string) bool {
	svc := s.services.Get(id)
	if svc == nil {
		return false
	}
	c, err := s.services.Docker().Inspect(ctx, svc.Container)
	return err == nil && c.Running && c.Status != "restarting"
}

// retireRevisions removes the containers of a service's revisions, sidecars
// included, except those of keep. They are found by label, because a
// container can outlive its revision's record.
func (s *Server) retireRevisions(ctx context.Context, id string, keep []string) {
	prefix := id + "/revisions/"
	ids := map[string]bool{}
	for _, svc := range s.services.All() {
		ids[svc.ResourceID] = true
	}
	for _, role := range []string{"service", "sidecar"} {
		found, _ := s.services.Docker().List(ctx, docker.LabelRole+"="+role)
		for _, c := range found {
			ids[c.Labels[docker.LabelResource]] = true
		}
	}
	for rev := range ids {
		if strings.HasPrefix(rev, prefix) && !slices.Contains(keep, strings.TrimPrefix(rev, prefix)) {
			_ = s.services.Delete(ctx, rev)
		}
	}
}
