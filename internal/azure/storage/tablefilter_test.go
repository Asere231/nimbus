package storage

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// $filter, Microsoft's whole documented grammar ("Querying tables and
// entities", read 2026-12-19). Until then only `eq` joined by `and` was
// understood: measured with azure-data-tables 12.7.0, `gt`, `ne`, `n foo 1`
// and an unclosed bracket returned EVERY entity, and `or`, `not`, an Int64, a
// guid, a binary or a doubled quote returned NONE -- all of them 200.

// typedTable holds three entities written exactly as the SDK writes them, so
// the types come off the wire and not out of the test.
func typedTable(t *testing.T) *Handler {
	t.Helper()
	h, _ := tableFixture(t)
	for _, e := range []string{
		`{"PartitionKey":"f","RowKey":"1","n":1,"big":"1099511627777","big@odata.type":"Edm.Int64","f":1.5,"f@odata.type":"Edm.Double","when":"2026-01-01T00:00:00.000000Z","when@odata.type":"Edm.DateTime","g":"A455C695-df98-5678-aaaa-81d3367e5a34","g@odata.type":"Edm.Guid","b":"AQ==","b@odata.type":"Edm.Binary","ok":false,"s":"o'c","only1":"x"}`,
		`{"PartitionKey":"f","RowKey":"2","n":2,"big":"9007199254740993","big@odata.type":"Edm.Int64","f":2.0,"f@odata.type":"Edm.Double","when":"2026-01-02T00:00:00.000000Z","when@odata.type":"Edm.DateTime","g":"b455c695-df98-5678-aaaa-81d3367e5a34","g@odata.type":"Edm.Guid","b":"Ag==","b@odata.type":"Edm.Binary","ok":true,"s":"a and b"}`,
		`{"PartitionKey":"f","RowKey":"3","n":3,"big":"9007199254740992","big@odata.type":"Edm.Int64","f":"INF","f@odata.type":"Edm.Double","when":"2026-01-03T00:00:00.000000Z","when@odata.type":"Edm.DateTime","g":"c455c695-df98-5678-aaaa-81d3367e5a34","g@odata.type":"Edm.Guid","b":"AwA=","b@odata.type":"Edm.Binary","ok":false,"s":"z"}`,
	} {
		if rec := openCall(t, h, http.MethodPost, "/t2", "", e, ""); rec.Code != 201 {
			t.Fatalf("insert = %d %s", rec.Code, rec.Body)
		}
	}
	return h
}

