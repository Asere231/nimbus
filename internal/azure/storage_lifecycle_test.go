package azure

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

func lifecycleRule(days int) map[string]any {
	return map[string]any{"properties": map[string]any{"policy": map[string]any{"rules": []any{map[string]any{
		"name": "r1", "enabled": true, "type": "Lifecycle",
		"definition": map[string]any{
			"filters": map[string]any{"blobTypes": []any{"blockBlob"}, "prefixMatch": []any{"c/logs/"}},
			"actions": map[string]any{"baseBlob": map[string]any{
				"delete": map[string]any{"daysAfterModificationGreaterThan": days}}},
		},
	}}}}}
}

// azurerm 4.81.0 and az 2.90.0 both refused the 201 a create used to get
// ("unexpected status 201", "invalid status 'Created'"), and az the 202 a
// delete got.
func TestAManagementPolicyAnswersWhatItsClientsAccept(t *testing.T) {
	srv, _, acct := shareLab(t)
	id := acct + "/managementPolicies/default"
	if code, out := do(t, srv, http.MethodPut, id, lifecycleRule(30)); code != 200 {
		t.Fatalf("create: %d %v", code, out)
	}
	if code, out := do(t, srv, http.MethodPut, id, lifecycleRule(10)); code != 200 {
		t.Fatalf("update: %d %v", code, out)
	}
	bad := lifecycleRule(1)
	bad["properties"].(map[string]any)["policy"].(map[string]any)["rules"].([]any)[0].(map[string]any)["definition"].(map[string]any)["filters"] = map[string]any{"blobTypes": []any{"pageBlob"}}
	if code, out := do(t, srv, http.MethodPut, id, bad); code != 400 {
		t.Errorf("a page blob rule: %d %v", code, out)
	}
	if code, _ := do(t, srv, http.MethodPut, acct+"/managementPolicies/other", lifecycleRule(1)); code != 400 {
		t.Errorf("a policy not named default: %d", code)
	}
	if code, out := do(t, srv, http.MethodDelete, id, nil); code != 200 {
		t.Errorf("delete: %d %v", code, out)
	}
}

func TestTheLifecycleSweepRunsTheStoredPolicy(t *testing.T) {
	srv, s, acct := shareLab(t)
	signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c?restype=container", "", nil)
	put := func(name string) {
		signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c/"+name, "x", map[string]string{"x-ms-blob-type": "BlockBlob"})
	}
	put("logs/old")
	put("keep")
	if code, out := do(t, srv, http.MethodPut, acct+"/managementPolicies/default", lifecycleRule(0)); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	s.sweepLifecycle(time.Now().Add(time.Minute))
	if res, _ := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "GET", "/c/logs/old", "", nil); res.StatusCode != 404 {
		t.Errorf("logs/old: %d, want 404", res.StatusCode)
	}
	if res, _ := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "GET", "/c/keep", "", nil); res.StatusCode != 200 {
		t.Errorf("keep: %d, want 200", res.StatusCode)
	}
}

// The sweep is wired to the ticker, not only callable.
func TestTheLifecycleSweepIsOnTheTicker(t *testing.T) {
	raw, err := os.ReadFile("keyvault.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(funcBody(t, string(raw), "rotateKeys"), "s.sweepLifecycle(now)") {
		t.Error("rotateKeys does not call sweepLifecycle, so no policy ever runs")
	}
}
