package azure

import (
	"strings"
	"testing"
)

// A diagnostic setting routes a resource's platform log into a workspace,
// and until this existed it routed nothing.
//
// This is the second of the two sources that could not reach a workspace.
// The setting itself has always been storable -- it is an ordinary ARM
// extension resource and the generic path handles it -- so an apply
// succeeded, the resource read back correctly, and the workspace it named
// stayed empty for ever. A setting that is accepted and does nothing is
// worse than one that is refused, which is the lesson Pub/Sub's
// setIamPolicy already taught here.
func TestADiagnosticSettingSendsArmActivityToItsWorkspace(t *testing.T) {
	srv, _ := newAppServer(t)
	customerID, _ := newWorkspace(t, srv, "law-activity")
	ws := sub + "/resourceGroups/rg-law/providers/Microsoft.OperationalInsights/workspaces/law-activity"

	code, body := do(t, srv, "PUT",
		sub+"/providers/Microsoft.Insights/diagnosticSettings/audit-all",
		map[string]any{"properties": map[string]any{
			"workspaceId": ws,
			"logs":        []any{map[string]any{"category": "Administrative", "enabled": true}},
		}})
	if code >= 300 {
		t.Fatalf("creating the diagnostic setting: %d %v", code, body)
	}

	// An ordinary ARM write, which is the platform log Nimbus has.
	rg := sub + "/resourceGroups/rg-audited"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})

	q := postRaw(t, srv, "/loganalytics/v1/workspaces/"+customerID+"/query",
		`{"query":"AzureActivity | project OperationName, ResourceId, ActivityStatusValue"}`)
	if q.Code != 200 {
		t.Fatalf("query = %d %s", q.Code, q.Body)
	}
	out := q.Body.String()
	// Azure upper-cases an operation name, and a query copied from a
	// tutorial compares against that spelling.
	if !strings.Contains(out, "MICROSOFT.RESOURCES/RESOURCEGROUPS/WRITE") {
		t.Errorf("the ARM write is not in AzureActivity: %s", out)
	}
	if !strings.Contains(strings.ToLower(out), strings.ToLower(rg)) {
		t.Errorf("the row does not name the resource it was about: %s", out)
	}
	if !strings.Contains(out, "Success") {
		t.Errorf("the row does not carry an outcome: %s", out)
	}
}

// A setting SCOPED to one resource does not collect another's operations.
//
// The whole point of a scope is that it narrows. Collecting everything
// would be the easy implementation and would quietly make a per-resource
// audit setting mean "audit the subscription".
func TestADiagnosticSettingIsScoped(t *testing.T) {
	srv, _ := newAppServer(t)
	customerID, _ := newWorkspace(t, srv, "law-scoped")
	ws := sub + "/resourceGroups/rg-law/providers/Microsoft.OperationalInsights/workspaces/law-scoped"

	watched := sub + "/resourceGroups/rg-watched"
	other := sub + "/resourceGroups/rg-ignored"
	do(t, srv, "PUT", watched, map[string]any{"location": "eastus"})
	do(t, srv, "PUT", other, map[string]any{"location": "eastus"})

	code, body := do(t, srv, "PUT",
		watched+"/providers/Microsoft.Insights/diagnosticSettings/only-this",
		map[string]any{"properties": map[string]any{"workspaceId": ws}})
	if code >= 300 {
		t.Fatalf("creating the diagnostic setting: %d %v", code, body)
	}

	// One write inside the watched scope, one outside it.
	do(t, srv, "PUT", watched+"/providers/Microsoft.Storage/storageAccounts/stwatched",
		map[string]any{"location": "eastus", "sku": map[string]any{"name": "Standard_LRS"},
			"kind": "StorageV2", "properties": map[string]any{}})
	do(t, srv, "PUT", other+"/providers/Microsoft.Storage/storageAccounts/stignored",
		map[string]any{"location": "eastus", "sku": map[string]any{"name": "Standard_LRS"},
			"kind": "StorageV2", "properties": map[string]any{}})

	q := postRaw(t, srv, "/loganalytics/v1/workspaces/"+customerID+"/query",
		`{"query":"AzureActivity | project ResourceId"}`)
	out := strings.ToLower(q.Body.String())
	if !strings.Contains(out, "stwatched") {
		t.Errorf("the watched resource's write is missing: %s", q.Body)
	}
	if strings.Contains(out, "stignored") {
		t.Errorf("an operation outside the setting's scope was collected: %s", q.Body)
	}
}

// With no diagnostic setting anywhere, nothing is collected.
//
// Not a tautology: the cheap implementation is to collect every ARM request
// into every workspace, which would fill a workspace somebody created for
// one app with the whole subscription's control plane.
func TestWithNoDiagnosticSettingNothingIsCollected(t *testing.T) {
	srv, _ := newAppServer(t)
	customerID, _ := newWorkspace(t, srv, "law-quiet")
	do(t, srv, "PUT", sub+"/resourceGroups/rg-unaudited", map[string]any{"location": "eastus"})

	q := postRaw(t, srv, "/loganalytics/v1/workspaces/"+customerID+"/query",
		`{"query":"AzureActivity | take 10"}`)
	if q.Code != 200 {
		t.Fatalf("query = %d %s", q.Code, q.Body)
	}
	if strings.Contains(q.Body.String(), "rg-unaudited") {
		t.Errorf("activity was collected with no diagnostic setting asking for it: %s", q.Body)
	}
}

// A data-plane read of the workspace must not log itself.
//
// Querying the workspace is an HTTP request to Nimbus like any other, so
// the obvious implementation logs the query -- and then every query adds a
// row, which a later query reports, so the table grows every time anybody
// looks at it. AzureActivity is the ARM control plane, which is what Azure
// collects there too.
func TestQueryingAWorkspaceDoesNotLogItself(t *testing.T) {
	srv, _ := newAppServer(t)
	customerID, _ := newWorkspace(t, srv, "law-noecho")
	ws := sub + "/resourceGroups/rg-law/providers/Microsoft.OperationalInsights/workspaces/law-noecho"
	do(t, srv, "PUT", sub+"/providers/Microsoft.Insights/diagnosticSettings/all",
		map[string]any{"properties": map[string]any{"workspaceId": ws}})

	for i := 0; i < 3; i++ {
		postRaw(t, srv, "/loganalytics/v1/workspaces/"+customerID+"/query",
			`{"query":"AzureActivity | take 50"}`)
	}
	q := postRaw(t, srv, "/loganalytics/v1/workspaces/"+customerID+"/query",
		`{"query":"AzureActivity | project OperationName"}`)
	if strings.Contains(strings.ToLower(q.Body.String()), "loganalytics") {
		t.Errorf("a data-plane query logged itself into the table it reads: %s", q.Body)
	}
}
