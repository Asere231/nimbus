package aws

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// JSON filter patterns: `{ $.level = "ERROR" }`.
//
// A JSON pattern selects on the fields INSIDE a message that happens to
// be JSON, which is what every structured logger emits and therefore
// what most real filter patterns are written against. Until 2026-12-09
// one was refused by name, and before that it was compared literally
// against each message as a substring, matched nothing, and came back
// EMPTY -- indistinguishable from "nothing has been logged yet", the
// ordinary state of a log group somebody is looking at for the first
// time.
//
// The operators, the precedence and what an absent field means all live
// in logs_filter_cond.go, shared with the space-delimited form. What is
// here is the SELECTOR: how `$.objectList[0].name` finds a value.
//
// # Selectors
//
//	$.name              a property
//	$.a.b               nested
//	$.arr[0]            an array index, zero-based
//	$.a[0][1]           nested indexes
//	$.['cluster.name']  a key containing a period
//
// Bracket notation takes SINGLE quotes. AWS is explicit that double
// quotes there "cause the filter pattern to fail with a syntax error",
// so Nimbus refuses them rather than quietly accepting a pattern real
// CloudWatch would reject.
//
// A selector that does not resolve is ABSENT, and absent matches
// nothing -- see logs_filter_cond.go for why that is not the same as
// false. A selector pointing AT an array or object does not match
// either, which AWS states outright.

// logJSONFilter matches a message by selecting on its JSON fields.
type logJSONFilter struct{ cond logCond }

// matches parses the message as JSON and evaluates the condition
// against it.
//
// A message that is not JSON does not match, and does NOT error: a
// group holds whatever was written to it, so one line of plain text
// among a thousand JSON ones cannot be allowed to fail the query. It is
// parsed per event rather than once, because an event is a string and
// there is nowhere earlier to put the parse -- which is also why the
// condition is compiled once, at parse time, and not here.
func (f logJSONFilter) matches(message string) bool {
	var doc any
	if err := json.Unmarshal([]byte(message), &doc); err != nil {
		return false
	}
	return f.cond.eval(doc)
}

// parseLogJSONPattern reads a `{ ... }` pattern.
func parseLogJSONPattern(pattern string) (logMatcher, error) {
	if !strings.HasSuffix(pattern, "}") {
		return nil, fmt.Errorf(
			"a JSON filter pattern must be enclosed in `{}`; %q is not", pattern)
	}
	if err := refuseLogRegex(pattern); err != nil {
		return nil, err
	}
	inner := strings.TrimSpace(pattern[1 : len(pattern)-1])
	if inner == "" {
		return nil, fmt.Errorf("a JSON filter pattern (%s) has no condition in it", pattern)
	}
	cond, err := parseLogCondition(inner, compileLogSelector)
	if err != nil {
		return nil, err
	}
	return logJSONFilter{cond: cond}, nil
}

// logSelector is a compiled `$.` property selector.
type logSelector struct {
	raw   string
	steps []logSelStep
}

// logSelStep is one hop: a property name or an array index.
type logSelStep struct {
	key   string
	index int
	isIdx bool
}

func (s logSelector) text() string { return s.raw }

// resolve walks the selector into a parsed message.
//
// Anything that does not resolve -- a missing key, an index past the
// end, a hop through a scalar -- is ABSENT rather than an error, which
// is what makes `NOT EXISTS` mean what it says and what stops a pattern
// about one shape of message from failing on another.
func (s logSelector) resolve(record any) (any, bool) {
	cur := record
	for _, step := range s.steps {
		if step.isIdx {
			list, ok := cur.([]any)
			if !ok || step.index >= len(list) {
				return nil, false
			}
			cur = list[step.index]
			continue
		}
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = obj[step.key]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// compileLogSelector turns `$.a.b[0]` into steps, refusing anything it
// cannot read.
//
// Compiled at PARSE time, so a malformed selector is a 400 when the
// pattern arrives. Left to evaluation it would resolve to nothing on
// every event instead, and an empty answer reads as "nothing has been
// logged yet".
func compileLogSelector(raw string) (logOperand, error) {
	if !strings.HasPrefix(raw, "$.") {
		return nil, fmt.Errorf(
			"a JSON property selector must begin with `$.`; %q does not", raw)
	}
	// A wildcard selector (`$.*`, `arr[*]`) is refused by name. It
	// carries quotas of its own -- AWS allows one per selector and
	// three per compound expression -- that nothing here would enforce,
	// and it is not what a pattern naming a field needs.
	if strings.Contains(raw, "*") {
		return nil, fmt.Errorf("a wildcard property selector (%s) is not implemented by "+
			"Nimbus; name the field instead", raw)
	}

	sel := logSelector{raw: raw}
	rest := raw[2:]
	for len(rest) > 0 {
		switch {
		case strings.HasPrefix(rest, `["`):
			// AWS: double quotes in bracket notation are a syntax
			// error. Accepting them would make a pattern work here and
			// fail against AWS.
			return nil, fmt.Errorf("JSON property selector %s uses double quotes in bracket "+
				"notation, which AWS refuses as a syntax error; use single quotes", raw)

		case strings.HasPrefix(rest, "['"):
			end := strings.Index(rest, "']")
			if end < 0 {
				return nil, fmt.Errorf("JSON property selector %s has an unclosed `['`", raw)
			}
			key := rest[2:end]
			if key == "" {
				return nil, fmt.Errorf("JSON property selector %s names an empty key", raw)
			}
			sel.steps = append(sel.steps, logSelStep{key: key})
			rest = rest[end+2:]

		case strings.HasPrefix(rest, "["):
			end := strings.Index(rest, "]")
			if end < 0 {
				return nil, fmt.Errorf("JSON property selector %s has an unclosed `[`", raw)
			}
			n, err := strconv.Atoi(rest[1:end])
			if err != nil || n < 0 {
				return nil, fmt.Errorf("JSON property selector %s: %q is not an array index",
					raw, rest[1:end])
			}
			sel.steps = append(sel.steps, logSelStep{index: n, isIdx: true})
			rest = rest[end+1:]

		case strings.HasPrefix(rest, "."):
			rest = rest[1:]
			if rest == "" || strings.HasPrefix(rest, ".") {
				return nil, fmt.Errorf("JSON property selector %s has an empty component", raw)
			}

		default:
			j := strings.IndexAny(rest, ".[")
			if j < 0 {
				j = len(rest)
			}
			if j == 0 {
				return nil, fmt.Errorf("JSON property selector %s has an empty component", raw)
			}
			sel.steps = append(sel.steps, logSelStep{key: rest[:j]})
			rest = rest[j:]
		}
	}
	if len(sel.steps) == 0 {
		return nil, fmt.Errorf("JSON property selector %s names no field", raw)
	}
	return sel, nil
}
