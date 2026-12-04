package azure

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A VM's managed identity gets a token from IMDS's token path, as on Azure:
//
//	GET /metadata/identity/oauth2/token?api-version=2018-02-01&resource=...
//	Metadata: true
//
// answered with access_token, refresh_token, expires_in, expires_on,
// not_before, resource and token_type (learn.microsoft.com/en-us/entra/
// identity/managed-identities-azure-resources/how-to-use-vm-token, read
// 2026-12-04). msal and azure-identity find it through
// AZURE_POD_IDENTITY_AUTHORITY_HOST (msal 1.39.0 managed_identity.py,
// azure-identity 1.27.1 _credentials/imds.py).

const uaiOne = "/subscriptions/" + DefaultSubscriptionID +
	"/resourceGroups/rg-vm/providers/Microsoft.ManagedIdentity/userAssignedIdentities/one"
const uaiTwo = "/subscriptions/" + DefaultSubscriptionID +
	"/resourceGroups/rg-vm/providers/Microsoft.ManagedIdentity/userAssignedIdentities/two"

// putIdentityVM stores a VM with the given identity block (nil for none)
// and returns its id and the body ARM answered with.
func putIdentityVM(t *testing.T, srv *httptest.Server, identity map[string]any) (string, map[string]any) {
	t.Helper()
	rg := sub + "/resourceGroups/rg-vm"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.Compute/virtualMachines/vm-nimbus"
	var body map[string]any
	if err := json.Unmarshal([]byte(vmBody("#!/bin/sh\n")), &body); err != nil {
		t.Fatal(err)
	}
	if identity != nil {
		body["identity"] = identity
	}
	if code, got := do(t, srv, "PUT", id, body); code >= 300 {
		t.Fatalf("PUT vm = %d %v", code, got)
	}
	_, read := do(t, srv, "GET", id, nil)
	return id, read
}

// imdsToken asks the VM's metadata handler for a token, with the header
// and parameters msal sends.
func imdsToken(t *testing.T, az *Server, id string, header bool, q url.Values) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metadata/identity/oauth2/token?"+q.Encode(), nil)
	if header {
		req.Header.Set("Metadata", "true")
	}
	rec := httptest.NewRecorder()
	az.vmMetadata(id).ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func tokenQuery(extra ...string) url.Values {
	q := url.Values{"api-version": {"2018-02-01"}, "resource": {"https://management.azure.com/"}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	return q
}

func claimsOf(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		t.Fatalf("not a JWT: %q", token)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("claims: %v", err)
	}
	var c map[string]any
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("claims: %v", err)
	}
	return c
}

func TestASystemAssignedIdentityGetsATokenForItsPrincipal(t *testing.T) {
	srv, az, _ := vmTestServer(t)
	id, read := putIdentityVM(t, srv, map[string]any{"type": "SystemAssigned"})
	principal := str(read["identity"].(map[string]any)["principalId"])
	if principal == "" {
		t.Fatalf("the VM has no principalId: %v", read["identity"])
	}

	code, out := imdsToken(t, az, id, true, tokenQuery())
	if code != 200 {
		t.Fatalf("token = %d %v", code, out)
	}
	for _, f := range []string{"access_token", "refresh_token", "expires_in", "expires_on", "not_before", "resource", "token_type"} {
		if _, ok := out[f]; !ok {
			t.Errorf("the response has no %s: %v", f, out)
		}
	}
	if out["resource"] != "https://management.azure.com/" || out["token_type"] != "Bearer" {
		t.Errorf("resource/token_type = %v/%v", out["resource"], out["token_type"])
	}
	// The documented example sends the numbers as strings, and msal
	// int()s expires_in.
	if _, err := strconv.Atoi(str(out["expires_in"])); err != nil {
		t.Errorf("expires_in = %v, want a decimal string", out["expires_in"])
	}
	on, err := strconv.ParseInt(str(out["expires_on"]), 10, 64)
	if err != nil || time.Until(time.Unix(on, 0)) < 50*time.Minute {
		t.Errorf("expires_on = %v, want about an hour from now", out["expires_on"])
	}

	c := claimsOf(t, str(out["access_token"]))
	if c["oid"] != principal {
		t.Errorf("oid = %v, want the VM's principalId %s", c["oid"], principal)
	}
	if c["aud"] != "https://management.azure.com/" {
		t.Errorf("aud = %v", c["aud"])
	}
	if appid := str(c["appid"]); appid == "" || appid == principal {
		t.Errorf("appid = %q, want a client id distinct from the principal", appid)
	}
}

