package azure

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

// azurerm_key_vault_access_policy writes through
// PUT {vault}/accessPolicies/{add|replace|remove} and then reads the VAULT
// until the policy appears in properties.accessPolicies (three reads in a
// row) -- or, for remove, until it is gone. Stored as a child resource of
// its own, as the generic path did, the policy never reached the vault and
// the create waited out azurerm's 30-minute timeout. Measured against the
// NovaBank IaC.
func TestAccessPolicyOperationsChangeTheVault(t *testing.T) {
	srv, store := newTestServer(t)
	rg := sub + "/resourceGroups/rg-kv"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	vault := rg + "/providers/Microsoft.KeyVault/vaults/kv-novabank"
	if code, body := do(t, srv, "PUT", vault, map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"tenantId": "00000000-0000-0000-0000-000000000001",
			"sku":      map[string]any{"family": "A", "name": "standard"},
		},
	}); code != 200 && code != 201 {
		t.Fatalf("vault PUT = %d: %v", code, body)
	}
	entry := func(oid string, secrets ...any) map[string]any {
		return map[string]any{"properties": map[string]any{"accessPolicies": []any{map[string]any{
			"tenantId": "00000000-0000-0000-0000-000000000001", "objectId": oid,
			"permissions": map[string]any{"secrets": secrets},
		}}}}
	}
	policies := func() []any {
		_, got := do(t, srv, "GET", vault, nil)
		ps, _ := got["properties"].(map[string]any)["accessPolicies"].([]any)
		return ps
	}
	secretsOf := func(oid string) []string {
		for _, p := range policies() {
			pm := p.(map[string]any)
			if strings.EqualFold(str(pm["objectId"]), oid) {
				var out []string
				for _, v := range pm["permissions"].(map[string]any)["secrets"].([]any) {
					out = append(out, strings.ToLower(str(v)))
				}
				return out
			}
		}
		return nil
	}

	code, resp := do(t, srv, "PUT", vault+"/accessPolicies/add", entry("oid-deployer", "Get", "List"))
	if code != 200 && code != 201 {
		t.Fatalf("add = %d: %v", code, resp)
	}
	if got := secretsOf("oid-deployer"); strings.Join(got, ",") != "get,list" {
		t.Fatalf("after add the vault holds %v for the deployer, want [get list]", got)
	}
	// The operation is not a resource: nothing may be stored under it.
	if store.Exists(vault + "/accessPolicies/add") {
		t.Error("the add operation was stored as a resource of its own")
	}

	// A second add for the same object UNIONS its permissions.
	do(t, srv, "PUT", vault+"/accessPolicies/add", entry("oid-deployer", "list", "Set"))
	if got := secretsOf("oid-deployer"); strings.Join(got, ",") != "get,list,set" {
		t.Errorf("a second add gave %v, want the union [get list set]", got)
	}
	do(t, srv, "PUT", vault+"/accessPolicies/add", entry("oid-app", "Get"))
	if n := len(policies()); n != 2 {
		t.Errorf("two objects hold %d entries, want 2", n)
	}

	// Replace swaps one object's permissions and leaves the other alone.
	do(t, srv, "PUT", vault+"/accessPolicies/replace", entry("oid-deployer", "Delete"))
	if got := secretsOf("oid-deployer"); strings.Join(got, ",") != "delete" {
		t.Errorf("after replace the deployer holds %v, want [delete]", got)
	}
	if got := secretsOf("oid-app"); strings.Join(got, ",") != "get" {
		t.Errorf("replacing the deployer changed another object: %v", got)
	}

	// Remove with every permission the entry has removes the entry.
	do(t, srv, "PUT", vault+"/accessPolicies/remove", entry("oid-deployer", "Delete"))
	if got := secretsOf("oid-deployer"); got != nil {
		t.Errorf("after remove the deployer still holds %v", got)
	}
	if n := len(policies()); n != 1 {
		t.Errorf("after remove the vault holds %d entries, want 1", n)
	}

	// An unknown operation kind is refused rather than stored.
	if code, _ := do(t, srv, "PUT", vault+"/accessPolicies/merge", entry("oid-x", "Get")); code != 400 {
		t.Errorf("an unknown operation kind = %d, want 400", code)
	}
	// And a vault that does not exist is a 404, not a fresh child.
	if code, _ := do(t, srv, "PUT", rg+"/providers/Microsoft.KeyVault/vaults/kv-absent/accessPolicies/add",
		entry("oid-x", "Get")); code != 404 {
		t.Errorf("an absent vault = %d, want 404", code)
	}
}

// Two access policies on one vault are independent resources, so azurerm
// applies them CONCURRENTLY. Each is a read-change-write of the same vault
// body, which is the lost update CLAUDE.md has a rule about: only one
// Store.Update holding the lock across all three keeps every entry.
func TestConcurrentAccessPolicyAddsAreAllKept(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := sub + "/resourceGroups/rg-kv"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	vault := rg + "/providers/Microsoft.KeyVault/vaults/kv-concurrent"
	do(t, srv, "PUT", vault, map[string]any{"location": "eastus", "properties": map[string]any{
		"tenantId": "00000000-0000-0000-0000-000000000001",
		"sku":      map[string]any{"family": "A", "name": "standard"},
	}})
	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			do(t, srv, "PUT", vault+"/accessPolicies/add", map[string]any{"properties": map[string]any{
				"accessPolicies": []any{map[string]any{
					"tenantId":    "00000000-0000-0000-0000-000000000001",
					"objectId":    fmt.Sprintf("oid-%02d", i),
					"permissions": map[string]any{"secrets": []any{"Get"}},
				}},
			}})
		}(i)
	}
	wg.Wait()
	_, got := do(t, srv, "GET", vault, nil)
	if ps, _ := got["properties"].(map[string]any)["accessPolicies"].([]any); len(ps) != n {
		t.Errorf("%d concurrent adds left %d entries", n, len(ps))
	}
}
