package storage

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Set Table ACL and Get Table ACL. azurerm 4.81.0 sets a table's ACL straight
// after creating it, and until 2026-12-20 the request was read as an entity
// insert: "400 InvalidInput: The entity could not be parsed; PartitionKey and
// RowKey are required", which named nothing about ACLs.

func TestATablesACLIsStoredAndRead(t *testing.T) {
	h, a := tableFixture(t)
	acl := `<?xml version="1.0" encoding="utf-8"?><SignedIdentifiers><SignedIdentifier><Id>readers</Id>` +
		`<AccessPolicy><Expiry>2099-01-01T00:00:00Z</Expiry><Permission>r</Permission></AccessPolicy>` +
		`</SignedIdentifier></SignedIdentifiers>`
	if rec := ownerTable(t, h, "PUT", "/t1?comp=acl", acl); rec.Code != 204 {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	got := ownerTable(t, h, "GET", "/t1?comp=acl", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), "<Id>readers</Id>") ||
		!strings.Contains(got.Body.String(), "<Permission>r</Permission>") {
		t.Fatalf("get: %d %s", got.Code, got.Body)
	}
	// azurerm's body when the table has no acl blocks: an empty document.
	if rec := ownerTable(t, h, "PUT", "/t1?comp=acl", ""); rec.Code != 204 {
		t.Fatalf("an empty ACL: %d %s", rec.Code, rec.Body)
	}
	if body := ownerTable(t, h, "GET", "/t1?comp=acl", "").Body.String(); strings.Contains(body, "<SignedIdentifier>") {
		t.Errorf("the empty ACL did not clear: %s", body)
	}
	if rec := ownerTable(t, h, "PUT", "/nosuch?comp=acl", ""); rec.Code != 404 {
		t.Errorf("a missing table: %d", rec.Code)
	}
	_ = a
}

// A table SAS naming a stored policy takes its permissions and expiry from it,
// as a container's does.
func TestATableSASCanNameAStoredPolicy(t *testing.T) {
	h, a := tableFixture(t)
	ownerTable(t, h, "PUT", "/t1?comp=acl", `<SignedIdentifiers><SignedIdentifier><Id>readers</Id>`+
		`<AccessPolicy><Expiry>2099-01-01T00:00:00Z</Expiry><Permission>r</Permission></AccessPolicy>`+
		`</SignedIdentifier></SignedIdentifiers>`)
	sas := sasQueryFor(t, a, &sasToken{identifier: "readers"}, ServiceTable, "t1")
	if rec := tableCall(t, h, http.MethodGet, "/t1()", "", "", sas); rec.Code != 200 {
		t.Fatalf("a query under the policy: %d %s", rec.Code, rec.Body)
	}
	if rec := tableCall(t, h, http.MethodPost, "/t1", "", `{"PartitionKey":"q","RowKey":"1"}`, sas); rec.Code != 403 {
		t.Errorf("an insert the policy does not grant: %d %s", rec.Code, rec.Body)
	}
	gone := sasQueryFor(t, a, &sasToken{identifier: "nobody"}, ServiceTable, "t1")
	if rec := tableCall(t, h, http.MethodGet, "/t1()", "", "", gone); rec.Code != 403 {
		t.Errorf("a policy the table does not hold: %d %s", rec.Code, rec.Body)
	}
}

// The policies survive a restart.
func TestATablesACLIsSaved(t *testing.T) {
	dir := t.TempDir()
	s := NewStore()
	if err := s.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := s.CreateAccount("stnimbus")
	a.CreateTable("t1")
	s.SaveTables(a)
	h := NewHandler(s)
	ownerTable(t, h, "PUT", "/t1?comp=acl", `<SignedIdentifiers><SignedIdentifier><Id>keep</Id>`+
		`<AccessPolicy><Permission>r</Permission></AccessPolicy></SignedIdentifier></SignedIdentifiers>`)
	s2 := NewStore()
	if err := s2.Persist(dir); err != nil {
		t.Fatal(err)
	}
	again := NewHandler(s2)
	if body := ownerTable(t, again, "GET", "/t1?comp=acl", "").Body.String(); !strings.Contains(body, "<Id>keep</Id>") {
		t.Errorf("after a reload: %s", body)
	}
}

func ownerTable(t *testing.T, h *Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer open")
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceTable})
	return rec
}
