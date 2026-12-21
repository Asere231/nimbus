package azure

import (
	"net/http"
	"strings"
	"testing"
)

// An Event Grid namespace is refused by name and nothing is stored; until
// 2026-12-20 the PUT answered 201 and kept it.
func TestAnEventGridNamespaceIsRefusedByName(t *testing.T) {
	srv, _ := newTestServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	id := rgPath("rg") + "/providers/Microsoft.EventGrid/namespaces/ns1"
	code, out := do(t, srv, http.MethodPut, id, map[string]any{"location": "eastus",
		"sku": map[string]any{"name": "Standard", "capacity": 1}, "properties": map[string]any{}})
	if code != 400 || !strings.Contains(message(out), "Event Grid namespaces") || !strings.Contains(message(out), "ns1") {
		t.Fatalf("a namespace: %d %v", code, out)
	}
	if code, _ := do(t, srv, http.MethodGet, id, nil); code != 404 {
		t.Errorf("the refused namespace reads %d", code)
	}
	// Its children have no parent to be made under.
	// Its children are refused for the same reason, not for a missing parent.
	if code, out := do(t, srv, http.MethodPut, id+"/topics/t1", map[string]any{"properties": map[string]any{}}); code != 400 ||
		!strings.Contains(message(out), "Event Grid namespaces") {
		t.Errorf("a namespace topic: %d %v", code, out)
	}
}
