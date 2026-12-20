package storage

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Every change to a table is on disk once it has been answered, with no blob
// written after it to save it by the way. Measured 2026-12-15 with az 2.90.0:
// a table made with `az storage table create` and an entity inserted into it
// were both gone after a --persist restart -- `az storage table list` came
// back empty and `az storage entity show` answered TableNotFound -- while a
// blob written BEFORE them survived, which is what says the account was
// loading and only the tables were missing. account.json carried no "tables"
// key at all.
//
// The blob planted on disk is the other half: a table change must not rewrite
// the account's blobs, so the write goes through SaveTables (no content) and
// the bytes on disk are left exactly as they are. Without that, every entity
// insert would write every blob of the account again.
func TestEveryTableChangeIsSaved(t *testing.T) {
	dir := t.TempDir()
	h := persistedHandler(t, dir)
	a := h.store.CreateAccount("st")
	c, _ := a.CreateContainer("c", nil, "")
	c.PutBlob(&Blob{Name: "b", Content: []byte("bytes")})
	h.persist(a)
	blob := filepath.Join(dir, "st", "blobs", "c", "b")
	if err := os.WriteFile(blob, []byte("as it is on disk"), 0o644); err != nil {
		t.Fatal(err)
	}

	call := func(method, target, body string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		h.serveTable(rec, r, a)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, target, rec.Code, rec.Body)
		}
	}
	restarted := func() *Table {
		t.Helper()
		s := NewStore()
		if err := s.Persist(dir); err != nil {
			t.Fatal(err)
		}
		return s.Account("st").Table("orders")
	}

	call(http.MethodPost, "/Tables", `{"TableName":"orders"}`, 201)
	if restarted() == nil {
		t.Fatal("the table was not saved")
	}

	call(http.MethodPost, "/orders", `{"PartitionKey":"p","RowKey":"r","total":"42"}`, 201)
	if tb := restarted(); tb == nil || tb.Entity("p", "r") == nil {
		t.Fatal("an inserted entity was not saved")
	} else if got := tb.Entity("p", "r").Properties["total"]; got != "42" {
		t.Errorf("entity total = %v, want 42", got)
	}

	// A PUT replaces the entity, so a property the first insert carried is
	// gone from the saved copy as well. The keys go in the body too: that is
	// what az and the SDK send, and decodeEntity requires one of them.
	call(http.MethodPut, "/orders(PartitionKey='p',RowKey='r')",
		`{"PartitionKey":"p","RowKey":"r","status":"shipped"}`, 204)
	if e := restarted().Entity("p", "r"); e == nil || e.Properties["status"] != "shipped" {
		t.Error("a replaced entity was not saved")
	} else if _, still := e.Properties["total"]; still {
		t.Error("a replaced entity kept a property the replacement dropped")
	}

	call("MERGE", "/orders(PartitionKey='p',RowKey='r')",
		`{"PartitionKey":"p","RowKey":"r","total":"7"}`, 204)
	if e := restarted().Entity("p", "r"); e == nil || e.Properties["total"] != "7" || e.Properties["status"] != "shipped" {
		t.Error("a merged entity was not saved")
	}

	call(http.MethodPatch, "/orders(PartitionKey='p',RowKey='r')",
		`{"PartitionKey":"p","RowKey":"r","note":"patched"}`, 204)
	if e := restarted().Entity("p", "r"); e == nil || e.Properties["note"] != "patched" {
		t.Error("a patched entity was not saved")
	}

	call(http.MethodDelete, "/orders(PartitionKey='p',RowKey='r')", "", 204)
	if e := restarted().Entity("p", "r"); e != nil {
		t.Error("a deleted entity came back")
	}

	call(http.MethodDelete, "/Tables('orders')", "", 204)
	if restarted() != nil {
		t.Error("a deleted table came back")
	}

	if raw, _ := os.ReadFile(blob); string(raw) != "as it is on disk" {
		t.Error("a table's change wrote the account's blobs again")
	}
}

