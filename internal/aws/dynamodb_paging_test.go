package aws

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

// Two leftovers from the index projections work, measured with aws-cli
// 1.40.33 against a scratch server before either was fixed:
//
//   - `aws dynamodb query --select ALL_PROJECTED_ATTRIBUTES` and the same
//     `scan`, naming no index, both exited 0 with Count 5. That Select value
//     means "what the index projects", so with no index it means nothing,
//     and the botocore model documents it for index reads only.
//   - A page of a Query on the global index byStatus, of a Query on the
//     local index byTs and of a Scan of byStatus each came back with
//     LastEvaluatedKey {pk, sk}: the TABLE's keys alone. An index read's
//     LastEvaluatedKey also carries the index's own keys. Paging with the
//     two-key form still returned the right next page inside Nimbus, so the
//     defect was the shape a client is handed, not the paging itself.

const createPagedTable = `{"TableName": "paged", "BillingMode": "PAY_PER_REQUEST",
 "AttributeDefinitions": [{"AttributeName": "pk", "AttributeType": "S"},
  {"AttributeName": "sk", "AttributeType": "N"}, {"AttributeName": "status", "AttributeType": "S"},
  {"AttributeName": "ts", "AttributeType": "N"}],
 "KeySchema": [{"AttributeName": "pk", "KeyType": "HASH"}, {"AttributeName": "sk", "KeyType": "RANGE"}],
 "GlobalSecondaryIndexes": [{"IndexName": "byStatus", "KeySchema": [
   {"AttributeName": "status", "KeyType": "HASH"}, {"AttributeName": "ts", "KeyType": "RANGE"}],
   "Projection": {"ProjectionType": "KEYS_ONLY"}}],
 "LocalSecondaryIndexes": [{"IndexName": "byTs", "KeySchema": [
   {"AttributeName": "pk", "KeyType": "HASH"}, {"AttributeName": "ts", "KeyType": "RANGE"}],
   "Projection": {"ProjectionType": "KEYS_ONLY"}}]}`

func withPagedTable(t *testing.T) *Server {
	t.Helper()
	s := newDynamoTestServer(t)
	mustDynamo(t, s, "CreateTable", createPagedTable)
	for i := 1; i <= 5; i++ {
		n := string(rune('0' + i))
		ts := string(rune('0' + 10 - i)) // descending, so index order is not table order
		mustDynamo(t, s, "PutItem", `{"TableName": "paged", "Item": {"pk": {"S": "c1"}, "sk": {"N": "`+n+
			`"}, "status": {"S": "open"}, "ts": {"N": "`+ts+`"}, "note": {"S": "n`+n+`"}}}`)
	}
	return s
}

const (
	pagedGSIQuery = `"IndexName": "byStatus", "KeyConditionExpression": "#s = :o",
	 "ExpressionAttributeNames": {"#s": "status"}, "ExpressionAttributeValues": {":o": {"S": "open"}}`
	pagedLSIQuery   = `"IndexName": "byTs", "KeyConditionExpression": "pk = :p", "ExpressionAttributeValues": {":p": {"S": "c1"}}`
	pagedTableQuery = `"KeyConditionExpression": "pk = :p", "ExpressionAttributeValues": {":p": {"S": "c1"}}`
)

func TestAllProjectedAttributesNeedsAnIndex(t *testing.T) {
	s := withPagedTable(t)
	for _, tc := range []struct{ name, action, body string }{
		{"Query", "Query", `{"TableName": "paged", "Select": "ALL_PROJECTED_ATTRIBUTES", ` + pagedTableQuery + `}`},
		{"Scan", "Scan", `{"TableName": "paged", "Select": "ALL_PROJECTED_ATTRIBUTES"}`},
	} {
		t.Run("refused with no index: "+tc.name, func(t *testing.T) {
			rec, doc := dynamo(t, s, tc.action, tc.body)
			if rec.Code != 400 {
				t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body)
			}
			if typ, _ := doc["__type"].(string); !strings.HasSuffix(typ, "#ValidationException") {
				t.Errorf("__type %q, want a ValidationException", typ)
			}
			if msg, _ := doc["message"].(string); !strings.Contains(msg, "ALL_PROJECTED_ATTRIBUTES") {
				t.Errorf("message %q does not name ALL_PROJECTED_ATTRIBUTES", msg)
			}
		})
	}
	for _, tc := range []struct{ name, action, body string }{
		{"Query on a global index", "Query", `{"TableName": "paged", "Select": "ALL_PROJECTED_ATTRIBUTES", ` + pagedGSIQuery + `}`},
		{"Query on a local index", "Query", `{"TableName": "paged", "Select": "ALL_PROJECTED_ATTRIBUTES", ` + pagedLSIQuery + `}`},
		{"Scan of a global index", "Scan", `{"TableName": "paged", "IndexName": "byStatus", "Select": "ALL_PROJECTED_ATTRIBUTES"}`},
	} {
		t.Run("allowed: "+tc.name, func(t *testing.T) {
			doc := mustDynamo(t, s, tc.action, tc.body)
			if n, _ := doc["Count"].(float64); n != 5 {
				t.Errorf("Count %v, want 5", doc["Count"])
			}
		})
	}
}

