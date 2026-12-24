package gcp

import (
	"sort"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/authz"
)

// No bundled role may grant setIamPolicy by ACCIDENT.
//
// The catalogue expresses each predefined role as the wildcard patterns it
// amounts to, and a wildcard grants more than the role it approximates. That
// is tolerable for most permissions -- a role granting one `get` too many is
// a divergence nobody is hurt by -- and it is NOT tolerable for
// `setIamPolicy`, which is the permission that hands out every other
// permission. An approximation loose about that one is a privilege escalation
// the emulator teaches as normal.
//
// `roles/compute.networkAdmin` was granting it until a test caught it, and
// docs/ROADMAP.md said the quiet part out loud: "the exclusions are added
// case by case as they are noticed, which means the ones nobody has noticed
// are still there." This replaces noticing with declaring. Every role is
// listed below as granting IAM or not, taken from Google's published
// definitions, and a role that is not listed must not grant it -- so a role
// added later is covered before anyone thinks about it.
//
// It asks through compileBinding and Applies, which is the path a REQUEST
// takes, and not through grantsPermission directly. That is not fastidiousness:
// compileBinding lowercases the patterns AND the exclusions, and
// `setIamPolicy` has capitals in it -- so reading the raw table and calling
// the matcher reports every exclusion as inert and every role as escalating.
// The first version of this test did exactly that and accused `roles/editor`
// of handing out access, which it does not. Asking the way the server asks is
// the only form that means anything.
//
// The test is two-sided on purpose. A role that grants IAM and should not is
// an escalation; a role that does not and should is a role that cannot do its
// job, which is the fault Key Vault Reader had.
var rolesThatGrantIAM = map[string]bool{
	// The basic roles. Editor is the interesting one: it is everything
	// EXCEPT handing out access, which is why it cannot be a plain
	// allow-list -- the same shape as Azure's Contributor.
	"roles/owner":  true,
	"roles/editor": false,
	"roles/viewer": false,

	// An admin of a service administers that service's IAM too.
	"roles/storage.admin":       true,
	"roles/storage.objectAdmin": true,
	"roles/compute.admin":       true,
	// Sourced, not accidental: Google's permission list for
	// roles/compute.instanceAdmin.v1 names `compute.instances.setIamPolicy`
	// individually (docs.cloud.google.com/compute/docs/access/iam, read
	// 2026-12-10), so the role really does hand out access on an instance.
	// This is the case the guard exists for -- a role that grants IAM and
	// should, declared so a reader knows it was decided.
	"roles/compute.instanceAdmin.v1": true,
	"roles/pubsub.admin":             true,
	"roles/container.admin":          true,
	"roles/iam.serviceAccountAdmin":  true,
	"roles/run.admin":                true,
	"roles/cloudfunctions.admin":     true,
	// On a subnetwork, which is how a shared network is handed out: Google's
	// row for compute.subnetworks.setIamPolicy lists it (read 2026-12-12).
	// This said false until then.
	"roles/compute.networkAdmin": true,

	// And the narrower roles do not. `cloudfunctions.developer` is the one
	// to watch: it deploys and invokes and does NOT manage access, so
	// giving it the same `cloudfunctions.*` wildcard as the admin role --
	// which is exactly how it was first written -- made a deployer able to
	// hand out every permission on the function.
	"roles/storage.objectViewer":     false,
	"roles/storage.objectCreator":    false,
	"roles/compute.viewer":           false,
	"roles/pubsub.publisher":         false,
	"roles/container.viewer":         false,
	"roles/container.developer":      false,
	"roles/container.clusterViewer":  false,
	"roles/run.viewer":               false,
	"roles/cloudfunctions.developer": false,
	"roles/cloudfunctions.viewer":    false,

	// Added 2026-12-24, each from its own row on Google's pages.
	"roles/cloudkms.admin":                       true,
	"roles/resourcemanager.projectIamAdmin":      true,
	"roles/storage.legacyBucketOwner":            true,
	"roles/storage.legacyObjectOwner":            true,
	"roles/iam.workloadIdentityPoolAdmin":        true,
	"roles/run.invoker":                          false,
	"roles/run.developer":                        false,
	"roles/run.jobsExecutor":                     false,
	"roles/run.jobsExecutorWithOverrides":        false,
	"roles/run.servicesInvoker":                  false,
	"roles/iam.serviceAccountUser":               false,
	"roles/iam.serviceAccountTokenCreator":       false,
	"roles/iam.serviceAccountOpenIdTokenCreator": false,
	"roles/iam.workloadIdentityUser":             false,
	"roles/iam.workloadIdentityPoolViewer":       false,
	"roles/pubsub.subscriber":                    false,
	"roles/pubsub.editor":                        false,
	"roles/pubsub.viewer":                        false,
	"roles/cloudkms.cryptoKeyEncrypterDecrypter": false,
	"roles/cloudkms.cryptoKeyEncrypter":          false,
	"roles/cloudkms.cryptoKeyDecrypter":          false,
	"roles/cloudkms.viewer":                      false,
	"roles/storage.objectUser":                   false,
	"roles/storage.legacyBucketReader":           false,
	"roles/storage.legacyBucketWriter":           false,
	"roles/storage.legacyObjectReader":           false,
	"roles/storage.bucketViewer":                 false,
	"roles/cloudfunctions.invoker":               false,
	// A key admin hands out CREDENTIALS, not access policy. Google's own
	// definition carries no setIamPolicy, and it is worth keeping apart:
	// managing the keys of an account and managing who may use that
	// account are deliberately different grants.
	"roles/iam.serviceAccountKeyAdmin": false,
}

