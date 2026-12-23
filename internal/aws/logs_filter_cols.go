package aws

import (
	"fmt"
	"strings"
)

// Space-delimited filter patterns: `[ip, user, status_code = 404]`.
//
// A space-delimited pattern names a line's fields POSITIONALLY and then
// filters on them, which is how an access log or any other
// column-shaped line is queried. Until 2026-12-09 one was refused by
// name, and before that compared literally against each message as a
// substring, which matched nothing and read as "nothing has been logged
// yet".
//
// The operators, the precedence and what an absent operand means live
// in logs_filter_cond.go, shared with the JSON form -- which is the
// whole reason this file is short. What is here is the SPLITTER, the
// `...` rule and the mapping from a name to a position.
//
// # Three rules that are Nimbus's, because AWS states none of them
//
// Measured against AWS's page rather than guessed, and each one chosen
// so that every example AWS documents works:
//
//  1. A line must have AT LEAST as many fields as the pattern names,
//     not exactly as many. AWS's own `[w1=ERROR, w2]` names two columns
//     and the line it is documented against has seven, so a pattern
//     cannot be required to name every field. It also errs toward
//     matching MORE rather than fewer, which is the direction away from
//     an empty answer that reads as "nothing has been logged yet".
//  2. The bracket and quote delimiters are STRIPPED from a field.
//     Keeping them would make a client write `timestamp = "[10/Oct*"`
//     to match a field whose content is the timestamp.
//  3. `&&` binds tighter than `||` within a slot. AWS states that
//     ordering for the JSON form on the same page and leaves this form
//     silent, so the choice is to be the same language twice rather
//     than two languages. Parentheses are likewise undocumented here
//     and accepted, for the same reason -- but only AFTER the name,
//     because a slot that began with `(` would occupy a position
//     without declaring one.
//
// # What an undeclared column is, which is narrower than it sounds
//
// Every slot's first token declares the name of the position it stands
// for, so `[ip, user, nosuch = 1]` is perfectly well formed: it
// declares a third column called `nosuch`. A name can only go
// undeclared inside a slot holding more than one comparison, as the
// second one in `b = 1 || nosuch = 2` does -- and that is refused,
// because a condition on a column the pattern never positions would
// match nothing and read as "nothing has been logged yet".

// logColumnFilter matches a line by splitting it into fields and
// evaluating every slot's condition against them.
type logColumnFilter struct {
	conds []logCond
	// minFields is how many fields a line must have for every named
	// column to exist in it.
	minFields int
}

func (f logColumnFilter) matches(message string) bool {
	fields := logSplitFields(message)
	if len(fields) < f.minFields {
		return false
	}
	// Every slot's condition must hold: the commas are conjunctions.
	for _, c := range f.conds {
		if !c.eval(fields) {
			return false
		}
	}
	return true
}

// logColumn is a compiled column reference: an index from the START of
// the line's fields, or a distance from the END for a name that sat
// after the `...`.
//
// Resolved against the split line, so a position past the end is
// ABSENT rather than an error -- the same rule a JSON selector follows.
type logColumn struct {
	name    string
	at      int
	fromEnd bool
}

func (c logColumn) text() string { return c.name }

func (c logColumn) values(record any) []any {
	fields, _ := record.([]string)
	i := c.at
	if c.fromEnd {
		// `at` is the distance from the end, where the LAST field is 1.
		i = len(fields) - c.at
	}
	if i < 0 || i >= len(fields) {
		return nil
	}
	return []any{fields[i]}
}

