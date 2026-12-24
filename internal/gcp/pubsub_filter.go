package gcp

import (
	"strconv"
	"strings"
	"unicode"
)

// A subscription's filter
// (docs.cloud.google.com/pubsub/docs/subscription-message-filter, read
// 2026-12-24). It asks about attributes only:
//
//	attributes:KEY   attributes.KEY = "v"   attributes.KEY != "v"
//	hasPrefix(attributes.KEY, "v")   NOT x   -x   x AND y   x OR y   (x)
//
// AND and OR are not mixed without parentheses, and a filter that cannot be
// read refuses the subscription: ignored, it would deliver everything.

type messageFilter func(attributes map[string]string) bool

func (f messageFilter) matches(attributes map[string]string) bool {
	return f == nil || f(attributes)
}

// filterOf is the filter of a subscription that has been checked.
func filterOf(sub map[string]any) messageFilter {
	text := str(sub["filter"])
	if text == "" {
		return nil
	}
	f, why := parseMessageFilter(text)
	if why != "" {
		return func(map[string]string) bool { return false }
	}
	return f
}

const maxFilter = 256

type filterParser struct {
	tokens []string // a string literal keeps its opening quote
	at     int
	why    string
}

func parseMessageFilter(text string) (messageFilter, string) {
	if len(text) > maxFilter {
		return nil, "a filter has at most 256 bytes"
	}
	p := &filterParser{}
	p.split(text)
	f := p.any()
	if p.why == "" && p.at < len(p.tokens) {
		p.fail("unexpected " + p.tokens[p.at])
	}
	return f, p.why
}

func (p *filterParser) fail(why string) messageFilter {
	if p.why == "" {
		p.why = why
	}
	p.at = len(p.tokens)
	return func(map[string]string) bool { return false }
}

func (p *filterParser) split(text string) {
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '"':
			end := i + 1
			for end < len(text) && text[end] != '"' {
				if text[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(text) {
				p.fail("a string that does not end")
				return
			}
			value, err := strconv.Unquote(text[i : end+1])
			if err != nil {
				p.fail("a string with an escape that means nothing")
				return
			}
			p.tokens = append(p.tokens, `"`+value)
			i = end + 1
		case strings.HasPrefix(text[i:], "!="):
			p.tokens = append(p.tokens, "!=")
			i += 2
		case strings.IndexByte(`():=.,`, c) >= 0, c == '-' && !strings.HasSuffix(text[:i], ".") && !strings.HasSuffix(text[:i], ":"):
			p.tokens = append(p.tokens, string(c))
			i++
		default:
			end := i
			for end < len(text) && (text[end] == '-' || text[end] == '_' || text[end] < 0x80 && (unicode.IsLetter(rune(text[end])) || unicode.IsDigit(rune(text[end])))) {
				end++
			}
			if end == i {
				p.fail("the character " + strconv.QuoteRune([]rune(text[i:])[0]))
				return
			}
			p.tokens = append(p.tokens, text[i:end])
			i = end
		}
	}
}

func (p *filterParser) peek() string {
	if p.at < len(p.tokens) {
		return p.tokens[p.at]
	}
	return ""
}

func (p *filterParser) take(token string) bool {
	if p.peek() != token {
		return false
	}
	p.at++
	return true
}

// any reads terms joined by AND, or by OR, and not by both.
func (p *filterParser) any() messageFilter {
	left := p.term()
	joined := p.peek()
	if joined != "AND" && joined != "OR" {
		return left
	}
	terms := []messageFilter{left}
	for p.take(joined) {
		terms = append(terms, p.term())
	}
	if next := p.peek(); next == "AND" || next == "OR" {
		return p.fail("AND and OR are combined with parentheses")
	}
	return func(a map[string]string) bool {
		for _, t := range terms {
			if t(a) == (joined == "OR") {
				return joined == "OR"
			}
		}
		return joined == "AND"
	}
}

func (p *filterParser) term() messageFilter {
	switch {
	case p.take("NOT"), p.take("-"):
		f := p.term()
		return func(a map[string]string) bool { return !f(a) }
	case p.take("("):
		f := p.any()
		if !p.take(")") {
			return p.fail("a parenthesis that does not close")
		}
		return f
	case p.take("hasPrefix"):
		if !p.take("(") || !p.take("attributes") || !p.take(".") {
			return p.fail(`hasPrefix takes an attribute and a string: hasPrefix(attributes.KEY, "SUBSTRING")`)
		}
		key, ok := p.name()
		if !ok || !p.take(",") {
			return p.fail(`hasPrefix takes an attribute and a string: hasPrefix(attributes.KEY, "SUBSTRING")`)
		}
		prefix, ok := p.literal()
		if !ok || !p.take(")") {
			return p.fail(`hasPrefix takes an attribute and a string: hasPrefix(attributes.KEY, "SUBSTRING")`)
		}
		return func(a map[string]string) bool {
			v, has := a[key]
			return has && strings.HasPrefix(v, prefix)
		}
	case p.take("attributes"):
		if p.take(":") {
			key, ok := p.name()
			if !ok {
				return p.fail("attributes: is followed by a key")
			}
			return func(a map[string]string) bool { _, has := a[key]; return has }
		}
		if !p.take(".") {
			return p.fail("attributes is followed by :KEY or .KEY")
		}
		key, ok := p.name()
		equal := p.take("=")
		if !ok || !equal && !p.take("!=") {
			return p.fail("attributes.KEY is compared with = or !=")
		}
		value, ok := p.literal()
		if !ok {
			return p.fail("an attribute is compared with a string in quotation marks")
		}
		return func(a map[string]string) bool {
			v, has := a[key]
			return (has && v == value) == equal
		}
	}
	if p.peek() == "" {
		return p.fail("the filter ends where a condition belongs")
	}
	return p.fail("unexpected " + strings.TrimPrefix(p.peek(), `"`))
}

func (p *filterParser) name() (string, bool) {
	key := p.peek()
	if key == "" || len(key) == 1 && strings.Contains(`():=.,-`, key) || key == "!=" {
		return "", false
	}
	p.at++
	return strings.TrimPrefix(key, `"`), true
}

func (p *filterParser) literal() (string, bool) {
	value, ok := strings.CutPrefix(p.peek(), `"`)
	if ok {
		p.at++
	}
	return value, ok
}
