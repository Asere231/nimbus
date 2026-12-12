package gcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"

	"github.com/Asere231/nimbus/internal/core"
)

// Listing anything in Compute: the filter, the order and the paging, once,
// for every collection.
//
// Until 2026-12-11 only the operations lists read these parameters, and
// every other list ignored them. gcloud sends a --filter to the server and
// does NOT re-check the rows that come back from a global list, so
// `gcloud compute networks list --filter=name=net1` printed net1 and net2,
// and `zones list --filter=region:us-east1` printed all 18 zones (gcloud
// 592.0.0). Where gcloud splits a command by scope it filters for itself:
// an aggregated list is fetched with no filter at all, and one
// `--zones`/`--regions` list is sent the filter and re-checked. Terraform
// re-checks nothing: google_compute_subnetworks with a `filter` returned
// every subnetwork in the region (google 6.50.0).
//
// Google's rules, from the Compute discovery document read 2026-12-11,
// whose descriptions of these parameters are the same text on every list:
//
//   - `maxResults` is 0 to 500, default 500; `pageToken` is the previous
//     page's `nextPageToken`.
//   - Results are "in alphanumerical order based on the resource name", or
//     newest first with `orderBy="creationTimestamp desc"`. "Only sorting
//     by `name` (or `name asc`) and `creationTimestamp desc` is supported."
//   - In an aggregated list, `orderBy` "sorts resources within each
//     individual location".
//   - "For non-aggregated list requests, `filter` and `orderBy` cannot be
//     combined in the same request."
//
// The filter itself is compute_filter.go.

const (
	defaultListPage = 500
	maxListPage     = 500
)

// listRow is one resource on its way into a list.
type listRow struct {
	scope   string // zones/Z, regions/R or global; only aggregated reads it
	name    string
	created string // RFC 3339, all in UTC, so comparing text compares time
	body    json.RawMessage
}

func rowOf(res *core.Resource, scope string) listRow {
	var doc struct{ Name, CreationTimestamp string }
	_ = json.Unmarshal(res.Body, &doc)
	return listRow{scope: scope, name: doc.Name, created: doc.CreationTimestamp, body: res.Body}
}

// listPageToken is the opaque token for the page starting at offset. A
// client only ever hands back what it was given, so anything that does not
// decode to one is refused rather than read as "start again" -- which
// would repeat a page with nothing saying so.
const pageTokenPrefix = "nimbus-list:"

func listPageToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(pageTokenPrefix + strconv.Itoa(offset)))
}

func readListPageToken(token string) (int, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || !bytes.HasPrefix(raw, []byte(pageTokenPrefix)) {
		return 0, false
	}
	n, err := strconv.Atoi(string(raw[len(pageTokenPrefix):]))
	return n, err == nil && n >= 0
}

