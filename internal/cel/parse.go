package cel

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type kind int

const (
	tEnd kind = iota
	tName
	tString
	tInt
	tOp
)

type token struct {
	kind kind
	text string
}

type parser struct {
	src         string
	pos         int
	tok         token
	err         error
	unsupported string
	depth       int
}

func (p *parser) fail(format string, args ...any) {
	if p.err == nil {
		p.err = fmt.Errorf(format, args...)
	}
	p.tok = token{kind: tEnd}
	p.pos = len(p.src)
}

func (p *parser) next() {
	for p.pos < len(p.src) && strings.IndexByte(" \t\r\n", p.src[p.pos]) >= 0 {
		p.pos++
	}
	if p.pos >= len(p.src) {
		p.tok = token{kind: tEnd}
		return
	}
	rest := p.src[p.pos:]
	c := rest[0]
	take := func(k kind, n int) {
		p.tok = token{k, rest[:n]}
		p.pos += n
	}
	span := func(ok func(byte) bool) int {
		n := 1
		for n < len(rest) && ok(rest[n]) {
			n++
		}
		return n
	}
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	letter := func(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
	switch {
	case letter(c):
		take(tName, span(func(c byte) bool { return letter(c) || digit(c) }))
	case digit(c):
		take(tInt, span(digit))
	case c == '\'' || c == '"':
		p.quoted(rest, c)
	default:
		for _, op := range []string{"&&", "||", "==", "!=", "<=", ">=", "<", ">", "!", "(", ")", "[", "]", ",", ".", "+", "-", "?", ":"} {
			if strings.HasPrefix(rest, op) {
				take(tOp, len(op))
				return
			}
		}
		p.fail("unexpected %q", rest[:1])
	}
}

func (p *parser) quoted(rest string, quote byte) {
	var b strings.Builder
	for i := 1; i < len(rest); i++ {
		switch rest[i] {
		case quote:
			p.tok = token{tString, b.String()}
			p.pos += i + 1
			return
		case '\\':
			i++
			if i == len(rest) {
				break
			}
			switch rest[i] {
			case '\\', '\'', '"', '`', '?':
				b.WriteByte(rest[i])
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			default:
				p.fail("unknown escape \\%c", rest[i])
				return
			}
		default:
			b.WriteByte(rest[i])
		}
	}
	p.fail("a string is not closed")
}

func (p *parser) is(op string) bool { return p.tok.kind == tOp && p.tok.text == op }

func (p *parser) accept(op string) bool {
	if !p.is(op) {
		return false
	}
	p.next()
	return true
}

func (p *parser) expect(op string) {
	if !p.accept(op) {
		if p.tok.kind == tEnd {
			p.fail("expected %q at the end", op)
		} else {
			p.fail("expected %q before %q", op, p.tok.text)
		}
	}
}

// bad stands for what could not be read. The error is already recorded.
var bad = literal{Bool, false}

func (p *parser) want(n node, t Type, what string) {
	if p.err == nil && n.typ() != t {
		p.fail("%s takes a %s and not a %s", what, t, n.typ())
	}
}

// The precedence is CEL's: || below && below comparisons below + and -.

func (p *parser) or() node {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > 100 {
		p.fail("the expression is nested too deeply")
		return bad
	}
	return p.joined("||", p.and)
}

func (p *parser) and() node { return p.joined("&&", p.relation) }

func (p *parser) joined(op string, part func() node) node {
	left := part()
	for p.accept(op) {
		right := part()
		p.want(left, Bool, op)
		p.want(right, Bool, op)
		left = logical{and: op == "&&", l: left, r: right}
	}
	return left
}

func (p *parser) relation() node {
	left := p.sum()
	op := p.tok.text
	if p.tok.kind == tName && op == "in" {
		p.next()
		right := p.sum()
		p.want(left, String, "in")
		p.want(right, List, "in")
		return call{Bool, []node{left, right}, func(a []any) (any, error) {
			for _, one := range a[1].([]string) {
				if one == a[0].(string) {
					return true, nil
				}
			}
			return false, nil
		}}
	}
	if p.tok.kind != tOp {
		return left
	}
	switch op {
	case "==", "!=", "<", "<=", ">", ">=":
	default:
		return left
	}
	p.next()
	right := p.sum()
	if p.err != nil {
		return bad
	}
	if left.typ() != right.typ() || left.typ() == List || left.typ() == Bool && op != "==" && op != "!=" {
		p.fail("%s does not compare a %s with a %s", op, left.typ(), right.typ())
		return bad
	}
	return call{Bool, []node{left, right}, func(a []any) (any, error) { return compare(op, a[0], a[1]), nil }}
}

func (p *parser) sum() node {
	left := p.unary()
	for p.is("+") || p.is("-") {
		plus := p.is("+")
		p.next()
		right := p.unary()
		if p.err != nil {
			return bad
		}
		switch {
		case left.typ() == Timestamp && right.typ() == Duration:
			left = call{Timestamp, []node{left, right}, func(a []any) (any, error) {
				d := a[1].(time.Duration)
				if !plus {
					d = -d
				}
				return a[0].(time.Time).Add(d), nil
			}}
		case left.typ() == Int && right.typ() == Int:
			left = call{Int, []node{left, right}, func(a []any) (any, error) {
				if plus {
					return a[0].(int64) + a[1].(int64), nil
				}
				return a[0].(int64) - a[1].(int64), nil
			}}
		default:
			p.fail("a %s and a %s cannot be added", left.typ(), right.typ())
			return bad
		}
	}
	return left
}

func (p *parser) unary() node {
	if p.accept("!") {
		n := p.unary()
		p.want(n, Bool, "!")
		return call{Bool, []node{n}, func(a []any) (any, error) { return !a[0].(bool), nil }}
	}
	if p.accept("-") {
		n := p.unary()
		p.want(n, Int, "-")
		return call{Int, []node{n}, func(a []any) (any, error) { return -a[0].(int64), nil }}
	}
	n := p.primary()
	for p.err == nil && p.accept(".") {
		name := p.tok.text
		if p.tok.kind != tName {
			p.fail("expected a function after the dot")
			return bad
		}
		p.next()
		n = p.method(n, name)
	}
	return n
}

func (p *parser) primary() node {
	tok := p.tok
	switch {
	case tok.kind == tString:
		p.next()
		return literal{String, tok.text}
	case tok.kind == tInt:
		p.next()
		n, err := strconv.ParseInt(tok.text, 10, 64)
		if err != nil {
			p.fail("%s is too large a number", tok.text)
		}
		return literal{Int, n}
	case p.accept("("):
		n := p.or()
		p.expect(")")
		return n
	case p.accept("["):
		return p.list()
	case tok.kind == tName:
		return p.name()
	case tok.kind == tEnd:
		p.fail("the expression ends too soon")
	default:
		p.fail("unexpected %q", tok.text)
	}
	return bad
}

func (p *parser) list() node {
	items := []string{}
	for !p.is("]") && p.err == nil {
		if p.tok.kind != tString {
			p.fail("a list holds strings")
			break
		}
		items = append(items, p.tok.text)
		p.next()
		if !p.accept(",") {
			break
		}
	}
	p.expect("]")
	return literal{List, items}
}

// name reads a dotted name: a variable, a literal, or a function's.
func (p *parser) name() node {
	name := p.tok.text
	p.next()
	if name == "true" || name == "false" {
		return literal{Bool, name == "true"}
	}
	for {
		if t, ok := variables[name]; ok {
			return variable{name, t}
		}
		if t, ok := unsupportedNames[name]; ok {
			return p.notHere(name, t)
		}
		if p.is("(") {
			return p.function(name)
		}
		if !p.is(".") {
			p.fail("undeclared reference to %q", name)
			return bad
		}
		p.next()
		if p.tok.kind != tName {
			p.fail("expected a name after %q", name+".")
			return bad
		}
		name += "." + p.tok.text
		p.next()
	}
}

func (p *parser) notHere(name string, t Type) node {
	if p.unsupported == "" {
		p.unsupported = name
	}
	return literal{t, map[Type]any{Bool: false, Int: int64(0), String: "", List: []string{}}[t]}
}

func (p *parser) args() []node {
	p.expect("(")
	var out []node
	for !p.is(")") && p.err == nil {
		out = append(out, p.or())
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	return out
}

// text is a call's only argument, which has to be written out: a date or a
// template is checked when the policy is set and not when it is asked.
func (p *parser) text(name string, args []node) (string, bool) {
	if p.err != nil {
		return "", false
	}
	if len(args) == 1 {
		if l, ok := args[0].(literal); ok && l.t == String {
			return l.v.(string), true
		}
	}
	p.fail("%s takes one string", name)
	return "", false
}

func (p *parser) function(name string) node {
	args := p.args()
	if t, ok := unsupportedCalls[name]; ok {
		return p.notHere(name+"()", t)
	}
	switch name {
	case "timestamp", "date":
		layout := map[string]string{"timestamp": time.RFC3339, "date": "2006-01-02"}[name]
		// From an attribute's own text, as extract() gives it, the date can
		// only be read when it is asked.
		if len(args) == 1 && args[0].typ() == String {
			if _, written := args[0].(literal); !written {
				return call{Timestamp, args, func(a []any) (any, error) { return time.Parse(layout, a[0].(string)) }}
			}
		}
		s, ok := p.text(name+"()", args)
		if !ok {
			return bad
		}
		t, err := time.Parse(layout, s)
		if err != nil {
			p.fail("%q is not a %s", s, name)
		}
		return literal{Timestamp, t}
	case "duration":
		s, ok := p.text("duration()", args)
		if !ok {
			return bad
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			p.fail("%q is not a duration", s)
		}
		return literal{Duration, d}
	case "api.getAttribute":
		if len(args) == 2 {
			if l, ok := args[0].(literal); ok && l.t == String {
				return attribute{l.v.(string), args[1]}
			}
		}
		p.fail("api.getAttribute() takes a name and a default")
		return bad
	}
	p.fail("undeclared reference to %q", name)
	return bad
}

func (p *parser) method(on node, name string) node {
	if !p.is("(") {
		p.fail("undeclared reference to %q", name)
		return bad
	}
	args := p.args()
	if p.err != nil {
		return bad
	}
	if part, ok := dateParts[name]; ok && on.typ() == Timestamp {
		loc := time.UTC
		if len(args) > 0 {
			s, ok := p.text(name+"()", args)
			if !ok {
				return bad
			}
			var err error
			if loc, err = zone(s); err != nil {
				p.fail("%v", err)
				return bad
			}
		}
		return call{Int, []node{on}, func(a []any) (any, error) { return int64(part(a[0].(time.Time).In(loc))), nil }}
	}
	one := func(t Type) bool {
		if len(args) != 1 || args[0].typ() != t {
			p.fail("%s() takes one %s", name, t)
			return false
		}
		return true
	}
	switch {
	case on.typ() == String && (name == "startsWith" || name == "endsWith"):
		if !one(String) {
			return bad
		}
		has := strings.HasPrefix
		if name == "endsWith" {
			has = strings.HasSuffix
		}
		return call{Bool, []node{on, args[0]}, func(a []any) (any, error) { return has(a[0].(string), a[1].(string)), nil }}
	case on.typ() == String && name == "extract":
		t, ok := p.text("extract()", args)
		if !ok {
			return bad
		}
		if !templateOK(t) {
			p.fail("%q is not an extraction template", t)
			return bad
		}
		return call{String, []node{on}, func(a []any) (any, error) { return extract(a[0].(string), t), nil }}
	case on.typ() == List && name == "hasOnly":
		if !one(List) {
			return bad
		}
		return call{Bool, []node{on, args[0]}, func(a []any) (any, error) {
			allowed := map[string]bool{}
			for _, s := range a[1].([]string) {
				allowed[s] = true
			}
			for _, s := range a[0].([]string) {
				if !allowed[s] {
					return false, nil
				}
			}
			return true, nil
		}}
	}
	p.fail("a %s has no function %s()", on.typ(), name)
	return bad
}
