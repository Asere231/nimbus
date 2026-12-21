package azure

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
		// allowBlobPublicAccess is off until it is asked for.
		{"Standard_LRS", nil, storage.AccountSettings{NoPublicAccess: true}},
		{"Standard_LRS", map[string]any{"allowBlobPublicAccess": true}, storage.AccountSettings{}},
		{"Standard_LRS", map[string]any{"allowSharedKeyAccess": false}, storage.AccountSettings{NoPublicAccess: true, NoSharedKey: true}},
		{"Standard_LRS", map[string]any{"allowSharedKeyAccess": true}, storage.AccountSettings{NoPublicAccess: true}},
		{"Premium_LRS", nil, storage.AccountSettings{NoPublicAccess: true, Premium: true}},
		{"Standard_LRS", map[string]any{"isHnsEnabled": true}, storage.AccountSettings{NoPublicAccess: true, HNS: true}},
		{"premium_zrs", nil, storage.AccountSettings{NoPublicAccess: true, Premium: true}},
		{"Standard_LRS", map[string]any{"allowCrossTenantDelegationSas": true}, storage.AccountSettings{NoPublicAccess: true, CrossTenantDelegation: true}},
		{"Standard_LRS", map[string]any{"allowCrossTenantDelegationSas": false}, storage.AccountSettings{NoPublicAccess: true}},
	} {
		c.want.ShareRetention = 7 // what a new account has
		c.want.Kind = "StorageV2"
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

// A user-bound SAS needs its user's token to be current, and only the server
// knows how to read one.
func TestTheDataPlaneIsToldAboutExpiredTokens(t *testing.T) {
	_, az, _ := storageAccessServer(t, "")
	for exp, want := range map[time.Time]bool{time.Now().Add(-time.Hour): true, time.Now().Add(time.Hour): false} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		claims := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"oid":"x","exp":%d}`, exp.Unix())))
		r.Header.Set("Authorization", "Bearer e30."+claims+".x")
		if got := az.storage.Expired(r); got != want {
			t.Errorf("a token ending %s: expired = %v, want %v", exp, got, want)
		}
	}
}
