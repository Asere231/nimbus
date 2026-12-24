package gcp

// --- the role catalogue ---------------------------------------------------

// gcpRole is a curated role: what it grants, and what it takes back.
type gcpRole struct {
	Permissions []string
	Excluded    []string
}

// gcpRoles is the catalogue. WHICH roles are here is a curation -- the three
// basic ones and those an example or a real configuration was seen to use --
// and **any role not here REFUSES, naming itself**, the same choice as an
// unknown AWS managed policy or Azure role definition.
//
// What each grants is Google's own list, from the per-permission tables at
// docs.cloud.google.com/iam/docs/roles-permissions/{service} (read 2026-12-12),
// for every collection Nimbus serves. testdata/iam_checked.json holds Google's
// answer for each permission Nimbus asks for, and authz_checked_test.go fails
// when a role here answers differently. A role's permissions on services
// Nimbus does not have are left out.
//
// `{get,list}` is shorthand for one entry each; see expandBraces. `.*` is used
// only where Google's list has every permission the collection has.
var gcpRoles = map[string]gcpRole{
	// Owner is everything but what Google's lists give to no basic role.
	//
	// All three basic roles DIVERGE on Cloud Storage. Google's tables give
	// Owner, Editor and Viewer no access to a bucket's contents: a new bucket
	// grants it to them, through the convenience values projectOwner,
	// projectEditor and projectViewer, and that grant can be taken back
	// (defaultBucketPolicy).
	"roles/owner": {
		Permissions: []string{"*"},
		Excluded:    append(basicRoleExclusions[:len(basicRoleExclusions):len(basicRoleExclusions)], bucketsOwn...),
	},

	// Editor is everything except handing out access, inside a cluster as
	// well: it cannot change RBAC objects, approve a certificate or act as
	// somebody else there.
	"roles/editor": {
		Permissions: []string{"*"},
		Excluded: append([]string{
			"*.setIamPolicy",
			"*.createTagBinding",
			"*.deleteTagBinding",
			"iam.roles.create",
			"iam.roles.update",
			"container.certificateSigningRequests.approve",
			"container.clusterRoleBindings.{create,delete,update}",
			"container.clusterRoles.{bind,create,delete,escalate,update}",
			"container.clusters.impersonate",
			"container.localSubjectAccessReviews.create",
			"container.roleBindings.{create,delete,update}",
			"container.roles.{bind,create,delete,escalate,update}",
			"container.serviceAccounts.createToken",
			"container.subjectAccessReviews.create",
			"cloudkms.cryptoKeyVersions.{destroy,managePqcSign,manageRawAesCbcKeys,manageRawAesCtrKeys,manageRawPKCS1Keys,restore,viewPublicKey}",
			"cloudkms.cryptoKeyVersions.useTo*",
			"cloudkms.locations.optOutKeyDeletionMsa",
			"iam.googleapis.com/workloadIdentityPoolProviders.{create,delete,undelete,update}",
			"iam.googleapis.com/workloadIdentityPools.{create,delete,undelete,update}",
			"iam.serviceAccounts.undelete",
			"pubsub.snapshots.getIamPolicy",
			"pubsub.subscriptions.getIamPolicy",
			"pubsub.topics.getIamPolicy",
			"resourcemanager.projects.delete",
			"storage.buckets.{enableObjectRetention,getObjectInsights,restore}",
		}, append(basicRoleExclusions[:len(basicRoleExclusions):len(basicRoleExclusions)], bucketsOwn...)...),
	},

	// Read-only everywhere, and NOT a cluster's secrets, which an in-cluster
	// request turns into `container.secrets.get`. It may not read who has
	// access to a topic, either. The get<X> and create permissions are named
	// one by one, because Google gives Viewer some and not others:
	// container.deployments.getScale is one it does not have.
	"roles/viewer": {
		Permissions: []string{
			"*.get",
			"*.list",
			"*.getIamPolicy",
			"*.testIamPermissions",
			"container.*.getStatus",
			"compute.images.getFromFamily",
			"container.pods.getLogs",
			"container.replicaSets.getScale",
			"container.replicationControllers.getScale",
			"container.selfSubjectAccessReviews.create",
			"container.selfSubjectRulesReviews.create",
			"container.statefulSets.getScale",
			"container.tokenReviews.create",
		},
		Excluded: append([]string{
			"container.secrets.{get,list}",
			"pubsub.snapshots.getIamPolicy",
			"pubsub.subscriptions.getIamPolicy",
			"pubsub.topics.getIamPolicy",
		}, bucketsOwn...),
	},

	"roles/storage.admin": {
		Permissions: []string{
			"storage.*",
			"resourcemanager.projects.{get,list}",
		},
	},
	"roles/storage.objectAdmin": {
		Permissions: []string{
			"resourcemanager.projects.{get,list}",
			"storage.managedFolders.{create,delete,get,list,update}",
			"storage.objects.*",
		},
	},
	"roles/storage.objectViewer": {
		Permissions: []string{
			"resourcemanager.projects.{get,list}",
			"storage.managedFolders.{get,list}",
			"storage.objects.{get,list}",
		},
	},
	"roles/storage.objectCreator": {
		Permissions: []string{
			"resourcemanager.projects.{get,list}",
			"storage.managedFolders.create",
			"storage.objects.{create,createContext}",
		},
	},

	"roles/compute.admin": {
		Permissions: []string{
			"compute.*",
			"resourcemanager.projects.{get,list}",
			"serviceusage.services.{get,list,listApis,listDependentServices}",
		},
	},
	// networkAdmin manages networks, reads firewalls and cannot change them,
	// and CAN set a subnetwork's IAM policy, which is how a shared network is
	// handed out.
	"roles/compute.networkAdmin": {
		Permissions: []string{
			"compute.addresses.*",
			"compute.disks.{listEffectiveTags,listTagBindings}",
			"compute.firewalls.{get,list,listEffectiveTags,listTagBindings}",
			"compute.globalOperations.{get,list}",
			"compute.images.{listEffectiveTags,listTagBindings}",
			"compute.instanceGroupManagers.{get,list,listEffectiveTags,listTagBindings,update,use}",
			"compute.instanceGroups.{get,list,listEffectiveTags,listTagBindings,update,use}",
			"compute.instances.{get,getGuestAttributes,getScreenshot,getSerialPortOutput,list,listEffectiveTags,listReferrers,listTagBindings,updateSecurity,use,useReadOnly}",
			"compute.machineTypes.*",
			"compute.networks.*",
			"compute.projects.get",
			"compute.regionOperations.{get,list}",
			"compute.regions.*",
			"compute.routers.*",
			"compute.routes.*",
			"compute.snapshots.{listEffectiveTags,listTagBindings}",
			"compute.subnetworks.*",
			"compute.zoneOperations.{get,list}",
			"compute.zones.*",
			"resourcemanager.projects.{get,list}",
			"serviceusage.services.{get,list,listApis,listDependentServices}",
		},
		Excluded: []string{
			"compute.networks.setIamPolicy", // no such permission; the explainer asks
		},
	},
	"roles/compute.viewer": {
		Permissions: []string{
			"compute.addresses.{get,list,listEffectiveTags,listTagBindings}",
			"compute.diskTypes.*",
			"compute.disks.{get,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"compute.firewalls.{get,list,listEffectiveTags,listTagBindings}",
			"compute.globalOperations.{get,getIamPolicy,list}",
			"compute.images.{get,getFromFamily,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"compute.instanceGroupManagers.{get,list,listEffectiveTags,listTagBindings}",
			"compute.instanceGroups.{get,list,listEffectiveTags,listTagBindings}",
			"compute.instances.{get,getEffectiveFirewalls,getGuestAttributes,getIamPolicy,getScreenshot,getSerialPortOutput,getShieldedInstanceIdentity,getShieldedVmIdentity,getVmExtensionState,list,listEffectiveTags,listReferrers,listTagBindings,listVmExtensionStates,troubleshoot}",
			"compute.machineTypes.*",
			"compute.networks.{get,getEffectiveFirewalls,getRegionEffectiveFirewalls,list,listEffectiveTags,listPeeringRoutes,listTagBindings}",
			"compute.projects.get",
			"compute.regionOperations.{get,getIamPolicy,list}",
			"compute.regions.*",
			"compute.routers.{get,getRoutePolicy,list,listBgpRoutes,listEffectiveTags,listRoutePolicies,listTagBindings}",
			"compute.routes.{get,list,listEffectiveTags,listTagBindings}",
			"compute.snapshots.{get,getEffectiveRecycleBinRule,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"compute.subnetworks.{get,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"compute.zoneOperations.{get,getIamPolicy,list}",
			"compute.zones.*",
			"resourcemanager.projects.{get,list}",
			"serviceusage.services.{get,list,listApis,listDependentServices}",
		},
	},

	// Compute Instance Admin (v1), the role real configurations use to
	// manage instances -- and the reason this entry exists at all: it was
	// not bundled, so under --enforce-iam it was refused with "Nimbus does
	// not bundle the role", and of the compute roles that WERE bundled only
	// `compute.admin` (which is `compute.*`) could work an instance, so
	// there was no narrower role to demonstrate an instance permission
	// with.
	//
	// Google's own description (docs.cloud.google.com/compute/docs/access/iam,
	// read 2026-12-10):
	//
	//	"Full control of Compute Engine instances, instance groups, disks,
	//	snapshots, and images. Read access to all Compute Engine networking
	//	resources. If you grant a user this role only at an instance level,
	//	then that user cannot create new instances."
	//
	// The last sentence of the description is NOT modelled: Nimbus
	// evaluates a binding's scope but has no notion of "granted at an
	// instance level means no create", so a caller holding this role on
	// one instance may still create instances here. Stated rather than
	// quietly diverging.
	//
	// `roles/compute.instanceAdmin` (beta) is a different role on the same
	// page and is deliberately NOT bundled: how it differs from v1 could
	// not be verified, and a role the catalogue does not hold refuses and
	// names itself, which is the honest answer.
	"roles/compute.instanceAdmin.v1": {
		Permissions: []string{
			"compute.addresses.{createInternal,deleteInternal,get,list,listEffectiveTags,listTagBindings,use,useInternal}",
			"compute.diskTypes.*",
			"compute.disks.*",
			"compute.firewalls.{get,list,listEffectiveTags,listTagBindings}",
			"compute.globalOperations.{get,list}",
			"compute.images.*",
			"compute.instanceGroupManagers.*",
			"compute.instanceGroups.*",
			"compute.instances.*",
			"compute.machineTypes.*",
			"compute.networks.{get,list,listEffectiveTags,listTagBindings,use,useExternalIp}",
			"compute.projects.{get,setCommonInstanceMetadata}",
			"compute.regionOperations.{get,list}",
			"compute.regions.*",
			"compute.routers.{get,getRoutePolicy,list,listBgpRoutes,listEffectiveTags,listRoutePolicies,listTagBindings}",
			"compute.routes.{get,list,listEffectiveTags,listTagBindings}",
			"compute.snapshots.*",
			"compute.subnetworks.{get,list,listEffectiveTags,listTagBindings,use,useExternalIp}",
			"compute.zoneOperations.{get,list}",
			"compute.zones.*",
			"resourcemanager.projects.{get,list}",
			"serviceusage.services.{get,list,listApis,listDependentServices}",
		},
	},

	"roles/pubsub.admin": {
		Permissions: []string{
			"pubsub.*",
			"resourcemanager.projects.get",
			"serviceusage.services.{get,list,listApis,listDependentServices}",
		},
	},
	"roles/pubsub.publisher": {
		Permissions: []string{
			"pubsub.topics.publish",
		},
	},

	// The container roles also decide what a member may do INSIDE a
	// cluster (gke_access.go).
	"roles/container.admin": {
		Permissions: []string{
			"container.*",
			"resourcemanager.projects.{get,list}",
		},
	},
	// Read-only everywhere, and NOT secrets: Google's viewer has no
	// container.secrets.* at all, so the catalogue's old `*.get`/`*.list`
	// let a viewer read every secret in the cluster. No exec, attach,
	// port-forward or logs either -- those are their own permissions.
	"roles/container.viewer": {
		Permissions: []string{
			"container.*.get",
			"container.*.list",
			"container.*.getStatus",
			"container.*.getScale",
			"container.clusters.connect",
			"container.tokenReviews.create",
			"resourcemanager.projects.{get,list}",
		},
		Excluded: []string{
			"container.localSubjectAccessReviews.list",
			"container.secrets.{get,list}",
			"container.selfSubjectAccessReviews.list",
			"container.subjectAccessReviews.list",
			"container.volumeSnapshots.getStatus",
		},
	},
	// Reaches the cluster and nothing in it: in-cluster access comes from
	// RBAC, which is how a team is given one namespace.
	"roles/container.clusterViewer": {
		Permissions: []string{
			"container.clusters.{connect,get,list}",
			"resourcemanager.projects.{get,list}",
		},
	},
	// Full access to the workloads in a cluster, secrets included, and
	// none to the cluster itself or to the RBAC objects that would let it
	// grant itself more: Google lists those, and admission webhooks,
	// pod security policies and controller revisions, as read-only.
	"roles/container.developer": {
		Permissions: []string{
			"container.*",
			"resourcemanager.projects.{get,list}",
		},
		Excluded: []string{
			"container.clusters.setIamPolicy", // nor this
			"container.nodePools.*",
			"container.certificateSigningRequests.{approve,getStatus}",
			"container.clusterRoleBindings.{create,delete,update}",
			"container.clusterRoles.{bind,create,delete,escalate,update}",
			"container.clusters.{create,createTagBinding,delete,deleteTagBinding,getCredentials,impersonate,listEffectiveTags,listTagBindings,update}",
			"container.controllerRevisions.{create,delete,update}",
			"container.mutatingWebhookConfigurations.{create,delete,update}",
			"container.operations.*",
			"container.podSecurityPolicies.{create,delete,update,use}",
			"container.roleBindings.{create,delete,update}",
			"container.roles.{bind,create,delete,escalate,update}",
			"container.validatingWebhookConfigurations.{create,delete,update}",
		},
	},

	// serviceAccountAdmin MANAGES accounts and does not ACT as them.
	// Google's published list (docs.cloud.google.com/iam/docs/
	// roles-permissions/iam, read 2026-12-04) has 20 entries and none of
	// the six excluded here, which are what impersonation is made of.
	// The bare wildcard granted them
	// all, so a role that may create an account could also become any
	// account; caught by a test against the published list.
	"roles/iam.serviceAccountAdmin": {
		Permissions: []string{
			"iam.serviceAccounts.{create,createTagBinding,delete,deleteTagBinding,disable,enable,get,getIamPolicy,list,listEffectiveTags,listTagBindings,setIamPolicy,undelete,update}",
			"resourcemanager.projects.{get,list}",
		},
	},
	// KEYS are a separate permission family from the accounts that hold
	// them -- `iam.serviceAccountKeys.*`, not `iam.serviceAccounts.*` --
	// so serviceAccountAdmin above grants no key operation, which is what
	// real GCP does too: handing out a key is handing out a credential,
	// and it is deliberately a different grant from managing the account.
	// Added in Milestone 26, when keys became a real surface.
	"roles/iam.serviceAccountKeyAdmin": {
		Permissions: []string{
			"iam.serviceAccountKeys.*",
			"iam.serviceAccounts.{get,list}",
			"resourcemanager.projects.{get,list}",
		},
	},
	"roles/run.admin": {
		Permissions: []string{
			"run.*",
			"resourcemanager.projects.{get,list}",
		},
	},
	"roles/run.viewer": {
		Permissions: []string{
			"resourcemanager.projects.{get,list}",
			"run.configurations.*",
			"run.executions.{get,list}",
			"run.jobs.{get,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"run.locations.list",
			"run.operations.{get,list}",
			"run.revisions.{get,list}",
			"run.routes.{get,list}",
			"run.services.{get,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"run.tasks.{get,list}",
		},
	},
	// Cloud Functions' permissions are spelled `cloudfunctions.*`, which is
	// what apiFor already calls the service -- so the classifier derives
	// them with no table entry. These are the roles that grant them,
	// transcribed from Google's published lists rather than recalled.
	"roles/cloudfunctions.admin": {
		Permissions: []string{
			"cloudfunctions.*",
			"cloudbuild.builds.{get,list}",
			"resourcemanager.projects.{get,getIamPolicy,list}",
			"run.configurations.*",
			"run.executions.*",
			"run.jobs.*",
			"run.locations.*",
			"run.operations.*",
			"run.revisions.*",
			"run.routes.*",
			"run.services.*",
			"run.tasks.*",
			"serviceusage.services.{get,list,listApis}",
		},
	},
	// Developer DEPLOYS and does not hand out access.
	"roles/cloudfunctions.developer": {
		Permissions: []string{
			"cloudbuild.builds.{get,list}",
			"cloudfunctions.functions.{call,create,delete,generationUpgrade,get,invoke,list,sourceCodeGet,sourceCodeSet,update}",
			"cloudfunctions.locations.list",
			"resourcemanager.projects.{get,list}",
			"run.configurations.*",
			"run.executions.*",
			"run.jobs.{create,delete,get,getIamPolicy,list,listEffectiveTags,listTagBindings,run,runWithOverrides,sshRead,sshRoot,update}",
			"run.locations.*",
			"run.operations.*",
			"run.revisions.*",
			"run.routes.*",
			"run.services.{create,delete,get,getIamPolicy,list,listEffectiveTags,listTagBindings,sshRead,sshRoot,update}",
			"run.tasks.*",
			"serviceusage.services.{get,list,listApis}",
		},
	},
	// Viewer DOES read the policy. locations.list is not decoration:
	// `gcloud functions list` reads it before listing anything.
	"roles/cloudfunctions.viewer": {
		Permissions: []string{
			"cloudbuild.builds.{get,list}",
			"cloudfunctions.functions.{get,getIamPolicy,list}",
			"cloudfunctions.locations.list",
			"resourcemanager.projects.{get,list}",
			"run.configurations.*",
			"run.executions.{get,list}",
			"run.jobs.{get,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"run.locations.list",
			"run.operations.{get,list}",
			"run.revisions.{get,list}",
			"run.routes.{get,list}",
			"run.services.{get,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"run.tasks.{get,list}",
			"serviceusage.services.{get,list,listApis}",
		},
	},

	// Added 2026-12-24 from the same pages, each role's own row, kept to the
	// services Nimbus has.
	"roles/run.invoker": {
		Permissions: []string{
			"run.instances.invoke",
			"run.jobs.run",
			"run.routes.invoke",
		},
	},
	"roles/run.developer": {
		Permissions: []string{
			"resourcemanager.projects.{get,list}",
			"run.configurations.*",
			"run.executions.*",
			"run.instances.{create,delete,get,getIamPolicy,invoke,list,sshRead,sshRoot,start,stop,update}",
			"run.jobs.{create,delete,get,getIamPolicy,list,listEffectiveTags,listTagBindings,run,runWithOverrides,sshRead,sshRoot,update}",
			"run.locations.*",
			"run.operations.*",
			"run.prompts.get",
			"run.revisions.*",
			"run.routes.*",
			"run.services.{create,delete,get,getIamPolicy,list,listEffectiveTags,listTagBindings,sshRead,sshRoot,update}",
			"run.tasks.*",
			"run.workerpools.{create,delete,get,getIamPolicy,list,sshRead,sshRoot,update}",
		},
	},
	"roles/run.jobsExecutor": {
		Permissions: []string{
			"run.executions.cancel",
			"run.jobs.run",
		},
	},
	"roles/run.jobsExecutorWithOverrides": {
		Permissions: []string{
			"run.executions.cancel",
			"run.jobs.{run,runWithOverrides}",
		},
	},
	"roles/run.servicesInvoker": {
		Permissions: []string{
			"run.routes.invoke",
		},
	},
	"roles/iam.serviceAccountUser": {
		Permissions: []string{
			"iam.serviceAccounts.{actAs,get,list}",
			"resourcemanager.projects.{get,list}",
		},
	},
	"roles/iam.serviceAccountTokenCreator": {
		Permissions: []string{
			"iam.serviceAccounts.{get,getAccessToken,getOpenIdToken,implicitDelegation,list,signBlob,signJwt}",
			"resourcemanager.projects.{get,list}",
		},
	},
	"roles/iam.serviceAccountOpenIdTokenCreator": {
		Permissions: []string{
			"iam.serviceAccounts.getOpenIdToken",
		},
	},
	"roles/iam.workloadIdentityUser": {
		Permissions: []string{
			"iam.serviceAccounts.{get,getAccessToken,getOpenIdToken,list}",
		},
	},
	"roles/iam.workloadIdentityPoolAdmin": {
		Permissions: []string{
			"iam.googleapis.com/workloadIdentityPoolManagedIdentities.{create,delete,get,getAttestationRules,list,setAttestationRules,undelete,update}",
			"iam.googleapis.com/workloadIdentityPoolNamespaces.{create,delete,get,list,undelete,update}",
			"iam.googleapis.com/workloadIdentityPoolProviderKeys.{create,delete,get,list,undelete}",
			"iam.googleapis.com/workloadIdentityPoolProviders.{create,delete,get,list,undelete,update}",
			"iam.googleapis.com/workloadIdentityPools.{create,delete,get,getAttestationRules,getIamPolicy,list,setAttestationRules,setIamPolicy,undelete,update}",
			"iam.workloadIdentityPoolManagedIdentities.*",
			"iam.workloadIdentityPoolNamespaces.*",
			"iam.workloadIdentityPoolProviderKeys.*",
			"iam.workloadIdentityPoolProviders.*",
			"iam.workloadIdentityPools.*",
			"resourcemanager.projects.{get,list}",
		},
	},
	"roles/iam.workloadIdentityPoolViewer": {
		Permissions: []string{
			"iam.googleapis.com/workloadIdentityPoolManagedIdentities.{get,getAttestationRules,list}",
			"iam.googleapis.com/workloadIdentityPoolNamespaces.{get,list}",
			"iam.googleapis.com/workloadIdentityPoolProviderKeys.{get,list}",
			"iam.googleapis.com/workloadIdentityPoolProviders.{get,list}",
			"iam.googleapis.com/workloadIdentityPools.{get,getAttestationRules,getIamPolicy,list}",
			"resourcemanager.projects.{get,list}",
		},
	},
	"roles/pubsub.subscriber": {
		Permissions: []string{
			"pubsub.snapshots.seek",
			"pubsub.subscriptions.consume",
			"pubsub.topics.attachSubscription",
		},
	},
	"roles/pubsub.editor": {
		Permissions: []string{
			"cloudkms.keyHandles.*",
			"cloudkms.operations.get",
			"cloudkms.projects.showEffectiveAutokeyConfig",
			"pubsub.messageTransforms.validate",
			"pubsub.schemas.{attach,commit,create,delete,get,getIamPolicy,list,listRevisions,rollback,validate}",
			"pubsub.snapshots.{create,createTagBinding,delete,deleteTagBinding,get,list,listEffectiveTags,listTagBindings,seek,update}",
			"pubsub.subscriptions.{consume,create,createTagBinding,delete,deleteTagBinding,get,list,listEffectiveTags,listTagBindings,update}",
			"pubsub.topics.{attachSubscription,create,createTagBinding,delete,deleteTagBinding,detachSubscription,get,list,listEffectiveTags,listTagBindings,publish,update,updateTag}",
			"resourcemanager.projects.get",
			"serviceusage.services.{get,list,listApis,listDependentServices}",
		},
	},
	"roles/pubsub.viewer": {
		Permissions: []string{
			"pubsub.messageTransforms.validate",
			"pubsub.schemas.{get,list,listRevisions,validate}",
			"pubsub.snapshots.{get,list,listEffectiveTags,listTagBindings}",
			"pubsub.subscriptions.{get,list,listEffectiveTags,listTagBindings}",
			"pubsub.topics.{get,list,listEffectiveTags,listTagBindings}",
			"resourcemanager.projects.get",
			"serviceusage.services.{get,list,listApis,listDependentServices}",
		},
	},
	"roles/cloudkms.admin": {
		Permissions: []string{
			"cloudkms.autokeyConfigs.*",
			"cloudkms.cryptoKeyVersions.{create,delete,destroy,get,list,restore,trustedImportExport,update,useToDecryptViaDelegation,useToEncryptViaDelegation}",
			"cloudkms.cryptoKeys.*",
			"cloudkms.ekmConfigs.*",
			"cloudkms.ekmConnections.*",
			"cloudkms.folders.showEffectiveAutokeyConfig",
			"cloudkms.importJobs.*",
			"cloudkms.kajPolicyConfigs.*",
			"cloudkms.keyHandles.*",
			"cloudkms.keyRings.*",
			"cloudkms.locations.*",
			"cloudkms.operations.get",
			"cloudkms.projects.*",
			"cloudkms.protectedResources.search",
			"cloudkms.retiredResources.*",
			"cloudkms.singleTenantHsmInstanceProposals.{delete,get,list}",
			"cloudkms.singleTenantHsmInstances.*",
			"resourcemanager.projects.get",
		},
	},
	"roles/cloudkms.cryptoKeyEncrypterDecrypter": {
		Permissions: []string{
			"cloudkms.cryptoKeyVersions.{useToDecrypt,useToEncrypt}",
			"cloudkms.locations.{get,list}",
			"resourcemanager.projects.get",
		},
	},
	"roles/cloudkms.cryptoKeyEncrypter": {
		Permissions: []string{
			"cloudkms.cryptoKeyVersions.useToEncrypt",
			"cloudkms.locations.{get,list}",
			"resourcemanager.projects.get",
		},
	},
	"roles/cloudkms.cryptoKeyDecrypter": {
		Permissions: []string{
			"cloudkms.cryptoKeyVersions.useToDecrypt",
			"cloudkms.locations.{get,list}",
			"resourcemanager.projects.get",
		},
	},
	"roles/cloudkms.viewer": {
		Permissions: []string{
			"cloudkms.autokeyConfigs.get",
			"cloudkms.cryptoKeyVersions.{get,list}",
			"cloudkms.cryptoKeys.{get,getIamPolicy,list}",
			"cloudkms.ekmConfigs.{get,getIamPolicy}",
			"cloudkms.ekmConnections.{get,getIamPolicy,list,verifyConnectivity}",
			"cloudkms.folders.showEffectiveAutokeyConfig",
			"cloudkms.importJobs.{get,getIamPolicy,list}",
			"cloudkms.kajPolicyConfigs.get",
			"cloudkms.keyHandles.{get,list}",
			"cloudkms.keyRings.{get,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"cloudkms.locations.{generateRandomBytes,get,list}",
			"cloudkms.operations.get",
			"cloudkms.projects.*",
			"cloudkms.protectableResources.list",
			"cloudkms.protectedResources.search",
			"cloudkms.retiredResources.*",
			"cloudkms.singleTenantHsmInstanceProposals.{get,list}",
			"cloudkms.singleTenantHsmInstances.{get,list}",
			"resourcemanager.projects.get",
		},
	},
	"roles/storage.objectUser": {
		Permissions: []string{
			"resourcemanager.projects.{get,list}",
			"storage.folders.*",
			"storage.managedFolders.{create,delete,get,list,update}",
			"storage.multipartUploads.*",
			"storage.objects.{create,createContext,delete,deleteContext,get,list,move,restore,update,updateContext}",
		},
	},
	"roles/storage.legacyBucketReader": {
		Permissions: []string{
			"storage.buckets.get",
			"storage.folders.{get,list}",
			"storage.managedFolders.{get,list}",
			"storage.multipartUploads.list",
			"storage.objects.list",
		},
	},
	"roles/storage.legacyBucketWriter": {
		Permissions: []string{
			"storage.buckets.get",
			"storage.folders.*",
			"storage.managedFolders.{create,delete,get,list,update}",
			"storage.multipartUploads.*",
			"storage.objects.{create,createContext,delete,list,restore,setRetention}",
		},
	},
	"roles/storage.legacyBucketOwner": {
		Permissions: []string{
			"storage.anywhereCaches.*",
			"storage.bucketOperations.*",
			"storage.buckets.{createTagBinding,deleteTagBinding,enableObjectRetention,get,getIamPolicy,getIpFilter,listEffectiveTags,listTagBindings,relocate,restore,setIamPolicy,setIpFilter,update}",
			"storage.folders.*",
			"storage.managedFolders.*",
			"storage.multipartUploads.*",
			"storage.objects.{create,createContext,delete,deleteContext,list,restore,setRetention,updateContext}",
		},
	},
	"roles/storage.legacyObjectReader": {
		Permissions: []string{
			"storage.objects.get",
		},
	},
	"roles/storage.legacyObjectOwner": {
		Permissions: []string{
			"storage.objects.{createContext,deleteContext,get,getIamPolicy,overrideUnlockedRetention,setIamPolicy,setRetention,update,updateContext}",
		},
	},
	"roles/storage.bucketViewer": {
		Permissions: []string{
			"storage.buckets.{get,list}",
		},
	},
	"roles/cloudfunctions.invoker": {
		Permissions: []string{
			"cloudfunctions.functions.invoke",
		},
	},
	"roles/resourcemanager.projectIamAdmin": {
		Permissions: []string{
			"iam.policybindings.*",
			"resourcemanager.projects.{createPolicyBinding,deletePolicyBinding,get,getIamPolicy,searchPolicyBindings,setIamPolicy,updatePolicyBinding}",
		},
	},
}

// basicRoleExclusions are the permissions the "*" of Owner and Editor would
// grant and Google's published lists give to neither (read 2026-12-04).
// bucketsOwn is what the basic roles do not hold on Cloud Storage: a bucket's
// own policy grants it, to the project's team unless somebody took it back.
var bucketsOwn = []string{
	"storage.anywhereCaches.*", "storage.bucketOperations.*", "storage.managedFolders.*", "storage.multipartUploads.*", "storage.objects.*",
	"storage.buckets.{get,getIamPolicy,getIpFilter,relocate,setIamPolicy,setIpFilter,update}",
}

var basicRoleExclusions = []string{
	"iam.serviceAccounts.getAccessToken", "iam.serviceAccounts.getOpenIdToken",
	"iam.serviceAccounts.signJwt", "iam.serviceAccounts.signBlob",
	"iam.serviceAccounts.implicitDelegation",
	"storage.objects.delete", "resourcemanager.projects.create",
}
