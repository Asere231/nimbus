package gcp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// Listing Compute's operations.
//
// Measured with gcloud 592.0.0 on 2026-12-11: all four list paths answered
// 404 "Nimbus does not implement the Compute collection "operations" yet",
// and `gcloud compute operations list` printed "WARNING: Some requests did
// not succeed" and "Listed 0 items" with exit 0. gcloud reads
// `aggregated/operations?maxResults=500` by default, the zone, region and
// global paths for --zones, --regions and --global, and sends a --filter
// to the server in the regex form (`operationType eq ".*\binsert\b.*"`).
// The shapes below are from Google's reference pages and the Compute
// discovery document, read the same day.

const opsBase = "/compute/v1/projects/nimbus-local/"

// threeScopes records one operation in each kind of scope, a millisecond
// apart so their names and insert times differ.
func threeScopes(t *testing.T, s *Server) (zone, region, global *operation) {
	t.Helper()
	zone = s.newOperation("zones/us-central1-a", "insert", s.computeLink("zones/us-central1-a", "instances", "vm1"))
	time.Sleep(2 * time.Millisecond)
	region = s.newOperation("regions/us-central1", "insert", s.regionLink("us-central1", "subnetworks", "sub1"))
	time.Sleep(2 * time.Millisecond)
	global = s.newOperation("global", "delete", s.globalLink("networks", "net1"))
	return zone, region, global
}

type opList struct {
	Kind          string            `json:"kind"`
	ID            string            `json:"id"`
	Items         []json.RawMessage `json:"items"`
	NextPageToken string            `json:"nextPageToken"`
	SelfLink      string            `json:"selfLink"`
}

