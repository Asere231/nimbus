package aws

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// scaleEKSCluster brings a cluster to the nodes its groups and its Fargate
// profiles ask for, those being deleted left out. The server node is one of
// them, so a group of one on a new cluster adds nothing.
func (s *Server) scaleEKSCluster(ctx context.Context, cluster string) error {
	arn := s.eksClusterARN(cluster)
	return s.k3s.ScalePools(ctx, arn, func() []k3s.Pool { return eksPools(s.eksPoolResources(arn)) })
}

func (s *Server) eksPoolResources(clusterARN string) []*core.Resource {
	return s.store.List(func(r *core.Resource) bool {
		return r.ParentID == clusterARN && (r.Type == typeEKSNodegroup || r.Type == typeEKSFargate)
	})
}

// eksPools puts the group made first before the others, because the first is
// lent the server's node. The order is a number kept in each group: two made
// in one tick of Windows' clock have the same time.
func eksPools(children []*core.Resource) (pools []k3s.Pool) {
	var groups []eksNodegroup
	for _, res := range children {
		if res.Type == typeEKSFargate {
			var p eksFargateProfile
			if json.Unmarshal(res.Body, &p) == nil && p.Status != eksDeleting {
				pools = append(pools, p.pool())
			}
			continue
		}
		var ng eksNodegroup
		if json.Unmarshal(res.Body, &ng) == nil && ng.Status != eksDeleting {
			groups = append(groups, ng)
		}
	}
	slices.SortStableFunc(groups, func(a, b eksNodegroup) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(a.CreatedAt, b.CreatedAt))
	})
	for _, ng := range groups {
		pools = append(pools, ng.pool())
	}
	return pools
}

// lastNodegroup is the highest number a group of the cluster has.
func (s *Server) lastNodegroup(clusterARN string) (last int) {
	for _, res := range s.eksPoolResources(clusterARN) {
		var ng eksNodegroup
		if res.Type == typeEKSNodegroup && json.Unmarshal(res.Body, &ng) == nil {
			last = max(last, ng.Order)
		}
	}
	return last
}
