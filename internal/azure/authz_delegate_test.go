package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	roleDelegate = "f58310d9-a9f6-439a-9e8d-f62e7b41a168"
	otherPerson  = "33333333-3333-3333-3333-333333333333"

	mayAssign = "((!(ActionMatches{'Microsoft.Authorization/roleAssignments/write'})) OR (%s)) AND " +
		"((!(ActionMatches{'Microsoft.Authorization/roleAssignments/delete'})) OR (%s))"
	requestRole  = "@Request[Microsoft.Authorization/roleAssignments:RoleDefinitionId]"
	resourceRole = "@Resource[Microsoft.Authorization/roleAssignments:RoleDefinitionId]"
)

// delegate makes appPrincipal a Role Based Access Control Administrator of a
// resource group, under a condition on what it writes and what it deletes.
func delegate(t *testing.T, srv *httptest.Server, write, del string) (scope string) {
	t.Helper()
	scope = rgPath("rg-del")
	do(t, srv, http.MethodPut, scope, map[string]any{"location": "eastus"})
	if code, body := assignIf(t, srv, scope, roleDelegate, strings.Replace(strings.Replace(mayAssign, "%s", write, 1), "%s", del, 1)); code >= 300 {
		t.Fatalf("%d %v", code, body)
	}
	return scope
}

func roleBody(role, principal, kind string) map[string]any {
	p := map[string]any{"principalId": principal,
		"roleDefinitionId": "/subscriptions/" + DefaultSubscriptionID + "/providers/Microsoft.Authorization/roleDefinitions/" + role}
	if kind != "" {
		p["principalType"] = kind
	}
	return map[string]any{"properties": p}
}

// "Manage access, but only for these roles", which is what the condition on a
// delegated administrator is for.
func TestADelegatedAdministratorAssignsOnlyTheRolesNamed(t *testing.T) {
	srv, store := newEnforcingTestServer(t, "")
	only := " ForAnyOfAnyValues:GuidEquals {" + roleBlobReader + ", " + roleBlobContrib + "}"
	scope := delegate(t, srv, requestRole+only, resourceRole+only)
	at := func(name string) string { return scope + "/providers/Microsoft.Authorization/roleAssignments/" + name }

	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodPut, at("a1"), roleBody(strings.ToUpper(roleBlobReader), otherPerson, "")); code != 201 {
		t.Errorf("a role it may assign: %d %v", code, body)
	}
	code, body := asPrincipal(t, srv, appPrincipal, http.MethodPut, at("a2"), roleBody(roleOwner, appPrincipal, ""))
	if code != 403 || store.Exists(at("a2")) || !strings.Contains(str(body["error"].(map[string]any)["message"]), "is not met: "+requestRole) {
		t.Errorf("it made itself Owner: %d %v", code, body)
	}
	do(t, srv, http.MethodPut, at("a3"), roleBody(roleOwner, otherPerson, ""))
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodDelete, at("a3"), nil); code != 403 {
		t.Errorf("it removed an Owner: %d %v", code, body)
	}
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodDelete, at("a1"), nil); code != 200 {
		t.Errorf("a role it may remove: %d %v", code, body)
	}
	// Microsoft documents this one: the attribute cannot be read, so it is
	// 403 "instead of the expected HTTP 204 No Content".
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodDelete, at("a1"), nil); code != 403 {
		t.Errorf("deleting one that is gone: %d %v", code, body)
	}
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodGet, at("a3"), nil); code != 200 {
		t.Errorf("reading an assignment: %d", code)
	}
}

func TestADelegatedAdministratorIsHeldToWhomItAssigns(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	scope := delegate(t, srv,
		"@Request[Microsoft.Authorization/roleAssignments:PrincipalType] ForAnyOfAnyValues:StringEqualsIgnoreCase {'user', 'group'} AND "+
			"@Request[Microsoft.Authorization/roleAssignments:PrincipalId] GuidNotEquals "+appPrincipal,
		"@Resource[Microsoft.Authorization/roleAssignments:PrincipalType] StringEquals 'User'")
	at := scope + "/providers/Microsoft.Authorization/roleAssignments/"
	for name, c := range map[string]struct {
		principal, kind string
		want            int
	}{
		"u1": {otherPerson, "User", 201}, "g1": {otherPerson, "Group", 201}, "s1": {otherPerson, "ServicePrincipal", 403},
		// Left out, it is a service principal, as the assignment will say.
		"n1": {otherPerson, "", 403}, "me": {appPrincipal, "User", 403},
	} {
		if code, body := asPrincipal(t, srv, appPrincipal, http.MethodPut, at+name, roleBody(roleBlobReader, c.principal, c.kind)); code != c.want {
			t.Errorf("%s: %d %v, want %d", name, code, body, c.want)
		}
	}
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodDelete, at+"g1", nil); code != 403 {
		t.Errorf("removing a group's: %d", code)
	}
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodDelete, at+"u1", nil); code != 200 {
		t.Errorf("removing a user's: %d", code)
	}
}

// @Request is the assignment being written and @Resource one being deleted, so
// a condition that asks a write about @Resource is never met.
func TestAWriteHasNoResourceToAskAbout(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	scope := delegate(t, srv, resourceRole+" GuidEquals "+roleBlobReader, requestRole+" GuidEquals "+roleBlobReader)
	at := scope + "/providers/Microsoft.Authorization/roleAssignments/a1"
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodPut, at, roleBody(roleBlobReader, otherPerson, "")); code != 403 {
		t.Errorf("a write: %d", code)
	}
	do(t, srv, http.MethodPut, at, roleBody(roleBlobReader, otherPerson, ""))
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodDelete, at, nil); code != 403 {
		t.Errorf("a delete: %d", code)
	}
}

