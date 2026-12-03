package azure

import (
	"encoding/json"
	"strings"
	"testing"
)

// azurerm 4.81.0 creates a flexible server through go-azure-sdk's
// postgresql/2025-08-01 servers client, whose CreateOrUpdate and Update
// both declare exactly one expected status, 202. Measured against the
// NovaBank IaC: the default 201 failed every database with
//
//	performing CreateOrUpdate: unexpected status 201 (201 Created)
//
// An UPDATE is held to the same rule, so a later PATCH (maintenance
// window, HA mode) must not answer the generic 200 either.
func TestAPostgresFlexibleServerWritesAnswer202(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := sub + "/resourceGroups/rg-pg"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.DBforPostgreSQL/flexibleServers/psql-ledger"
	server := map[string]any{
		"location": "eastus",
		"sku":      map[string]any{"name": "Standard_D2s_v3", "tier": "GeneralPurpose"},
		"properties": map[string]any{
			"administratorLogin":         "novabank_admin",
			"administratorLoginPassword": "lab-placeholder",
			"version":                    "16",
			"highAvailability":           map[string]any{"mode": "ZoneRedundant"},
		},
	}

	if code, body := do(t, srv, "PUT", id, server); code != 202 {
		t.Fatalf("create = %d, want 202: %v", code, body)
	}
	if code, body := do(t, srv, "PUT", id, server); code != 202 {
		t.Errorf("update by PUT = %d, want 202: %v", code, body)
	}
	if code, body := do(t, srv, "PATCH", id, map[string]any{
		"properties": map[string]any{"maintenanceWindow": map[string]any{"customWindow": "Enabled"}},
	}); code != 202 {
		t.Errorf("update by PATCH = %d, want 202: %v", code, body)
	}
}

// The password is write-only in real Azure: it goes in on create and is
// never returned. Echoing it put a lab credential in every response body,
// the activity feed and state.json -- and a real one, for anybody who
// pointed a real secret at the emulator.
func TestAPostgresFlexibleServerNeverReturnsItsPassword(t *testing.T) {
	srv, store := newTestServer(t)
	rg := sub + "/resourceGroups/rg-pg"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.DBforPostgreSQL/flexibleServers/psql-aml"
	const secret = "do-not-echo-me-1234"
	_, created := do(t, srv, "PUT", id, map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"administratorLogin": "admin", "administratorLoginPassword": secret,
		},
	})
	_, got := do(t, srv, "GET", id, nil)
	res, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{
		"the create response": jsonText(t, created),
		"a GET":               jsonText(t, got),
		"the stored body":     string(res.Body),
	} {
		if strings.Contains(text, secret) {
			t.Errorf("%s carries the administrator password: %s", what, text)
		}
	}
	if login := str(got["properties"].(map[string]any)["administratorLogin"]); login != "admin" {
		t.Errorf("administratorLogin = %q, want it kept: only the password is write-only", login)
	}
}

// fullyQualifiedDomainName is read-only and server-owned; azurerm reads it
// into `fqdn`, which the NovaBank outputs and app settings use. It is
// derived from the name, so a second read cannot disagree with the first,
// and stays under *.nimbus.localhost: the emulator never names a real
// endpoint, even one nothing will connect to.
func TestAPostgresFlexibleServerHasADerivedFQDN(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := sub + "/resourceGroups/rg-pg"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.DBforPostgreSQL/flexibleServers/psql-Fraud"
	do(t, srv, "PUT", id, map[string]any{"location": "eastus", "properties": map[string]any{}})
	_, got := do(t, srv, "GET", id, nil)
	fqdn := str(got["properties"].(map[string]any)["fullyQualifiedDomainName"])
	if want := "psql-fraud." + PostgresSuffix; fqdn != want {
		t.Errorf("fullyQualifiedDomainName = %q, want %q", fqdn, want)
	}
	if !strings.HasSuffix(PostgresSuffix, ".nimbus.localhost") {
		t.Errorf("PostgresSuffix %q leaves *.nimbus.localhost", PostgresSuffix)
	}
	do(t, srv, "PUT", id, map[string]any{"location": "eastus", "properties": map[string]any{}})
	_, again := do(t, srv, "GET", id, nil)
	if f := str(again["properties"].(map[string]any)["fullyQualifiedDomainName"]); f != fqdn {
		t.Errorf("fqdn changed across a re-PUT: %q then %q", fqdn, f)
	}
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
