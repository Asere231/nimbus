package gcp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"
)

// Every Compute list honours filter, maxResults, pageToken and orderBy.
//
// Measured with gcloud 592.0.0 on 2026-12-11, before: every list ignored
// all four. `gcloud compute networks list --filter=name=net1` sent `name eq
// ".*\bnet1\b.*"` and printed net1 AND net2; `zones list
// --filter=region:us-east1` printed all 18 zones; and Terraform's
// google_compute_subnetworks data source with `filter = "name eq sub-a"`
// (google 6.50.0) returned sub-a and sub-b. The filter strings below marked
// "gcloud" are the ones it sent, verbatim.

const computeBase = "/compute/v1/projects/nimbus-local/"

// aFilteredProject holds at least two of everything that can be listed,
// created out of name order on purpose.
func aFilteredProject(t *testing.T) *Server {
	t.Helper()
	s := newTestServer(t)
	link := func(n string) string { return base + computeBase + "global/networks/" + n }
	for _, c := range []struct{ path, body string }{
		{"global/networks", `{"name":"net2","autoCreateSubnetworks":false,"routingConfig":{"routingMode":"GLOBAL"}}`},
		{"global/networks", `{"name":"net1","autoCreateSubnetworks":false,"description":"say \"hi\" (now)"}`},
		{"global/networks", `{"name":"aaa","autoCreateSubnetworks":true}`},
		{"regions/us-central1/subnetworks", `{"name":"sub-b","ipCidrRange":"10.0.2.0/24","network":"` + link("net2") + `"}`},
		{"regions/us-central1/subnetworks", `{"name":"sub-a","ipCidrRange":"10.0.1.0/24","network":"` + link("net1") + `"}`},
		{"regions/us-east1/subnetworks", `{"name":"sub-e","ipCidrRange":"10.0.3.0/24","network":"` + link("net1") + `"}`},
		{"global/firewalls", `{"name":"fw-out","priority":1000000,"direction":"EGRESS","network":"` + link("net2") + `","allowed":[{"IPProtocol":"udp"}]}`},
		{"global/firewalls", `{"name":"fw-in","priority":500,"network":"` + link("net1") + `","sourceRanges":["10.0.0.0/8","0.0.0.0/0"],"targetTags":["web"],"allowed":[{"IPProtocol":"icmp"},{"IPProtocol":"tcp","ports":["22"]}]}`},
		{"global/routes", `{"name":"rt-b","destRange":"0.0.0.0/0","network":"` + link("net2") + `"}`},
		{"global/routes", `{"name":"rt-a","destRange":"0.0.0.0/0","network":"` + link("net1") + `"}`},
		{"regions/us-central1/routers", `{"name":"r-b","network":"` + link("net2") + `"}`},
		{"regions/us-central1/routers", `{"name":"r-a","network":"` + link("net1") + `"}`},
		{"zones/us-central1-a/instances", `{"name":"vm-b","machineType":"zones/us-central1-a/machineTypes/e2-small","labels":{"env":"dev","my-team":"core"}}`},
		{"zones/us-central1-a/instances", `{"name":"vm-a","machineType":"zones/us-central1-a/machineTypes/e2-micro","labels":{"env":"prod"},"scheduling":{"automaticRestart":false}}`},
		{"zones/us-central1-b/instances", `{"name":"vm-c","machineType":"zones/us-central1-b/machineTypes/e2-micro"}`},
	} {
		rec, _ := call(t, s, http.MethodPost, computeBase+c.path, c.body)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s: %d %s", c.path, rec.Code, rec.Body)
		}
	}
	return s
}

