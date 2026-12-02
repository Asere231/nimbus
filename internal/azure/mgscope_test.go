package azure

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Deployments at the two scopes ABOVE a subscription.
//
// ARM has four, and the SCOPE COMES FROM THE PATH rather than from the
// template's $schema -- the schema says what the author intended, the
// path says what ARM was asked to do, and only the second is
// authoritative. These two needed a new scope ROOT in parseTarget rather
// than a parallel parser, because everything after the root goes through
// the same provider-path machinery.

func TestParseTargetResolvesTheTwoWiderScopes(t *testing.T) {
	cases := []struct {
		path            string
		kind            string
		managementGroup string
		tenant          bool
		id              string
	}{
		{"/providers/Microsoft.Management/managementGroups", "managementGroups", "", false, ""},
		{"/providers/Microsoft.Management/managementGroups/mg1", "resource", "mg1", false,
			"/providers/Microsoft.Management/managementGroups/mg1"},
		{"/providers/Microsoft.Management/managementGroups/mg1/providers/Microsoft.Resources/deployments/d1",
			"resource", "mg1", false,
			"/providers/Microsoft.Management/managementGroups/mg1/providers/Microsoft.Resources/deployments/d1"},
		{"/providers/Microsoft.Resources/deployments/d1", "resource", "", true,
			"/providers/Microsoft.Resources/deployments/d1"},
	}
	for _, c := range cases {
		got, ok := parseTarget(c.path)
		if !ok {
			t.Errorf("%s was not recognised at all", c.path)
			continue
		}
		if got.Kind != c.kind {
			t.Errorf("%s: kind = %q, want %q", c.path, got.Kind, c.kind)
		}
		if got.ManagementGroup != c.managementGroup {
			t.Errorf("%s: managementGroup = %q, want %q", c.path, got.ManagementGroup, c.managementGroup)
		}
		if got.Tenant != c.tenant {
			t.Errorf("%s: tenant = %v, want %v", c.path, got.Tenant, c.tenant)
		}
		if c.id != "" && got.ID != c.id {
			t.Errorf("%s: id = %q, want %q", c.path, got.ID, c.id)
		}
	}
}

// A management group's id has NO subscription and no `providers` segment
// pointing at itself -- the same kind of exception a resource group's id
// is, and for the same reason: the generic builder would be wrong for the
// one type the scope is named after.
func TestAManagementGroupsIDHasNoSubscription(t *testing.T) {
	got, ok := parseTarget("/providers/Microsoft.Management/managementGroups/platform")
	if !ok {
		t.Fatal("the path was not recognised")
	}
	if strings.Contains(got.ID, "subscriptions") {
		t.Errorf("a management group's id names a subscription: %s", got.ID)
	}
	if got.Type != "Microsoft.Management/managementGroups" {
		t.Errorf("type = %q", got.Type)
	}
	if got.Name != "platform" {
		t.Errorf("name = %q", got.Name)
	}
}

// --- the scopes end to end ----------------------------------------------

func TestAManagementGroupDeploymentResolvesItsOwnScope(t *testing.T) {
	s, _ := newTestServerWithGroup(t)
	putResource(t, s, "/providers/Microsoft.Management/managementGroups/mg1", `{"properties":{}}`)

	path := "/providers/Microsoft.Management/managementGroups/mg1" +
		"/providers/Microsoft.Resources/deployments/m1"
	doc := scopeDeploy(t, s, path,
		`{"mg":{"type":"string","value":"[managementGroup().name]"},`+
			`"mgid":{"type":"string","value":"[managementGroup().id]"},`+
			`"tid":{"type":"string","value":"[tenant().tenantId]"},`+
			`"loc":{"type":"string","value":"[deployment().location]"}}`)
	if msg := failureOf(t, doc); msg != "" {
		t.Fatalf("the deployment failed: %s", msg)
	}
	out := outputsOf(t, doc)
	if out["mg"] != "mg1" {
		t.Errorf("managementGroup().name = %q", out["mg"])
	}
	if out["mgid"] != "/providers/Microsoft.Management/managementGroups/mg1" {
		t.Errorf("managementGroup().id = %q", out["mgid"])
	}
	if out["tid"] == "" {
		t.Error("tenant().tenantId is empty at management-group scope")
	}
	// `deployment().location` comes from the body's TOP-LEVEL location,
	// which is why `az deployment mg create` requires --location: there
	// is no group to inherit one from.
	if out["loc"] != "eastus" {
		t.Errorf("deployment().location = %q", out["loc"])
	}
}

