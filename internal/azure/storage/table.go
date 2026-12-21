package storage

import (
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// The table service is the odd one out: JSON and OData rather than XML, with
// entities keyed by a (PartitionKey, RowKey) pair and addressed in the path as
//
//	/{table}(PartitionKey='p',RowKey='r')
//
// It also signs requests differently -- see StringToSign.

// Entity is one table row: the two keys plus arbitrary properties.
type Entity struct {
	PartitionKey string
	RowKey       string
	Properties   map[string]any
	// Types holds what JSON cannot say about a property: Edm.Int64 and the
	// rest, by name. See tabletypes.go.
	Types     map[string]string `json:",omitempty"`
	Timestamp time.Time
	ETag      string
}

// Table is a named entity collection.
type Table struct {
	Name string

	mu       sync.RWMutex
	entities map[string]*Entity // keyed by partition + "\x00" + row
	// policies are the table's stored access policies, which Set Table ACL
	// writes and a table SAS names with si.
	policies []AccessPolicy
}

// Policies is a copy of the stored access policies.
func (t *Table) Policies() []AccessPolicy {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return append([]AccessPolicy(nil), t.policies...)
}

func (t *Table) setPolicies(p []AccessPolicy) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.policies = append([]AccessPolicy(nil), p...)
}

func (t *Table) policy(id string) (AccessPolicy, bool) {
	for _, p := range t.Policies() {
		if p.ID == id {
			return p, true
		}
	}
	return AccessPolicy{}, false
}

func entityKey(pk, rk string) string { return pk + "\x00" + rk }

func (a *Account) tableMap() map[string]*Table {
	if a.tables == nil {
		a.tables = map[string]*Table{}
	}
	return a.tables
}

// CreateTable adds a table; ok is false if it already exists.
func (a *Account) CreateTable(name string) (*Table, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t, exists := a.tableMap()[strings.ToLower(name)]; exists {
		return t, false
	}
	t := &Table{Name: name, entities: map[string]*Entity{}}
	a.tableMap()[strings.ToLower(name)] = t
	return t, true
}

// Table returns a table, or nil.
func (a *Account) Table(name string) *Table {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.tables[strings.ToLower(name)]
}

// DeleteTable removes a table and its entities.
func (a *Account) DeleteTable(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := strings.ToLower(name)
	if _, ok := a.tableMap()[k]; !ok {
		return false
	}
	delete(a.tables, k)
	return true
}

// Tables lists tables by name.
func (a *Account) Tables() []*Table {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]*Table, 0, len(a.tables))
	for _, t := range a.tables {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Put inserts or replaces an entity.
func (t *Table) Put(e *Entity) *Entity {
	t.mu.Lock()
	defer t.mu.Unlock()
	e.Timestamp = time.Now().UTC()
	e.ETag = newETag()
	t.entities[entityKey(e.PartitionKey, e.RowKey)] = e
	return e
}

// Restore puts an entity back exactly as it was, ETag and Timestamp
// included.
//
// Put stamps a fresh ETag and Timestamp, which is right for a write and wrong
// for a rollback: a transaction that failed must leave the entity as though
// nothing had touched it, or a client's later If-Match compares against an
// ETag the service never issued. Only the batch path uses this.
func (t *Table) Restore(e *Entity) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entities[entityKey(e.PartitionKey, e.RowKey)] = e
}

// Merge updates only the properties present, leaving the rest alone.
func (t *Table) Merge(e *Entity) *Entity {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := entityKey(e.PartitionKey, e.RowKey)
	if cur, ok := t.entities[k]; ok {
		for name, v := range e.Properties {
			cur.Properties[name] = v
			delete(cur.Types, name)
			if edm := e.Types[name]; edm != "" {
				if cur.Types == nil {
					cur.Types = map[string]string{}
				}
				cur.Types[name] = edm
			}
		}
		cur.Timestamp = time.Now().UTC()
		cur.ETag = newETag()
		return cur
	}
	e.Timestamp = time.Now().UTC()
	e.ETag = newETag()
	t.entities[k] = e
	return e
}

// Entity returns one entity, or nil.
func (t *Table) Entity(pk, rk string) *Entity {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.entities[entityKey(pk, rk)]
}

