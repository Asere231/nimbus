package azure

import (
	"net/http"
	"strings"
	"time"
)

// Role-based access control: the assignments, and the built-in roles.
//
// Both round-trip as they would against Azure, and with --enforce-iam they
// decide (authz.go, authz_data.go).
const (
	typeRoleAssignment = "Microsoft.Authorization/roleAssignments"
	typeRoleDefinition = "Microsoft.Authorization/roleDefinitions"
)

// builtInRole is one of Azure's built-in role definitions.
//
// The GUIDs are the real ones, taken from Microsoft's built-in roles
// reference: they end up in Terraform state and inside role assignments, so a
// made-up GUID would make Nimbus state and Azure state disagree in a way
// nobody would notice until a config was pointed at the real thing.
//
// Every entry below is Microsoft's JSON block for that role, word for word
// (MicrosoftDocs/azure-docs, articles/role-based-access-control/
// built-in-roles, commit 56b41e87, read 2026-12-12), and
// testdata/iam_checked.json pins them. Which roles are here is the
// curation: one that is not refuses and names itself. One divergence, on
// Key Vault Crypto User and Key Vault Secrets User: Microsoft gives them no
// Actions at all, and Nimbus lets them read the vault they work in.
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

var builtInRoles = append(firstRoles, messagingRoles...)

