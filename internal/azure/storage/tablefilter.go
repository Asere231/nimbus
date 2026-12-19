package storage

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// $filter on the Table service: Microsoft's "Querying tables and entities",
// read 2026-12-19.
//
//	or         := and ("or" and)*
//	and        := unary ("and" unary)*
//	unary      := "not" (group | property) | group | comparison | property
//	group      := "(" or ")"
//	comparison := property op constant | constant op property
//	op         := eq ne gt ge lt le
//	constant   := 'text' | 12 | 12L | 1.5 | true | false
//	            | datetime'...' | guid'...' | X'..' | binary'..'
//
// What the page says and this enforces: at most 15 comparisons; every part is
// case-sensitive; a quote inside text is doubled; one side of a comparison is
// a property and the other a constant.
//
// Anything else is REFUSED, 400 InvalidInput. It used to be ignored, and an
// ignored clause is a wrong answer that looks right: `n gt 1` returned every
// entity, `n eq 1 or n eq 3` returned none, both with 200.
//
// Four things no Microsoft page states, so they are Nimbus's choices:
//   - "and" binds tighter than "or", as in OData and everywhere else here.
//   - A property an entity does not have makes its comparison false, `ne`
//     included, as for blob tags (tagpred.go). `not (x eq 1)` is the opposite
//     of `x eq 1`, so it DOES hold for an entity with no x.
//   - A constant of another type also makes it false, `ne` included. The page
//     says only that the types must match "for the filter to return valid
//     results".
//   - Int32, Int64 and Double are one type for this: they compare as numbers.

const maxTableComparisons = 15

// tvalue is one side of a comparison, already typed.
type tvalue struct {
	kind byte // 's' text, 'n' number, 'b' bool, 't' time, 'g' guid, 'x' binary
	s    string
	i    *big.Int // a whole number; nil means f holds it
	f    float64
	b    bool
	t    time.Time
	x    []byte
}

// tableProps looks a property up. ok is false when there is none.
type tableProps func(name string) (tvalue, bool)

type tablePredicate func(tableProps) bool

// compareValues orders two values of one kind. ok is false when they cannot
// be compared: different kinds, or a NaN.
func compareValues(a, b tvalue) (int, bool) {
	if a.kind != b.kind {
		return 0, false
	}
	switch a.kind {
	case 's', 'g':
		return strings.Compare(a.s, b.s), true
	case 'x':
		return bytes.Compare(a.x, b.x), true
	case 't':
		return a.t.Compare(b.t), true
	case 'b':
		switch {
		case a.b == b.b:
			return 0, true
		case b.b:
			return -1, true
		}
		return 1, true
	case 'n':
		x, okx := a.float()
		y, oky := b.float()
		if !okx || !oky {
			return 0, false
		}
		return x.Cmp(y), true
	}
	return 0, false
}

// float is exact for a whole number of any size: SetInt takes the precision it
// needs, where a float64 would make an Int64 past 2^53 equal its neighbour.
func (v tvalue) float() (*big.Float, bool) {
	if v.i != nil {
		return new(big.Float).SetInt(v.i), true
	}
	if math.IsNaN(v.f) {
		return nil, false
	}
	return big.NewFloat(v.f), true
}

func compileTableFilter(src string) (tablePredicate, error) {
	if strings.TrimSpace(src) == "" {
		return func(tableProps) bool { return true }, nil
	}
	toks, err := lexTableFilter(src)
	if err != nil {
		return nil, err
	}
	p := &tableFilterParser{toks: toks}
	pred, err := p.or(0)
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != 0 {
		return nil, fmt.Errorf("unexpected %q after a complete expression", t.text)
	}
	if p.comparisons > maxTableComparisons {
		return nil, fmt.Errorf("the filter makes %d comparisons and at most %d are permitted", p.comparisons, maxTableComparisons)
	}
	return pred, nil
}

// --- lexer -----------------------------------------------------------------

// ttoken is a bracket, a word (a property or an operator) or a constant. The
// zero kind is the end.
type ttoken struct {
	kind byte // '(' ')' 'w' 'c'
	text string
	val  tvalue
}

var (
	tableNumber = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]+)?`)
	tableWord   = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_]*`)
	guidShape   = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
)

func lexTableFilter(src string) ([]ttoken, error) {
	var out []ttoken
	for s := src; ; {
		s = strings.TrimLeft(s, " \t\r\n")
		if s == "" {
			return out, nil
		}
		if s[0] == '(' || s[0] == ')' {
			out = append(out, ttoken{kind: s[0], text: s[:1]})
			s = s[1:]
			continue
		}
		tok, rest, err := lexOperand(s)
		if err != nil {
			return nil, err
		}
		// `1L2` and `'a'b` are not two tokens side by side: a space or a
		// bracket has to separate them.
		if rest != "" && !strings.ContainsRune(" \t\r\n()", rune(rest[0])) {
			return nil, fmt.Errorf("cannot read %q", s)
		}
		out, s = append(out, tok), rest
	}
}

