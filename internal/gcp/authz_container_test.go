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
//
// 2026-12-11: the WHOLE page (1,521,684 characters, per-permission section
// from offset 139,929) was fetched raw and every `container.<resource>.get<X>`
// row other than plain `get` was read -- 31 rows. Viewer (Legacy) is listed
// on all of them except container.deployments.getScale (offset 501,344) and
// container.clusters.getCredentials (offset 301,637). Only getLogs needed a
// catalogue change: in-cluster a status or scale read accepts getStatus or
// getScale OR plain get (gke_access_map.go), and viewer's `*.get` already
// passes those, so viewer's catalogue does not name the 25 getStatus rows or
// the three getScale rows Google lists for it. That changes nothing a viewer
// can do; it is recorded rather than transcribed, as the basic roles are
// approximations.
// containerRow is one audited permission: what GOOGLE lists, what NIMBUS
// grants, and where the verdict came from. The two differ only where a
// divergence is recorded with its reason, which is what keeps this a record
// of measurement rather than a record of the code's current behaviour.
type containerRow struct {
	role, permission string
	google           bool   // does Google's row list this basic role?
	nimbus           bool   // does Nimbus grant it? differs only if diverges != ""
	diverges         string // why, when Nimbus deliberately does not match
}

const (
	containerRowsURL  = "docs.cloud.google.com/iam/docs/roles-permissions/container"
	containerRowsRead = "2026-12-09, pods rows 2026-12-10, every get<X> row 2026-12-11"
)

var basicRoleContainerGrants = []containerRow{
	// Google lists Owner (Legacy) and Editor (Legacy) for all five secrets
	// permissions, and NOT Viewer (Legacy). That asymmetry is the finding:
	// the brief for this work said viewer AND editor over-grant in-cluster,
	// and only viewer did.
	{"roles/viewer", "container.secrets.get", false, false, ""},
	{"roles/viewer", "container.secrets.list", false, false, ""},
	{"roles/viewer", "container.secrets.create", false, false, ""},
	{"roles/viewer", "container.secrets.update", false, false, ""},
	{"roles/viewer", "container.secrets.delete", false, false, ""},

	// Editor really does hold them, so narrowing editor would introduce an
	// UNDER-grant to fix a claim the measurement contradicts. These rows are
	// the positive half that stops a later tidy-up from "fixing" it.
	{"roles/editor", "container.secrets.get", true, true, ""},
	{"roles/editor", "container.secrets.list", true, true, ""},
	{"roles/editor", "container.secrets.create", true, true, ""},
	{"roles/editor", "container.secrets.update", true, true, ""},
	{"roles/editor", "container.secrets.delete", true, true, ""},
	{"roles/owner", "container.secrets.get", true, true, ""},

	// Rows where Viewer (Legacy) IS listed. These make the exclusion
	// provably not too wide: a fix that cut container.* away from viewer, or
	// excluded more than secrets, fails here.
	{"roles/viewer", "container.clusters.list", true, true, ""},
	{"roles/viewer", "container.configMaps.get", true, true, ""},
	{"roles/viewer", "container.serviceAccounts.get", true, true, ""},
	{"roles/viewer", "container.serviceAccounts.list", true, true, ""},
	{"roles/viewer", "container.limitRanges.get", true, true, ""},
	{"roles/viewer", "container.limitRanges.list", true, true, ""},
	{"roles/viewer", "container.componentStatuses.get", true, true, ""},
	{"roles/viewer", "container.managedCertificates.get", true, true, ""},
	{"roles/viewer", "container.managedCertificates.list", true, true, ""},

	// The pods rows, read 2026-12-10. Viewer (Legacy) is listed for get,
	// list and getLogs, and NOT for exec, create, delete, portForward,
	// proxy, update or updateStatus -- so a basic viewer may read a pod and
	// may not get a shell in it, which is the distinction that matters.
	{"roles/viewer", "container.pods.get", true, true, ""},
	{"roles/viewer", "container.pods.list", true, true, ""},
	{"roles/viewer", "container.pods.exec", false, false, ""},
	{"roles/viewer", "container.pods.create", false, false, ""},
	{"roles/viewer", "container.pods.delete", false, false, ""},
	{"roles/viewer", "container.pods.portForward", false, false, ""},
	{"roles/viewer", "container.pods.update", false, false, ""},
	{"roles/editor", "container.pods.exec", true, true, ""},

	// Viewer reads pod logs. This row was the table's one recorded
	// divergence from 2026-12-10 to 2026-12-11: Google lists Viewer (Legacy)
	// for container.pods.getLogs (row at offset 991,130 of the page, read
	// 2026-12-11), and viewer's `*.get`/`*.list` patterns do not match
	// `.getLogs`, so a basic viewer was refused `kubectl logs` naming
	// container.pods.getLogs. Fixed by ENUMERATING the one permission in the
	// catalogue rather than widening a pattern -- see the two rows below.
	{"roles/viewer", "container.pods.getLogs", true, true, ""},

	// The two `get<X>` rows that do NOT list Viewer (Legacy), out of all 31
	// on the page (read in full 2026-12-11). They are why the getLogs fix
	// enumerates instead of widening: `*.get*` or `container.*.get*` would
	// match both, granting a viewer the scale of a Deployment and a
	// cluster's credentials, which Google does not. A later widening fails
	// here before it ships.
	{"roles/viewer", "container.deployments.getScale", false, false, ""},
	{"roles/viewer", "container.clusters.getCredentials", false, false, ""},
}

