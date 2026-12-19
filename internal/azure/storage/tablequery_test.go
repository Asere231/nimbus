package storage

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func rowOf(t *testing.T, body string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return m
}

// A property's type travels beside it as `name@odata.type`. It was dropped on
// the way in, so an SDK read an Int64, a DateTime, a Guid and a Binary back as
// strings -- and a filter had no way to compare one.
func TestPropertyTypesComeBack(t *testing.T) {
	h := typedTable(t)
	path := "/t2(PartitionKey='f',RowKey='1')"
	got := rowOf(t, openCall(t, h, http.MethodGet, path, "", "", "").Body.String())
	for k, want := range map[string]any{
		"big@odata.type": "Edm.Int64", "when@odata.type": "Edm.DateTime", "g@odata.type": "Edm.Guid", "b@odata.type": "Edm.Binary",
		"big": "1099511627777", "when": "2026-01-01T00:00:00.000000Z",
		"n@odata.type": nil, "s@odata.type": nil, "ok@odata.type": nil,
	} {
		if got[k] != want {
			t.Errorf("%s = %v, want %v", k, got[k], want)
		}
	}
	// A double that happens to be whole is still written as one, or a client
	// reads an integer back; one JSON cannot hold needs its type to be read.
	two := openCall(t, h, http.MethodGet, "/t2(PartitionKey='f',RowKey='2')", "", "", "").Body.String()
	if !strings.Contains(two, `"f":2.0`) {
		t.Errorf("a whole double lost its point: %s", two)
	}
	if inf := rowOf(t, openCall(t, h, http.MethodGet, "/t2(PartitionKey='f',RowKey='3')", "", "", "").Body.String()); inf["f@odata.type"] != "Edm.Double" {
		t.Errorf("an infinite double came back without its type: %v", inf)
	}
	if rec := openCall(t, h, http.MethodPost, "/t2", "", `{"PartitionKey":"w","RowKey":"w","Timestamp":"2001-01-01T00:00:00Z","f":2,"f@odata.type":"Edm.Double"}`, ""); !strings.Contains(rec.Body.String(), `"f":2.0`) || strings.Contains(rec.Body.String(), "2001-") {
		t.Errorf("a double sent as 2, with a client's Timestamp, came back as %s", rec.Body)
	}
	// A client that asked for no metadata is not sent any.
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer open")
	req.Header.Set("Accept", "application/json;odata=nometadata")
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceTable})
	if strings.Contains(rec.Body.String(), "odata") {
		t.Errorf("odata=nometadata answered metadata: %s", rec.Body)
	}
	// A merge changes the type of what it names and leaves the rest.
	if rec := openCall(t, h, "MERGE", path, "", `{"PartitionKey":"f","RowKey":"1","big":7,"n":"8","n@odata.type":"Edm.Int64"}`, ""); rec.Code != 204 {
		t.Fatalf("merge = %d %s", rec.Code, rec.Body)
	}
	got = rowOf(t, openCall(t, h, http.MethodGet, path, "", "", "").Body.String())
	if got["big@odata.type"] != nil || got["n@odata.type"] != "Edm.Int64" || got["g@odata.type"] != "Edm.Guid" {
		t.Errorf("types after a merge: %v", got)
	}
}

func TestAValueThatIsNotItsTypeIsRefused(t *testing.T) {
	h, _ := tableFixture(t)
	for _, p := range []string{
		`"x":"abc","x@odata.type":"Edm.Int64"`, `"x":"nope","x@odata.type":"Edm.DateTime"`, `"x":"nope","x@odata.type":"Edm.Guid"`,
		`"x":"*","x@odata.type":"Edm.Binary"`, `"x":"abc","x@odata.type":"Edm.Double"`, `"x":1,"x@odata.type":"Edm.Nope"`,
		`"x":"99999999999999999999","x@odata.type":"Edm.Int64"`,
	} {
		if rec := openCall(t, h, http.MethodPost, "/t2", "", `{"PartitionKey":"p","RowKey":"r",`+p+`}`, ""); rec.Code != 400 || !strings.Contains(rec.Body.String(), "x") {
			t.Errorf("%s = %d %s, want 400", p, rec.Code, rec.Body)
		}
	}
}

func TestPropertyTypesSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	h := persistedHandler(t, dir)
	a := h.store.CreateAccount("st")
	a.CreateTable("t2")
	e, err := decodeEntity(strings.NewReader(`{"PartitionKey":"p","RowKey":"r","big":"9007199254740993","big@odata.type":"Edm.Int64","f":2.0,"n":9007199254740993}`))
	if err != nil {
		t.Fatal(err)
	}
	a.Table("t2").Put(e)
	h.store.SaveTables(a)
	s := NewStore()
	if err := s.Persist(dir); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(entityJSON(s.Account("st").Table("t2").Entity("p", "r"), "minimalmetadata", nil))
	for _, want := range []string{`"big@odata.type":"Edm.Int64"`, `"f":2.0`, `"n":9007199254740993`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("after a restart %s is missing from %s", want, raw)
		}
	}
}

// $top is a PAGE size, with the rest behind continuation headers. Every page
// used to hold everything.
func TestTopPagesThroughATable(t *testing.T) {
	h := typedTable(t)
	openCall(t, h, http.MethodPost, "/t2", "", `{"PartitionKey":"f,'é","RowKey":""}`, "")
	for _, c := range []struct {
		query string
		pages []string
	}{
		{"$top=2", []string{"12", "3"}},
		{"$top=4", []string{"123"}},
		{"$top=1&" + filterQ("n ne 2"), []string{"1", "3"}},
		{"$top=3", []string{"123", ""}},
	} {
		next, got := "", []string{}
		for i := 0; i < 9; i++ {
			rec := openCall(t, h, http.MethodGet, "/t2()", c.query+next, "", "")
			if rec.Code != 200 {
				t.Fatalf("%s = %d %s", c.query+next, rec.Code, rec.Body)
			}
			_, rows, _ := queryRows(t, h, c.query+next)
			got = append(got, strings.Join(rows, ""))
			pk, rk := rec.Header().Get("x-ms-continuation-NextPartitionKey"), rec.Header().Get("x-ms-continuation-NextRowKey")
			if pk == "" {
				break
			}
			next = "&NextPartitionKey=" + url.QueryEscape(pk) + "&NextRowKey=" + url.QueryEscape(rk)
		}
		if !reflect.DeepEqual(got, c.pages) {
			t.Errorf("%s pages = %q, want %q", c.query, got, c.pages)
		}
	}
	for _, bad := range []string{"$top=0", "$top=1001", "$top=-1", "$top=x", "$top=", "NextPartitionKey=junk", "$orderby=n", "$skip=1", "$count=true"} {
		if code, rows, _ := queryRows(t, h, bad); code != 400 {
			t.Errorf("%s = %d %v, want 400", bad, code, rows)
		}
	}
}

// A page never holds more than 1,000, asked or not.
func TestAPageHoldsAtMostAThousand(t *testing.T) {
	h, a := tableFixture(t)
	a.CreateTable("many")
	for i := 0; i < 1001; i++ {
		a.Table("many").Put(&Entity{PartitionKey: "p", RowKey: strconv.Itoa(10000 + i), Properties: map[string]any{}})
	}
	rec := openCall(t, h, http.MethodGet, "/many()", "", "", "")
	if n := len(rowOf(t, rec.Body.String())["value"].([]any)); n != 1000 || rec.Header().Get("x-ms-continuation-NextRowKey") == "" {
		t.Errorf("1001 entities in one page: %d, continuation %q", n, rec.Header().Get("x-ms-continuation-NextRowKey"))
	}
}

