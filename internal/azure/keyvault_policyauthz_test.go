package azure

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A vault in access policy mode (enableRbacAuthorization false) is judged
// by its access policies and by nothing else. Until 2026-12-20 every vault
// was judged by RBAC, so a policy decided nothing.

const policyReader = "11111111-aaaa-4aaa-8aaa-000000000001"

func policyEntry(oid string, secrets ...string) map[string]any {
	perms := []any{}
	for _, p := range secrets {
		perms = append(perms, p)
	}
	return map[string]any{"tenantId": DefaultTenantID, "objectId": oid,
		"permissions": map[string]any{"secrets": perms, "keys": []any{}, "certificates": []any{}}}
}

func vaultAsApp(t *testing.T, srv *httptest.Server, host, oid, appid, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+fakeJWT(map[string]any{"oid": oid, "tid": DefaultTenantID, "appid": appid}))
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func message(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	return str(e["message"])
}

func TestAnAccessPolicyDecidesAVaultInPolicyMode(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	host, id := makeVaultWith(t, srv, "kv-pol", map[string]any{
		"enableRbacAuthorization": false,
		"accessPolicies":          []any{policyEntry(policyReader, "Get", "List")},
	})
	setSecretAsDefault(t, srv, host, "db", "hunter2")

	if code, out := vaultAs(t, srv, host, policyReader, http.MethodGet, "/secrets/db?api-version=7.4", ""); code != 200 || out["value"] != "hunter2" {
		t.Errorf("get with get: %d %v", code, out)
	}
	if code, out := vaultAs(t, srv, host, policyReader, http.MethodGet, "/secrets?api-version=7.4", ""); code != 200 {
		t.Errorf("list with list: %d %v", code, out)
	}
	code, out := vaultAs(t, srv, host, policyReader, http.MethodPut, "/secrets/db?api-version=7.4", `{"value":"x"}`)
	if code != 403 || !strings.Contains(message(out), "secrets set") || !strings.Contains(message(out), "does not grant") {
		t.Errorf("set without set: %d %v", code, out)
	}

	// A role assignment decides nothing here: Secrets Officer is RBAC.
	assign(t, srv, id, roleKVSecretsOfficer, appPrincipal)
	code, out = vaultAs(t, srv, host, appPrincipal, http.MethodGet, "/secrets/db?api-version=7.4", "")
	if code != 403 || !strings.Contains(message(out), "names this principal") || !strings.Contains(message(out), "access policies") {
		t.Errorf("an RBAC role on a policy vault: %d %v", code, out)
	}

	// A policy added through ARM decides at once.
	if code, out := do(t, srv, http.MethodPut, id+"/accessPolicies/add", map[string]any{
		"properties": map[string]any{"accessPolicies": []any{policyEntry(appPrincipal, "set")}}}); code >= 300 {
		t.Fatalf("adding a policy: %d %v", code, out)
	}
	if code, out := vaultAs(t, srv, host, appPrincipal, http.MethodPut, "/secrets/db?api-version=7.4", `{"value":"y"}`); code != 200 {
		t.Errorf("set after the policy was added: %d %v", code, out)
	}
}

func TestAVaultInRBACModeIgnoresItsAccessPolicies(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	host, _ := makeVaultWith(t, srv, "kv-rbac", map[string]any{
		"enableRbacAuthorization": true,
		"accessPolicies":          []any{policyEntry(policyReader, "all")},
	})
	setSecretAsDefault(t, srv, host, "db", "hunter2")
	if code, out := vaultAs(t, srv, host, policyReader, http.MethodGet, "/secrets/db?api-version=7.4", ""); code != 403 {
		t.Errorf("an access policy on an RBAC vault: %d %v", code, out)
	}
}

// An entry naming an applicationId is a compound identity: the user through
// that application, and not otherwise.
func TestACompoundIdentityNeedsItsApplication(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	e := policyEntry(policyReader, "get")
	e["applicationId"] = "app-1"
	host, _ := makeVaultWith(t, srv, "kv-cmp", map[string]any{"accessPolicies": []any{e}})
	setSecretAsDefault(t, srv, host, "db", "hunter2")
	if code, out := vaultAsApp(t, srv, host, policyReader, "app-2", http.MethodGet, "/secrets/db?api-version=7.4", ""); code != 403 {
		t.Errorf("through another application: %d %v", code, out)
	}
	if code, out := vaultAsApp(t, srv, host, policyReader, "app-1", http.MethodGet, "/secrets/db?api-version=7.4", ""); code != 200 {
		t.Errorf("through its application: %d %v", code, out)
	}
}

// The other tenant's object of the same id is not the same principal.
func TestAPolicyForAnotherTenantDoesNotApply(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	e := policyEntry(policyReader, "get")
	e["tenantId"] = "99999999-9999-4999-8999-999999999999"
	host, _ := makeVaultWith(t, srv, "kv-ten", map[string]any{"accessPolicies": []any{e}})
	setSecretAsDefault(t, srv, host, "db", "hunter2")
	if code, out := vaultAs(t, srv, host, policyReader, http.MethodGet, "/secrets/db?api-version=7.4", ""); code != 403 {
		t.Errorf("another tenant's entry: %d %v", code, out)
	}
}