func TestAUserAssignedIdentityIsChosenByItsClientID(t *testing.T) {
	srv, az, _ := vmTestServer(t)
	id, read := putIdentityVM(t, srv, map[string]any{
		"type":                   "SystemAssigned, UserAssigned",
		"userAssignedIdentities": map[string]any{uaiOne: map[string]any{}, uaiTwo: map[string]any{}},
	})
	entries := read["identity"].(map[string]any)["userAssignedIdentities"].(map[string]any)
	two := entries[uaiTwo].(map[string]any)

	for _, sel := range [][2]string{
		{"client_id", str(two["clientId"])},
		{"object_id", str(two["principalId"])},
		{"msi_res_id", uaiTwo},
	} {
		code, out := imdsToken(t, az, id, true, tokenQuery(sel[0], sel[1]))
		if code != 200 {
			t.Fatalf("%s: token = %d %v", sel[0], code, out)
		}
		c := claimsOf(t, str(out["access_token"]))
		if c["oid"] != two["principalId"] || c["appid"] != two["clientId"] {
			t.Errorf("%s: oid/appid = %v/%v, want identity two's %v/%v",
				sel[0], c["oid"], c["appid"], two["principalId"], two["clientId"])
		}
	}

	if code, out := imdsToken(t, az, id, true, tokenQuery("client_id", "99999999-9999-9999-9999-999999999999")); code != 401 || out["error"] != "unauthorized_client" {
		t.Errorf("a client_id the VM does not have = %d %v, want 401 unauthorized_client", code, out)
	}
}

func TestAVMWithNoIdentityIsRefused(t *testing.T) {
	srv, az, _ := vmTestServer(t)
	id, _ := putIdentityVM(t, srv, nil)
	code, out := imdsToken(t, az, id, true, tokenQuery())
	if code != 401 || out["error"] != "unauthorized_client" || out["access_token"] != nil {
		t.Errorf("a VM with no identity = %d %v, want 401 unauthorized_client", code, out)
	}
}

func TestATokenRequestNeedsTheMetadataHeaderAndAResource(t *testing.T) {
	srv, az, _ := vmTestServer(t)
	id, _ := putIdentityVM(t, srv, map[string]any{"type": "SystemAssigned"})

	if code, out := imdsToken(t, az, id, false, tokenQuery()); code != 400 || out["error"] != "bad_request_102" {
		t.Errorf("no Metadata header = %d %v, want 400 bad_request_102", code, out)
	}
	q := tokenQuery()
	q.Del("resource")
	if code, out := imdsToken(t, az, id, true, q); code != 400 || out["error"] != "invalid_request" {
		t.Errorf("no resource = %d %v, want 400 invalid_request", code, out)
	}
}

// The VM is told where its IMDS is, through the variable msal and
// azure-identity read.
func TestAVMIsToldWhereItsIMDSIs(t *testing.T) {
	srv, az, f := vmTestServer(t)
	id, _ := putIdentityVM(t, srv, map[string]any{"type": "SystemAssigned"})
	waitForProvisioning(t, srv, id, "Succeeded")
	opts, ok := f.LastRunOptionsFor(az.vms.Get(id).Container)
	if !ok {
		t.Fatal("no container was started")
	}
	host := opts.Env["AZURE_POD_IDENTITY_AUTHORITY_HOST"]
	if !strings.HasPrefix(host, "http://") || !strings.Contains(host, ":") {
		t.Errorf("AZURE_POD_IDENTITY_AUTHORITY_HOST = %q, want http://host:port", host)
	}
}

// The token is the identity's: with enforcement on, an ARM read its Reader
// assignment allows succeeds and a write is refused.
func TestAnIMDSTokenIsGovernedByTheIdentitysAssignments(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	az := serverOf(t, srv)
	id, read := putIdentityVM(t, srv, map[string]any{"type": "SystemAssigned"})
	principal := str(read["identity"].(map[string]any)["principalId"])
	assign(t, srv, sub+"/resourceGroups/rg-vm", roleReader, principal)

	code, out := imdsToken(t, az, id, true, tokenQuery())
	if code != 200 {
		t.Fatalf("token = %d %v", code, out)
	}
	oid := str(claimsOf(t, str(out["access_token"]))["oid"])

	if code, body := asPrincipal(t, srv, oid, http.MethodGet, sub+"/resourceGroups/rg-vm", nil); code != 200 {
		t.Errorf("a read under Reader = %d %v", code, body)
	}
	code, body := asPrincipal(t, srv, oid, http.MethodPut,
		sub+"/resourceGroups/rg-vm/providers/Microsoft.Network/virtualNetworks/vnet",
		map[string]any{"location": "eastus", "properties": map[string]any{
			"addressSpace": map[string]any{"addressPrefixes": []string{"10.0.0.0/16"}}}})
	if code != 403 || errorCode(body) != "AuthorizationFailed" {
		t.Errorf("a write under Reader = %d %v, want 403 AuthorizationFailed", code, body)
	}
}
