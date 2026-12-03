package azure

import "testing"

// azurerm 4.81.0's Redis read dereferences props.HostName, props.SslPort
// and the two keys from listKeys with no nil check
// (redis_cache_resource.go:796), so a body without them is not a diff --
// it is a PANIC that takes down the whole provider process and every
// create in flight with it ("Plugin did not respond"). Measured against
// the NovaBank IaC.
func TestARedisCacheCarriesWhatTheProviderDereferences(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := sub + "/resourceGroups/rg-redis"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.Cache/redis/redis-Main"
	if code, body := do(t, srv, "PUT", id, map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"sku": map[string]any{"name": "Standard", "family": "C", "capacity": 1},
		},
	}); code != 201 {
		t.Fatalf("create = %d: %v", code, body)
	}
	_, got := do(t, srv, "GET", id, nil)
	props := got["properties"].(map[string]any)
	if h, want := str(props["hostName"]), "redis-main."+RedisSuffix; h != want {
		t.Errorf("hostName = %q, want %q", h, want)
	}
	for f, want := range map[string]float64{"port": 6379, "sslPort": 6380} {
		if v, _ := props[f].(float64); v != want {
			t.Errorf("%s = %v, want %v", f, props[f], want)
		}
	}

	code, keys := do(t, srv, "POST", id+"/listKeys", nil)
	if code != 200 {
		t.Fatalf("listKeys = %d: %v", code, keys)
	}
	p, s := str(keys["primaryKey"]), str(keys["secondaryKey"])
	if p == "" || s == "" || p == s {
		t.Fatalf("listKeys = %v, want two different non-empty keys", keys)
	}
	// The keys go into primary_access_key and the connection strings,
	// which azurerm compares on every refresh: they must not move.
	_, again := do(t, srv, "POST", id+"/listKeys", nil)
	if str(again["primaryKey"]) != p {
		t.Errorf("listKeys changed between reads: %v then %v", keys, again)
	}
}