func listOps(t *testing.T, s *Server, path string) opList {
	t.Helper()
	rec, _ := call(t, s, http.MethodGet, opsBase+path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	var l opList
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func names(t *testing.T, items []json.RawMessage) []string {
	t.Helper()
	var out []string
	for _, it := range items {
		var op struct{ Name string }
		if err := json.Unmarshal(it, &op); err != nil {
			t.Fatal(err)
		}
		out = append(out, op.Name)
	}
	return out
}

// Each scope lists its own operations and no other. Zone, region and global
// are parallel scopes, and aggregated exists to span them -- Google's
// global list reads "within the specified project", which is ambiguous on
// its own; the path structure is not (Bryan's reading, 2026-12-11). An
// entry is byte-for-byte what a GET of that operation answers.
func TestEachScopeListsOnlyItsOwnOperations(t *testing.T) {
	s := newTestServer(t)
	zone, region, global := threeScopes(t, s)
	for path, want := range map[string]*operation{
		"zones/us-central1-a/operations": zone,
		"regions/us-central1/operations": region,
		"global/operations":              global,
	} {
		l := listOps(t, s, path)
		if l.Kind != "compute#operationList" {
			t.Errorf("%s: kind %q, want compute#operationList (the discovery document's)", path, l.Kind)
		}
		if got := names(t, l.Items); len(got) != 1 || got[0] != want.Name {
			t.Errorf("%s listed %v, want only %s", path, got, want.Name)
			continue
		}
		single, _ := call(t, s, http.MethodGet, strings.TrimPrefix(want.SelfLink, base), "")
		if strings.TrimSpace(single.Body.String()) != string(l.Items[0]) {
			t.Errorf("%s: list entry differs from the single read:\n list %s\n get  %s", path, l.Items[0], single.Body)
		}
	}
	// A scope with nothing in it is empty, not a 404.
	if l := listOps(t, s, "zones/us-central1-b/operations"); len(l.Items) != 0 {
		t.Errorf("an empty zone listed %d", len(l.Items))
	}
}

// The aggregated list is keyed by scope and holds every operation.
// Real Compute lists every visible scope, with a NO_RESULTS_ON_PAGE warning
// for the empty ones; Nimbus lists only scopes that have operations, and a
// single warning when none do, as its other aggregated lists already do --
// a stated divergence (Bryan's choice, 2026-12-11).
func TestTheAggregatedListSpansEveryScope(t *testing.T) {
	s := newTestServer(t)

	rec, _ := call(t, s, http.MethodGet, opsBase+"aggregated/operations", "")
	var empty struct {
		Kind  string                    `json:"kind"`
		Items map[string]map[string]any `json:"items"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &empty) != nil {
		t.Fatalf("empty aggregated list: %d %s", rec.Code, rec.Body)
	}
	if empty.Kind != "compute#operationAggregatedList" {
		t.Errorf("kind %q", empty.Kind)
	}
	if len(empty.Items) != 1 {
		t.Errorf("an empty aggregated list has %d scopes, want one warning: %s", len(empty.Items), rec.Body)
	}
	for _, v := range empty.Items {
		if _, ok := v["warning"]; !ok || v["operations"] != nil {
			t.Errorf("an empty aggregated list's scope is %v, want only a warning", v)
		}
	}

	zone, region, global := threeScopes(t, s)
	rec, _ = call(t, s, http.MethodGet, opsBase+"aggregated/operations", "")
	var doc struct {
		Items map[string]struct {
			Operations []json.RawMessage `json:"operations"`
			Warning    any               `json:"warning"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"zones/us-central1-a": zone.Name, "regions/us-central1": region.Name, "global": global.Name}
	if len(doc.Items) != len(want) {
		t.Errorf("scopes %v, want exactly %v", keys(doc.Items), want)
	}
	for scope, name := range want {
		got := names(t, doc.Items[scope].Operations)
		if len(got) != 1 || got[0] != name {
			t.Errorf("scope %s holds %v, want [%s]", scope, got, name)
		}
	}
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Google documents results "in alphanumerical order based on the resource
// name", and its operation names begin with the epoch milliseconds
// (`operation-1458856416788-52ed27a803e22-1c3bd86a-9e95017b`, from the
// api-requests-responses how-to page), so name order is time order. A
// random name would make the documented order random. `orderBy=
// creationTimestamp desc` is the other documented order, newest first;
// anything else is refused by name.
func TestOperationsAreNamedByTimeAndListedInNameOrder(t *testing.T) {
	s := newTestServer(t)
	zone, region, global := threeScopes(t, s)
	shape := regexp.MustCompile(`^operation-\d{13}-[0-9a-f]{13}-[0-9a-f]{8}-[0-9a-f]{8}$`)
	for _, op := range []*operation{zone, region, global} {
		if !shape.MatchString(op.Name) {
			t.Errorf("operation name %q is not operation-<epoch ms>-<hex>-<hex>-<hex>", op.Name)
		}
	}

	// Order is asserted on one scope holding several operations.
	// Names are ordered by their millisecond; two in one millisecond fall
	// back on their random part, so the test keeps them apart.
	time.Sleep(2 * time.Millisecond)
	var made []string
	for i := 0; i < 3; i++ {
		made = append(made, s.newOperation("global", "insert", s.globalLink("networks", "n")).Name)
		time.Sleep(2 * time.Millisecond)
	}
	got := names(t, listOps(t, s, "global/operations").Items)
	want := append([]string{global.Name}, made...)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("default order %v, want name order %v", got, want)
	}
	if want[0] != global.Name {
		t.Errorf("name order is not time order: the oldest, %s, is not first in %v", global.Name, want)
	}
	desc := names(t, listOps(t, s, "global/operations?orderBy="+url.QueryEscape("creationTimestamp desc")).Items)
	for i := range want {
		if desc[i] != want[len(want)-1-i] {
			t.Errorf("creationTimestamp desc gave %v, want newest first %v", desc, want)
			break
		}
	}
	if l := names(t, listOps(t, s, "global/operations?orderBy=name").Items); strings.Join(l, ",") != strings.Join(want, ",") {
		t.Errorf("orderBy=name gave %v", l)
	}
	rec, _ := call(t, s, http.MethodGet, opsBase+"global/operations?orderBy="+url.QueryEscape("insertTime asc"), "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "insertTime asc") {
		t.Errorf("an unsupported orderBy answered %d %s, want 400 naming it", rec.Code, rec.Body)
	}
}

// Paging walks every operation once: maxResults per page (0 to 500,
// default 500, Google's documented range), nextPageToken while more
// remain and none on the last page. A maxResults outside the range and a
// token that cannot be read are refused rather than guessed at.
func TestPagingWalksWithoutRepeatsOrGaps(t *testing.T) {
	s := newTestServer(t)
	var want []string
	for i := 0; i < 5; i++ {
		want = append(want, s.newOperation("global", "insert", s.globalLink("networks", "n")).Name)
	}
	sort.Strings(want)

	for _, path := range []string{"global/operations", "aggregated/operations"} {
		var seen []string
		token, pages := "", 0
		for {
			q := "?maxResults=2"
			if token != "" {
				q += "&pageToken=" + url.QueryEscape(token)
			}
			rec, _ := call(t, s, http.MethodGet, opsBase+path+q, "")
			if rec.Code != 200 {
				t.Fatalf("%s%s: %d %s", path, q, rec.Code, rec.Body)
			}
			var l opList
			_ = json.Unmarshal(rec.Body.Bytes(), &l)
			var page []string
			if strings.HasPrefix(path, "aggregated") {
				var doc struct {
					Items map[string]struct{ Operations []json.RawMessage } `json:"items"`
				}
				_ = json.Unmarshal(rec.Body.Bytes(), &doc)
				page = names(t, doc.Items["global"].Operations)
			} else {
				page = names(t, l.Items)
			}
			if len(page) > 2 {
				t.Errorf("%s: a page of maxResults=2 held %d", path, len(page))
			}
			seen = append(seen, page...)
			pages++
			if l.NextPageToken == "" {
				break
			}
			if pages > 5 {
				t.Fatalf("%s: paging did not end", path)
			}
			token = l.NextPageToken
		}
		if strings.Join(seen, ",") != strings.Join(want, ",") || pages != 3 {
			t.Errorf("%s: %d pages gave %v, want 3 pages of %v", path, pages, seen, want)
		}
	}

	if l := listOps(t, s, "global/operations"); len(l.Items) != 5 || l.NextPageToken != "" {
		t.Errorf("the default page held %d with token %q, want all 5 and no token", len(l.Items), l.NextPageToken)
	}
	for _, q := range []string{"maxResults=501", "maxResults=-1", "maxResults=many", "pageToken=garbage", "pageToken=" + url.QueryEscape(listPageToken(99))} {
		rec, _ := call(t, s, http.MethodGet, opsBase+"global/operations?"+q, "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("?%s answered %d, want 400: %s", q, rec.Code, rec.Body)
		}
	}
}

// gcloud sends --filter to the server and does NOT check the rows that
// come back (measured 2026-12-11 against networks, whose list ignores
// filter: `--filter=name=net1` printed net1 and net2). So a filter must be
// honoured or refused, never ignored. Both of Google's forms are taken:
// the regex form gcloud sends (`field eq|ne literal`, the literal an RE2
// match on the WHOLE field, one expression or several in brackets) and
// AIP-160's `=` and `!=`. The filter is the one every Compute list uses
// (compute_list.go), so compute_list_test.go covers the fields it reads. Anything else is a 400
// naming what was not understood (Bryan's choice, 2026-12-11).
func TestAFilterNarrowsOrIsRefused(t *testing.T) {
	s := newTestServer(t)
	zone, region, global := threeScopes(t, s) // insert, insert, delete

	match := func(filter string) []string {
		t.Helper()
		rec, _ := call(t, s, http.MethodGet, opsBase+"aggregated/operations?filter="+url.QueryEscape(filter), "")
		if rec.Code != 200 {
			t.Fatalf("filter %q: %d %s", filter, rec.Code, rec.Body)
		}
		var doc struct {
			Items map[string]struct{ Operations []json.RawMessage } `json:"items"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &doc)
		var got []string
		for _, k := range keys(doc.Items) {
			got = append(got, names(t, doc.Items[k].Operations)...)
		}
		sort.Strings(got)
		return got
	}
	sorted := func(ops ...*operation) []string {
		var out []string
		for _, op := range ops {
			out = append(out, op.Name)
		}
		sort.Strings(out)
		return out
	}
	for filter, want := range map[string][]string{
		`operationType eq ".*\binsert\b.*"`: sorted(zone, region), // what gcloud sends
		// What gcloud 592.0.0 sends for --filter="operationType=insert AND
		// targetLink~instances": brackets side by side, and a bracket INSIDE
		// a quoted regex, which must not close the expression.
		`(operationType eq ".*\binsert\b.*")(targetLink eq ".*(instances).*")`: sorted(zone),
		// Three clauses: gcloud nests the brackets. Refused as "nested"
		// until 2026-12-11, so gcloud printed "Listed 0 items" and a warning.
		`(operationType eq ".*\binsert\b.*")((status eq DONE)(targetLink eq ".*(vm1).*"))`: sorted(zone),
		`((operationType eq insert))`:                             sorted(zone, region),
		`error.code = 3`:                                          nil, // a field no operation here has
		`progress = 100`:                                          sorted(zone, region, global),
		`operationType eq insert`:                                 sorted(zone, region),
		`operationType eq 'del.*'`:                                sorted(global),
		`operationType eq ins`:                                    nil, // the whole field must match
		`operationType ne insert`:                                 sorted(global),
		`(operationType eq insert) (targetLink ne .*subnet.*)`:    sorted(zone),
		`operationType = insert`:                                  sorted(zone, region),
		`operationType != "insert"`:                               sorted(global),
		`(operationType = insert) AND (status = DONE)`:            sorted(zone, region),
		`(operationType = insert) (name = "` + region.Name + `")`: sorted(region),
	} {
		if got := match(filter); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("filter %q matched %v, want %v", filter, got, want)
		}
	}
	// A filter narrows a scoped list as well as the aggregated one.
	if got := names(t, listOps(t, s, "regions/us-central1/operations?filter="+url.QueryEscape("operationType eq delete")).Items); len(got) != 0 {
		t.Errorf("a regional list ignored its filter: %v", got)
	}

	for filter, named := range map[string]string{
		`progress > 50`: ">",
		`(operationType = insert) OR (status = DONE)`: "OR",
		`(operationType eq insert) (status = DONE)`:   "mixed",
		`operationType = ins*`:                        "*",
		`operationType`:                               "operationType",
		`(operationType eq insert`:                    "(",
	} {
		rec, doc := call(t, s, http.MethodGet, opsBase+"aggregated/operations?filter="+url.QueryEscape(filter), "")
		msg, _ := doc["error"].(map[string]any)["message"].(string)
		if rec.Code != http.StatusBadRequest || !strings.Contains(msg, named) {
			t.Errorf("filter %q answered %d %s, want 400 naming %q", filter, rec.Code, rec.Body, named)
		}
	}
}
