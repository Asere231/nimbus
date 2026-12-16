package storage

import (
	"fmt"
	"strings"
)

// The TagsPredicate grammar: one parser, two dialects.
//
// Microsoft documents TWO grammars for one idea, and says so outright on
// the "Manage and find Azure Blob data with blob index tags" page (read
// 2026-12-15): "There are two additional operators, not equal and logical
// or, that are allowed in the conditional `x-ms-if-tags` header for blob
// operations but do not exist in the `Find Blobs by Tags` operation."
//
//	HEADER  (x-ms-if-tags, x-ms-source-if-tags)
//	        = <> > >= < <= AND OR, parentheses,
//	        "A TagsPredicate might include at most 10 logical operations."
//	FILTER  (where= on Find Blobs by Tags)
//	        = > >= < <= AND, plus @container.
//	        No <>, no OR, and no stated limit.
//
// Shared, from both pages: "All tag values are strings, and the supported
// binary relational operators use a lexicographic sorting of the tag
// values"; "Tag values must be enclosed in single quotes"; and "If tag
// names are regular SQL identifiers, they might be present without
// escaping. If they contain any special characters, they must be
// delimited with double quotes".
//
// THE FILTER DIALECT REFUSES ITS TWO MISSING OPERATORS BY NAME rather
// than quietly accepting them. Accepting one would make an expression that
// works against Nimbus fail against real Azure, which is the one direction
// this emulator must not fail in; and an expression Microsoft rejects is
// not one whose meaning Nimbus may invent.
//
// Two things Microsoft states NOWHERE, on either surface, and which are
// therefore NIMBUS'S, said here rather than passed off as Azure's:
//
//   - PRECEDENCE. The conditional-headers page says only that parentheses
//     "might be used to group logical expressions and control canonical
//     order of operation" and gives no precedence at all. AND binds
//     tighter than OR, which is the SQL subset it claims to be, and is
//     what DynamoDB's condition parser and CloudWatch's filter patterns
//     already do in this repo -- both of which were silently WRONG items
//     before, because a flat left-to-right fold computes `(A OR B) AND C`
//     where SQL computes `A OR (B AND C)`.
//   - AN ABSENT TAG. Every comparison against a tag the blob does not
//     carry is FALSE, `<>` included. That is SQL's three-valued UNKNOWN
//     collapsed to false, and it is what "perform the operation only if
//     the predicate evaluates to true against the blob's tags" reads as.
//     Reading `<>` as true for an absent tag would make a predicate ABOUT
//     a tag match a blob that has never heard of it.

type tagDialect int

const (
	// tagDialectHeader is x-ms-if-tags and x-ms-source-if-tags.
	tagDialectHeader tagDialect = iota
	// tagDialectFilter is the `where` parameter of Find Blobs by Tags.
	tagDialectFilter
)

func (d tagDialect) String() string {
	if d == tagDialectFilter {
		return "Find Blobs by Tags"
	}
	return "x-ms-if-tags"
}

// maxTagLogicalOps is Microsoft's "A TagsPredicate might include at most
// 10 logical operations", counted as the AND and OR operators themselves:
// eleven comparisons joined by ten ANDs is ten operations. Stated for the
// header only; the filter page gives no limit, and the same ceiling is
// applied there because an unbounded predicate is nobody's intent and a
// client that meets the limit here would meet it against the header too.
const maxTagLogicalOps = 10

// --- the tree ---------------------------------------------------------

type tagNode interface {
	eval(tags map[string]string, container string) bool
}

type tagAnd struct{ l, r tagNode }

func (n tagAnd) eval(t map[string]string, c string) bool {
	return n.l.eval(t, c) && n.r.eval(t, c)
}

type tagOr struct{ l, r tagNode }

func (n tagOr) eval(t map[string]string, c string) bool {
	return n.l.eval(t, c) || n.r.eval(t, c)
}

