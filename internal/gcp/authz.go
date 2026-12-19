package gcp

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/authz"
)

// GCP IAM, evaluated.
//
// The third policy language on `internal/authz`, and the one that settles
// whether that core was really cloud-neutral: it has needed no change for
// any of them.
//
// GCP's model is the simplest of the three on paper -- a policy is a list
// of bindings, each a role and the members holding it, and a role is a set
// of permissions. What it shares with Azure, and does NOT share with AWS,
// is that a binding is a pure GRANT: there is no Deny, and no statement
// ordering to resolve. So, as with an Azure role assignment, a binding
// compiles to ONE rule answering "does this grant this permission", and
// the engine's deny-wins ordering simply never fires.
//
// Two things about scope:
//
//   - A binding in the PROJECT policy grants everywhere, because every
//     resource here belongs to the one project. That makes project-level
//     inheritance trivial where Azure's needed segment-aligned prefix
//     matching.
//   - A binding on a RESOURCE's own policy (a bucket, a topic, a Cloud Run
//     service) grants on that resource only.
//
// `roles/editor` is the one role that needs an exclusion rather than a
// plain allow-list, exactly as Azure's Contributor did -- which is why
// bindingRule carries `excluded` and is shaped like Azure's
// assignmentRule. Two clouds arriving at the same shape independently is
// the strongest evidence the interface is the right one.

// bindingRule is one binding -- a role held by a member -- ready to
// evaluate.
type bindingRule struct {
	source      string
	resource    string // "" means the whole project
	permissions []string
	excluded    []string
	unsupported error
	condition   string // the CEL expression of a conditional binding
}

func (b *bindingRule) Effect() authz.Effect { return authz.Allow }
func (b *bindingRule) Source() string       { return b.source }

func (b *bindingRule) Applies(req authz.Request) (bool, error) {
	// Scope first, so a binding on another resource says nothing about
	// this request -- including when its role is one Nimbus cannot read.
	if !coversResource(b.resource, req.Resource) {
		return false, nil
	}
	if b.unsupported != nil {
		return false, b.unsupported
	}
	grants := grantsPermission(b.permissions, b.excluded, req.Action)
	if grants && b.condition != "" {
		return false, authz.Unsure{Why: "it has a condition, and Nimbus does not evaluate IAM conditions: " + b.condition}
	}
	return grants, nil
}

func grantsPermission(permissions, excluded []string, permission string) bool {
	permission = strings.ToLower(permission)
	matched := false
	for _, p := range permissions {
		if authz.Glob(p, permission) {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	for _, p := range excluded {
		if authz.Glob(p, permission) {
			return false
		}
	}
	return true
}

func eqFold(a, b string) bool { return strings.EqualFold(a, b) }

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
	// projectEditor and projectViewer, and that grant can be taken back.
	// Nimbus's buckets come with no such bindings, so the basic roles carry
	// the access themselves.
	"roles/owner": {
		Permissions: []string{"*"},
		Excluded:    basicRoleExclusions,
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
			"iam.serviceAccounts.undelete",
			"pubsub.subscriptions.getIamPolicy",
			"pubsub.topics.getIamPolicy",
			"resourcemanager.projects.delete",
		}, basicRoleExclusions...),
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
		Excluded: []string{
			"container.secrets.{get,list}",
			"pubsub.subscriptions.getIamPolicy",
			"pubsub.topics.getIamPolicy",
		},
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
			"storage.objects.*",
		},
	},
	"roles/storage.objectViewer": {
		Permissions: []string{
			"resourcemanager.projects.{get,list}",
			"storage.objects.{get,list}",
		},
	},
	"roles/storage.objectCreator": {
		Permissions: []string{
			"resourcemanager.projects.{get,list}",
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
			"run.locations.list",
			"run.operations.{get,list}",
			"run.revisions.{get,list}",
			"run.routes.{get,list}",
			"run.services.{get,getIamPolicy,list,listEffectiveTags,listTagBindings}",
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
			"run.locations.*",
			"run.operations.*",
			"run.revisions.*",
			"run.routes.*",
			"run.services.*",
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
			"run.locations.*",
			"run.operations.*",
			"run.revisions.*",
			"run.routes.*",
			"run.services.{create,delete,get,getIamPolicy,list,listEffectiveTags,listTagBindings,sshRead,sshRoot,update}",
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
			"run.locations.list",
			"run.operations.{get,list}",
			"run.revisions.{get,list}",
			"run.routes.{get,list}",
			"run.services.{get,getIamPolicy,list,listEffectiveTags,listTagBindings}",
			"serviceusage.services.{get,list,listApis}",
		},
	},
}

