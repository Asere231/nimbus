package gcp

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// compileFilter reads a Compute `filter`, for every list.
//
// A filter is honoured or refused, never ignored: gcloud prints whatever a
// global list answers (compute_list.go). Google's discovery document gives
// two forms that "cannot be mixed in one request", and both are taken:
//
//   - the regular-expression form, which is what gcloud sends: `field eq
//     literal` or `field ne literal`, the literal unquoted, 'single' or
//     "double" quoted, read as RE2 and matching "the entire field";
//   - AIP-160's `=` and `!=`, compared exactly, and `field:*`, "used to
//     test whether a key has been defined" (`labels.owner:*`).
//
// Several expressions are bracketed and side by side, or joined by AND.
// Brackets nest, because gcloud's do: three clauses become
// `(a)((b)(c))`, measured with gcloud 592.0.0.
//
// What a field can be is what gcloud sends in ordinary use: nested
// (`routingConfig.routingMode`), a number or a boolean
// (`priority eq 500`, `autoCreateSubnetworks eq false`), and a list
// (`sourceRanges`, `allowed.IPProtocol`). A list matches when ANY element
// does, and `ne` is the negation of that. That is NIMBUS'S CHOICE: gcloud's
// own source (api_lib/compute/filter_rewrite.py) says real Compute does not
// filter lists and withholds a key written with `[]`, yet sends
// `sourceRanges` -- so what real Compute answers there is unmeasured. An
// absent field reads as empty, so `ne` matches it and a misspelt field
// matches nothing.
//
// Everything else is refused, naming what was not understood: the ordering
// operators, OR, any other `:`, a `*` wildcard, unbalanced brackets, and a
// value with a space outside quotes -- which is usually a second clause
// with no brackets, and would match nothing without saying why. gcloud
// sends none of these; it applies them to the rows itself.
func compileFilter(filter string) (func(doc map[string]any) bool, error) {
	if strings.TrimSpace(filter) == "" {
		return func(map[string]any) bool { return true }, nil
	}
	conds, form, err := parseFilter(filter)
	if err != nil {
		return nil, err
	}
	if form == mixedForms {
		return nil, fmt.Errorf("regular-expression (eq, ne) and AIP-160 (=, !=, :*) expressions cannot be mixed in one filter")
	}
	return func(doc map[string]any) bool {
		for _, c := range conds {
			if !c(doc) {
				return false
			}
		}
		return true
	}, nil
}

type filterCond func(doc map[string]any) bool

const (
	regexForm  = "regex"
	aipForm    = "aip"
	mixedForms = "mixed"
)

// parseFilter reads one expression, or a run of bracketed ones. Only AND
// exists, so nesting changes nothing about the meaning and the conditions
// come back flat.
func parseFilter(expr string) (conds []filterCond, form string, err error) {
	rest := strings.TrimSpace(expr)
	if !strings.HasPrefix(rest, "(") {
		cond, form, err := compileExpr(rest)
		return []filterCond{cond}, form, err
	}
	for rest != "" {
		if !strings.HasPrefix(rest, "(") {
			return nil, "", fmt.Errorf("expected a bracketed expression at %q", rest)
		}
		end := closingBracket(rest)
		if end < 0 {
			return nil, "", fmt.Errorf("unbalanced \"(\" in %q", rest)
		}
		inner, f, err := parseFilter(rest[1:end])
		if err != nil {
			return nil, "", err
		}
		if form != "" && form != f {
			f = mixedForms
		}
		form = f
		conds = append(conds, inner...)
		rest = strings.TrimSpace(rest[end+1:])
		switch {
		case strings.HasPrefix(rest, "AND "), strings.HasPrefix(rest, "AND("):
			rest = strings.TrimSpace(rest[3:])
		case strings.HasPrefix(rest, "OR "), strings.HasPrefix(rest, "OR("):
			return nil, "", fmt.Errorf("OR is not supported by Nimbus; only AND (or brackets side by side)")
		}
	}
	return conds, form, nil
}

