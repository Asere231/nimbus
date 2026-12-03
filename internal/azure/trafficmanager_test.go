package azure

import "testing"

// go-azure-sdk trafficmanager/2022-04-01: a profile's Delete and an
// endpoint's EndpointsDelete each expect 200 or 204, never 202. The
// generic 202 failed the NovaBank destroy with
//
//	unexpected status 202 (202 Accepted) received with no body
//
// and dnsConfig.fqdn is read-only and server-owned -- azurerm reads it
// into `fqdn`, which the NovaBank outputs use.
func TestATrafficManagerProfileAndEndpointDeleteSynchronously(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := sub + "/resourceGroups/rg-tm"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	profile := rg + "/providers/Microsoft.Network/trafficManagerProfiles/tm-novabank"
	if code, body := do(t, srv, "PUT", profile, map[string]any{
		"location": "global",
		"properties": map[string]any{
			"trafficRoutingMethod": "Performance",
			"dnsConfig":            map[string]any{"relativeName": "NovaBank-US-A", "ttl": 30},
			"monitorConfig":        map[string]any{"protocol": "HTTPS", "port": 443, "path": "/health"},
		},
	}); code != 200 && code != 201 {
		t.Fatalf("profile create = %d: %v", code, body)
	}
	_, got := do(t, srv, "GET", profile, nil)
	dns := got["properties"].(map[string]any)["dnsConfig"].(map[string]any)
	if f, want := str(dns["fqdn"]), "novabank-us-a."+TrafficManagerSuffix; f != want {
		t.Errorf("dnsConfig.fqdn = %q, want %q", f, want)
	}

	endpoint := profile + "/ExternalEndpoints/client-apim"
	if code, body := do(t, srv, "PUT", endpoint, map[string]any{
		"properties": map[string]any{"target": "apim-client.azure-api.nimbus.localhost",
			"endpointLocation": "eastus", "weight": 100},
	}); code != 200 && code != 201 {
		t.Fatalf("endpoint create = %d: %v", code, body)
	}
	if res := raw(t, srv, "DELETE", endpoint, ""); res.StatusCode != 200 && res.StatusCode != 204 {
		t.Errorf("endpoint delete = %d, want 200 or 204", res.StatusCode)
	}
	if res := raw(t, srv, "DELETE", profile, ""); res.StatusCode != 200 && res.StatusCode != 204 {
		t.Errorf("profile delete = %d, want 200 or 204", res.StatusCode)
	}
}
