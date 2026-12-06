package azure

import (
	"net/http"
	"strings"
	"testing"
)

// A container app reports its environment under BOTH names.
//
// Measured with az 2.90.0 on 2026-12-05: `az containerapp logs show`
// failed with `KeyError: 'name'` for every app. Its validator,
// _ping_containerapp_if_need (containerapp/_validators.py), parses
// properties.environmentId, and Nimbus returned only managedEnvironmentId
// -- the name azurerm sends, which the 2025-07-01 spec marks "Deprecated.
// Resource ID of the Container App's environment." beside the current
// environmentId. It failed for an INTERNAL-ingress app too: the validator
// means to skip those, but az's safe_get returns its default for any falsy
// value, so `external: false` reads as None and the check never matches.
//
// So each name is filled from the other when a client sent only one --
// azurerm sends managedEnvironmentId, `az containerapp create` sends
// environmentId -- and a value a client did send is never replaced.
// Microsoft's example responses were not checked, so returning both is
// Nimbus's choice.

const otherEnvPath = "/subscriptions/" + DefaultSubscriptionID +
	"/resourceGroups/rg/providers/Microsoft.App/managedEnvironments/other"

func envFields(t *testing.T, body map[string]any) (envID, managedEnvID string) {
	t.Helper()
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		t.Fatalf("no properties in %v", body)
	}
	return str(props["environmentId"]), str(props["managedEnvironmentId"])
}

// az's own parse needs a full environment id: its name, its group and its
// type are what it reads next.
func assertAzCanParse(t *testing.T, envID string) {
	t.Helper()
	parts := strings.Split(strings.Trim(envID, "/"), "/")
	if len(parts) != 8 || !strings.EqualFold(parts[6], "managedEnvironments") || parts[7] == "" || parts[3] == "" {
		t.Errorf("environmentId %q is not a managed environment id az can parse", envID)
	}
}

func TestAContainerAppReportsEnvironmentIdAsWellAsManagedEnvironmentId(t *testing.T) {
	srv, _ := newAppServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})

	// The shape azurerm sends: managedEnvironmentId only.
	code, put := do(t, srv, http.MethodPut, appPath("web"), containerAppBody("nginx:alpine"))
	if code >= 300 {
		t.Fatalf("creating the app: %d %v", code, put)
	}
	_, got := do(t, srv, http.MethodGet, appPath("web"), nil)
	for name, body := range map[string]map[string]any{"PUT response": put, "GET": got} {
		envID, managed := envFields(t, body)
		if managed != envPath {
			t.Errorf("%s: managedEnvironmentId = %q, want %q", name, managed, envPath)
		}
		if envID != envPath {
			t.Errorf("%s: environmentId = %q, want %q (az containerapp logs show parses it)", name, envID, envPath)
		}
		assertAzCanParse(t, envID)
	}
}

// az's validator reaches the environment parse for an internal app as
// well, so it needs the field just the same; and nothing else about the
// app changes -- its ingress is still internal.
func TestAnInternalAppReportsBothAndStaysInternal(t *testing.T) {
	srv, _ := newAppServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	body := containerAppBody("nginx:alpine")
	body["properties"].(map[string]any)["configuration"].(map[string]any)["ingress"].(map[string]any)["external"] = false
	mustPut(t, srv, appPath("inner"), body)

	_, got := do(t, srv, http.MethodGet, appPath("inner"), nil)
	envID, managed := envFields(t, got)
	if envID != envPath || managed != envPath {
		t.Errorf("environmentId = %q, managedEnvironmentId = %q, want both %q", envID, managed, envPath)
	}
	ingress := got["properties"].(map[string]any)["configuration"].(map[string]any)["ingress"].(map[string]any)
	if ingress["external"] != false {
		t.Errorf("ingress.external = %v, want false", ingress["external"])
	}
}

// The shape `az containerapp create` sends: environmentId only.
func TestAnAppCreatedWithEnvironmentIdReportsManagedEnvironmentIdToo(t *testing.T) {
	srv, _ := newAppServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	body := containerAppBody("nginx:alpine")
	props := body["properties"].(map[string]any)
	delete(props, "managedEnvironmentId")
	props["environmentId"] = envPath
	mustPut(t, srv, appPath("fromaz"), body)

	_, got := do(t, srv, http.MethodGet, appPath("fromaz"), nil)
	envID, managed := envFields(t, got)
	if envID != envPath || managed != envPath {
		t.Errorf("environmentId = %q, managedEnvironmentId = %q, want both %q", envID, managed, envPath)
	}
}

// A value the client sent is the client's: when it sends both, neither is
// rewritten from the other, even if they disagree.
func TestBothEnvironmentFieldsAreKeptAsSent(t *testing.T) {
	srv, _ := newAppServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	mustPut(t, srv, otherEnvPath, map[string]any{"location": "eastus"})
	body := containerAppBody("nginx:alpine")
	body["properties"].(map[string]any)["environmentId"] = otherEnvPath
	mustPut(t, srv, appPath("both"), body)

	_, got := do(t, srv, http.MethodGet, appPath("both"), nil)
	envID, managed := envFields(t, got)
	if managed != envPath {
		t.Errorf("managedEnvironmentId = %q, want the %q the client sent", managed, envPath)
	}
	if envID != otherEnvPath {
		t.Errorf("environmentId = %q, want the %q the client sent", envID, otherEnvPath)
	}
}
