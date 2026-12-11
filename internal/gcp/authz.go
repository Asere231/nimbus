package gcp

import (
	"fmt"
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
	return grantsPermission(b.permissions, b.excluded, req.Action), nil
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

// gcpRoles is the catalogue, and it is a CURATION rather than a copy.
//
// Google publishes thousands of permissions across hundreds of predefined
// roles; transcribing them is a milestone's work and a dataset that drifts
// silently. So this holds the three basic roles plus the predefined ones an
// example needs, expressed as the wildcard patterns those roles really
// amount to -- and **any role not here REFUSES, naming itself**, which is
// the same choice as an unknown AWS managed policy or an unknown Azure
// role definition.
//
// The basic roles are honest approximations and are documented as such in
// docs/ROADMAP.md: real `roles/viewer` is an enormous explicit list, and
// `*.get` plus `*.list` is what it comes to in practice.
var gcpRoles = map[string]gcpRole{
	// Owner is everything EXCEPT what Google's published lists give to no
	// basic role, each read on 2026-12-04 from the per-permission entries
	// at docs.cloud.google.com/iam/docs/roles-permissions/{iam,storage}:
	// minting tokens for, or signing as, a service account (only Token
	// Creator, Workload Identity User and service agents hold those), and
	// deleting objects (Owner (Legacy) is not listed for it). Owner KEEPS
	// actAs, which it does have.
	"roles/owner": {
		Permissions: []string{"*"},
		Excluded:    basicRoleExclusions,
	},

	// Editor is everything except handing out access, which is the one
	// role here that cannot be a plain allow-list -- the same shape as
	// Azure's Contributor. It also lacks what Owner lacks, and deleting the
	// project, which is Owner's alone (docs.cloud.google.com/iam/docs/
	// roles-permissions/resourcemanager, read 2026-12-04), and creating or
	// updating custom roles, which Google lists for Owner (Legacy) and not
	// Editor (Legacy) (docs.cloud.google.com/iam/docs/roles-permissions/iam,
	// read 2026-12-04).
	"roles/editor": {
		Permissions: []string{"*"},
		Excluded: append([]string{"*.setIamPolicy", "resourcemanager.projects.delete",
			"iam.roles.create", "iam.roles.update"},
			basicRoleExclusions...),
	},

	// Read-only everywhere, and NOT a cluster's secrets. `*.get`/`*.list`
	// is what Viewer comes to in practice for an ordinary API, and in the
	// IN-CLUSTER path it is not harmless: the GKE webhook turns a Kubernetes
	// request into `container.<resource>.<action>`, so the bare patterns
	// granted read access to every Secret in every cluster in the project.
	// Google's own per-permission rows list `container.secrets.get`, `.list`,
	// `.create`, `.update` and `.delete` under Owner (Legacy) and Editor
	// (Legacy) and NOT under Viewer (Legacy)
	// (docs.cloud.google.com/iam/docs/roles-permissions/container, read
	// 2026-12-09). The same exclusion `roles/container.viewer` already
	// carries, for the same reason.
	//
	// Only VIEWER is narrowed. Editor (Legacy) genuinely holds all five
	// secrets permissions on that page, so excluding them there would be an
	// under-grant invented to fix a claim the measurement contradicts.
	//
	// And it DOES read pod logs, which the bare patterns missed: `*.get` does
	// not match `.getLogs`, so a basic viewer was refused `kubectl logs`
	// naming container.pods.getLogs, where Google's row for that permission
	// lists Viewer (Legacy) (same page, read 2026-12-11). The permission is
	// ENUMERATED rather than matched by a wider pattern: `container.*.get*`
	// would also grant container.deployments.getScale and
	// container.clusters.getCredentials, the two get<X> rows on that page
	// that do NOT list Viewer (Legacy), and `*.getLogs` would reach every
	// service on no evidence. authz_container_test.go pins both sides.
	"roles/viewer": {
		Permissions: []string{"*.get", "*.list", "*.getIamPolicy", "*.testIamPermissions",
			"container.pods.getLogs"},
		Excluded: []string{"container.secrets.*"},
	},

	"roles/storage.admin":        {Permissions: []string{"storage.*"}},
	"roles/storage.objectAdmin":  {Permissions: []string{"storage.objects.*"}},
	"roles/storage.objectViewer": {Permissions: []string{"storage.objects.get", "storage.objects.list"}},
	"roles/storage.objectCreator": {
		Permissions: []string{"storage.objects.create"},
	},

	"roles/compute.admin": {Permissions: []string{"compute.*"}},
	// networkAdmin manages networks and does NOT hand out access --
	// Compute networks have no IAM policy of their own. The `.*` patterns
	// would have granted `setIamPolicy` by accident, which is the single
	// worst permission for an approximation to be loose about, so it is
	// excluded. Caught by a test, not by reading the catalogue.
	"roles/compute.networkAdmin": {
		Permissions: []string{
			"compute.networks.*", "compute.subnetworks.*", "compute.firewalls.*",
			"compute.routes.*", "compute.routers.*",
		},
		// Google gives it READ-ONLY firewall permissions (get, list,
		// listEffectiveTags, listTagBindings; docs.cloud.google.com/iam/
		// docs/roles-permissions/compute, read 2026-12-04), which the
		// compute.firewalls.* above overstates.
		Excluded: []string{"*.setIamPolicy",
			"compute.firewalls.create", "compute.firewalls.update", "compute.firewalls.delete"},
	},
	"roles/compute.viewer": {Permissions: []string{"compute.*.get", "compute.*.list"}},

	// Compute Instance Admin (v1), the role real configurations use to
	// manage instances -- and the reason this entry exists at all: it was
	// not bundled, so under --enforce-iam it was refused with "Nimbus does
	// not bundle the role", and of the compute roles that WERE bundled only
	// `compute.admin` (which is `compute.*`) could work an instance, so
	// there was no narrower role to demonstrate an instance permission
	// with.
	//
	// An APPROXIMATION, like the basic roles, and derived from Google's own
	// description rather than from its permission list, which runs to
	// several hundred names. Verbatim, from
	// docs.cloud.google.com/compute/docs/access/iam (read 2026-12-10):
	//
	//	"Full control of Compute Engine instances, instance groups, disks,
	//	snapshots, and images. Read access to all Compute Engine networking
	//	resources. If you grant a user this role only at an instance level,
	//	then that user cannot create new instances."
	//
	// So: the five families in full, and networking read-only -- a write
	// pattern on networking would be an over-grant the description does not
	// support, which is what the guard test pins. The seven instance verbs
	// were each checked present in that role's real permission list,
	// individually named rather than covered by a wildcard.
	//
	// It DOES grant `compute.instances.setIamPolicy`, which that list also
	// names, so it is declared in rolesThatGrantIAM -- a sourced decision
	// rather than a wildcard being loose about the one permission that
	// hands out every other one.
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
			"compute.instances.*", "compute.instanceGroups.*",
			"compute.instanceGroupManagers.*", "compute.disks.*",
			"compute.snapshots.*", "compute.images.*",
			// Read access to all Compute Engine networking resources.
			"compute.networks.get", "compute.networks.list",
			"compute.subnetworks.get", "compute.subnetworks.list",
			"compute.firewalls.get", "compute.firewalls.list",
			"compute.routes.get", "compute.routes.list",
			"compute.routers.get", "compute.routers.list",
			"compute.addresses.get", "compute.addresses.list",
			// An instance's own reads, which managing one needs.
			"compute.zones.*", "compute.machineTypes.*", "compute.diskTypes.*",
			// Get and list on all three operation scopes, enumerated: the
			// role block on Google's roles-permissions/compute page (read
			// 2026-12-11) lists exactly these six. A `.*` granted delete,
			// and regionOperations were missing, so a regional wait was
			// refused.
			"compute.zoneOperations.get", "compute.zoneOperations.list",
			"compute.regionOperations.get", "compute.regionOperations.list",
			"compute.globalOperations.get", "compute.globalOperations.list",
		},
	},

	"roles/pubsub.admin":     {Permissions: []string{"pubsub.*"}},
	"roles/pubsub.publisher": {Permissions: []string{"pubsub.topics.publish"}},

	// The container roles also decide what a member may do INSIDE a
	// cluster (gke_access.go), so they are transcribed from Google's
	// published lists (docs.cloud.google.com/kubernetes-engine/docs/how-to/
	// iam, read 2026-12-04) rather than approximated.
	"roles/container.admin": {Permissions: []string{"container.*"}},
	// Read-only everywhere, and NOT secrets: Google's viewer has no
	// container.secrets.* at all, so the catalogue's old `*.get`/`*.list`
	// let a viewer read every secret in the cluster. No exec, attach,
	// port-forward or logs either -- those are their own permissions.
	"roles/container.viewer": {
		Permissions: []string{"container.*.get", "container.*.list",
			"container.*.getStatus", "container.*.getScale",
			"container.clusters.connect", "container.tokenReviews.create"},
		Excluded: []string{"container.secrets.*"},
	},
	// Reaches the cluster and nothing in it: in-cluster access comes from
	// RBAC, which is how a team is given one namespace.
	"roles/container.clusterViewer": {Permissions: []string{
		"container.clusters.connect", "container.clusters.get", "container.clusters.list",
		"resourcemanager.projects.get", "resourcemanager.projects.list"}},
	// Full access to the workloads in a cluster, secrets included, and
	// none to the cluster itself or to the RBAC objects that would let it
	// grant itself more: Google lists those, and admission webhooks,
	// pod security policies and controller revisions, as read-only.
	"roles/container.developer": {
		Permissions: []string{"container.*.create", "container.*.delete",
			"container.*.get", "container.*.list", "container.*.update",
			"container.*.getStatus", "container.*.updateStatus",
			"container.*.getScale", "container.*.updateScale",
			"container.pods.attach", "container.pods.exec", "container.pods.evict",
			"container.pods.getLogs", "container.pods.initialize",
			"container.pods.portForward", "container.pods.proxy",
			"container.services.proxy", "container.nodes.proxy",
			"container.deployments.rollback",
			"container.serviceAccounts.createToken", "container.clusters.connect"},
		Excluded: []string{
			// The cluster and its pools are the GKE API, not the cluster.
			"container.clusters.create", "container.clusters.delete", "container.clusters.update",
			"container.nodePools.*", "container.operations.*",
			"container.clusterRoleBindings.create", "container.clusterRoleBindings.delete",
			"container.clusterRoleBindings.update",
			"container.clusterRoles.create", "container.clusterRoles.delete", "container.clusterRoles.update",
			"container.roleBindings.create", "container.roleBindings.delete", "container.roleBindings.update",
			"container.roles.create", "container.roles.delete", "container.roles.update",
			"container.mutatingWebhookConfigurations.create", "container.mutatingWebhookConfigurations.delete",
			"container.mutatingWebhookConfigurations.update",
			"container.podSecurityPolicies.create", "container.podSecurityPolicies.delete",
			"container.podSecurityPolicies.update",
			"container.controllerRevisions.create", "container.controllerRevisions.delete",
			"container.controllerRevisions.update",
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
		Permissions: []string{"iam.serviceAccounts.*"},
		Excluded: []string{
			"iam.serviceAccounts.actAs", "iam.serviceAccounts.getAccessToken",
			"iam.serviceAccounts.getOpenIdToken", "iam.serviceAccounts.signJwt",
			"iam.serviceAccounts.signBlob", "iam.serviceAccounts.implicitDelegation",
		},
	},
	// KEYS are a separate permission family from the accounts that hold
	// them -- `iam.serviceAccountKeys.*`, not `iam.serviceAccounts.*` --
	// so serviceAccountAdmin above grants no key operation, which is what
	// real GCP does too: handing out a key is handing out a credential,
	// and it is deliberately a different grant from managing the account.
	// Added in Milestone 26, when keys became a real surface.
	"roles/iam.serviceAccountKeyAdmin": {Permissions: []string{
		"iam.serviceAccountKeys.*",
		// It can also SEE the accounts whose keys it manages, which is
		// the part a wildcard on keys alone would miss -- and without it
		// the role cannot do what its own description says, the rule Key
		// Vault Reader failed in Milestone 23.
		"iam.serviceAccounts.get", "iam.serviceAccounts.list",
	}},
	"roles/run.admin":  {Permissions: []string{"run.*"}},
	"roles/run.viewer": {Permissions: []string{"run.*.get", "run.*.list"}},
	// Cloud Functions' permissions are spelled `cloudfunctions.*`, which is
	// what apiFor already calls the service -- so the classifier derives
	// them with no table entry. These are the roles that grant them,
	// transcribed from Google's published lists rather than recalled.
	"roles/cloudfunctions.admin": {Permissions: []string{"cloudfunctions.*"}},
	// Developer DEPLOYS and does not hand out access: its published list
	// has neither setIamPolicy nor getIamPolicy in it. Written first with
	// the same bare `cloudfunctions.*` as the admin role, which made a
	// deployer able to grant every permission on the function -- the
	// over-grant this whole exercise is about, introduced an hour before it
	// was caught.
	"roles/cloudfunctions.developer": {
		Permissions: []string{"cloudfunctions.*"},
		Excluded:    []string{"*.setIamPolicy", "*.getIamPolicy"},
	},
	// Viewer DOES read the policy, which the first version left out --
	// the other way for a curation to be wrong, and the fault Key Vault
	// Reader had. locations.list and operations.* are in the real list too,
	// and locations.list is not decoration: `gcloud functions list` reads
	// it before listing anything.
	"roles/cloudfunctions.viewer": {Permissions: []string{
		"cloudfunctions.functions.get", "cloudfunctions.functions.list",
		"cloudfunctions.functions.getIamPolicy",
		"cloudfunctions.locations.list",
		"cloudfunctions.operations.get", "cloudfunctions.operations.list",
	}},
}

