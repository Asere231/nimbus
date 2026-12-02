package aws

import (
	"strconv"
	"strings"
)

// DynamoDB condition expressions, with precedence, parentheses, NOT,
// size() and nested attribute paths.
//
// # The bug this replaced, which was not a missing feature
//
// The first version held a FLAT list of terms with their joins and
// evaluated them left to right. That is not DynamoDB's precedence --
// `AND` binds tighter than `OR` -- so an ordinary expression returned
// the wrong items with nothing saying so. Measured before the rewrite,
// against an item where a=1, b=9, c=9:
//
//	a = 1 OR b = 2 AND c = 3
//	  DynamoDB:      a OR (b AND c)  -> true
//	  left to right: (a OR b) AND c  -> false
//
// Silently wrong rows, which is the class this project cares about most.
// Parentheses were refused by name, and the refusal was honest; the flat
// evaluation was not, because it looked like it worked.
//
// # Precedence, which is DynamoDB's own
//
//	or      := and ( 'OR' and )*
//	and     := not ( 'AND' not )*
//	not     := 'NOT' not | primary
//	primary := '(' or ')' | term
//
// # Nested paths and size()
//
// A path may walk into a map or a list: `profile.name` and `tags[0]`,
// and `a.b[1].c` combines them. Resolution walks the attribute-value
// shapes DynamoDB stores -- `M` for a map and `L` for a list -- and a
// path that does not resolve is ABSENT rather than an error, which is
// what makes `attribute_not_exists(a.b)` mean what it says.
//
// `size()` is an operand rather than a condition: `size(tags) > :n`.
// It is defined on a string (its characters), a binary blob (its bytes),
// a list or map (its members) and a set (its members) -- the same set
// real DynamoDB defines it on. On anything else the comparison is FALSE
// rather than an error, because an item whose attribute is the wrong
// type simply does not match, exactly as a `>` against a string does.

// condNode is one node of a parsed condition.
type condNode interface {
	matches(item map[string]any) bool
}

type condOr struct{ left, right condNode }
type condAnd struct{ left, right condNode }
type condNot struct{ inner condNode }

func (n condOr) matches(item map[string]any) bool {
	return n.left.matches(item) || n.right.matches(item)
}
func (n condAnd) matches(item map[string]any) bool {
	return n.left.matches(item) && n.right.matches(item)
}
func (n condNot) matches(item map[string]any) bool { return !n.inner.matches(item) }

// exprParser walks the token stream once.
type exprParser struct {
	toks   []string
	pos    int
	names  map[string]string
	values map[string]any
}

// condition wraps the root so a nil one is safe to evaluate: an absent
// FilterExpression means "every item", and every caller relies on that
// rather than checking first.
type condition struct{ root condNode }

func (c *condition) matches(item map[string]any) bool {
	if c == nil || c.root == nil {
		return true
	}
	return c.root.matches(item)
}

// parseCondition reads a whole expression, resolving #names and :values
// as it goes so evaluation has nothing left to look up.
func parseCondition(expr string, names map[string]string, values map[string]any) (*condition, *apiError) {
	node, aerr := parseConditionTree(expr, names, values)
	if aerr != nil {
		return nil, aerr
	}
	return &condition{root: node}, nil
}

// parseConditionTree reads a whole expression.
func parseConditionTree(expr string, names map[string]string, values map[string]any) (condNode, *apiError) {
	if strings.TrimSpace(expr) == "" {
		return nil, nil
	}
	p := &exprParser{toks: tokenise(expr), names: names, values: values}
	node, aerr := p.parseOr()
	if aerr != nil {
		return nil, aerr
	}
	if p.pos < len(p.toks) {
		// Trailing tokens mean the expression did not parse as a WHOLE.
		// Evaluating the part that happened to parse is the
		// FilterExpression trap -- fewer or more items than were asked
		// for, with nothing saying so.
		return nil, dynamoBadRequest("expression %q: unexpected %q", expr, p.toks[p.pos])
	}
	return node, nil
}

func (p *exprParser) parseOr() (condNode, *apiError) {
	left, aerr := p.parseAnd()
	if aerr != nil {
		return nil, aerr
	}
	for p.takeWord("OR") {
		right, aerr := p.parseAnd()
		if aerr != nil {
			return nil, aerr
		}
		left = condOr{left, right}
	}
	return left, nil
}

func (p *exprParser) parseAnd() (condNode, *apiError) {
	left, aerr := p.parseNot()
	if aerr != nil {
		return nil, aerr
	}
	for p.takeWord("AND") {
		right, aerr := p.parseNot()
		if aerr != nil {
			return nil, aerr
		}
		left = condAnd{left, right}
	}
	return left, nil
}

func (p *exprParser) parseNot() (condNode, *apiError) {
	if p.takeWord("NOT") {
		inner, aerr := p.parseNot()
		if aerr != nil {
			return nil, aerr
		}
		return condNot{inner}, nil
	}
	return p.parsePrimary()
}

func (p *exprParser) parsePrimary() (condNode, *apiError) {
	if p.pos >= len(p.toks) {
		return nil, dynamoBadRequest("expression ends where a condition was expected")
	}
	if p.toks[p.pos] == "(" {
		p.pos++
		inner, aerr := p.parseOr()
		if aerr != nil {
			return nil, aerr
		}
		if p.pos >= len(p.toks) || p.toks[p.pos] != ")" {
			return nil, dynamoBadRequest("expression has an unclosed `(`")
		}
		p.pos++
		return inner, nil
	}
	term, next, aerr := parseTerm(p.toks, p.pos, p.names, p.values)
	if aerr != nil {
		return nil, aerr
	}
	p.pos = next
	return *term, nil
}

