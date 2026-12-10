package gcp

import (
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// A trailing instance verb is a VERB, not a collection.
//
// `shapeOf` walks a Google path as scope segments followed by strictly
// alternating collection/name pairs, which is right for everything else
// and wrong for `instances/{name}/{verb}`: the verb became a collection
// with no name, so the verb-for-method rule made it `create` and every
// instance verb asked for `compute.<verb>.create`. Measured live with
// --enforce-iam on 2026-12-10, a caller holding `roles/compute.viewer`:
//
//	403 Permission 'compute.start.create' denied on resource (or it may
//	not exist). nothing grants compute.start.create on the project to
//	serviceAccount ...
//
// It survived because `roles/compute.admin` is `compute.*`, which matches
// the malformed name too -- so the one bundled role anybody would use for
// this passed, and nothing ever failed.
//
// It CANNOT be fixed by shape. `/instances/web/disks` has exactly the same
// shape and `disks` genuinely is a collection, so there is nothing in the
// path to tell them apart -- and guessing which segments are plural is the
// mistake authz_perm.go already records (a Cloud Run service named `s`
// came out as `run.s.list`). So it is a table, as `compositeCollections`
// already is, for the same stated reason: there is no rule.

// The RESOURCE matters as much as the permission. A verb reported "the
// project", so a binding scoped to one instance could never match it and
// a refusal named the wrong thing entirely.
func TestAnInstanceVerbActsOnTheInstanceNotTheProject(t *testing.T) {
	for _, verb := range instanceVerbNames() {
		path := "/compute/v1/projects/p/zones/z/instances/web/" + verb
		r := httptest.NewRequest("POST", path, nil)
		got, resource := permissionFor(r, pathParts(path))
		if want := "compute.instances." + verb; got != want {
			t.Errorf("%s derives %q, want %q", verb, got, want)
		}
		if resource != "web" {
			t.Errorf("%s acts on %q, want the instance \"web\"", verb, resource)
		}
	}
}

// A nested COLLECTION of the same shape must stay a collection, which is
// the case that rules a shape-based fix out.
func TestANestedCollectionIsStillACollection(t *testing.T) {
	cases := []struct{ method, path, want, resource string }{
		// `/instances/web/disks` looks exactly like `/instances/web/stop`.
		{"GET", "/compute/v1/projects/p/zones/z/instances/web/disks",
			"compute.disks.list", "the project"},
		{"GET", "/compute/v1/projects/p/zones/z/instances/web/disks/d",
			"compute.disks.get", "d"},
		// And the instance's own calls are unchanged.
		{"GET", "/compute/v1/projects/p/zones/z/instances", "compute.instances.list", "the project"},
		{"GET", "/compute/v1/projects/p/zones/z/instances/web", "compute.instances.get", "web"},
		{"DELETE", "/compute/v1/projects/p/zones/z/instances/web", "compute.instances.delete", "web"},
		{"POST", "/compute/v1/projects/p/zones/z/instances", "compute.instances.create", "the project"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, c.path, nil)
		got, resource := permissionFor(r, pathParts(c.path))
		if got != c.want || resource != c.resource {
			t.Errorf("%s %s -> %q on %q, want %q on %q",
				c.method, c.path, got, resource, c.want, c.resource)
		}
	}
}

// Every verb the instance router answers must be in the table, or it
// derives a permission no role grants and the bug is back for that one.
// Read from instance.go's own dispatch, so adding a verb there without a
// table entry fails here rather than in somebody's apply.
func TestEveryRoutedInstanceVerbHasAPermission(t *testing.T) {
	routed := routedInstanceVerbs(t)
	if len(routed) < 7 {
		t.Fatalf("only %d routed instance verbs found (%v); the reader is wrong, not the code",
			len(routed), routed)
	}
	for _, verb := range routed {
		path := "/compute/v1/projects/p/zones/z/instances/web/" + verb
		r := httptest.NewRequest("POST", path, nil)
		got, _ := permissionFor(r, pathParts(path))
		if want := "compute.instances." + verb; got != want {
			t.Errorf("the router answers %q but it derives %q, want %q -- add it to "+
				"instanceVerbs in authz_perm.go", verb, got, want)
		}
	}
}

// instanceVerbNames reads the PRODUCTION table, so the test cannot drift
// from it: a verb added there is covered here without being retyped.
func instanceVerbNames() []string {
	var out []string
	for key := range resourceVerbs {
		if v, ok := strings.CutPrefix(key, "instances/"); ok {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// routedInstanceVerbs reads instance.go's own dispatch, the way
// TestEverySpecTypeHasABadge and TestEveryModuleImportResolves read source
// -- a claim with no test behind it is a claim that will drift, and the
// claim here is that the table covers every verb the router answers.
//
// Two dispatch shapes to read: the per-verb cases in ServeHTTP
// (`case verb == "setMetadata" && ...`) and the switch inside
// instanceVerb (`case "stop", "start", "reset":`).
func routedInstanceVerbs(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("instance.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`verb == "([A-Za-z]+)"`).FindAllStringSubmatch(string(src), -1) {
		seen[m[1]] = true
	}
	// The lifecycle switch, whose arm lists three verbs on one line.
	if m := regexp.MustCompile(`(?m)^\tcase "stop".*$`).FindString(string(src)); m != "" {
		for _, q := range regexp.MustCompile(`"([a-z]+)"`).FindAllStringSubmatch(m, -1) {
			seen[q[1]] = true
		}
	}
	var out []string
	for v := range seen {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
