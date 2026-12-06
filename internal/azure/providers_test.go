package azure

import (
	"net/http"
	"strings"
	"testing"
)

// `az resource show --ids X` without --api-version asks the PROVIDER which
// versions a type has, and picks one.
//
// Measured before this was fixed, with az 2.90.0 against a scratch server:
// `az resource show --ids .../containerApps/web` failed with "Resource type
// containerApps not found." (exit 1) and the same call with
// `--api-version 2024-03-01` answered. The --debug trace shows the one
// request it made first, `GET /subscriptions/{sub}/providers/Microsoft.App`,
// and Nimbus answered every namespace with `"resourceTypes": []`. az's
// resolver (command_modules/resource/custom.py, resolve_api_version) looks
// the type up case-insensitively in that list -- the TOP-LEVEL type for a
// child, the parent's segment of the path -- and takes the first version
// that is not a preview. So managedEnvironments and virtualNetworks failed
// identically: the gap was every type, not containerApps.
//
// The versions come from the spec table, the one place Nimbus records a
// real API version per type, plus a few hooked types measured against az.

func resolveLikeAz(t *testing.T, provider map[string]any, resourceType string) string {
	t.Helper()
	types, _ := provider["resourceTypes"].([]any)
	var match []map[string]any
	for _, it := range types {
		m, _ := it.(map[string]any)
		if strings.EqualFold(str(m["resourceType"]), resourceType) {
			match = append(match, m)
		}
	}
	if len(match) != 1 {
		t.Fatalf("%d resourceTypes entries match %q in %v", len(match), resourceType, provider)
	}
	versions, _ := match[0]["apiVersions"].([]any)
	for _, v := range versions {
		if s := str(v); !strings.Contains(strings.ToLower(s), "preview") {
			return s
		}
	}
	// As az does: with no stable version, the first listed one.
	if len(versions) > 0 {
		return str(versions[0])
	}
	t.Fatalf("no api version for %q: %v", resourceType, versions)
	return ""
}

func TestAProviderListsItsTypesWithAnAPIVersion(t *testing.T) {
	srv, _ := newTestServer(t)
	code, app := do(t, srv, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID+"/providers/Microsoft.App?api-version=2024-11-01", nil)
	if code != 200 {
		t.Fatalf("GET provider = %d %v", code, app)
	}
	if got := resolveLikeAz(t, app, "containerApps"); got != specTypes["microsoft.app/containerapps"].APIVersion {
		t.Errorf("containerApps resolves to %q, want the spec table's version", got)
	}
	resolveLikeAz(t, app, "managedEnvironments")

	// And every type the spec table knows is listed under its own
	// namespace, in the provider LIST too.
	code, list := do(t, srv, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID+"/providers?api-version=2024-11-01", nil)
	if code != 200 {
		t.Fatalf("GET providers = %d %v", code, list)
	}
	byNS := map[string]map[string]any{}
	for _, it := range list["value"].([]any) {
		m := it.(map[string]any)
		byNS[strings.ToLower(str(m["namespace"]))] = m
	}
	for typ, info := range specTypes {
		ns, rt, _ := strings.Cut(typ, "/")
		p := byNS[ns]
		if p == nil {
			t.Errorf("namespace %s of spec type %s is not listed", ns, typ)
			continue
		}
		if got := resolveLikeAz(t, p, rt); got != info.APIVersion {
			t.Errorf("%s resolves to %q, want %q", typ, got, info.APIVersion)
		}
	}
}

// Resolving a version is not the same as reading the resource: the read
// after it must answer, with the version az chose.
func TestAContainerAppReadsWithTheResolvedVersion(t *testing.T) {
	srv, _ := newAppServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	mustPut(t, srv, appPath("web"), containerAppBody("nginx:alpine"))
	_, app := do(t, srv, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID+"/providers/Microsoft.App?api-version=2024-11-01", nil)
	for _, v := range []string{resolveLikeAz(t, app, "containerApps"), "2024-03-01"} {
		code, body := do(t, srv, http.MethodGet, appPath("web")+"?api-version="+v, nil)
		if code != 200 || str(body["name"]) != "web" {
			t.Errorf("GET with api-version %s = %d %v", v, code, body)
		}
	}
}

