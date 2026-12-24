package gcp

import "strings"

// What a change of a cluster or a node pool says, in the fields the cluster
// or the pool itself has. ClusterUpdate calls them desiredX, and
// UpdateNodePoolRequest has a pool's `config` flat, with some of it wrapped
// once more. Stored as sent, which it was until 2026-12-24, a change answered
// DONE and nothing read it. Sources, read 2026-12-24 in gcloud 592.0.0's
// container_v1_messages.py: ClusterUpdate, UpdateNodePoolRequest.

// clusterFields is what a ClusterUpdate may change that a Cluster has under
// the same name.
var clusterFields = []string{"addonsConfig", "authenticatorGroupsConfig", "binaryAuthorization", "costManagementConfig",
	"databaseEncryption", "identityServiceConfig", "locations", "loggingConfig", "loggingService", "nodePoolUpgradeConcurrencyConfig", "podAutoscaling",
	"enterpriseConfig", "controlPlaneEndpointsConfig", "masterAuthorizedNetworksConfig", "meshCertificates", "monitoringConfig", "monitoringService", "notificationConfig",
	"privateClusterConfig", "releaseChannel", "resourceUsageExportConfig", "secretManagerConfig", "securityPostureConfig",
	"shieldedNodes", "verticalPodAutoscaling", "workloadIdentityConfig"}

func clusterChange(patch map[string]any) map[string]any {
	out := cloneMap(patch)
	for _, field := range clusterFields {
		desired := "desired" + strings.ToUpper(field[:1]) + field[1:]
		if v, set := out[desired]; set {
			out[field] = v
			delete(out, desired)
		}
	}
	return out
}

// checkWorkloadPool refuses a pool that is not the project's, as the API's
// description of workloadPool has it.
func (s *Server) checkWorkloadPool(body map[string]any) *apiError {
	if pool := str(mapOf(body["workloadIdentityConfig"])["workloadPool"]); pool != "" && pool != s.workloadPool() {
		return badRequest("Workload pool %q is not supported: a cluster's is the one of its project, %s", pool, s.workloadPool())
	}
	return nil
}

// defaultMetadata has a new pool of a cluster with workload identity use it,
// unless the pool says.
func defaultMetadata(cluster, pool map[string]any) {
	if pool == nil || str(mapOf(cluster["workloadIdentityConfig"])["workloadPool"]) == "" {
		return
	}
	config := mapOf(pool["config"])
	if config == nil {
		config = map[string]any{}
	}
	if config["workloadMetadataConfig"] == nil {
		config["workloadMetadataConfig"] = map[string]any{"mode": "GKE_METADATA"}
	}
	pool["config"] = config
}

// changePool carries out an UpdateNodePoolRequest.
func (s *Server) changePool(location, cluster, name string, req map[string]any) *apiError {
	pool, config := map[string]any{}, map[string]any{}
	for k, v := range req {
		switch k {
		case "name", "projectId", "zone", "clusterId", "nodePoolId", "etag", "nodes", "nodeConfigUpdateMode": // about the request
		case "nodeVersion":
			pool["version"] = v
		case "locations", "upgradeSettings", "queuedProvisioning", "nodeDrainConfig", "maintenancePolicy":
			pool[k] = v
		case "labels", "tags", "taints":
			config[k] = mapOf(v)[k]
		case "resourceLabels":
			config[k] = mapOf(v)["labels"]
		case "nodeNetworkConfig":
			pool["networkConfig"] = v
		default:
			config[k] = v
		}
	}
	if mode := str(mapOf(config["workloadMetadataConfig"])["mode"]); mode == "GKE_METADATA" {
		body, aerr := s.loadCluster(location, cluster)
		if aerr != nil {
			return aerr
		}
		if str(mapOf(body["workloadIdentityConfig"])["workloadPool"]) == "" {
			return badRequest("GKE_METADATA needs a cluster with Workload Identity Federation for GKE, which %s has not", cluster)
		}
	}
	if len(config) > 0 {
		pool["config"] = config
	}
	return s.patchPool(location, cluster, name, pool)
}