// takeWord consumes a keyword if it is next, matching case-insensitively
// as DynamoDB does.
func (p *exprParser) takeWord(word string) bool {
	if p.pos >= len(p.toks) {
		return false
	}
	if !strings.EqualFold(p.toks[p.pos], word) {
		return false
	}
	p.pos++
	return true
}

// --- attribute paths -----------------------------------------------------

// pathStep is one hop: a map key or a list index.
type pathStep struct {
	key   string
	index int
	isIdx bool
}

// parsePath splits `a.b[0].c` into steps, resolving each name component
// through ExpressionAttributeNames.
//
// Every component is resolved separately, because a path may substitute
// in the middle: `#p.#n` is two placeholders, and `#p.name` is one. A
// path that resolved only its first component would silently read a
// literal `#n` as an attribute called `#n`.
func parsePath(raw string, names map[string]string) ([]pathStep, *apiError) {
	var steps []pathStep
	for _, part := range strings.Split(raw, ".") {
		name := part
		// Indexes trail the name: `tags[0][1]`.
		var idxs []int
		for {
			open := strings.Index(name, "[")
			if open < 0 {
				break
			}
			close := strings.Index(name[open:], "]")
			if close < 0 {
				return nil, dynamoBadRequest("attribute path %q has an unclosed `[`", raw)
			}
			n, err := strconv.Atoi(name[open+1 : open+close])
			if err != nil || n < 0 {
				return nil, dynamoBadRequest(
					"attribute path %q: %q is not a list index", raw, name[open+1:open+close])
			}
			idxs = append(idxs, n)
			name = name[:open] + name[open+close+1:]
		}
		if name != "" {
			resolved, aerr := resolvePathName(name, names)
			if aerr != nil {
				return nil, aerr
			}
			steps = append(steps, pathStep{key: resolved})
		}
		for _, n := range idxs {
			steps = append(steps, pathStep{index: n, isIdx: true})
		}
	}
	if len(steps) == 0 {
		return nil, dynamoBadRequest("attribute path %q is empty", raw)
	}
	return steps, nil
}

// resolvePathName turns one component into an attribute name.
func resolvePathName(tok string, names map[string]string) (string, *apiError) {
	if !strings.HasPrefix(tok, "#") {
		return tok, nil
	}
	real, ok := names[tok]
	if !ok {
		return "", dynamoBadRequest(
			"expression attribute name %q is not in ExpressionAttributeNames", tok)
	}
	return real, nil
}

// pathValue walks a path into an item, reporting whether it resolved.
//
// A path that does not resolve is ABSENT rather than an error, which is
// what makes `attribute_not_exists(a.b)` mean what it says -- and what
// makes a comparison against a missing nested attribute simply not
// match, exactly as one against a missing top-level attribute does.
func pathValue(item map[string]any, steps []pathStep) (any, bool) {
	var cur any = map[string]any{"M": toAnyMap(item)}
	for _, step := range steps {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		switch {
		case step.isIdx:
			list, ok := m["L"].([]any)
			if !ok || step.index >= len(list) {
				return nil, false
			}
			cur = list[step.index]
		default:
			inner, ok := m["M"].(map[string]any)
			if !ok {
				return nil, false
			}
			cur, ok = inner[step.key]
			if !ok {
				return nil, false
			}
		}
	}
	return cur, true
}

// toAnyMap re-types an item so the first hop of a path looks like any
// other map attribute. The item itself is a map of attribute values,
// which is exactly the shape an `M` holds -- so wrapping it means one
// walk handles both the top level and every level below.
func toAnyMap(item map[string]any) map[string]any {
	out := make(map[string]any, len(item))
	for k, v := range item {
		out[k] = v
	}
	return out
}

// --- size() --------------------------------------------------------------

// attrSize is the DynamoDB `size()` of an attribute value.
//
// Defined on the types real DynamoDB defines it on, and reporting
// `false` rather than zero for anything else -- a zero would compare as
// a real number and make `size(n) = :zero` true for a numeric
// attribute, which it is not.
func attrSize(v any) (int, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return 0, false
	}
	switch avType(v) {
	case "S":
		s, _ := m["S"].(string)
		return len(s), true
	case "B":
		// Stored base64 as it arrived. Its SIZE is the decoded byte
		// count, which is what DynamoDB reports -- the encoded length
		// would be about a third too large.
		s, _ := m["B"].(string)
		return base64Len(s), true
	case "L":
		list, _ := m["L"].([]any)
		return len(list), true
	case "M":
		inner, _ := m["M"].(map[string]any)
		return len(inner), true
	case "SS", "NS", "BS":
		return len(strList(m[avType(v)])), true
	}
	return 0, false
}

// base64Len is the decoded length of a base64 string, computed from the
// encoding rather than by decoding it.
func base64Len(s string) int {
	s = strings.TrimRight(s, "=")
	return len(s) * 3 / 4
}

// pathText renders a path for an error message, so a refusal names the
// attribute the way the client wrote it rather than the first step only.
func pathText(steps []pathStep) string {
	var b strings.Builder
	for i, s := range steps {
		switch {
		case s.isIdx:
			b.WriteString("[" + strconv.Itoa(s.index) + "]")
		default:
			if i > 0 {
				b.WriteString(".")
			}
			b.WriteString(s.key)
		}
	}
	return b.String()
}
