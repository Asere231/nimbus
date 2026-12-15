package keyvault

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// CERTIFICATE ISSUERS. Measured 2026-12-15, before any of this existed:
// `/certificates/issuers/...` fell through to the certificate handler, so
// `az keyvault certificate issuer create` answered "MethodNotAllowed: PUT is
// not supported on /certificates/issuers/myca" and `az keyvault certificate
// issuer list` answered "CertificateNotFound: A certificate with (name/id)
// ISSUERS was not found in this key vault" -- blaming a certificate named
// `issuers`, which names nothing about issuers at all. azurerm 4.81.0's
// `azurerm_key_vault_certificate_issuer` failed the apply on the same 405.
//
// An issuer RECORD is stored metadata and needs no network: the CA is only
// reached when a certificate is issued THROUGH it, and that stays refused.

func TestAnIssuerRecordRoundTrips(t *testing.T) {
	srv, _ := newTestVault(t)

	// Microsoft's Set Certificate Issuer reference (read 2026-12-15) gives
	// `provider` as the one required field, with optional attributes,
	// credentials and org_details, and success as 200.
	body := `{"provider":"DigiCert",` +
		`"credentials":{"account_id":"acct1","pwd":"secret"},` +
		`"org_details":{"admin_details":[{"first_name":"A","last_name":"B",` +
		`"email":"a@example.com","phone":"555"}]},` +
		`"attributes":{"enabled":true}}`
	code, out, _ := call(t, srv, "PUT", "/certificates/issuers/myca?api-version=7.4", body)
	if code != 200 {
		t.Fatalf("set issuer = %d: %v", code, out)
	}
	if got, _ := out["provider"].(string); got != "DigiCert" {
		t.Errorf("provider = %q, want DigiCert", got)
	}
	if id, _ := out["id"].(string); !strings.HasSuffix(id, "/certificates/issuers/myca") {
		t.Errorf("id = %q, want it to end in /certificates/issuers/myca", id)
	}

	code, got, _ := call(t, srv, "GET", "/certificates/issuers/myca?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("get issuer = %d: %v", code, got)
	}
	if p, _ := got["provider"].(string); p != "DigiCert" {
		t.Errorf("provider after a read = %q", p)
	}
	// org_details and credentials round-trip, because azurerm reads
	// account_id and org_id back and compares them.
	org, _ := got["org_details"].(map[string]any)
	admins, _ := org["admin_details"].([]any)
	if len(admins) != 1 {
		t.Fatalf("admin_details = %v", org)
	}
	if first, _ := admins[0].(map[string]any)["first_name"].(string); first != "A" {
		t.Errorf("admin first_name = %q", first)
	}
}

// The PASSWORD is write-only, as every credential in this project is: a
// client sends it and the vault never hands it back.
func TestAnIssuersPasswordIsNeverReturned(t *testing.T) {
	srv, _ := newTestVault(t)
	code, out, _ := call(t, srv, "PUT", "/certificates/issuers/pw?api-version=7.4",
		`{"provider":"DigiCert","credentials":{"account_id":"acct1","pwd":"hunter2"}}`)
	if code != 200 {
		t.Fatalf("set = %d: %v", code, out)
	}
	for _, where := range []string{"the create's answer", "a later read"} {
		if strings.Contains(mustJSON(out), "hunter2") {
			t.Errorf("%s carries the issuer password", where)
		}
		// account_id still comes back: azurerm stores and compares it.
		creds, _ := out["credentials"].(map[string]any)
		if id, _ := creds["account_id"].(string); id != "acct1" {
			t.Errorf("%s: account_id = %q, want acct1", where, id)
		}
		_, out, _ = call(t, srv, "GET", "/certificates/issuers/pw?api-version=7.4", "")
	}
}