// keyNamesOf is a LastEvaluatedKey's attribute names, sorted.
func keyNamesOf(doc map[string]any) string {
	lek, _ := doc["LastEvaluatedKey"].(map[string]any)
	var names []string
	for n := range lek {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// pageThrough reads every page of a read with Limit 2, checking each
// LastEvaluatedKey's names and that it describes the last item of its page,
// and returns the sk of every item in the order the pages gave them.
func pageThrough(t *testing.T, s *Server, action, read, wantKeys string) []string {
	t.Helper()
	var got []string
	start := ""
	for page := 0; page < 10; page++ {
		doc := mustDynamo(t, s, action, `{"TableName": "paged", "Limit": 2, `+read+start+`}`)
		items, _ := doc["Items"].([]any)
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			got = append(got, attrN(item["sk"]))
		}
		lek, ok := doc["LastEvaluatedKey"].(map[string]any)
		if !ok {
			return got
		}
		if names := keyNamesOf(doc); names != wantKeys {
			t.Errorf("%s page %d: LastEvaluatedKey carries %s, want %s", action, page+1, names, wantKeys)
		}
		last, _ := items[len(items)-1].(map[string]any)
		for name, v := range lek {
			if attrN(v)+attrS(v) != attrN(last[name])+attrS(last[name]) {
				t.Errorf("%s page %d: LastEvaluatedKey %s = %v, the page's last item has %v", action, page+1, name, v, last[name])
			}
		}
		b, _ := json.Marshal(lek)
		start = `, "ExclusiveStartKey": ` + string(b)
	}
	t.Fatalf("%s did not finish paging in 10 pages: %v", action, got)
	return nil
}

func attrN(v any) string {
	m, _ := v.(map[string]any)
	n, _ := m["N"].(string)
	return n
}

func TestAnIndexPagesLastEvaluatedKeyCarriesTheIndexKeys(t *testing.T) {
	s := withPagedTable(t)
	for _, tc := range []struct{ name, action, read, keys, order string }{
		// ts descends as sk rises, so the index order is sk 5..1.
		{"Query on a global index", "Query", pagedGSIQuery, "pk,sk,status,ts", "5 4 3 2 1"},
		{"Query on a local index", "Query", pagedLSIQuery, "pk,sk,ts", "5 4 3 2 1"},
		{"Scan of a global index", "Scan", `"IndexName": "byStatus"`, "pk,sk,status,ts", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pageThrough(t, s, tc.action, tc.read, tc.keys)
			if tc.order != "" && strings.Join(got, " ") != tc.order {
				t.Errorf("pages gave %v, want %s", got, tc.order)
			}
			sorted := append([]string(nil), got...)
			sort.Strings(sorted)
			if strings.Join(sorted, " ") != "1 2 3 4 5" {
				t.Errorf("pages gave %v, want every item exactly once", got)
			}
		})
	}
}

func TestATablePagesLastEvaluatedKeyIsOnlyTheTableKeys(t *testing.T) {
	s := withPagedTable(t)
	for _, tc := range []struct{ action, read string }{
		{"Query", pagedTableQuery},
		{"Scan", `"Select": "ALL_ATTRIBUTES"`},
	} {
		got := pageThrough(t, s, tc.action, tc.read, "pk,sk")
		sort.Strings(got)
		if strings.Join(got, " ") != "1 2 3 4 5" {
			t.Errorf("%s pages gave %v, want every item exactly once", tc.action, got)
		}
	}
}