// pageOf filters, orders and cuts one page out of rows, answering the token
// for the next one. The filter runs before the page is cut, so a page is
// short only when it is the last.
func pageOf(q url.Values, rows []listRow, aggregated bool) (page []listRow, next string, err *apiError) {
	filter, order := q.Get("filter"), q.Get("orderBy")
	match, ferr := compileFilter(filter)
	if ferr != nil {
		return nil, "", badRequest("Invalid value for field 'filter': %v", ferr)
	}
	if filter != "" && order != "" && !aggregated {
		return nil, "", badRequest("Invalid value for field 'orderBy': %q. `filter` and `orderBy` cannot be combined in a non-aggregated list request.", order)
	}
	size := defaultListPage
	if v := q.Get("maxResults"); v != "" {
		n, aerr := strconv.Atoi(v)
		if aerr != nil || n < 0 || n > maxListPage {
			return nil, "", badRequest("Invalid value for field 'maxResults': %q. Must be in the range [0, %d].", v, maxListPage)
		}
		if n > 0 {
			size = n
		}
	}

	kept := []listRow{}
	for _, row := range rows {
		// UseNumber keeps a number as the text it was written in: a float64
		// would print 1000000 as 1e+06 and match nothing.
		dec := json.NewDecoder(bytes.NewReader(row.body))
		dec.UseNumber()
		var doc map[string]any
		_ = dec.Decode(&doc)
		if match(doc) {
			kept = append(kept, row)
		}
	}

	// An aggregated list is ordered across scopes, which orders it within
	// each one too. The sort is stable over rows that arrive in self-link
	// order, so one name in two regions still pages the same way twice.
	switch order {
	case "", "name", "name asc":
		sort.SliceStable(kept, func(i, j int) bool { return kept[i].name < kept[j].name })
	case "creationTimestamp desc":
		sort.SliceStable(kept, func(i, j int) bool {
			if kept[i].created != kept[j].created {
				return kept[i].created > kept[j].created
			}
			return kept[i].name > kept[j].name
		})
	default:
		return nil, "", badRequest("Invalid value for field 'orderBy': %q. Only `name` and `creationTimestamp desc` are supported.", order)
	}

	start := 0
	if token := q.Get("pageToken"); token != "" {
		n, ok := readListPageToken(token)
		if !ok || n > len(kept) {
			return nil, "", badRequest("Invalid value for field 'pageToken': %q.", token)
		}
		start = n
	}
	if end := start + size; end < len(kept) {
		return kept[start:end], listPageToken(end), nil
	}
	return kept[start:], "", nil
}

// answerList writes a scoped list: `items` an array, empty rather than
// absent when nothing is there.
func (s *Server) answerList(w http.ResponseWriter, r *http.Request, rows []listRow, kind, id, selfLink string) string {
	page, next, err := pageOf(r.URL.Query(), rows, false)
	if err != nil {
		writeError(w, err)
		return "compute list: " + err.Message
	}
	items := make([]json.RawMessage, 0, len(page))
	for _, row := range page {
		items = append(items, row.body)
	}
	doc := map[string]any{"kind": kind + "List", "id": id, "items": items, "selfLink": selfLink}
	if next != "" {
		doc["nextPageToken"] = next
	}
	writeJSON(w, http.StatusOK, doc)
	return ""
}

// answerAggregated writes an aggregated list: `items` a map from scope to
// that scope's rows. The filter applies inside every scope and the page is
// cut across all of them.
//
// Real Compute lists every visible scope, with a NO_RESULTS_ON_PAGE
// warning for each empty one. Nimbus lists only the scopes that hold
// something, and one warning, on emptyScope, when none do -- an empty
// `items` would make "none exist" and "not implemented" produce the same
// output. A stated divergence (Bryan's choice).
func (s *Server) answerAggregated(w http.ResponseWriter, r *http.Request, rows []listRow, kind, collection, emptyScope string) string {
	page, next, err := pageOf(r.URL.Query(), rows, true)
	if err != nil {
		writeError(w, err)
		return "compute aggregated list: " + err.Message
	}
	byScope := map[string][]json.RawMessage{}
	for _, row := range page {
		byScope[row.scope] = append(byScope[row.scope], row.body)
	}
	items := map[string]any{}
	for scope, list := range byScope {
		items[scope] = map[string]any{collection: list}
	}
	if len(items) == 0 {
		items[emptyScope] = map[string]any{"warning": map[string]any{
			"code":    "NO_RESULTS_ON_PAGE",
			"message": "There are no results for scope '" + emptyScope + "' on this page.",
		}}
	}
	project := "projects/" + s.cfg.ProjectID
	doc := map[string]any{
		"kind":     kind + "AggregatedList",
		"id":       project + "/aggregated/" + collection,
		"items":    items,
		"selfLink": s.base() + "/compute/v1/" + project + "/aggregated/" + collection,
	}
	if next != "" {
		doc["nextPageToken"] = next
	}
	writeJSON(w, http.StatusOK, doc)
	return ""
}
