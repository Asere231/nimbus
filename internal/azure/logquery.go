package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Querying a workspace, in as much KQL as can be answered honestly.
//
// The endpoint and the body are measured rather than guessed. The az
// `log-analytics` extension POSTs
//
//	{"query": "ContainerAppConsoleLogs | take 10"}
//
// to `{logAnalyticsResourceId}/v1/workspaces/{customerId}/query`, and it
// finds that base URL in the cloud metadata document Nimbus already
// serves -- `logAnalyticsResourceId`, which has been in `handleMetadata`
// since Milestone 5 and pointed at us the whole time. So `az monitor
// log-analytics query` needed no new CLI plumbing at all: only this path.
// (The command itself is not in az 2.90.0; it lives in the `log-analytics`
// extension, which has to be installed in a shell WITHOUT
// REQUESTS_CA_BUNDLE set, exactly like `az bicep install`.)
//
// **KQL is a language and this is a pipeline subset.** The operators below
// are implemented; everything else is REFUSED AND NAMED. That is the whole
// design, and both wrong answers are worse than the refusal:
//
//   - treating an unparsed operator as a no-op returns EVERY row, which is
//     the DynamoDB FilterExpression trap and found nowhere near its cause;
//   - returning no rows is subtler and just as bad, because an empty
//     result is indistinguishable from "nothing has been logged yet",
//     which is the ordinary state of a workspace somebody is looking at
//     for the first time.

// tableContainerAppConsole is where a container app's stdout lands, under the
// name Microsoft documents for it: "You can view console logs by querying the
// `ContainerAppConsoleLogs_CL` table"
// (learn.microsoft.com/en-us/azure/container-apps/log-monitoring, read
// 2026-12-11), and every example query on that page starts with it. Until
// 2026-12-11 Nimbus used `ContainerAppConsoleLogs`, so the documented query
// found an empty table and was refused naming a column, which said nothing
// about the table.
const tableContainerAppConsole = "ContainerAppConsoleLogs_CL"

// tableContainerAppConsoleAlias is the name Nimbus used before, kept as an
// ALIAS rather than a second table: a query written against it still works,
// and so do rows a --persist workspace stored under it. It is a shim, not a
// second truth -- canonicalTable folds it into the documented name.
const tableContainerAppConsoleAlias = "ContainerAppConsoleLogs"

// canonicalTable folds a table name onto the one Nimbus stores rows under,
// so a query's table and a row's table are compared through the same rule.
func canonicalTable(name string) string {
	if strings.EqualFold(name, tableContainerAppConsoleAlias) {
		return tableContainerAppConsole
	}
	return name
}

// The columns a row has, in Azure's own spelling. The `_s` suffix is Log
// Analytics' convention for a string column on a custom table; a real
// query names them exactly like this, so they are not tidied.
var logColumns = []queryColumn{
	{Name: "TimeGenerated", Type: "datetime"},
	{Name: "ContainerAppName_s", Type: "string"},
	{Name: "RevisionName_s", Type: "string"},
	{Name: "Stream_s", Type: "string"},
	{Name: "Log_s", Type: "string"},
	// For Microsoft's own query of a job run's output ("Create a Job",
	// read 2026-12-12): `where ContainerGroupName_s startswith '{run}' |
	// order by _timestamp_d asc`. The group is empty for a container app.
	{Name: "ContainerGroupName_s", Type: "string"},
	{Name: "_timestamp_d", Type: "real"},
}