func TestATenantDeploymentResolvesItsOwnScope(t *testing.T) {
	s, _ := newTestServerWithGroup(t)
	path := "/providers/Microsoft.Resources/deployments/t1"
	doc := scopeDeploy(t, s, path,
		`{"tid":{"type":"string","value":"[tenant().tenantId]"},`+
			`"tname":{"type":"string","value":"[tenant().displayName]"},`+
			`"loc":{"type":"string","value":"[deployment().location]"}}`)
	if msg := failureOf(t, doc); msg != "" {
		t.Fatalf("the deployment failed: %s", msg)
	}
	out := outputsOf(t, doc)
	if out["tid"] == "" {
		t.Error("tenant().tenantId is empty at tenant scope")
	}
	// Real ARM answers the fuller object at tenant scope, so the extra
	// fields are reported there and `tenantId` alone elsewhere -- which
	// is what a group-scope template has always read.
	if out["tname"] == "" {
		t.Error("tenant().displayName is empty at tenant scope")
	}
	if out["loc"] != "eastus" {
		t.Errorf("deployment().location = %q", out["loc"])
	}
}

// Each wrong-scope function is REFUSED by name, as real ARM refuses it.
// Answering with a half-built id is the FilterExpression trap with a
// scope on it -- and an id built around an empty field is exactly what
// produced "ParentResourceNotFound: Parent resource
// '/subscriptions/.../resourceGroups/' not found" at subscription scope.
func TestTheWrongScopeFunctionIsRefusedByName(t *testing.T) {
	s, _ := newTestServerWithGroup(t)
	putResource(t, s, "/providers/Microsoft.Management/managementGroups/mg1", `{"properties":{}}`)
	mg := "/providers/Microsoft.Management/managementGroups/mg1" +
		"/providers/Microsoft.Resources/deployments/"

	for _, c := range []struct{ path, expr, wants string }{
		{"/providers/Microsoft.Resources/deployments/r1",
			"resourceGroup().name", "resourceGroup() is not available"},
		{"/providers/Microsoft.Resources/deployments/r2",
			"subscription().subscriptionId", "subscription() is not available"},
		{"/providers/Microsoft.Resources/deployments/r3",
			"managementGroup().name", "managementGroup() is only available"},
		{mg + "r4", "subscription().subscriptionId", "subscription() is not available"},
		{mg + "r5", "resourceGroup().name", "resourceGroup() is not available"},
	} {
		doc := scopeDeploy(t, s, c.path,
			`{"o":{"type":"string","value":"[`+c.expr+`]"}}`)
		msg := failureOf(t, doc)
		if msg == "" {
			t.Errorf("%s at %s was allowed", c.expr, c.path)
			continue
		}
		if !strings.Contains(msg, c.wants) {
			t.Errorf("%s at %s: error is %q, want it to name %q",
				c.expr, c.path, msg, c.wants)
		}
	}
}

