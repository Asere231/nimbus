// Package sqlfilter evaluates the SQL-like conditions two Azure services
// filter by: a Service Bus subscription rule's SqlFilter ("SQLFilter syntax")
// and an Event Grid client group's query ("How to create client group
// queries?"), both read 2026-12-23.
//
// A property a message does not have makes a comparison UNKNOWN, as SQL's
// NULL does: neither it nor its NOT is true. What the grammar has and this
// does not (arithmetic, parameters, newid and p functions) is refused.
package sqlfilter

import (
	"fmt"
	"strconv"
	"strings"
)

// Dialect says which of the two grammars is meant.
type Dialect int

const (
	ServiceBus Dialect = iota
	// ClientGroup has no NOT, LIKE, IS NULL or EXISTS, takes a string in
	// either kind of quotes and writes a set in square brackets.
	ClientGroup
)

// Lookup answers a property: a string, an int64, a float64, a bool or, for a
// client's attribute, a []string, of which any may match. false when absent.
type Lookup func(name string) (any, bool)

type truth int

const (
	no truth = iota
	yes
	unknown
)

func of(b bool) truth {
	if b {
		return yes
	}
	return no
}

// Filter is a parsed condition.
type Filter struct {
	eval func(Lookup) truth
	// Names are the properties it reads, as they are looked up.
	Names []string
}

// Match reports whether the condition is true.
func (f *Filter) Match(l Lookup) bool { return f.eval(l) == yes }

type token struct {
	kind byte // 'i' identifier, 's' string, 'n' number, 'o' operator or punctuation, 0 the end
	text string
	num  any
}

type parser struct {
	d     Dialect
	toks  []token
	i     int
	names []string
}

// Parse reads a condition.
func Parse(d Dialect, s string) (*Filter, error) {
	p := &parser{d: d}
	if err := p.lex(s); err != nil {
		return nil, err
	}
	e, err := p.or(0)
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != 0 {
		return nil, fmt.Errorf("%q is not expected there", t.text)
	}
	return &Filter{e, p.names}, nil
}

func letter(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
func digit(c byte) bool { return c >= '0' && c <= '9' }

func (p *parser) lex(s string) error {
	scope := "" // of the delimited identifier that follows it: sys.[Label]
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '\'' || c == '"' || c == '[' && p.d == ServiceBus:
			end := c
			if c == '[' {
				end = ']'
			}
			var b strings.Builder
			j := i + 1
			for ; ; j++ {
				if j >= len(s) {
					return fmt.Errorf("the quote that opens at %q is not closed", s[i:])
				}
				if s[j] == end {
					if j+1 < len(s) && s[j+1] == end { // doubled: itself
						j++
					} else {
						break
					}
				}
				b.WriteByte(s[j])
			}
			kind := byte('s')
			if c != '\'' && p.d == ServiceBus {
				kind = 'i' // a delimited identifier
			}
			p.toks = append(p.toks, token{kind: kind, text: scope + b.String()})
			scope = ""
			i = j + 1
		case letter(c):
			j := i
			for j < len(s) && (letter(s[j]) || digit(s[j]) || s[j] == '.' || s[j] == '-' && p.d == ServiceBus && j+1 < len(s) && (letter(s[j+1]) || digit(s[j+1]))) {
				j++
			}
			word := s[i:j]
			if strings.HasSuffix(word, ".") && p.d == ServiceBus && j < len(s) && (s[j] == '[' || s[j] == '"') {
				scope, i = word, j
				continue
			}
			p.toks = append(p.toks, token{kind: 'i', text: word})
			i = j
		case digit(c) || c == '-' && i+1 < len(s) && digit(s[i+1]):
			j := i + 1
			for j < len(s) && (digit(s[j]) || s[j] == '.' || s[j] == 'e' || s[j] == 'E' || (s[j] == '-' || s[j] == '+') && (s[j-1] == 'e' || s[j-1] == 'E')) {
				j++
			}
			t := token{kind: 'n', text: s[i:j]}
			if n, err := strconv.ParseInt(t.text, 10, 64); err == nil {
				t.num = n
			} else if f, err := strconv.ParseFloat(t.text, 64); err == nil {
				t.num = f
			} else {
				return fmt.Errorf("%q is not a number", t.text)
			}
			p.toks = append(p.toks, t)
			i = j
		default:
			for _, op := range []string{"<>", "!=", "<=", ">=", "=", "<", ">", "(", ")", ",", "[", "]"} {
				if strings.HasPrefix(s[i:], op) {
					p.toks = append(p.toks, token{kind: 'o', text: op})
					i += len(op)
					op = ""
				}
				if op == "" {
					goto next
				}
			}
			return fmt.Errorf("%q is not supported", string(c))
		next:
		}
	}
	return nil
}

func (p *parser) peek() token {
	if p.i < len(p.toks) {
		return p.toks[p.i]
	}
	return token{}
}