// columnsForTable says what columns a result table has.
//
// A built-in table has a fixed set, because its rows come from a source
// Nimbus itself wrote and every row carries the same shape. A CUSTOM table
// -- anything the agent ingestion API created -- has whatever columns its
// records carried, which is the entire point of one: a query reading
// `NovaBankAudit_CL` names the fields the sender chose, and a fixed list
// could not contain them.
//
// Custom columns are sorted, so two queries over the same rows answer with
// the same column order. First-seen order would be friendlier to read and
// would make the order depend on which record happened to arrive first,
// which is the sort of thing that looks like the data changing underneath
// you -- the same argument the grouped-result order already makes.
//
// TimeGenerated is always present and always first, because every row has a
// time whatever else it carries and every tutorial query projects it.
func columnsForTable(table string, rows []logLine) []queryColumn {
	if strings.EqualFold(canonicalTable(table), tableContainerAppConsole) {
		return logColumns
	}
	if strings.EqualFold(table, tableContainerAppSystem) {
		return systemColumns
	}
	if strings.EqualFold(table, tableAzureActivity) {
		return activityColumns
	}
	if strings.EqualFold(table, tableContainerLog) {
		return containerLogColumns
	}
	seen := map[string]string{}
	for _, l := range rows {
		for name := range l.Fields {
			seen[strings.ToLower(name)] = name
		}
	}
	if len(seen) == 0 {
		// A custom table with no rows: its schema is whatever was sent to
		// it, and nothing has been, so TimeGenerated is all there is to
		// say. Answering the container-app columns here -- which an
		// earlier draft did -- reports `ContainerAppName_s` for a table
		// called `CareLinkAudit_CL`, which is worse than saying little.
		return []queryColumn{{Name: "TimeGenerated", Type: "datetime"}}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []queryColumn{{Name: "TimeGenerated", Type: "datetime"}}
	for _, k := range keys {
		out = append(out, queryColumn{Name: seen[k], Type: columnTypeFor(seen[k])})
	}
	return out
}

// columnTypeFor reads the type off the column's own SUFFIX, which is Log
// Analytics' convention and not a guess: the service appends `_s`, `_d`,
// `_b` and `_t` when it creates a custom column, precisely so the type is
// visible in the name. A column with no recognised suffix is a string,
// which is what an unsuffixed custom column is in Azure too.
func columnTypeFor(name string) string {
	switch {
	case strings.HasSuffix(name, "_d"):
		return "real"
	case strings.HasSuffix(name, "_b"):
		return "bool"
	case strings.HasSuffix(name, "_t"):
		return "datetime"
	}
	return "string"
}

type queryColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// queryTable is one result table. A query answers with exactly one, named
// PrimaryResult, which is what the CLI reads.
type queryTable struct {
	Name    string        `json:"name"`
	Columns []queryColumn `json:"columns"`
	Rows    [][]any       `json:"rows"`
}

// supportedKQL names what this understands, for the refusal message. Kept
// beside the implementation so the two cannot drift, and asserted against
// the implemented verbs by a test -- a list in prose that nothing reads is
// exactly the kind of claim this project keeps finding stale.
const supportedKQL = "where (with and/or), project, extend-free summarize count() [by col], " +
	"order by, sort by, top, distinct, take, limit, count"

// kqlResult is the pipeline's state once an AGGREGATION has happened.
//
// Before that, a stage operates on log rows, which is what `where`,
// `project` and `order by` are about. `summarize`, `distinct` and `count`
// each collapse those into something that is no longer a log line -- a
// group and a number -- so after one of them only `take` and `limit` still
// mean anything here, and every other stage is refused by name. Real KQL
// goes on piping happily; pretending to would mean inventing semantics,
// which is the one thing this file is written not to do.
type kqlResult struct {
	columns []queryColumn
	rows    [][]any
}

// runKQL evaluates the subset against a workspace's rows.
func runKQL(query string, lines []logLine) (queryTable, error) {
	stages := splitPipeline(query)
	if len(stages) == 0 || stages[0] == "" {
		return queryTable{}, fmt.Errorf(
			"a query has to start with a table name, e.g. %q", tableContainerAppConsole+" | take 10")
	}

	table := stages[0]
	if i := strings.IndexAny(table, " \t"); i >= 0 {
		// A table name followed by anything is not something this can
		// read: `Table where x` without a pipe, a time range, a function.
		return queryTable{}, fmt.Errorf(
			"%q is not a table name this emulator can read; a query is a table name "+
				"followed by pipeline stages (%s)", table, supportedKQL)
	}

	// Rows of the named table only. An unknown table is EMPTY rather than
	// an error: a workspace that exists and has had nothing sent to it is
	// the ordinary state of a new one.
	var rows []logLine
	for _, l := range lines {
		if strings.EqualFold(canonicalTable(l.Table), canonicalTable(table)) {
			rows = append(rows, l)
		}
	}
	sortLines(rows)

	// The columns come from the TABLE, not from a global list. A built-in
	// table has a fixed set; a custom table's columns are whatever the
	// records sent to it carried, which is the whole point of one.
	tableCols := columnsForTable(table, rows)
	columns := tableCols
	var agg *kqlResult

	for _, stage := range stages[1:] {
		verb, rest := splitVerb(stage)
		lower := strings.ToLower(verb)

		// `order by` and `sort by` are two-word verbs, so the "by" has to
		// come off before the column is read -- splitVerb cuts at the
		// first space and knows nothing about that.
		if lower == "order" || lower == "sort" {
			if agg != nil {
				return queryTable{}, errAfterAggregation(verb)
			}
			col, desc, err := parseOrderBy(verb, rest, tableCols)
			if err != nil {
				return queryTable{}, err
			}
			sortRowsBy(rows, col, desc)
			continue
		}

		// Once something has aggregated, the rows are no longer log lines
		// and only a row limit still means anything.
		if agg != nil {
			switch lower {
			case "take", "limit":
				n, err := rowCount(verb, rest)
				if err != nil {
					return queryTable{}, err
				}
				if n < len(agg.rows) {
					agg.rows = agg.rows[:n]
				}
				continue
			default:
				return queryTable{}, errAfterAggregation(verb)
			}
		}

		switch lower {
		case "where":
			filtered, err := applyWhere(rows, rest, tableCols)
			if err != nil {
				return queryTable{}, err
			}
			rows = filtered
		case "project":
			cols, err := applyProject(rest, tableCols)
			if err != nil {
				return queryTable{}, err
			}
			columns = cols
		case "take", "limit":
			n, err := rowCount(verb, rest)
			if err != nil {
				return queryTable{}, err
			}
			if n < len(rows) {
				rows = rows[:n]
			}
		case "top":
			trimmed, err := applyTop(rows, rest, tableCols)
			if err != nil {
				return queryTable{}, err
			}
			rows = trimmed
		case "summarize":
			res, err := applySummarize(rows, rest, tableCols)
			if err != nil {
				return queryTable{}, err
			}
			agg = res
		case "distinct":
			res, err := applyDistinct(rows, rest, tableCols)
			if err != nil {
				return queryTable{}, err
			}
			agg = res
		case "count":
			agg = &kqlResult{
				columns: []queryColumn{{Name: "Count", Type: "long"}},
				rows:    [][]any{{len(rows)}},
			}
		default:
			return queryTable{}, fmt.Errorf(
				"the KQL operator %q is not supported by Nimbus, so this query is refused "+
					"rather than answered with a guess (supported: %s)", verb, supportedKQL)
		}
	}

	if agg != nil {
		return queryTable{Name: "PrimaryResult", Columns: agg.columns, Rows: agg.rows}, nil
	}

	out := queryTable{Name: "PrimaryResult", Columns: columns, Rows: [][]any{}}
	for _, l := range rows {
		out.Rows = append(out.Rows, rowFor(l, columns))
	}
	return out, nil
}

// errAfterAggregation explains why a stage cannot follow a summarize.
func errAfterAggregation(verb string) error {
	return fmt.Errorf(
		"%q cannot follow summarize, distinct or count here: those collapse log rows into "+
			"groups and numbers, and Nimbus does not carry the result on through the rest "+
			"of the pipeline. Only take and limit do. (supported: %s)", verb, supportedKQL)
}

func rowCount(verb, rest string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%q needs a row count, e.g. `%s 10`", verb, verb)
	}
	return n, nil
}