// A template is another way to write an assignment. What it does not say until
// it runs cannot meet a condition, or "not Owner" would let it through.
func TestATemplateIsHeldToTheConditionToo(t *testing.T) {
	srv, store := newEnforcingTestServer(t, "")
	scope := delegate(t, srv, requestRole+" ForAnyOfAllValues:GuidNotEquals {"+roleOwner+"}", resourceRole+" GuidNotEquals "+roleOwner)
	assign(t, srv, scope, roleContrib, appPrincipal) // for the deployment itself
	deploy := func(name, role string) (int, map[string]any) {
		return asPrincipal(t, srv, appPrincipal, http.MethodPut, scope+"/providers/Microsoft.Resources/deployments/"+name,
			templateWith(map[string]any{"type": typeRoleAssignment, "apiVersion": "2022-04-01", "name": name,
				"properties": map[string]any{"principalId": otherPerson, "roleDefinitionId": role}}))
	}
	made := func(name string) bool {
		testServers[srv].waitForProvisions()
		return store.Exists(scope + "/providers/Microsoft.Authorization/roleAssignments/" + name)
	}
	if code, body := deploy("d1", "[subscriptionResourceId('Microsoft.Authorization/roleDefinitions', '"+roleBlobReader+"')]"); code >= 300 || !made("d1") {
		t.Errorf("a role it may assign: %d %v", code, body)
	}
	if code, body := deploy("d2", "[subscriptionResourceId('Microsoft.Authorization/roleDefinitions', '"+roleOwner+"')]"); code != 403 || made("d2") {
		t.Errorf("Owner: %d %v", code, body)
	}
	if code, body := deploy("d3", "[reference('"+scope+"').properties.x]"); code < 400 || made("d3") {
		t.Errorf("a role nobody knows yet: %d %v", code, body)
	}
}

// The two answers Microsoft's troubleshooting page quotes. The error code is
// Nimbus's.
func TestABadConditionIsRefusedWhenItIsWritten(t *testing.T) {
	srv, store := newEnforcingTestServer(t, "")
	scope := rgPath("rg-del")
	do(t, srv, http.MethodPut, scope, map[string]any{"location": "eastus"})
	at := scope + "/providers/Microsoft.Authorization/roleAssignments/bad"
	put := func(condition, version any) (int, string) {
		b := roleBody(roleBlobReader, otherPerson, "")
		b["properties"].(map[string]any)["condition"] = condition
		if version != nil {
			b["properties"].(map[string]any)["conditionVersion"] = version
		}
		code, body := do(t, srv, http.MethodPut, at, b)
		e, _ := body["error"].(map[string]any)
		return code, str(e["message"])
	}
	good := short.Replace("%container StringEquals 'docs'")
	for _, c := range []struct {
		condition, version any
		want               string
	}{
		{"%container Equals 'docs'", "2.0", "The given role assignment condition is invalid."},
		{strings.Replace(short.Replace("%tag StringEquals 'x'"), "<$key_case_sensitive$>", "<$>", 1), "2.0",
			"Resource attribute Microsoft.Storage/storageAccounts/blobServices/containers/blobs/tags:Project<$> is not valid."},
		{good, "1.0", "The given role assignment condition is invalid."},
		{good, nil, "conditionVersion"},
		{42, "2.0", "The given role assignment condition is invalid."},
	} {
		if strings.HasPrefix(c.want, "Resource attribute") {
			if _, msg := put(c.condition, c.version); msg != c.want {
				t.Errorf("%q, want exactly %q", msg, c.want)
			}
		}
		if code, msg := put(c.condition, c.version); code != 400 || !strings.Contains(msg, c.want) || store.Exists(at) {
			t.Errorf("%v %v: %d %q, want 400 with %q", c.condition, c.version, code, msg, c.want)
		}
	}
	if code, msg := put(good, "2.0"); code != 201 {
		t.Errorf("a good one: %d %s", code, msg)
	}
	// az and azurerm send neither, or both as null, for an assignment without one.
	for _, none := range []any{nil, ""} {
		if code, msg := put(none, nil); code >= 300 {
			t.Errorf("condition %v: %d %s", none, code, msg)
		}
	}
}

// A role assignment stands on a resource and is not one. azurerm asks a group
// for its resources before deleting it and waits until there are none, so one
// made with az held a `terraform destroy` for good (measured 2026-12-23,
// azurerm 4.81.0).
func TestARoleAssignmentIsNotAResourceOfItsGroup(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := rgPath("rg-list")
	do(t, srv, http.MethodPut, rg, map[string]any{"location": "eastus"})
	do(t, srv, http.MethodPut, rg+"/providers/Microsoft.Authorization/roleAssignments/a", roleBody(roleOwner, otherPerson, ""))
	do(t, srv, http.MethodPut, rg+"/providers/Microsoft.Network/virtualNetworks/v", map[string]any{"location": "eastus",
		"properties": map[string]any{"addressSpace": map[string]any{"addressPrefixes": []any{"10.0.0.0/16"}}}})
	for _, at := range []string{rg, "/subscriptions/" + DefaultSubscriptionID} {
		_, out := do(t, srv, http.MethodGet, at+"/resources", nil)
		if raw := string(mustJSON(out)); strings.Contains(raw, "roleAssignments") || !strings.Contains(raw, "virtualNetworks/v") {
			t.Errorf("%s: %s", at, raw)
		}
	}
	if _, out := do(t, srv, http.MethodGet, rg+"/providers/Microsoft.Authorization/roleAssignments", nil); len(asSlice(out["value"])) != 1 {
		t.Errorf("its own listing: %v", out)
	}
}
