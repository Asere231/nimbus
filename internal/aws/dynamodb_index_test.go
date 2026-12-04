package aws

import (
	"context"
	"sort"
	"strings"
	"testing"
)

// A secondary index answers with what it PROJECTS, and holds only the items
// that carry its keys.
//
// Measured before this existed, with aws-cli 1.40.33 against this table:
// a Query on the KEYS_ONLY index g_keys returned all seven attributes of
// p1/s1 (a b gpk gsk lsk pk sk) where DynamoDB returns gpk gsk pk sk; the
// INCLUDE index did the same; a Scan of any index returned the sparse item
// p1/s2, which has no index key and so is in no index; and an unknown
// IndexName answered as though none had been named. The rule is the
// botocore model's (Projection, Select): KEYS_ONLY is the index keys plus
// the table's keys, INCLUDE adds NonKeyAttributes, ALL is the whole item; a
// query naming an index defaults to ALL_PROJECTED_ATTRIBUTES; a GLOBAL index
// cannot fetch from the table, a LOCAL one can.

const createProjTable = `{"TableName": "proj", "BillingMode": "PAY_PER_REQUEST",
 "AttributeDefinitions": [{"AttributeName": "pk", "AttributeType": "S"},
  {"AttributeName": "sk", "AttributeType": "S"}, {"AttributeName": "gpk", "AttributeType": "S"},
  {"AttributeName": "gsk", "AttributeType": "S"}, {"AttributeName": "lsk", "AttributeType": "S"}],
 "KeySchema": [{"AttributeName": "pk", "KeyType": "HASH"}, {"AttributeName": "sk", "KeyType": "RANGE"}],
 "GlobalSecondaryIndexes": [
  {"IndexName": "g_keys", "KeySchema": [{"AttributeName": "gpk", "KeyType": "HASH"},
   {"AttributeName": "gsk", "KeyType": "RANGE"}], "Projection": {"ProjectionType": "KEYS_ONLY"}},
  {"IndexName": "g_inc", "KeySchema": [{"AttributeName": "gpk", "KeyType": "HASH"},
   {"AttributeName": "gsk", "KeyType": "RANGE"}],
   "Projection": {"ProjectionType": "INCLUDE", "NonKeyAttributes": ["a"]}},
  {"IndexName": "g_all", "KeySchema": [{"AttributeName": "gpk", "KeyType": "HASH"},
   {"AttributeName": "gsk", "KeyType": "RANGE"}], "Projection": {"ProjectionType": "ALL"}},
  {"IndexName": "g_hash", "KeySchema": [{"AttributeName": "gpk", "KeyType": "HASH"}],
   "Projection": {"ProjectionType": "KEYS_ONLY"}}],
 "LocalSecondaryIndexes": [
  {"IndexName": "l_keys", "KeySchema": [{"AttributeName": "pk", "KeyType": "HASH"},
   {"AttributeName": "lsk", "KeyType": "RANGE"}], "Projection": {"ProjectionType": "KEYS_ONLY"}}]}`

// full has every attribute; sparse has none of the index keys; hashOnly has
// a global partition key and no global sort key.
const (
	projFull     = `{"pk": {"S": "p1"}, "sk": {"S": "s1"}, "gpk": {"S": "g"}, "gsk": {"S": "1"}, "lsk": {"S": "l1"}, "a": {"S": "A1"}, "b": {"S": "B1"}}`
	projSparse   = `{"pk": {"S": "p1"}, "sk": {"S": "s2"}, "a": {"S": "A2"}, "b": {"S": "B2"}}`
	projHashOnly = `{"pk": {"S": "p2"}, "sk": {"S": "s1"}, "gpk": {"S": "g"}, "a": {"S": "A3"}, "b": {"S": "B3"}}`
)

func withProjTable(t *testing.T) *Server {
	t.Helper()
	s := newDynamoTestServer(t)
	fillProjTable(t, s)
	return s
}

func fillProjTable(t *testing.T, s *Server) {
	t.Helper()
	mustDynamo(t, s, "CreateTable", createProjTable)
	for _, item := range []string{projFull, projSparse, projHashOnly} {
		mustDynamo(t, s, "PutItem", `{"TableName": "proj", "Item": `+item+`}`)
	}
}

// shapes renders each returned item as "pk/sk:attr,attr,..." in order, so a
// failure shows exactly which item came back with which attributes.
func shapes(doc map[string]any) []string {
	var out []string
	items, _ := doc["Items"].([]any)
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		var names []string
		for n := range item {
			names = append(names, n)
		}
		sort.Strings(names)
		out = append(out, attrS(item["pk"])+"/"+attrS(item["sk"])+":"+strings.Join(names, ","))
	}
	sort.Strings(out)
	return out
}

