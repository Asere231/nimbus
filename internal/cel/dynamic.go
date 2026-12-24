package cel

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Dynamic is an expression about documents whose fields nobody declared, which
// is what a workload identity provider's mapping and condition are: `assertion`
// is whatever the token says. So it is read once and its types are found out
// when it is evaluated
// (docs.cloud.google.com/iam/docs/workload-identity-federation, read
// 2026-12-24, and the functions of cel-go's strings extension it names).
//
// Values are what encoding/json makes of a document, with int64 for a whole
// number: string, bool, int64, float64, nil, []any and map[string]any.
type Dynamic struct{ run eval }

type scope map[string]any
type eval func(scope) (any, error)

// ParseDynamic reads an expression that may ask about the names given.
func ParseDynamic(source string, names ...string) (*Dynamic, error) {
	p := &dyn{parser: parser{src: source}, known: map[string]bool{}}
	for _, n := range names {
		p.known[n] = true
	}
	p.next()
	run := p.expr()
	if p.err == nil && p.tok.kind != tEnd {
		p.fail("unexpected %q", p.tok.text)
	}
	if p.err != nil {
		return nil, p.err
	}
	return &Dynamic{run}, nil
}

// Eval answers the expression's value.
func (d *Dynamic) Eval(vars map[string]any) (any, error) { return d.run(vars) }

type dyn struct {
	parser
	known map[string]bool
}

func (p *dyn) broken() eval { return func(scope) (any, error) { return nil, p.err } }

func (p *dyn) expr() eval {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > 100 {
		p.fail("the expression is nested too deeply")
		return p.broken()
	}
	cond := p.or()
	if !p.accept("?") {
		return cond
	}
	yes := p.or()
	p.expect(":")
	no := p.expr()
	return func(s scope) (any, error) {
		v, err := truth(cond, s)
		if err != nil {
			return nil, err
		}
		if v {
			return yes(s)
		}
		return no(s)
	}
}

func truth(e eval, s scope) (bool, error) {
	v, err := e(s)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s is not true or false", describe(v))
	}
	return b, nil
}

func describe(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case string:
		return strconv.Quote(v)
	case []any:
		return "a list"
	case map[string]any:
		return "a map"
	}
	return fmt.Sprint(v)
}

func (p *dyn) or() eval  { return p.either("||", true, p.and) }
func (p *dyn) and() eval { return p.either("&&", false, p.relation) }

// either is || and &&: one side can settle it whatever the other's error is.
func (p *dyn) either(op string, settles bool, part func() eval) eval {
	left := part()
	for p.accept(op) {
		l, r := left, part()
		left = func(s scope) (any, error) {
			a, aerr := truth(l, s)
			if aerr == nil && a == settles {
				return settles, nil
			}
			b, berr := truth(r, s)
			switch {
			case berr == nil && b == settles:
				return settles, nil
			case aerr != nil:
				return nil, aerr
			case berr != nil:
				return nil, berr
			}
			return !settles, nil
		}
	}
	return left
}

func (p *dyn) relation() eval {
	left := p.sum()
	op := p.tok.text
	if p.tok.kind == tName && op == "in" {
		p.next()
		return two(left, p.sum(), func(a, b any) (any, error) {
			switch b := b.(type) {
			case []any:
				for _, one := range b {
					if same(a, one) {
						return true, nil
					}
				}
				return false, nil
			case map[string]any:
				key, _ := a.(string)
				_, has := b[key]
				return has, nil
			}
			return nil, fmt.Errorf("%s is not a list or a map", describe(b))
		})
	}
	if p.tok.kind != tOp {
		return left
	}
	switch op {
	case "==", "!=":
		p.next()
		return two(left, p.sum(), func(a, b any) (any, error) { return same(a, b) == (op == "=="), nil })
	case "<", "<=", ">", ">=":
		p.next()
		return two(left, p.sum(), func(a, b any) (any, error) {
			if x, y, ok := numbers(a, b); ok {
				return ordered(op, x, y), nil
			}
			x, xok := a.(string)
			y, yok := b.(string)
			if !xok || !yok {
				return nil, fmt.Errorf("%s does not compare %s with %s", op, describe(a), describe(b))
			}
			return ordered(op, float64(strings.Compare(x, y)), 0), nil
		})
	}
	return left
}

