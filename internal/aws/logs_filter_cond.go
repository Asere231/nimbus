package aws

import (
	"fmt"
	"strconv"
	"strings"
)

// The condition tree the two STRUCTURED filter-pattern forms share.
//
// A JSON pattern (`{ $.level = "ERROR" }`) and a space-delimited one
// (`[ip, status_code = 404]`) differ in exactly one thing: where the
// left-hand side of a comparison comes from. A JSON pattern walks a
// `$.` selector into the parsed message; a space-delimited one reads a
// named column out of the split line. Everything else -- the operators,
// the precedence, the wildcards, what a missing operand means -- is the
// same language, so it is written once here and the two forms supply
// only a `logOperand`.
//
// # Precedence, which is AWS's own
//
// AWS states it: "Compound expressions support the use of parentheses
// ("()") and the following standard order of operations: () > && > ||."
// So the grammar is
//
//	or      := and ( '||' and )*
//	and     := primary ( '&&' primary )*
//	primary := '(' or ')' | term
//
// The same shape DynamoDB's condition parser needs, and for the same
// reason: a FLAT list of terms folded left to right computes
// `(A || B) && C` where AWS computes `A || (B && C)`, which is not an
// unimplemented feature but silently wrong rows. AWS's own examples
// rule the fold out -- two of them differ only in parentheses, and the
// unparenthesised one is documented as matching while the
// parenthesised one is not.
//
// # What a missing operand means
//
// ABSENT, never an error, and absent matches nothing -- not even `!=`.
// AWS gives `NOT EXISTS` for asking about absence, so a comparison does
// not have to mean it as well. This is DynamoDB's rule, one service
// over, and it is what makes a selector into a field some events carry
// and others do not behave sensibly instead of failing the query.

// logOperand is a compiled left-hand side, resolved at PARSE time so a
// malformed selector or an undeclared column is refused when the
// pattern arrives rather than silently resolving to nothing on every
// event for the rest of the day.
type logOperand interface {
	// resolve reads the operand out of one record: the unmarshalled
	// message for a JSON pattern, the split fields for a space-delimited
	// one. The bool reports whether it is there at all.
	resolve(record any) (any, bool)
	// text names the operand the way the client wrote it, for a refusal.
	text() string
}

// logCond is one node of a parsed condition.
type logCond interface {
	eval(record any) bool
}

type logCondAnd struct{ left, right logCond }
type logCondOr struct{ left, right logCond }

func (n logCondAnd) eval(record any) bool { return n.left.eval(record) && n.right.eval(record) }
func (n logCondOr) eval(record any) bool  { return n.left.eval(record) || n.right.eval(record) }

// logLiteral is a right-hand side.
//
// `quoted` is load-bearing rather than cosmetic: a quoted number is
// TEXT. Reading `"404"` as the number 404 would turn a pattern asking
// about a string field into an arithmetic one, which is the sort of
// difference nothing downstream could notice.
type logLiteral struct {
	str    string
	num    float64
	isNum  bool
	quoted bool
}

// logCompare is `operand op literal`.
type logCompare struct {
	left logOperand
	op   string
	lit  logLiteral
}