// parseOrderBy reads `order by Col [asc|desc]`.
//
// KQL's default is DESCENDING, which is the opposite of what the word
// suggests and of what every SQL dialect does. Getting it wrong silently
// reverses a log, so the default is explicit here and pinned by a test.
func parseOrderBy(verb, rest string, cols []queryColumn) (column string, desc bool, err error) {
	rest = strings.TrimSpace(rest)
	fields := strings.Fields(rest)
	if len(fields) == 0 || !strings.EqualFold(fields[0], "by") {
		return "", false, fmt.Errorf(
			"`%s` needs `by` and a column, e.g. `%s by TimeGenerated desc`", verb, verb)
	}
	fields = fields[1:]

	desc = true // KQL's default
	switch len(fields) {
	case 1:
		column = fields[0]
	case 2:
		column = fields[0]
		switch strings.ToLower(fields[1]) {
		case "asc":
			desc = false
		case "desc":
			desc = true
		default:
			return "", false, fmt.Errorf("%q is not a sort direction; use asc or desc", fields[1])
		}
	default:
		return "", false, fmt.Errorf(
			"`%s` here takes one column and an optional asc/desc, not %q -- sorting on "+
				"several columns is refused rather than half-applied", verb, rest)
	}
	if !knownColumn(cols, column) {
		return "", false, fmt.Errorf("%q is not a column this emulator knows (known: %s)",
			column, columnNames(cols))
	}
	return column, desc, nil
}