// iamProbes are setIamPolicy permissions across every service in the
// catalogue. A role is asked about all of them, because a wildcard scoped to
// one service only over-grants within it.
var iamProbes = []string{
	"storage.buckets.setIamPolicy",
	"storage.objects.setIamPolicy",
	"compute.instances.setIamPolicy",
	"compute.subnetworks.setIamPolicy",
	"pubsub.topics.setIamPolicy",
	"pubsub.subscriptions.setIamPolicy",
	"container.clusters.setIamPolicy",
	"iam.serviceAccounts.setIamPolicy",
	"run.services.setIamPolicy",
	"cloudfunctions.functions.setIamPolicy",
}

func TestNoBundledRoleGrantsIAMByAccident(t *testing.T) {
	// Every role in the catalogue must have a declared expectation, or a
	// role added later would be silently unexamined -- which is the whole
	// failure this test exists to end.
	var undeclared []string
	for name := range gcpRoles {
		if _, ok := rolesThatGrantIAM[name]; !ok {
			undeclared = append(undeclared, name)
		}
	}
	sort.Strings(undeclared)
	if len(undeclared) > 0 {
		t.Errorf("these roles have no declared IAM expectation:\n  %s\n\n"+
			"add each to rolesThatGrantIAM, from Google's published definition -- a role nobody "+
			"declared is a role nobody checked", strings.Join(undeclared, "\n  "))
	}

	for name, role := range gcpRoles {
		want, declared := rolesThatGrantIAM[name]
		if !declared {
			continue
		}
		for _, probe := range iamProbes {
			got := roleGrants(name, probe)
			// A role scoped to one collection is only expected to grant IAM
			// within it; the probes outside it must always refuse.
			expected := want && roleReaches(name, probe)
			if name == "roles/storage.legacyBucketOwner" && probe == "storage.objects.setIamPolicy" {
				expected = false // writes objects, and Google's row leaves it out
			}
			if name == "roles/owner" && strings.HasPrefix(probe, "storage.") {
				expected = false // each bucket's own policy grants it: see bucketsOwn
			}
			if got && !expected {
				t.Errorf("%s grants %s and should not -- setIamPolicy is the permission that "+
					"hands out every other permission, so an approximation loose about it is a "+
					"privilege escalation\n  patterns: %v\n  excluded: %v",
					name, probe, role.Permissions, role.Excluded)
			}
			if !got && expected {
				t.Errorf("%s does NOT grant %s and should; a role that cannot do its own job is "+
					"the other way for a curation to be wrong", name, probe)
			}
		}
	}
}

// roleGrants asks the question the way a request does: compile the binding,
// then ask the compiled rule.
func roleGrants(role, permission string) bool {
	rule := compileBinding("test", role, "", nil)
	ok, err := rule.Applies(authz.Request{Action: permission, Resource: "the project"})
	if err != nil {
		return false
	}
	return ok
}

