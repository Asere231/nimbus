package azure

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/azure/keyvault"
	"github.com/Asere231/nimbus/internal/azure/storage"
)

// The checked table: what Microsoft documents, in testdata/iam_checked.json
// with its sources and the day they were read. No test can notice Microsoft
// changing a page; what these notice is Nimbus moving away from what was read.

type checkedRole struct {
	Role, GUID     string
	Actions        []string
	NotActions     []string
	DataActions    []string
	NotDataActions []string
	// NimbusAlsoGrants is a divergence, and Why is its reason.
	NimbusAlsoGrants []string
	Why              string
}

type checkedRequest struct {
	Plane, Request, Action string
	// Undocumented says why Nimbus's name for the action is in no list of
	// Microsoft's.
	Undocumented string
}

func checkedAzure(t *testing.T) (roles []checkedRole, requests []checkedRequest) {
	t.Helper()
	raw, err := os.ReadFile("testdata/iam_checked.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Read     string
		Roles    []checkedRole
		Requests []checkedRequest
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Read == "" || len(doc.Roles) == 0 || len(doc.Requests) == 0 {
		t.Fatal("the checked table is empty or undated")
	}
	return doc.Roles, doc.Requests
}

func sameActions(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := lowerAll(a), lowerAll(b)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func TestEveryRoleIsWhatMicrosoftPublishes(t *testing.T) {
	roles, _ := checkedAzure(t)
	seen := map[string]bool{}
	for _, want := range roles {
		seen[strings.ToLower(want.GUID)] = true
		got := roleByGUID(want.GUID)
		if got == nil {
			t.Errorf("%s (%s) is in the checked table and not in the catalogue", want.Role, want.GUID)
			continue
		}
		if len(want.NimbusAlsoGrants) > 0 && want.Why == "" {
			t.Errorf("%s diverges with no reason", want.Role)
		}
		for _, list := range []struct {
			name      string
			got, want []string
		}{
			{"actions", got.Actions, append(append([]string{}, want.Actions...), want.NimbusAlsoGrants...)},
			{"notActions", notActionsFor(want.GUID), want.NotActions},
			{"dataActions", got.DataActions, want.DataActions},
			{"notDataActions", notDataActionsFor(want.GUID), want.NotDataActions},
		} {
			if !sameActions(list.got, list.want) {
				t.Errorf("%s %s:\n  Nimbus    %v\n  Microsoft %v", want.Role, list.name, list.got, list.want)
			}
		}
	}
	for _, r := range builtInRoles {
		if !seen[strings.ToLower(r.GUID)] {
			t.Errorf("%s is in the catalogue and was never checked against Microsoft's page", r.Name)
		}
	}
}

func TestEveryRequestAsksForTheActionMicrosoftNames(t *testing.T) {
	_, requests := checkedAzure(t)
	for _, c := range requests {
		method, path, _ := strings.Cut(c.Request, " ")
		got := ""
		if c.Plane == "storage" {
			got = storageActionsOf(c.Request)
			if !eq(got, c.Action) {
				t.Errorf("%s asks for %q, Microsoft names it %q", c.Request, got, c.Action)
			}
			continue
		}
		if c.Plane == "keyvault" {
			r := httptest.NewRequest(method, path, nil)
			got = keyvault.DataActionFor(r, path)
		} else if tgt, ok := parseTarget(path); ok {
			got, _ = armAction(tgt, method)
		}
		if !eq(got, c.Action) {
			t.Errorf("%s asks for %q, Microsoft names it %q", c.Request, got, c.Action)
		}
	}
}

// storageActionsOf reads a storage row: method, service, path, and a header the
// answer depends on. Everything exists but a blob called "new".
func storageActionsOf(request string) string {
	f := strings.Fields(request)
	r := httptest.NewRequest(f[0], f[2], nil)
	if len(f) > 3 {
		r.Header.Set(f[3], "x")
	}
	return storage.BearerActions(r, storage.Service(f[1]),
		func(_, blob string) bool { return blob != "new" })
}

// The explainer must put every Key Vault data action on the data axis, or it
// answers from a role's control-plane actions and is wrong.
func TestEveryKeyVaultActionIsExplainedOnTheDataAxis(t *testing.T) {
	_, requests := checkedAzure(t)
	for _, c := range requests {
		if c.Plane == "keyvault" && !isDataAction(c.Action) {
			t.Errorf("%s is not known as a data action", c.Action)
		}
	}
}

// --- a template is checked as its caller ----------------------------------

func templateWith(resources ...any) map[string]any {
	return map[string]any{"location": "eastus", "properties": map[string]any{"mode": "Incremental",
		"template": map[string]any{
			"$schema":        "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
			"contentVersion": "1.0.0.0", "resources": resources,
		}}}
}

func ownerFor(name, principal string) map[string]any {
	return map[string]any{
		"type": typeRoleAssignment, "apiVersion": "2022-04-01", "name": name,
		"properties": map[string]any{
			"roleDefinitionId": "/subscriptions/" + DefaultSubscriptionID +
				"/providers/Microsoft.Authorization/roleDefinitions/8e3af657-a8ff-443c-a75c-2fe8c4bcb635",
			"principalId": principal,
		}}
}

// A Contributor may not assign roles, and until 2026-12-12 it could by
// putting the assignment in a template: the deployment was checked and what it
// created was not.
func TestAContributorCannotMakeItselfOwnerThroughATemplate(t *testing.T) {
	srv, store := newEnforcingTestServer(t, "")
	if code, body := do(t, srv, http.MethodPut, rgPath("rg"), map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("creating the resource group: %d %v", code, body)
	}
	assign(t, srv, rgPath("rg"), roleContrib, appPrincipal)
	deployments := rgPath("rg") + "/providers/Microsoft.Resources/deployments/"
	made := rgPath("rg") + "/providers/Microsoft.Authorization/roleAssignments/mine"
	vnet := map[string]any{"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-09-01",
		"name": "vnet", "location": "eastus", "properties": vnetBody()["properties"]}

	code, out := asPrincipal(t, srv, appPrincipal, http.MethodPut, deployments+"d1",
		templateWith(vnet, ownerFor("mine", appPrincipal)))
	if code != http.StatusForbidden {
		t.Errorf("the deployment answered %d, want 403: %v", code, out)
	}
	raw, _ := json.Marshal(out)
	for _, want := range []string{"AuthorizationFailed", "Microsoft.Authorization/roleAssignments/write", "mine"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the refusal does not say %q: %s", want, raw)
		}
	}
	for _, verb := range []string{"validate", "whatIf"} {
		if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodPost, deployments+"d2/"+verb,
			templateWith(ownerFor("mine", appPrincipal))); code != http.StatusForbidden {
			t.Errorf("%s answered %d, want 403", verb, code)
		}
	}
	testServers[srv].waitForProvisions()
	if store.Exists(made) {
		t.Error("the role assignment exists")
	}
	if store.Exists(rgPath("rg") + "/providers/Microsoft.Network/virtualNetworks/vnet") {
		t.Error("a refused template left its first resource behind")
	}

	// The same caller deploys what it may create.
	code, out = asPrincipal(t, srv, appPrincipal, http.MethodPut, deployments+"d3", templateWith(vnet))
	if code >= 300 {
		t.Fatalf("a template of things it may create was refused: %d %v", code, out)
	}
	testServers[srv].waitForProvisions()
	if !store.Exists(rgPath("rg") + "/providers/Microsoft.Network/virtualNetworks/vnet") {
		t.Error("the allowed template created nothing")
	}
}

