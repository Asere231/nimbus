package gcp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Listing Compute's operations: zoneOperations.list,
// regionOperations.list, globalOperations.list and
// globalOperations.aggregatedList.
//
// Until 2026-12-11 all four answered 404 "Nimbus does not implement the
// Compute collection "operations" yet", while their permissions were
// already Google's -- so a caller allowed to list got nothing, and
// `gcloud compute operations list` printed "WARNING: Some requests did not
// succeed" and "Listed 0 items" with exit 0 (gcloud 592.0.0). The shapes
// here are from the reference pages and the Compute discovery document,
// read 2026-12-11:
//
//   - A scoped list is `compute#operationList` (the discovery document's
//     default; the reference page's prose says `compute#operations`, and
//     the schema is the one a client is generated from), with `items` and,
//     while more remain, `nextPageToken`.
//   - The aggregated list is `compute#operationAggregatedList`, with
//     `items` a map from scope (`zones/us-central1-a`, `regions/us-central1`,
//     `global`) to `{"operations": [...]}`.
//   - `maxResults` is 0 to 500, default 500; `pageToken` is the previous
//     page's `nextPageToken`.
//   - Results are "in alphanumerical order based on the resource name", or
//     newest first with `orderBy="creationTimestamp desc"`; "only sorting by
//     `name` or `creationTimestamp desc` is supported".
//
// Each scope lists only its own operations: zone, region and global are
// parallel scopes, and aggregated exists to span them. The global list's
// own description says "within the specified project", which on its own
// is ambiguous; the path structure is not (Bryan's reading, 2026-12-11).

const (
	defaultOpsPage = 500
	maxOpsPage     = 500
)

// list returns copies of every operation, oldest first.
func (o *operations) list() []operation {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]operation, 0, len(o.order))
	for _, link := range o.order {
		if op := o.byURL[link]; op != nil {
			out = append(out, *op)
		}
	}
	return out
}

// opScope is where an operation is listed: its zone, its region, or
// global. The fields hold full self links; the scope is the last segment.
func opScope(op operation) string {
	switch {
	case op.Zone != "":
		return "zones/" + lastSegment(op.Zone)
	case op.Region != "":
		return "regions/" + lastSegment(op.Region)
	}
	return "global"
}

// opsPageToken is the opaque token for the page starting at offset. A
// client only ever hands back what it was given, so anything that does not
// decode to one is refused rather than read as "start again" -- which
// would repeat a page with nothing saying so.
func opsPageToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("nimbus-ops:" + strconv.Itoa(offset)))
}

func readOpsPageToken(token string) (int, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || !strings.HasPrefix(string(raw), "nimbus-ops:") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(string(raw), "nimbus-ops:"))
	return n, err == nil && n >= 0
}