func attrS(v any) string {
	m, _ := v.(map[string]any)
	s, _ := m["S"].(string)
	return s
}

func sameShapes(t *testing.T, what string, doc map[string]any, want ...string) {
	t.Helper()
	got := shapes(doc)
	sort.Strings(want)
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Errorf("%s returned\n  %v\nwant\n  %v", what, got, want)
	}
}

const gQuery = `"KeyConditionExpression": "gpk = :g", "ExpressionAttributeValues": {":g": {"S": "g"}}`

func TestAKeysOnlyIndexReturnsOnlyKeys(t *testing.T) {
	s := withProjTable(t)
	doc := mustDynamo(t, s, "Query", `{"TableName": "proj", "IndexName": "g_keys", `+gQuery+`}`)
	sameShapes(t, "Query on KEYS_ONLY g_keys", doc, "p1/s1:gpk,gsk,pk,sk")
	doc = mustDynamo(t, s, "Scan", `{"TableName": "proj", "IndexName": "g_keys"}`)
	sameShapes(t, "Scan of KEYS_ONLY g_keys", doc, "p1/s1:gpk,gsk,pk,sk")
}

func TestAnIncludeIndexAddsOnlyItsNonKeyAttributes(t *testing.T) {
	s := withProjTable(t)
	doc := mustDynamo(t, s, "Query", `{"TableName": "proj", "IndexName": "g_inc", `+gQuery+`}`)
	sameShapes(t, "Query on INCLUDE g_inc", doc, "p1/s1:a,gpk,gsk,pk,sk")
	doc = mustDynamo(t, s, "Scan", `{"TableName": "proj", "IndexName": "g_inc"}`)
	sameShapes(t, "Scan of INCLUDE g_inc", doc, "p1/s1:a,gpk,gsk,pk,sk")
}

func TestAnAllIndexReturnsTheWholeItem(t *testing.T) {
	s := withProjTable(t)
	doc := mustDynamo(t, s, "Query", `{"TableName": "proj", "IndexName": "g_all", `+gQuery+`}`)
	sameShapes(t, "Query on ALL g_all", doc, "p1/s1:a,b,gpk,gsk,lsk,pk,sk")
	doc = mustDynamo(t, s, "Scan", `{"TableName": "proj", "IndexName": "g_all"}`)
	sameShapes(t, "Scan of ALL g_all", doc, "p1/s1:a,b,gpk,gsk,lsk,pk,sk")
	// ALL_ATTRIBUTES is allowed on an index that projects everything.
	doc = mustDynamo(t, s, "Query", `{"TableName": "proj", "IndexName": "g_all", "Select": "ALL_ATTRIBUTES", `+gQuery+`}`)
	sameShapes(t, "Query on ALL g_all with ALL_ATTRIBUTES", doc, "p1/s1:a,b,gpk,gsk,lsk,pk,sk")
}

// An index holds only the items that carry its keys. p1/s2 has none; p2/s1
// has the global partition key but not the global SORT key, so it is in
// g_hash and not in g_keys.
func TestAnIndexHoldsOnlyItemsWithItsKeys(t *testing.T) {
	s := withProjTable(t)
	doc := mustDynamo(t, s, "Scan", `{"TableName": "proj", "IndexName": "g_hash"}`)
	sameShapes(t, "Scan of hash-only g_hash", doc, "p1/s1:gpk,pk,sk", "p2/s1:gpk,pk,sk")
	if n, _ := doc["Count"].(float64); n != 2 {
		t.Errorf("Count on g_hash is %v, want 2", doc["Count"])
	}
	doc = mustDynamo(t, s, "Scan", `{"TableName": "proj", "IndexName": "g_keys"}`)
	if n, _ := doc["Count"].(float64); n != 1 {
		t.Errorf("Count on g_keys is %v, want 1: an item without the index sort key is not in it", doc["Count"])
	}
}

// A local index shares the table's partition key, so its own sort key is
// what makes it sparse. KEYS_ONLY is the table keys plus that sort key, and
// unlike a global index it may fetch the rest from the table.
func TestALocalIndexProjectsAndFetchesFromTheTable(t *testing.T) {
	s := withProjTable(t)
	pk := `"KeyConditionExpression": "pk = :p", "ExpressionAttributeValues": {":p": {"S": "p1"}}`
	doc := mustDynamo(t, s, "Query", `{"TableName": "proj", "IndexName": "l_keys", `+pk+`}`)
	sameShapes(t, "Query on KEYS_ONLY l_keys", doc, "p1/s1:lsk,pk,sk")
	doc = mustDynamo(t, s, "Scan", `{"TableName": "proj", "IndexName": "l_keys"}`)
	sameShapes(t, "Scan of KEYS_ONLY l_keys", doc, "p1/s1:lsk,pk,sk")
	doc = mustDynamo(t, s, "Query", `{"TableName": "proj", "IndexName": "l_keys", "Select": "ALL_ATTRIBUTES", `+pk+`}`)
	sameShapes(t, "Query on l_keys with ALL_ATTRIBUTES", doc, "p1/s1:a,b,gpk,gsk,lsk,pk,sk")
	doc = mustDynamo(t, s, "Query", `{"TableName": "proj", "IndexName": "l_keys", "ProjectionExpression": "b", `+pk+`}`)
	sameShapes(t, "Query on l_keys projecting b", doc, "/:b")
}

