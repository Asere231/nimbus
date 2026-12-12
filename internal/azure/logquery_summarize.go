package azure

import (
	"fmt"
	"strings"
)

// `summarize`, with more than one aggregation and more than one group.
//
// It used to accept `count()` alone, under a comment saying that an avg
// or a dcount "approximated with a row count would be a wrong number
// that looks right". That reasoning is sound about an APPROXIMATION and
// says nothing about a real implementation -- counting distinct values
// or taking a minimum is arithmetic over the rows that are already in
// hand.
//
// # Why sum() and avg() are still refused, and for a better reason
//
// Not "unimplemented": **this table has no numeric column to add up**.
// Every one of them is a string or a time --
//
//	TimeGenerated      datetime
//	ContainerAppName_s string
//	RevisionName_s     string
//	Stream_s           string
//	Log_s              string
//	ContainerGroupName_s string
//	_timestamp_d       real, and only TimeGenerated again
//
// -- so there is nothing to add up. The refusal names that, which tells
// somebody why their query cannot work here rather than leaving them to
// wonder whether a later version will support it. Parsing the digits out
// of a log LINE would be inventing a number the column does not have.
//
// `min()` and `max()` do work, because both are defined on the types
// that exist: a datetime compares as a time and a string
// lexicographically, which is what KQL does with them too.

// aggregation is one output column of a summarize.
type aggregation struct {
	// name is the output column, which KQL derives from the call --
	// `count_`, `dcount_Log_s` -- unless the query named it with `=`.
	name string
	typ  string
	// apply reduces one group's rows to a value.
	apply func(rows []logLine) any
}

// applySummarize groups rows and reduces each group.
func applySummarize(rows []logLine, rest string, cols []queryColumn) (*kqlResult, error) {
	aggText, byText, err := splitSummarize(rest)
	if err != nil {
		return nil, err
	}

	var aggs []aggregation
	for _, part := range splitTopLevelCommas(aggText) {
		agg, err := parseAggregation(strings.TrimSpace(part), cols)
		if err != nil {
			return nil, err
		}
		aggs = append(aggs, agg)
	}
	if len(aggs) == 0 {
		return nil, fmt.Errorf("`summarize` needs at least one aggregation, e.g. count()")
	}

	// No `by`: one group holding everything.
	if byText == "" {
		out := &kqlResult{rows: [][]any{}}
		row := make([]any, 0, len(aggs))
		for _, a := range aggs {
			out.columns = append(out.columns, queryColumn{Name: a.name, Type: a.typ})
			row = append(row, a.apply(rows))
		}
		out.rows = append(out.rows, row)
		return out, nil
	}

	// Group columns, which may now be several. Grouping on one and
	// silently ignoring the rest was refused before, correctly; the fix
	// is to honour them rather than to keep refusing.
	var groupCols []queryColumn
	for _, raw := range splitTopLevelCommas(byText) {
		name := strings.TrimSpace(raw)
		col, ok := columnByName(cols, name)
		if !ok {
			return nil, fmt.Errorf("%q is not a column this emulator knows (known: %s)",
				name, columnNames(cols))
		}
		groupCols = append(groupCols, col)
	}

	// FIRST-SEEN order, so the result is stable between runs. A map's
	// iteration order would reshuffle the rows on every query, which
	// looks like the data changing underneath you.
	groups := map[string][]logLine{}
	var order []string
	for _, l := range rows {
		key := groupKey(l, groupCols)
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], l)
	}

	out := &kqlResult{rows: [][]any{}}
	out.columns = append(out.columns, groupCols...)
	for _, a := range aggs {
		out.columns = append(out.columns, queryColumn{Name: a.name, Type: a.typ})
	}
	for _, key := range order {
		members := groups[key]
		row := make([]any, 0, len(groupCols)+len(aggs))
		for _, col := range groupCols {
			row = append(row, columnValue(members[0], col.Name))
		}
		for _, a := range aggs {
			row = append(row, a.apply(members))
		}
		out.rows = append(out.rows, row)
	}
	return out, nil
}

// groupKey identifies a group. The values are joined with a byte that
// cannot appear in a column value, so two groups whose values differ
// only by where the boundary falls are not merged -- `{"a","bc"}` and
// `{"ab","c"}` would collide on a plain concatenation.
func groupKey(l logLine, cols []queryColumn) string {
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		parts = append(parts, columnValue(l, c.Name))
	}
	return strings.Join(parts, "\x00")
}

// splitSummarize separates the aggregations from the `by` clause.
//
// The `by` has to be found at the TOP LEVEL: `countif(Log_s contains
// "by")` carries the word inside a quoted value, and a plain search
// would cut the expression in half there.
func splitSummarize(rest string) (aggText, byText string, err error) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", "", fmt.Errorf("`summarize` needs an aggregation, e.g. count()")
	}
	depth := 0
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; {
		case c == '"' || c == '\'':
			i = skipQuoted(rest, i) - 1
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && isSpaceByte(c):
			if len(rest)-i >= 3 && strings.EqualFold(strings.TrimLeft(rest[i:], " \t")[:2], "by") {
				j := i
				for j < len(rest) && isSpaceByte(rest[j]) {
					j++
				}
				after := j + 2
				if after >= len(rest) || isSpaceByte(rest[after]) {
					return strings.TrimSpace(rest[:i]), strings.TrimSpace(rest[after:]), nil
				}
			}
		}
	}
	return rest, "", nil
}

