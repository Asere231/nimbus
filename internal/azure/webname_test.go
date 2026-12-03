package azure

import "testing"

// azurerm 4.81.0's linux (and windows) web app and function app creates
// POST {subscription}/providers/Microsoft.Web/checknameavailability and
// then dereference *checkName.Model.NameAvailable with no nil check
// (linux_web_app_resource.go:363). The generic action answer, an empty
// object, PANICKED the provider -- which killed the shared plugin and
// failed every in-flight create in the NovaBank apply with "Plugin did not
// respond". A site name is global in Azure (it becomes a hostname), so it
// is taken when any Microsoft.Web/sites resource already has it.
func TestWebSiteNameAvailabilityIsAnswered(t *testing.T) {
	srv, _ := newTestServer(t)
	check := sub + "/providers/Microsoft.Web/checknameavailability"
	ask := func(name string) map[string]any {
		t.Helper()
		code, body := do(t, srv, "POST", check, map[string]any{"name": name, "type": "Site"})
		if code != 200 {
			t.Fatalf("checknameavailability(%s) = %d: %v", name, code, body)
		}
		if _, ok := body["nameAvailable"].(bool); !ok {
			t.Fatalf("checknameavailability(%s) has no boolean nameAvailable: %v", name, body)
		}
		return body
	}
	if got := ask("app-ledger"); got["nameAvailable"] != true {
		t.Fatalf("a free name is reported taken: %v", got)
	}

	rg := sub + "/resourceGroups/rg-web"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	do(t, srv, "PUT", rg+"/providers/Microsoft.Web/serverfarms/plan", map[string]any{
		"location": "eastus", "sku": map[string]any{"name": "P1v3"}, "properties": map[string]any{"reserved": true},
	})
	if code, body := do(t, srv, "PUT", rg+"/providers/Microsoft.Web/sites/App-Ledger", map[string]any{
		"location": "eastus", "kind": "app,linux",
		"properties": map[string]any{"serverFarmId": rg + "/providers/Microsoft.Web/serverfarms/plan"},
	}); code >= 300 {
		t.Fatalf("site create = %d: %v", code, body)
	}

	// Taken from ANOTHER resource group too, and without regard to case:
	// the name becomes a DNS label.
	got := ask("app-ledger")
	if got["nameAvailable"] != false || str(got["reason"]) != "AlreadyExists" || str(got["message"]) == "" {
		t.Errorf("a taken name = %v, want nameAvailable false, reason AlreadyExists and a message", got)
	}
	// azurerm dereferences *Message when the name is not available.
	if got := ask("app-other"); got["nameAvailable"] != true {
		t.Errorf("an unrelated name is reported taken: %v", got)
	}
}
