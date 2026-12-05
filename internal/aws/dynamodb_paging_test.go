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