// sortRowsBy orders rows on one column, in place.
//
// A stable sort, so rows that compare equal keep the order they were
// ingested in -- which for a log is the order they happened in, and the
// only sensible tie-break.
func sortRowsBy(rows []logLine, column string, desc bool) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := columnValue(rows[i], column), columnValue(rows[j], column)
		if desc {
			return a > b
		}
		return a < b
	})
}

// applyTop is `top N by Col [asc|desc]`: a sort and a limit in one
// operator, which is how it is defined and how people use it.
func applyTop(rows []logLine, rest string, cols []queryColumn) ([]logLine, error) {
	rest = strings.TrimSpace(rest)
	i := strings.IndexAny(rest, " \t")
	if i <= 0 {
		return nil, fmt.Errorf(
			"`top` needs a count and a column, e.g. `top 10 by TimeGenerated desc`")
	}
	n, err := rowCount("top", rest[:i])
	if err != nil {
		return nil, err
	}
	column, desc, err := parseOrderBy("top", strings.TrimSpace(rest[i+1:]), cols)
	if err != nil {
		return nil, err
	}
	sortRowsBy(rows, column, desc)
	if n < len(rows) {
		rows = rows[:n]
	}
	return rows, nil
}

func applyDistinct(rows []logLine, rest string, tableCols []queryColumn) (*kqlResult, error) {
	cols, err := applyProject(rest, tableCols)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := &kqlResult{columns: cols, rows: [][]any{}}
	for _, l := range rows {
		row := rowFor(l, cols)
		key := fmt.Sprint(row)
		if seen[key] {
			continue
		}
		seen[key] = true
		out.rows = append(out.rows, row)
	}
	return out, nil
}