// splitTopLevelCommas splits on commas outside brackets and quotes, so
// `countif(a == "x, y"), count()` is two aggregations.
func splitTopLevelCommas(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\'':
			i = skipQuoted(s, i) - 1
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	if rest := strings.TrimSpace(s[start:]); rest != "" {
		out = append(out, s[start:])
	}
	return out
}

// parseAggregation reads one call, with an optional `name =` in front.
func parseAggregation(text string, cols []queryColumn) (aggregation, error) {
	name := ""
	// `n = count()` renames the output column, which real KQL allows and
	// which a query that goes on to reference the column depends on. The
	// `=` is found before the bracket so a comparison inside a
	// `countif(a == "x")` is not mistaken for one.
	if i := strings.Index(text, "="); i > 0 && !strings.Contains(text[:i], "(") &&
		(i+1 >= len(text) || text[i+1] != '=') {
		name = strings.TrimSpace(text[:i])
		text = strings.TrimSpace(text[i+1:])
	}

	open := strings.Index(text, "(")
	if open < 0 || !strings.HasSuffix(text, ")") {
		return aggregation{}, fmt.Errorf(
			"`summarize %s` is not an aggregation call; Nimbus understands count(), "+
				"countif(<condition>), dcount(<column>), min(<column>) and max(<column>)",
			text)
	}
	fn := strings.ToLower(strings.TrimSpace(text[:open]))
	arg := strings.TrimSpace(text[open+1 : len(text)-1])

	switch fn {
	case "count":
		if arg != "" {
			return aggregation{}, fmt.Errorf("count() takes no argument; got %q", arg)
		}
		return aggregation{
			name: orName(name, "count_"), typ: "long",
			apply: func(rows []logLine) any { return len(rows) },
		}, nil

	case "countif":
		// Reuses the `where` parser, so a countif understands exactly
		// what a where does -- brackets, `and`/`or`/`not` and every
		// operator. Two condition parsers over one language would be two
		// things to keep in step, and the one that drifted would filter
		// differently from the one under test.
		if arg == "" {
			return aggregation{}, fmt.Errorf("countif() needs a condition")
		}
		cond, err := parseCondition(arg, cols)
		if err != nil {
			return aggregation{}, fmt.Errorf("countif(%s): %w", arg, err)
		}
		return aggregation{
			name: orName(name, "countif_"), typ: "long",
			apply: func(rows []logLine) any {
				n := 0
				for _, l := range rows {
					if cond(l) {
						n++
					}
				}
				return n
			},
		}, nil

	case "dcount":
		col, err := aggColumn(fn, arg, cols)
		if err != nil {
			return aggregation{}, err
		}
		return aggregation{
			name: orName(name, "dcount_"+col.Name), typ: "long",
			apply: func(rows []logLine) any {
				seen := map[string]bool{}
				for _, l := range rows {
					seen[columnValue(l, col.Name)] = true
				}
				return len(seen)
			},
		}, nil

	case "min", "max":
		col, err := aggColumn(fn, arg, cols)
		if err != nil {
			return aggregation{}, err
		}
		// Defined on both types that exist here: a datetime compares as
		// a time and a string lexicographically, which is what KQL does
		// with them. An RFC 3339 timestamp also sorts correctly as a
		// string, so one comparison serves both -- stated rather than
		// relied on silently, because it stops being true the day a
		// timestamp arrives in another format.
		wantMax := fn == "max"
		return aggregation{
			name: orName(name, fn+"_"+col.Name), typ: col.Type,
			apply: func(rows []logLine) any {
				best := ""
				for i, l := range rows {
					v := columnValue(l, col.Name)
					if i == 0 || (wantMax && v > best) || (!wantMax && v < best) {
						best = v
					}
				}
				return best
			},
		}, nil

	case "sum", "avg", "average", "stdev", "variance", "percentile":
		// Refused for a REASON rather than as unimplemented: this table
		// has no numeric column, so there is nothing to add up. Parsing
		// digits out of a log LINE would be inventing a number the
		// column does not have.
		return aggregation{}, fmt.Errorf(
			"%s() needs a numeric column and this table has none to add up -- every one is a "+
				"string or a time (%s), so there is nothing to add up. count(), "+
				"countif(), dcount(), min() and max() all work here",
			fn, columnNames(cols))
	}
	return aggregation{}, fmt.Errorf(
		"`summarize %s(...)` is not supported: Nimbus implements count(), countif(), "+
			"dcount(), min() and max(). Anything else is refused rather than "+
			"approximated, which would be a wrong number that looks right", fn)
}

// aggColumn reads an aggregation's single column argument.
func aggColumn(fn, arg string, cols []queryColumn) (queryColumn, error) {
	if arg == "" {
		return queryColumn{}, fmt.Errorf("%s() needs a column", fn)
	}
	col, ok := columnByName(cols, arg)
	if !ok {
		return queryColumn{}, fmt.Errorf("%s(%s): %q is not a column this emulator knows "+
			"(known: %s)", fn, arg, arg, columnNames(cols))
	}
	return col, nil
}

func orName(given, derived string) string {
	if given != "" {
		return given
	}
	return derived
}
