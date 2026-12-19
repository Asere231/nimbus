package azure

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Six settings of blobServices/default switch on something Nimbus does not
// do. Measured 2026-12-19 before this, over ARM and with azurerm 4.81.0: every
// one answered 200 and was echoed back, the next plan was clean, and nothing
// was kept, tracked or restorable.
func TestTurningOnABlobFeatureNimbusDoesNotHaveIsRefused(t *testing.T) {
	srv, _, acct := storageAccessServer(t, "")
	id := acct + "/blobServices/default"
	props := func() map[string]any {
		code, body := do(t, srv, http.MethodGet, id, nil)
		if code != 200 {
			t.Fatalf("GET = %d %v", code, body)
		}
		return body["properties"].(map[string]any)
	}
	before := props()
	for setting, on := range map[string]any{
		"isVersioningEnabled":            true,
		"deleteRetentionPolicy":          map[string]any{"enabled": true, "days": 7},
		"containerDeleteRetentionPolicy": map[string]any{"enabled": true, "days": 7},
		"changeFeed":                     map[string]any{"enabled": true},
		"restorePolicy":                  map[string]any{"enabled": true, "days": 5},
		"lastAccessTimeTrackingPolicy":   map[string]any{"enable": true},
	} {
		for _, method := range []string{http.MethodPut, http.MethodPatch} {
			code, body := do(t, srv, method, id, map[string]any{"properties": map[string]any{setting: on}})
			if code != 400 || !strings.Contains(fmt.Sprint(body), setting) {
				t.Errorf("%s %s on = %d %v, want 400 naming it", method, setting, code, body)
			}
		}
	}
	if after := props(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("a refused write changed the settings:\n%v\n%v", before, after)
	}

	// What azurerm sends for an ordinary blob_properties block: everything
	// off, or null. It has to keep working.
	code, body := do(t, srv, http.MethodPut, id, map[string]any{"properties": map[string]any{
		"isVersioningEnabled": false, "deleteRetentionPolicy": map[string]any{"enabled": false},
		"containerDeleteRetentionPolicy": map[string]any{"enabled": false}, "changeFeed": map[string]any{"enabled": false},
		"restorePolicy": nil, "lastAccessTimeTrackingPolicy": map[string]any{"enable": false},
		"cors": map[string]any{"corsRules": []any{map[string]any{"maxAgeInSeconds": 5}}}}})
	if code != 200 || !strings.Contains(fmt.Sprint(body), "maxAgeInSeconds") {
		t.Errorf("everything off = %d %v, want 200 with the CORS rule kept", code, body)
	}
}