// listOperations answers a scoped list, or the aggregated one when scope
// is empty.
func (s *Server) listOperations(w http.ResponseWriter, r *http.Request, scope string) string {
	q := r.URL.Query()

	match, ferr := compileOpsFilter(q.Get("filter"))
	if ferr != nil {
		writeError(w, badRequest("Invalid value for field 'filter': %v", ferr))
		return "operations list: filter"
	}
	page := defaultOpsPage
	if v := q.Get("maxResults"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > maxOpsPage {
			writeError(w, badRequest("Invalid value for field 'maxResults': %q. Must be in the range [0, %d].", v, maxOpsPage))
			return "operations list: maxResults"
		}
		if n > 0 {
			page = n
		}
	}

	var ops []operation
	for _, op := range s.operations.list() {
		if scope != "" && opScope(op) != scope {
			continue
		}
		if match(op) {
			ops = append(ops, op)
		}
	}
	switch order := q.Get("orderBy"); order {
	case "", "name":
		sort.SliceStable(ops, func(i, j int) bool { return ops[i].Name < ops[j].Name })
	case "creationTimestamp desc":
		// Operation's own creationTimestamp is deprecated and Nimbus does
		// not send it; insertTime is when it was created.
		sort.SliceStable(ops, func(i, j int) bool {
			if ops[i].InsertTime != ops[j].InsertTime {
				return ops[i].InsertTime > ops[j].InsertTime
			}
			return ops[i].Name > ops[j].Name
		})
	default:
		writeError(w, badRequest("Invalid value for field 'orderBy': %q. Only `name` and `creationTimestamp desc` are supported.", order))
		return "operations list: orderBy"
	}

	start := 0
	if token := q.Get("pageToken"); token != "" {
		n, ok := readOpsPageToken(token)
		if !ok || n > len(ops) {
			writeError(w, badRequest("Invalid value for field 'pageToken': %q.", token))
			return "operations list: pageToken"
		}
		start = n
	}
	end := start + page
	next := ""
	if end < len(ops) {
		next = opsPageToken(end)
	} else {
		end = len(ops)
	}
	ops = ops[start:end]

	project := "projects/" + s.cfg.ProjectID
	if scope == "" {
		items := map[string]any{}
		byScope := map[string][]operation{}
		for _, op := range ops {
			byScope[opScope(op)] = append(byScope[opScope(op)], op)
		}
		for sc, list := range byScope {
			items[sc] = map[string]any{"operations": list}
		}
		// Real Compute lists every visible scope, with a NO_RESULTS_ON_PAGE
		// warning for each empty one. Nimbus lists only the scopes that
		// hold operations, and one warning when none do, as its other
		// aggregated lists already do -- so "none" and "not implemented"
		// still read differently. A stated divergence (Bryan's choice).
		if len(items) == 0 {
			items["global"] = map[string]any{"warning": map[string]any{
				"code":    "NO_RESULTS_ON_PAGE",
				"message": "There are no results for scope 'global' on this page.",
			}}
		}
		doc := map[string]any{
			"kind":     "compute#operationAggregatedList",
			"id":       project + "/aggregated/operations",
			"items":    items,
			"selfLink": s.base() + "/compute/v1/" + project + "/aggregated/operations",
		}
		if next != "" {
			doc["nextPageToken"] = next
		}
		writeJSON(w, http.StatusOK, doc)
		return ""
	}
	if ops == nil {
		ops = []operation{}
	}
	doc := map[string]any{
		"kind":     "compute#operationList",
		"id":       project + "/" + scope + "/operations",
		"items":    ops,
		"selfLink": s.base() + "/compute/v1/" + project + "/" + scope + "/operations",
	}
	if next != "" {
		doc["nextPageToken"] = next
	}
	writeJSON(w, http.StatusOK, doc)
	return ""
}

// compileOpsFilter reads a Compute `filter`.
//
// gcloud sends a --filter to the server and does NOT re-check the rows it
// gets back -- measured 2026-12-11: against networks, whose list ignores
// filter, `gcloud compute networks list --filter=name=net1` sent `name eq
// ".*\bnet1\b.*"` and printed net1 AND net2. So a filter here is honoured
// or refused, never ignored. Google's reference page gives two forms that
// "cannot be mixed in one request", and both are taken:
//
//   - the regular-expression form, which is what gcloud sends: `field eq
//     literal` or `field ne literal`, the literal unquoted, 'single' or
//     "double" quoted, "interpreted as a regular expression using Google
//     RE2 library syntax" that "must match the entire field", as one
//     unbracketed expression or several bracketed ones;
//   - AIP-160's `=` and `!=`, compared exactly, joined by whitespace or AND.
//
// Everything else is refused naming what was not understood: the other
// AIP-160 operators, OR, a nested field, a `*` wildcard, a value with a
// space in it outside quotes (which would otherwise swallow a following
// clause into the value) and unbalanced brackets (Bryan's choice,
// 2026-12-11).
func compileOpsFilter(filter string) (func(operation) bool, error) {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return func(operation) bool { return true }, nil
	}
	var exprs []string
	if strings.HasPrefix(filter, "(") {
		rest := filter
		for rest != "" {
			if !strings.HasPrefix(rest, "(") {
				return nil, fmt.Errorf("expected a bracketed expression at %q", rest)
			}
			end, nested := closingBracket(rest)
			if end < 0 {
				return nil, fmt.Errorf("unbalanced \"(\" in %q", rest)
			}
			if nested {
				return nil, fmt.Errorf("nested \"(\" in %q is not supported", rest[:end+1])
			}
			inner := rest[1:end]
			exprs = append(exprs, inner)
			rest = strings.TrimSpace(rest[end+1:])
			switch {
			case strings.HasPrefix(rest, "AND "), strings.HasPrefix(rest, "AND("):
				rest = strings.TrimSpace(rest[3:])
			case strings.HasPrefix(rest, "OR "), strings.HasPrefix(rest, "OR("):
				return nil, fmt.Errorf("OR is not supported by Nimbus; only AND (or brackets side by side)")
			}
		}
	} else {
		exprs = []string{filter}
	}

	var conds []func(operation) bool
	form := ""
	for _, e := range exprs {
		cond, f, err := compileOpsExpr(e)
		if err != nil {
			return nil, err
		}
		if form != "" && form != f {
			return nil, fmt.Errorf("regular-expression (eq, ne) and AIP-160 (=, !=) expressions cannot be mixed in one filter")
		}
		form = f
		conds = append(conds, cond)
	}
	return func(op operation) bool {
		for _, c := range conds {
			if !c(op) {
				return false
			}
		}
		return true
	}, nil
}