// A nested deployment's resources are known only when it is reached.
func TestANestedTemplateIsCheckedAsTheOuterCaller(t *testing.T) {
	srv, store := newEnforcingTestServer(t, "")
	do(t, srv, http.MethodPut, rgPath("rg"), map[string]any{"location": "eastus"})
	assign(t, srv, rgPath("rg"), roleContrib, appPrincipal)
	inner := templateWith(ownerFor("mine", appPrincipal))
	nested := map[string]any{"type": typeDeployment, "apiVersion": "2021-04-01", "name": "inner",
		"properties": inner["properties"]}
	id := rgPath("rg") + "/providers/Microsoft.Resources/deployments/outer"
	if code, out := asPrincipal(t, srv, appPrincipal, http.MethodPut, id, templateWith(nested)); code >= 300 {
		t.Fatalf("the outer deployment was refused before it ran: %d %v", code, out)
	}
	testServers[srv].waitForProvisions()
	if store.Exists(rgPath("rg") + "/providers/Microsoft.Authorization/roleAssignments/mine") {
		t.Error("a nested template made the caller Owner")
	}
	_, out := do(t, srv, http.MethodGet, id, nil)
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), "AuthorizationFailed") {
		t.Errorf("the failed deployment does not say why: %s", raw)
	}
}

// A listing is filtered, never refused.
func TestManagementGroupsAreListedByWhatTheCallerHolds(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	const groups = "/providers/Microsoft.Management/managementGroups"
	for _, g := range []string{"mine", "other"} {
		if code, out := do(t, srv, http.MethodPut, groups+"/"+g, map[string]any{"properties": map[string]any{}}); code >= 300 {
			t.Fatalf("creating %s: %d %v", g, code, out)
		}
	}
	assign(t, srv, groups+"/mine", roleReader, appPrincipal)
	code, out := asPrincipal(t, srv, appPrincipal, http.MethodGet, groups, nil)
	if code != 200 {
		t.Fatalf("the listing was refused: %d %v", code, out)
	}
	list, _ := out["value"].([]any)
	if len(list) != 1 || str(list[0].(map[string]any)["name"]) != "mine" {
		t.Errorf("listed %v, want the one group it holds a role at", list)
	}
}

// Whoever may start something may ask how it is going, when its role is on one
// resource group and the operation's address is at the subscription.
func TestAnOperationCanBeFollowedByWhoStartedIt(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	do(t, srv, http.MethodPut, rgPath("rg"), map[string]any{"location": "eastus"})
	assign(t, srv, rgPath("rg"), roleContrib, appPrincipal)
	id := testServers[srv].ops.done(rgPath("rg")).ID
	path := "/subscriptions/" + DefaultSubscriptionID + operationsPath + id
	if code, out := asPrincipal(t, srv, appPrincipal, http.MethodGet, path, nil); code != 200 || str(out["status"]) != string(opSucceeded) {
		t.Errorf("following the operation: %d %v", code, out)
	}
	// Only a poll is let through.
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodDelete, path, nil); code != http.StatusForbidden {
		t.Errorf("a DELETE there answered %d, want 403", code)
	}
}
