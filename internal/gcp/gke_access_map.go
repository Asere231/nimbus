package gcp

import "strings"

// Which Google IAM permission a Kubernetes request needs.
//
// GKE authorizes a request to a cluster's API server in two places, and the
// order is the whole design: RBAC first, then IAM. Google's own words: GKE
// "checks for an RBAC policy first. If there isn't an RBAC policy, GKE checks
// for IAM permissions", and either one is enough. k3s spells that
// `--authorization-mode=Node,RBAC,Webhook`, and this file is the Webhook.
//
// The mapping is Google's published table (docs.cloud.google.com/
// kubernetes-engine/docs/reference/api-permissions, read 2026-12-04):
// `container.<resource>.<action>`, where the resource is the Kubernetes
// plural in camelCase and the action follows the HTTP method -- GET of an
// item is `get`, of a collection `list`, POST `create`, PUT and PATCH
// `update`, DELETE `delete`. A handful of subresources have permissions of
// their own (`pods/exec` is `container.pods.exec`, `pods/log` is
// `container.pods.getLogs`), and a custom resource is a
// `container.thirdPartyObjects.*`.
//
// Where the table is SILENT Nimbus decides, and says so beside each case:
// `watch` is `list`, because a watch is a streaming list and a role that may
// list but not watch would break every controller and `kubectl get -w`;
// `impersonate` is `container.clusters.impersonate` and `escalate` is
// `container.{roles,clusterRoles}.escalate` -- permissions Google's role
// lists DO carry (in container.admin only), with no row in the table
// saying which request needs them; and a non-resource URL
// (`/healthz`, `/version`, discovery) is never granted by IAM at all,
// because Kubernetes' own default RBAC already grants those to every
// authenticated user.

// gkeResourceSegments maps a Kubernetes resource plural to the segment
// Google's permission names use. Transcribed whole from the table above; a
// resource that is not here is a custom resource.
var gkeResourceSegments = map[string]string{
	"apiservices":                     "apiServices",
	"backendconfigs":                  "backendConfigs",
	"bindings":                        "bindings",
	"certificatesigningrequests":      "certificateSigningRequests",
	"clusterrolebindings":             "clusterRoleBindings",
	"clusterroles":                    "clusterRoles",
	"componentstatuses":               "componentStatuses",
	"configmaps":                      "configMaps",
	"controllerrevisions":             "controllerRevisions",
	"cronjobs":                        "cronJobs",
	"csidrivers":                      "csiDrivers",
	"csinodes":                        "csiNodes",
	"customresourcedefinitions":       "customResourceDefinitions",
	"daemonsets":                      "daemonSets",
	"deployments":                     "deployments",
	"endpoints":                       "endpoints",
	"endpointslices":                  "endpointSlices",
	"events":                          "events",
	"frontendconfigs":                 "frontendConfigs",
	"horizontalpodautoscalers":        "horizontalPodAutoscalers",
	"ingresses":                       "ingresses",
	"jobs":                            "jobs",
	"leases":                          "leases",
	"limitranges":                     "limitRanges",
	"localsubjectaccessreviews":       "localSubjectAccessReviews",
	"managedcertificates":             "managedCertificates",
	"mutatingwebhookconfigurations":   "mutatingWebhookConfigurations",
	"namespaces":                      "namespaces",
	"networkpolicies":                 "networkPolicies",
	"nodes":                           "nodes",
	"persistentvolumeclaims":          "persistentVolumeClaims",
	"persistentvolumes":               "persistentVolumes",
	"poddisruptionbudgets":            "podDisruptionBudgets",
	"pods":                            "pods",
	"podsecuritypolicies":             "podSecurityPolicies",
	"podtemplates":                    "podTemplates",
	"priorityclasses":                 "priorityClasses",
	"replicasets":                     "replicaSets",
	"replicationcontrollers":          "replicationControllers",
	"resourcequotas":                  "resourceQuotas",
	"rolebindings":                    "roleBindings",
	"roles":                           "roles",
	"runtimeclasses":                  "runtimeClasses",
	"secrets":                         "secrets",
	"selfsubjectaccessreviews":        "selfSubjectAccessReviews",
	"selfsubjectrulesreviews":         "selfSubjectRulesReviews",
	"serviceaccounts":                 "serviceAccounts",
	"services":                        "services",
	"statefulsets":                    "statefulSets",
	"storageclasses":                  "storageClasses",
	"subjectaccessreviews":            "subjectAccessReviews",
	"tokenreviews":                    "tokenReviews",
	"validatingwebhookconfigurations": "validatingWebhookConfigurations",
	"volumeattachments":               "volumeAttachments",
	"volumesnapshotclasses":           "volumeSnapshotClasses",
	"volumesnapshotcontents":          "volumeSnapshotContents",
	"volumesnapshots":                 "volumeSnapshots",
}