func TestIssuersAreListedAndDeleted(t *testing.T) {
	srv, _ := newTestVault(t)
	for _, n := range []string{"ca-one", "ca-two"} {
		if code, out, _ := call(t, srv, "PUT", "/certificates/issuers/"+n+"?api-version=7.4",
			`{"provider":"DigiCert"}`); code != 200 {
			t.Fatalf("set %s = %d: %v", n, code, out)
		}
	}

	code, list, _ := call(t, srv, "GET", "/certificates/issuers?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("list = %d: %v", code, list)
	}
	items, _ := list["value"].([]any)
	if len(items) != 2 {
		t.Fatalf("listed %d issuers, want 2: %v", len(items), list)
	}
	// A LIST entry carries the id and the provider, which is what az prints.
	first, _ := items[0].(map[string]any)
	if _, ok := first["id"]; !ok {
		t.Errorf("a list entry has no id: %v", first)
	}

	code, del, _ := call(t, srv, "DELETE", "/certificates/issuers/ca-one?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("delete = %d: %v", code, del)
	}
	// The deleted issuer's record comes back with the delete, as Key Vault's
	// delete operations do.
	if p, _ := del["provider"].(string); p != "DigiCert" {
		t.Errorf("the delete's answer does not carry the record: %v", del)
	}
	code, _, _ = call(t, srv, "GET", "/certificates/issuers/ca-one?api-version=7.4", "")
	if code != 404 {
		t.Errorf("a deleted issuer reads %d, want 404", code)
	}
	_, list, _ = call(t, srv, "GET", "/certificates/issuers?api-version=7.4", "")
	if items, _ := list["value"].([]any); len(items) != 1 {
		t.Errorf("after the delete the list holds %d, want 1", len(items))
	}
}

// An empty list is an EMPTY LIST, not a 404: a vault with no issuers is the
// ordinary state of every vault here, and a client reading a 404 as "this
// vault cannot do issuers" would be told something false.
func TestAVaultWithNoIssuersListsNone(t *testing.T) {
	srv, _ := newTestVault(t)
	code, list, _ := call(t, srv, "GET", "/certificates/issuers?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("list with no issuers = %d: %v", code, list)
	}
	items, ok := list["value"].([]any)
	if !ok || len(items) != 0 {
		t.Errorf("value = %v, want an empty array", list["value"])
	}
}

// A missing issuer is its OWN not-found, naming the issuer. Before this
// existed the path fell through and reported a CERTIFICATE named `issuers`.
func TestAMissingIssuerIsNotFoundByName(t *testing.T) {
	srv, _ := newTestVault(t)
	for _, method := range []string{"GET", "DELETE"} {
		code, out, _ := call(t, srv, method, "/certificates/issuers/nosuch?api-version=7.4", "")
		if code != 404 {
			t.Errorf("%s a missing issuer = %d, want 404", method, code)
			continue
		}
		msg := mustJSON(out)
		if !strings.Contains(msg, "nosuch") || !strings.Contains(strings.ToLower(msg), "issuer") {
			t.Errorf("%s: the refusal does not name the issuer: %s", method, msg)
		}
		if strings.Contains(msg, "CertificateNotFound") {
			t.Errorf("%s: a missing issuer is reported as a missing certificate: %s", method, msg)
		}
	}
}

// `provider` is required, per the reference.
func TestAnIssuerWithNoProviderIsRefused(t *testing.T) {
	srv, _ := newTestVault(t)
	code, out, _ := call(t, srv, "PUT", "/certificates/issuers/noprov?api-version=7.4", `{}`)
	if code != 400 {
		t.Fatalf("issuer with no provider = %d: %v", code, out)
	}
	if msg := mustJSON(out); !strings.Contains(msg, "provider") {
		t.Errorf("the refusal does not name the field: %s", msg)
	}
}

// A PATCH updates a record in place, which is what `az keyvault certificate
// issuer update` sends.
func TestAnIssuerRecordIsUpdatedInPlace(t *testing.T) {
	srv, _ := newTestVault(t)
	if code, _, _ := call(t, srv, "PUT", "/certificates/issuers/upd?api-version=7.4",
		`{"provider":"DigiCert","credentials":{"account_id":"first"}}`); code != 200 {
		t.Fatal("set failed")
	}
	code, out, _ := call(t, srv, "PATCH", "/certificates/issuers/upd?api-version=7.4",
		`{"credentials":{"account_id":"second"}}`)
	if code != 200 {
		t.Fatalf("patch = %d: %v", code, out)
	}
	creds, _ := out["credentials"].(map[string]any)
	if id, _ := creds["account_id"].(string); id != "second" {
		t.Errorf("account_id after a patch = %q, want second", id)
	}
	// A field the patch did not mention is kept.
	if p, _ := out["provider"].(string); p != "DigiCert" {
		t.Errorf("provider after a patch = %q, want DigiCert", p)
	}
}