// roleReaches reports whether a role's patterns reach the probe's own
// COLLECTION, so `storage.objectAdmin` is not faulted for declining IAM on a
// bucket -- it administers objects, and bucket policy is not its business.
//
// Asked with harmless reads rather than with setIamPolicy, or this would
// restate the question it exists to scope.
func roleReaches(role, probe string) bool {
	prefix := probe[:strings.LastIndex(probe, ".")] // e.g. storage.objects
	// A WRITE verb only. Reading a resource is not administering it, and a
	// role can legitimately reach a collection read-only: Compute Instance
	// Admin (v1) has "Read access to all Compute Engine networking
	// resources" and does not hand out access there, so counting its `get`
	// on subnetworks as reach made this guard demand
	// compute.subnetworks.setIamPolicy from a role Google does not give it
	// to -- a demand for an over-grant, from the test written to prevent
	// over-grants. `get` and `list` were in this list until 2026-12-10.
	for _, verb := range []string{"create", "update", "delete"} {
		if roleGrants(role, prefix+"."+verb) {
			return true
		}
	}
	return false
}

// roles/iam.serviceAccountAdmin manages service accounts and does NOT act as
// them. Google's published list for the role (read in full on 2026-12-04 at
// https://docs.cloud.google.com/iam/docs/roles-permissions/iam) has 20
// entries -- create, delete, disable, enable, get, getIamPolicy, list,
// setIamPolicy, undelete, update and the tag-binding permissions on service
// accounts, the iam.serviceAccountApiKeyBindings.* group, and
// resourcemanager.projects.get and list -- and none of the six below. The
// catalogue's bare `iam.serviceAccounts.*` granted all six: a role that may
// create an account could also act as any account or mint its tokens.
// Not reachable through a request today (Nimbus serves none of those verbs,
// and nothing derives actAs), but `nimbus can` and /api/authz would have
// said yes, and it would go live the moment such an endpoint existed.
func TestServiceAccountAdminDoesNotActAsAnAccount(t *testing.T) {
	for _, p := range []string{
		"iam.serviceAccounts.actAs",
		"iam.serviceAccounts.getAccessToken",
		"iam.serviceAccounts.getOpenIdToken",
		"iam.serviceAccounts.signJwt",
		"iam.serviceAccounts.signBlob",
		"iam.serviceAccounts.implicitDelegation",
	} {
		if roleGrants("roles/iam.serviceAccountAdmin", p) {
			t.Errorf("roles/iam.serviceAccountAdmin grants %s; Google's published role does not", p)
		}
	}
	// The exclusion must not cost the role its own job.
	for _, p := range []string{
		"iam.serviceAccounts.create", "iam.serviceAccounts.delete", "iam.serviceAccounts.get",
		"iam.serviceAccounts.list", "iam.serviceAccounts.update", "iam.serviceAccounts.disable",
		"iam.serviceAccounts.enable", "iam.serviceAccounts.undelete",
		"iam.serviceAccounts.getIamPolicy", "iam.serviceAccounts.setIamPolicy",
	} {
		if !roleGrants("roles/iam.serviceAccountAdmin", p) {
			t.Errorf("roles/iam.serviceAccountAdmin does not grant %s; Google's published role does", p)
		}
	}
}