// basicRoleExclusions are the permissions the "*" of Owner and Editor would
// grant and Google's published lists give to neither (read 2026-12-04).
var basicRoleExclusions = []string{
	"iam.serviceAccounts.getAccessToken", "iam.serviceAccounts.getOpenIdToken",
	"iam.serviceAccounts.signJwt", "iam.serviceAccounts.signBlob",
	"iam.serviceAccounts.implicitDelegation",
	"storage.objects.delete",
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
			str(b["role"]), ""))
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
func compileBinding(source, role, resource string) authz.Rule {
	rule := &bindingRule{source: source, resource: resource}

	def, ok := gcpRoles[role]
	if !ok {
		rule.unsupported = fmt.Errorf(
			"Nimbus does not bundle the role %s, so it cannot tell what that binding grants; "+
				"bundled roles: %s", role, strings.Join(bundledRoleNames(), ", "))
		return rule
	}
	rule.permissions = lowerAll(def.Permissions)
	rule.excluded = lowerAll(def.Excluded)
	return rule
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
	if strings.HasSuffix(permission, ".testIamPermissions") {
		return nil, ""
	}
	if permission == "" {
		return permissionDenied(p, r.Method+" "+r.URL.Path,
				fmt.Sprintf("Nimbus cannot yet work out which permission %s %s needs, "+
					"so with --enforce-iam it is refused rather than allowed", r.Method, r.URL.Path)),
			"denied: unmapped request " + r.Method + " " + r.URL.Path
	}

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
