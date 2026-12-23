package azure

import (
	"context"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// Pointing AKS clusters at emulated container registries.
//
// Writing the mirror is the engine's job (internal/engines/k3s/mirror.go);
// knowing which registries exist, and saying so in the activity feed when
// one cannot be reached, is Azure's. The split matters because EKS will
// want the same mirroring for ECR without inheriting ACR's bookkeeping.

// mirrorRegistries points one cluster at every registry that exists.
func (s *Server) mirrorRegistries(ctx context.Context, cl *k3s.Cluster) {
	for _, reg := range s.registries.all() {
		s.mirrorOne(ctx, cl, reg)
	}
}

// announceRegistryToClusters does the reverse for a new registry: nothing
// says ACR is created before AKS, so a cluster that already exists has to
// be told.
//
// One that is still starting or scaling is left alone. It is pointed at every
// registry when it has finished (scaleCluster), and until then an exec into
// one of its nodes can break the k3s that is starting there; see waitReady in
// the k3s engine. The azure-app example makes its registry and its cluster at
// the same moment, and is the one job whose cluster ever died that way.
func (s *Server) announceRegistryToClusters(ctx context.Context, reg *registry) {
	for _, cl := range s.k3s.All() {
		if len(cl.Kubeconfig) == 0 || s.k3s.Changing(cl.ResourceID) {
			continue
		}
		s.mirrorOne(ctx, cl, reg)
	}
}

func (s *Server) mirrorOne(ctx context.Context, cl *k3s.Cluster, reg *registry) {
	// The admin credentials, which are exactly what listCredentials
	// reports -- so a cluster pulls with the same credential a person
	// would, rather than with a second mechanism that could diverge from
	// it. Empty when authentication is off, which leaves the mirror
	// unchanged.
	var creds k3s.Credentials
	if s.RegistryAuthOn() {
		creds = k3s.Credentials{Username: reg.Name, Password: registryPassword(reg.ResourceID, "1")}
	}
	for _, warning := range s.k3s.MirrorRegistry(ctx, cl, reg.LoginServer(), reg.Container, creds) {
		s.bus.Publish(core.Event{
			Kind: "resource", Action: "update", Cloud: "azure",
			ResourceID: cl.ResourceID, ResourceType: typeManagedCluster, Name: cl.Name,
			Note: warning,
		})
	}
}
