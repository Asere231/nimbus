package gcp

import (
	"sort"
	"strings"
	"testing"
)

// What the BASIC roles grant in the in-cluster path, measured against
// Google's own per-permission rows rather than against the sentence "viewer
// is read-only".
//
// Why this matters here and not for an ordinary permission: GKE's in-cluster
// authorization webhook turns a Kubernetes request into
// `container.<resource>.<action>` (see gke_access_map.go) and asks IAM. So
// `roles/viewer`'s `*.get` is not a harmless extra `get` -- it is read access
// to every Secret in every cluster in the project. `roles/container.viewer`
// already carries `Excluded: ["container.secrets.*"]` for exactly this
// reason; the BASIC viewer did not, which is the over-grant this table fixes.
//
// SOURCE for every row: the per-permission section of
// docs.cloud.google.com/iam/docs/roles-permissions/container, read
// 2026-12-09. On that page each permission has a heading
// "#### `container.<resource>.<verb>`" followed by the roles that include it,
// and the basic roles appear there as "Owner (Legacy)" (`roles/owner`),
// "Editor (Legacy)" (`roles/editor`) and "Viewer (Legacy)"
// (`roles/viewer`) -- NOT in the per-role blocks earlier in the page, where
// "Editor" is the PREDEFINED Kubernetes Engine Editor
// (`roles/container.editor`), a different role. Confusing those two is the
// trap this measurement had to avoid: an earlier pass read "Editor" beside
// container.pods.exec in a per-role block and it said nothing about the
// basic role.
//
// COVERAGE, stated rather than implied: that page is 1,521,684 characters
// and roughly 235k of it was read verbatim, at offsets 0-120k, 300k-340k,
// 700k-740k and 1,185k-1,240k. Every row below was read in that text. The
// `container.pods.*` rows were NOT reached, so what the basic roles grant
// for `container.pods.exec` and `container.pods.getLogs` is unaudited and is
// recorded as such in docs/ROADMAP.md -- not guessed at here.
var basicRoleContainerGrants = []struct {
	role, permission string
	grants           bool
}{
	// Google lists Owner (Legacy) and Editor (Legacy) for all five secrets
	// permissions, and NOT Viewer (Legacy). That asymmetry is the finding:
	// the brief for this work said viewer AND editor over-grant in-cluster,
	// and only viewer does.
	{"roles/viewer", "container.secrets.get", false},
	{"roles/viewer", "container.secrets.list", false},
	{"roles/viewer", "container.secrets.create", false},
	{"roles/viewer", "container.secrets.update", false},
	{"roles/viewer", "container.secrets.delete", false},

	// Editor really does hold them, so narrowing editor would introduce an
	// UNDER-grant to fix a claim the measurement contradicts. These rows
	// are the positive half that stops a later tidy-up from "fixing" it.
	{"roles/editor", "container.secrets.get", true},
	{"roles/editor", "container.secrets.list", true},
	{"roles/editor", "container.secrets.create", true},
	{"roles/editor", "container.secrets.update", true},
	{"roles/editor", "container.secrets.delete", true},
	{"roles/owner", "container.secrets.get", true},

	// And the rows where Viewer (Legacy) IS listed. These are what make the
	// exclusion provably not too wide: a fix that cut `container.*` away
	// from viewer, or excluded more than secrets, fails here.
	{"roles/viewer", "container.clusters.list", true},
	{"roles/viewer", "container.configMaps.get", true},
	{"roles/viewer", "container.serviceAccounts.get", true},
	{"roles/viewer", "container.serviceAccounts.list", true},
	{"roles/viewer", "container.limitRanges.get", true},
	{"roles/viewer", "container.limitRanges.list", true},
	{"roles/viewer", "container.componentStatuses.get", true},
	{"roles/viewer", "container.managedCertificates.get", true},
	{"roles/viewer", "container.managedCertificates.list", true},
}

// Two-sided, as the setIamPolicy guard is: a role that grants an in-cluster
// permission Google does not list for it is an over-grant, and one that
// fails to grant a permission Google DOES list is a role that cannot do its
// job -- the fault Key Vault Reader had.
func TestTheBasicRolesMatchGooglesContainerRows(t *testing.T) {
	for _, tc := range basicRoleContainerGrants {
		got := roleGrants(tc.role, tc.permission)
		if got == tc.grants {
			continue
		}
		if got {
			t.Errorf("%s grants %s and Google does not list it -- in-cluster this is a real "+
				"capability, not a spare `get`: the webhook turns a Kubernetes request into "+
				"container.<resource>.<action>, so this grants that access in every cluster "+
				"in the project\n  patterns: %v\n  excluded: %v",
				tc.role, tc.permission, gcpRoles[tc.role].Permissions, gcpRoles[tc.role].Excluded)
			continue
		}
		t.Errorf("%s does NOT grant %s, which Google lists for it -- an exclusion that is too "+
			"wide leaves a role unable to do its job\n  patterns: %v\n  excluded: %v",
			tc.role, tc.permission, gcpRoles[tc.role].Permissions, gcpRoles[tc.role].Excluded)
	}
}

// Every basic role must appear in the table, so adding one later cannot
// leave it unexamined -- the same reason the setIamPolicy guard fails a role
// with no declaration.
func TestEveryBasicRoleIsDeclaredForTheContainerPath(t *testing.T) {
	declared := map[string]bool{}
	for _, tc := range basicRoleContainerGrants {
		declared[tc.role] = true
	}
	var missing []string
	for _, name := range []string{"roles/owner", "roles/editor", "roles/viewer"} {
		if _, ok := gcpRoles[name]; !ok {
			continue
		}
		if !declared[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("these basic roles have no in-cluster declaration:\n  %s\n\n"+
			"add a row from Google's per-permission rows -- a basic role is `*`-shaped, so "+
			"one nobody declared is one nobody checked", strings.Join(missing, "\n  "))
	}
}