// `tenant()` is valid at EVERY scope -- a tenant is what contains all of
// them -- while `managementGroup()` is valid only at its own. Asserted
// because the obvious move was to refuse `tenant()` above a subscription
// by analogy with the other two, which real ARM does not do.
func TestTenantIsAvailableAtEveryScopeAndManagementGroupIsNot(t *testing.T) {
	s, rg := newTestServerWithGroup(t)
	base := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + rg +
		"/providers/Microsoft.Resources/deployments/"

	doc := scopeDeploy(t, s, base+"g1",
		`{"tid":{"type":"string","value":"[tenant().tenantId]"}}`)
	if msg := failureOf(t, doc); msg != "" {
		t.Fatalf("tenant() is not available at group scope: %s", msg)
	}
	if outputsOf(t, doc)["tid"] == "" {
		t.Error("tenant().tenantId is empty at group scope")
	}

	doc = scopeDeploy(t, s, base+"g2",
		`{"o":{"type":"string","value":"[managementGroup().name]"}}`)
	if failureOf(t, doc) == "" {
		t.Error("managementGroup() was allowed at group scope")
	}
}

// The scope-wide list at management-group scope. This is what the
// explicit scope root in listCollection is for -- and it is worth being
// honest that for the types Nimbus has today the `ParentID` branch
// beneath it answers the same question, so removing the root breaks
// nothing: an injection deleting it passed every test. It is kept
// because the two branches diverge for a NESTED resource at that scope,
// which nothing creates yet, and because composing
// "/subscriptions/" + "" there is the empty-scope-in-an-id trap this
// project has already paid for once. The TENANT case next door IS
// load-bearing, because the tenant has no prefix at all.
func TestAManagementGroupsScopeWideListIsScopedToIt(t *testing.T) {
	s, _ := newTestServerWithGroup(t)
	for _, mg := range []string{"mg1", "mg2"} {
		putResource(t, s, "/providers/Microsoft.Management/managementGroups/"+mg,
			`{"properties":{}}`)
		scopeDeploy(t, s, "/providers/Microsoft.Management/managementGroups/"+mg+
			"/providers/Microsoft.Resources/deployments/d-"+mg, `{}`)
	}
	doc, _ := getResource(t, s,
		"/providers/Microsoft.Management/managementGroups/mg1"+
			"/providers/Microsoft.Resources/deployments")
	values, _ := doc["value"].([]any)
	var got []string
	for _, raw := range values {
		item, _ := raw.(map[string]any)
		got = append(got, str(item["name"]))
	}
	// One management group's deployments must not include another's.
	if len(got) != 1 || got[0] != "d-mg1" {
		t.Errorf("mg1's listing shows %v, want only [d-mg1]", got)
	}
}

// A deployment's SCOPE is part of its identity, so each listing shows
// only its own. Measured at subscription scope first: without the
// distinction, `az deployment sub list` reported a resource-group
// deployment as a subscription one. The two wider scopes have that
// hazard plus one of their own, since both also have an empty
// ResourceGroup and would otherwise read as subscription deployments.
func TestEachScopesDeploymentListingShowsOnlyItsOwn(t *testing.T) {
	s, rg := newTestServerWithGroup(t)
	putResource(t, s, "/providers/Microsoft.Management/managementGroups/mg1", `{"properties":{}}`)
	sub := "/subscriptions/" + DefaultSubscriptionID
	group := sub + "/resourceGroups/" + rg
	mg := "/providers/Microsoft.Management/managementGroups/mg1"

	listings := map[string]string{
		"dg": group + "/providers/Microsoft.Resources/deployments",
		"ds": sub + "/providers/Microsoft.Resources/deployments",
		"dm": mg + "/providers/Microsoft.Resources/deployments",
		"dt": "/providers/Microsoft.Resources/deployments",
	}
	for name, listing := range listings {
		scopeDeploy(t, s, listing+"/"+name, `{}`)
	}

	for want, listing := range listings {
		doc, _ := getResource(t, s, listing)
		values, _ := doc["value"].([]any)
		var got []string
		for _, raw := range values {
			item, _ := raw.(map[string]any)
			got = append(got, str(item["name"]))
		}
		if len(got) != 1 || got[0] != want {
			t.Errorf("the %s listing shows %v, want only [%s]", want, got, want)
		}
	}
}

// --- harness -------------------------------------------------------------

