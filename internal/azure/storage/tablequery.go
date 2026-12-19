package storage

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// The query options of Query Entities and Query Tables: $filter, $top and
// $select, with the continuation a page ends in. The last two were ignored
// until 2026-12-19, so `az storage entity query --num-results 2` returned
// everything. "Additional query options defined by OData are not supported by
// the Table service", so $orderby and the rest are refused.

// A page holds at most 1,000, and $top above that is 400.
const maxTablePage = 1000

type tableQuery struct {
	match tablePredicate
	top   int
	sel   []string // nil means every property
}

func parseTableQuery(q url.Values) (tableQuery, error) {
	tq := tableQuery{top: maxTablePage}
	for k := range q {
		switch k {
		case "$filter", "$top", "$select", "$format":
		default:
			if strings.HasPrefix(k, "$") {
				return tq, fmt.Errorf("the query option %s is not supported by the Table service", k)
			}
		}
	}
	var err error
	if tq.match, err = compileTableFilter(q.Get("$filter")); err != nil {
		return tq, fmt.Errorf("the $filter is not valid: %w", err)
	}
	if q.Has("$top") {
		n, err := strconv.Atoi(q.Get("$top"))
		if err != nil || n < 1 || n > maxTablePage {
			return tq, fmt.Errorf("$top must be a number from 1 to %d; got %q", maxTablePage, q.Get("$top"))
		}
		tq.top = n
	}
	for _, name := range strings.Split(q.Get("$select"), ",") {
		switch name = strings.TrimSpace(name); name {
		case "":
		case "*":
			tq.sel = nil
			return tq, nil
		default:
			tq.sel = append(tq.sel, name)
		}
	}
	return tq, nil
}

// A continuation names the first entry of the next page. Clients hand it back
// untouched, so its form is ours; it is encoded because a key may hold
// anything and a header may not. The prefix keeps an empty key from making an
// empty header, which a client reads as the end.
const continuationPrefix = "1!"

func encodeContinuation(key string) string {
	return continuationPrefix + base64.RawURLEncoding.EncodeToString([]byte(key))
}

func decodeContinuation(q url.Values, param string) (string, error) {
	v := q.Get(param)
	if v == "" {
		return "", nil
	}
	if raw, ok := strings.CutPrefix(v, continuationPrefix); ok {
		if key, err := base64.RawURLEncoding.DecodeString(raw); err == nil {
			return string(key), nil
		}
	}
	return "", fmt.Errorf("%s is not a continuation token this service returned", param)
}

// Query returns every entity a filter matches, in key order.
func (t *Table) Query(filter string) ([]*Entity, error) {
	match, err := compileTableFilter(filter)
	if err != nil {
		return nil, err
	}
	return t.scan(func(e *Entity) bool { return match(e.value) }), nil
}

// scan returns copies of the entities keep accepts, in (PartitionKey, RowKey)
// order. Copies, because a merge changes a stored entity in place.
func (t *Table) scan(keep func(*Entity) bool) []*Entity {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := []*Entity{}
	for _, e := range t.entities {
		if keep(e) {
			out = append(out, e.copy())
		}
	}
	sort.Slice(out, func(i, j int) bool { return keyBefore(out[i], out[j].PartitionKey, out[j].RowKey) })
	return out
}

func keyBefore(e *Entity, pk, rk string) bool {
	if e.PartitionKey != pk {
		return e.PartitionKey < pk
	}
	return e.RowKey < rk
}

// queryEntities answers Query Entities.
func (h *Handler) queryEntities(w http.ResponseWriter, r *http.Request, t *Table) string {
	q := r.URL.Query()
	tq, err := parseTableQuery(q)
	var pk, rk string
	if err == nil {
		pk, err = decodeContinuation(q, "NextPartitionKey")
	}
	if err == nil {
		rk, err = decodeContinuation(q, "NextRowKey")
	}
	if err != nil {
		return refuseTableQuery(w, err)
	}
	// A ranged SAS answers 200 with FEWER ROWS rather than 403: Microsoft
	// says "Table queries return only results that are within the range".
	// Refusing the whole query would answer an error to a request the page
	// says should succeed, and returning everything would let a token scoped
	// to one partition read the whole table with nothing failing.
	found := t.scan(func(e *Entity) bool {
		return !keyBefore(e, pk, rk) && entityInReach(r, e.PartitionKey, e.RowKey) && tq.match(e.value)
	})
	if len(found) > tq.top {
		next := found[tq.top]
		w.Header().Set("x-ms-continuation-NextPartitionKey", encodeContinuation(next.PartitionKey))
		w.Header().Set("x-ms-continuation-NextRowKey", encodeContinuation(next.RowKey))
		found = found[:tq.top]
	}
	level := metadataLevel(r.Header.Get("Accept"))
	items := make([]any, len(found))
	for i, e := range found {
		items[i] = entityJSON(e, level, tq.sel)
	}
	writeJSON(w, 200, map[string]any{"value": items})
	return ""
}

// queryTables answers Query Tables, which takes the same options over one
// property, TableName.
func (h *Handler) queryTables(w http.ResponseWriter, r *http.Request, a *Account) string {
	q := r.URL.Query()
	tq, err := parseTableQuery(q)
	var from string
	if err == nil {
		from, err = decodeContinuation(q, "NextTableName")
	}
	if err != nil {
		return refuseTableQuery(w, err)
	}
	items := []any{}
	for _, t := range a.Tables() {
		props := func(name string) (tvalue, bool) {
			return tvalue{kind: 's', s: t.Name}, name == "TableName"
		}
		if t.Name < from || !tq.match(props) {
			continue
		}
		if len(items) == tq.top {
			w.Header().Set("x-ms-continuation-NextTableName", encodeContinuation(t.Name))
			break
		}
		items = append(items, map[string]any{"TableName": t.Name})
	}
	writeJSON(w, 200, map[string]any{"value": items})
	return ""
}

// refuseTableQuery is 400 InvalidInput, the code azure-data-tables maps for a
// bad query.
func refuseTableQuery(w http.ResponseWriter, err error) string {
	WriteError(w, 400, "InvalidInput", "One of the request inputs is not valid: "+err.Error()+".")
	return "table: refused query: " + err.Error()
}

// parseEntityPath splits "{table}(PartitionKey='p',RowKey='r')" or "{table}()".
// A quote inside a key is doubled, and a key may hold a comma or a bracket.
func parseEntityPath(p string) (table, pk, rk string) {
	table, rest, _ := strings.Cut(p, "(")
	for rest != "" {
		name, after, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		var v string
		if strings.HasPrefix(after, "'") {
			text, tail, err := lexQuoted(after)
			if err != nil {
				break
			}
			v, rest = text, tail
		} else {
			end := strings.IndexAny(after, ",)")
			if end < 0 {
				end = len(after)
			}
			v, rest = strings.TrimSpace(after[:end]), after[end:]
		}
		switch strings.Trim(name, ", ") {
		case "PartitionKey":
			pk = v
		case "RowKey":
			rk = v
		}
	}
	return table, pk, rk
}

// namesEntity reports whether a path addresses ONE entity. Asked of the path
// and not of the keys, because either key may be empty: reading the keys
// answered a lookup of RowKey=” with the whole table.
func namesEntity(p string) bool {
	_, keys, _ := strings.Cut(p, "(")
	return strings.Contains(keys, "PartitionKey=") && strings.Contains(keys, "RowKey=")
}