// Four more over-grants of the catalogue's approximations, each measured
// against Google's published lists on 2026-12-04 (read verbatim at
// docs.cloud.google.com/iam/docs/roles-permissions/{compute, iam,
// resourcemanager, storage}). Each case names the role, a permission the
// catalogue granted and Google's role does not, and the page it was read on.
// The keeps are the role's own job, so an exclusion that grows too wide
// fails here too.
func TestBundledRolesDoNotExceedGooglesLists(t *testing.T) {
	for _, tc := range []struct {
		role, source string
		denied, kept []string
	}{
		{
			// Google gives Compute Network Admin read-only firewall
			// permissions (get, list, listEffectiveTags, listTagBindings).
			role:   "roles/compute.networkAdmin",
			source: "https://docs.cloud.google.com/iam/docs/roles-permissions/compute",
			denied: []string{"compute.firewalls.create", "compute.firewalls.update", "compute.firewalls.delete"},
			kept: []string{"compute.firewalls.get", "compute.firewalls.list",
				"compute.networks.delete", "compute.subnetworks.create", "compute.routes.delete"},
		},
		{
			// Neither basic role mints tokens for, or signs as, a service
			// account; Owner (Legacy) and Editor (Legacy) are not listed
			// for any of the five. Owner keeps actAs, which it does have.
			role:   "roles/owner",
			source: "https://docs.cloud.google.com/iam/docs/roles-permissions/iam",
			denied: []string{"iam.serviceAccounts.getAccessToken", "iam.serviceAccounts.getOpenIdToken",
				"iam.serviceAccounts.signJwt", "iam.serviceAccounts.signBlob",
				"iam.serviceAccounts.implicitDelegation"},
			kept: []string{"iam.serviceAccounts.actAs", "iam.serviceAccounts.delete",
				"iam.serviceAccountKeys.create", "resourcemanager.projects.setIamPolicy"},
		},
		{
			role:   "roles/editor",
			source: "https://docs.cloud.google.com/iam/docs/roles-permissions/iam",
			denied: []string{"iam.serviceAccounts.getAccessToken", "iam.serviceAccounts.getOpenIdToken",
				"iam.serviceAccounts.signJwt", "iam.serviceAccounts.signBlob",
				"iam.serviceAccounts.implicitDelegation"},
			kept: []string{"iam.serviceAccounts.actAs", "iam.serviceAccounts.delete",
				"iam.serviceAccountKeys.create"},
		},
		{
			// Deleting a project is Owner's alone.
			role:   "roles/editor",
			source: "https://docs.cloud.google.com/iam/docs/roles-permissions/resourcemanager",
			denied: []string{"resourcemanager.projects.delete"},
			kept:   []string{"resourcemanager.projects.get"},
		},
		{
			role:   "roles/owner",
			source: "https://docs.cloud.google.com/iam/docs/roles-permissions/resourcemanager",
			kept:   []string{"resourcemanager.projects.delete"},
		},
		{
			// Custom roles are created and updated by Owner (Legacy), not
			// Editor (Legacy): the entries list Admin, Owner (Legacy), IAM
			// Admin, Role Administrator and Organization Role Administrator.
			role:   "roles/editor",
			source: "https://docs.cloud.google.com/iam/docs/roles-permissions/iam",
			denied: []string{"iam.roles.create", "iam.roles.update"},
		},
		{
			role:   "roles/owner",
			source: "https://docs.cloud.google.com/iam/docs/roles-permissions/iam",
			kept:   []string{"iam.roles.create", "iam.roles.update"},
		},
		{
			// The published entry for storage.objects.delete lists no
			// basic role; bucket deletion stays with both.
			role:   "roles/owner",
			source: "https://docs.cloud.google.com/iam/docs/roles-permissions/storage",
			denied: []string{"storage.objects.delete"},
			kept:   []string{"storage.buckets.delete"},
		},
		{
			role:   "roles/editor",
			source: "https://docs.cloud.google.com/iam/docs/roles-permissions/storage",
			denied: []string{"storage.objects.delete"},
			kept:   []string{"storage.buckets.delete"},
		},
	} {
		for _, p := range tc.denied {
			if roleGrants(tc.role, p) {
				t.Errorf("%s grants %s; Google's published role does not (%s, read 2026-12-04)",
					tc.role, p, tc.source)
			}
		}
		for _, p := range tc.kept {
			if !roleGrants(tc.role, p) {
				t.Errorf("%s does not grant %s; Google's published role does (%s, read 2026-12-04)",
					tc.role, p, tc.source)
			}
		}
	}
}