func lexOperand(s string) (ttoken, string, error) {
	if s[0] == '\'' {
		text, rest, err := lexQuoted(s)
		return ttoken{kind: 'c', text: text, val: tvalue{kind: 's', s: text}}, rest, err
	}
	if m := tableNumber.FindString(s); m != "" {
		rest := s[len(m):]
		v, ok := numberValue(m)
		if !ok {
			return ttoken{}, "", fmt.Errorf("%q is not a number this can hold", m)
		}
		if strings.HasPrefix(rest, "L") && v.i != nil {
			rest = rest[1:] // an Int64 constant
		}
		return ttoken{kind: 'c', text: m, val: v}, rest, nil
	}
	w := tableWord.FindString(s)
	if w == "" {
		return ttoken{}, "", fmt.Errorf("cannot read %q", s)
	}
	rest := s[len(w):]
	if strings.HasPrefix(rest, "'") {
		text, rest, err := lexQuoted(rest)
		if err != nil {
			return ttoken{}, "", err
		}
		v, err := typedConstant(w, text)
		return ttoken{kind: 'c', text: w + "'" + text + "'", val: v}, rest, err
	}
	if w == "true" || w == "false" {
		return ttoken{kind: 'c', text: w, val: tvalue{kind: 'b', b: w == "true"}}, rest, nil
	}
	return ttoken{kind: 'w', text: w}, rest, nil
}

// lexQuoted reads a 'text' constant, in which two quotes are one.
func lexQuoted(s string) (text, rest string, err error) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		if s[i] != '\'' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 < len(s) && s[i+1] == '\'' {
			b.WriteByte('\'')
			i++
			continue
		}
		return b.String(), s[i+1:], nil
	}
	return "", "", fmt.Errorf("a quote is not closed in %q", s)
}

func typedConstant(prefix, text string) (tvalue, error) {
	switch prefix {
	case "datetime":
		if t, ok := parseTableTime(text); ok {
			return tvalue{kind: 't', t: t}, nil
		}
	case "guid":
		if guidShape.MatchString(text) {
			return tvalue{kind: 'g', s: strings.ToLower(text)}, nil
		}
	case "X", "binary":
		if x, err := hex.DecodeString(text); err == nil {
			return tvalue{kind: 'x', x: x}, nil
		}
	default:
		return tvalue{}, fmt.Errorf("%s'...' is not a kind of constant; they are datetime, guid, X and binary", prefix)
	}
	return tvalue{}, fmt.Errorf("%q is not a valid %s constant", text, prefix)
}

// numberValue reads a JSON or filter number: whole when it is written whole.
func numberValue(s string) (tvalue, bool) {
	if !strings.ContainsAny(s, ".eE") {
		i, ok := new(big.Int).SetString(s, 10)
		return tvalue{kind: 'n', i: i}, ok
	}
	f, err := strconv.ParseFloat(s, 64)
	return tvalue{kind: 'n', f: f}, err == nil
}

func parseTableTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04Z", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// --- parser ----------------------------------------------------------------

type tableFilterParser struct {
	toks        []ttoken
	at          int
	comparisons int
}

func (p *tableFilterParser) peek() ttoken {
	if p.at < len(p.toks) {
		return p.toks[p.at]
	}
	return ttoken{text: "the end of the filter"}
}

func (p *tableFilterParser) next() ttoken {
	t := p.peek()
	p.at++
	return t
}

func (p *tableFilterParser) word(w string) bool {
	if t := p.peek(); t.kind == 'w' && t.text == w {
		p.at++
		return true
	}
	return false
}

func (p *tableFilterParser) or(depth int) (tablePredicate, error) {
	left, err := p.and(depth)
	for err == nil && p.word("or") {
		var right tablePredicate
		if right, err = p.and(depth); err == nil {
			l := left
			left = func(e tableProps) bool { return l(e) || right(e) }
		}
	}
	return left, err
}

func (p *tableFilterParser) and(depth int) (tablePredicate, error) {
	left, err := p.unary(depth)
	for err == nil && p.word("and") {
		var right tablePredicate
		if right, err = p.unary(depth); err == nil {
			l := left
			left = func(e tableProps) bool { return l(e) && right(e) }
		}
	}
	return left, err
}