// DeleteEntity removes one entity.
func (t *Table) DeleteEntity(pk, rk string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := entityKey(pk, rk)
	if _, ok := t.entities[k]; !ok {
		return false
	}
	delete(t.entities, k)
	return true
}

// --- HTTP ------------------------------------------------------------------

func (h *Handler) serveTable(w http.ResponseWriter, r *http.Request, a *Account) string {
	path := strings.TrimPrefix(r.URL.Path, "/")

	// "$batch" is the entity group transaction and is routed FIRST, because
	// the entity path would otherwise read it as a table name: measured
	// 2026-12-17, azure-data-tables' submit_transaction got 404
	// `TableNotFound` about a table called "$batch".
	if path == "$batch" {
		return h.batchOp(w, r, a)
	}

	// "/Tables" and "/Tables('name')" manage tables themselves.
	if name, isTables := tablesPath(path); isTables {
		return h.tablesOp(w, r, a, name)
	}
	if strings.EqualFold(r.URL.Query().Get("comp"), "acl") && !strings.ContainsAny(path, "/(") {
		return h.tableACL(w, r, a, path)
	}
	table, pk, rk := parseEntityPath(path)
	if table == "" {
		WriteError(w, 400, "InvalidUri", "The request URI is not valid.")
		return "table: unrecognised path " + path
	}
	return h.entityOp(w, r, a, table, pk, rk)
}

// tablesPath recognises "Tables" and "Tables('name')".
func tablesPath(p string) (name string, ok bool) {
	if !strings.HasPrefix(strings.ToLower(p), "tables") {
		return "", false
	}
	rest := p[len("Tables"):]
	if rest == "" || rest == "/" {
		return "", true
	}
	if strings.HasPrefix(rest, "(") && strings.HasSuffix(rest, ")") {
		return strings.Trim(rest[1:len(rest)-1], "'"), true
	}
	return "", false
}

type tableEntry struct {
	TableName string `json:"TableName"`
}

func (h *Handler) tablesOp(w http.ResponseWriter, r *http.Request, a *Account, name string) string {
	switch r.Method {
	case http.MethodPost:
		var req tableEntry
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.TableName == "" {
			WriteError(w, 400, "InvalidInput", "A TableName is required.")
			return ""
		}
		if _, created := a.CreateTable(req.TableName); !created {
			WriteError(w, 409, "TableAlreadyExists", "The table specified already exists.")
			return ""
		}
		h.store.SaveTables(a)
		h.named(a, "table", req.TableName, "create")
		if noContent(w, r) {
			return ""
		}
		writeJSON(w, 201, map[string]any{"TableName": req.TableName})
		return ""

	case http.MethodDelete:
		if !a.DeleteTable(name) {
			WriteError(w, 404, "TableNotFound", "The table specified does not exist.")
			return ""
		}
		h.store.SaveTables(a)
		h.named(a, "table", name, "delete")
		setCommonHeaders(w)
		w.WriteHeader(204)
		return ""

	case http.MethodGet:
		if name == "" {
			return h.queryTables(w, r, a)
		}
		t := a.Table(name)
		if t == nil {
			WriteError(w, 404, "TableNotFound", "The table specified does not exist.")
			return ""
		}
		writeJSON(w, 200, map[string]any{"TableName": t.Name})
		return ""
	}
	WriteError(w, 400, "InvalidUri", "Unsupported table operation.")
	return "table: unsupported op " + r.Method
}

