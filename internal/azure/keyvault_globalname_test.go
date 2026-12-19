package azure

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A Key Vault name is GLOBAL in Azure, because the name is the data-plane
// hostname: {name}.vault.azure.net. Two vaults cannot share one, whatever
// resource group or subscription they are in.
//
// Nimbus used to accept the second. Measured before the fix, against a
// scratch server: `az keyvault create -n kvdupcheck` in rg-a and again in
// rg-b both exited 0 and reported the SAME vaultUri, and Terraform applied two
// azurerm_key_vault resources named kvtfdup in two groups. The data plane
// finds a vault by name alone, so the two ARM resources shared one vault's
// secrets -- and purging either destroyed the other's data. Neither client
// can catch it for us: az only checks the same resource group before its PUT,
// and azurerm only reads the vault in its own group and the deleted-vault
// entry. The server's answer is the only thing that decides.

func vaultBody() map[string]any {
	return map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"tenantId": DefaultTenantID,
			"sku":      map[string]any{"family": "A", "name": "standard"},
		},
	}
}

func vaultID(rg, name string) string {
	return sub + "/resourceGroups/" + rg + "/providers/Microsoft.KeyVault/vaults/" + name
}

func armErrorCode(body map[string]any) (code, message string) {
	e, _ := body["error"].(map[string]any)
	return str(e["code"]), str(e["message"])
}

func TestASecondVaultWithTheSameNameIsRefusedInAnotherGroup(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, rg := range []string{"rg-a", "rg-b", "rg-c"} {
		do(t, srv, "PUT", sub+"/resourceGroups/"+rg, map[string]any{"location": "eastus"})
	}
	if code, body := do(t, srv, "PUT", vaultID("rg-a", "kv-dup"), vaultBody()); code != 201 {
		t.Fatalf("first vault = %d: %v", code, body)
	}

	code, body := do(t, srv, "PUT", vaultID("rg-b", "kv-dup"), vaultBody())
	errCode, msg := armErrorCode(body)
	if code != 409 || errCode != "VaultAlreadyExists" {
		t.Fatalf("second vault with the same name in another group = %d %q, want 409 VaultAlreadyExists: %v",
			code, errCode, body)
	}
	if !strings.Contains(msg, "'kv-dup' is already in use") || !strings.Contains(msg, "globally unique") {
		t.Errorf("message %q does not say the name is taken and that vault names are global", msg)
	}
	if code, _ := do(t, srv, "GET", vaultID("rg-b", "kv-dup"), nil); code != 404 {
		t.Errorf("the refused vault exists anyway: GET = %d", code)
	}

	// ARM compares names without regard to case, and a hostname has no case
	// at all, so a different casing is the same name.
	code, body = do(t, srv, "PUT", vaultID("rg-c", "KV-DUP"), vaultBody())
	if errCode, _ := armErrorCode(body); code != 409 || errCode != "VaultAlreadyExists" {
		t.Errorf("same name in different case = %d %q, want 409 VaultAlreadyExists", code, errCode)
	}
}

// Global means global: a vault in another subscription holds the name too.
func TestAVaultNameIsTakenAcrossSubscriptions(t *testing.T) {
	srv, _ := newTestServer(t)
	const other = "/subscriptions/11111111-1111-1111-1111-111111111111"
	do(t, srv, "PUT", sub+"/resourceGroups/rg-a", map[string]any{"location": "eastus"})
	do(t, srv, "PUT", other+"/resourceGroups/rg-a", map[string]any{"location": "eastus"})
	if code, body := do(t, srv, "PUT", vaultID("rg-a", "kv-sub"), vaultBody()); code != 201 {
		t.Fatalf("first vault = %d: %v", code, body)
	}
	code, body := do(t, srv, "PUT", other+"/resourceGroups/rg-a/providers/Microsoft.KeyVault/vaults/kv-sub", vaultBody())
	if errCode, _ := armErrorCode(body); code != 409 || errCode != "VaultAlreadyExists" {
		t.Errorf("same name in another subscription = %d %q, want 409 VaultAlreadyExists: %v", code, errCode, body)
	}
}

