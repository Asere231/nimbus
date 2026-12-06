package azure

import "testing"

// A resource's `type` answers with the casing its hook is registered under,
// whatever casing the request path used. Real ARM corrects it itself:
// Microsoft's trafficmanager 2022-04-01 examples (azure-rest-api-specs at
// 8e8e976d -- Profile-GET-WithEndpoints, Profile-PUT-NoEndpoints,
// Profile-GET-ByResourceGroup) answer `Microsoft.Network/trafficManagerProfiles`
// and `.../trafficManagerProfiles/externalEndpoints` although the spec's own
// path, and az's azure-mgmt-trafficmanager 1.0.0, send `trafficmanagerprofiles`.
// Measured 2026-12-06 with az 2.90.0 before the fix: `az network
// traffic-manager profile create` and `az resource show` both read
// `Microsoft.Network/trafficmanagerprofiles`.
//
// Only the top-level type (namespace and first type segment) is corrected,
// and only for a hooked type: Bryan's scope (option B). The id keeps the
// path's casing -- a separate finding, deliberately left for its own job --
// and a type no hook knows is answered as sent.
func TestATypeAnswersWithItsRegisteredCasingWhateverThePathSent(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := sub + "/resourceGroups/rg-tmcase"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})

	cases := []struct {
		name, path, wantType string
		body                 map[string]any
	}{
		{"profile, the path az sends",
			rg + "/providers/Microsoft.Network/trafficmanagerprofiles/tm-az",
			"Microsoft.Network/trafficManagerProfiles",
			map[string]any{"location": "global", "properties": map[string]any{"trafficRoutingMethod": "Priority"}}},
		{"endpoint under it",
			rg + "/providers/Microsoft.Network/trafficmanagerprofiles/tm-az/externalEndpoints/ep1",
			"Microsoft.Network/trafficManagerProfiles/externalEndpoints",
			map[string]any{"properties": map[string]any{"target": "www.example.com", "priority": 1}}},
		{"namespace lower-cased too",
			rg + "/providers/microsoft.network/TRAFFICMANAGERPROFILES/tm-shout",
			"Microsoft.Network/trafficManagerProfiles",
			map[string]any{"location": "global", "properties": map[string]any{}}},
		{"the canonical path, what azurerm sends",
			rg + "/providers/Microsoft.Network/trafficManagerProfiles/tm-tf",
			"Microsoft.Network/trafficManagerProfiles",
			map[string]any{"location": "global", "properties": map[string]any{}}},
		{"a type no hook knows is answered as sent",
			rg + "/providers/Microsoft.Contoso/widgetthings/w1",
			"Microsoft.Contoso/widgetthings",
			map[string]any{"location": "eastus", "properties": map[string]any{}}},
	}
	for _, c := range cases {
		code, put := do(t, srv, "PUT", c.path, c.body)
		if code != 200 && code != 201 && code != 202 {
			t.Fatalf("%s: PUT = %d: %v", c.name, code, put)
		}
		if got := str(put["type"]); got != c.wantType {
			t.Errorf("%s: the PUT answers type %q, want %q", c.name, got, c.wantType)
		}
		_, got := do(t, srv, "GET", c.path, nil)
		if typ := str(got["type"]); typ != c.wantType {
			t.Errorf("%s: a GET answers type %q, want %q", c.name, typ, c.wantType)
		}
		// The id keeps the casing the path was created with (Bryan: a
		// separate finding, not this job's).
		if id := str(got["id"]); id != c.path {
			t.Errorf("%s: the id is %q, want it unchanged as %q", c.name, id, c.path)
		}
	}
}
