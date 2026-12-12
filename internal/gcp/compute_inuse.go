package gcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// A subnetwork or a network that something still uses is not deleted.
//
// The store's cascade takes everything beneath what it removes, and an
// instance sits beneath its subnetwork so the graph can draw it there.
// Measured on 2026-12-11 with gcloud 592.0.0, before this: `networks subnets
// delete` answered 200, took the instances with it and left their containers
// running; `networks delete` did the same to every subnetwork, firewall
// rule, route, router, instance and GKE cluster on the network. Nothing
// referred to those containers afterwards, so with --persist not even a
// restart cleaned them up.
//
// Google's "Create and manage VPC networks" page (read 2026-12-11): "Before
// you can delete a subnet, you must delete all resources that use it", and
// before a network "all resources in all of its subnets, and all resources
// that reference the network", naming firewall rules, routes and routers.
//
// No Google page found gives the error itself. It is taken from what people
// report from real projects: HTTP 400, reason resourceInUseByAnotherResource,
// "The subnetwork resource 'projects/...' is already being used by
// 'projects/...'", always naming one user however many there are.
//
// Left out: a router's Cloud NAT, which that page says holds a subnetwork.
// Nimbus only records one.

// networkUsers are the types that can hold a network or a subnetwork, in the
// order a refusal names them: what has a container behind it first.
var networkUsers = []string{
	TypeInstance, TypeGKECluster, TypeSubnetwork, TypeFirewall, TypeRoute, TypeRouter,
}

// deleteUnused removes a Compute resource, refusing a subnetwork or a
// network in use. The look and the removal are one step under the store's
// lock, so an instance created between them cannot be taken by the cascade.
func (s *Server) deleteUnused(kind *computeKind, selfLink string) *apiError {
	var check func([]*core.Resource) error
	if kind.collection == "subnetworks" || kind.collection == "networks" {
		noun := strings.TrimSuffix(kind.collection, "s")
		check = func(all []*core.Resource) error {
			user := s.userOf(selfLink, all)
			if user == nil {
				return nil
			}
			// The status enum is Nimbus's choice: the canonical one that
			// travels as a 400 and means "not in a state to do this".
			return inUse{errorf(http.StatusBadRequest, "resourceInUseByAnotherResource", "FAILED_PRECONDITION",
				"The %s resource '%s' is already being used by '%s'",
				noun, relativeName(selfLink), relativeName(user.ID))}
		}
	}
	_, err := s.store.DeleteIf(selfLink, check)
	var refused inUse
	switch {
	case errors.As(err, &refused):
		return refused.apiError
	case err != nil:
		// Gone since it was read: another delete got there first.
		return notFound("The resource '%s' was not found", relativeName(selfLink))
	}
	return nil
}

// inUse carries a refusal out of the store's check, which speaks `error`.
type inUse struct{ *apiError }

func (e inUse) Error() string { return e.Message }

// userOf finds one resource that uses the network or subnetwork at link, or
// nil. It runs under the store's lock, so nothing it calls may read the
// store.
func (s *Server) userOf(link string, all []*core.Resource) *core.Resource {
	for _, kind := range networkUsers {
		for _, res := range all {
			if res.Cloud != "gcp" || res.Type != kind {
				continue
			}
			for _, ref := range s.networkRefs(res) {
				if ref == link {
					return res
				}
			}
		}
	}
	return nil
}

// networkRefs is every network and subnetwork a resource names, as self
// links.
//
// An instance is read from all its interfaces, not from its parent, which
// is only the first one's. Its status does not matter: Google's page says to
// delete the instances, so a stopped one still holds its subnetwork.
//
// A cluster already being deleted holds nothing. That is Nimbus's own
// divergence, and Terraform depends on it: measured on gcp-gke, it deletes
// the subnetwork 7 ms after the cluster's delete is answered, while the k3s
// container is still stopping.
func (s *Server) networkRefs(res *core.Resource) []string {
	var body struct {
		Network           string `json:"network"`
		Subnetwork        string `json:"subnetwork"`
		Status            string `json:"status"`
		NetworkInterfaces []struct {
			Network    string `json:"network"`
			Subnetwork string `json:"subnetwork"`
		} `json:"networkInterfaces"`
	}
	if json.Unmarshal(res.Body, &body) != nil {
		return nil
	}
	switch res.Type {
	case TypeInstance:
		var refs []string
		for _, nic := range body.NetworkInterfaces {
			refs = append(refs, s.linkFor(nic.Network), s.linkFor(nic.Subnetwork))
		}
		return refs
	case TypeGKECluster:
		if body.Status == clusterStopping {
			return nil
		}
		return []string{s.linkFor(body.Network), s.clusterSubnetwork(body.Subnetwork, res.Location)}
	}
	return []string{s.linkFor(body.Network)}
}

// clusterSubnetwork resolves a cluster's subnetwork. Unlike every other
// reference it may be a bare name, which means one in the cluster's region;
// the cluster's location is that region, or a zone inside it.
func (s *Server) clusterSubnetwork(ref, location string) string {
	if strings.Contains(ref, "/") {
		return s.linkFor(ref)
	}
	region := location
	if strings.Count(location, "-") == 2 { // us-central1-a
		region = location[:strings.LastIndex(location, "-")]
	}
	return s.regionLink(region, "subnetworks", ref)
}
