package azure

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// What a --persist restart does about work the last process had accepted and
// not finished.
//
// It finishes it. A resource is saved as Creating before anything runs, for a
// create and for an update, and reads Succeeded or Failed only once that is
// over; so whatever a restart finds Creating is provisioned again, from the
// body that was saved. Provisioning replaces what it finds, so it does not
// matter how far the last process got.
//
// This replaces the rule of 2026-12-06, which settled such a resource from
// the container it found: running was Succeeded, anything else Failed. Bryan
// changed it on 2026-12-12, after an audit of every type. An accepted create
// was lost to a restart on every type. Worse, an accepted UPDATE read
// Succeeded with the old version still running, because the old container was
// up; so did an app that had never answered, because its container was.
//
// A deployment is not provisioned again: see failInterruptedDeployments.

// work is what the store held when this Nimbus started: which resources were
// there, and which were unfinished. It is taken before the first request, so
// nothing this process creates is mistaken for something a restart found.
type work struct {
	mine       func(id string) bool
	unfinished []string
	executions []string // of jobs, still to be ended; see job_executions.go
}

func (s *Server) savedWork() work {
	w := work{mine: s.store.OwnedNow("azure")}
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "azure" && !strings.EqualFold(r.Type, typeDeployment) &&
			s.hookFor(r.Type).Provision != nil &&
			(provisioningStateOf(r) == stateCreating || isPool(r) && beingDeleted(r))
	}) {
		w.unfinished = append(w.unfinished, r.ID)
	}
	w.executions = s.unfinishedExecutions()
	return w
}

// isPool reports a node pool, whose delete is finished with its cluster's
// other work: it scales the cluster, which has to be there first.
func isPool(r *core.Resource) bool { return eq(r.Type, typeAgentPool) }

func provisioningStateOf(r *core.Resource) string {
	var body struct {
		Properties struct {
			ProvisioningState string `json:"provisioningState"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(r.Body, &body)
	return body.Properties.ProvisioningState
}

// finishUnfinished provisions again what the last process left unfinished, one
// after another: a cluster, and then its pools. It answers at once; the work
// is in the background, as a PUT's is.
func (s *Server) finishUnfinished(ids ...string) {
	s.provisions.Add(1)
	go func() {
		defer s.provisions.Done()
		for _, id := range ids {
			res, err := s.store.Get(id)
			if err == nil && isPool(res) && beingDeleted(res) {
				ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
				if err := s.finishDelete(ctx, id, false); err != nil {
					log.Printf("nimbus: node pool %s was being deleted when Nimbus stopped, and has to wait: %v", res.Name, err)
				}
				cancel()
				continue
			}
			if err != nil || res.Deleting || provisioningStateOf(res) != stateCreating {
				continue // deleted, or written again, since
			}
			t, ok := parseTarget(res.ID)
			var body map[string]any
			if !ok || json.Unmarshal(res.Body, &body) != nil {
				continue
			}
			log.Printf("nimbus: %s was unfinished when Nimbus stopped; finishing it", res.Name)
			s.provision(s.hookFor(res.Type), t, body, s.ops.start(id))
		}
	}()
}

// settleState is setProvisioningState for a resource a restart has looked at,
// and leaves an unfinished one alone: that is finishUnfinished's to settle.
func (s *Server) settleState(id, state string) {
	if res, err := s.store.Get(id); err == nil && provisioningStateOf(res) != stateCreating {
		s.setProvisioningState(id, state)
	}
}

// dockerPoll is how often a restart asks for Docker again when it is not
// there. A variable so a test need not wait for it.
var dockerPoll = 5 * time.Second

// adoptWhenDockerAnswers waits for Docker, saying so once, and then adopts.
// Nothing is settled meanwhile. Until 2026-12-12 a restart with Docker down
// took "could not ask" for "no container" and marked running registries, VMs
// and updates Failed.
func (s *Server) adoptWhenDockerAnswers(ctx context.Context, w work) {
	for said := false; s.docker.Available(ctx) != nil; said = true {
		if !said {
			s.finishInterruptedDeletes(ctx) // which names what is waiting
			if n := len(w.unfinished) + len(w.executions); n > 0 {
				log.Printf("nimbus: Docker is not answering, so %d unfinished Azure resource(s) wait for it", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(dockerPoll):
		}
	}
	actx, done := context.WithTimeout(ctx, 2*time.Minute)
	defer done()
	s.adopt(actx, w)
}