// splitPipeline cuts a query on `|`, trimming each stage.
func splitPipeline(query string) []string {
	parts := strings.Split(query, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// splitVerb takes the operator off the front of a stage.
func splitVerb(stage string) (verb, rest string) {
	stage = strings.TrimSpace(stage)
	if i := strings.IndexAny(stage, " \t"); i >= 0 {
		return stage[:i], strings.TrimSpace(stage[i+1:])
	}
	return stage, ""
}

// applyWhere filters on a condition, which may now be several comparisons
// joined by `and` and `or`.
//
// One comparison was the original limit, and it was the right place to
// start -- the Table `$filter` surface made the opposite choice years
// earlier in this project and the roadmap still records it as matching
// everything, which is the thing this file exists not to do. But one
// comparison is rarely what a real query has, so the join words are
// implemented properly, with `and` binding tighter than `or` as it does in
// KQL and everywhere else. Anything the splitter cannot read is still
// refused by name.
//
// Parentheses are NOT supported: a query carrying them is refused rather
// than evaluated with the wrong grouping, which is the one outcome worse
// than a refusal here.
func applyWhere(rows []logLine, expr string, cols []queryColumn) ([]logLine, error) {
	cond, err := parseCondition(expr, cols)
	if err != nil {
		return nil, err
	}
	var out []logLine
	for _, l := range rows {
		if cond(l) {
			out = append(out, l)
		}
	}
	return out, nil
}

// splitKeyword cuts an expression on a bare keyword, so a column or a
// value containing the letters is left alone.
//
// `RevisionName_s contains "android"` must not be split on the "and"
// inside "android", which is the same word-boundary rule the DynamoDB
// update parser needed for the ADD inside an attribute called ADDRESS.
func splitKeyword(expr, keyword string) []string {
	var parts []string
	rest := expr
	for {
		i := indexKeyword(rest, keyword)
		if i < 0 {
			parts = append(parts, strings.TrimSpace(rest))
			return parts
		}
		parts = append(parts, strings.TrimSpace(rest[:i]))
		rest = rest[i+len(keyword):]
	}
}

// indexKeyword finds a keyword that stands alone, ignoring case, and never
// inside a quoted string -- `Log_s contains "x and y"` is one comparison.
func indexKeyword(expr, keyword string) int {
	lower := strings.ToLower(expr)
	keyword = strings.ToLower(keyword)
	inQuote := byte(0)
	for i := 0; i < len(expr); i++ {
		c := expr[i]
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if !strings.HasPrefix(lower[i:], keyword) {
			continue
		}
		if i > 0 && !isSpaceByte(expr[i-1]) {
			continue
		}
		after := i + len(keyword)
		if after < len(expr) && !isSpaceByte(expr[after]) {
			continue
		}
		return i
	}
	return -1
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' }

// parseOneComparison turns a single comparison into a predicate.
func parseOneComparison(expr string, cols []queryColumn) (func(logLine) bool, error) {
	column, op, value, err := parseComparison(expr, cols)
	if err != nil {
		return nil, err
	}
	// A time comparison is about instants, not strings, so it is settled
	// here rather than by comparing the text -- "2026-11-18T00:00:01Z" and
	// an ago() offset are the same instant spelled two ways.
	if isTimeOperator(op) {
		want, err := parseQueryTime(value)
		if err != nil {
			return nil, err
		}
		return func(l logLine) bool {
			have, err := parseQueryTime(columnValue(l, column))
			if err != nil {
				return false
			}
			return timeHolds(op, have, want)
		}, nil
	}
	return func(l logLine) bool {
		return stringHolds(op, columnValue(l, column), value)
	}, nil
}

func isTimeOperator(op string) bool {
	switch op {
	case ">", ">=", "<", "<=":
		return true
	}
	return false
}

func timeHolds(op string, have, want time.Time) bool {
	switch op {
	case ">":
		return have.After(want)
	case ">=":
		return !have.Before(want)
	case "<":
		return have.Before(want)
	case "<=":
		return !have.After(want)
	}
	return false
}

// parseQueryTime reads the spellings a query uses for an instant:
// `ago(10m)`, `datetime(...)`, and a bare RFC 3339 timestamp, which is
// what a row's TimeGenerated holds.
//
// `ago()` is why this exists. It is in virtually every real KQL query and
// was refused outright, which made the time range docs/ROADMAP.md
// complained about unexpressible -- so a query's window was not merely
// ignored, it could not be written at all.
func parseQueryTime(v string) (time.Time, error) {
	v = strings.TrimSpace(strings.Trim(strings.TrimSpace(v), `"'`))
	lower := strings.ToLower(v)

	if strings.HasPrefix(lower, "ago(") && strings.HasSuffix(v, ")") {
		spec := strings.TrimSpace(v[len("ago(") : len(v)-1])
		d, err := parseKQLDuration(spec)
		if err != nil {
			return time.Time{}, err
		}
		return time.Now().UTC().Add(-d), nil
	}
	if strings.HasPrefix(lower, "datetime(") && strings.HasSuffix(v, ")") {
		v = strings.TrimSpace(v[len("datetime(") : len(v)-1])
		v = strings.Trim(v, `"'`)
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02T15:04:05.999999999Z07:00",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf(
		"%q is not a time this emulator can read; use ago(10m), ago(2h), ago(7d) or "+
			"datetime(2026-11-18T00:00:00Z)", v)
}

// parseKQLDuration reads KQL's timespan shorthand.
//
// Deliberately not time.ParseDuration: KQL writes days as `7d`, which Go
// does not accept, and Go accepts `1m30s` and `500ms`, which KQL does not
// spell that way. Reading each other's syntax would be two wrong answers
// rather than one right one.
func parseKQLDuration(spec string) (time.Duration, error) {
	if spec == "" {
		return 0, fmt.Errorf("ago() needs a timespan, e.g. ago(10m)")
	}
	unit := spec[len(spec)-1]
	n, err := strconv.ParseFloat(strings.TrimSpace(spec[:len(spec)-1]), 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf(
			"%q is not a timespan this emulator can read; use a number and s, m, h or d, "+
				"as in ago(90s) or ago(7d)", spec)
	}
	switch unit {
	case 's':
		return time.Duration(n * float64(time.Second)), nil
	case 'm':
		return time.Duration(n * float64(time.Minute)), nil
	case 'h':
		return time.Duration(n * float64(time.Hour)), nil
	case 'd':
		return time.Duration(n * 24 * float64(time.Hour)), nil
	}
	return 0, fmt.Errorf(
		"%q has no unit this emulator knows; use s, m, h or d (KQL's other timespan "+
			"units are refused rather than approximated)", spec)
}

// stringHolds is the original single-comparison matching, unchanged.
func stringHolds(op, have, value string) bool {
	{
		match := false
		switch op {
		case "==":
			match = have == value
		case "!=":
			match = have != value
		case "contains":
			// Case-INSENSITIVE, which is what KQL's `contains` means --
			// `contains_cs` is the sensitive one, and is not implemented.
			// Worth knowing before it looks like a bug: searching an
			// nginx console for "GET" also matches "Getting".
			match = strings.Contains(strings.ToLower(have), strings.ToLower(value))
		case "!contains":
			match = !strings.Contains(strings.ToLower(have), strings.ToLower(value))
		case "startswith":
			match = strings.HasPrefix(strings.ToLower(have), strings.ToLower(value))
		case "endswith":
			match = strings.HasSuffix(strings.ToLower(have), strings.ToLower(value))
		}
		return match
	}
}

// whereOperators are the comparisons `where` understands. Ordered longest
// first, so `!contains` is found before `contains`, `==` before `=` and
// `>=` before `>`.
var whereOperators = []string{"!contains", "startswith", "endswith", "contains",
	"==", "!=", ">=", "<=", ">", "<"}

func parseComparison(expr string, cols []queryColumn) (column, op, value string, err error) {
	expr = strings.TrimSpace(expr)
	for _, candidate := range whereOperators {
		// Surrounded by space, or `==` style with none: `a=="b"` is legal
		// KQL and so is `a == "b"`.
		i := strings.Index(expr, candidate)
		if i <= 0 {
			continue
		}
		column = strings.TrimSpace(expr[:i])
		value = strings.TrimSpace(expr[i+len(candidate):])
		if strings.ContainsAny(column, " \t") {
			// Something between the column and the operator -- a
			// function call, a second term. Not readable here.
			break
		}
		if !knownColumn(cols, column) {
			return "", "", "", fmt.Errorf(
				"%q is not a column this emulator knows (known: %s)", column, columnNames(cols))
		}
		return column, candidate, strings.Trim(value, `"'`), nil
	}
	return "", "", "", fmt.Errorf(
		"this emulator cannot read the filter %q. `where` supports one comparison on one "+
			"column, with ==, !=, contains, !contains, startswith or endswith -- and nothing "+
			"else, rather than guessing at the rest", expr)
}

// applyProject narrows and reorders the columns.
func applyProject(rest string, cols []queryColumn) ([]queryColumn, error) {
	var out []queryColumn
	for _, name := range strings.Split(rest, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if strings.ContainsAny(name, "()=") {
			return nil, fmt.Errorf(
				"`project` can name columns and nothing else here; %q looks like an "+
					"expression, which is refused rather than guessed at", name)
		}
		col, ok := columnByName(cols, name)
		if !ok {
			return nil, fmt.Errorf("%q is not a column this emulator knows (known: %s)",
				name, columnNames(cols))
		}
		out = append(out, col)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("`project` needs at least one column")
	}
	return out, nil
}

func knownColumn(cols []queryColumn, name string) bool {
	_, ok := columnByName(cols, name)
	return ok
}

func columnByName(cols []queryColumn, name string) (queryColumn, bool) {
	for _, c := range cols {
		if strings.EqualFold(c.Name, name) {
			return c, true
		}
	}
	return queryColumn{}, false
}

func columnNames(cols []queryColumn) string {
	var names []string
	for _, c := range cols {
		names = append(names, c.Name)
	}
	return strings.Join(names, ", ")
}

func columnValue(l logLine, column string) string {
	switch strings.ToLower(column) {
	case "timegenerated":
		return l.Time
	case "containerappname_s":
		return l.App
	case "revisionname_s":
		return l.Revision
	case "stream_s":
		return l.Stream
	case "log_s":
		return l.Message
	case "_timestamp_d":
		// Seconds since 1970, which is TimeGenerated again; ten digits
		// until 2286, so they sort as text in the order they happened.
		if t, err := time.Parse(time.RFC3339, l.Time); err == nil && l.Fields[column] == "" {
			return strconv.FormatInt(t.Unix(), 10)
		}
	}
	// A custom table's columns live on the record itself. Matched without
	// regard to case, as every other column name here is, so a query that
	// spells a field the way the sender did and one that lower-cases it
	// both find it.
	for name, v := range l.Fields {
		if strings.EqualFold(name, column) {
			return v
		}
	}
	return ""
}

func rowFor(l logLine, columns []queryColumn) []any {
	row := make([]any, 0, len(columns))
	for _, c := range columns {
		row = append(row, columnValue(l, c.Name))
	}
	return row
}

// --- the endpoint ---------------------------------------------------------

// LogAnalyticsPrefix is where the query API answers, matching the
// `logAnalyticsResourceId` the metadata document advertises.
const LogAnalyticsPrefix = "/loganalytics/"

// serveLogAnalytics answers a query against a workspace.
func (s *Server) serveLogAnalytics(w http.ResponseWriter, r *http.Request) string {
	// /loganalytics/v1/workspaces/{customerId}/query
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, LogAnalyticsPrefix), "/")
	seg := strings.Split(rest, "/")
	if len(seg) != 4 || !eq(seg[0], "v1") || !eq(seg[1], "workspaces") || !eq(seg[3], "query") {
		writeError(w, 404, "PathNotFound",
			"Nimbus serves the query API at %sv1/workspaces/{customerId}/query; %s is not that.",
			LogAnalyticsPrefix, r.URL.Path)
		return "log analytics: unknown path " + r.URL.Path
	}
	customerID := seg[2]

	// A workspace nobody created is a 404, and that matters: a typo in a
	// customer id would otherwise read as "your app has logged nothing",
	// which is the same confusion the S3 sub-resources and Key Vault's
	// certificate contacts are careful about.
	if _, ok := s.workspaceCustomerIDs()[strings.ToLower(customerID)]; !ok {
		writeError(w, 404, "WorkspaceNotFound",
			"No Log Analytics workspace has the customer id %q. Create one, or check the id "+
				"in the workspace's properties.customerId.", customerID)
		return "log analytics: no workspace " + customerID
	}

	var req struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, 400, "BadRequest", "reading the query: %v", err)
		return "log analytics: unreadable body"
	}
	if strings.TrimSpace(req.Query) == "" {
		writeError(w, 400, "BadRequest", "the request has no query")
		return "log analytics: empty query"
	}

	table, err := runKQL(req.Query, s.logs.all(customerID))
	if err != nil {
		// 400 and not 500: the query is the client's, and the message
		// names what could not be evaluated so it can be rewritten.
		writeError(w, 400, "BadArgumentError", "%v", err)
		return "log analytics: refused a query -- " + err.Error()
	}
	writeJSON(w, 200, map[string]any{"tables": []any{table}})
	return ""
}