// scopeDeploy PUTs a deployment at an arbitrary scope PATH and waits for
// it to settle, returning the resource. Unlike `deploy` in
// deployments_test.go it does not fail on a Failed state, because the
// refusals below are what several of these tests are about.
func scopeDeploy(t *testing.T, s *Server, path, outputs string) map[string]any {
	t.Helper()
	body := `{"location":"eastus","properties":{"mode":"Incremental",` +
		`"template":{"$schema":"x","contentVersion":"1.0.0.0","resources":[],` +
		`"outputs":` + outputs + `}}}`
	req := httptest.NewRequest(http.MethodPut, path+"?api-version=2021-04-01",
		strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 && rec.Code != 201 && rec.Code != 202 {
		t.Fatalf("PUT %s: %d %s", path, rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		got, _ := getResource(t, s, path)
		props, _ := got["properties"].(map[string]any)
		state := props["provisioningState"]
		if state == "Succeeded" || state == "Failed" {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not settle: state %v", path, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// outputsOf flattens a deployment's outputs to name -> value.
func outputsOf(t *testing.T, doc map[string]any) map[string]string {
	t.Helper()
	props, _ := doc["properties"].(map[string]any)
	raw, _ := props["outputs"].(map[string]any)
	out := map[string]string{}
	for name, v := range raw {
		entry, _ := v.(map[string]any)
		out[name] = str(entry["value"])
	}
	return out
}

// failureOf is a deployment's error message, which has to be on the
// RESOURCE and not only on the operation: `az deployment ... show` reads
// the resource.
func failureOf(t *testing.T, doc map[string]any) string {
	t.Helper()
	props, _ := doc["properties"].(map[string]any)
	if props["provisioningState"] != "Failed" {
		return ""
	}
	e, _ := props["error"].(map[string]any)
	if e == nil {
		return "(Failed with no error recorded)"
	}
	return str(e["message"])
}

// A deployment that reports Failed ALWAYS carries its reason.
//
// Asserted directly rather than waited for, because the bug was an
// observable instant rather than a wrong final value: the state and the
// error used to be two separate store writes, so a client polling for
// `Failed` -- which is exactly the state it is watching for -- could
// read it with no reason at all. It passed locally every time and was
// caught by CI's `-race` leg, whose slowdown widened the window, which
// is the same reason the operation registries' invariants are asserted
// instead of timed.
//
// This polls hard from the first instant, so it lands in the window if
// one exists, and it checks EVERY observation rather than the last.
func TestAFailedDeploymentNeverReportsFailedWithoutAReason(t *testing.T) {
	s, _ := newTestServerWithGroup(t)

	for round := 0; round < 25; round++ {
		path := fmt.Sprintf("/providers/Microsoft.Resources/deployments/boom%d", round)
		body := `{"location":"eastus","properties":{"mode":"Incremental",` +
			`"template":{"$schema":"x","contentVersion":"1.0.0.0","resources":[],` +
			`"outputs":{"o":{"type":"string","value":"[resourceGroup().name]"}}}}}`
		req := httptest.NewRequest(http.MethodPut, path+"?api-version=2021-04-01",
			strings.NewReader(body))
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != 200 && rec.Code != 201 && rec.Code != 202 {
			t.Fatalf("PUT %s: %d %s", path, rec.Code, rec.Body.String())
		}

		deadline := time.Now().Add(10 * time.Second)
		settled := false
		for !settled {
			if time.Now().After(deadline) {
				t.Fatalf("round %d: the deployment never settled", round)
			}
			doc, _ := getResource(t, s, path)
			props, _ := doc["properties"].(map[string]any)
			switch props["provisioningState"] {
			case "Failed":
				e, _ := props["error"].(map[string]any)
				if e == nil || str(e["message"]) == "" {
					t.Fatalf("round %d: Failed with no reason recorded (error=%v)",
						round, props["error"])
				}
				settled = true
			case "Succeeded":
				t.Fatalf("round %d: the deployment was expected to fail", round)
			}
		}
	}
}