// gkeVerbActions is the action a plain verb maps to.
var gkeVerbActions = map[string]string{
	"get":    "get",
	"list":   "list",
	"watch":  "list", // Nimbus's choice: a watch is a streaming list
	"create": "create",
	"update": "update",
	"patch":  "update",
	"delete": "delete",
	// DELETE on a collection is `delete` in Google's table, which is the
	// only HTTP form deletecollection has.
	"deletecollection": "delete",
}

// gkePermissionsFor returns the permissions that would allow a request,
// any ONE of which is enough. Most requests need exactly one; a status or
// scale read accepts the subresource's own permission or the plain one,
// as Google's table says (`getStatus` OR `get`). An empty answer means no
// permission can allow it -- a non-resource URL, or something the table
// does not cover and Nimbus will not guess at.
func gkePermissionsFor(a *gkeSARResource) []string {
	if a == nil {
		return nil
	}
	resource := strings.ToLower(a.Resource)
	verb := strings.ToLower(a.Verb)

	// Nimbus's choice: Google's table has no row for impersonation, and
	// `container.clusters.impersonate` -- which exists, in container.admin
	// -- is the permission it would be.
	if verb == "impersonate" {
		return []string{"container.clusters.impersonate"}
	}

	segment, known := gkeResourceSegments[resource]
	if !known {
		// Google's table: a custom resource is a third-party object,
		// whatever its group.
		segment = "thirdPartyObjects"
	}
	perm := func(action string) string { return "container." + segment + "." + action }

	// RBAC's two privilege-escalation verbs. `bind` is in Google's table
	// (`container.clusterRoles.bind`, `container.roles.bind`); `escalate`
	// has no row, and the permissions of that name in container.admin are
	// what it is mapped to.
	if verb == "bind" || verb == "escalate" {
		if !known || (segment != "roles" && segment != "clusterRoles") {
			return nil
		}
		return []string{perm(verb)}
	}

	switch strings.ToLower(a.Subresource) {
	case "":
		// the resource itself
	case "exec":
		// Whatever the verb: kubectl exec is authorized as `create`, and
		// as `get` too where the API server checks a websocket upgrade.
		// Both are the same act.
		return []string{perm("exec")}
	case "attach":
		return []string{perm("attach")}
	case "portforward":
		return []string{perm("portForward")}
	case "log":
		return []string{perm("getLogs")}
	case "eviction":
		return []string{perm("evict")}
	case "proxy":
		return []string{perm("proxy")}
	case "approval":
		return []string{perm("approve")}
	case "rollback":
		return []string{perm("rollback")}
	case "token":
		// serviceaccounts/token is `container.serviceAccounts.createToken`
		// in Google's role lists.
		return []string{perm("createToken")}
	case "status":
		switch gkeVerbActions[verb] {
		case "get", "list":
			return []string{perm("getStatus"), perm("get")}
		case "update":
			return []string{perm("updateStatus")}
		}
		return nil
	case "scale":
		switch gkeVerbActions[verb] {
		case "get", "list":
			return []string{perm("getScale"), perm("get")}
		case "update":
			return []string{perm("updateScale"), perm("update")}
		}
		return nil
	default:
		// A subresource Google's table does not list. Refused rather
		// than read as its parent: `pods/ephemeralcontainers` is a way
		// to run code in a pod, and treating it as `pods.update` would
		// hand that to anyone who may edit a pod's labels.
		return nil
	}

	action, ok := gkeVerbActions[verb]
	if !ok {
		return nil
	}
	return []string{perm(action)}
}