// tagCompare is one comparison. container is true for `@container`, whose
// left side is the blob's container rather than one of its tags.
type tagCompare struct {
	name      string
	op        string
	value     string
	container bool
}

func (n tagCompare) eval(tags map[string]string, container string) bool {
	have := container
	if !n.container {
		v, ok := tags[n.name]
		if !ok {
			// An absent tag makes every comparison false, `<>`
			// included. See the file comment: Nimbus's choice.
			return false
		}
		have = v
	}
	switch n.op {
	case "=":
		return have == n.value
	case "<>":
		return have != n.value
	case ">":
		return have > n.value
	case ">=":
		return have >= n.value
	case "<":
		return have < n.value
	case "<=":
		return have <= n.value
	}
	return false
}

// tagPredicate is a parsed expression.
type tagPredicate struct {
	root tagNode
	text string
}

// matches evaluates the predicate against one blob's tags. container is
// the blob's container name, consulted only by `@container`.
func (p *tagPredicate) matches(tags map[string]string, container string) bool {
	if p == nil || p.root == nil {
		return false
	}
	return p.root.eval(tags, container)
}

// --- the lexer --------------------------------------------------------

type tagTokenKind int

const (
	tokName      tagTokenKind = iota // a tag name, bare or "quoted"
	tokContainer                     // @container
	tokValue                         // 'quoted'
	tokOp                            // = <> > >= < <=
	tokAnd
	tokOr
	tokOpen
	tokClose
)

type tagToken struct {
	kind tagTokenKind
	text string
}

// tagNameChar reports whether r may appear in a BARE tag name -- "regular
// SQL identifiers", which here means the identifier characters. Anything
// else must be double-quoted, which is also what Microsoft recommends
// doing always.
func tagNameChar(r rune) bool {
	return r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

func lexTagPredicate(expr string) ([]tagToken, error) {
	var out []tagToken
	rs := []rune(expr)
	for i := 0; i < len(rs); {
		r := rs[i]
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			i++

		case r == '(':
			out = append(out, tagToken{kind: tokOpen, text: "("})
			i++
		case r == ')':
			out = append(out, tagToken{kind: tokClose, text: ")"})
			i++

		case r == '\'':
			// A value. Microsoft gives no escape for a single quote
			// inside one, so there is none: the first closing quote ends
			// it.
			j := i + 1
			for j < len(rs) && rs[j] != '\'' {
				j++
			}
			if j >= len(rs) {
				return nil, fmt.Errorf("a value is missing its closing single quote: %s", string(rs[i:]))
			}
			out = append(out, tagToken{kind: tokValue, text: string(rs[i+1 : j])})
			i = j + 1

		case r == '"':
			j := i + 1
			for j < len(rs) && rs[j] != '"' {
				j++
			}
			if j >= len(rs) {
				return nil, fmt.Errorf("a tag name is missing its closing double quote: %s", string(rs[i:]))
			}
			out = append(out, tagToken{kind: tokName, text: string(rs[i+1 : j])})
			i = j + 1

		case r == '@':
			j := i + 1
			for j < len(rs) && tagNameChar(rs[j]) {
				j++
			}
			word := string(rs[i+1 : j])
			if !strings.EqualFold(word, "container") {
				return nil, fmt.Errorf("@%s is not a keyword; @container is the only one, and "+
					"the @ character is allowed for nothing else", word)
			}
			out = append(out, tagToken{kind: tokContainer, text: "@container"})
			i = j

		case r == '=' || r == '<' || r == '>':
			op := string(r)
			if i+1 < len(rs) && (rs[i+1] == '=' || (r == '<' && rs[i+1] == '>')) {
				op += string(rs[i+1])
				i++
			}
			out = append(out, tagToken{kind: tokOp, text: op})
			i++

		case tagNameChar(r):
			j := i
			for j < len(rs) && tagNameChar(rs[j]) {
				j++
			}
			word := string(rs[i:j])
			switch {
			case strings.EqualFold(word, "and"):
				out = append(out, tagToken{kind: tokAnd, text: "AND"})
			case strings.EqualFold(word, "or"):
				out = append(out, tagToken{kind: tokOr, text: "OR"})
			default:
				// A bare tag name. Microsoft's own CLI examples use a
				// lowercase `and`, which is why the two keywords are
				// matched without regard to case while a NAME keeps the
				// case it was written in -- "Tag keys and values are
				// case-sensitive".
				out = append(out, tagToken{kind: tokName, text: word})
			}
			i = j

		default:
			return nil, fmt.Errorf("%q is not part of the TagsPredicate grammar; the operators are "+
				"=, <>, >, >=, < and <=, joined by AND and OR", string(r))
		}
	}
	return out, nil
}