func (h *Handler) entityOp(w http.ResponseWriter, r *http.Request, a *Account, tableName, pk, rk string) string {
	t := a.Table(tableName)
	if t == nil {
		WriteError(w, 404, "TableNotFound", "The table specified does not exist.")
		return ""
	}

	// checkTableRange judged the keys in the path before this, except when both
	// are empty, where it cannot tell an entity from a query.
	keyed := namesEntity(r.URL.Path)
	if keyed && !entityInReach(r, pk, rk) {
		refuseOutOfRange(w, r, pk, rk)
		return "table: entity outside the SAS key range"
	}

	switch r.Method {
	case http.MethodPost: // insert
		e, err := decodeEntity(r.Body)
		if err != nil {
			WriteError(w, 400, "InvalidInput", err.Error())
			return ""
		}
		// An insert names its entity in the BODY, so a ranged SAS can
		// only be judged here -- authorizeSAS has not read it.
		if !entityInReach(r, e.PartitionKey, e.RowKey) {
			refuseOutOfRange(w, r, e.PartitionKey, e.RowKey)
			return "table: insert outside the SAS key range"
		}
		if t.Entity(e.PartitionKey, e.RowKey) != nil {
			WriteError(w, 409, "EntityAlreadyExists", "The specified entity already exists.")
			return ""
		}
		t.Put(e)
		h.store.SaveTables(a)
		w.Header().Set("ETag", e.ETag)
		if noContent(w, r) {
			return ""
		}
		writeJSON(w, 201, entityJSON(e, metadataLevel(r.Header.Get("Accept")), nil))
		return ""

	case http.MethodPut, "MERGE", http.MethodPatch: // upsert / merge
		e, err := decodeEntity(r.Body)
		if err != nil {
			WriteError(w, 400, "InvalidInput", err.Error())
			return ""
		}
		if keyed {
			e.PartitionKey, e.RowKey = pk, rk
		}
		if r.Method == http.MethodPut {
			e = t.Put(e)
		} else {
			e = t.Merge(e)
		}
		h.store.SaveTables(a)
		w.Header().Set("ETag", e.ETag)
		setCommonHeaders(w)
		w.WriteHeader(204)
		return ""

	case http.MethodDelete:
		if !t.DeleteEntity(pk, rk) {
			WriteError(w, 404, "ResourceNotFound", "The specified resource does not exist.")
			return ""
		}
		h.store.SaveTables(a)
		setCommonHeaders(w)
		w.WriteHeader(204)
		return ""

	case http.MethodGet:
		if !keyed {
			return h.queryEntities(w, r, t)
		}
		tq, err := parseTableQuery(r.URL.Query())
		if err != nil {
			return refuseTableQuery(w, err)
		}
		e := t.Entity(pk, rk)
		if e == nil {
			WriteError(w, 404, "ResourceNotFound", "The specified resource does not exist.")
			return ""
		}
		w.Header().Set("ETag", e.ETag)
		writeJSON(w, 200, entityJSON(e, metadataLevel(r.Header.Get("Accept")), tq.sel))
		return ""
	}
	WriteError(w, 400, "InvalidUri", "Unsupported entity operation.")
	return "table: unsupported entity op " + r.Method
}

var errInvalidEntity = &entityError{"The entity could not be parsed; PartitionKey and RowKey are required."}

type entityError struct{ msg string }

func (e *entityError) Error() string { return e.msg }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json;odata=minimalmetadata;streaming=true;charset=utf-8")
	setCommonHeaders(w)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// noContent answers 204 for a create that asked for Prefer: return-no-content.
// Microsoft's Create Table and Insert Entity pages: the response is then 204,
// with Preference-Applied naming what was honoured. azurerm 4.81.0 asks for
// it on a table create and takes nothing else (measured 2026-12-20: "unexpected
// status 201 (201 Created) with EOF").
func noContent(w http.ResponseWriter, r *http.Request) bool {
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Prefer")), "return-no-content") {
		return false
	}
	w.Header().Set("Preference-Applied", "return-no-content")
	w.WriteHeader(http.StatusNoContent)
	return true
}

// tableACL is Get Table ACL and Set Table ACL: the same SignedIdentifiers
// document a container's ACL is, with no public access level. Microsoft's Set
// Table ACL page answers 204, and Get Table ACL 200. azurerm 4.81.0 sets one
// straight after creating a table, an empty document when the configuration
// has no acl block; until 2026-12-20 it was read as an entity insert and
// refused for having no PartitionKey.
func (h *Handler) tableACL(w http.ResponseWriter, r *http.Request, a *Account, name string) string {
	t := a.Table(name)
	if t == nil {
		WriteError(w, 404, "TableNotFound", "The table specified does not exist.")
		return ""
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		writeXML(w, 200, policiesXML(t.Policies()))
		return ""
	case http.MethodPut:
		pols, why := readPolicies(w, r, "table")
		if why != "" {
			return "table: set table acl refused: " + why
		}
		t.setPolicies(pols)
		h.store.SaveTables(a)
		setCommonHeaders(w)
		w.WriteHeader(http.StatusNoContent)
		return ""
	}
	WriteError(w, 405, "UnsupportedHttpVerb", "A table ACL is read with GET and written with PUT.")
	return ""
}