// listed answers the names a list returned, in order for a scoped list and
// scope by scope for an aggregated one, with the page token.
func listed(t *testing.T, s *Server, path string, q url.Values) ([]string, string) {
	t.Helper()
	rec, _ := call(t, s, http.MethodGet, computeBase+path+"?"+q.Encode(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s?%s: %d %s", path, q.Encode(), rec.Code, rec.Body)
	}
	var doc struct {
		Items         json.RawMessage `json:"items"`
		NextPageToken string          `json:"nextPageToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(path, "aggregated/") {
		var items []json.RawMessage
		if err := json.Unmarshal(doc.Items, &items); err != nil || items == nil {
			t.Fatalf("%s: items is %s, want an array", path, doc.Items)
		}
		return names(t, items), doc.NextPageToken
	}
	var scopes map[string]map[string]json.RawMessage
	if err := json.Unmarshal(doc.Items, &scopes); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, scope := range keys(scopes) {
		raw, ok := scopes[scope][strings.TrimPrefix(path, "aggregated/")]
		if !ok {
			continue
		}
		var items []json.RawMessage
		_ = json.Unmarshal(raw, &items)
		out = append(out, names(t, items)...)
	}
	return out, doc.NextPageToken
}

func filtered(f string) url.Values { return url.Values{"filter": {f}} }

// One narrow filter per list path, so a path that stops consulting the
// shared helper fails here by name.
func TestEveryComputeListHonoursAFilter(t *testing.T) {
	s := aFilteredProject(t)
	for _, c := range []struct{ path, filter, want string }{
		{"global/networks", `name eq ".*\bnet1\b.*"`, "net1"},         // gcloud
		{"global/firewalls", `direction eq EGRESS`, "fw-out"},         // gcloud
		{"global/routes", `network eq ".*\bnet1\b.*"`, "rt-a"},        // gcloud
		{"regions/us-central1/subnetworks", `name eq sub-a`, "sub-a"}, // Terraform
		{"regions/us-central1/routers", `name eq ".*\br\-a\b.*"`, "r-a"},
		{"zones/us-central1-a/instances", `name eq ".*\bvm\-b\b.*"`, "vm-b"},
		{"regions", `name eq ".*\bus\-east1\b.*"`, "us-east1"},                             // gcloud
		{"zones", `region eq ".*\bus\-east1\b.*"`, strings.Join(zonesIn("us-east1"), ",")}, // gcloud
		{"aggregated/subnetworks", `name eq sub-e`, "sub-e"},
		{"aggregated/routers", `name eq r-b`, "r-b"},
		{"aggregated/instances", `name eq vm-c`, "vm-c"},
	} {
		if got, _ := listed(t, s, c.path, filtered(c.filter)); strings.Join(got, ",") != c.want {
			t.Errorf("%s?filter=%s listed %v, want %s", c.path, c.filter, got, c.want)
		}
		if got, _ := listed(t, s, c.path, filtered("name eq nosuch")); len(got) != 0 {
			t.Errorf("%s listed %v for a filter nothing matches", c.path, got)
		}
		// A refusal has to reach every path too.
		rec, _ := call(t, s, http.MethodGet, computeBase+c.path+"?"+filtered("name > a").Encode(), "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "'filter'") {
			t.Errorf("%s answered an unsupported filter %d %s, want 400", c.path, rec.Code, rec.Body)
		}
	}
}

// What a filter can read. gcloud sends nested fields, numbers, booleans and
// list fields in ordinary use, so refusing any of them would be a broken
// command rather than honesty. A list matches when ANY element does:
// Nimbus's choice, since gcloud's own source (filter_rewrite.py) notes that
// real Compute does not filter some lists while it pushes `sourceRanges`
// and `allowed.IPProtocol` anyway. An absent field reads as empty.
func TestAFilterReadsNestedListAndTypedFields(t *testing.T) {
	s := aFilteredProject(t)
	for _, c := range []struct{ path, filter, want string }{
		// gcloud, verbatim.
		{"global/networks", `routingConfig.routingMode eq REGIONAL`, "aaa,net1"},
		{"global/networks", `autoCreateSubnetworks eq false`, "net1,net2"},
		{"global/networks", `name ne ".*\bnet1\b.*"`, "aaa,net2"},
		{"global/networks", `name eq ".*(^net1$).*"`, "net1"},
		{"global/networks", `description eq ".*\b.*"`, "net1"},
		{"global/networks", `nosuchfield eq ".*\bx\b.*"`, ""},
		{"global/networks", `description eq ".*\bsay\ \"hi\".*"`, "net1"},
		{"global/firewalls", `priority eq 500`, "fw-in"},
		{"global/firewalls", `sourceRanges eq ".*\b0\.0\.0\.0/0\b.*"`, "fw-in"},
		{"global/firewalls", `targetTags eq ".*\bweb\b.*"`, "fw-in"},
		{"global/firewalls", `allowed.IPProtocol eq ".*\btcp\b.*"`, "fw-in"},
		{"global/firewalls", `name eq ".*(fw-(in|out)).*"`, "fw-in,fw-out"},
		{"global/networks", `(name eq ".*\bnet1\b.*")(autoCreateSubnetworks eq false)`, "net1"},
		{"global/networks", `(name eq ".*\bnet1\b.*")((autoCreateSubnetworks eq false)(routingConfig.routingMode eq REGIONAL))`, "net1"},
		{"global/networks", `(name eq ".*(net).*")((name eq ".*(1).*")(name eq ".*(n).*"))`, "net1"},
		{"global/networks", `(name eq ".*\bnet1\b.*")((autoCreateSubnetworks eq false)(routingConfig.routingMode eq GLOBAL))`, ""},
		// Brackets and an escaped quote inside a quoted literal close nothing.
		{"global/networks", `(description eq ".*\"hi\" \(now\).*")(name eq net1)`, "net1"},
		{"global/networks", `(description eq ".*\(now.*")(name eq net1)`, "net1"},
		// ne on a list: no element matches.
		{"global/firewalls", `allowed.IPProtocol ne tcp`, "fw-out"},
		// An absent field is empty: it equals nothing named, differs from
		// everything.
		{"global/networks", `description ne say.*`, "aaa,net2"},
		{"global/networks", `routingConfig.nosuch.deeper = x`, ""},
		{"global/networks", `name.nosuch = net1`, ""},
		// AIP-160.
		{"global/firewalls", `priority = 500`, "fw-in"},
		{"global/firewalls", `priority = 1000000`, "fw-out"}, // not 1e+06
		{"global/firewalls", `sourceRanges = "10.0.0.0/8"`, "fw-in"},
		{"global/firewalls", `allowed.IPProtocol != tcp`, "fw-out"},
		{"aggregated/instances", `labels.env = prod`, "vm-a"},
		{"aggregated/instances", `labels.my-team = core`, "vm-b"},
		{"aggregated/instances", `labels.env:*`, "vm-a,vm-b"},
		{"aggregated/instances", `(labels.env:*) AND (labels.env != prod)`, "vm-b"},
		{"aggregated/instances", `scheduling.automaticRestart = false`, "vm-a"},
		{"global/networks", `description = "say \"hi\" (now)"`, "net1"},
	} {
		if got, _ := listed(t, s, c.path, filtered(c.filter)); strings.Join(got, ",") != c.want {
			t.Errorf("%s?filter=%s listed %v, want %q", c.path, c.filter, got, c.want)
		}
	}
}

// What is not read is refused by name: gcloud does not check the rows it
// gets back, so a filter quietly misread prints the wrong ones.
func TestAnUnsupportedFilterIsRefusedByName(t *testing.T) {
	s := aFilteredProject(t)
	for filter, named := range map[string]string{
		`priority > 50`:                    `">"`,
		`priority <= 50`:                   `"<="`,
		`name:net`:                         `":"`,
		`(name = net1) OR (name = net2)`:   "OR",
		`((name = net1) OR (name = net2))`: "OR",
		`(name eq net1)(name = net1)`:      "mixed",
		`(name eq net1)((name = net1))`:    "mixed",
		`name = net*`:                      `"*"`,
		`name`:                             `"name"`,
		`(name eq net1`:                    "unbalanced",
		`(name eq net1))`:                  "bracketed",
		`()`:                               "expression",
		`name eq "net(1"`:                  "RE2",
		`name eq "a)|(b"`:                  "RE2",
		`name eq`:                          "name eq",
		// Two clauses with no brackets would otherwise be read as one
		// clause with a long value, matching nothing and saying nothing.
		`name eq net1 AND name eq net1`:     "bracket",
		`name eq "net1" AND name eq "net1"`: "bracket",
		`name = net1 AND name = net1`:       "bracket",
	} {
		rec, doc := call(t, s, http.MethodGet, computeBase+"global/networks?"+filtered(filter).Encode(), "")
		e, _ := doc["error"].(map[string]any)
		msg, _ := e["message"].(string)
		if rec.Code != http.StatusBadRequest || !strings.Contains(msg, named) {
			t.Errorf("filter %s answered %d %s, want 400 naming %s", filter, rec.Code, rec.Body, named)
		}
	}
}

// "By default, results are returned in alphanumerical order based on the
// resource name" (Compute discovery document, read 2026-12-11). Nimbus
// sorted by the raw JSON body until then: networks made in the order net1,
// net2, aaa, auto9 listed in that order. `name asc` is the same order
// spelled out, and `creationTimestamp desc` the only other one.
func TestComputeListsAreInNameOrder(t *testing.T) {
	s := aFilteredProject(t)
	allRegions := append([]string{}, regions...)
	sort.Strings(allRegions)
	for path, want := range map[string]string{
		"global/networks":                 "aaa,net1,net2",
		"global/firewalls":                "fw-in,fw-out",
		"global/routes":                   "rt-a,rt-b",
		"regions/us-central1/subnetworks": "sub-a,sub-b",
		"regions/us-central1/routers":     "r-a,r-b",
		"zones/us-central1-a/instances":   "vm-a,vm-b",
		"aggregated/subnetworks":          "sub-a,sub-b,sub-e",
		"aggregated/instances":            "vm-a,vm-b,vm-c",
		"regions":                         strings.Join(allRegions, ","),
	} {
		for _, order := range []string{"", "name", "name asc"} {
			if got, _ := listed(t, s, path, url.Values{"orderBy": {order}}); strings.Join(got, ",") != want {
				t.Errorf("%s orderBy=%q listed %v, want %s", path, order, got, want)
			}
		}
		for _, order := range []string{"name desc", "creationTimestamp", "priority"} {
			rec, _ := call(t, s, http.MethodGet, computeBase+path+"?"+url.Values{"orderBy": {order}}.Encode(), "")
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), order) {
				t.Errorf("%s orderBy=%q answered %d, want 400 naming it", path, order, rec.Code)
			}
		}
	}
}

// Newest first reads the resource's own creationTimestamp.
func TestNewestFirstReadsTheCreationTimestamp(t *testing.T) {
	s := aFilteredProject(t)
	for name, at := range map[string]string{"net1": "2026-01-03", "aaa": "2026-01-02", "net2": "2026-01-01"} {
		err := s.store.Update(s.globalLink("networks", name), func(body map[string]any) error {
			body["creationTimestamp"] = at + "T00:00:00.000Z"
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := listed(t, s, "global/networks", url.Values{"orderBy": {"creationTimestamp desc"}}); strings.Join(got, ",") != "net1,aaa,net2" {
		t.Errorf("creationTimestamp desc listed %v, want net1,aaa,net2", got)
	}
}

// "For non-aggregated list requests, filter and orderBy cannot be combined
// in the same request" (discovery document). An EMPTY filter is no filter:
// Terraform's zones and regions data sources send `filter=` every time.
func TestFilterAndOrderByCombineOnlyWhenAggregated(t *testing.T) {
	s := aFilteredProject(t)
	s.newOperation("global", "insert", s.globalLink("networks", "x"))
	both := url.Values{"filter": {"name ne nosuch"}, "orderBy": {"name"}}
	for _, path := range []string{"global/networks", "zones/us-central1-a/instances", "zones", "global/operations"} {
		rec, _ := call(t, s, http.MethodGet, computeBase+path+"?"+both.Encode(), "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "orderBy") {
			t.Errorf("%s took filter and orderBy together: %d", path, rec.Code)
		}
	}
	for _, path := range []string{"aggregated/subnetworks", "aggregated/instances", "aggregated/operations"} {
		if got, _ := listed(t, s, path, both); len(got) == 0 {
			t.Errorf("%s with filter and orderBy listed nothing", path)
		}
	}
	if got, _ := listed(t, s, "global/networks", url.Values{"filter": {""}, "orderBy": {"name"}}); len(got) != 3 {
		t.Errorf("an empty filter listed %v, want all three", got)
	}
}

// Every list pages: a walk gives each row once, in order, with the filter
// applied BEFORE the page is cut -- or a page would come back short, or
// empty with a token.
func TestEveryComputeListPages(t *testing.T) {
	s := aFilteredProject(t)
	for _, path := range []string{
		"global/networks", "global/firewalls", "global/routes",
		"regions/us-central1/subnetworks", "regions/us-central1/routers",
		"zones/us-central1-a/instances", "regions", "zones",
		"aggregated/subnetworks", "aggregated/routers", "aggregated/instances",
	} {
		for _, filter := range []string{"", `name ne "(aaa|fw-in|rt-a|sub-a|r-a|vm-a|us-.*)"`} {
			want, token := listed(t, s, path, filtered(filter))
			if token != "" || len(want) == 0 {
				t.Fatalf("%s: the default page held %v with token %q", path, want, token)
			}
			var seen []string
			q := url.Values{"maxResults": {"1"}, "filter": {filter}}
			for pages := 1; ; pages++ {
				page, next := listed(t, s, path, q)
				if len(page) != 1 {
					t.Fatalf("%s filter %q: page %d held %v, want one row", path, filter, pages, page)
				}
				seen = append(seen, page...)
				if next == "" {
					break
				}
				if pages > 40 {
					t.Fatalf("%s: paging did not end", path)
				}
				q.Set("pageToken", next)
			}
			if strings.Join(seen, ",") != strings.Join(want, ",") {
				t.Errorf("%s filter %q: paging gave %v, want %v", path, filter, seen, want)
			}
		}
		for _, bad := range []string{"maxResults=501", "maxResults=-1", "maxResults=x", "pageToken=garbage", "pageToken=" + listPageToken(99)} {
			rec, _ := call(t, s, http.MethodGet, computeBase+path+"?"+bad, "")
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s?%s answered %d, want 400", path, bad, rec.Code)
			}
		}
	}
	if got, _ := listed(t, s, "global/networks", url.Values{"maxResults": {"0"}}); len(got) != 3 {
		t.Errorf("maxResults=0 listed %v, want the default page", got)
	}
}

// An aggregated list whose filter matches nothing answers one warning, the
// shape an empty project already gets, and drops the scopes it emptied.
func TestAFilteredAggregatedListKeepsOnlyScopesWithRows(t *testing.T) {
	s := aFilteredProject(t)
	scopes := func(path, filter string) map[string]map[string]any {
		_, doc := call(t, s, http.MethodGet, computeBase+path+"?"+filtered(filter).Encode(), "")
		raw, _ := json.Marshal(doc["items"])
		var out map[string]map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	if got := scopes("aggregated/subnetworks", "name eq sub-e"); len(got) != 1 || got["regions/us-east1"]["subnetworks"] == nil {
		t.Errorf("a filter matching one region's subnetwork answered scopes %v", keys(got))
	}
	if got := scopes("aggregated/instances", "name eq vm-c"); len(got) != 1 || got["zones/us-central1-b"]["instances"] == nil {
		t.Errorf("a filter matching one zone's instance answered scopes %v", keys(got))
	}
	for path, scope := range map[string]string{
		"aggregated/subnetworks": "regions/us-central1", "aggregated/instances": "zones/us-central1-a",
	} {
		got := scopes(path, "name eq nosuch")
		if len(got) != 1 || got[scope]["warning"] == nil {
			t.Errorf("%s with nothing matching answered %v, want one warning on %s", path, got, scope)
		}
	}
}

// A list entry is what a GET of the resource answers. (An instance is left
// out because its state moves in the background between the two reads.)
func TestAListEntryIsTheSingleRead(t *testing.T) {
	s := aFilteredProject(t)
	for _, p := range []string{"global/networks/net1", "global/firewalls/fw-in", "regions/us-central1/subnetworks/sub-a"} {
		dir, name := p[:strings.LastIndex(p, "/")], lastSegment(p)
		single, _ := call(t, s, http.MethodGet, computeBase+p, "")
		_, doc := call(t, s, http.MethodGet, computeBase+dir+"?"+filtered("name eq "+name).Encode(), "")
		items, _ := doc["items"].([]any)
		if len(items) != 1 {
			t.Errorf("%s: %d entries", p, len(items))
			continue
		}
		var want any
		_ = json.Unmarshal(single.Body.Bytes(), &want)
		a, _ := json.Marshal(want)
		b, _ := json.Marshal(items[0])
		if string(a) != string(b) {
			t.Errorf("%s: list entry differs from the single read:\n list %s\n get  %s", p, b, a)
		}
	}
}

// An operation has no creationTimestamp here; insertTime is when it was
// made. Its name carries the same instant, so only moving insertTime away
// from the name shows which of the two is read.
func TestOperationsNewestFirstReadsTheInsertTime(t *testing.T) {
	s := newTestServer(t)
	for i := 0; i < 2; i++ {
		s.newOperation("global", "insert", s.globalLink("networks", "n"))
	}
	byName := names(t, listOps(t, s, "global/operations").Items)
	s.operations.mu.Lock()
	for _, op := range s.operations.byURL {
		if op.Name == byName[0] {
			op.InsertTime = "2099-01-01T00:00:00.000Z"
		}
	}
	s.operations.mu.Unlock()
	got := names(t, listOps(t, s, "global/operations?orderBy="+url.QueryEscape("creationTimestamp desc")).Items)
	if len(got) != 2 || got[0] != byName[0] {
		t.Errorf("newest first gave %v, want %s first", got, byName[0])
	}
}
