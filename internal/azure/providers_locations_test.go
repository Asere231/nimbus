package azure

import (
	"net/http"
	"strings"
	"testing"
)

// `az containerapp env create` and `az containerapp create` check the
// location against the PROVIDER listing before sending anything, and the
// listing carried no locations, so both failed against Nimbus. Measured with
// az 2.90.0 on 2026-12-11: `You cannot create a Containerapp environment in
// location eastus. List of eligible locations: .` and `Location 'eastus' is
// not currently supported.`
//
// az's check is containerapp/_utils.py `_ensure_location_allowed` (read
// 2026-12-11): it walks resourceTypes for the one whose `resource_type` is
// EXACTLY equal to the name it asks for -- "managedEnvironments",
// "containerApps", "jobs", "workspaces" -- with Python's ==, so the match is
// CASE-SENSITIVE, then compares format_location of each listed location
// (lower-cased, spaces and parentheses removed) with the one given. So
// locations alone would not have fixed it: Nimbus listed `managedenvironments`.
// ensureLocationAllowedLikeAz is that function.
func ensureLocationAllowedLikeAz(provider map[string]any, resourceType, location string) bool {
	format := func(s string) string {
		s = strings.ToLower(s)
		return strings.NewReplacer(" ", "", "(", "", ")", "").Replace(s)
	}
	var locs []any
	types, _ := provider["resourceTypes"].([]any)
	for _, it := range types {
		m, _ := it.(map[string]any)
		if str(m["resourceType"]) == resourceType { // exact, as az's ==
			locs, _ = m["locations"].([]any)
		}
	}
	for _, l := range locs {
		if format(str(l)) == format(location) {
			return true
		}
	}
	return false
}

func TestAzContainerAppLocationChecksPass(t *testing.T) {
	srv, _ := newTestServer(t)
	get := func(ns string) map[string]any {
		code, p := do(t, srv, http.MethodGet,
			"/subscriptions/"+DefaultSubscriptionID+"/providers/"+ns+"?api-version=2024-11-01", nil)
		if code != 200 {
			t.Fatalf("GET provider %s = %d %v", ns, code, p)
		}
		return p
	}
	app := get("Microsoft.App")
	law := get("Microsoft.OperationalInsights")

	for _, c := range []struct {
		provider     map[string]any
		resourceType string
	}{
		{app, "managedEnvironments"},
		{app, "containerApps"},
		{law, "workspaces"},
	} {
		for _, loc := range []string{"eastus", "East US", "westeurope"} {
			if !ensureLocationAllowedLikeAz(c.provider, c.resourceType, loc) {
				t.Errorf("az's location check refuses %q for %s", loc, c.resourceType)
			}
		}
		// A region Nimbus does not list is refused, as real Azure refuses
		// one a type is not offered in.
		if ensureLocationAllowedLikeAz(c.provider, c.resourceType, "mars") {
			t.Errorf("az's location check accepts mars for %s", c.resourceType)
		}
	}
}

// Every listed type carries the same locations `az account list-locations`
// shows, so there is one list of regions and not two that can drift.
func TestEveryListedTypeCarriesTheSubscriptionsLocations(t *testing.T) {
	srv, _ := newTestServer(t)
	code, list := do(t, srv, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID+"/providers?api-version=2024-11-01", nil)
	if code != 200 {
		t.Fatalf("GET providers = %d", code)
	}
	n := 0
	for _, p := range list["value"].([]any) {
		for _, it := range p.(map[string]any)["resourceTypes"].([]any) {
			m := it.(map[string]any)
			locs, _ := m["locations"].([]any)
			if len(locs) != len(locations) {
				t.Errorf("%s/%s lists %d locations, want the %d the subscription lists",
					p.(map[string]any)["namespace"], m["resourceType"], len(locs), len(locations))
			}
			n++
		}
	}
	if n == 0 {
		t.Fatal("no resource types listed at all")
	}
}
