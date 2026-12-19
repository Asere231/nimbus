package storage

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

func tableFixture(t *testing.T) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	if _, ok := a.CreateTable("t1"); !ok {
		t.Fatal("could not create the table")
	}
	if _, ok := a.CreateTable("t2"); !ok {
		t.Fatal("could not create the second table")
	}
	tb := a.Table("t1")
	for _, e := range []struct{ pk, rk string }{
		{"a", "0"}, {"a", "1"}, {"m", "5"}, {"m", "6"}, {"z", "9"},
	} {
		tb.Put(&Entity{PartitionKey: e.pk, RowKey: e.rk, Properties: map[string]any{}})
	}
	return NewHandler(store), a
}

func tableCall(t *testing.T, h *Handler, method, path, query, body, sas string) *httptest.ResponseRecorder {
	t.Helper()
	target := path + "?" + sas
	if query != "" {
		target = path + "?" + query + "&" + sas
	}
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceTable})
	return rec
}

// Microsoft's "Permissions for a table" table, verbatim (read 2026-12-15):
//
//	Query  r  Get entities and query entities.
//	Add    a  Add entities.
//	Update u  Update entities.
//	Delete d  Delete entities.
//
// Note `r` is QUERY here, where on a blob it is Read, and `d` is Delete
// on both but means an entity rather than a blob. The letters are per
// service for that reason.
func TestTheTablePermissionLetters(t *testing.T) {
	entity := `{"PartitionKey":"a","RowKey":"2"}`
	for _, tc := range []struct {
		name, perms, method, path, body string
		want                            int
	}{
		{"r queries", "r", "GET", "/t1()", "", 200},
		{"r gets one entity", "r", "GET", "/t1(PartitionKey='a',RowKey='1')", "", 200},
		{"a cannot query", "a", "GET", "/t1()", "", 403},
		{"a adds", "a", "POST", "/t1", entity, 201},
		{"r cannot add", "r", "POST", "/t1", entity, 403},
		{"u updates (MERGE)", "u", "MERGE", "/t1(PartitionKey='a',RowKey='1')",
			`{"PartitionKey":"a","RowKey":"1","extra":"x"}`, 204},
		{"r cannot update", "r", "MERGE", "/t1(PartitionKey='a',RowKey='1')",
			`{"PartitionKey":"a","RowKey":"1","extra":"x"}`, 403},
		{"d deletes", "d", "DELETE", "/t1(PartitionKey='a',RowKey='1')", "", 204},
		{"u cannot delete", "u", "DELETE", "/t1(PartitionKey='a',RowKey='1')", "", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := tableFixture(t)
			tok := &sasToken{perms: tc.perms, expiry: sasFar}
			sas := sasQueryFor(t, a, tok, ServiceTable, "t1")
			rec := tableCall(t, h, tc.method, tc.path, "", tc.body, sas)
			if rec.Code != tc.want {
				t.Fatalf("sp=%q %s %s = %d, want %d: %s",
					tc.perms, tc.method, tc.path, rec.Code, tc.want, rec.Body)
			}
			if tc.want == 403 && !strings.Contains(rec.Body.String(), "AuthorizationPermissionMismatch") {
				t.Errorf("the refusal is not a permission mismatch: %s", rec.Body)
			}
		})
	}
}

