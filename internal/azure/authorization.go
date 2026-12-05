package azure

import (
	"net/http"
	"strings"
	"time"
)

// Role-based access control, recorded but not enforced.
//
// Nimbus stores role assignments and serves the built-in role definitions, so
// configurations that grant access apply and round-trip exactly as they would
// against Azure. Nothing CHECKS them: every request Nimbus serves is served
// regardless of who asked and what they were granted. That is a deliberate
// decision -- an emulator that enforced RBAC would mostly teach you how to
// debug Nimbus's own permission bugs -- but it means a local apply cannot
// prove a real deployment has the right roles.
const (
	typeRoleAssignment = "Microsoft.Authorization/roleAssignments"
	typeRoleDefinition = "Microsoft.Authorization/roleDefinitions"
)

// builtInRole is one of Azure's built-in role definitions.
//
// The GUIDs are the real ones, taken from Microsoft's built-in roles
// reference: they end up in Terraform state and inside role assignments, so a
// made-up GUID would make Nimbus state and Azure state disagree in a way
// nobody would notice until a config was pointed at the real thing. The
// The action lists USED TO BE "indicative rather than complete", which was
// fine while nothing read them. Since Milestone 14 they decide whether a
// request is refused, so the ones an example relies on are exact and the
// rest are a documented curation: a role not in this table refuses and
// names itself rather than silently granting too much or too little.
//
// DataActions decide wherever a request carries a PRINCIPAL to evaluate
// them against: the Key Vault data plane (bearer token) and a storage user
// delegation SAS (the key's skoid). Storage's Shared Key and service and
// account SAS carry none, so on those paths a "Storage Blob Data Reader"
// assignment governs nothing -- the token or the key decides alone.
type builtInRole struct {
	GUID        string
	Name        string
	Description string
	Actions     []string
	DataActions []string
}