// parseLogColumnPattern reads a `[ ... ]` pattern.
func parseLogColumnPattern(pattern string) (logMatcher, error) {
	if !strings.HasSuffix(pattern, "]") {
		return nil, fmt.Errorf(
			"a space-delimited filter pattern must be enclosed in `[]`; %q is not", pattern)
	}
	inner := strings.TrimSpace(pattern[1 : len(pattern)-1])
	if inner == "" {
		return nil, fmt.Errorf(
			"a space-delimited filter pattern (%s) names no columns", pattern)
	}
	slots := splitLogSlots(inner)

	// Pass one: the names and their positions. It has to come first and
	// whole, because a condition may name any column the pattern
	// declares, including one declared in a later slot.
	ellipsis := -1
	for i, slot := range slots {
		if strings.TrimSpace(slot) == "..." {
			if ellipsis >= 0 {
				return nil, fmt.Errorf("a space-delimited filter pattern may contain only "+
					"one `...`; %s has more, and either anchoring for the names between "+
					"them would be a guess", pattern)
			}
			ellipsis = i
		}
	}
	columns := map[string]logColumn{}
	for i, slot := range slots {
		trimmed := strings.TrimSpace(slot)
		if trimmed == "..." {
			continue
		}
		if trimmed == "" {
			return nil, fmt.Errorf(
				"a space-delimited filter pattern (%s) has an empty column", pattern)
		}
		toks := logCondTokens(trimmed)
		if len(toks) == 0 {
			return nil, fmt.Errorf(
				"a space-delimited filter pattern (%s) has an empty column", pattern)
		}
		name := toks[0]
		if !isLogColumnName(name) {
			return nil, fmt.Errorf("a space-delimited filter pattern's every slot must name "+
				"a column before any condition on it; %q in %s does not", name, pattern)
		}
		if _, dup := columns[name]; dup {
			return nil, fmt.Errorf("a space-delimited filter pattern names the column %q "+
				"twice (%s), which leaves a condition on it ambiguous", name, pattern)
		}
		col := logColumn{name: name, at: i}
		if ellipsis >= 0 && i > ellipsis {
			// Anchored to the END: the `...` absorbed an unknown number
			// of fields, so counting from the start would be wrong by
			// however many it took.
			col.at, col.fromEnd = len(slots)-i, true
		}
		columns[name] = col
	}

	head, tail := len(slots), 0
	if ellipsis >= 0 {
		head, tail = ellipsis, len(slots)-ellipsis-1
	}

	// Pass two: the conditions, which may now resolve any declared name.
	compile := func(name string) (logOperand, error) {
		col, ok := columns[name]
		if !ok {
			// A condition on a column nobody declared would silently
			// match nothing, which reads as "nothing has been logged
			// yet" -- so it is refused by name instead.
			return nil, fmt.Errorf("the filter pattern condition names %q, which is not one "+
				"of the columns it declares (%s)", name, strings.Join(logColumnNames(columns), ", "))
		}
		return col, nil
	}
	f := logColumnFilter{minFields: head + tail}
	regexes := 0
	for _, slot := range slots {
		trimmed := strings.TrimSpace(slot)
		if trimmed == "..." {
			continue
		}
		// A slot that is only a name declares a position and asks
		// nothing of it -- AWS's "blank indicator", as in `[w1=ERROR,
		// w2]`. The position still counts toward the field minimum,
		// which is what makes the blank indicator do anything at all.
		if len(logCondTokens(trimmed)) == 1 {
			continue
		}
		cond, err := parseLogCondition(trimmed, &regexes, compile)
		if err != nil {
			return nil, err
		}
		f.conds = append(f.conds, cond)
	}
	return f, nil
}

// isLogColumnName reports whether a token can name a column, which is
// anything that is not an operator or a literal.
func isLogColumnName(tok string) bool {
	if tok == "" || strings.HasPrefix(tok, `"`) {
		return false
	}
	switch tok {
	case "(", ")", "&&", "||", "=", "!=", ">", "<", ">=", "<=", "!":
		return false
	}
	// A column name is a name, not a value, so it cannot begin with a
	// digit or a wildcard.
	switch tok[0] {
	case '*', '-', '+', '.':
		return false
	}
	return tok[0] < '0' || tok[0] > '9'
}

func logColumnNames(columns map[string]logColumn) []string {
	out := make([]string, 0, len(columns))
	for name := range columns {
		out = append(out, name)
	}
	// Sorted, so a refusal reads the same way twice.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// splitLogSlots splits a pattern's body on its top-level commas,
// keeping a quoted literal, a regular expression and a parenthesised group
// together: the comma in %a{3,5}% separates nothing.
func splitLogSlots(inner string) []string {
	var out []string
	var cur strings.Builder
	depth, quoted, regex := 0, false, false
	var last rune // the last one that was not a space
	for _, r := range inner {
		before := last
		if r != ' ' {
			last = r
		}
		switch {
		case r == '%' && !quoted && (regex || before == '='):
			regex = !regex
			cur.WriteRune(r)
		case regex:
			cur.WriteRune(r)
		case r == '"':
			quoted = !quoted
			cur.WriteRune(r)
		case quoted:
			cur.WriteRune(r)
		case r == '(':
			depth++
			cur.WriteRune(r)
		case r == ')':
			depth--
			cur.WriteRune(r)
		case r == ',' && depth == 0:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	out = append(out, cur.String())
	return out
}

// logSplitFields splits a log line into fields.
//
// Space-delimited, except that a bracketed or double-quoted run is ONE
// field -- AWS: "Characters between brackets ("[]") and double
// quotation marks ("") are considered single fields". That is what
// makes an Apache line seven fields rather than thirteen, and without
// it a pattern naming seven columns would never match one.
//
// The delimiters are stripped (see the file comment). Nothing here can
// fail: an unterminated bracket is a LINE, not a pattern, and refusing
// to split one would let a single odd line fail a whole query.
func logSplitFields(line string) []string {
	var out []string
	for i := 0; i < len(line); {
		switch c := line[i]; {
		case c == ' ' || c == '\t':
			i++
		case c == '[' || c == '"':
			end := byte(']')
			if c == '"' {
				end = '"'
			}
			j := i + 1
			for j < len(line) && line[j] != end {
				j++
			}
			if j >= len(line) {
				// Unterminated: the rest of the line is the field,
				// without the opening delimiter.
				out = append(out, line[i+1:])
				return out
			}
			out = append(out, line[i+1:j])
			i = j + 1
		default:
			j := i
			for j < len(line) && line[j] != ' ' && line[j] != '\t' {
				j++
			}
			out = append(out, line[i:j])
			i = j
		}
	}
	return out
}