func queryRows(t *testing.T, h *Handler, query string) (int, []string, string) {
	t.Helper()
	rec := openCall(t, h, http.MethodGet, "/t2()", query, "", "")
	var out struct {
		Value []struct{ RowKey, TableName string }
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	rows := []string{}
	for _, v := range out.Value {
		rows = append(rows, v.RowKey+v.TableName)
	}
	return rec.Code, rows, rec.Body.String()
}

func filterQ(f string) string { return "$filter=" + url.QueryEscape(f) }

func TestTheWholeFilterGrammarDecides(t *testing.T) {
	h := typedTable(t)
	for f, want := range map[string]string{
		"n eq 2": "2", "n ne 2": "13", "n gt 1": "23", "n ge 2": "23", "n lt 2": "1", "n le 2": "12",
		"RowKey gt '1'": "23", "PartitionKey eq 'f'": "123", "PartitionKey eq 'F'": "",
		"n eq 1 or n eq 3":    "13",
		"not (n eq 2)":        "13",
		"not(n eq 2)":         "13",
		"((n eq 1))":          "1",
		"ok":                  "2",
		"not ok":              "13",
		"ok eq false":         "13",
		"ok and n eq 2":       "2",
		"2 eq n":              "2",
		"2 lt n":              "3",
		"2 gt n":              "1",
		"s eq 'o''c'":         "1",
		"s eq 'a and b'":      "2",
		"s ge 'a' and s lt b": "!", // two properties
		// "and" binds tighter than "or": a left-to-right fold gives none.
		"n eq 1 or n eq 2 and ok eq false":   "1",
		"(n eq 1 or n eq 2) and ok eq false": "1",
		"n eq 3 or n eq 2 and ok eq false":   "3",
		"(n eq 3 or ok) and n lt 3":          "2",
		// Numbers compare as numbers whatever their width, and exactly: the
		// two large values differ by one, which a float64 cannot see.
		"big eq 1099511627777L":                  "1",
		"big eq 9007199254740993L":               "2",
		"big gt 9007199254740992":                "2",
		"n eq 1L":                                "1",
		"n eq 1.0":                               "1",
		"f eq 2":                                 "2",
		"f gt 1.5":                               "23",
		"f gt 1e300":                             "3",
		"n gt -1":                                "123",
		"when ge datetime'2026-01-02T00:00:00Z'": "23",
		"when eq datetime'2026-01-02T01:00:00+01:00'":     "2",
		"Timestamp gt datetime'2020-01-01T00:00:00Z'":     "123",
		"Timestamp lt datetime'2020-01-01T00:00:00Z'":     "",
		"g eq guid'a455c695-DF98-5678-aaaa-81d3367e5a34'": "1",
		"g ne guid'a455c695-df98-5678-aaaa-81d3367e5a34'": "23",
		"b eq X'02'":        "2",
		"b eq binary'0300'": "3",
		"b gt X'01'":        "23",
		// A property the entity does not have matches nothing, ne included.
		"only1 ne 'y'": "1", "nosuch ne 1": "", "nosuch eq 1": "", "nosuch": "",
		// Nor does a constant of another type, ne included. Microsoft: "The
		// constant value must be of the same data type as the property".
		"n eq '2'": "", "n ne '2'": "", "s ne 1": "", "big eq '1099511627777'": "", "g ne 'x'": "", "when gt '2020'": "", "n": "",
		// Refused, never guessed at.
		"n foo 1": "!", "n eq": "!", "(n eq 1": "!", "n eq 1)": "!", "n EQ 1": "!", "n eq 1 AND n eq 1": "!",
		"n eq 1 and": "!", "and": "!", "1 eq 1": "!", "n eq 'x": "!", "n eq 1 n eq 2": "!", "n eq 12abc": "!",
		"g eq guid'nope'": "!", "when eq datetime'nope'": "!", "b eq X'0'": "!", "b eq X'zz'": "!",
		"startswith(s,'a')": "!", "not n eq 1": "!", "1": "!", "'x'": "!", "n eq 1L2": "!", "n eq 1or n eq 3": "!", "n eq --1": "!", "()": "!", "#": "!",
	} {
		code, rows, body := queryRows(t, h, filterQ(f))
		if want == "!" {
			if code != 400 || !strings.Contains(body, "InvalidInput") {
				t.Errorf("%s = %d %v, want 400 InvalidInput", f, code, rows)
			}
			continue
		}
		if got := strings.Join(rows, ""); code != 200 || got != want {
			t.Errorf("%s = %d %q, want 200 %q (%s)", f, code, got, want, body[:min(len(body), 160)])
		}
	}
}

// "No more than 15 discrete comparisons are permitted within a $filter string."
func TestAFilterHoldsAtMostFifteenComparisons(t *testing.T) {
	h := typedTable(t)
	many := func(n int) string { return strings.TrimSuffix(strings.Repeat("n eq 1 or ", n), " or ") }
	if code, rows, _ := queryRows(t, h, filterQ(many(15))); code != 200 || !reflect.DeepEqual(rows, []string{"1"}) {
		t.Errorf("15 comparisons = %d %v, want 200 [1]", code, rows)
	}
	if code, _, body := queryRows(t, h, filterQ(many(16))); code != 400 || !strings.Contains(body, "15") {
		t.Errorf("16 comparisons = %d %s, want 400 naming 15", code, body)
	}
	// Brackets nest without limit in the grammar, so the parser needs one.
	deep := strings.Repeat("(", 5000) + "n eq 1" + strings.Repeat(")", 5000)
	if code, _, _ := queryRows(t, h, filterQ(deep)); code != 400 {
		t.Errorf("5000 nested brackets = %d, want 400", code)
	}
}