func (c logCompare) eval(record any) bool {
	v, ok := c.left.resolve(record)
	if !ok {
		return false
	}
	// A selector pointing AT an array or object does not match, which
	// AWS states: "the filter pattern won't match the log format". There
	// is deliberately no guard for it here. An explicit one was written
	// first and an injection removing it broke no test, correctly:
	// `logTextOf` and `logNumberOf` already report false for a
	// container, because a container has no text form and no numeric
	// form -- which is the same fact the guard was asserting. So the
	// reasoning is written here instead of being defended as
	// load-bearing code, and the behaviour is pinned by
	// TestAJSONSelectorOnAnObjectOrArrayDoesNotMatch, which does bite
	// when `logTextOf` is made to render one.
	switch c.op {
	case "=", "!=":
		// Numerically when BOTH sides are numbers, which is required
		// rather than a nicety: AWS documents `{ $.number[0] = 1e+3 }`
		// as matching the number 1000, and `1e+3` is not the text
		// `1000`. The value is parsed rather than type-switched,
		// because a column field is always a string and
		// `status_code = 404` against the field "404" is AWS's own
		// documented case.
		if c.lit.isNum {
			if n, ok := logNumberOf(v); ok {
				return (n == c.lit.num) == (c.op == "=")
			}
		}
		text, ok := logTextOf(v)
		if !ok {
			// null, and anything else with no text form. `IS NULL` is
			// how AWS asks about null, so a comparison does not.
			return false
		}
		return logTextMatch(text, c.lit.str) == (c.op == "=")
	default:
		// Ordering is numeric only. Against a value or a literal that
		// is not a number the answer is FALSE rather than an error: an
		// event whose field is the wrong type simply does not match,
		// exactly as DynamoDB's `>` against a string does not.
		n, ok := logNumberOf(v)
		if !ok || !c.lit.isNum {
			return false
		}
		switch c.op {
		case ">":
			return n > c.lit.num
		case "<":
			return n < c.lit.num
		case ">=":
			return n >= c.lit.num
		case "<=":
			return n <= c.lit.num
		}
		return false
	}
}

// logCondIs is `operand IS NULL|TRUE|FALSE`.
type logCondIs struct {
	left logOperand
	want string
}

func (n logCondIs) eval(record any) bool {
	v, ok := n.left.resolve(record)
	if !ok {
		// Absent is not null: there is nothing there to BE null. AWS
		// gives NOT EXISTS for that question.
		return false
	}
	switch n.want {
	case "NULL":
		return v == nil
	case "TRUE":
		b, ok := v.(bool)
		return ok && b
	case "FALSE":
		b, ok := v.(bool)
		return ok && !b
	}
	return false
}

// logCondNotExists is `operand NOT EXISTS`.
//
// Note what it is NOT: a field present and null EXISTS. That
// distinction is the whole reason AWS has both this and `IS NULL`.
type logCondNotExists struct{ left logOperand }

func (n logCondNotExists) eval(record any) bool {
	_, ok := n.left.resolve(record)
	return !ok
}

// --- values ---------------------------------------------------------------

// logNumberOf reads a value as a number, including a numeric string.
func logNumberOf(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	}
	return 0, false
}

// logTextOf renders a value as text, reporting false for the ones that
// have no sensible text form -- null, arrays and objects.
//
// A float is formatted with the shortest representation that round
// trips, so a JSON `1000` reads as "1000" rather than "1000.0" and a
// client comparing against the text it can see in the message is right.
func logTextOf(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	case bool:
		return strconv.FormatBool(t), true
	}
	return "", false
}

// logTextMatch compares text, with `*` matching any run of characters.
//
// Walked segment by segment rather than compiled to a regex: `*` is the
// only metacharacter CloudWatch gives a plain string literal, a
// sequential search cannot backtrack catastrophically on a hostile
// pattern, and `%regex%` -- the form that really does need a regex
// engine -- is refused by name for reasons of its own.
func logTextMatch(value, pattern string) bool {
	if !strings.Contains(pattern, "*") {
		return value == pattern
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(value, parts[0]) {
		return false
	}
	rest := value[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, mid := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, mid)
		if i < 0 {
			return false
		}
		rest = rest[i+len(mid):]
	}
	return strings.HasSuffix(rest, last)
}

// --- parsing --------------------------------------------------------------

// logCondParser walks the token stream once.
type logCondParser struct {
	toks    []string
	pos     int
	compile func(string) (logOperand, error)
	whole   string
}