// --- the parser -------------------------------------------------------

type tagParser struct {
	toks    []tagToken
	i       int
	dialect tagDialect
	ops     int // logical operations seen, against maxTagLogicalOps
}

// parseTagPredicate parses an expression in one of the two dialects. The
// error is what the 400 says, so it names what was wrong rather than
// reporting "invalid".
func parseTagPredicate(expr string, dialect tagDialect) (*tagPredicate, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, fmt.Errorf("the predicate is empty")
	}
	toks, err := lexTagPredicate(expr)
	if err != nil {
		return nil, err
	}
	if len(toks) == 0 {
		return nil, fmt.Errorf("the predicate is empty")
	}
	p := &tagParser{toks: toks, dialect: dialect}
	root, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.i < len(p.toks) {
		// A leftover close is a stray parenthesis rather than rubbish:
		// parseOr stops at one it did not open, so saying "left over"
		// here would send somebody hunting for a typo at the end of the
		// expression instead of for the parenthesis that has no partner.
		if p.toks[p.i].kind == tokClose {
			return nil, fmt.Errorf("a closing parenthesis has no opening one")
		}
		return nil, fmt.Errorf("%s is left over at the end of the predicate", p.toks[p.i].text)
	}
	if dialect == tagDialectFilter {
		if err := checkSameSidedRanges(root); err != nil {
			return nil, err
		}
	}
	return &tagPredicate{root: root, text: expr}, nil
}

func (p *tagParser) peek() *tagToken {
	if p.i < len(p.toks) {
		return &p.toks[p.i]
	}
	return nil
}

// countOp charges one logical operation and refuses past the limit.
func (p *tagParser) countOp() error {
	p.ops++
	if p.ops > maxTagLogicalOps {
		return fmt.Errorf("a TagsPredicate may include at most %d logical operations; "+
			"this one has more", maxTagLogicalOps)
	}
	return nil
}

// parseOr is the lowest precedence: AND binds tighter, so an OR's operands
// are whole AND chains. Nimbus's reading -- see the file comment.
func (p *tagParser) parseOr() (tagNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t == nil || t.kind != tokOr {
			return left, nil
		}
		if p.dialect == tagDialectFilter {
			return nil, fmt.Errorf("the OR operator does not exist in Find Blobs by Tags; " +
				"Microsoft lists it for the x-ms-if-tags conditional header only")
		}
		p.i++
		if err := p.countOp(); err != nil {
			return nil, err
		}
		right, err := p.parseAnd()
		if err != nil {
			return nil, fmt.Errorf("OR needs a condition after it: %w", err)
		}
		left = tagOr{l: left, r: right}
	}
}

func (p *tagParser) parseAnd() (tagNode, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t == nil || t.kind != tokAnd {
			return left, nil
		}
		p.i++
		if err := p.countOp(); err != nil {
			return nil, err
		}
		right, err := p.parsePrimary()
		if err != nil {
			return nil, fmt.Errorf("AND needs a condition after it: %w", err)
		}
		left = tagAnd{l: left, r: right}
	}
}

