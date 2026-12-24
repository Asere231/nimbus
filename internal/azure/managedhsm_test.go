package azure

import (
	"net/http"
	"strings"
	"testing"
)

// A Managed HSM was stored and read Succeeded, with no address and nothing
// behind it: accepted, and useless to whoever made it (measured 2026-12-24).
func TestAManagedHSMIsRefusedByName(t *testing.T) {
	s, _ := newCodeSiteServer(t)
	id := webRunSite[:strings.Index(webRunSite, "/providers/")] + "/providers/Microsoft.KeyVault/managedHSMs/h"
	for _, c := range []struct{ method, path string }{
		{"PUT", id}, {"PUT", strings.ReplaceAll(id, "managedHSMs", "managedhsms")}, {"PATCH", id},
		{"PUT", id + "/privateEndpointConnections/p"}, {"PUT", id + "/keys/k"},
	} {
		rec := doReq(t, s, c.method, c.path, `{"location":"eastus","sku":{"family":"B","name":"Standard_B1"},"properties":{}}`)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "Managed HSM") || !strings.Contains(rec.Body.String(), "vault") {
			t.Errorf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if rec := doReq(t, s, http.MethodGet, id, ""); rec.Code != 404 {
		t.Errorf("a refused HSM reads %d", rec.Code)
	}
	// One an older Nimbus stored can be deleted.
	if rec := doReq(t, s, http.MethodDelete, id, ""); rec.Code != 204 {
		t.Errorf("a delete = %d", rec.Code)
	}
	// And a vault is not one.
	putResource(t, s, strings.Replace(id, "managedHSMs/h", "vaults/nimbusvault", 1), `{"location":"eastus","properties":{"tenantId":"t","sku":{"family":"A","name":"standard"}}}`)
}