func (p *parser) word(w string) bool {
	if t := p.peek(); t.kind == 'i' && strings.EqualFold(t.text, w) {
		p.i++
		return true
	}
	return false
}

func (p *parser) punct(s string) bool {
	if t := p.peek(); t.kind == 'o' && t.text == s {
		p.i++
		return true
	}
	return false
}

type expr = func(Lookup) truth

func (p *parser) or(depth int) (expr, error) {
	if depth > 50 {
		return nil, fmt.Errorf("the condition is nested too deeply")
	}
	left, err := p.and(depth)
	for err == nil && p.word("or") {
		var right expr
		l := left
		if right, err = p.and(depth); err == nil {
			left = func(x Lookup) truth {
				a, b := l(x), right(x)
				if a == yes || b == yes {
					return yes
				}
				if a == unknown || b == unknown {
					return unknown
				}
				return no
			}
		}
	}
	return left, err
}

func (p *parser) and(depth int) (expr, error) {
	left, err := p.not(depth)
	for err == nil && p.word("and") {
		var right expr
		l := left
		if right, err = p.not(depth); err == nil {
			left = func(x Lookup) truth {
				a, b := l(x), right(x)
				if a == no || b == no {
					return no
				}
				if a == unknown || b == unknown {
					return unknown
				}
				return yes
			}
		}
	}
	return left, err
}

func invert(e expr) expr {
	return func(x Lookup) truth {
		switch e(x) {
		case yes:
			return no
		case no:
			return yes
		}
		return unknown
	}
}

func (p *parser) not(depth int) (expr, error) {
	if p.d == ServiceBus && p.word("not") {
		e, err := p.not(depth + 1)
		if depth > 50 {
			return nil, fmt.Errorf("the condition is nested too deeply")
		}
		if err != nil {
			return nil, err
		}
		return invert(e), nil
	}
	if p.punct("(") {
		e, err := p.or(depth + 1)
		if err == nil && !p.punct(")") {
			err = fmt.Errorf("a bracket is not closed")
		}
		return e, err
	}
	return p.predicate()
}

// operand is a constant or a property.
type operand struct {
	name  string
	value any
}

func (o operand) get(l Lookup) (any, bool) {
	if o.name == "" {
		return o.value, true
	}
	return l(o.name)
}

func (p *parser) operand() (operand, error) {
	t := p.peek()
	p.i++
	switch t.kind {
	case 's':
		return operand{value: t.text}, nil
	case 'n':
		return operand{value: t.num}, nil
	case 'i':
		if strings.EqualFold(t.text, "true") || strings.EqualFold(t.text, "false") {
			return operand{value: strings.EqualFold(t.text, "true")}, nil
		}
		if p.peek().text == "(" && p.peek().kind == 'o' {
			return operand{}, fmt.Errorf("the function %s is not supported", t.text)
		}
		p.names = append(p.names, t.text)
		return operand{name: t.text}, nil
	case 0:
		return operand{}, fmt.Errorf("the condition ends where a value belongs")
	}
	return operand{}, fmt.Errorf("%q is not a value", t.text)
}

func (p *parser) predicate() (expr, error) {
	if p.d == ServiceBus && p.word("exists") {
		if !p.punct("(") {
			return nil, fmt.Errorf("EXISTS needs a property in brackets")
		}
		o, err := p.operand()
		if err != nil || o.name == "" || !p.punct(")") {
			return nil, fmt.Errorf("EXISTS needs one property in brackets")
		}
		return func(l Lookup) truth { _, ok := l(o.name); return of(ok) }, nil
	}
	left, err := p.operand()
	if err != nil {
		return nil, err
	}
	if p.d == ServiceBus && p.word("is") {
		negated := p.word("not")
		if !p.word("null") {
			return nil, fmt.Errorf("IS is followed by NULL or NOT NULL")
		}
		return func(l Lookup) truth { _, ok := left.get(l); return of(ok == negated) }, nil
	}
	negated := p.d == ServiceBus && p.word("not")
	switch {
	case p.word("in"):
		set, err := p.set()
		if err != nil {
			return nil, err
		}
		return maybe(negated, func(l Lookup) truth {
			v, ok := left.get(l)
			if !ok {
				return unknown
			}
			for _, one := range set {
				if compare(v, one, "=") == yes {
					return yes
				}
			}
			return no
		}), nil
	case p.d == ServiceBus && p.word("like"):
		return p.like(left, negated)
	}
	if negated {
		return nil, fmt.Errorf("NOT there is followed by IN or LIKE")
	}
	t := p.peek()
	if t.kind == 'o' && strings.Contains(" = <> != < > <= >= ", " "+t.text+" ") {
		p.i++
		right, err := p.operand()
		if err != nil {
			return nil, err
		}
		return func(l Lookup) truth {
			a, ok := left.get(l)
			b, ok2 := right.get(l)
			if !ok || !ok2 {
				return unknown
			}
			return compare(a, b, t.text)
		}, nil
	}
	// A boolean property, or TRUE, is a condition by itself.
	if v, isBool := left.value.(bool); p.d == ServiceBus && (isBool || left.name != "") {
		return func(l Lookup) truth {
			if left.name == "" {
				return of(v)
			}
			got, _ := l(left.name)
			if b, ok := got.(bool); ok {
				return of(b)
			}
			return unknown
		}, nil
	}
	return nil, fmt.Errorf("a comparison is missing after %q", p.toks[p.i-1].text)
}