func (p *tagParser) parsePrimary() (tagNode, error) {
	t := p.peek()
	if t == nil {
		return nil, fmt.Errorf("the predicate ends where a condition belongs")
	}
	switch t.kind {
	case tokOpen:
		p.i++
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if c := p.peek(); c == nil || c.kind != tokClose {
			return nil, fmt.Errorf("a parenthesis is never closed")
		}
		p.i++
		return inner, nil
	case tokClose:
		return nil, fmt.Errorf("a closing parenthesis has no opening one")
	case tokAnd, tokOr:
		return nil, fmt.Errorf("%s needs a condition before it", t.text)
	case tokValue:
		return nil, fmt.Errorf("%q is a value where a tag name belongs; a tag name is bare or in "+
			"double quotes and a value is in single quotes", t.text)
	case tokOp:
		return nil, fmt.Errorf("the operator %s has no tag name before it", t.text)
	}

	// A comparison: name op value.
	isContainer := t.kind == tokContainer
	if isContainer && p.dialect != tagDialectFilter {
		return nil, fmt.Errorf("@container exists in Find Blobs by Tags only; " +
			"the x-ms-if-tags header is evaluated against one blob, which has no container to name")
	}
	name := t.text
	p.i++

	op := p.peek()
	if op == nil || op.kind != tokOp {
		return nil, fmt.Errorf("the tag name %s is not followed by a comparison operator "+
			"(=, <>, >, >=, < or <=)", name)
	}
	if op.text == "<>" && p.dialect == tagDialectFilter {
		return nil, fmt.Errorf("the <> operator does not exist in Find Blobs by Tags; " +
			"Microsoft lists it for the x-ms-if-tags conditional header only")
	}
	p.i++

	val := p.peek()
	if val == nil {
		return nil, fmt.Errorf("%s %s needs a value after it, in single quotes", name, op.text)
	}
	if val.kind != tokValue {
		return nil, fmt.Errorf("%s %s %s: a value must be enclosed in single quotes",
			name, op.text, val.text)
	}
	p.i++
	return tagCompare{name: name, op: op.text, value: val.text, container: isContainer}, nil
}

// checkSameSidedRanges enforces the ONE invalidity Microsoft names beyond
// a syntax error, and it names it for the FILTER only: "Same sided range
// operations on the same key are invalid (for example, `"Rank" > '10' AND
// "Rank" >= '15'`)".
//
// Two lower bounds on one key, or two upper bounds, cannot narrow a range
// -- one of them is redundant and the author meant something else. An
// equality is not a range operation and is not counted, and the same side
// on two DIFFERENT keys is an ordinary conjunction.
//
// Not applied to the header dialect: the conditional-headers page says
// nothing of the kind, and refusing it there would refuse something that
// page permits.
func checkSameSidedRanges(n tagNode) error {
	lower := map[string]bool{}
	upper := map[string]bool{}
	var walk func(tagNode) error
	walk = func(n tagNode) error {
		switch v := n.(type) {
		case tagAnd:
			if err := walk(v.l); err != nil {
				return err
			}
			return walk(v.r)
		case tagOr:
			// Unreachable in the filter dialect, which refuses OR, and
			// kept so the walk is total rather than relying on that.
			if err := walk(v.l); err != nil {
				return err
			}
			return walk(v.r)
		case tagCompare:
			if v.container {
				return nil
			}
			switch v.op {
			case ">", ">=":
				if lower[v.name] {
					return fmt.Errorf("two same-sided range operations on the key %q: a key may "+
						"have one lower bound and one upper bound, not two of either", v.name)
				}
				lower[v.name] = true
			case "<", "<=":
				if upper[v.name] {
					return fmt.Errorf("two same-sided range operations on the key %q: a key may "+
						"have one lower bound and one upper bound, not two of either", v.name)
				}
				upper[v.name] = true
			}
		}
		return nil
	}
	return walk(n)
}
