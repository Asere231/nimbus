// Package abac reads and evaluates the condition of an Azure role assignment:
// "Storage Blob Data Reader, but only in container docs".
//
// The language is Microsoft's, from the page "Azure role assignment condition
// format and syntax" (learn.microsoft.com/azure/role-based-access-control/
// conditions-format, read 2026-12-23). This package knows the language and
// which attributes exist. What a request's attributes ARE is told to it by
// Facts, from the server that has the request.
//
// Where the page is silent, a condition is refused rather than accepted: one
// that works here and not in Azure is the only kind of mistake that matters.
package abac

import (
	"fmt"
	"regexp"
	"strings"
)

// Invalid is a condition that cannot be read. Msg says where and why.
type Invalid struct{ Msg string }

func (e *Invalid) Error() string { return e.Msg }

func invalid(format string, args ...any) error {
	return &Invalid{fmt.Sprintf(format, args...)}
}

// Condition is one that has been read.
type Condition struct{ root node }

// The limits are Nimbus's, and stop a condition from exhausting the parser.
const (
	maxLength = 64 << 10
	maxDepth  = 100
)

// Parse reads a condition.
func Parse(text string) (*Condition, error) {
	if len(text) > maxLength {
		return nil, invalid("it is longer than %d bytes", maxLength)
	}
	tokens, err := lex(text)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	root, err := p.expression(0)
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tokEnd {
		return nil, invalid("%s was not expected after a complete expression", t)
	}
	return &Condition{root}, nil
}

// --- tokens ----------------------------------------------------------------

type tokenKind int

const (
	tokEnd tokenKind = iota
	tokPunct
	tokWord
	tokString
	tokAttribute
)

type token struct {
	kind tokenKind
	text string // the source text for punctuation and words, the content otherwise
	attr Attribute
}

func (t token) String() string {
	switch t.kind {
	case tokEnd:
		return "the end"
	case tokString:
		return "'" + t.text + "'"
	case tokAttribute:
		return t.attr.String()
	}
	return t.text
}

func isWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == ':' || c == '-' || c == '.' || c == '_'
}

func lex(s string) ([]token, error) {
	var out []token
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case strings.HasPrefix(s[i:], "&&"), strings.HasPrefix(s[i:], "||"):
			out = append(out, token{kind: tokPunct, text: s[i : i+2]})
			i += 2
		case strings.IndexByte("(){},!", c) >= 0:
			out = append(out, token{kind: tokPunct, text: string(c)})
			i++
		case c == '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return nil, invalid("a quoted value has no closing quote: %.40s", s[i:])
			}
			out = append(out, token{kind: tokString, text: s[i+1 : i+1+end]})
			i += end + 2
		case c == '@':
			open, end := strings.IndexByte(s[i:], '['), strings.IndexByte(s[i:], ']')
			if open < 0 || end < open {
				return nil, invalid("an attribute is written @Source[name], and this is not: %.60s", s[i:])
			}
			a, err := parseAttribute(s[i+1:i+open], s[i+open+1:i+end])
			if err != nil {
				return nil, err
			}
			out = append(out, token{kind: tokAttribute, attr: a})
			i += end + 1
		case isWord(c):
			j := i
			for j < len(s) && isWord(s[j]) {
				j++
			}
			out = append(out, token{kind: tokWord, text: s[i:j]})
			i = j
		default:
			return nil, invalid("%q is not part of a condition: %.40s", firstRune(s[i:]), s[i:])
		}
	}
	return out, nil
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return ""
}

// --- the grammar -----------------------------------------------------------

type parser struct {
	tokens []token
	at     int
}

func (p *parser) peek() token {
	if p.at < len(p.tokens) {
		return p.tokens[p.at]
	}
	return token{}
}

func (p *parser) next() token {
	t := p.peek()
	p.at++
	return t
}

func (p *parser) punct(text string) error {
	if t := p.next(); t.kind != tokPunct || t.text != text {
		return invalid("%q was expected, and %s is there", text, t)
	}
	return nil
}

// joins answers which logical operator a token is, or "".
func joins(t token) string {
	switch {
	case t.kind == tokWord && t.text == "AND", t.kind == tokPunct && t.text == "&&":
		return "AND"
	case t.kind == tokWord && t.text == "OR", t.kind == tokPunct && t.text == "||":
		return "OR"
	}
	return ""
}