// The setIamPolicy audit above, extended to the other permissions where an
// over-broad wildcard does real harm: acting as or minting credentials for a
// service account, deleting things, writing instance metadata (which is how
// SSH keys reach an instance), cluster credentials, custom roles and deleting
// the project.
//
// googleGrants declares, for EVERY bundled role, which of auditProbes
// Google's published definition holds; every probe a role does not list must
// be refused. That makes it two-sided without a scoping heuristic: a probe
// outside a role's service is simply one Google's list does not have. A role
// with no entry fails the test, so a role added later is examined before
// anyone thinks about it.
//
// Source: Google's role pages, read verbatim on 2026-12-04 at
// https://docs.cloud.google.com/iam/docs/roles-permissions/{iam, compute,
// container, storage, pubsub, run, cloudfunctions, resourcemanager}.
// Predefined roles were read from their full permission lists; the basic
// roles from each permission's "included in roles" entry, where they appear
// as Owner (Legacy), Editor (Legacy) and Viewer (Legacy). Every permission
// Nimbus asks for is in testdata/iam_checked.json since 2026-12-12; that
// reading corrected three of the pairs below.
var auditProbes = []string{
	"iam.serviceAccounts.actAs",
	"iam.serviceAccounts.getAccessToken",
	"iam.serviceAccounts.getOpenIdToken",
	"iam.serviceAccounts.signJwt",
	"iam.serviceAccounts.signBlob",
	"iam.serviceAccounts.implicitDelegation",
	"iam.serviceAccounts.delete",
	"iam.serviceAccountKeys.create",
	"iam.roles.create",
	"iam.roles.update",
	"resourcemanager.projects.delete",
	"compute.instances.delete",
	"compute.networks.delete",
	"compute.subnetworks.delete",
	"compute.firewalls.delete",
	"compute.routes.delete",
	"compute.routers.delete",
	"compute.instances.setMetadata",
	"compute.projects.setCommonInstanceMetadata",
	"container.clusters.delete",
	"container.clusters.getCredentials",
	"storage.buckets.delete",
	"storage.objects.delete",
	"pubsub.topics.delete",
	"pubsub.subscriptions.delete",
	"run.services.delete",
	"cloudfunctions.functions.delete",
}

var computeWrites = []string{
	"compute.instances.delete", "compute.networks.delete", "compute.subnetworks.delete",
	"compute.firewalls.delete", "compute.routes.delete", "compute.routers.delete",
	"compute.instances.setMetadata", "compute.projects.setCommonInstanceMetadata",
}

// Owner and Editor hold the same probes except that only Owner creates and
// updates custom roles and deletes the project. Neither mints tokens or signs
// as an account, and neither deletes objects -- storage.objects.delete lists
// no basic role.
var editorProbes = append([]string{
	"iam.serviceAccounts.actAs", "iam.serviceAccounts.delete", "iam.serviceAccountKeys.create",
	"container.clusters.delete", "container.clusters.getCredentials",
	"storage.buckets.delete",
	"pubsub.topics.delete", "pubsub.subscriptions.delete",
	"run.services.delete", "cloudfunctions.functions.delete",
}, computeWrites...)