// Four hooked types the spec table does not cover answer az too, each with
// the api-version az itself sends for that type. Measured with az 2.90.0
// --debug on 2026-12-05: `az network vnet create/show` sends 2025-07-01,
// `az storage account` 2025-08-01, `az keyvault create/show` 2026-02-01 and
// `az aks show` 2026-05-01. Before this, `az resource show --ids` without
// --api-version failed on each with "Resource type X not found.", and a
// subnet failed on virtualNetworks, its top-level type.
func TestHookedTypesOutsideTheSpecTableListTheVersionAzSends(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, c := range []struct{ ns, typ, version string }{
		{"Microsoft.Network", "virtualNetworks", "2025-07-01"},
		{"Microsoft.Storage", "storageAccounts", "2025-08-01"},
		{"Microsoft.KeyVault", "vaults", "2026-02-01"},
		{"Microsoft.ContainerService", "managedClusters", "2026-05-01"},
	} {
		code, p := do(t, srv, http.MethodGet,
			"/subscriptions/"+DefaultSubscriptionID+"/providers/"+c.ns+"?api-version=2024-11-01", nil)
		if code != 200 {
			t.Fatalf("GET provider %s = %d %v", c.ns, code, p)
		}
		if got := resolveLikeAz(t, p, c.typ); got != c.version {
			t.Errorf("%s/%s resolves to %q, want %q", c.ns, c.typ, got, c.version)
		}
	}
	// A spec-table type is unchanged.
	_, app := do(t, srv, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID+"/providers/Microsoft.App?api-version=2024-11-01", nil)
	if got := resolveLikeAz(t, app, "containerApps"); got != "2025-07-01" {
		t.Errorf("containerApps resolves to %q, want 2025-07-01", got)
	}
}

// Eight more hooked top-level types, each with the api-version az 2.90.0
// itself sends for that type, captured with --debug on 2026-12-06 from
// its own create (or list) and show commands: `az identity`, `az acr show`,
// `az eventgrid topic`, `az monitor log-analytics workspace`, `az network
// traffic-manager profile`, `az apim`, `az role assignment` and `az
// deployment group`. Before, `az resource show --ids` without
// --api-version said "Resource type X not found." for each. Four are
// previews; az's resolver (resource/custom.py, resolve_api_version) takes
// the first stable version and, when there is none, the first listed, so a
// preview-only list resolves.
//
// Management groups are deliberately absent: az refuses their tenant-scope
// id client-side (azure.mgmt.core.tools requires /subscriptions/), so no
// listed version would ever be read.
func TestEightMoreHookedTypesListTheVersionAzSends(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, c := range []struct{ ns, typ, version string }{
		{"Microsoft.ManagedIdentity", "userAssignedIdentities", "2025-05-31-preview"},
		{"Microsoft.ContainerRegistry", "registries", "2026-03-01-preview"},
		{"Microsoft.EventGrid", "topics", "2021-10-15-preview"},
		{"Microsoft.OperationalInsights", "workspaces", "2025-02-01"},
		{"Microsoft.Network", "trafficManagerProfiles", "2024-04-01-preview"},
		{"Microsoft.ApiManagement", "service", "2022-08-01"},
		{"Microsoft.Authorization", "roleAssignments", "2022-04-01"},
		{"Microsoft.Resources", "deployments", "2025-04-01"},
		// The four from 2026-12-05 are unchanged.
		{"Microsoft.Network", "virtualNetworks", "2025-07-01"},
		{"Microsoft.Storage", "storageAccounts", "2025-08-01"},
		{"Microsoft.KeyVault", "vaults", "2026-02-01"},
		{"Microsoft.ContainerService", "managedClusters", "2026-05-01"},
		// And a spec-table type.
		{"Microsoft.App", "containerApps", "2025-07-01"},
	} {
		code, p := do(t, srv, http.MethodGet,
			"/subscriptions/"+DefaultSubscriptionID+"/providers/"+c.ns+"?api-version=2024-11-01", nil)
		if code != 200 {
			t.Fatalf("GET provider %s = %d %v", c.ns, code, p)
		}
		if got := resolveLikeAz(t, p, c.typ); got != c.version {
			t.Errorf("%s/%s resolves to %q, want %q", c.ns, c.typ, got, c.version)
		}
	}
}