// basicRoleExclusions are the permissions the "*" of Owner and Editor would
// grant and Google's published lists give to neither (read 2026-12-04).
var basicRoleExclusions = []string{
	"iam.serviceAccounts.getAccessToken", "iam.serviceAccounts.getOpenIdToken",
	"iam.serviceAccounts.signJwt", "iam.serviceAccounts.signBlob",
	"iam.serviceAccounts.implicitDelegation",
	"storage.objects.delete", "resourcemanager.projects.create",
}

// --- compiling a principal's bindings -------------------------------------

// rulesFor gathers every binding naming a member and compiles each.
//
// The project policy is read from the store on each request, which is
// cheap and means a binding set seconds ago takes effect at once -- the
// same reasoning as Azure's assignments, and unlike AWS's IAM documents
// there is no JSON policy to re-parse, so no cache is needed.
func (s *Server) rulesFor(member string) []authz.Rule {
	var rules []authz.Rule
	policy := s.storedPolicy()
	bindings, _ := policy["bindings"].([]any)
	for i, raw := range bindings {
		b, _ := raw.(map[string]any)
		if b == nil {
			continue
		}
		if !bindingNames(b, member) {
			continue
		}
		rules = append(rules, compileBinding(
			fmt.Sprintf("project IAM binding #%d (%s)", i+1, str(b["role"])),
			str(b["role"]), "", b["condition"]))
	}
	// And every binding attached to a resource of its own. The two sets
	// are simply concatenated: a resource binding is another binding,
	// which is GCP's whole model and why this cloud needed no
	// combination rule of its own.
	return append(rules, s.resourceRulesFor(member)...)
}

// bindingNames reports whether a binding's members include this one.
// Members are written exactly as a client sends them --
// `serviceAccount:app@project.iam.gserviceaccount.com` -- which is also
// how a caller claims an identity here, so no translation is needed.
func bindingNames(b map[string]any, member string) bool {
	members, _ := b["members"].([]any)
	for _, m := range members {
		if eqFold(str(m), member) {
			return true
		}
		// allUsers and allAuthenticatedUsers are the two members that are
		// not an identity. Honoured because a bucket made public with
		// them really is readable by anyone.
		switch str(m) {
		case "allUsers", "allAuthenticatedUsers":
			return true
		}
	}
	return false
}

// compileBinding turns one binding into a rule. A role Nimbus does not
// bundle REFUSES and names itself -- never grants nothing, which is
// indistinguishable from a role that does not cover the permission.
//
// A condition is kept on the rule, which then cannot say yes by itself. It
// was stored, read back and ignored until 2026-12-19: a binding that had
// expired a year earlier still granted.
func compileBinding(source, role, resource string, condition any) authz.Rule {
	rule := &bindingRule{source: source, resource: resource}
	if c, ok := condition.(map[string]any); ok && len(c) > 0 {
		if rule.condition = str(c["expression"]); rule.condition == "" {
			rule.condition = "(no expression)"
		}
	}

	def, ok := gcpRoles[role]
	if !ok {
		rule.unsupported = fmt.Errorf(
			"Nimbus does not bundle the role %s, so it cannot tell what that binding grants; "+
				"bundled roles: %s", role, strings.Join(bundledRoleNames(), ", "))
		return rule
	}
	rule.permissions = lowerAll(expandBraces(def.Permissions))
	rule.excluded = lowerAll(expandBraces(def.Excluded))
	return rule
}

// expandBraces writes out the catalogue's shorthand:
// `pubsub.topics.{get,list}` is two permissions.
func expandBraces(in []string) []string {
	var out []string
	for _, s := range in {
		before, rest, ok := strings.Cut(s, "{")
		if !ok {
			out = append(out, s)
			continue
		}
		for _, verb := range strings.Split(strings.TrimSuffix(rest, "}"), ",") {
			out = append(out, before+verb)
		}
	}
	return out
}

func lowerAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}

