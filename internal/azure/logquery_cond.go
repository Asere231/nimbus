package azure

import (
	"fmt"
	"strings"
)

// Parsing a `where` condition, with parentheses.
//
// The first version split on `or` and then on `and` within each part,
// which gives `and` the tighter binding correctly and cannot express a
// GROUPING at all -- so `where (a or b) and c` was refused by name.
// Refusing was the right answer while nothing could evaluate it (the
// alternative is evaluating a grouping the server guessed at), but
// `(a or b) and c` is ordinary KQL and the refusal is the thing worth
// removing.
//
// # Telling a GROUP from a FUNCTION CALL
//
// This is why the old splitter could not simply be taught about
// brackets: a comparison legitimately contains a pair. `where
// TimeGenerated > ago(10m)` has one that is not a group, and
// `datetime(2026-01-01)` another.
//
// It needs no discriminator, which is worth saying because the obvious
// one was written first and turned out to be unreachable. A guard asking
// whether the character before a `(` makes it a function call was added,
// and an injection breaking it broke no test -- because a PRIMARY only
// ever begins with a group bracket or with a column name, never with a
// function call, so the question is never asked. What actually handles a
// function's brackets is comparisonEnd's depth counter, which tracks
// EVERY bracket so that `ago(10m)`'s closing one is not mistaken for a
// group's. The guard is gone and the reasoning is here instead.
//
// # The grammar
//
//	or      := and ( 'or' and )*
//	and     := unary ( 'and' unary )*
//	unary   := 'not' unary | primary
//	primary := '(' or ')' | comparison
//
// `and` binds tighter than `or`, which the old splitter also got right
// and which a test still pins, because getting it backwards silently
// returns the wrong rows.

// condParser walks an expression once.
type condParser struct {
	expr string
	pos  int
	// cols is the table's own column set, so a comparison naming a custom
	// column is validated against the table it is reading rather than
	// against a global list that could not know about it.
	cols []queryColumn
}

// parseCondition builds a predicate from a `where` expression.
func parseCondition(expr string, cols []queryColumn) (func(logLine) bool, error) {
	p := &condParser{expr: expr, cols: cols}
	pred, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	if p.pos < len(p.expr) {
		// Trailing text means the expression did not parse as a whole --
		// an unbalanced bracket, usually. Reported rather than ignored,
		// because evaluating the part that happened to parse is the
		// FilterExpression trap: fewer or more rows than asked for, with
		// nothing saying so.
		return nil, fmt.Errorf("`where` could not read %q: unexpected %q at position %d",
			expr, p.expr[p.pos:], p.pos)
	}
	return pred, nil
}

func (p *condParser) parseOr() (func(logLine) bool, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.takeKeyword("or") {
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l, r := left, right
		left = func(line logLine) bool { return l(line) || r(line) }
	}
	return left, nil
}

func (p *condParser) parseAnd() (func(logLine) bool, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.takeKeyword("and") {
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		l, r := left, right
		left = func(line logLine) bool { return l(line) && r(line) }
	}
	return left, nil
}

func (p *condParser) parseUnary() (func(logLine) bool, error) {
	if p.takeKeyword("not") {
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return func(line logLine) bool { return !inner(line) }, nil
	}
	return p.parsePrimary()
}

func (p *condParser) parsePrimary() (func(logLine) bool, error) {
	p.skipSpace()
	if p.pos >= len(p.expr) {
		return nil, fmt.Errorf("`where` needs a condition")
	}
	if p.expr[p.pos] == '(' {
		p.pos++
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.pos >= len(p.expr) || p.expr[p.pos] != ')' {
			return nil, fmt.Errorf("`where` has an unclosed `(` in %q", p.expr)
		}
		p.pos++
		return inner, nil
	}
	// A comparison: everything up to the next top-level keyword or the
	// closing bracket of the group it sits in.
	start := p.pos
	end := p.comparisonEnd(start)
	text := strings.TrimSpace(p.expr[start:end])
	if text == "" {
		return nil, fmt.Errorf("`where` has an empty condition in %q", p.expr)
	}
	p.pos = end
	return parseOneComparison(text, p.cols)
}

// comparisonEnd finds where a comparison stops: at a top-level `and`,
// `or`, or the `)` that closes the group it is inside.
//
// Depth is tracked over EVERY bracket, including a function's, because
// `ago(10m)`'s closing bracket must not be mistaken for a group's. That
// is the same reason the bracket's own role has to be decided -- see
// opensGroup.
func (p *condParser) comparisonEnd(start int) int {
	depth := 0
	i := start
	for i < len(p.expr) {
		c := p.expr[i]
		switch {
		case c == '"' || c == '\'':
			// A quoted value may contain anything at all, brackets and
			// the words `and` and `or` included: `Log_s contains "x and
			// y"` is ONE comparison, which is the word-boundary rule the
			// old splitter already needed.
			i = skipQuoted(p.expr, i)
			continue
		case c == '(':
			depth++
		case c == ')':
			if depth == 0 {
				return i // the bracket closing our group
			}
			depth--
		case depth == 0 && isSpaceByte(c):
			if n := keywordAt(p.expr, i); n > 0 {
				return i
			}
		}
		i++
	}
	return i
}

// takeKeyword consumes a leading `and`, `or` or `not` if one is there.
func (p *condParser) takeKeyword(word string) bool {
	p.skipSpace()
	if p.pos >= len(p.expr) {
		return false
	}
	if len(p.expr)-p.pos < len(word) {
		return false
	}
	if !strings.EqualFold(p.expr[p.pos:p.pos+len(word)], word) {
		return false
	}
	// It has to STAND ALONE: `order` starts with `or` and `android`
	// contains `and`, so a prefix match would cut an identifier in half.
	after := p.pos + len(word)
	if after < len(p.expr) && isIdentByte(p.expr[after]) {
		return false
	}
	if p.pos > 0 && isIdentByte(p.expr[p.pos-1]) {
		return false
	}
	p.pos = after
	return true
}

func (p *condParser) skipSpace() {
	for p.pos < len(p.expr) && isSpaceByte(p.expr[p.pos]) {
		p.pos++
	}
}

// keywordAt reports the length of a standalone `and`, `or` or `not`
// beginning at the first non-space character at or after i.
func keywordAt(expr string, i int) int {
	j := i
	for j < len(expr) && isSpaceByte(expr[j]) {
		j++
	}
	for _, w := range []string{"and", "or", "not"} {
		if len(expr)-j < len(w) || !strings.EqualFold(expr[j:j+len(w)], w) {
			continue
		}
		after := j + len(w)
		if after < len(expr) && isIdentByte(expr[after]) {
			continue
		}
		return len(w)
	}
	return 0
}

// skipQuoted returns the index just past the closing quote of the string
// starting at i, or the end of the expression for an unterminated one.
func skipQuoted(expr string, i int) int {
	quote := expr[i]
	for j := i + 1; j < len(expr); j++ {
		if expr[j] == '\\' {
			j++
			continue
		}
		if expr[j] == quote {
			return j + 1
		}
	}
	return len(expr)
}

func isIdentByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
