package aws

import "strings"

// A secondary index, as a Query or Scan that names one sees it.
//
// An index needs no separate storage here: its keys are ordinary attributes
// of the same items, so selecting on them and ordering by them works off the
// table. What an index CHANGES is which items it holds and which of their
// attributes it hands back, and both are decided here:
//
//   - It holds only the items that carry its keys -- a global index's
//     partition key and, if it has one, its sort key; a local index's sort
//     key, since it shares the table's partition key. That is what makes an
//     index sparse, and why a Scan of one must not read the whole table.
//   - It returns what it PROJECTS (botocore's Projection shape): KEYS_ONLY is
//     the index keys plus the table's keys, INCLUDE adds NonKeyAttributes,
//     ALL is the whole item.
//   - A query naming an index defaults to ALL_PROJECTED_ATTRIBUTES. A
//     GLOBAL index cannot fetch from the table, so ALL_ATTRIBUTES on one that
//     does not project ALL, or a ProjectionExpression naming an attribute it
//     does not project, is refused; a LOCAL index fetches the rest from the
//     table, so both are answered from the whole item.
//
// Before this, every index returned the whole item: a KEYS_ONLY query
// leaked every attribute, which looks right to a client that trusts the
// projection and is not. The refusals are ValidationExceptions as in AWS,
// but their WORDING is Nimbus's own -- real DynamoDB's message text could
// not be checked offline.
type dynamoIndex struct {
	name           string
	local          bool
	hash, rangeKey string // the index's own keys
	tableHash      string
	tableRange     string
	projType       string
	nonKey         []string
}

// lookupIndex finds the index a request names. No IndexName is the table
// itself (nil, nil); a name the table does not have is refused rather than
// read as "no index", which silently answered from the base table.
func lookupIndex(t *dynamoTable, req map[string]any) (*dynamoIndex, *apiError) {
	name := str(req["IndexName"])
	if name == "" {
		return nil, nil
	}
	tableHash, tableRange := keyNames(t)
	for _, set := range []struct {
		list  []map[string]any
		local bool
	}{{t.GlobalSecondaryIndexes, false}, {t.LocalSecondaryIndexes, true}} {
		for _, raw := range set.list {
			if str(raw["IndexName"]) != name {
				continue
			}
			ix := &dynamoIndex{name: name, local: set.local,
				tableHash: tableHash, tableRange: tableRange, projType: "ALL"}
			for _, el := range objList(raw["KeySchema"]) {
				switch str(el["KeyType"]) {
				case "HASH":
					ix.hash = str(el["AttributeName"])
				case "RANGE":
					ix.rangeKey = str(el["AttributeName"])
				}
			}
			if p, ok := raw["Projection"].(map[string]any); ok {
				if pt := str(p["ProjectionType"]); pt != "" {
					ix.projType = pt
				}
				if list, ok := p["NonKeyAttributes"].([]any); ok {
					for _, v := range list {
						ix.nonKey = append(ix.nonKey, str(v))
					}
				}
			}
			return ix, nil
		}
	}
	return nil, dynamoBadRequest(
		"the table %s has no index named %s (Nimbus's wording)", t.TableName, name)
}

// holds reports whether an item is in the index at all.
func (ix *dynamoIndex) holds(item map[string]any) bool {
	for _, k := range []string{ix.hash, ix.rangeKey} {
		if k == "" {
			continue
		}
		if _, ok := item[k]; !ok {
			return false
		}
	}
	return true
}

// projects reports whether the index carries an attribute.
func (ix *dynamoIndex) projects(attr string) bool {
	if ix.projType == "ALL" {
		return true
	}
	for _, k := range []string{ix.hash, ix.rangeKey, ix.tableHash, ix.tableRange} {
		if k != "" && k == attr {
			return true
		}
	}
	if ix.projType == "INCLUDE" {
		for _, k := range ix.nonKey {
			if k == attr {
				return true
			}
		}
	}
	return false
}

// keyNames is every attribute an index read's LastEvaluatedKey carries: the
// index's own keys and the table's, without repeats (a local index shares
// the table's partition key).
func (ix *dynamoIndex) keyNames() []string {
	var out []string
	for _, k := range []string{ix.tableHash, ix.tableRange, ix.hash, ix.rangeKey} {
		if k == "" {
			continue
		}
		dup := false
		for _, seen := range out {
			dup = dup || seen == k
		}
		if !dup {
			out = append(out, k)
		}
	}
	return out
}

// project narrows an item to what the index carries.
func (ix *dynamoIndex) project(item map[string]any) map[string]any {
	if ix.projType == "ALL" {
		return item
	}
	out := map[string]any{}
	for name, v := range item {
		if ix.projects(name) {
			out[name] = v
		}
	}
	return out
}

// checkRead refuses what a GLOBAL index cannot answer, before any item is
// read. A local index fetches from the table, so it refuses nothing here.
//
// With no index at all, the one thing refused is ALL_PROJECTED_ATTRIBUTES:
// it means "what the index projects", and a read of the table has no
// projection to mean. Measured before this, a Query and a Scan carrying it
// answered as if it were ALL_ATTRIBUTES. Any index, local or global,
// accepts it -- it is the default there.
func (ix *dynamoIndex) checkRead(req map[string]any) *apiError {
	if ix == nil {
		if str(req["Select"]) == "ALL_PROJECTED_ATTRIBUTES" {
			return dynamoBadRequest(
				"Select ALL_PROJECTED_ATTRIBUTES needs an IndexName: it returns what an index " +
					"projects, and a read of the table names none (Nimbus's wording)")
		}
		return nil
	}
	if ix.local {
		return nil
	}
	if str(req["Select"]) == "ALL_ATTRIBUTES" && ix.projType != "ALL" {
		return dynamoBadRequest(
			"Select ALL_ATTRIBUTES is not available on global secondary index %s, which projects "+
				"%s: a global index cannot fetch attributes from the table (Nimbus's wording)",
			ix.name, ix.projType)
	}
	expr := str(req["ProjectionExpression"])
	if strings.TrimSpace(expr) == "" {
		return nil
	}
	names := exprNames(req)
	for _, raw := range splitTopLevel(expr, ',') {
		tok := strings.TrimSpace(raw)
		// The attribute a path starts from: `a.b` and `a[1]` read `a`.
		if i := strings.IndexAny(tok, ".["); i >= 0 {
			tok = tok[:i]
		}
		attr, aerr := resolveName(tok, names)
		if aerr != nil {
			return aerr
		}
		if !ix.projects(attr) {
			return dynamoBadRequest(
				"ProjectionExpression names %q, which global secondary index %s does not project "+
					"(%s); a global index cannot fetch attributes from the table (Nimbus's wording)",
				attr, ix.name, ix.projType)
		}
	}
	return nil
}

// view is an item as a read through the index returns it, before any
// ProjectionExpression. ALL_ATTRIBUTES and a ProjectionExpression read the
// whole item: checkRead has already refused them on a global index that
// could not answer, and a local index fetches the rest from the table.
func (ix *dynamoIndex) view(req map[string]any, item map[string]any) map[string]any {
	if ix == nil {
		return item
	}
	if str(req["Select"]) == "ALL_ATTRIBUTES" || strings.TrimSpace(str(req["ProjectionExpression"])) != "" {
		return item
	}
	return ix.project(item)
}