var builtInRoles = []builtInRole{
	{"8e3af657-a8ff-443c-a75c-2fe8c4bcb635", "Owner",
		"Grants full access to manage all resources, including the ability to assign roles in Azure RBAC.",
		[]string{"*"}, nil},
	{"b24988ac-6180-42a0-ab88-20f7382dd24c", "Contributor",
		"Grants full access to manage all resources, but does not allow you to assign roles in Azure RBAC.",
		[]string{"*"}, nil},
	{"acdd72a7-3385-48ef-bd42-f606fba81ae7", "Reader",
		"View all resources, but does not allow you to make any changes.",
		[]string{"*/read"}, nil},
	{"18d7d88d-d35e-4fb5-a5c3-7773c20a72d9", "User Access Administrator",
		"Lets you manage user access to Azure resources.",
		[]string{"*/read", "Microsoft.Authorization/*"}, nil},

	{"00482a5a-887f-4fb3-b363-3b7fe8e74483", "Key Vault Administrator",
		"Perform all data plane operations on a key vault and all objects in it.",
		[]string{"Microsoft.KeyVault/*/read"}, []string{"Microsoft.KeyVault/vaults/*"}},
	{"b86a8fe4-44ce-4948-aee5-eccb2c155cd7", "Key Vault Secrets Officer",
		"Perform any action on the secrets of a key vault, except manage permissions.",
		[]string{"Microsoft.KeyVault/*/read"}, []string{"Microsoft.KeyVault/vaults/secrets/*"}},
	// These two draw the distinction the whole data-action axis exists
	// for, so `readMetadata/action` is spelled out in both rather than
	// left to a `*/read` wildcard that cannot match it. Key Vault
	// Reader's own description -- Microsoft's wording, above -- says
	// metadata yes and values no, and without readMetadata the role
	// cannot even list a secret, which is not what it says it does.
	{"4633458b-17de-408a-b874-0445c86b69e6", "Key Vault Secrets User",
		"Read secret contents.",
		[]string{"Microsoft.KeyVault/*/read"}, []string{
			"Microsoft.KeyVault/vaults/secrets/getSecret/action",
			"Microsoft.KeyVault/vaults/secrets/readMetadata/action",
		}},
	{"21090545-7ca7-4776-b22c-e363652d74d2", "Key Vault Reader",
		"Read metadata of key vaults and its certificates, keys, and secrets, but not their values.",
		[]string{"Microsoft.KeyVault/*/read"}, []string{
			"Microsoft.KeyVault/vaults/*/read",
			"Microsoft.KeyVault/vaults/secrets/readMetadata/action",
		}},

	// The crypto and certificate roles, transcribed from Microsoft's
	// published definitions (learn.microsoft.com built-in-roles/security)
	// rather than recalled. The dataActions are exact, because those are the
	// axis that is enforced and the whole teaching point.
	//
	// The control-plane Actions are the local abbreviation the three Key
	// Vault roles above already use. Real Azure gives Crypto User and Secrets
	// User NO Actions at all -- they are data-plane-only roles -- but a
	// principal with none cannot get as far as the data plane here, because
	// azurerm populates a Resource Provider cache when the provider
	// CONFIGURES. Stated rather than silently matched either way.
	{"14b46e9e-c2b7-41b4-b07b-48a6ebf60603", "Key Vault Crypto Officer",
		"Perform any action on the keys of a key vault, except manage permissions.",
		[]string{"Microsoft.KeyVault/*/read"}, []string{
			"Microsoft.KeyVault/vaults/keys/*",
			"Microsoft.KeyVault/vaults/keyrotationpolicies/*",
		}},
	// Crypto User is the interesting one: it can USE a key and cannot create
	// or delete one. Its dataActions are an explicit list in real Azure with
	// no `create` and no `delete` in it, which is exactly the least-privilege
	// case the whole data-action axis exists to express -- so the list is
	// transcribed literally rather than collapsed into keys/* minus
	// something, which would be a different and wrong role.
	{"12338af0-0e69-4776-bea7-57ae8d297424", "Key Vault Crypto User",
		"Perform cryptographic operations using keys.",
		[]string{"Microsoft.KeyVault/*/read"}, []string{
			"Microsoft.KeyVault/vaults/keys/read",
			"Microsoft.KeyVault/vaults/keys/update/action",
			"Microsoft.KeyVault/vaults/keys/backup/action",
			"Microsoft.KeyVault/vaults/keys/encrypt/action",
			"Microsoft.KeyVault/vaults/keys/decrypt/action",
			"Microsoft.KeyVault/vaults/keys/wrap/action",
			"Microsoft.KeyVault/vaults/keys/unwrap/action",
			"Microsoft.KeyVault/vaults/keys/sign/action",
			"Microsoft.KeyVault/vaults/keys/verify/action",
		}},
	{"a4417e6f-fecd-4de8-b567-7b0420556985", "Key Vault Certificates Officer",
		"Perform any action on the certificates of a key vault, except manage permissions.",
		[]string{"Microsoft.KeyVault/*/read"}, []string{
			"Microsoft.KeyVault/vaults/certificatecas/*",
			"Microsoft.KeyVault/vaults/certificates/*",
			"Microsoft.KeyVault/vaults/certificatecontacts/write",
		}},

	{"7f951dda-4ed3-4680-a7ca-43fe172d538d", "AcrPull", "acr pull",
		[]string{"Microsoft.ContainerRegistry/registries/pull/read"}, nil},
	{"8311e382-0749-4cb8-b61a-304f252e45ec", "AcrPush", "acr push",
		[]string{"Microsoft.ContainerRegistry/registries/pull/read", "Microsoft.ContainerRegistry/registries/push/write"}, nil},

	// The four Storage Blob roles are Microsoft's published definitions,
	// transcribed from the built-in roles reference rather than recalled.
	// Every one carries generateUserDelegationKey/action, which is what
	// lets its holder mint a user delegation key; Storage Blob Delegator
	// carries nothing else, so it can mint a key and read no blob.
	{"ba92f5b4-2d11-453d-a403-e96b0029c9fe", "Storage Blob Data Contributor",
		"Read, write, and delete Azure Storage containers and blobs.",
		[]string{
			"Microsoft.Storage/storageAccounts/blobServices/containers/delete",
			"Microsoft.Storage/storageAccounts/blobServices/containers/read",
			"Microsoft.Storage/storageAccounts/blobServices/containers/write",
			"Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action",
		},
		[]string{
			"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/delete",
			"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read",
			"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/write",
			"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/move/action",
			"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/add/action",
		}},
	{"2a2b9908-6ea1-4ae2-8e65-a410df84e7d1", "Storage Blob Data Reader",
		"Read and list Azure Storage containers and blobs.",
		[]string{
			"Microsoft.Storage/storageAccounts/blobServices/containers/read",
			"Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action",
		},
		[]string{"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read"}},
	{"b7e6dc6d-f1e8-4753-8033-0f276bb0955b", "Storage Blob Data Owner",
		"Provides full access to Azure Storage blob containers and data, including assigning POSIX access control.",
		[]string{
			"Microsoft.Storage/storageAccounts/blobServices/containers/*",
			"Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action",
		},
		[]string{"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/*"}},
	{"db58b8e5-c6ad-4a2a-8342-4190687cbf4a", "Storage Blob Delegator",
		"Get a user delegation key, which can then be used to create a shared access signature for a container or blob that is signed with Azure AD credentials.",
		[]string{"Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action"}, nil},
	{"974c5e8b-45b9-4653-ba55-5f855dd0fb88", "Storage Queue Data Contributor",
		"Read, write, and delete Azure Storage queues and queue messages.",
		[]string{"Microsoft.Storage/storageAccounts/queueServices/queues/*"},
		[]string{"Microsoft.Storage/storageAccounts/queueServices/queues/messages/*"}},
	{"0a9a7e1f-b9d0-4cc4-a60d-0319b160aaa3", "Storage Table Data Contributor",
		"Read, write, and delete Azure Storage tables and entities.",
		[]string{"Microsoft.Storage/storageAccounts/tableServices/tables/*"},
		[]string{"Microsoft.Storage/storageAccounts/tableServices/tables/entities/*"}},

	{"f1a07417-d97a-45cb-824c-7a7467783830", "Managed Identity Operator",
		"Read and Assign User Assigned Identity",
		[]string{"Microsoft.ManagedIdentity/userAssignedIdentities/*/read",
			"Microsoft.ManagedIdentity/userAssignedIdentities/*/assign/action"}, nil},
	{"e40ec5ca-96e0-45a2-b4ff-59039f2c2b59", "Managed Identity Contributor",
		"Create, Read, Update, and Delete User Assigned Identity",
		[]string{"Microsoft.ManagedIdentity/userAssignedIdentities/*"}, nil},

	// The AKS roles are Microsoft's published definitions, transcribed
	// from the JSON block of each in the built-in roles reference
	// (MicrosoftDocs azure-docs, articles/role-based-access-control/
	// built-in-roles/containers.md, commit 56b41e87, 2026-11-26) -- not
	// recalled. Two kinds, and the difference is the point: the Cluster
	// Admin and Cluster User roles are ARM roles that only FETCH a
	// kubeconfig, and grant nothing inside the cluster; the four RBAC
	// roles carry DATA actions, which is what an Azure RBAC cluster's
	// webhook decides with (aks_access.go). RBAC Cluster Admin listed one
	// ARM action and no data actions here until 2026-12-05, which made it
	// grant nothing in a cluster.
	{"4abbcc35-e782-43d8-92c5-2d3f1bd2253f", "Azure Kubernetes Service Cluster User Role",
		"List cluster user credential action.",
		[]string{
			"Microsoft.ContainerService/managedClusters/listClusterUserCredential/action",
			"Microsoft.ContainerService/managedClusters/read",
		}, nil},
	{"0ab0b1a8-8aac-4efd-b8c2-3ee1fb270be8", "Azure Kubernetes Service Cluster Admin Role",
		"List cluster admin credential action.",
		[]string{
			"Microsoft.ContainerService/managedClusters/listClusterAdminCredential/action",
			"Microsoft.ContainerService/managedClusters/accessProfiles/listCredential/action",
			"Microsoft.ContainerService/managedClusters/read",
			"Microsoft.ContainerService/managedClusters/runcommand/action",
		}, nil},
	{"b1ff04bb-8a4e-4dc4-8eb5-8693973ce19b", "Azure Kubernetes Service RBAC Cluster Admin",
		"Lets you manage all resources in the cluster.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Resources/subscriptions/operationresults/read",
			"Microsoft.Resources/subscriptions/read",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.ContainerService/managedClusters/listClusterUserCredential/action",
		},
		[]string{"Microsoft.ContainerService/managedClusters/*"}},
	{"3498e952-d568-435e-9b2c-8d77e338d7f7", "Azure Kubernetes Service RBAC Admin",
		"Lets you manage all resources under cluster/namespace, except update or delete resource quotas and namespaces.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Resources/subscriptions/operationresults/read",
			"Microsoft.Resources/subscriptions/read",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.ContainerService/managedClusters/listClusterUserCredential/action",
		},
		[]string{"Microsoft.ContainerService/managedClusters/*"}},
	{"7f6c6a51-bcf8-42ba-9220-52d62157d7db", "Azure Kubernetes Service RBAC Reader",
		"Allows read-only access to see most objects in a namespace. It does not allow viewing roles or role bindings. This role does not allow viewing Secrets, since reading the contents of Secrets enables access to ServiceAccount credentials in the namespace, which would allow API access as any ServiceAccount in the namespace (a form of privilege escalation). Applying this role at cluster scope will give access across all namespaces.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Resources/subscriptions/operationresults/read",
			"Microsoft.Resources/subscriptions/read",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
		},
		[]string{
			"Microsoft.ContainerService/managedClusters/apps/controllerrevisions/read",
			"Microsoft.ContainerService/managedClusters/apps/daemonsets/read",
			"Microsoft.ContainerService/managedClusters/apps/deployments/read",
			"Microsoft.ContainerService/managedClusters/apps/replicasets/read",
			"Microsoft.ContainerService/managedClusters/apps/statefulsets/read",
			"Microsoft.ContainerService/managedClusters/autoscaling/horizontalpodautoscalers/read",
			"Microsoft.ContainerService/managedClusters/batch/cronjobs/read",
			"Microsoft.ContainerService/managedClusters/batch/jobs/read",
			"Microsoft.ContainerService/managedClusters/configmaps/read",
			"Microsoft.ContainerService/managedClusters/discovery.k8s.io/endpointslices/read",
			"Microsoft.ContainerService/managedClusters/endpoints/read",
			"Microsoft.ContainerService/managedClusters/events.k8s.io/events/read",
			"Microsoft.ContainerService/managedClusters/events/read",
			"Microsoft.ContainerService/managedClusters/extensions/daemonsets/read",
			"Microsoft.ContainerService/managedClusters/extensions/deployments/read",
			"Microsoft.ContainerService/managedClusters/extensions/ingresses/read",
			"Microsoft.ContainerService/managedClusters/extensions/networkpolicies/read",
			"Microsoft.ContainerService/managedClusters/extensions/replicasets/read",
			"Microsoft.ContainerService/managedClusters/limitranges/read",
			"Microsoft.ContainerService/managedClusters/metrics.k8s.io/pods/read",
			"Microsoft.ContainerService/managedClusters/metrics.k8s.io/nodes/read",
			"Microsoft.ContainerService/managedClusters/namespaces/read",
			"Microsoft.ContainerService/managedClusters/networking.k8s.io/ingresses/read",
			"Microsoft.ContainerService/managedClusters/networking.k8s.io/networkpolicies/read",
			"Microsoft.ContainerService/managedClusters/persistentvolumeclaims/read",
			"Microsoft.ContainerService/managedClusters/pods/read",
			"Microsoft.ContainerService/managedClusters/policy/poddisruptionbudgets/read",
			"Microsoft.ContainerService/managedClusters/replicationcontrollers/read",
			"Microsoft.ContainerService/managedClusters/resourcequotas/read",
			"Microsoft.ContainerService/managedClusters/serviceaccounts/read",
			"Microsoft.ContainerService/managedClusters/services/read",
		}},
	{"a7ffa36f-339b-4b5c-8bdf-e2c188b2c0eb", "Azure Kubernetes Service RBAC Writer",
		"Allows read/write access to most objects in a namespace.This role does not allow viewing or modifying roles or role bindings. However, this role allows accessing Secrets and running Pods as any ServiceAccount in the namespace, so it can be used to gain the API access levels of any ServiceAccount in the namespace. Applying this role at cluster scope will give access across all namespaces.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Resources/subscriptions/operationresults/read",
			"Microsoft.Resources/subscriptions/read",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
		},
		[]string{
			"Microsoft.ContainerService/managedClusters/apps/controllerrevisions/read",
			"Microsoft.ContainerService/managedClusters/apps/daemonsets/*",
			"Microsoft.ContainerService/managedClusters/apps/deployments/*",
			"Microsoft.ContainerService/managedClusters/apps/replicasets/*",
			"Microsoft.ContainerService/managedClusters/apps/statefulsets/*",
			"Microsoft.ContainerService/managedClusters/autoscaling/horizontalpodautoscalers/*",
			"Microsoft.ContainerService/managedClusters/batch/cronjobs/*",
			"Microsoft.ContainerService/managedClusters/coordination.k8s.io/leases/read",
			"Microsoft.ContainerService/managedClusters/coordination.k8s.io/leases/write",
			"Microsoft.ContainerService/managedClusters/coordination.k8s.io/leases/delete",
			"Microsoft.ContainerService/managedClusters/discovery.k8s.io/endpointslices/read",
			"Microsoft.ContainerService/managedClusters/batch/jobs/*",
			"Microsoft.ContainerService/managedClusters/configmaps/*",
			"Microsoft.ContainerService/managedClusters/endpoints/*",
			"Microsoft.ContainerService/managedClusters/events.k8s.io/events/read",
			"Microsoft.ContainerService/managedClusters/events/*",
			"Microsoft.ContainerService/managedClusters/extensions/daemonsets/*",
			"Microsoft.ContainerService/managedClusters/extensions/deployments/*",
			"Microsoft.ContainerService/managedClusters/extensions/ingresses/*",
			"Microsoft.ContainerService/managedClusters/extensions/networkpolicies/*",
			"Microsoft.ContainerService/managedClusters/extensions/replicasets/*",
			"Microsoft.ContainerService/managedClusters/limitranges/read",
			"Microsoft.ContainerService/managedClusters/metrics.k8s.io/pods/read",
			"Microsoft.ContainerService/managedClusters/metrics.k8s.io/nodes/read",
			"Microsoft.ContainerService/managedClusters/namespaces/read",
			"Microsoft.ContainerService/managedClusters/networking.k8s.io/ingresses/*",
			"Microsoft.ContainerService/managedClusters/networking.k8s.io/networkpolicies/*",
			"Microsoft.ContainerService/managedClusters/persistentvolumeclaims/*",
			"Microsoft.ContainerService/managedClusters/pods/*",
			"Microsoft.ContainerService/managedClusters/policy/poddisruptionbudgets/*",
			"Microsoft.ContainerService/managedClusters/replicationcontrollers/*",
			"Microsoft.ContainerService/managedClusters/resourcequotas/read",
			"Microsoft.ContainerService/managedClusters/secrets/*",
			"Microsoft.ContainerService/managedClusters/serviceaccounts/*",
			"Microsoft.ContainerService/managedClusters/services/*",
		}},
	{"4d97b98b-1d4f-4787-a291-c67834d212e7", "Network Contributor",
		"Lets you manage networks, but not access to them.",
		[]string{"Microsoft.Network/*"}, nil},
}