func TestSelectReturnsOnlyWhatWasAsked(t *testing.T) {
	h := typedTable(t)
	keys := func(m map[string]any) string {
		out := []string{}
		for k := range m {
			if !strings.HasPrefix(k, "odata.") {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	first := func(body string) map[string]any {
		return rowOf(t, body)["value"].([]any)[0].(map[string]any)
	}
	if got := keys(first(openCall(t, h, http.MethodGet, "/t2()", "$select=RowKey,%20big", "", "").Body.String())); got != "RowKey big big@odata.type" {
		t.Errorf("$select=RowKey,big returned %q", got)
	}
	if got := keys(rowOf(t, openCall(t, h, http.MethodGet, "/t2(PartitionKey='f',RowKey='1')", "$select=n", "", "").Body.String())); got != "n" {
		t.Errorf("$select=n on one entity returned %q", got)
	}
	// "The response body includes all projected properties, even if properties
	// aren't part of the returned entity."
	row := first(openCall(t, h, http.MethodGet, "/t2()", "$select=nosuch", "", "").Body.String())
	if v, there := row["nosuch"]; !there || v != nil {
		t.Errorf("a selected property the entity lacks = %v (there: %v), want null", v, there)
	}
}

func TestQueryTablesTakesTheSameOptions(t *testing.T) {
	h, a := tableFixture(t)
	for _, n := range []string{"alpha", "beta"} {
		a.CreateTable(n)
	}
	names := func(q string) (int, string, http.Header) {
		rec := openCall(t, h, http.MethodGet, "/Tables", q, "", "")
		var out struct{ Value []struct{ TableName string } }
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		s := ""
		for _, v := range out.Value {
			s += v.TableName + " "
		}
		return rec.Code, s, rec.Header()
	}
	if code, got, _ := names(filterQ("TableName eq 'beta'")); code != 200 || got != "beta " {
		t.Errorf("TableName eq 'beta' = %d %q", code, got)
	}
	if code, got, _ := names(filterQ("TableName ge 'a' and TableName lt 'b'")); code != 200 || got != "alpha " {
		t.Errorf("the prefix filter = %d %q", code, got)
	}
	if code, got, _ := names(filterQ("Name eq 'beta'")); code != 200 || got != "" {
		t.Errorf("a property a table does not have = %d %q, want nothing", code, got)
	}
	if code, _, _ := names(filterQ("TableName like 'b'")); code != 400 {
		t.Errorf("a bad filter = %d, want 400", code)
	}
	_, all, _ := names("")
	_, one, hd := names("$top=1")
	next := hd.Get("x-ms-continuation-NextTableName")
	if next == "" {
		t.Fatal("no continuation for $top=1")
	}
	_, rest, _ := names("NextTableName=" + url.QueryEscape(next))
	if one+rest != all || one == "" || rest == "" {
		t.Errorf("paging gave %q then %q, want %q", one, rest, all)
	}
	// One table by name, which answered the whole list.
	if rec := openCall(t, h, http.MethodGet, "/Tables('beta')", "", "", ""); rec.Code != 200 || rowOf(t, rec.Body.String())["TableName"] != "beta" {
		t.Errorf("Tables('beta') = %d %s", rec.Code, rec.Body)
	}
	if rec := openCall(t, h, http.MethodGet, "/Tables('nosuch')", "", "", ""); rec.Code != 404 {
		t.Errorf("Tables('nosuch') = %d, want 404", rec.Code)
	}
}

// A key may be empty and may hold a comma, a bracket or a doubled quote. Each
// of those made a read of ONE entity answer the whole table.
func TestAnAwkwardKeyStillNamesOneEntity(t *testing.T) {
	h, _ := tableFixture(t)
	for _, k := range []string{"", "a,b", "o'c", "x(1)", "a=b"} {
		body, _ := json.Marshal(map[string]any{"PartitionKey": "p,'(", "RowKey": k, "v": "<" + k + ">"})
		if rec := openCall(t, h, http.MethodPost, "/t2", "", string(body), ""); rec.Code != 201 {
			t.Fatalf("insert %q = %d %s", k, rec.Code, rec.Body)
		}
		path := "/t2(PartitionKey='p,''(',RowKey='" + strings.ReplaceAll(k, "'", "''") + "')"
		if got := rowOf(t, openCall(t, h, http.MethodGet, path, "", "", "").Body.String()); got["v"] != "<"+k+">" {
			t.Errorf("reading key %q answered %v", k, got)
		}
		if rec := openCall(t, h, http.MethodDelete, path, "", "", ""); rec.Code != 204 {
			t.Errorf("deleting key %q = %d", k, rec.Code)
		}
	}
	if rec := openCall(t, h, http.MethodGet, "/t2(PartitionKey='p',RowKey='')", "", "", ""); rec.Code != 404 {
		t.Errorf("an absent entity with an empty RowKey = %d %s, want 404", rec.Code, rec.Body)
	}
}

// openCall is tableCall with a credential that permits everything.
func openCall(t *testing.T, h *Handler, method, path, query, body, _ string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path+"?"+query, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer open")
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceTable})
	return rec
}