func maybe(negated bool, e expr) expr {
	if negated {
		return invert(e)
	}
	return e
}

func (p *parser) set() ([]any, error) {
	open, end := "(", ")"
	if p.d == ClientGroup {
		open, end = "[", "]"
	}
	if !p.punct(open) {
		return nil, fmt.Errorf("IN is followed by a set in %s%s", open, end)
	}
	var out []any
	for {
		o, err := p.operand()
		if err != nil {
			return nil, err
		}
		if o.name != "" {
			return nil, fmt.Errorf("a set holds constants, not %s", o.name)
		}
		out = append(out, o.value)
		if p.punct(end) {
			return out, nil
		}
		if !p.punct(",") {
			return nil, fmt.Errorf("the set after IN is not closed")
		}
	}
}

func (p *parser) like(left operand, negated bool) (expr, error) {
	pat := p.peek()
	if pat.kind != 's' {
		return nil, fmt.Errorf("LIKE is followed by a pattern in quotes")
	}
	p.i++
	esc := ""
	if p.word("escape") {
		if esc = p.peek().text; p.peek().kind != 's' || len([]rune(esc)) != 1 {
			return nil, fmt.Errorf("ESCAPE is followed by one character in quotes")
		}
		p.i++
	}
	pattern := likePattern(pat.text, esc)
	return maybe(negated, func(l Lookup) truth {
		v, ok := left.get(l)
		if !ok {
			return unknown
		}
		s, isText := v.(string)
		return of(isText && likeMatch(pattern, []rune(s)))
	}), nil
}

// likeRune is one place in a pattern: a character, _ or %.
type likeRune struct {
	r    rune
	kind byte // 0, '_' or '%'
}

func likePattern(p, esc string) []likeRune {
	var out []likeRune
	in := []rune(p)
	for i := 0; i < len(in); i++ {
		switch {
		case esc != "" && string(in[i]) == esc && i+1 < len(in):
			i++
			out = append(out, likeRune{r: in[i]})
		case in[i] == '_' || in[i] == '%':
			out = append(out, likeRune{kind: byte(in[i])})
		default:
			out = append(out, likeRune{r: in[i]})
		}
	}
	return out
}

// likeMatch gives the last % one character more each time what follows it does
// not fit. An earlier % never needs another, so the work is at most the text
// times the pattern.
func likeMatch(p []likeRune, s []rune) bool {
	i, j, wild, from := 0, 0, -1, 0
	for j < len(s) {
		switch {
		case i < len(p) && p[i].kind == '%':
			wild, from = i, j
			i++
		case i < len(p) && (p[i].kind == '_' || p[i].kind == 0 && p[i].r == s[j]):
			i++
			j++
		case wild >= 0:
			from++
			i, j = wild+1, from
		default:
			return false
		}
	}
	for i < len(p) && p[i].kind == '%' {
		i++
	}
	return i == len(p)
}

func number(v any) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

func compare(a, b any, op string) truth {
	if list, ok := b.([]string); ok {
		a, b = list, a
		op = map[string]string{"<": ">", ">": "<", "<=": ">=", ">=": "<="}[op] + map[string]string{"=": "=", "<>": "<>", "!=": "!="}[op]
	}
	if list, ok := a.([]string); ok {
		if op == "<>" || op == "!=" {
			return invert(func(Lookup) truth { return compare(a, b, "=") })(nil)
		}
		for _, one := range list {
			if compare(one, b, op) == yes {
				return yes
			}
		}
		return no
	}
	order := 0
	x, isNum := number(a)
	y, isNum2 := number(b)
	i, isInt := a.(int64)
	j, isInt2 := b.(int64)
	s, isText := a.(string)
	t, isText2 := b.(string)
	switch {
	case isInt && isInt2: // not by way of a float, which would lose digits
		order = cmp(i < j, i > j)
	case isNum && isNum2:
		order = cmp(x < y, x > y)
	case isText && isText2:
		order = strings.Compare(s, t)
	default:
		p, ok := a.(bool)
		q, ok2 := b.(bool)
		if !ok || !ok2 {
			return unknown // of different kinds
		}
		order = cmp(!p && q, p && !q)
	}
	switch op {
	case "=":
		return of(order == 0)
	case "<>", "!=":
		return of(order != 0)
	case "<":
		return of(order < 0)
	case ">":
		return of(order > 0)
	case "<=":
		return of(order <= 0)
	}
	return of(order >= 0)
}

func cmp(less, more bool) int {
	if less {
		return -1
	}
	if more {
		return 1
	}
	return 0
}
