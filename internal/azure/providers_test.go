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
// real API version per type. A type that is not in it (virtualNetworks,
// storageAccounts, vaults, managedClusters) still has nothing to report,
// and az still says "not found" for it -- recorded in the roadmap.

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
	t.Fatalf("no stable api version for %q: %v", resourceType, versions)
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
