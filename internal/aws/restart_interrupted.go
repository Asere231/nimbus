package aws

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/vm"
)

// What a --persist restart does about work the last process had accepted and
// not finished.
//
// It finishes it, from the saved record: a create, a change, a stop, a reboot,
// a terminate and a delete alike. Each is recorded before anything runs, in
// the state a client reads where there is one, so whatever a restart finds
// still on its way is carried out again.
//
// This replaces the rule of 2026-12-10, which settled a create from the
// container it found: running was finished, anything else had failed. Bryan
// changed it on 2026-12-12, after an audit of every type. Accepted creates
// were lost; a function that had never answered read Active because its
// container was up; an environment change cut short left a function Active with
// no container; and a cluster or a node group stayed CREATING for good. Azure
// and GCP have the same rule (restart_interrupted.go in each).

// errNoChange abandons a store.Update without storing anything, for the
// case where the body turned out not to be the shape the caller needs.
// Azure's arm.go has the same sentinel for the same reason.
var errNoChange = errors.New("nothing to change")

// work is what the store held when this Nimbus started: which resources were
// there, and which were unfinished. It is taken before the first request, so
// nothing this process creates is mistaken for something a restart found.
type work struct {
	mine      func(id string) bool
	instances map[string]string // id to the action that finishes it
	functions []string
	clusters  map[string]bool // by ARN
	children  []string        // node groups, add-ons and Fargate profiles, of a cluster
}

func (s *Server) savedWork() work {
	w := work{mine: s.store.OwnedNow("aws"), instances: map[string]string{}, clusters: map[string]bool{}}
	for _, r := range s.store.List(func(r *core.Resource) bool { return r.Cloud == "aws" && !r.Deleting }) {
		var body struct {
			InstanceState    instanceState `json:"instanceState"`
			Rebooting        bool          `json:"nimbusRebooting"`
			State            string        `json:"State"`
			LastUpdateStatus string        `json:"LastUpdateStatus"`
			Status           string        `json:"status"`
		}
		if json.Unmarshal(r.Body, &body) != nil {
			continue
		}
		switch r.Type {
		case typeInstance:
			action := map[string]string{
				statePending:      "StartInstances",
				stateStopping:     "StopInstances",
				stateShuttingDown: "TerminateInstances",
				stateTerminated:   "TerminateInstances",
			}[body.InstanceState.Name]
			if body.Rebooting && action == "" {
				action = "RebootInstances"
			}
			if action != "" {
				w.instances[r.ID] = action
			}
		case typeLambdaFunction:
			if body.State == statePendingLambda || body.LastUpdateStatus == updateInProgress {
				w.functions = append(w.functions, r.Name)
			}
		case typeEKSCluster:
			if body.Status == "CREATING" {
				w.clusters[r.ID] = true
			}
		case typeEKSNodegroup, typeEKSAddon, typeEKSFargate:
			if body.Status == "CREATING" || body.Status == "UPDATING" {
				w.children = append(w.children, r.ID)
			}
		}
	}
	return w
}

func (w work) unfinished() int {
	return len(w.instances) + len(w.functions) + len(w.clusters) + len(w.children)
}

// dockerPoll is how often a restart asks for Docker again when it is not
// there. A variable so a test need not wait for it.
var dockerPoll = 5 * time.Second

// adoptWhenDockerAnswers waits for Docker, saying so once, and then adopts.
// Nothing is settled meanwhile: until 2026-12-12 a restart with Docker down
// took "could not ask" for "no container", and stopped a pending instance
// whose container was up.
func (s *Server) adoptWhenDockerAnswers(ctx context.Context, w work) {
	for said := false; s.k3s.Docker().Available(ctx) != nil; said = true {
		if !said {
			s.finishInterruptedEKSClusterDeletes(ctx) // these name what is waiting
			s.finishInterruptedLambdaDeletes(ctx)
			if n := w.unfinished(); n > 0 {
				log.Printf("nimbus: Docker is not answering, so %d unfinished AWS resource(s) wait for it", n)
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

// finishInstances carries out again what each unfinished instance was asked
// to do. A launch is the one that looks first: an instance whose container is
// up has been launched, since nothing has to answer for it to be running; one
// whose container stopped was being started, and keeps its filesystem; and
// anything else never ran, and is booted from the start.
func (s *Server) finishInstances(w work, found []vm.Found) {
	byID := map[string]vm.Found{}
	for _, f := range found {
		byID[f.ResourceID] = f
	}
	for id, action := range w.instances {
		f := byID[id]
		s.background(func() {
			if action != "StartInstances" {
				s.applyInstanceChange(id, action)
				return
			}
			switch f.Status {
			case "running":
				_ = s.store.Update(id, func(body map[string]any) error {
					if st, _ := body["instanceState"].(map[string]any); st == nil || st["name"] != statePending {
						return errNoChange // asked for something else since
					}
					body["instanceState"] = map[string]any{"code": stateCode(stateRunning), "name": stateRunning}
					body["nimbusContainer"] = f.Container
					delete(body, "stateReason")
					return nil
				})
			case "exited":
				s.applyInstanceChange(id, action)
			default:
				s.vmMu.Lock()
				defer s.vmMu.Unlock()
				s.retryBoot(id)
			}
		})
	}
}

// finishFunctions starts again every function that was being created or
// changed. Its container, if it has one, is replaced: it may hold the code or
// the environment from before the change, and it may never have answered.
func (s *Server) finishFunctions(w work) {
	for _, name := range w.functions {
		s.background(func() { s.startFunction(name) })
	}
}

// finishClusters starts again every cluster that was being created, and then
// what it has.
func (s *Server) finishClusters(w work) {
	for arn := range w.clusters {
		r, err := s.store.Get(arn)
		if err != nil {
			continue
		}
		s.background(func() {
			s.provisionEKSCluster(r.Name)
			s.finishClusterChildrenOf(w, arn, r.Name)
		})
	}
}

// finishClusterChildren is for what clusters that were finished have.
func (s *Server) finishClusterChildren(w work) {
	for _, r := range s.store.List(func(r *core.Resource) bool { return r.Type == typeEKSCluster && !w.clusters[r.ID] }) {
		s.background(func() { s.finishClusterChildrenOf(w, r.ID, r.Name) })
	}
}

func (s *Server) finishClusterChildrenOf(w work, clusterARN, cluster string) {
	for _, id := range w.children {
		if r, err := s.store.Get(id); err == nil && r.ParentID == clusterARN {
			switch r.Type {
			case typeEKSNodegroup:
				s.provisionNodegroup(cluster, r.Name)
			case typeEKSFargate:
				s.provisionFargateProfile(cluster, r.Name)
			case typeEKSAddon:
				s.provisionAddon(cluster, r.Name)
			}
		}
	}
}