func TestAVaultWithADifferentNameIsStillCreated(t *testing.T) {
	srv, _ := newTestServer(t)
	do(t, srv, "PUT", sub+"/resourceGroups/rg-a", map[string]any{"location": "eastus"})
	do(t, srv, "PUT", sub+"/resourceGroups/rg-b", map[string]any{"location": "eastus"})
	do(t, srv, "PUT", vaultID("rg-a", "kv-one"), vaultBody())
	// A name that merely CONTAINS the other must not collide with it.
	for _, name := range []string{"kv-two", "kv-one2", "kv-on"} {
		if code, body := do(t, srv, "PUT", vaultID("rg-b", name), vaultBody()); code != 201 {
			t.Errorf("vault %q = %d, want 201: %v", name, code, body)
		}
	}
}

// Updating a vault is not creating a second one. ARM resolves ids without
// regard to case, so an update addressed in a different casing reaches the
// same resource and must not be refused as a duplicate of itself.
func TestUpdatingAVaultInAnyCasingIsNotRefused(t *testing.T) {
	srv, _ := newTestServer(t)
	do(t, srv, "PUT", sub+"/resourceGroups/rg-a", map[string]any{"location": "eastus"})
	do(t, srv, "PUT", vaultID("rg-a", "kv-upd"), vaultBody())
	for _, id := range []string{vaultID("rg-a", "kv-upd"), vaultID("RG-A", "KV-UPD")} {
		b := vaultBody()
		b["tags"] = map[string]any{"env": "lab"}
		if code, body := do(t, srv, "PUT", id, b); code != 200 {
			t.Errorf("update via %s = %d, want 200: %v", id, code, body)
		}
	}
}

func TestTheFirstVaultStillWorksAfterTheRefusal(t *testing.T) {
	srv, _ := newTestServer(t)
	do(t, srv, "PUT", sub+"/resourceGroups/rg-a", map[string]any{"location": "eastus"})
	do(t, srv, "PUT", sub+"/resourceGroups/rg-b", map[string]any{"location": "eastus"})
	_, first := do(t, srv, "PUT", vaultID("rg-a", "kv-keep"), vaultBody())
	uri := str(first["properties"].(map[string]any)["vaultUri"])
	u, _ := url.Parse(uri)

	code, set, _ := vaultCall(t, srv, u.Host, "PUT", "/secrets/db?api-version=7.4", `{"value":"before"}`, true)
	if code != 200 {
		t.Fatalf("set a secret = %d: %v", code, set)
	}
	if code, _ := do(t, srv, "PUT", vaultID("rg-b", "kv-keep"), vaultBody()); code != 409 {
		t.Fatalf("duplicate = %d, want 409", code)
	}

	code, got := do(t, srv, "GET", vaultID("rg-a", "kv-keep"), nil)
	if code != 200 || str(got["properties"].(map[string]any)["vaultUri"]) != uri {
		t.Errorf("first vault after the refusal: GET = %d, vaultUri %v", code, got["properties"])
	}
	code, sec, _ := vaultCall(t, srv, u.Host, "GET", "/secrets/db?api-version=7.4", "", true)
	if code != 200 || sec["value"] != "before" {
		t.Errorf("first vault's secret after the refusal = %d %v", code, sec["value"])
	}
	// The refused create must not have touched the data plane either.
	code, _, _ = vaultCall(t, srv, u.Host, "PUT", "/secrets/db2?api-version=7.4", `{"value":"after"}`, true)
	if code != 200 {
		t.Errorf("writing to the first vault after the refusal = %d", code)
	}
}

// checkNameAvailability is the call that asks the same question directly, and
// it used to know only about soft-deleted vaults: a live vault's name came
// back available. Neither `az keyvault create` nor azurerm calls it, but
// Test-AzKeyVaultNameAvailability and the SDKs do, and Microsoft's message
// for a taken name is the one asserted here.
func TestCheckNameAvailabilitySaysALiveVaultsNameIsTaken(t *testing.T) {
	srv, _ := newTestServer(t)
	do(t, srv, "PUT", sub+"/resourceGroups/rg-a", map[string]any{"location": "eastus"})
	do(t, srv, "PUT", vaultID("rg-a", "kv-live"), vaultBody())

	check := func(name string) map[string]any {
		_, avail := do(t, srv, "POST", sub+"/providers/Microsoft.KeyVault/checkNameAvailability",
			map[string]any{"name": name, "type": "Microsoft.KeyVault/vaults"})
		return avail
	}
	for _, name := range []string{"kv-live", "KV-Live"} {
		avail := check(name)
		want := "The vault name '" + name + "' is already in use. " +
			"Vault names are globally unique so it is possible that the name is already taken."
		if avail["nameAvailable"] != false || avail["reason"] != "AlreadyExists" || avail["message"] != want {
			t.Errorf("checkNameAvailability(%q) = %v, want taken with Microsoft's message", name, avail)
		}
	}
	if avail := check("kv-free"); avail["nameAvailable"] != true {
		t.Errorf("a free name reported unavailable: %v", avail)
	}
}