func two(l, r eval, f func(a, b any) (any, error)) eval {
	return func(s scope) (any, error) {
		a, err := l(s)
		if err != nil {
			return nil, err
		}
		b, err := r(s)
		if err != nil {
			return nil, err
		}
		return f(a, b)
	}
}

func ordered(op string, a, b float64) bool {
	switch op {
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	}
	return a >= b
}

func numbers(a, b any) (x, y float64, ok bool) {
	number := func(v any) (float64, bool) {
		switch v := v.(type) {
		case int64:
			return float64(v), true
		case float64:
			return v, true
		}
		return 0, false
	}
	x, aok := number(a)
	y, bok := number(b)
	return x, y, aok && bok
}

func same(a, b any) bool {
	if x, ok := a.(int64); ok {
		if y, ok := b.(int64); ok {
			return x == y // exactly, whatever their size
		}
	}
	if x, y, ok := numbers(a, b); ok {
		return x == y
	}
	switch a := a.(type) {
	case []any:
		b, ok := b.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i := range a {
			if !same(a[i], b[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for k := range a {
			if v, has := b[k]; !has || !same(a[k], v) {
				return false
			}
		}
		return true
	}
	switch b.(type) {
	case []any, map[string]any:
		return false
	}
	return a == b
}

func (p *dyn) sum() eval {
	left := p.unary()
	for p.is("+") || p.is("-") {
		op := p.tok.text
		p.next()
		left = two(left, p.unary(), func(a, b any) (any, error) {
			switch x := a.(type) {
			case string:
				if y, ok := b.(string); ok && op == "+" {
					return x + y, nil
				}
			case int64:
				if y, ok := b.(int64); ok {
					if op == "-" {
						y = -y
					}
					return x + y, nil
				}
			case []any:
				if y, ok := b.([]any); ok && op == "+" {
					return append(append([]any{}, x...), y...), nil
				}
			}
			return nil, fmt.Errorf("%s does not go between %s and %s", op, describe(a), describe(b))
		})
	}
	return left
}

func (p *dyn) unary() eval {
	if p.accept("!") {
		n := p.unary()
		return func(s scope) (any, error) { v, err := truth(n, s); return !v, err }
	}
	if p.accept("-") {
		zero := func(scope) (any, error) { return int64(0), nil }
		return two(zero, p.unary(), func(_, b any) (any, error) {
			n, ok := b.(int64)
			if !ok {
				return nil, fmt.Errorf("- takes a number and not %s", describe(b))
			}
			return -n, nil
		})
	}
	n := p.primary()
	for p.err == nil {
		switch {
		case p.accept("["):
			key := p.expr()
			p.expect("]")
			n = two(n, key, pick)
		case p.accept("."):
			name := p.tok.text
			if p.tok.kind != tName {
				p.fail("expected a name after the dot")
				return p.broken()
			}
			p.next()
			if p.is("(") {
				n = p.method(n, name)
				continue
			}
			n = two(n, func(scope) (any, error) { return name, nil }, pick)
		default:
			return n
		}
	}
	return p.broken()
}

// missing is a field or an element that is not there.
type missing struct{ what string }

func (m missing) Error() string { return "there is no " + m.what }

func pick(from, key any) (any, error) {
	switch from := from.(type) {
	case map[string]any:
		if k, ok := key.(string); ok {
			if v, has := from[k]; has {
				return v, nil
			}
			return nil, missing{k}
		}
	case []any:
		if i, ok := key.(int64); ok {
			if i >= 0 && i < int64(len(from)) {
				return from[i], nil
			}
			return nil, missing{fmt.Sprintf("element %d", i)}
		}
	}
	return nil, fmt.Errorf("%s has no %s", describe(from), describe(key))
}

func (p *dyn) primary() eval {
	value := func(v any) eval { return func(scope) (any, error) { return v, nil } }
	tok := p.tok
	switch {
	case tok.kind == tString:
		p.next()
		return value(tok.text)
	case tok.kind == tInt:
		p.next()
		n, err := strconv.ParseInt(tok.text, 10, 64)
		if err != nil {
			p.fail("%s is too large a number", tok.text)
		}
		return value(n)
	case p.accept("("):
		n := p.expr()
		p.expect(")")
		return n
	case p.accept("["):
		items := p.arguments("]")
		return func(s scope) (any, error) { return all(items, s) }
	case tok.kind == tName:
		p.next()
		switch tok.text {
		case "true", "false":
			return value(tok.text == "true")
		case "null":
			return value(nil)
		}
		if p.accept("(") {
			return p.function(tok.text)
		}
		if !p.known[tok.text] {
			p.fail("undeclared reference to %q", tok.text)
		}
		return func(s scope) (any, error) {
			if v, ok := s[tok.text]; ok {
				return v, nil
			}
			return nil, missing{tok.text}
		}
	case tok.kind == tEnd:
		p.fail("the expression ends too soon")
	default:
		p.fail("unexpected %q", tok.text)
	}
	return p.broken()
}

func all(items []eval, s scope) ([]any, error) {
	out := make([]any, len(items))
	for i, item := range items {
		v, err := item(s)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func (p *dyn) arguments(end string) []eval {
	var out []eval
	for !p.is(end) && p.err == nil {
		out = append(out, p.expr())
		if !p.accept(",") {
			break
		}
	}
	p.expect(end)
	return out
}

func (p *dyn) function(name string) eval {
	args := p.arguments(")")
	if p.err != nil {
		return p.broken()
	}
	if len(args) != 1 || name != "has" && name != "size" && name != "string" && name != "int" {
		p.fail("undeclared reference to %q with %d arguments", name, len(args))
		return p.broken()
	}
	return func(s scope) (any, error) {
		v, err := args[0](s)
		if name == "has" {
			if _, not := err.(missing); not {
				return false, nil
			}
			return true, err
		}
		if err != nil {
			return nil, err
		}
		switch name {
		case "size":
			return size(v)
		case "string":
			switch v.(type) {
			case string, bool, int64, float64:
				return fmt.Sprint(v), nil
			}
		case "int":
			switch v := v.(type) {
			case int64:
				return v, nil
			case float64:
				return int64(v), nil
			case string:
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					return n, nil
				}
			}
		}
		return nil, fmt.Errorf("%s() does not take %s", name, describe(v))
	}
}

func size(v any) (any, error) {
	switch v := v.(type) {
	case string:
		return int64(len([]rune(v))), nil
	case []any:
		return int64(len(v)), nil
	case map[string]any:
		return int64(len(v)), nil
	}
	return nil, fmt.Errorf("size() does not take %s", describe(v))
}

// methods are the string functions, by name and number of string arguments.
var methods = map[string]func(on string, args []string) (any, error){
	"startsWith/1": func(on string, a []string) (any, error) { return strings.HasPrefix(on, a[0]), nil },
	"endsWith/1":   func(on string, a []string) (any, error) { return strings.HasSuffix(on, a[0]), nil },
	"contains/1":   func(on string, a []string) (any, error) { return strings.Contains(on, a[0]), nil },
	"matches/1": func(on string, a []string) (any, error) {
		re, err := regexp.Compile(a[0])
		if err != nil {
			return nil, err
		}
		return re.MatchString(on), nil
	},
	"extract/1": func(on string, a []string) (any, error) {
		if !templateOK(a[0]) {
			return nil, fmt.Errorf("%q is not an extraction template", a[0])
		}
		return extract(on, a[0]), nil
	},
	"split/1": func(on string, a []string) (any, error) {
		var out []any
		for _, s := range strings.Split(on, a[0]) {
			out = append(out, s)
		}
		return out, nil
	},
	"replace/2":    func(on string, a []string) (any, error) { return strings.ReplaceAll(on, a[0], a[1]), nil },
	"lowerAscii/0": func(on string, _ []string) (any, error) { return ascii(on, 'A', 'Z', 'a'-'A'), nil },
	"upperAscii/0": func(on string, _ []string) (any, error) { return ascii(on, 'a', 'z', 'A'-'a'), nil },
	"trim/0":       func(on string, _ []string) (any, error) { return strings.TrimSpace(on), nil },
}

func ascii(s string, from, to, by rune) string {
	return strings.Map(func(r rune) rune {
		if r >= from && r <= to {
			return r + by
		}
		return r
	}, s)
}

func (p *dyn) method(on eval, name string) eval {
	p.next() // the parenthesis
	switch name {
	case "exists", "all", "filter", "map":
		return p.macro(on, name)
	}
	args := p.arguments(")")
	if p.err != nil {
		return p.broken()
	}
	if name == "size" && len(args) == 0 {
		return func(s scope) (any, error) {
			v, err := on(s)
			if err != nil {
				return nil, err
			}
			return size(v)
		}
	}
	f, ok := methods[fmt.Sprintf("%s/%d", name, len(args))]
	if !ok && !(name == "join" && len(args) < 2) {
		p.fail("undeclared reference to %q with %d arguments", name, len(args))
		return p.broken()
	}
	return func(s scope) (any, error) {
		v, err := on(s)
		if err != nil {
			return nil, err
		}
		given, err := all(args, s)
		if err != nil {
			return nil, err
		}
		texts := make([]string, len(given))
		for i, a := range given {
			text, ok := a.(string)
			if !ok {
				return nil, fmt.Errorf("%s() does not take %s", name, describe(a))
			}
			texts[i] = text
		}
		if name == "join" {
			return join(v, strings.Join(texts, ""))
		}
		text, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s has no %s()", describe(v), name)
		}
		return f(text, texts)
	}
}

func join(v any, sep string) (any, error) {
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s has no join()", describe(v))
	}
	parts := make([]string, len(list))
	for i, one := range list {
		if parts[i], ok = one.(string); !ok {
			return nil, fmt.Errorf("join() does not take %s", describe(one))
		}
	}
	return strings.Join(parts, sep), nil
}

// macro is list.exists(x, condition) and its like.
func (p *dyn) macro(on eval, name string) eval {
	x := p.tok.text
	if p.tok.kind != tName {
		p.fail("%s() takes a name and an expression", name)
		return p.broken()
	}
	p.next()
	p.expect(",")
	outer := p.known[x]
	p.known[x] = true
	body := p.expr()
	p.known[x] = outer
	p.expect(")")
	return func(s scope) (any, error) {
		v, err := on(s)
		if err != nil {
			return nil, err
		}
		list, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("%s has no %s()", describe(v), name)
		}
		inner := scope{}
		for k, v := range s {
			inner[k] = v
		}
		kept := []any{}
		var failed error
		for _, one := range list {
			inner[x] = one
			if name == "map" {
				v, err := body(inner)
				if err != nil {
					return nil, err
				}
				kept = append(kept, v)
				continue
			}
			holds, err := truth(body, inner)
			switch {
			case err != nil:
				failed = err
			case name == "filter" && holds:
				kept = append(kept, one)
			case name != "filter" && holds == (name == "exists"):
				return holds, nil // one element settles it
			}
		}
		switch {
		case failed != nil:
			return nil, failed
		case name == "exists":
			return false, nil
		case name == "all":
			return true, nil
		}
		return kept, nil
	}
}