// roleNotActions holds the exclusions, for the roles that have any.
//
// A sixth column on builtInRole would have been nil for nearly every
// entry and would have broken every positional literal in
// the table above. Kept separate instead, which also makes the point: the
// difference between Owner and Contributor is ENTIRELY this.
//
// notActions are SUBTRACTED from actions, not denied -- an action one
// assignment excludes is still allowed if another assignment grants it,
// which is not what an explicit Deny does. authz.go's rule shape follows
// from that.
var roleNotActions = map[string][]string{
	// Contributor: everything except handing out access.
	"b24988ac-6180-42a0-ab88-20f7382dd24c": {
		"Microsoft.Authorization/*/Delete",
		"Microsoft.Authorization/*/Write",
		"Microsoft.Authorization/elevateAccess/Action",
	},
}

// roleNotDataActions is roleNotActions for the DATA axis: subtracted from
// a role's dataActions in the same way. AKS RBAC Admin is the one entry --
// everything in the cluster except changing quotas and namespaces.
var roleNotDataActions = map[string][]string{
	"3498e952-d568-435e-9b2c-8d77e338d7f7": {
		"Microsoft.ContainerService/managedClusters/resourcequotas/write",
		"Microsoft.ContainerService/managedClusters/resourcequotas/delete",
		"Microsoft.ContainerService/managedClusters/namespaces/write",
		"Microsoft.ContainerService/managedClusters/namespaces/delete",
	},
}

