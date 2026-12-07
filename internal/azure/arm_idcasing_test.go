package azure

import (
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// A resource's id answers with its hooked provider-type segment in the
// hook's casing, decided once at CREATE. Microsoft's trafficmanager
// 2022-04-01 examples (azure-rest-api-specs at 8e8e976d --
// Profile-GET-WithEndpoints, Profile-PUT-NoEndpoints,
// Profile-GET-ByResourceGroup) hold 8 ids, all `trafficManagerProfiles`,
// while az's azure-mgmt-trafficmanager 1.0.0 creates through
// `trafficmanagerprofiles`. Measured 2026-12-06 with az 2.90.0 before the
// fix: the id az got back carried the lower-case segment.
//
// Bryan's option A: corrected at create, and stable after -- a resource
// stored with the old casing keeps it on a later write. The name keeps the
// path's casing, a type no hook knows is untouched, and the store finds the
// resource by either spelling because its key is lower-cased.
func TestAnIDTakesItsHookedTypeCasingAtCreate(t *testing.T) {
	srv, store := newTestServer(t)
	rg := sub + "/resourceGroups/rg-idcase"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	canon := rg + "/providers/Microsoft.Network/trafficManagerProfiles"

	cases := []struct {
		name, path, wantID string
		body               map[string]any
	}{
		{"profile, the path az sends",
			rg + "/providers/Microsoft.Network/trafficmanagerprofiles/TM-Mixed",
			canon + "/TM-Mixed",
			map[string]any{"location": "global", "properties": map[string]any{}}},
		{"endpoint under it, parent segment corrected, child as sent",
			rg + "/providers/Microsoft.Network/trafficmanagerprofiles/TM-Mixed/externalEndpoints/ep1",
			canon + "/TM-Mixed/externalEndpoints/ep1",
			map[string]any{"properties": map[string]any{"target": "www.example.com", "priority": 1}}},
		{"namespace lower-cased too",
			rg + "/providers/microsoft.network/TRAFFICMANAGERPROFILES/tm-shout",
			canon + "/tm-shout",
			map[string]any{"location": "global", "properties": map[string]any{}}},
		{"a type no hook knows is answered as sent",
			rg + "/providers/Microsoft.Contoso/widgetthings/w1",
			rg + "/providers/Microsoft.Contoso/widgetthings/w1",
			map[string]any{"location": "eastus", "properties": map[string]any{}}},
	}
	for _, c := range cases {
		code, put := do(t, srv, "PUT", c.path, c.body)
		if code != 200 && code != 201 && code != 202 {
			t.Fatalf("%s: PUT = %d: %v", c.name, code, put)
		}
		if id := str(put["id"]); id != c.wantID {
			t.Errorf("%s: the PUT answers id %q, want %q", c.name, id, c.wantID)
		}
		// Found by the id it was given AND by the path it was created at.
		for _, path := range []string{c.wantID, c.path} {
			code, got := do(t, srv, "GET", path, nil)
			if code != 200 {
				t.Errorf("%s: GET %s = %d", c.name, path, code)
				continue
			}
			if id := str(got["id"]); id != c.wantID {
				t.Errorf("%s: GET %s answers id %q, want %q", c.name, path, id, c.wantID)
			}
		}
		if r, err := store.Get(c.wantID); err != nil || r.ID != c.wantID {
			t.Errorf("%s: the stored resource's ID is %v (%v), want %q", c.name, r, err, c.wantID)
		}
	}
	// An EXTENSION resource on a profile az created through the lower-case
	// path keeps that scope as sent: the scope is another resource's id, and
	// only the resource's own type pair is this job's.
	scope := rg + "/providers/Microsoft.Network/trafficmanagerprofiles/TM-Mixed"
	diag := scope + "/providers/Microsoft.Insights/diagnosticSettings/d1"
	if code, put := do(t, srv, "PUT", diag, map[string]any{"properties": map[string]any{}}); code != 200 && code != 201 {
		t.Fatalf("diagnostic setting PUT = %d: %v", code, put)
	} else if id := str(put["id"]); id != diag {
		t.Errorf("an extension resource's scope was rewritten: id %q, want %q", id, diag)
	}

	// The endpoint's parent is the profile as it is now stored.
	if r, _ := store.Get(canon + "/TM-Mixed/externalEndpoints/ep1"); r == nil || r.ParentID != canon+"/TM-Mixed" {
		t.Errorf("the endpoint's ParentID is %v, want %q", r, canon+"/TM-Mixed")
	}

	// A resource stored before the fix keeps its id on a later write.
	old := rg + "/providers/Microsoft.Network/trafficmanagerprofiles/tm-old"
	store.Put(&core.Resource{Cloud: "azure", ID: old, Type: "Microsoft.Network/trafficManagerProfiles",
		Name: "tm-old", ParentID: rg,
		Body: []byte(`{"id":"` + old + `","name":"tm-old","type":"Microsoft.Network/trafficManagerProfiles","location":"global","properties":{"provisioningState":"Succeeded"}}`)})
	if code, put := do(t, srv, "PUT", old, map[string]any{"location": "global", "properties": map[string]any{}}); code != 200 && code != 201 {
		t.Fatalf("re-PUT of a pre-fix profile = %d: %v", code, put)
	} else if id := str(put["id"]); id != old {
		t.Errorf("a pre-fix profile's id moved on a later write: %q, want it stable as %q", id, old)
	}

	// And a delete by the corrected id removes it and its endpoint.
	if res := raw(t, srv, "DELETE", canon+"/TM-Mixed", ""); res.StatusCode != 200 && res.StatusCode != 204 {
		t.Errorf("DELETE by the corrected id = %d", res.StatusCode)
	}
	if store.Exists(canon + "/TM-Mixed/externalEndpoints/ep1") {
		t.Error("the endpoint survived its profile's delete")
	}
}