// newPersistedServer starts an Azure server over a data directory, which is
// what `nimbus start --persist` does: the core store is loaded from
// state.json before New, and Key Vault's data plane from {dir}/keyvault.
func newPersistedServer(t *testing.T, dir string) *httptest.Server {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, dir)
	if err != nil {
		t.Fatal(err)
	}
	var az *Server
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { az.ServeHTTP(w, r) }))
	az = New(Config{PublicURL: srv.URL, DataDir: dir}, store, bus)
	az.useDocker(docker.NewFakeFor(t))
	testServers[srv] = az
	t.Cleanup(func() { delete(testServers, srv); srv.Close() })
	return srv
}

func TestTheRefusalSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	srv := newPersistedServer(t, dir)
	do(t, srv, "PUT", sub+"/resourceGroups/rg-a", map[string]any{"location": "eastus"})
	do(t, srv, "PUT", sub+"/resourceGroups/rg-b", map[string]any{"location": "eastus"})
	if code, body := do(t, srv, "PUT", vaultID("rg-a", "kv-persist"), vaultBody()); code != 201 {
		t.Fatalf("first vault = %d: %v", code, body)
	}
	srv.Close()

	again := newPersistedServer(t, dir)
	code, body := do(t, again, "PUT", vaultID("rg-b", "kv-persist"), vaultBody())
	if errCode, _ := armErrorCode(body); code != 409 || errCode != "VaultAlreadyExists" {
		t.Errorf("duplicate after a restart = %d %q, want 409 VaultAlreadyExists: %v", code, errCode, body)
	}
	if code, _ := do(t, again, "GET", vaultID("rg-a", "kv-persist"), nil); code != 200 {
		t.Errorf("the first vault after a restart: GET = %d", code)
	}
}

// A store written before this check existed may already hold two vaults of
// one name. Refusing to load it would break somebody's lab, so both load
// unchanged and keep working exactly as before -- sharing one data-plane
// vault, as they always did -- and startup says so, once per name.
func TestAPersistedStoreWithDuplicateVaultsLoadsAndWarns(t *testing.T) {
	dir := t.TempDir()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, dir)
	if err != nil {
		t.Fatal(err)
	}
	// Written straight into the store, as the old server would have left it.
	for _, rg := range []string{"rg-a", "rg-b"} {
		rgID := sub + "/resourceGroups/" + rg
		rgRaw, _ := json.Marshal(map[string]any{"id": rgID, "name": rg, "location": "eastus",
			"type": "Microsoft.Resources/resourceGroups", "properties": map[string]any{"provisioningState": "Succeeded"}})
		store.Put(&core.Resource{Cloud: "azure", ID: rgID, Type: "Microsoft.Resources/resourceGroups", Name: rg,
			ParentID: sub, Location: "eastus", Body: rgRaw, CreatedAt: time.Now(), UpdatedAt: time.Now()})
		id := vaultID(rg, "kv-old")
		raw, _ := json.Marshal(map[string]any{"id": id, "name": "kv-old", "type": typeKeyVault,
			"location": "eastus", "properties": map[string]any{}})
		store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeKeyVault, Name: "kv-old",
			ParentID: sub + "/resourceGroups/" + rg, Location: "eastus", Body: raw,
			CreatedAt: time.Now(), UpdatedAt: time.Now()})
	}

	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	srv := newPersistedServer(t, dir)
	log.SetOutput(prev)

	if n := strings.Count(logs.String(), "'kv-old'"); n != 1 {
		t.Errorf("startup named the duplicated vault %d times, want once:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "rg-a") || !strings.Contains(logs.String(), "rg-b") {
		t.Errorf("the warning does not say where the duplicates are:\n%s", logs.String())
	}
	for _, rg := range []string{"rg-a", "rg-b"} {
		if code, _ := do(t, srv, "GET", vaultID(rg, "kv-old"), nil); code != 200 {
			t.Errorf("persisted duplicate in %s: GET = %d", rg, code)
		}
		// An update to an existing duplicate is still an update.
		if code, body := do(t, srv, "PUT", vaultID(rg, "kv-old"), vaultBody()); code != 200 {
			t.Errorf("updating the persisted duplicate in %s = %d: %v", rg, code, body)
		}
	}
}
