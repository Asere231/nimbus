package azure

import "testing"

// Two registries created back to back must be given two ports.
//
// Measured before this existed, against a scratch server with az 2.90.0:
// two registries PUT 100 ms apart both answered loginServer
// "localhost:5001", and the second container failed with "listen tcp4
// 127.0.0.1:5001: bind: address already in use". ensureRegistry asked
// docker.FreePort, and the first registry's container had not bound its
// port yet. The port is part of the registry's identity -- it is in every
// image reference ever pushed -- so it is chosen and registered in one
// locked step, skipping every registered registry's port; there is no
// retry on another port, which would change a loginServer the client has
// already been told. Against the Docker Fake nothing is ever bound, so
// without that every registry gets the base.
func TestTwoRegistriesGetTwoLoginServers(t *testing.T) {
	srv, _, _ := newACRTestServer(t)
	rg := sub + "/resourceGroups/rg-acr"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})

	login := func(name string) string {
		code, body := do(t, srv, "PUT", rg+"/providers/Microsoft.ContainerRegistry/registries/"+name,
			map[string]any{"location": "eastus", "sku": map[string]any{"name": "Basic"},
				"properties": map[string]any{}})
		if code != 201 {
			t.Fatalf("PUT %s = %d: %v", name, code, body)
		}
		return str(body["properties"].(map[string]any)["loginServer"])
	}
	a, b := login("acrnimbusone"), login("acrnimbustwo")
	if a == b {
		t.Fatalf("two registries were both given loginServer %s", a)
	}
}