var googleGrants = map[string][]string{
	"roles/owner": append([]string{"iam.roles.create", "iam.roles.update",
		"resourcemanager.projects.delete"}, editorProbes...),
	"roles/editor": editorProbes,
	"roles/viewer": nil,

	// Manages accounts, does not act as them or hold their keys.
	"roles/iam.serviceAccountAdmin": {"iam.serviceAccounts.delete"},
	// Holds keys, does not delete accounts or act as them.
	"roles/iam.serviceAccountKeyAdmin": {"iam.serviceAccountKeys.create"},

	"roles/storage.admin":         {"storage.buckets.delete", "storage.objects.delete"},
	"roles/storage.objectAdmin":   {"storage.objects.delete"},
	"roles/storage.objectViewer":  nil,
	"roles/storage.objectCreator": nil,

	// Compute Admin has no iam.* permission at all, so it does not actAs.
	"roles/compute.admin": computeWrites,
	// Network Admin's firewall permissions are read-only, and it touches
	// neither instances nor metadata.
	"roles/compute.networkAdmin": {"compute.networks.delete", "compute.subnetworks.delete",
		"compute.routes.delete", "compute.routers.delete"},
	"roles/compute.viewer": nil,
	// Instance Admin (v1): "Full control of Compute Engine instances,
	// instance groups, disks, snapshots, and images. Read access to all
	// Compute Engine networking resources." So it deletes an instance and
	// sets its metadata, and does NOT delete a network, a subnetwork, a
	// firewall, a route or a router -- which is the read-only half of that
	// sentence, and the half a wildcard would get wrong. It holds no `iam.*`
	// permission, so it does not actAs or mint tokens.
	"roles/compute.instanceAdmin.v1": {"compute.instances.delete",
		"compute.instances.setMetadata", "compute.projects.setCommonInstanceMetadata"},

	"roles/container.admin":  {"container.clusters.delete", "container.clusters.getCredentials"},
	"roles/container.viewer": nil,
	// Developer works inside clusters and does not delete them or fetch
	// their credentials; clusterViewer only reaches them.
	"roles/container.developer":     nil,
	"roles/container.clusterViewer": nil,

	"roles/pubsub.admin":     {"pubsub.topics.delete", "pubsub.subscriptions.delete"},
	"roles/pubsub.publisher": nil,

	"roles/run.admin":  {"run.services.delete"},
	"roles/run.viewer": nil,

	// A second generation function is a Cloud Run service, so both hold
	// Cloud Run's permissions too (row read 2026-12-12).
	"roles/cloudfunctions.admin":     {"cloudfunctions.functions.delete", "run.services.delete"},
	"roles/cloudfunctions.developer": {"cloudfunctions.functions.delete", "run.services.delete"},
	"roles/cloudfunctions.viewer":    nil,

	// Added 2026-12-24, computed from each permission's own row.
	"roles/run.invoker":                          nil,
	"roles/run.developer":                        {"run.services.delete"},
	"roles/run.jobsExecutor":                     nil,
	"roles/run.jobsExecutorWithOverrides":        nil,
	"roles/run.servicesInvoker":                  nil,
	"roles/iam.serviceAccountUser":               {"iam.serviceAccounts.actAs"},
	"roles/iam.serviceAccountTokenCreator":       {"iam.serviceAccounts.getAccessToken", "iam.serviceAccounts.getOpenIdToken", "iam.serviceAccounts.signJwt", "iam.serviceAccounts.signBlob", "iam.serviceAccounts.implicitDelegation"},
	"roles/iam.serviceAccountOpenIdTokenCreator": {"iam.serviceAccounts.getOpenIdToken"},
	"roles/iam.workloadIdentityUser":             {"iam.serviceAccounts.getAccessToken", "iam.serviceAccounts.getOpenIdToken"},
	"roles/iam.workloadIdentityPoolAdmin":        nil,
	"roles/iam.workloadIdentityPoolViewer":       nil,
	"roles/pubsub.subscriber":                    nil,
	"roles/pubsub.editor":                        {"pubsub.topics.delete", "pubsub.subscriptions.delete"},
	"roles/pubsub.viewer":                        nil,
	"roles/cloudkms.admin":                       nil,
	"roles/cloudkms.cryptoKeyEncrypterDecrypter": nil,
	"roles/cloudkms.cryptoKeyEncrypter":          nil,
	"roles/cloudkms.cryptoKeyDecrypter":          nil,
	"roles/cloudkms.viewer":                      nil,
	"roles/storage.objectUser":                   {"storage.objects.delete"},
	"roles/storage.legacyBucketReader":           nil,
	"roles/storage.legacyBucketWriter":           {"storage.objects.delete"},
	"roles/storage.legacyBucketOwner":            {"storage.objects.delete"},
	"roles/storage.legacyObjectReader":           nil,
	"roles/storage.legacyObjectOwner":            nil,
	"roles/storage.bucketViewer":                 nil,
	"roles/cloudfunctions.invoker":               nil,
	"roles/resourcemanager.projectIamAdmin":      nil,
}

func TestEveryBundledRoleMatchesGooglesListOnTheAuditedPermissions(t *testing.T) {
	var undeclared []string
	for name := range gcpRoles {
		if _, ok := googleGrants[name]; !ok {
			undeclared = append(undeclared, name)
		}
	}
	sort.Strings(undeclared)
	if len(undeclared) > 0 {
		t.Errorf("these roles have no declaration in googleGrants:\n  %s\n\n"+
			"add each from Google's published list -- a role nobody declared is a role "+
			"nobody checked", strings.Join(undeclared, "\n  "))
	}
	known := map[string]bool{}
	for _, p := range auditProbes {
		known[p] = true
	}
	for name, grants := range googleGrants {
		if _, ok := gcpRoles[name]; !ok {
			t.Errorf("googleGrants declares %s, which is not in the catalogue", name)
			continue
		}
		want := map[string]bool{}
		for _, p := range grants {
			if !known[p] {
				t.Errorf("googleGrants[%s] lists %s, which is not an audit probe", name, p)
			}
			want[p] = true
		}
		for _, p := range auditProbes {
			got := roleGrants(name, p)
			if got && !want[p] {
				t.Errorf("%s grants %s; Google's published role does not (read 2026-12-04)", name, p)
			}
			if !got && want[p] {
				t.Errorf("%s does not grant %s; Google's published role does (read 2026-12-04)", name, p)
			}
		}
	}
}