// expression reads terms joined by ONE operator. Microsoft calls "a AND b OR
// c" ambiguous and says "You must add parentheses", so the two may not be
// mixed: picking an order here would decide it for the writer.
func (p *parser) expression(depth int) (node, error) {
	if depth > maxDepth {
		return nil, invalid("it is nested more than %d deep", maxDepth)
	}
	first, err := p.term(depth)
	if err != nil {
		return nil, err
	}
	op := joins(p.peek())
	if op == "" {
		return first, nil
	}
	all := []node{first}
	for {
		next := joins(p.peek())
		if next == "" {
			return logic{op, all}, nil
		}
		if next != op {
			return nil, invalid("AND and OR are mixed without parentheses, so their order is ambiguous")
		}
		p.next()
		n, err := p.term(depth)
		if err != nil {
			return nil, err
		}
		all = append(all, n)
	}
}

func (p *parser) term(depth int) (node, error) {
	if depth > maxDepth {
		return nil, invalid("it is nested more than %d deep", maxDepth)
	}
	t := p.peek()
	switch {
	case t.kind == tokPunct && t.text == "(":
		p.next()
		n, err := p.expression(depth + 1)
		if err != nil {
			return nil, err
		}
		return n, p.punct(")")
	case t.kind == tokPunct && t.text == "!", t.kind == tokWord && t.text == "NOT":
		p.next()
		n, err := p.term(depth + 1)
		if err != nil {
			return nil, err
		}
		return not{n}, nil
	case t.kind == tokWord && (t.text == "ActionMatches" || t.text == "SubOperationMatches"):
		p.next()
		if err := p.punct("{"); err != nil {
			return nil, err
		}
		v := p.next()
		if v.kind != tokString || v.text == "" {
			return nil, invalid("%s takes one quoted pattern, and %s is there", t.text, v)
		}
		return matches{sub: t.text == "SubOperationMatches", pattern: v.text}, p.punct("}")
	case t.kind == tokWord && t.text == "Exists":
		p.next()
		a := p.next()
		if a.kind != tokAttribute {
			return nil, invalid("Exists takes an attribute, and %s is there", a)
		}
		return exists{a.attr}, nil
	}
	return p.comparison()
}

func (p *parser) comparison() (node, error) {
	left, err := p.operand()
	if err != nil {
		return nil, err
	}
	w := p.next()
	op, ok := operators[w.text]
	if w.kind != tokWord || !ok {
		return nil, invalid("a comparison operator was expected after %s, and %s is there", left, w)
	}
	right, err := p.operand()
	if err != nil {
		return nil, err
	}
	c := comparison{left, right, op}
	return c, c.check()
}

// operand is an attribute, one value, or a set of values.
type operand struct {
	attr   *Attribute
	values []string
	typ    valueType
	set    bool
}

func (o operand) String() string {
	if o.attr != nil {
		return o.attr.String()
	}
	quoted := make([]string, len(o.values))
	for i, v := range o.values {
		quoted[i] = v
		if o.typ == typeString {
			quoted[i] = "'" + v + "'"
		}
	}
	if o.set {
		return "{" + strings.Join(quoted, ", ") + "}"
	}
	return strings.Join(quoted, "")
}

func (p *parser) operand() (operand, error) {
	t := p.next()
	if t.kind == tokAttribute {
		return operand{attr: &t.attr, typ: t.attr.typ}, nil
	}
	if t.kind != tokPunct || t.text != "{" {
		v, typ, err := literal(t)
		return operand{values: []string{v}, typ: typ}, err
	}
	o := operand{set: true}
	for {
		v, typ, err := literal(p.next())
		if err != nil {
			return o, err
		}
		if len(o.values) > 0 && typ != o.typ {
			return o, invalid("a set holds values of one kind, and %s is not like the ones before it", v)
		}
		o.values, o.typ = append(o.values, v), typ
		end := p.next()
		if end.kind == tokPunct && end.text == "}" {
			return o, nil
		}
		if end.kind != tokPunct || end.text != "," {
			return o, invalid("a set is written {a, b}, and %s is in one", end)
		}
	}
}

var (
	guidText    = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	integerText = regexp.MustCompile(`^-?[0-9]{1,18}$`)
)

func literal(t token) (string, valueType, error) {
	switch {
	case t.kind == tokString:
		return t.text, typeString, nil
	case t.kind != tokWord:
	case t.text == "true" || t.text == "false":
		return t.text, typeBool, nil
	case integerText.MatchString(t.text):
		return t.text, typeNumber, nil
	case guidText.MatchString(t.text):
		return t.text, typeGUID, nil
	}
	return "", 0, invalid("a value or an attribute was expected, and %s is there", t)
}