// parseLogCondition reads a whole condition, compiling each operand
// through the form's own rule as it goes.
func parseLogCondition(expr string, compile func(string) (logOperand, error)) (logCond, error) {
	toks := logCondTokens(expr)
	if len(toks) == 0 {
		return nil, fmt.Errorf("filter pattern %q has no condition in it", expr)
	}
	p := &logCondParser{toks: toks, compile: compile, whole: expr}
	cond, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos < len(p.toks) {
		// Trailing tokens mean it did not parse as a WHOLE. Evaluating
		// the part that happened to parse is the FilterExpression trap:
		// fewer or more events than were asked for, silently.
		return nil, fmt.Errorf("filter pattern %q: unexpected %q", expr, p.toks[p.pos])
	}
	return cond, nil
}

func (p *logCondParser) parseOr() (logCond, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.take("||") {
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = logCondOr{left, right}
	}
	return left, nil
}

func (p *logCondParser) parseAnd() (logCond, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for p.take("&&") {
		right, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		left = logCondAnd{left, right}
	}
	return left, nil
}

func (p *logCondParser) parsePrimary() (logCond, error) {
	if p.pos >= len(p.toks) {
		return nil, fmt.Errorf("filter pattern %q ends where a condition was expected", p.whole)
	}
	if p.toks[p.pos] == "(" {
		p.pos++
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.pos >= len(p.toks) || p.toks[p.pos] != ")" {
			return nil, fmt.Errorf("filter pattern %q has an unclosed `(`", p.whole)
		}
		p.pos++
		return inner, nil
	}
	return p.parseTerm()
}

// parseTerm reads one comparison, IS or NOT EXISTS.
func (p *logCondParser) parseTerm() (logCond, error) {
	name := p.toks[p.pos]
	switch name {
	case ")", "&&", "||", "=", "!=", ">", "<", ">=", "<=":
		return nil, fmt.Errorf("filter pattern %q: %q is not an operand", p.whole, name)
	}
	left, err := p.compile(name)
	if err != nil {
		return nil, err
	}
	p.pos++
	if p.pos >= len(p.toks) {
		return nil, fmt.Errorf(
			"filter pattern %q: %s has no condition on it", p.whole, left.text())
	}
	switch tok := p.toks[p.pos]; {
	case tok == "=" || tok == "!=" || tok == ">" || tok == "<" || tok == ">=" || tok == "<=":
		p.pos++
		lit, err := p.parseLiteral()
		if err != nil {
			return nil, err
		}
		return logCompare{left: left, op: tok, lit: lit}, nil

	case strings.EqualFold(tok, "IS"):
		p.pos++
		if p.pos >= len(p.toks) {
			return nil, fmt.Errorf("filter pattern %q: `IS` needs NULL, TRUE or FALSE", p.whole)
		}
		want := strings.ToUpper(p.toks[p.pos])
		// AWS: "The variables IS NOT and EXISTS currently aren't
		// supported." So this is AWS's limit, not Nimbus's, and the
		// refusal says so.
		if want == "NOT" {
			return nil, fmt.Errorf(
				"filter pattern %q: `IS NOT` is not supported by AWS itself, so Nimbus does "+
					"not implement it; use `NOT EXISTS` or compare with `!=`", p.whole)
		}
		if want != "NULL" && want != "TRUE" && want != "FALSE" {
			return nil, fmt.Errorf(
				"filter pattern %q: `IS %s` is not a condition; AWS allows NULL, TRUE or FALSE",
				p.whole, p.toks[p.pos])
		}
		p.pos++
		return logCondIs{left: left, want: want}, nil

	case strings.EqualFold(tok, "NOT"):
		p.pos++
		if p.pos >= len(p.toks) || !strings.EqualFold(p.toks[p.pos], "EXISTS") {
			return nil, fmt.Errorf("filter pattern %q: `NOT` must be followed by `EXISTS`", p.whole)
		}
		p.pos++
		return logCondNotExists{left: left}, nil

	case strings.EqualFold(tok, "EXISTS"):
		return nil, fmt.Errorf(
			"filter pattern %q: a bare `EXISTS` is not supported by AWS itself, so Nimbus does "+
				"not implement it; use `NOT EXISTS` for the opposite question", p.whole)

	default:
		return nil, fmt.Errorf(
			"filter pattern %q: %q is not an operator; AWS allows =, !=, >, <, >=, <=, "+
				"`IS NULL|TRUE|FALSE` and `NOT EXISTS`", p.whole, tok)
	}
}