// THE LINE THAT MATTERS: a stored issuer record does not make a non-Self
// issuer able to issue. The record is metadata; issuing needs a CA, and
// Nimbus makes no network call. A client that could store an issuer and then
// have certificates silently self-signed under its name would be told its
// corporate CA had signed something it never saw.
func TestAStoredIssuerStillCannotIssue(t *testing.T) {
	srv, _ := newTestVault(t)
	if code, _, _ := call(t, srv, "PUT", "/certificates/issuers/corpca?api-version=7.4",
		`{"provider":"DigiCert"}`); code != 200 {
		t.Fatal("set issuer failed")
	}
	code, out, _ := call(t, srv, "POST", "/certificates/viaca/create?api-version=7.4",
		`{"policy":{"issuer":{"name":"corpca"},"x509_props":{"subject":"CN=a"}}}`)
	if code == 202 || code == 200 {
		t.Fatalf("a certificate was issued through a non-Self issuer: %d %v", code, out)
	}
	msg := mustJSON(out)
	if !strings.Contains(msg, "corpca") {
		t.Errorf("the refusal does not name the issuer: %s", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "self") {
		t.Errorf("the refusal does not point at the issuer that works: %s", msg)
	}
}

func TestIssuersSurviveAReload(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(store)
	h.BaseURI = func(name string) string { return "https://" + name + ".vault.nimbus.localhost:4701/" }
	store.CreateVault("kv-nimbus")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/certificates/issuers/kept?api-version=7.4",
		strings.NewReader(`{"provider":"DigiCert","credentials":{"account_id":"acct1","pwd":"s"},`+
			`"org_details":{"admin_details":[{"first_name":"A"}]}}`))
	req.Header.Set("Authorization", "Bearer t")
	h.Serve(rec, req, "kv-nimbus")
	if rec.Code != 200 {
		t.Fatalf("set = %d %s", rec.Code, rec.Body)
	}

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	iss := reloaded.Vault("kv-nimbus").Issuer("kept")
	if iss == nil {
		t.Fatal("the issuer did not reload")
	}
	if iss.Provider != "DigiCert" {
		t.Errorf("provider after a reload = %q", iss.Provider)
	}
	if iss.Credentials == nil || iss.Credentials.AccountID != "acct1" {
		t.Errorf("credentials after a reload = %+v", iss.Credentials)
	}
}

// The data-plane action every issuer request is judged by, so `nimbus can`
// and the server cannot disagree. Transcribed from Microsoft's
// role-based-access-control/permissions/security page, Microsoft.KeyVault
// table, read 2026-12-15: certificatecas/write "Write Certificate Issuer",
// /read "Read Certificate Issuer", /delete "Delete Certificate Issuer", all
// DataActions. The page names NO list action, so a list is served on read --
// Nimbus's choice, stated, because refusing it would break `az keyvault
// certificate issuer list` and azurerm's own refresh.
func TestIssuerRequestsAreJudgedAsCertificateCAs(t *testing.T) {
	cases := []struct{ method, path, want string }{
		{"PUT", "/certificates/issuers/x", "Microsoft.KeyVault/vaults/certificatecas/write"},
		{"PATCH", "/certificates/issuers/x", "Microsoft.KeyVault/vaults/certificatecas/write"},
		{"GET", "/certificates/issuers/x", "Microsoft.KeyVault/vaults/certificatecas/read"},
		{"DELETE", "/certificates/issuers/x", "Microsoft.KeyVault/vaults/certificatecas/delete"},
		{"GET", "/certificates/issuers", "Microsoft.KeyVault/vaults/certificatecas/read"},
	}
	for _, c := range cases {
		got := DataActionFor(httptest.NewRequest(c.method, c.path, nil), c.path)
		if got != c.want {
			t.Errorf("%s %s -> %q, want %q", c.method, c.path, got, c.want)
		}
	}
}