func (p *tableFilterParser) unary(depth int) (tablePredicate, error) {
	if depth > 50 {
		return nil, fmt.Errorf("the filter nests brackets too deeply")
	}
	if p.word("not") {
		// In OData `not` binds tighter than `eq`, so `not n eq 1` means
		// `(not n) eq 1`. Refused rather than read the other way.
		grouped := p.peek().kind == '('
		inner, err := p.unary(depth + 1)
		if err != nil {
			return nil, err
		}
		if !grouped && p.at >= 2 && p.toks[p.at-2].text != "not" {
			return nil, fmt.Errorf("put what follows not in brackets: not (...)")
		}
		return func(e tableProps) bool { return !inner(e) }, nil
	}
	if p.peek().kind == '(' {
		p.at++
		inner, err := p.or(depth + 1)
		if err != nil {
			return nil, err
		}
		if t := p.next(); t.kind != ')' {
			return nil, fmt.Errorf("expected a closing bracket, found %q", t.text)
		}
		return inner, nil
	}
	return p.comparison()
}

// mirrored turns `2 lt n` into `n gt 2`.
var mirrored = map[string]string{"eq": "eq", "ne": "ne", "gt": "lt", "ge": "le", "lt": "gt", "le": "ge"}

func (p *tableFilterParser) comparison() (tablePredicate, error) {
	left := p.next()
	if left.kind != 'w' && left.kind != 'c' {
		return nil, fmt.Errorf("expected a property or a constant, found %q", left.text)
	}
	if _, isOp := mirrored[left.text]; left.kind == 'w' && (isOp || left.text == "and" || left.text == "or") {
		return nil, fmt.Errorf("expected a property or a constant, found %q", left.text)
	}
	p.comparisons++
	op := p.peek()
	flipped, isOp := mirrored[op.text]
	if op.kind != 'w' || !isOp {
		if op.kind == 'w' && op.text != "and" && op.text != "or" {
			return nil, fmt.Errorf("%q is not an operator; they are eq, ne, gt, ge, lt and le, in lower case", op.text)
		}
		if left.kind == 'c' {
			return nil, fmt.Errorf("the constant %q is compared with nothing", left.text)
		}
		// A Boolean property on its own.
		return compareTo(left.text, "eq", tvalue{kind: 'b', b: true}), nil
	}
	p.at++
	right := p.next()
	switch {
	case left.kind == 'w' && right.kind == 'c':
		return compareTo(left.text, op.text, right.val), nil
	case left.kind == 'c' && right.kind == 'w':
		return compareTo(right.text, flipped, left.val), nil
	}
	return nil, fmt.Errorf("%s needs a property on one side and a constant on the other; it has %q and %q", op.text, left.text, right.text)
}

func compareTo(property, op string, want tvalue) tablePredicate {
	return func(e tableProps) bool {
		got, there := e(property)
		if !there {
			return false
		}
		c, ok := compareValues(got, want)
		if !ok {
			return false
		}
		switch op {
		case "eq":
			return c == 0
		case "ne":
			return c != 0
		case "gt":
			return c > 0
		case "ge":
			return c >= 0
		case "lt":
			return c < 0
		}
		return c <= 0
	}
}

// --- an entity's values ----------------------------------------------------

// value is one property of an entity as the filter sees it.
func (e *Entity) value(name string) (tvalue, bool) {
	switch name {
	case "PartitionKey":
		return tvalue{kind: 's', s: e.PartitionKey}, true
	case "RowKey":
		return tvalue{kind: 's', s: e.RowKey}, true
	case "Timestamp":
		return tvalue{kind: 't', t: e.Timestamp}, true
	}
	switch v := e.Properties[name].(type) {
	case bool:
		return tvalue{kind: 'b', b: v}, true
	case json.Number:
		return numberValue(v.String())
	case float64:
		return tvalue{kind: 'n', f: v}, true
	case string:
		return textValue(e.Types[name], v)
	}
	return tvalue{}, false // absent, or null
}

// textValue reads a property that travels as text, by its declared type.
func textValue(edm, v string) (tvalue, bool) {
	switch edm {
	case edmInt64:
		i, ok := new(big.Int).SetString(v, 10)
		return tvalue{kind: 'n', i: i}, ok
	case edmDouble:
		f, err := strconv.ParseFloat(v, 64) // NaN, INF, Infinity
		return tvalue{kind: 'n', f: f}, err == nil
	case edmDateTime:
		t, ok := parseTableTime(v)
		return tvalue{kind: 't', t: t}, ok
	case edmGUID:
		return tvalue{kind: 'g', s: strings.ToLower(v)}, true
	case edmBinary:
		x, err := base64.StdEncoding.DecodeString(v)
		return tvalue{kind: 'x', x: x}, err == nil
	}
	return tvalue{kind: 's', s: v}, true
}