// parseLiteral reads the right-hand side of a comparison.
func (p *logCondParser) parseLiteral() (logLiteral, error) {
	if p.pos >= len(p.toks) {
		return logLiteral{}, fmt.Errorf(
			"filter pattern %q: an operator with nothing to compare against", p.whole)
	}
	tok := p.toks[p.pos]
	switch tok {
	case ")", "(", "&&", "||", "=", "!=", ">", "<", ">=", "<=":
		return logLiteral{}, fmt.Errorf(
			"filter pattern %q: %q is not a value", p.whole, tok)
	}
	p.pos++
	if strings.HasPrefix(tok, `"`) {
		if len(tok) < 2 || !strings.HasSuffix(tok, `"`) {
			return logLiteral{}, fmt.Errorf(
				"filter pattern %q has an unterminated string", p.whole)
		}
		return logLiteral{str: tok[1 : len(tok)-1], quoted: true}, nil
	}
	lit := logLiteral{str: tok}
	if n, err := strconv.ParseFloat(tok, 64); err == nil {
		lit.num, lit.isNum = n, true
	}
	return lit, nil
}

func (p *logCondParser) take(word string) bool {
	if p.pos < len(p.toks) && p.toks[p.pos] == word {
		p.pos++
		return true
	}
	return false
}

// logCondTokens splits a condition into tokens.
//
// A quoted string keeps its quotes, because that is the only thing left
// to tell `"404"` from 404 by the time the parser sees it.
func logCondTokens(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',':
			i++
		case c == '(' || c == ')':
			out = append(out, string(c))
			i++
		case strings.HasPrefix(s[i:], "&&"), strings.HasPrefix(s[i:], "||"),
			strings.HasPrefix(s[i:], "!="), strings.HasPrefix(s[i:], ">="),
			strings.HasPrefix(s[i:], "<="):
			out = append(out, s[i:i+2])
			i += 2
		case c == '=' || c == '>' || c == '<' || c == '!':
			out = append(out, string(c))
			i++
		case c == '"':
			j := i + 1
			for j < len(s) && s[j] != '"' {
				j++
			}
			if j >= len(s) {
				// Unterminated: handed over with its opening quote so
				// the parser refuses it by name.
				out = append(out, s[i:])
				return out
			}
			out = append(out, s[i:j+1])
			i = j + 1
		default:
			j := i
			for j < len(s) && !logTokenBreak(s[j]) {
				j++
			}
			out = append(out, s[i:j])
			i = j
		}
	}
	return out
}

func logTokenBreak(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '(', ')', '=', '<', '>', '!', '&', '|', '"', ',':
		return true
	}
	return false
}

// refuseLogRegex refuses a `%...%` regex in a structured pattern.
//
// Not a shortcut: Go's RE2 accepts a strict SUPERSET of CloudWatch's
// dialect -- CloudWatch states "The `(` and `)` operators are not
// supported. You cannot use parentheses to define a subpattern" --
// so handing the expression to `regexp` would make `%a(b|c)%` work
// against Nimbus and fail against real CloudWatch. A pattern that works
// locally and fails in production is the one direction this emulator
// must not fail in, and there is no honest middle: implementing RE2's
// language under CloudWatch's syntax is a different language with the
// same spelling. AWS also caps a pattern at two regexes, which nothing
// here would enforce.
func refuseLogRegex(pattern string) error {
	if !strings.Contains(pattern, "%") {
		return nil
	}
	return fmt.Errorf("a regular expression (%%...%%) in a filter pattern is not implemented "+
		"by Nimbus: Go's regexp accepts expressions CloudWatch refuses, so a pattern that "+
		"worked here could fail against AWS; use `*` as a wildcard instead (%s)", pattern)
}