// notDataActionsFor is the data-axis exclusion list for a role.
func notDataActionsFor(guid string) []string {
	for known, list := range roleNotDataActions {
		if eq(known, guid) {
			return list
		}
	}
	return nil
}

// notActionsFor is the exclusion list for a role, empty for most.
func notActionsFor(guid string) []string {
	for known, list := range roleNotActions {
		if eq(known, guid) {
			return list
		}
	}
	return nil
}

func registerAuthorizationHooks(s *Server) {
	s.registerHook(typeRoleAssignment, Hook{
		// ARM deletes a role assignment synchronously and answers with the
		// assignment it removed, rather than the 202-and-poll every real
		// resource gets.
		DeleteStatus:      200,
		DeleteReturnsBody: true,
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			props := body["properties"].(map[string]any)
			if str(props["roleDefinitionId"]) == "" || str(props["principalId"]) == "" {
				return &armError{400, "InvalidRoleAssignment",
					"A role assignment needs both properties.roleDefinitionId and properties.principalId."}
			}
			// The scope is implied by the path: a role assignment is an
			// extension resource, so its parent IS what it grants access to.
			props["scope"] = t.ParentID
			setDefault(props, "principalType", "ServicePrincipal")

			// createdOn is identity, not state: it must survive updates or
			// every refresh reports a change.
			now := time.Now().UTC().Format(time.RFC3339)
			created := now
			if existing != nil {
				if ep, ok := existing["properties"].(map[string]any); ok {
					if c := str(ep["createdOn"]); c != "" {
						created = c
					}
				}
			}
			props["createdOn"] = created
			props["updatedOn"] = now
			setDefault(props, "createdBy", DefaultObjectID)
			setDefault(props, "updatedBy", DefaultObjectID)
			return nil
		},
	})
}