// closingBracket finds the ")" that closes the "(" at rest[0], skipping
// anything inside quotes: gcloud turns `targetLink~instances` into
// `(targetLink eq ".*(instances).*")`, whose regex carries brackets of its
// own (measured with gcloud 592.0.0).
func closingBracket(rest string) int {
	depth := 0
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '"', '\'':
			n := closingQuote(rest[i:])
			if n < 0 {
				return -1
			}
			i += n
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// closingQuote finds the quote that closes the one at s[0], stepping over
// backslash escapes: gcloud writes a quote inside a value as `\"`.
func closingQuote(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case s[0]:
			return i
		}
	}
	return -1
}

var filterExpr = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.-]*)(?:\s+(eq|ne)\b|\s*(!=|<=|>=|=|<|>|:))\s*(.*)$`)

// compileExpr reads one `field op value`, saying which form it is.
func compileExpr(expr string) (filterCond, string, error) {
	m := filterExpr.FindStringSubmatch(expr)
	if m == nil {
		return nil, "", fmt.Errorf("%q is not a `field operator value` expression", expr)
	}
	path, op, value := strings.Split(m[1], "."), m[2]+m[3], m[4]
	quoted := value != "" && (value[0] == '"' || value[0] == '\'')
	switch {
	case value == "":
		return nil, "", fmt.Errorf("%q has no value", expr)
	case quoted && closingQuote(value) != len(value)-1, !quoted && strings.ContainsAny(value, " \t"):
		return nil, "", fmt.Errorf("the value %s goes on past its end; bracket each expression, and quote a value with a space", value)
	case quoted:
		value = value[1 : len(value)-1]
	}

	var match func(string) bool
	form := aipForm
	switch op {
	case "eq", "ne":
		form = regexForm
		// Compiled alone first: `a)|(b` is not an expression, but would
		// become one inside the anchoring group.
		if _, err := regexp.Compile(value); err != nil {
			return nil, "", fmt.Errorf("%q is not an RE2 regular expression: %v", value, err)
		}
		match = regexp.MustCompile("^(?:" + value + ")$").MatchString
	case "=", "!=":
		if strings.Contains(value, "*") {
			return nil, "", fmt.Errorf("the wildcard \"*\" in %q is not supported by Nimbus", value)
		}
		if quoted {
			value = unescape.Replace(value)
		}
		match = func(got string) bool { return got == value }
	case ":":
		if value != "*" || quoted {
			return nil, "", fmt.Errorf("the operator \":\" is supported by Nimbus only as `field:*`, not with %q", value)
		}
		return func(doc map[string]any) bool { return len(fieldValues(doc, path)) > 0 }, aipForm, nil
	default:
		return nil, "", fmt.Errorf("the operator %q is not supported by Nimbus; use eq, ne, = or !=", op)
	}

	want := op == "eq" || op == "="
	return func(doc map[string]any) bool {
		values := fieldValues(doc, path)
		if len(values) == 0 {
			values = []string{""} // absent reads as empty
		}
		for _, v := range values {
			if match(v) {
				return want
			}
		}
		return !want
	}, form, nil
}

var unescape = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\'`, `'`)

// fieldValues is every value a dotted path reaches, as text, walking into
// each element of a list on the way. Nothing there is no values, which is
// what `field:*` asks.
func fieldValues(v any, path []string) []string {
	switch v := v.(type) {
	case nil:
		return nil
	case []any:
		var out []string
		for _, e := range v {
			out = append(out, fieldValues(e, path)...)
		}
		return out
	case map[string]any:
		if len(v) == 0 {
			return nil // an empty map defines nothing
		}
		if len(path) == 0 {
			raw, _ := json.Marshal(v)
			return []string{string(raw)}
		}
		return fieldValues(v[path[0]], path[1:])
	}
	if len(path) > 0 {
		return nil // a path through a scalar reaches nothing
	}
	switch v := v.(type) {
	case string:
		return []string{v}
	case bool:
		return []string{strconv.FormatBool(v)}
	}
	return []string{fmt.Sprint(v)} // json.Number, as it was written
}