// Set Service Properties is saved too. Found in the same sweep as the tables,
// and it is the same gap: measured 2026-12-15 with az 2.90.0, `az storage
// logging update --services b --log rwd --retention 7` answered, read back as
// rwd/7, and after a --persist restart read as False/False/False with no
// retention -- account.json carried no "props" key at all. One handler serves
// the settings document for all four services, so all four were lost.
func TestServicePropertiesAreSaved(t *testing.T) {
	dir := t.TempDir()
	h := persistedHandler(t, dir)
	a := h.store.CreateAccount("st")
	c, _ := a.CreateContainer("c", nil, "")
	c.PutBlob(&Blob{Name: "b", Content: []byte("bytes")})
	h.persist(a)
	blob := filepath.Join(dir, "st", "blobs", "c", "b")
	if err := os.WriteFile(blob, []byte("as it is on disk"), 0o644); err != nil {
		t.Fatal(err)
	}

	const props = `<StorageServiceProperties><Logging><Version>1.0</Version>` +
		`<Delete>true</Delete><Read>true</Read><Write>true</Write>` +
		`<RetentionPolicy><Enabled>true</Enabled><Days>7</Days></RetentionPolicy>` +
		`</Logging></StorageServiceProperties>`
	for _, svc := range []Service{ServiceBlob, ServiceQueue, ServiceTable, ServiceFile} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/?restype=service&comp=properties", strings.NewReader(props))
		if note := h.serviceProperties(rec, r, a, svc, "properties"); rec.Code != 202 {
			t.Fatalf("%s: %d %s %s", svc, rec.Code, rec.Body, note)
		}
	}

	s := NewStore()
	if err := s.Persist(dir); err != nil {
		t.Fatal(err)
	}
	reloaded := s.Account("st")
	if reloaded == nil {
		t.Fatal("the account did not reload")
	}
	for _, svc := range []Service{ServiceBlob, ServiceQueue, ServiceTable, ServiceFile} {
		got := string(reloaded.ServiceProps[svc])
		if !strings.Contains(got, strings.TrimSuffix(strings.TrimPrefix(props, "<StorageServiceProperties>"), "</StorageServiceProperties>")) {
			t.Errorf("%s service properties after a restart = %q, want the logging that was set", svc, got)
		}
	}
	if raw, _ := os.ReadFile(blob); string(raw) != "as it is on disk" {
		t.Error("a service-properties change wrote the account's blobs again")
	}
}

// One reader queries a table while another's change is being saved. The
// shape queues already needed: the save walks the entities while a handler
// may be adding one.
func TestSavingATableWhileItIsRead(t *testing.T) {
	h := persistedHandler(t, t.TempDir())
	a := h.store.CreateAccount("st")
	tb, _ := a.CreateTable("orders")
	tb.Put(&Entity{PartitionKey: "p", RowKey: "r", Properties: map[string]any{"n": "1"}})
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(3)
		go func() { defer wg.Done(); tb.Query("") }()
		go func() { defer wg.Done(); h.store.SaveTables(a) }()
		go func() {
			defer wg.Done()
			tb.Put(&Entity{PartitionKey: "p", RowKey: string(rune('a' + i)), Properties: map[string]any{"n": "2"}})
		}()
	}
	wg.Wait()
}

// The saved document really is JSON holding the entities, rather than a table
// that reloads by name with nothing in it.
func TestASavedTableCarriesItsEntities(t *testing.T) {
	dir := t.TempDir()
	h := persistedHandler(t, dir)
	a := h.store.CreateAccount("st")
	tb, _ := a.CreateTable("orders")
	tb.Put(&Entity{PartitionKey: "p", RowKey: "r", Properties: map[string]any{"total": "42"}})
	h.store.SaveTables(a)

	raw, err := os.ReadFile(filepath.Join(dir, "st", "account.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Tables []persistedTable `json:"tables"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Tables) != 1 || doc.Tables[0].Name != "orders" {
		t.Fatalf("tables on disk = %+v", doc.Tables)
	}
	if len(doc.Tables[0].Entities) != 1 || doc.Tables[0].Entities[0].Properties["total"] != "42" {
		t.Errorf("entities on disk = %+v", doc.Tables[0].Entities)
	}
}