var firstRoles = []builtInRole{
	{"8e3af657-a8ff-443c-a75c-2fe8c4bcb635", "Owner",
		"Grants full access to manage all resources, including the ability to assign roles in Azure RBAC.",
		[]string{"*"},
		nil},
	{"b24988ac-6180-42a0-ab88-20f7382dd24c", "Contributor",
		"Grants full access to manage all resources, but does not allow you to assign roles in Azure RBAC, manage assignments in Azure Blueprints, or share image galleries.",
		[]string{"*"},
		nil},
	{"acdd72a7-3385-48ef-bd42-f606fba81ae7", "Reader",
		"View all resources, but does not allow you to make any changes.",
		[]string{"*/read"},
		nil},
	{"18d7d88d-d35e-4fb5-a5c3-7773c20a72d9", "User Access Administrator",
		"Lets you manage user access to Azure resources.",
		[]string{"*/read", "Microsoft.Authorization/*", "Microsoft.Support/*"},
		nil},
	{"f58310d9-a9f6-439a-9e8d-f62e7b41a168", "Role Based Access Control Administrator",
		"Manage access to Azure resources by assigning roles using Azure RBAC. This role does not allow you to manage access using other ways, such as Azure Policy.",
		[]string{"Microsoft.Authorization/roleAssignments/write", "Microsoft.Authorization/roleAssignments/delete", "*/read", "Microsoft.Support/*"},
		nil},

	{"00482a5a-887f-4fb3-b363-3b7fe8e74483", "Key Vault Administrator",
		"Perform all data plane operations on a key vault and all objects in it, including certificates, keys, and secrets. Cannot manage key vault resources or manage role assignments. Only works for key vaults that use the 'Azure role-based access control' permission model.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/deployments/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Support/*",
			"Microsoft.KeyVault/checkNameAvailability/read",
			"Microsoft.KeyVault/deletedVaults/read",
			"Microsoft.KeyVault/locations/*/read",
			"Microsoft.KeyVault/vaults/*/read",
			"Microsoft.KeyVault/operations/read",
		},
		[]string{"Microsoft.KeyVault/vaults/*"}},
	{"b86a8fe4-44ce-4948-aee5-eccb2c155cd7", "Key Vault Secrets Officer",
		"Perform any action on the secrets of a key vault, except manage permissions. Only works for key vaults that use the 'Azure role-based access control' permission model.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/deployments/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Support/*",
			"Microsoft.KeyVault/checkNameAvailability/read",
			"Microsoft.KeyVault/deletedVaults/read",
			"Microsoft.KeyVault/locations/*/read",
			"Microsoft.KeyVault/vaults/*/read",
			"Microsoft.KeyVault/operations/read",
		},
		[]string{"Microsoft.KeyVault/vaults/secrets/*"}},
	// These two draw the distinction the whole data-action axis exists
	// for, so `readMetadata/action` is spelled out in both rather than
	// left to a `*/read` wildcard that cannot match it. Key Vault
	// Reader's own description -- Microsoft's wording, above -- says
	// metadata yes and values no, and without readMetadata the role
	// cannot even list a secret, which is not what it says it does.
	{"4633458b-17de-408a-b874-0445c86b69e6", "Key Vault Secrets User",
		"Read secret contents. Only works for key vaults that use the 'Azure role-based access control' permission model.",
		[]string{"Microsoft.KeyVault/*/read"},
		[]string{
			"Microsoft.KeyVault/vaults/secrets/getSecret/action",
			"Microsoft.KeyVault/vaults/secrets/readMetadata/action",
		}},
	// Event Grid's publishing role: no ARM writes, and the one data action
	// a Microsoft Entra publisher needs (eventgrid_entra.go).
	{"d5a91429-5739-47e2-a06b-3470a27159e7", "EventGrid Data Sender",
		"Allows send access to event grid events.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.EventGrid/topics/read",
			"Microsoft.EventGrid/domains/read",
			"Microsoft.EventGrid/partnerNamespaces/read",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.EventGrid/namespaces/read",
		},
		[]string{"Microsoft.EventGrid/events/send/action"}},
	{"21090545-7ca7-4776-b22c-e363652d74d2", "Key Vault Reader",
		"Read metadata of key vaults and its certificates, keys, and secrets. Cannot read sensitive values such as secret contents or key material. Only works for key vaults that use the 'Azure role-based access control' permission model.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Support/*",
			"Microsoft.KeyVault/checkNameAvailability/read",
			"Microsoft.KeyVault/deletedVaults/read",
			"Microsoft.KeyVault/locations/*/read",
			"Microsoft.KeyVault/vaults/*/read",
			"Microsoft.KeyVault/operations/read",
		},
		[]string{
			"Microsoft.KeyVault/vaults/*/read",
			"Microsoft.KeyVault/vaults/secrets/readMetadata/action",
		}},

	// The crypto and certificate roles, transcribed from Microsoft's
	// published definitions (learn.microsoft.com built-in-roles/security)
	// rather than recalled. The dataActions are exact, because those are the
	// axis that is enforced and the whole teaching point.
	//
	// Microsoft gives Crypto User and Secrets User NO Actions at all -- they
	// are data-plane-only roles -- and Nimbus lets both read the vault,
	// because azurerm reads it before it reaches the data plane. Recorded as
	// a divergence in testdata/iam_checked.json.
	{"14b46e9e-c2b7-41b4-b07b-48a6ebf60603", "Key Vault Crypto Officer",
		"Perform any action on the keys of a key vault, except manage permissions. Only works for key vaults that use the 'Azure role-based access control' permission model.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/deployments/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Support/*",
			"Microsoft.KeyVault/checkNameAvailability/read",
			"Microsoft.KeyVault/deletedVaults/read",
			"Microsoft.KeyVault/locations/*/read",
			"Microsoft.KeyVault/vaults/*/read",
			"Microsoft.KeyVault/operations/read",
		},
		[]string{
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
		"Perform cryptographic operations using keys. Only works for key vaults that use the 'Azure role-based access control' permission model.",
		[]string{"Microsoft.KeyVault/*/read"},
		[]string{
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
		"Perform any action on the certificates of a key vault, except manage permissions. Only works for key vaults that use the 'Azure role-based access control' permission model.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/deployments/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Support/*",
			"Microsoft.KeyVault/checkNameAvailability/read",
			"Microsoft.KeyVault/deletedVaults/read",
			"Microsoft.KeyVault/locations/*/read",
			"Microsoft.KeyVault/vaults/*/read",
			"Microsoft.KeyVault/operations/read",
		},
		[]string{
			"Microsoft.KeyVault/vaults/certificatecas/*",
			"Microsoft.KeyVault/vaults/certificates/*",
			"Microsoft.KeyVault/vaults/certificatecontacts/write",
		}},

	{"7f951dda-4ed3-4680-a7ca-43fe172d538d", "AcrPull",
		"acr pull",
		[]string{"Microsoft.ContainerRegistry/registries/pull/read"},
		nil},
	{"8311e382-0749-4cb8-b61a-304f252e45ec", "AcrPush",
		"acr push",
		[]string{
			"Microsoft.ContainerRegistry/registries/pull/read",
			"Microsoft.ContainerRegistry/registries/push/write",
		},
		nil},

	// The four Storage Blob roles are Microsoft's published definitions,
	// transcribed from the built-in roles reference rather than recalled.
	// Every one carries generateUserDelegationKey/action, which is what
	// lets its holder mint a user delegation key; Storage Blob Delegator
	// carries nothing else, so it can mint a key and read no blob.
	{"ba92f5b4-2d11-453d-a403-e96b0029c9fe", "Storage Blob Data Contributor",
		"Allows for read, write and delete access to Azure Storage blob containers and data",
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
		"Allows for read access to Azure Storage blob containers and data",
		[]string{
			"Microsoft.Storage/storageAccounts/blobServices/containers/read",
			"Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action",
		},
		[]string{
			"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read",
		}},
	{"b7e6dc6d-f1e8-4753-8033-0f276bb0955b", "Storage Blob Data Owner",
		"Allows for full access to Azure Storage blob containers and data, including assigning POSIX access control.",
		[]string{
			"Microsoft.Storage/storageAccounts/blobServices/containers/*",
			"Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action",
		},
		[]string{
			"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/*",
		}},
	{"db58b8e5-c6ad-4a2a-8342-4190687cbf4a", "Storage Blob Delegator",
		"Allows for generation of a user delegation key which can be used to sign SAS tokens",
		[]string{
			"Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action",
		},
		nil},
	{"974c5e8b-45b9-4653-ba55-5f855dd0fb88", "Storage Queue Data Contributor",
		"Allows for read, write, and delete access to Azure Storage queues and queue messages",
		[]string{
			"Microsoft.Storage/storageAccounts/queueServices/queues/delete",
			"Microsoft.Storage/storageAccounts/queueServices/queues/read",
			"Microsoft.Storage/storageAccounts/queueServices/queues/write",
		},
		[]string{
			"Microsoft.Storage/storageAccounts/queueServices/queues/messages/delete",
			"Microsoft.Storage/storageAccounts/queueServices/queues/messages/read",
			"Microsoft.Storage/storageAccounts/queueServices/queues/messages/write",
			"Microsoft.Storage/storageAccounts/queueServices/queues/messages/process/action",
		}},
	{"0a9a7e1f-b9d0-4cc4-a60d-0319b160aaa3", "Storage Table Data Contributor",
		"Allows for read, write and delete access to Azure Storage tables and entities",
		[]string{
			"Microsoft.Storage/storageAccounts/tableServices/tables/read",
			"Microsoft.Storage/storageAccounts/tableServices/tables/write",
			"Microsoft.Storage/storageAccounts/tableServices/tables/delete",
		},
		[]string{
			"Microsoft.Storage/storageAccounts/tableServices/tables/entities/read",
			"Microsoft.Storage/storageAccounts/tableServices/tables/entities/write",
			"Microsoft.Storage/storageAccounts/tableServices/tables/entities/delete",
			"Microsoft.Storage/storageAccounts/tableServices/tables/entities/add/action",
			"Microsoft.Storage/storageAccounts/tableServices/tables/entities/update/action",
		}},

	// The File roles. Only the two Privileged ones and the two Admin ones
	// carry the backup semantics REST asks for with a token; the SMB Share
	// roles are for a mounted share, so here they read and write nothing.
	{"69566ab7-960f-475b-8e7c-b3118f30c6bd", "Storage File Data Privileged Contributor",
		"Customer has read, write, delete and modify NTFS permission access on Azure Storage file shares.",
		nil,
		[]string{
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/read",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/write",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/delete",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/modifypermissions/action",
			"Microsoft.Storage/storageAccounts/fileServices/readFileBackupSemantics/action",
			"Microsoft.Storage/storageAccounts/fileServices/writeFileBackupSemantics/action",
		}},
	{"b8eda974-7b85-4f76-af95-65846b26df6d", "Storage File Data Privileged Reader",
		"Customer has read access on Azure Storage file shares.",
		nil,
		[]string{
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/read",
			"Microsoft.Storage/storageAccounts/fileServices/readFileBackupSemantics/action",
		}},
	{"bbf004e3-0e4b-4f86-ae4f-1f8fb47b357b", "Storage File Data SMB Admin",
		"Allows for admin access equivalent to storage account key for end users over SMB.",
		nil,
		[]string{
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/read",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/write",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/delete",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/modifypermissions/action",
			"Microsoft.Storage/storageAccounts/fileServices/readFileBackupSemantics/action",
			"Microsoft.Storage/storageAccounts/fileServices/writeFileBackupSemantics/action",
			"Microsoft.Storage/storageAccounts/fileServices/takeOwnership/action",
		}},
	{"a235d3ee-5935-4cfb-8cc5-a3303ad5995e", "Storage File Data SMB MI Admin",
		"Allows for admin-level access for managed identities on files/directories in Azure file shares.",
		nil,
		[]string{
			"Microsoft.Storage/storageAccounts/fileServices/readFileBackupSemantics/action",
			"Microsoft.Storage/storageAccounts/fileServices/writeFileBackupSemantics/action",
			"Microsoft.Storage/storageAccounts/fileServices/takeOwnership/action",
			"Microsoft.Storage/storageAccounts/fileServices/runAsBuiltInFileAdministrator/action",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/read",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/write",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/delete",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/modifypermissions/action",
		}},
	{"0c867c2a-1d8c-454a-a3db-ab2ea1bdc8bb", "Storage File Data SMB Share Contributor",
		"Allows for read, write, and delete access in Azure Storage file shares over SMB",
		nil,
		[]string{
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/read",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/write",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/delete",
		}},
	{"a7264617-510b-434b-a828-9731dc254ea7", "Storage File Data SMB Share Elevated Contributor",
		"Allows for read, write, delete and modify NTFS permission access in Azure Storage file shares over SMB",
		nil,
		[]string{
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/read",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/write",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/delete",
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/modifypermissions/action",
		}},
	{"aba4ae5f-2193-4029-9191-0cb91df5e314", "Storage File Data SMB Share Reader",
		"Allows for read access to Azure File Share over SMB",
		nil,
		[]string{
			"Microsoft.Storage/storageAccounts/fileServices/fileshares/files/read",
		}},
	{"5d9bac3f-34b2-432f-bde5-78aa8e73ce6b", "Storage File Data SMB Take Ownership",
		"Allows end user to assume ownership of a file/directory",
		nil,
		[]string{
			"Microsoft.Storage/storageAccounts/fileServices/takeOwnership/action",
		}},
	{"765a04e0-5de8-4bb2-9bf6-b2a30bc03e91", "Storage File Delegator",
		"Allows for generation of a user delegation key, which can then be used to create a shared access signature for a file or Azure file share that is signed with Entra ID credentials.",
		[]string{
			"Microsoft.Storage/storageAccounts/fileServices/generateUserDelegationKey/action",
		},
		nil},

	{"f1a07417-d97a-45cb-824c-7a7467783830", "Managed Identity Operator",
		"Read and Assign User Assigned Identity",
		[]string{
			"Microsoft.ManagedIdentity/userAssignedIdentities/*/read",
			"Microsoft.ManagedIdentity/userAssignedIdentities/*/assign/action",
			"Microsoft.Authorization/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Resources/deployments/*",
			"Microsoft.Support/*",
		},
		nil},
	{"e40ec5ca-96e0-45a2-b4ff-59039f2c2b59", "Managed Identity Contributor",
		"Create, Read, Update, and Delete User Assigned Identity",
		[]string{
			"Microsoft.ManagedIdentity/userAssignedIdentities/read",
			"Microsoft.ManagedIdentity/userAssignedIdentities/write",
			"Microsoft.ManagedIdentity/userAssignedIdentities/delete",
			"Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/read",
			"Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/write",
			"Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/delete",
			"Microsoft.ManagedIdentity/userAssignedIdentities/revokeTokens/action",
			"Microsoft.Authorization/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Resources/deployments/*",
			"Microsoft.Support/*",
		},
		nil},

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
		},
		nil},
	{"0ab0b1a8-8aac-4efd-b8c2-3ee1fb270be8", "Azure Kubernetes Service Cluster Admin Role",
		"List cluster admin credential action.",
		[]string{
			"Microsoft.ContainerService/managedClusters/listClusterAdminCredential/action",
			"Microsoft.ContainerService/managedClusters/accessProfiles/listCredential/action",
			"Microsoft.ContainerService/managedClusters/read",
			"Microsoft.ContainerService/managedClusters/runcommand/action",
		},
		nil},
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
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Network/*",
			"Microsoft.ResourceHealth/availabilityStatuses/read",
			"Microsoft.Resources/deployments/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Support/*",
		},
		nil},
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
		"Microsoft.Blueprint/blueprintAssignments/write",
		"Microsoft.Blueprint/blueprintAssignments/delete",
		"Microsoft.Compute/galleries/share/action",
		"Microsoft.Purview/consents/write",
		"Microsoft.Purview/consents/delete",
		"Microsoft.Resources/deploymentStacks/manageDenySetting/action",
		"Microsoft.Subscription/cancel/action",
		"Microsoft.Subscription/enable/action",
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
			if aerr := checkUnchanged(props, existing); aerr != nil {
				return aerr
			}
			if aerr := checkCondition(props); aerr != nil {
				return aerr
			}
			setDefault(props, "principalType", defaultPrincipalType)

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
