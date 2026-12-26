package azure

import (
	"strings"
	"testing"
)

// A topic took one with 201 and it decided nothing, where a namespace refused
// it: measured with az rest on 2026-12-26.
func TestAPrivateEndpointConnectionIsRefusedOnEveryEventGridParent(t *testing.T) {
	s := lawServer(t, nil, "")
	putLaw(t, s, map[string]any{"location": "eastus"}) // makes the group
	for _, parent := range []string{"topics/t1", "domains/d1", "namespaces/ns1", "partnerNamespaces/p1"} {
		id := rgPath("rg") + "/providers/Microsoft.EventGrid/" + parent
		if code, out := doPath(t, s, "PUT", id+"?api-version=2025-02-15", map[string]any{"location": "eastus"}); code >= 300 && !strings.HasPrefix(parent, "partner") {
			t.Fatalf("%s = %d %v", parent, code, out)
		}
		code, out := doPath(t, s, "PUT", id+"/privateEndpointConnections/c1?api-version=2025-02-15",
			map[string]any{"properties": map[string]any{"privateLinkServiceConnectionState": map[string]any{"status": "Approved"}}})
		if parent == "partnerNamespaces/p1" && code == 404 {
			continue // it needs a registration first; its parent check comes before
		}
		if why := str(objAt(out, "error")["message"]); code != 400 || !strings.Contains(why, "private network traffic") {
			t.Errorf("%s: %d %s", parent, code, why)
		}
		if code, _ := doPath(t, s, "GET", id+"/privateEndpointConnections/c1?api-version=2025-02-15", nil); code != 404 {
			t.Errorf("%s: a refused one is there: %d", parent, code)
		}
	}
}
