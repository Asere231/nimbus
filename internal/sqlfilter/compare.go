package sqlfilter

import (
	"fmt"
	"strings"
)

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