// Two-sided, as the setIamPolicy guard is: a role that grants an in-cluster
// permission Google does not list for it is an over-grant, and one that
// fails to grant a permission Google DOES list is a role that cannot do its
// job -- the fault Key Vault Reader had.
func TestTheBasicRolesMatchGooglesContainerRows(t *testing.T) {
	for _, tc := range basicRoleContainerGrants {
		got := roleGrants(tc.role, tc.permission)
		if got == tc.nimbus {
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

// Every divergence from Google is DECLARED, so one cannot appear quietly and
// one cannot be resolved without saying so.
//
// This is the half of the audit that outlives it. The catalogues are
// transcriptions, so they drift as Google revises a role -- and the drift
// gap CANNOT be closed in this repo: a test may not reach the network, so
// nothing here can notice Google changing a row. What is achievable is to
// make the transcription checkable: the table above is the single source of
// truth, carrying the role, the permission, Google's verdict, Nimbus's and
// the source with its read date, and the catalogue cannot diverge from it
// without failing. A future reader re-reads the URL, updates the rows, and
// the tests say whether the catalogue still agrees.
func TestEveryDivergenceFromGoogleIsDeclared(t *testing.T) {
	// Exactly the divergences expected today. Adding one requires adding it
	// here; fixing one requires removing it.
	// Empty since 2026-12-11, when the one recorded divergence (viewer and
	// container.pods.getLogs) was fixed.
	wantDiverging := map[string]bool{}

	seen := map[string]bool{}
	for _, tc := range basicRoleContainerGrants {
		key := tc.role + " " + tc.permission
		declared := tc.diverges != ""
		if declared != (tc.google != tc.nimbus) {
			t.Errorf("%s: the google and nimbus columns %s, but diverges is %q -- a divergence "+
				"must carry its reason, and a row with a reason must actually diverge",
				key, map[bool]string{true: "differ", false: "agree"}[tc.google != tc.nimbus], tc.diverges)
		}
		if !declared {
			continue
		}
		seen[key] = true
		if !wantDiverging[key] {
			t.Errorf("%s diverges from Google and is not in wantDiverging -- a new divergence "+
				"must be a deliberate decision, not a quiet one:\n  %s", key, tc.diverges)
		}
		t.Logf("recorded divergence: %s -- %s", key, tc.diverges)
	}
	for key := range wantDiverging {
		if !seen[key] {
			t.Errorf("%s is listed as diverging but the table no longer says so -- if it was "+
				"fixed, remove it from wantDiverging", key)
		}
	}
}

// The table must name its source and read date, because a transcription
// whose provenance is lost cannot be re-audited -- and re-auditing by hand
// is the only drift detection available offline.
func TestTheContainerTableRecordsItsProvenance(t *testing.T) {
	if !strings.Contains(containerRowsURL, "roles-permissions/container") {
		t.Errorf("the source URL does not name Google's container permissions page: %q", containerRowsURL)
	}
	if !strings.Contains(containerRowsRead, "2026-12-") {
		t.Errorf("the read date is not recorded: %q", containerRowsRead)
	}
	if len(basicRoleContainerGrants) < 20 {
		t.Errorf("the table has only %d rows; the audit read more than that",
			len(basicRoleContainerGrants))
	}
}