// closingBracket finds the ")" that closes the "(" at rest[0], skipping
// anything inside quotes: gcloud turns `targetLink~instances` into
// `(targetLink eq ".*(instances).*")`, whose regex carries brackets of its
// own (measured with gcloud 592.0.0), and the first ")" is not the end of
// the expression. nested reports a "(" outside quotes before the close.
func closingBracket(rest string) (end int, nested bool) {
	var quote byte
	for i := 1; i < len(rest); i++ {
		c := rest[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			nested = true
		case c == ')':
			return i, nested
		}
	}
	return -1, nested
}

var opsExpr = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_.]*)\s*(\beq\b|\bne\b|!=|<=|>=|=|<|>|:)\s*(.*?)\s*$`)

// compileOpsExpr reads one `field op value`, saying which form it is.
func compileOpsExpr(expr string) (func(operation) bool, string, error) {
	m := opsExpr.FindStringSubmatch(expr)
	if m == nil {
		return nil, "", fmt.Errorf("%q is not a `field operator value` expression", strings.TrimSpace(expr))
	}
	field, op, value := m[1], m[2], m[3]
	if strings.Contains(field, ".") {
		return nil, "", fmt.Errorf("the nested field %q is not supported by Nimbus", field)
	}
	quoted := len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0]
	if quoted {
		value = value[1 : len(value)-1]
	}
	if value == "" {
		return nil, "", fmt.Errorf("%q has no value", strings.TrimSpace(expr))
	}
	get := func(o operation) string { return opField(o, field) }
	switch op {
	case "eq", "ne":
		re, err := regexp.Compile("^(?:" + value + ")$")
		if err != nil {
			return nil, "", fmt.Errorf("%q is not an RE2 regular expression: %v", value, err)
		}
		want := op == "eq"
		return func(o operation) bool { return re.MatchString(get(o)) == want }, "regex", nil
	case "=", "!=":
		if strings.Contains(value, "*") {
			return nil, "", fmt.Errorf("the wildcard \"*\" in %q is not supported by Nimbus", value)
		}
		if !quoted && strings.ContainsAny(value, " \t") {
			return nil, "", fmt.Errorf("the value %q has a space outside quotes; bracket each expression", value)
		}
		want := op == "="
		return func(o operation) bool { return (get(o) == value) == want }, "aip", nil
	}
	return nil, "", fmt.Errorf("the operator %q is not supported by Nimbus; use eq, ne, = or !=", op)
}

// opField is an operation's top-level field as text, read through its JSON
// so the field names are exactly the ones a client sees. Absent is empty.
func opField(op operation, field string) string {
	raw, _ := json.Marshal(op)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	switch v := doc[field].(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}
