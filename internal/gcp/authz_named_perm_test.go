package gcp

import (
	"net/http/httptest"
	"testing"
)

// Paths whose permission Google NAMES and the walk cannot derive.
//
// Measured 2026-12-10 and again 2026-12-11 from permissionFor:
// `.../operations/{op}/wait` derived `compute.wait.create` on "the
// project", a plain operation GET derived `compute.operations.get`, and
// Cloud Storage's bucket IAM sub-resource derived `storage.iam.list`,
// `storage.iam.create` and `storage.iam.get` on a resource called
// `testPermissions`. Under --enforce-iam the first is refused to everyone
// but a `compute.*` holder; the others survived only through wildcards.
//
// The names are Google's, from each method's own REST reference page, read
// 2026-12-11: zoneOperations/wait and zoneOperations/get both require
// `compute.zoneOperations.get` (regionOperations and globalOperations
// likewise, by scope); buckets/getIamPolicy requires
// `storage.buckets.getIamPolicy`, buckets/setIamPolicy
// `storage.buckets.setIamPolicy`, and buckets/testIamPermissions says
// "Permissions are not required for using this method".
func TestPathsGoogleNamesAPermissionFor(t *testing.T) {
	for _, c := range []struct{ method, path, want, resource string }{
		{"POST", "/compute/v1/projects/p/zones/us-central1-a/operations/op1/wait", "compute.zoneOperations.get", "op1"},
		{"GET", "/compute/v1/projects/p/zones/us-central1-a/operations/op1", "compute.zoneOperations.get", "op1"},
		{"POST", "/compute/v1/projects/p/regions/us-central1/operations/op1/wait", "compute.regionOperations.get", "op1"},
		{"GET", "/compute/v1/projects/p/regions/us-central1/operations/op1", "compute.regionOperations.get", "op1"},
		{"POST", "/compute/v1/projects/p/global/operations/op1/wait", "compute.globalOperations.get", "op1"},
		{"GET", "/compute/v1/projects/p/global/operations/op1", "compute.globalOperations.get", "op1"},
		// Listing, read 2026-12-11 from zoneOperations/list,
		// regionOperations/list, globalOperations/list and
		// globalOperations/aggregatedList: each requires its scope's
		// `.list`, and the aggregated list requires the GLOBAL one.
		{"GET", "/compute/v1/projects/p/zones/us-central1-a/operations", "compute.zoneOperations.list", "the project"},
		{"GET", "/compute/v1/projects/p/regions/us-central1/operations", "compute.regionOperations.list", "the project"},
		{"GET", "/compute/v1/projects/p/global/operations", "compute.globalOperations.list", "the project"},
		{"GET", "/compute/v1/projects/p/aggregated/operations", "compute.globalOperations.list", "the project"},
		{"GET", "/storage/v1/b/bk/iam", "storage.buckets.getIamPolicy", "bk"},
		{"PUT", "/storage/v1/b/bk/iam", "storage.buckets.setIamPolicy", "bk"},
		{"GET", "/storage/v1/b/bk/iam/testPermissions", "storage.buckets.testIamPermissions", "bk"},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		got, resource := permissionFor(r, pathParts(c.path))
		if got != c.want || resource != c.resource {
			t.Errorf("%s %s derives %q on %q, want %q on %q", c.method, c.path, got, resource, c.want, c.resource)
		}
	}
	// Neighbours that must keep deriving as before.
	for _, c := range []struct{ method, path, want string }{
		{"GET", "/storage/v1/b/bk", "storage.buckets.get"},
		{"GET", "/storage/v1/b/bk/o/iam", "storage.objects.get"},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		if got, _ := permissionFor(r, pathParts(c.path)); got != c.want {
			t.Errorf("%s %s derives %q, want %q (unchanged)", c.method, c.path, got, c.want)
		}
	}
}

// Compute Instance Admin (v1) holds get and list on all three operation
// scopes and nothing else of theirs: Google's role block on
// docs.cloud.google.com/iam/docs/roles-permissions/compute (fetched with
// curl, read 2026-12-11) names compute.{zone,region,global}Operations.get
// and .list. The catalogue had zoneOperations.* and globalOperations.* --
// which granted delete -- and no regionOperations at all, so a v1 caller
// was refused a regional wait, get and list. compute.viewer is the
// control: `compute.*.get`/`compute.*.list` already matched.
func TestTheOperationPermissionsMatchGooglesRoleBlocks(t *testing.T) {
	for _, scope := range []string{"zone", "region", "global"} {
		for _, verb := range []string{"get", "list"} {
			perm := "compute." + scope + "Operations." + verb
			for _, role := range []string{"roles/compute.instanceAdmin.v1", "roles/compute.viewer"} {
				if !roleGrants(role, perm) {
					t.Errorf("%s does not grant %s, which Google lists", role, perm)
				}
			}
		}
		if perm := "compute." + scope + "Operations.delete"; roleGrants("roles/compute.instanceAdmin.v1", perm) {
			t.Errorf("roles/compute.instanceAdmin.v1 grants %s, which Google does not list", perm)
		}
	}
}
