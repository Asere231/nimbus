package azure

import (
	"net/http"
	"testing"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// What the data plane asks ARM about an account. The storage package's tests
// supply these answers themselves, so this is the test that they are wired.
func TestTheDataPlaneIsToldAboutItsAccount(t *testing.T) {
	srv, az, acct := storageAccessServer(t, "")
	for _, c := range []struct {
		sku   string
		props map[string]any
		want  storage.AccountSettings
	}{
		{"Standard_LRS", nil, storage.AccountSettings{}},
		{"Premium_LRS", nil, storage.AccountSettings{Premium: true}},
		{"premium_zrs", nil, storage.AccountSettings{Premium: true}},
		{"Standard_LRS", map[string]any{"allowCrossTenantDelegationSas": true}, storage.AccountSettings{CrossTenantDelegation: true}},
		{"Standard_LRS", map[string]any{"allowCrossTenantDelegationSas": false}, storage.AccountSettings{}},
	} {
		if code, b := do(t, srv, http.MethodPut, acct, map[string]any{"location": "eastus", "kind": "StorageV2",
			"sku": map[string]any{"name": c.sku}, "properties": c.props}); code >= 300 {
			t.Fatalf("PUT = %d %v", code, b)
		}
		if got := az.storage.AccountSettings("STNIMBUSACCESS"); got != c.want {
			t.Errorf("%s %v: %+v, want %+v", c.sku, c.props, got, c.want)
		}
	}
	if got := az.storage.AccountSettings("nosuch"); got != (storage.AccountSettings{}) {
		t.Errorf("an unknown account = %+v", got)
	}
}