func bundledRoleNames() []string {
	out := make([]string, 0, len(gcpRoles))
	for name := range gcpRoles {
		out = append(out, name)
	}
	// Stable, so an error message does not change between runs.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// --- the enforcement point ------------------------------------------------

// authorize decides whether a request may proceed, returning nil when it
// may and the refusal when it may not, plus the note for the feed.
func (s *Server) authorize(r *http.Request, parts []string) (*apiError, string) {
	p := s.resolvePrincipal(r)
	// Unrestricted before classification: whether a permission is mapped
	// is a question about policy, and this identity has none. The lesson
	// AWS's root paid for.
	if p.Unrestricted {
		return nil, ""
	}

	permission, resource := permissionFor(r, parts)
	// testIamPermissions needs NO permission, as GetCallerIdentity does on
	// AWS: it is the call you make to find out what you may do, and a
	// setup where you cannot ask that until you already have access is one
	// nobody can debug. Found by a test that bound storage.objectViewer
	// and was then refused the very question.
	if strings.HasSuffix(permission, ".testIamPermissions") || permission == noPermission {
		return nil, ""
	}
	if permission == "" {
		return permissionDenied(p, r.Method+" "+r.URL.Path,
				fmt.Sprintf("Nimbus cannot yet work out which permission %s %s needs, "+
					"so with --enforce-iam it is refused rather than allowed", r.Method, r.URL.Path)),
			"denied: unmapped request " + r.Method + " " + r.URL.Path
	}

	if denial, note := s.mayDo(r, p, permission, resource); denial != nil {
		return denial, note
	}
	// What else it needs is in the body, which the handler reads again.
	if also, ok := bufferedBody(r, parts); ok {
		needs := s.alsoNeeds(r, parts)
		r.Body = io.NopCloser(bytes.NewReader(also))
		for _, need := range needs {
			if denial, note := s.mayDo(r, p, need.Action, need.Resource); denial != nil {
				return denial, note
			}
		}
	}
	return nil, ""
}

// bufferedBody reads the body of the requests alsoNeeds looks into, and
// leaves every other alone: an upload's is the object.
func bufferedBody(r *http.Request, parts []string) ([]byte, bool) {
	_, composing := composeTarget(r)
	if r.Body == nil || (apiFor(parts) != apiPubSub && !composing) || parts[0] == "upload" {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		return nil, false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, true
}

// mayOverwrite refuses a write that would replace an object the caller may
// not delete. Cloud Storage's IAM table gives objects.insert, compose, copy
// and rewrite `storage.objects.delete` as well as create, "only required if
// the request causes an object with the same name to be overwritten"
// (docs.cloud.google.com/storage/docs/access-control/iam-json, footnote 7,
// read 2026-12-12), which is why Storage Object Creator can add and never
// replace. Checked where the object is stored, because an upload's name can
// be in its body.
func (s *Server) mayOverwrite(r *http.Request, bucket, object string) *apiError {
	if !s.cfg.EnforceIAM {
		return nil
	}
	p := s.resolvePrincipal(r)
	if p.Unrestricted {
		return nil
	}
	if _, _, exists := readGeneration(s.objects, bucket, object, ""); !exists {
		return nil
	}
	denial, _ := s.mayDo(r, p, "storage.objects.delete", bucket+"/"+object)
	return denial
}

// mayDo decides one permission on one resource.
func (s *Server) mayDo(r *http.Request, p authz.Principal, permission, resource string) (*apiError, string) {
	// The SCOPE is checked before the bindings, because it is a property
	// of the credential rather than of the identity: a token minted for
	// `devstorage.read_only` may not write, whatever roles the account
	// behind it holds. Checking it second would refuse with a message
	// about a permission the role plainly grants, which sends somebody
	// hunting through the policy for a binding that is already there.
	//
	// Only a token Nimbus MINTED carries a scope. The examples configure
	// the google provider with `access_token = "nimbus"`, a literal that
	// resolves through the unrestricted default above and never reaches
	// here -- a scope is a property of an OAuth token, not of every
	// credential.
	if scopes, minted := s.scopesOfToken(bearerToken(r)); minted && !scopePermits(scopes, permission) {
		held := strings.Join(scopes, " ")
		if held == "" {
			held = "(none)"
		}
		return permissionDenied(p, permission,
				fmt.Sprintf("the access token's scopes do not cover it: %s", held)),
			"denied: " + permission + " outside the token's scope -- " + held
	}

	d := authz.Evaluate(authz.Request{
		Principal: p,
		Action:    permission,
		Resource:  resource,
	}, s.rulesFor(p.ID))
	if d.Allowed {
		return nil, ""
	}
	return permissionDenied(p, permission, d.Reason),
		"denied: " + permission + " for " + p.ID + " -- " + d.Reason
}

// permissionDenied is Google's refusal: 403 with the PERMISSION_DENIED
// status. 403 and never 5xx -- a retried refusal is five lines in the feed
// instead of one, as AWS's errors.go already says.
func permissionDenied(p authz.Principal, permission, reason string) *apiError {
	return errorf(http.StatusForbidden, "forbidden", "PERMISSION_DENIED",
		"Permission '%s' denied on resource (or it may not exist). %s", permission, reason)
}

// heldPermissions filters a list down to the ones the caller actually has,
// which is what testIamPermissions is for. With enforcement off every
// permission is held, because nothing is refused.
// `resource` is what the question is about. It is not optional: a
// binding attached to one resource is scoped to it, so asking with an
// empty resource reports a member holding none of the permissions its
// own resource policy grants -- which is the opposite of what this call
// exists to prevent.
func (s *Server) heldPermissions(r *http.Request, resource string, asked []string) []string {
	if !s.cfg.EnforceIAM {
		return asked
	}
	p := s.resolvePrincipal(r)
	if p.Unrestricted {
		return asked
	}
	rules := s.rulesFor(p.ID)
	held := []string{}
	for _, permission := range asked {
		d := authz.Evaluate(authz.Request{
			Principal: p, Action: permission, Resource: resource,
		}, rules)
		if d.Allowed {
			held = append(held, permission)
		}
	}
	return held
}

// --- explaining ------------------------------------------------------------

// ExplainAccess answers what a member may do to one resource.
//
// The permissions are derived from the store's own type string, which
// carries the service: `compute.googleapis.com/Network` is
// `compute.networks.*`. Same derivation as the enforcement point's, so
// the two cannot disagree about what a permission is called.
func (s *Server) ExplainAccess(principal, resourceID, resourceType string) authz.Report {
	p := s.principalFor(principal)
	report := authz.Report{
		Principal: p.ID, Kind: p.Kind, Unrestricted: p.Unrestricted,
		Enforcing: s.cfg.EnforceIAM, Resource: resourceID,
	}
	prefix, collection := permissionPartsFor(resourceType)
	if prefix == "" {
		return report
	}
	actions := []string{
		prefix + "." + collection + ".get",
		prefix + "." + collection + ".create",
		prefix + "." + collection + ".delete",
		prefix + "." + collection + ".setIamPolicy",
	}
	// A bucket's CONTENTS are what people actually ask about, and they are
	// a different permission family from the bucket itself -- so a member
	// holding roles/storage.objectAdmin showed four denials on a bucket it
	// could write every object in. The same distinction S3 needs between
	// s3:ListBucket on the bucket and s3:GetObject on `bucket/*`.
	if collection == "buckets" {
		actions = append(actions,
			"storage.objects.list", "storage.objects.get",
			"storage.objects.create", "storage.objects.delete")
	}
	report.Checks = authz.Explain(p, resourceID, actions, s.rulesFor(p.ID), nil)
	return report
}

// ExplainOne answers a single question, which is what `nimbus can` asks.
func (s *Server) ExplainOne(principal, action, resource string) authz.Check {
	p := s.principalFor(principal)
	return authz.Explain(p, resource, []string{action}, s.rulesFor(p.ID), nil)[0]
}

func (s *Server) principalFor(principal string) authz.Principal {
	if principal == "" {
		principal = s.cfg.Principal
	}
	if !isMember(principal) {
		return authz.Principal{
			ID: "nimbus-default", Name: "the default identity",
			Kind: "serviceAccount", Unrestricted: true,
		}
	}
	kind, name, _ := strings.Cut(principal, ":")
	return authz.Principal{ID: principal, Name: name, Kind: kind}
}

// permissionPartsFor turns a store type into a permission prefix and
// collection: "compute.googleapis.com/Subnetwork" is compute and
// subnetworks.
func permissionPartsFor(resourceType string) (prefix, collection string) {
	host, kind, ok := strings.Cut(resourceType, "/")
	if !ok || kind == "" {
		return "", ""
	}
	prefix, _, _ = strings.Cut(host, ".")
	if prefix == "" {
		return "", ""
	}
	// Kind is singular and TitleCase; a collection is plural and
	// lowerCamelCase. `ServiceAccount` becomes `serviceAccounts`.
	collection = strings.ToLower(kind[:1]) + kind[1:] + "s"
	return prefix, collection
}
