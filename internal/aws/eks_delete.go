package aws

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Deleting an EKS cluster or node group, across the request, the containers
// and a restart.
//
// Both answer at once in DELETING and finish behind the answer, which is
// what the provider expects: it reads the resource until a 404. The record
// goes last, so a --persist Nimbus stopped part way leaves it DELETING, and
// a restart finishes the job.
//
// Until 2026-12-12 the restart did not look. Measured that day with a stop
// 0.1 or 0.2 s after the delete was answered: a cluster came back ACTIVE or
// FAILED, or read DELETING for ever, depending on how far its container's
// removal had got. A node group always read DELETING for ever, and a
// `terraform destroy` waiting on it was still waiting after 30 minutes.

// eksDeleting is a cluster or node group whose delete has been accepted.
const eksDeleting = "DELETING"

// errEKSDeleting abandons a store.Update on something being deleted.
var errEKSDeleting = errors.New("it is being deleted")

// eksDeleteTimeout covers a node group's drain, measured at up to 63 s.
const eksDeleteTimeout = 3 * time.Minute

func (s *Server) deleteEKSCluster(w http.ResponseWriter, name string) *apiError {
	c, aerr := s.loadEKSCluster(name)
	if aerr != nil {
		return aerr
	}
	s.setEKSClusterFields(c.Arn, map[string]any{"status": eksDeleting})
	c.Status = eksDeleting // the body this call answers with
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), eksDeleteTimeout)
		defer cancel()
		// An error means Docker is down. A live delete goes ahead
		// regardless, or a cluster that failed BECAUSE Docker was down
		// could not be deleted.
		_ = s.finishEKSClusterDelete(ctx, name, true)
	}()

	writeJSON(w, 200, map[string]any{"cluster": c.public()})
	return nil
}

// finishEKSClusterDelete removes a DELETING cluster's containers and then
// its record. Any other cluster is left alone: deleting twice is ordinary,
// and by the time the second gets here the name may belong to a new one.
//
// force drops the record even when Docker could not be asked to remove the
// containers; without it the cluster stays DELETING and the error says why.
func (s *Server) finishEKSClusterDelete(ctx context.Context, name string, force bool) error {
	s.eksDeleteMu.Lock()
	defer s.eksDeleteMu.Unlock()
	c, aerr := s.loadEKSCluster(name)
	if aerr != nil || c.Status != eksDeleting {
		return nil
	}
	if err := s.k3s.Delete(ctx, c.Arn, name); err != nil && !force {
		return err
	}
	s.removeAccessWebhooks(name)
	_, _ = s.store.Delete(c.Arn)
	return nil
}

func (s *Server) deleteNodegroup(w http.ResponseWriter, cluster, name string) *apiError {
	ng, aerr := s.loadNodegroup(cluster, name)
	if aerr != nil {
		return aerr
	}
	s.settleNodegroup(ng.NodegroupArn, eksDeleting)
	ng.Status = eksDeleting // the body this call answers with
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), eksDeleteTimeout)
		defer cancel()
		s.finishNodegroupDelete(ctx, cluster, ng.NodegroupArn)
	}()

	writeJSON(w, 200, map[string]any{"nodegroup": ng})
	return nil
}

// finishNodegroupDelete shrinks the cluster back to its server node alone --
// the cluster itself stays -- and drops the node group's record.
func (s *Server) finishNodegroupDelete(ctx context.Context, cluster, arn string) {
	if cl := s.k3s.Get(s.eksClusterARN(cluster)); cl != nil {
		_ = s.k3s.ScaleAgents(ctx, cl, 1)
	}
	_, _ = s.store.Delete(arn)
}

// settleNodegroup records a node group's status, unless it is being deleted
// or already gone. An Update rather than a save of the whole group: a save
// would put back a node group deleted while its nodes were coming up.
func (s *Server) settleNodegroup(arn, status string) {
	_ = s.store.Update(arn, func(body map[string]any) error {
		if body["status"] == eksDeleting {
			return errEKSDeleting
		}
		body["status"] = status
		body["modifiedAt"] = epoch()
		return nil
	})
}

// finishInterruptedEKSClusterDeletes finishes what a --persist stop cut
// short. It must run before the clusters are adopted.
func (s *Server) finishInterruptedEKSClusterDeletes(ctx context.Context) {
	for _, res := range s.eksBeing(typeEKSCluster) {
		// The record stays when Docker is down: the containers may come
		// back with it, and this is all that says whose they are. A later
		// restart, or another delete, finishes the job.
		if err := s.finishEKSClusterDelete(ctx, res.Name, false); err != nil {
			log.Printf("nimbus: cluster %s was being deleted when Nimbus stopped, and cannot be finished: %v", res.Name, err)
		}
	}
}

// finishInterruptedNodegroupDeletes is the same for node groups. It must run
// after the clusters are adopted, since it scales one, and it finishes in
// the background: a drain can take a minute and the rest of the restart is
// waiting.
func (s *Server) finishInterruptedNodegroupDeletes(ctx context.Context) {
	groups := s.eksBeing(typeEKSNodegroup)
	if len(groups) == 0 {
		return
	}
	if err := s.k3s.Docker().Available(ctx); err != nil {
		log.Printf("nimbus: %d node groups were being deleted when Nimbus stopped, and cannot be finished: %v", len(groups), err)
		return
	}
	for _, res := range groups {
		cluster, err := s.store.Get(res.ParentID)
		if err != nil {
			_, _ = s.store.Delete(res.ID)
			continue
		}
		s.eksStarts.Add(1)
		go func() {
			defer s.eksStarts.Done()
			ctx, cancel := context.WithTimeout(context.Background(), eksDeleteTimeout)
			defer cancel()
			s.finishNodegroupDelete(ctx, cluster.Name, res.ID)
		}()
	}
}

// eksBeing is every resource of one type whose delete has been accepted.
func (s *Server) eksBeing(typ string) []*core.Resource {
	return s.store.List(func(r *core.Resource) bool {
		var body struct {
			Status string `json:"status"`
		}
		return r.Type == typ && json.Unmarshal(r.Body, &body) == nil && body.Status == eksDeleting
	})
}