// --- role definitions ------------------------------------------------------

// handleRoleDefinitions serves the built-in role definitions, which are not
// stored resources: they exist in every subscription and nobody creates them.
//
// Clients reach them two ways. azurerm_role_assignment with
// role_definition_name filters the list by name to find the GUID; anything
// holding a role_definition_id reads it back by ID.
func (s *Server) handleRoleDefinitions(w http.ResponseWriter, r *http.Request, t target) string {
	if r.Method != http.MethodGet {
		writeError(w, 405, "MethodNotAllowed",
			"Nimbus serves the built-in role definitions read-only; custom roles are not emulated.")
		return "custom role definition attempted"
	}

	if t.Kind == "resource" {
		role := roleByGUID(t.Name)
		if role == nil {
			writeError(w, 404, "RoleDefinitionDoesNotExist",
				"The role definition '%s' does not exist. Nimbus serves Azure's built-in roles only.", t.Name)
			return "unknown role definition"
		}
		writeJSON(w, 200, roleDefinitionJSON(*role, strings.TrimSuffix(t.ID, "/"+t.Name)))
		return ""
	}

	scope := t.ID + "/providers/" + typeRoleDefinition
	if strings.HasSuffix(strings.ToLower(t.ID), strings.ToLower(typeRoleDefinition)) {
		scope = t.ID
	}
	wantName := roleNameFilter(r.URL.Query().Get("$filter"))
	out := []any{}
	for _, role := range builtInRoles {
		if wantName != "" && !eq(role.Name, wantName) {
			continue
		}
		out = append(out, roleDefinitionJSON(role, scope))
	}
	writeJSON(w, 200, map[string]any{"value": out})
	if wantName != "" && len(out) == 0 {
		// Visible in the feed: an empty answer here is why a client reports it
		// cannot find a role, and the role may simply not be emulated yet.
		return "no built-in role named " + wantName
	}
	return ""
}

