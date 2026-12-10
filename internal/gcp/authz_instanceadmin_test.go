package gcp

import "testing"

// roles/compute.instanceAdmin.v1, the role real configurations use to
// manage instances.
//
// It was not bundled, so under --enforce-iam it was refused with "Nimbus
// does not bundle the role roles/compute.instanceAdmin.v1" -- a second and
// separate problem from the malformed permission names, found in the same
// measurement. Bundling it is also what makes the derivation fix provable:
// of the three compute roles already bundled, only `compute.admin` should
// stop an instance (it is `compute.*`), so without a narrower role there is
// nothing to demonstrate the corrected permission with.
//
// The catalogue expresses a predefined role as the wildcard patterns it
// amounts to, and this one is an APPROXIMATION of a list of several
// hundred names, derived from Google's own description rather than
// transcribed. Verbatim, from
// docs.cloud.google.com/compute/docs/access/iam (read 2026-12-10):
//
//	"Full control of Compute Engine instances, instance groups, disks,
//	snapshots, and images. Read access to all Compute Engine networking
//	resources. If you grant a user this role only at an instance level,
//	then that user cannot create new instances."
//
// The seven instance verbs were each checked present in that role's own
// permission list, individually named rather than covered by a wildcard.
//
// `roles/compute.instanceAdmin` (beta) is a DIFFERENT role on the same
// page and is deliberately NOT bundled: how it differs from v1 could not
// be verified, and a role absent from the catalogue refuses and names
// itself, which is the honest answer.

// What the role must be able to do: every verb this project's own fix is
// about, plus the full control over instances its description claims.
func TestInstanceAdminV1CanWorkAnInstance(t *testing.T) {
	for _, verb := range instanceVerbNames() {
		p := "compute.instances." + verb
		if !roleGrants("roles/compute.instanceAdmin.v1", p) {
			t.Errorf("roles/compute.instanceAdmin.v1 does not grant %q, and Google's own "+
				"permission list for it names that permission individually", p)
		}
	}
	for _, p := range []string{
		"compute.instances.get", "compute.instances.list", "compute.instances.create",
		"compute.instances.delete", "compute.instances.update",
		// "instance groups, disks, snapshots, and images", full control.
		"compute.instanceGroups.create", "compute.instanceGroupManagers.update",
		"compute.disks.create", "compute.disks.delete",
		"compute.snapshots.create", "compute.images.delete",
		// "Read access to all Compute Engine networking resources."
		"compute.networks.get", "compute.subnetworks.list", "compute.firewalls.get",
	} {
		if !roleGrants("roles/compute.instanceAdmin.v1", p) {
			t.Errorf("roles/compute.instanceAdmin.v1 does not grant %q, which its description covers", p)
		}
	}
}

// And what it must NOT do, which is the half that makes the approximation
// worth pinning: networking is READ access in the description, so a write
// there would be an over-grant invented by a wildcard.
func TestInstanceAdminV1DoesNotAdministerNetworking(t *testing.T) {
	for _, p := range []string{
		"compute.networks.create", "compute.networks.delete", "compute.networks.update",
		"compute.subnetworks.create", "compute.firewalls.create", "compute.firewalls.delete",
		"compute.routes.create",
	} {
		if roleGrants("roles/compute.instanceAdmin.v1", p) {
			t.Errorf("roles/compute.instanceAdmin.v1 grants %q, but its description gives "+
				"networking as READ access only", p)
		}
	}
	// Nor anything outside Compute Engine.
	for _, p := range []string{"storage.buckets.get", "pubsub.topics.publish", "iam.roles.create"} {
		if roleGrants("roles/compute.instanceAdmin.v1", p) {
			t.Errorf("roles/compute.instanceAdmin.v1 grants %q, which is not a Compute permission", p)
		}
	}
}

// It DOES hand out access on an instance, and that is sourced rather than
// accidental: Google's permission list for the role contains
// `compute.instances.setIamPolicy`, quoted in the measurement beside
// `compute.instances.setLabels`. So it is declared in rolesThatGrantIAM --
// the guard that exists to make exactly this deliberate.
func TestInstanceAdminV1HandsOutAccessOnInstancesDeliberately(t *testing.T) {
	if !roleGrants("roles/compute.instanceAdmin.v1", "compute.instances.setIamPolicy") {
		t.Error("roles/compute.instanceAdmin.v1 does not grant compute.instances.setIamPolicy, " +
			"which Google's own permission list for it names")
	}
	if !rolesThatGrantIAM["roles/compute.instanceAdmin.v1"] {
		t.Error("roles/compute.instanceAdmin.v1 is not declared in rolesThatGrantIAM; it grants " +
			"setIamPolicy on instances and that must be a declared decision, not a surprise")
	}
}