// An index read's ExclusiveStartKey must carry the index's own keys.
//
// Measured with aws-cli 1.40.33 against a scratch server before the guard
// existed: a table `t` (pk HASH) with a global index `gsi` (gpk HASH), one
// item {"pk":"a","gpk":"g"}, then a Query with IndexName gsi and
// ExclusiveStartKey {"pk":{"S":"a"}} answered 200 with Count 0 and
// ScannedCount 1 -- paging resumed PAST the only item, on a start key that
// named none of the index's keys, and nothing was refused. `writeItemPage`
// read the start key through `itemKey(t, start)`, the TABLE's key schema,
// and never consulted the index it had been handed.
//
// This is a STRICTNESS item and not a correctness one: the paging itself was
// right either way, because an index key always contains the table key and
// that is what the resume compares. What was missing is the refusal.
//
// The compatibility fact that makes the guard safe: Nimbus's own index page
// already emits both the index's keys and the table's in LastEvaluatedKey
// (TestAnIndexPagesLastEvaluatedKeyCarriesTheIndexKeys pins it, and
// pageThrough feeds each one straight back as an ExclusiveStartKey), so the
// strictness cannot refuse a token Nimbus itself issued.
func TestAnIndexReadsStartKeyMustCarryTheIndexKeys(t *testing.T) {
	s := withPagedTable(t)
	// The TABLE's keys alone -- what the probe sent, and what a client
	// would send if it had paged the table and then named an index.
	const tableKeyStart = `, "ExclusiveStartKey": {"pk": {"S": "c1"}, "sk": {"N": "1"}}`

	for _, tc := range []struct{ name, action, read, missing string }{
		{"Query on a global index", "Query", pagedGSIQuery, "status"},
		{"Query on a local index", "Query", pagedLSIQuery, "ts"},
		{"Scan of a global index", "Scan", `"IndexName": "byStatus"`, "status"},
	} {
		t.Run("refused: "+tc.name, func(t *testing.T) {
			rec, doc := dynamo(t, s, tc.action, `{"TableName": "paged"`+tableKeyStart+`, `+tc.read+`}`)
			if rec.Code != 400 {
				t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body)
			}
			if typ, _ := doc["__type"].(string); !strings.HasSuffix(typ, "#ValidationException") {
				t.Errorf("__type %q, want a ValidationException", typ)
			}
			msg, _ := doc["message"].(string)
			// The refusal has to name what is missing and which index
			// wanted it, or a client is told only that its own
			// LastEvaluatedKey was wrong.
			if !strings.Contains(msg, tc.missing) {
				t.Errorf("message %q does not name the missing key attribute %q", msg, tc.missing)
			}
			if !strings.Contains(msg, "byStatus") && !strings.Contains(msg, "byTs") {
				t.Errorf("message %q does not name the index", msg)
			}
		})
	}

	for _, tc := range []struct{ name, action, read, start string }{
		{"Query on a global index", "Query", pagedGSIQuery,
			`{"pk": {"S": "c1"}, "sk": {"N": "1"}, "status": {"S": "open"}, "ts": {"N": "9"}}`},
		{"Query on a local index", "Query", pagedLSIQuery,
			`{"pk": {"S": "c1"}, "sk": {"N": "1"}, "ts": {"N": "9"}}`},
		// A SCAN of an index is in table order, not index order, so its
		// last item is sk 5 where a Query's is sk 1. Getting that
		// backwards is how the first version of this case failed.
		{"Scan of a global index", "Scan", `"IndexName": "byStatus"`,
			`{"pk": {"S": "c1"}, "sk": {"N": "5"}, "status": {"S": "open"}, "ts": {"N": "5"}}`},
	} {
		t.Run("accepted: "+tc.name, func(t *testing.T) {
			// Each start key is the LAST item of that read's own order,
			// so resuming after it is the empty page -- which is what
			// proves the start key was USED and not merely tolerated.
			doc := mustDynamo(t, s, tc.action,
				`{"TableName": "paged", "ExclusiveStartKey": `+tc.start+`, `+tc.read+`}`)
			if n, _ := doc["Count"].(float64); n != 0 {
				t.Errorf("Count %v, want 0: resuming after the last item should give nothing", doc["Count"])
			}
		})
	}

	// A start key carrying the index's OWN keys and not the table's is the
	// case that makes `ix.keyNames()` load-bearing rather than merely
	// correct. Both readings refuse it with a 400 -- `itemKey` requires
	// the table's keys too -- so only the MESSAGE separates them, and the
	// difference matters: measured against a guard asking for the index's
	// own keys alone, the refusal read "One of the required keys was not
	// given a value: pk", which names a table attribute without saying
	// that an index read wanted it. Checking the same set that
	// writeItemPage EMITS is also what keeps the guard and the
	// LastEvaluatedKey from drifting apart.
	rec, doc := dynamo(t, s, "Query", `{"TableName": "paged",
	 "ExclusiveStartKey": {"status": {"S": "open"}, "ts": {"N": "9"}}, `+pagedGSIQuery+`}`)
	if rec.Code != 400 {
		t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body)
	}
	msg, _ := doc["message"].(string)
	if !strings.Contains(msg, "byStatus") {
		t.Errorf("message %q does not name the index, so it cannot say why a table key was wanted", msg)
	}
	for _, want := range []string{"pk", "sk"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q does not name the missing table key %q", msg, want)
		}
	}

	// A read of the TABLE is unaffected: it wants the table's keys and
	// nothing else, which is the case the guard must not reach.
	tdoc := mustDynamo(t, s, "Query", `{"TableName": "paged"`+tableKeyStart+`, `+pagedTableQuery+`}`)
	if n, _ := tdoc["Count"].(float64); n != 4 {
		t.Errorf("a table read with the table's start key gave Count %v, want 4", tdoc["Count"])
	}
}