// roleNameFilter pulls the name out of an OData filter.
//
// Clients send `roleName eq 'Contributor'`, sometimes joined with other terms
// such as `atScopeAndBelow()`. Anything else is treated as no filter, which
// returns everything -- over-reporting is recoverable, inventing a match is
// not.
func roleNameFilter(filter string) string {
	low := strings.ToLower(filter)
	i := strings.Index(low, "rolename eq ")
	if i < 0 {
		return ""
	}
	rest := filter[i+len("rolename eq "):]
	rest = strings.TrimSpace(rest)
	if len(rest) == 0 || (rest[0] != '\'' && rest[0] != '"') {
		return ""
	}
	quote := rest[0]
	end := strings.IndexByte(rest[1:], quote)
	if end < 0 {
		return ""
	}
	return rest[1 : 1+end]
}

func roleByGUID(guid string) *builtInRole {
	for i := range builtInRoles {
		if eq(builtInRoles[i].GUID, guid) {
			return &builtInRoles[i]
		}
	}
	return nil
}

func roleDefinitionJSON(role builtInRole, scope string) map[string]any {
	actions := role.Actions
	if actions == nil {
		actions = []string{}
	}
	dataActions := role.DataActions
	if dataActions == nil {
		dataActions = []string{}
	}
	// The SERVED definition has to agree with what is ENFORCED. A client
	// that reads a role's permissions here and then has a request refused
	// on a different basis has no way to work out why -- the same family
	// of bug as a value that differs between reads.
	notActions := notActionsFor(role.GUID)
	if notActions == nil {
		notActions = []string{}
	}
	notDataActions := notDataActionsFor(role.GUID)
	if notDataActions == nil {
		notDataActions = []string{}
	}
	return map[string]any{
		"id":   scope + "/" + role.GUID,
		"name": role.GUID,
		"type": typeRoleDefinition,
		"properties": map[string]any{
			"roleName":    role.Name,
			"description": role.Description,
			// "type" here, confusingly, is the role's KIND, not the ARM type:
			// BuiltInRole or CustomRole.
			"type":             "BuiltInRole",
			"assignableScopes": []string{"/"},
			"permissions": []any{map[string]any{
				"actions":        actions,
				"notActions":     notActions,
				"dataActions":    dataActions,
				"notDataActions": notDataActions,
			}},
		},
	}
}