// A ProjectionExpression on a global index narrows what it projects.
func TestAProjectionExpressionNarrowsAGlobalIndex(t *testing.T) {
	s := withProjTable(t)
	doc := mustDynamo(t, s, "Query", `{"TableName": "proj", "IndexName": "g_inc", "ProjectionExpression": "a, #k", "ExpressionAttributeNames": {"#k": "pk"}, `+gQuery+`}`)
	sameShapes(t, "Query on g_inc projecting a, pk", doc, "p1/:a,pk")
}

func TestTheBaseTableStillReturnsWholeItems(t *testing.T) {
	s := withProjTable(t)
	doc := mustDynamo(t, s, "Query", `{"TableName": "proj", "KeyConditionExpression": "pk = :p", "ExpressionAttributeValues": {":p": {"S": "p1"}}}`)
	sameShapes(t, "base Query", doc, "p1/s1:a,b,gpk,gsk,lsk,pk,sk", "p1/s2:a,b,pk,sk")
	doc = mustDynamo(t, s, "Scan", `{"TableName": "proj"}`)
	sameShapes(t, "base Scan", doc, "p1/s1:a,b,gpk,gsk,lsk,pk,sk", "p1/s2:a,b,pk,sk", "p2/s1:a,b,gpk,pk,sk")
}

// What a global index cannot answer is refused rather than quietly answered
// with less. The wording is Nimbus's own: real DynamoDB's message text could
// not be checked offline, so only the type and status are asserted as AWS's.
func TestWhatAnIndexCannotAnswerIsRefused(t *testing.T) {
	s := withProjTable(t)
	for _, tc := range []struct {
		name, action, body, says string
	}{
		{"unknown index on Query", "Query", `{"TableName": "proj", "IndexName": "nosuch", ` + gQuery + `}`, "nosuch"},
		{"unknown index on Scan", "Scan", `{"TableName": "proj", "IndexName": "nosuch"}`, "nosuch"},
		{"ALL_ATTRIBUTES on KEYS_ONLY global", "Query", `{"TableName": "proj", "IndexName": "g_keys", "Select": "ALL_ATTRIBUTES", ` + gQuery + `}`, "ALL_ATTRIBUTES"},
		{"ALL_ATTRIBUTES on INCLUDE global scan", "Scan", `{"TableName": "proj", "IndexName": "g_inc", "Select": "ALL_ATTRIBUTES"}`, "ALL_ATTRIBUTES"},
		{"unprojected attribute on global", "Query", `{"TableName": "proj", "IndexName": "g_keys", "ProjectionExpression": "b", ` + gQuery + `}`, `"b"`},
		{"unprojected attribute by placeholder", "Scan", `{"TableName": "proj", "IndexName": "g_inc", "ProjectionExpression": "a, #b", "ExpressionAttributeNames": {"#b": "b"}}`, `"b"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, doc := dynamo(t, s, tc.action, tc.body)
			if rec.Code != 400 {
				t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body)
			}
			if typ, _ := doc["__type"].(string); !strings.HasSuffix(typ, "#ValidationException") {
				t.Errorf("__type %q, want a ValidationException", typ)
			}
			if msg, _ := doc["message"].(string); !strings.Contains(msg, tc.says) {
				t.Errorf("message %q does not name %s", msg, tc.says)
			}
		})
	}
}

// The projection is part of the table's stored definition, so it survives a
// restart with a data directory and still decides.
func TestAProjectionSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	s, store := newStreamServer(t, dir, nil)
	fillProjTable(t, s)

	next, _ := newStreamServer(t, dir, store)
	next.reattach(context.Background())
	doc := mustDynamo(t, next, "Query", `{"TableName": "proj", "IndexName": "g_keys", `+gQuery+`}`)
	sameShapes(t, "Query on g_keys after a restart", doc, "p1/s1:gpk,gsk,pk,sk")
	doc = mustDynamo(t, next, "Scan", `{"TableName": "proj", "IndexName": "g_inc"}`)
	sameShapes(t, "Scan of g_inc after a restart", doc, "p1/s1:a,gpk,gsk,pk,sk")
}
