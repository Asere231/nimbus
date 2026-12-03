package azure

import (
	"strings"
	"testing"
)

const apimRG = sub + "/resourceGroups/rg-apim"
const apimID = apimRG + "/providers/Microsoft.ApiManagement/service/apim-Client"

func putAPIM(t *testing.T, srvDo func(method, path string, body any) (int, map[string]any)) {
	t.Helper()
	srvDo("PUT", apimRG, map[string]any{"location": "eastus"})
	if code, body := srvDo("PUT", apimID, map[string]any{
		"location": "eastus",
		"sku":      map[string]any{"name": "Developer", "capacity": 1},
		"properties": map[string]any{
			"publisherName": "NovaBank", "publisherEmail": "api@novabank.example",
		},
	}); code != 200 && code != 201 && code != 202 {
		t.Fatalf("APIM create = %d: %v", code, body)
	}
}

// azurerm 4.81.0's API Management create does far more than PUT the
// service, and every step was measured failing against the NovaBank IaC:
// it PUTs portalsettings/signin and /signup and wants 200 (not the
// generic 201), and its READ then GETs signin, signup AND delegation --
// delegation it never wrote -- and POSTs listSecrets on delegation and on
// tenant/access. A 404 on any read fails the refresh, which is how a
// destroy failed before it began.
func TestAnAPIManagementServiceAnswersEveryPortalSettingsCall(t *testing.T) {
	srv, _ := newTestServer(t)
	call := func(m, p string, b any) (int, map[string]any) { return do(t, srv, m, p, b) }
	putAPIM(t, call)

	for _, which := range []string{"signin", "signup", "delegation"} {
		code, body := call("GET", apimID+"/portalsettings/"+which, nil)
		if code != 200 {
			t.Errorf("GET portalsettings/%s = %d, want 200: %v", which, code, body)
			continue
		}
		props, _ := body["properties"].(map[string]any)
		if props == nil {
			t.Errorf("portalsettings/%s has no properties: %v", which, body)
		}
	}
	for _, which := range []string{"signin", "signup"} {
		if code, body := call("PUT", apimID+"/portalsettings/"+which, map[string]any{
			"properties": map[string]any{"enabled": false},
		}); code != 200 {
			t.Errorf("PUT portalsettings/%s = %d, want 200: %v", which, code, body)
		}
	}

	code, secrets := call("POST", apimID+"/portalsettings/delegation/listSecrets", nil)
	if code != 200 || str(secrets["validationKey"]) == "" {
		t.Errorf("delegation listSecrets = %d %v, want a validationKey", code, secrets)
	}
	code, access := call("POST", apimID+"/tenant/access/listSecrets", nil)
	if code != 200 || str(access["primaryKey"]) == "" || str(access["secondaryKey"]) == "" {
		t.Errorf("tenant access listSecrets = %d %v, want two keys", code, access)
	}
	if _, again := call("POST", apimID+"/tenant/access/listSecrets", nil); str(again["primaryKey"]) != str(access["primaryKey"]) {
		t.Error("tenant access keys changed between reads; azurerm stores them")
	}
}

// The read dereferences *model.Properties.CustomProperties with no nil
// check, and copies the URLs into gateway_url & co. -- which the NovaBank
// Traffic Manager endpoint is built from.
func TestAnAPIManagementServiceCarriesItsURLsAndCustomProperties(t *testing.T) {
	srv, _ := newTestServer(t)
	putAPIM(t, func(m, p string, b any) (int, map[string]any) { return do(t, srv, m, p, b) })
	_, got := do(t, srv, "GET", apimID, nil)
	props := got["properties"].(map[string]any)
	if _, ok := props["customProperties"].(map[string]any); !ok {
		t.Errorf("customProperties = %#v, want an object", props["customProperties"])
	}
	if g, want := str(props["gatewayUrl"]), "https://apim-client."+APIMSuffix; g != want {
		t.Errorf("gatewayUrl = %q, want %q", g, want)
	}
	for _, f := range []string{"gatewayRegionalUrl", "portalUrl", "developerPortalUrl", "managementApiUrl", "scmUrl"} {
		if u := str(props[f]); !strings.HasPrefix(u, "https://") || !strings.HasSuffix(u, ".nimbus.localhost") {
			t.Errorf("%s = %q, want an https URL under *.nimbus.localhost", f, u)
		}
	}
}

// Deleting a service SOFT-deletes it, and azurerm's destroy then purges
// it: GET locations/{loc}/deletedservices/{name} must find it (a 404
// failed the NovaBank destroy with "retrieving the deleted Service ... to
// be able to purge it"), and the purge must make it go away.
func TestADeletedAPIManagementServiceCanBePurged(t *testing.T) {
	srv, _ := newTestServer(t)
	putAPIM(t, func(m, p string, b any) (int, map[string]any) { return do(t, srv, m, p, b) })
	if code, _ := do(t, srv, "DELETE", apimID, nil); code != 200 && code != 202 && code != 204 {
		t.Fatalf("APIM delete = %d", code)
	}
	deleted := sub + "/providers/Microsoft.ApiManagement/locations/eastus/deletedservices/apim-Client"
	code, body := do(t, srv, "GET", deleted, nil)
	if code != 200 {
		t.Fatalf("GET deleted service = %d, want 200: %v", code, body)
	}
	if !strings.EqualFold(str(body["properties"].(map[string]any)["serviceId"]), apimID) {
		t.Errorf("deleted service names %v, want serviceId %s", body["properties"], apimID)
	}
	res := raw(t, srv, "DELETE", deleted, "")
	if res.StatusCode != 202 || res.Header.Get("Azure-AsyncOperation") == "" {
		t.Errorf("purge = %d with Azure-AsyncOperation %q, want 202 and a finished operation to poll",
			res.StatusCode, res.Header.Get("Azure-AsyncOperation"))
	}
	if code, _ := do(t, srv, "GET", deleted, nil); code != 404 {
		t.Errorf("GET after purge = %d, want 404", code)
	}
}

// azurerm's create looks for a soft-deleted service of the same name first
// and, finding one, restores it with properties.restore = true. The
// record is then gone, and restore is an instruction, not state.
func TestRestoringASoftDeletedAPIManagementServiceClearsTheRecord(t *testing.T) {
	srv, _ := newTestServer(t)
	call := func(m, p string, b any) (int, map[string]any) { return do(t, srv, m, p, b) }
	putAPIM(t, call)
	call("DELETE", apimID, nil)
	deleted := sub + "/providers/Microsoft.ApiManagement/locations/eastus/deletedservices/apim-Client"
	if code, _ := call("GET", deleted, nil); code != 200 {
		t.Fatalf("not soft-deleted: %d", code)
	}
	_, restored := call("PUT", apimID, map[string]any{
		"location": "eastus", "sku": map[string]any{"name": "Developer", "capacity": 1},
		"properties": map[string]any{"restore": true},
	})
	if _, still := restored["properties"].(map[string]any)["restore"]; still {
		t.Error("restore was stored and echoed back")
	}
	if code, _ := call("GET", deleted, nil); code != 404 {
		t.Errorf("the soft-deleted record survived a restore: GET = %d", code)
	}
}
