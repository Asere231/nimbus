package gcp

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
// It finishes it, from the saved record: a create, a change, a stop, a start,
// a reset and a delete alike. This replaces the rule of 2026-12-10, which
// settled a create from the container it found: running was finished, anything
// else had failed. Bryan changed it on 2026-12-12, after an audit of every
// type; the reasons are in AWS's restart_interrupted.go, and Azure has the
// same rule.
//
// Cloud Run and GKE say on the resource that they are on their way, and
// Compute does too. A Cloud Function does not: it reads ACTIVE from the create
// onwards, so functionDeployedField says whether that is true yet.

// functionDeployedField marks a function whose last deploy finished. An update
// clears it and provisionFunction writes it.
//
// Top-level and Nimbus-named, the convention nimbusContainer, nimbusSSHPort
// and nimbusSubscriptions follow: an extra field there is ignored by every
// client measured, where one invented under `buildConfig` or `serviceConfig`
// would sit among fields the Cloud Functions API defines.
const functionDeployedField = "nimbusDeployed"

// errNoChange abandons a store.Update without storing anything. Azure's arm.go
// and AWS's restart_interrupted.go have the same sentinel.
var errNoChange = errors.New("nothing to change")

// work is what the store held when this Nimbus started: which resources were
// there, and which were unfinished. It is taken before the first request, so
// nothing this process creates is mistaken for something a restart found.
type work struct {
	mine       func(id string) bool
	instances  map[string]string // id to the status it was left in
	services   []*core.Resource
	functions  []*core.Resource
	clusters   map[string]*core.Resource
	executions []string // of Cloud Run jobs
}

func (s *Server) savedWork() work {
	w := work{mine: s.store.OwnedNow("gcp"), instances: map[string]string{}, clusters: map[string]*core.Resource{}}
	for _, r := range s.store.List(func(r *core.Resource) bool { return r.Cloud == "gcp" && !r.Deleting }) {
		var body struct {
			Status      string `json:"status"`
			State       string `json:"state"`
			Reconciling bool   `json:"reconciling"`
			Deployed    bool   `json:"nimbusDeployed"`
		}
		if json.Unmarshal(r.Body, &body) != nil {
			continue
		}
		switch r.Type {
		case TypeInstance:
			switch body.Status {
			case "PROVISIONING", "STAGING", "STOPPING":
				w.instances[r.ID] = body.Status
			}
		case TypeRunService:
			if body.Reconciling {
				w.services = append(w.services, r)
			}
		case TypeRunExecution:
			if stateOf(bodyOf(r)).Unfinished {
				w.executions = append(w.executions, r.ID)
			}
		case TypeFunction:
			if body.State == "ACTIVE" && !body.Deployed {
				w.functions = append(w.functions, r)
			}
		case TypeGKECluster:
			if body.Status == "PROVISIONING" {
				w.clusters[r.ID] = r
			}
		}
	}
	return w
}

func (w work) unfinished() int {
	return len(w.instances) + len(w.services) + len(w.functions) + len(w.clusters) + len(w.executions)
}

// dockerPoll is how often a restart asks for Docker again when it is not
// there. A variable so a test need not wait for it.
var dockerPoll = 5 * time.Second

// adoptWhenDockerAnswers waits for Docker, saying so once, and then adopts.
// Nothing is settled meanwhile: "could not ask" is not "no container".
func (s *Server) adoptWhenDockerAnswers(ctx context.Context, w work) {
	for said := false; s.k3s.Docker().Available(ctx) != nil; said = true {
		if !said {
			s.finishInterruptedClusterDeletes(ctx) // these name what is waiting
			s.finishInterruptedDeletes(ctx)
			if n := w.unfinished(); n > 0 {
				log.Printf("nimbus: Docker is not answering, so %d unfinished GCP resource(s) wait for it", n)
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

// finishInstances carries out again what each unfinished instance was asked to
// do. An insert looks at what is there: an instance whose container is up has
// been made, since nothing has to answer for it to be running; one whose
// container stopped is started, and keeps its filesystem; and anything else
// never ran, and is booted from the start.
//
// A start or a reset whose container is up is reset, not left. Measured
// 2026-12-11: the old process's orphaned `docker stop`, from a reset it had
// begun, finished seconds later and left the container exited under RUNNING.
// Stopping it here waits that stop out.
func (s *Server) finishInstances(w work, found []vm.Found) {
	byID := map[string]vm.Found{}
	for _, f := range found {
		byID[f.ResourceID] = f
	}
	for id, status := range w.instances {
		f := byID[id]
		s.background(func() {
			switch {
			case status == "STOPPING":
				s.applyInstanceVerb(id, "stop", "")
			case f.Status == "running" && status == "PROVISIONING":
				_ = s.store.Update(id, func(body map[string]any) error {
					if str(body["status"]) != "PROVISIONING" {
						return errNoChange // asked for something else since
					}
					body["status"] = "RUNNING"
					body["nimbusContainer"] = f.Container
					return nil
				})
			case f.Status == "running":
				s.applyInstanceVerb(id, "reset", "")
			case f.Status == "exited":
				s.applyInstanceVerb(id, "start", "")
			default:
				s.vmMu.Lock()
				defer s.vmMu.Unlock()
				_ = s.bootFromStore(id)
			}
		})
	}
}

// finishDeploys deploys again every service and function whose last deploy did
// not finish. Each replaces the container it finds, which may be the version
// before, or one that never answered.
func (s *Server) finishDeploys(w work) {
	for _, r := range w.services {
		s.background(func() {
			// The revision is stored after the service, so it may be what
			// was cut off.
			if body, aerr := s.loadService(r.Location, r.Name); aerr == nil && !s.store.Exists(str(body["latestCreatedRevision"])) {
				_ = s.putRevision(r.Location, r.Name, body)
			}
			s.provisionService(r.Location, r.Name, s.newLRO(r.Location, metadataTypeURL, false).Name)
		})
	}
	for _, r := range w.functions {
		s.background(func() {
			s.provisionFunction(r.Location, r.Name, s.newLRO(r.Location, functionMetadataTypeURL, false).Name)
		})
	}
}

// finishClusters starts again every cluster that was being created.
func (s *Server) finishClusters(w work) {
	for _, r := range w.clusters {
		s.background(func() { s.provisionCluster(r.Location, r.Name) })
	}
}

// background runs work that outlives the request it came from.
func (s *Server) background(work func()) {
	s.starts.Add(1)
	go func() {
		defer s.starts.Done()
		work()
	}()
}

// waitForStarts waits for all background work to finish, for tests: a
// goroutine's last save lands after its result can be read.
func (s *Server) waitForStarts() { s.starts.Wait() }