// An UPSERT needs Add and Update both, which is Microsoft's own note on
// each of those two rows: "Add and Update permissions are required for
// upsert operations." A PUT on an entity is an upsert -- it creates when
// the entity is absent and replaces when it is there -- so one letter is
// not enough to say what it may do.
func TestAnUpsertNeedsAddAndUpdateBoth(t *testing.T) {
	// The requirement is SYMMETRIC -- neither letter is "the operation's"
	// and the other an extra -- so what the refusal must name is the
	// letter that is MISSING, which is the useful half either way round.
	// `sasOp` can only express it as one letter plus an addition, so the
	// wording differs between the two cases and the assertion is about
	// the missing letter rather than about the phrasing.
	for _, tc := range []struct {
		perms, missing string
		want           int
	}{
		{"au", "", 204},
		{"a", "u", 403},
		{"u", "a", 403},
	} {
		t.Run("sp="+tc.perms, func(t *testing.T) {
			h, a := tableFixture(t)
			tok := &sasToken{perms: tc.perms, expiry: sasFar}
			sas := sasQueryFor(t, a, tok, ServiceTable, "t1")
			rec := tableCall(t, h, http.MethodPut, "/t1(PartitionKey='a',RowKey='1')", "",
				`{"PartitionKey":"a","RowKey":"1","v":1}`, sas)
			if rec.Code != tc.want {
				t.Fatalf("= %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			if tc.want == 403 && !strings.Contains(rec.Body.String(), "needs "+tc.missing) {
				t.Errorf("the refusal does not name the missing letter %q: %s", tc.missing, rec.Body)
			}
		})
	}
}

// The KEY RANGES, which are the table SAS's own mechanism and have no
// equivalent on any other service.
//
// Microsoft: "The `startPk`, `startRk`, `endPk`, and `endRk` fields define
// a range of table entities that are associated with a shared access
// signature. Table queries return only results that are within the range,
// and attempts to use the shared access signature to add, update, or
// delete entities outside this range will fail."
//
// BOTH halves are enforced. Filtering the query is the half that is easy
// to skip and silently wrong: a token scoped to one partition would
// otherwise read the whole table, and nothing would fail.
func TestTableKeyRanges(t *testing.T) {
	// A token for partition "a" through "m" inclusive.
	ranged := func(t *testing.T, a *Account, perms string) string {
		t.Helper()
		return sasQueryFor(t, a, &sasToken{
			perms: perms, expiry: sasFar,
			startPK: "a", startRK: "1", endPK: "m", endRK: "5",
		}, ServiceTable, "t1")
	}

	t.Run("a query returns only in-range entities", func(t *testing.T) {
		h, a := tableFixture(t)
		rec := tableCall(t, h, http.MethodGet, "/t1()", "", "", ranged(t, a, "r"))
		if rec.Code != 200 {
			t.Fatalf("= %d: %s", rec.Code, rec.Body)
		}
		got := entityKeysOf(rec.Body.String())
		// spk=a srk=1, epk=m erk=5. So a/0 is BELOW the start (same
		// partition, lower row) and m/6 is ABOVE the end (same partition,
		// higher row) -- those two are what make the compound comparison
		// load-bearing rather than a partition check wearing its clothes.
		want := "a/1,m/5"
		if got != want {
			t.Errorf("= %q, want %q", got, want)
		}
	})

	t.Run("reading one in-range entity", func(t *testing.T) {
		h, a := tableFixture(t)
		rec := tableCall(t, h, http.MethodGet, "/t1(PartitionKey='a',RowKey='1')", "", "",
			ranged(t, a, "r"))
		if rec.Code != 200 {
			t.Errorf("= %d, want 200: %s", rec.Code, rec.Body)
		}
	})

	for _, tc := range []struct{ name, method, path, body string }{
		{"reading", "GET", "/t1(PartitionKey='z',RowKey='9')", ""},
		{"deleting", "DELETE", "/t1(PartitionKey='z',RowKey='9')", ""},
		{"updating", "MERGE", "/t1(PartitionKey='z',RowKey='9')", `{"x":1}`},
		{"adding", "POST", "/t1", `{"PartitionKey":"z","RowKey":"7"}`},
	} {
		t.Run(tc.name+" out of range fails", func(t *testing.T) {
			h, a := tableFixture(t)
			rec := tableCall(t, h, tc.method, tc.path, "", tc.body, ranged(t, a, "raud"))
			if rec.Code != 403 {
				t.Fatalf("= %d, want 403: %s", rec.Code, tc.body+" "+rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "range") {
				t.Errorf("the refusal does not name the range: %s", rec.Body)
			}
		})
	}

	// The boundary is INCLUSIVE at both ends: "Key values are inclusive."
	t.Run("the ends are inclusive", func(t *testing.T) {
		h, a := tableFixture(t)
		for _, p := range []string{"/t1(PartitionKey='a',RowKey='1')", "/t1(PartitionKey='m',RowKey='5')"} {
			if rec := tableCall(t, h, http.MethodGet, p, "", "", ranged(t, a, "r")); rec.Code != 200 {
				t.Errorf("%s = %d, want 200 -- the ends are inclusive: %s", p, rec.Code, rec.Body)
			}
		}
	})

	// The ROW key decides inside a boundary partition, which is the whole
	// of Microsoft's compound rule: "(partitionKey > `startPk`) ||
	// (partitionKey == `startPk` && rowKey >= `startRk`)". An injection
	// that replaced it with a partition-only comparison broke NO test
	// until the fixture gained a/0 and m/6 -- a missing case rather than
	// a weak test, the same shape the blob index's @container-only
	// predicate hit a day earlier.
	t.Run("the row key decides inside a boundary partition", func(t *testing.T) {
		h, a := tableFixture(t)
		sas := ranged(t, a, "r")
		for _, tc := range []struct {
			path string
			want int
		}{
			{"/t1(PartitionKey='a',RowKey='0')", 403}, // below startRk
			{"/t1(PartitionKey='a',RowKey='1')", 200}, // at startRk
			{"/t1(PartitionKey='m',RowKey='5')", 200}, // at endRk
			{"/t1(PartitionKey='m',RowKey='6')", 403}, // above endRk
		} {
			rec := tableCall(t, h, http.MethodGet, tc.path, "", "", sas)
			if rec.Code != tc.want {
				t.Errorf("%s = %d, want %d: %s", tc.path, rec.Code, tc.want, rec.Body)
			}
		}
	})

	// A range with no bounds at all reaches everything, which is what a
	// token carrying none of the four fields means: "If they're omitted,
	// there's no lower bound on the table entities that can be accessed."
	t.Run("no range reaches everything", func(t *testing.T) {
		h, a := tableFixture(t)
		sas := sasQueryFor(t, a, &sasToken{perms: "r", expiry: sasFar}, ServiceTable, "t1")
		rec := tableCall(t, h, http.MethodGet, "/t1()", "", "", sas)
		if !strings.Contains(rec.Body.String(), `"z"`) {
			t.Errorf("an unranged token did not reach every entity: %s", rec.Body)
		}
	})
}

// Microsoft's constraint table for a partition-only range, verbatim:
// "`startPk` = partitionKey >= `startPk`". So a range naming only the
// partition keys bounds the partition and says nothing about the row.
func TestAPartitionOnlyRange(t *testing.T) {
	h, a := tableFixture(t)
	sas := sasQueryFor(t, a, &sasToken{perms: "r", expiry: sasFar, startPK: "m", endPK: "z"},
		ServiceTable, "t1")
	rec := tableCall(t, h, http.MethodGet, "/t1()", "", "", sas)
	// Both of partition m's rows come back, which is the point: with no
	// srk or erk the row key is unbounded.
	if got, want := entityKeysOf(rec.Body.String()), "m/5,m/6,z/9"; got != want {
		t.Errorf("= %q, want %q", got, want)
	}
}

// entityKeysOf pulls "pk/rk" out of a table query response, in order, so a
// test can assert the whole result set rather than searching it for a
// substring -- a search cannot tell "a/0 is absent" from "a/1 is present".
func entityKeysOf(body string) string {
	var doc struct {
		Value []struct {
			PartitionKey string `json:"PartitionKey"`
			RowKey       string `json:"RowKey"`
		} `json:"value"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		return "unparseable: " + body
	}
	keys := make([]string, 0, len(doc.Value))
	for _, e := range doc.Value {
		keys = append(keys, e.PartitionKey+"/"+e.RowKey)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

// What a service SAS cannot do to TABLES, from the same list: "Containers,
// queues, and tables can't be created, deleted, or listed."
func TestWhatATableServiceSASCannotDo(t *testing.T) {
	// Signed for the resource each request addresses: `/Tables` and
	// `/Tables` name no table, so their canonical resource is the service
	// root. A token signed for t1 fails the SIGNATURE there and would
	// never reach the check this test is about -- found by the test
	// failing that way, the same shape the queue version hit.
	for _, tc := range []struct{ name, method, path, body, resource string }{
		{"create a table", "POST", "/Tables", `{"TableName":"t3"}`, ""},
		{"delete a table", "DELETE", "/Tables('t1')", "", "t1"},
		{"list tables", "GET", "/Tables", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := tableFixture(t)
			tok := &sasToken{perms: "raud", expiry: sasFar}
			sas := sasQueryFor(t, a, tok, ServiceTable, tc.resource)
			rec := tableCall(t, h, tc.method, tc.path, "", tc.body, sas)
			if rec.Code != 403 {
				t.Fatalf("%s = %d, want 403: %s", tc.name, rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), "service SAS") {
				t.Errorf("the refusal does not say a service SAS cannot do it: %s", rec.Body)
			}
		})
	}
}

// The canonical resource lower-cases the table name, which Microsoft
// states: "If the signed resource is a table, ensure that the table name
// is lowercase in the canonicalized format." A token signed for "T1" and
// one signed for "t1" are therefore the same token, and both reach the
// table -- Nimbus's table names are matched without regard to case
// elsewhere too.
func TestTheTableResourceIsLowerCased(t *testing.T) {
	h, a := tableFixture(t)
	sas := sasQueryFor(t, a, &sasToken{perms: "r", expiry: sasFar}, ServiceTable, "T1")
	rec := tableCall(t, h, http.MethodGet, "/t1()", "", "", sas)
	if rec.Code != 200 {
		t.Fatalf("a token signed over an upper-cased table name was refused: %d %s", rec.Code, rec.Body)
	}
}

// A table SAS does not reach another table: the signature covers the
// resource, so the scope is enforced by it.
func TestATableSASDoesNotReachAnotherTable(t *testing.T) {
	h, a := tableFixture(t)
	sas := sasQueryFor(t, a, &sasToken{perms: "r", expiry: sasFar}, ServiceTable, "t1")
	if rec := tableCall(t, h, http.MethodGet, "/t1()", "", "", sas); rec.Code != 200 {
		t.Fatalf("the token does not work on its own table: %d %s", rec.Code, rec.Body)
	}
	if rec := tableCall(t, h, http.MethodGet, "/t2()", "", "", sas); rec.Code != 403 {
		t.Fatalf("a t1 token read t2: %d %s", rec.Code, rec.Body)
	}
}

// An entity whose keys are BOTH empty looks like a query to the token's own
// check, so the handler has to ask again.
func TestAKeyRangeCoversTheEntityWithEmptyKeys(t *testing.T) {
	h, a := tableFixture(t)
	a.Table("t1").Put(&Entity{Properties: map[string]any{"v": "secret"}})
	r := httptest.NewRequest(http.MethodGet, "/t1(PartitionKey='',RowKey='')", nil)
	r = withTableRange(r, &sasToken{startPK: "m", endPK: "z"})
	rec := httptest.NewRecorder()
	h.serveTable(rec, r, a)
	if rec.Code != 403 {
		t.Errorf("= %d %s, want 403", rec.Code, rec.Body)
	}
}
