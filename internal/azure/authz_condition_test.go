package azure

import (
	"net/http"
	"strings"
	"testing"
)

// A role assignment's condition was stored, read back and ignored, so
// "Storage Blob Data Reader, but only in container docs" read every container
// (measured 2026-12-19). Nimbus does not evaluate the language, so a request
// only such an assignment grants is refused and the condition is named.
func TestAConditionalAssignmentDoesNotGrantByItself(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host := makeAccount(t, srv, "stcond")
	const cond = `@Resource[Microsoft.Storage/storageAccounts/blobServices/containers:name] StringEquals 'else'`
	conditional := func(name, role string) {
		path := id + "/providers/Microsoft.Authorization/roleAssignments/" + name
		code, body := do(t, srv, http.MethodPut, path, map[string]any{"properties": map[string]any{
			"roleDefinitionId": "/subscriptions/" + DefaultSubscriptionID + "/providers/Microsoft.Authorization/roleDefinitions/" + role,
			"principalId":      appPrincipal, "condition": cond, "conditionVersion": "2.0"}})
		if code >= 300 {
			t.Fatalf("assigning: %d %v", code, body)
		}
		if _, got := do(t, srv, http.MethodGet, path, nil); str(got["properties"].(map[string]any)["condition"]) != cond {
			t.Errorf("the condition does not read back: %v", got)
		}
	}
	conditional("c1", roleBlobReader)
	conditional("c2", roleOwner)
	read := func() (int, string) {
		return blobReq(t, srv, host, "GET", "/docs/hello.txt", storageToken(appPrincipal, nil), "")
	}

	code, raw := read()
	if code != 403 || !strings.Contains(raw, "does not evaluate") || !strings.Contains(raw, "containers:name") {
		t.Errorf("a read only a conditional role grants: %d %s", code, raw)
	}
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, id, nil); code != 403 {
		t.Errorf("the control plane granted it: %d %v", code, body)
	}
	// What the role does not grant is refused for that, not for the condition.
	if _, raw := blobReq(t, srv, host, "DELETE", "/docs/hello.txt", storageToken(appPrincipal, nil), ""); strings.Contains(raw, "does not evaluate") {
		t.Errorf("a delete no role grants blames the condition: %s", raw)
	}
	assign(t, srv, id, roleBlobReader, appPrincipal)
	if code, raw := read(); code != 200 {
		t.Errorf("an assignment without a condition beside it: %d %s", code, raw)
	}
}
