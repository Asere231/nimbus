package aws

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Regular expressions in filter patterns: `%4[0-9]{2}%`.
//
// CloudWatch has a dialect of its own, smaller than Go's, and says exactly
// what is in it: "Filter patterns with regex can only include the following".
// So an expression is read against that list first and only then given to
// regexp. Handing it over unread would let `%a(b|c)%` work here and fail in
// AWS, which is the one direction this emulator must not fail in. What the
// page does not mention is refused for the same reason: a lazy quantifier, a
// named class, an escape it does not list.

// logRegexLimit is how many a JSON or space-delimited pattern may hold.
const logRegexLimit = 2

// compileLogRegex compiles what stands between the percent signs.
func compileLogRegex(expr string) (*regexp.Regexp, error) {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("the regular expression %%%s%% %s", expr, fmt.Sprintf(format, args...))
	}
	if expr == "" {
		return nil, bad("is empty")
	}
	var out strings.Builder
	inClass, quantified := false, false
	class := 0 // where the class under way begins
	for i := 0; i < len(expr); i++ {
		c := expr[i]
		after := false // whether this was a quantifier
		switch {
		case c >= 0x80:
			return nil, bad("holds a multi-byte character, which CloudWatch does not support")
		case c == '\\':
			i++
			if i >= len(expr) {
				return nil, bad("ends in a lone \\")
			}
			switch e := expr[i]; {
			case e == 's' && inClass:
				out.WriteString(`\t\n `) // whitespace is these three, and RE2 has more
			case e == 's':
				out.WriteString(`[\t\n ]`)
			case e == 'S' && !inClass:
				out.WriteString(`[^\t\n ]`)
			case strings.IndexByte("dDwWS", e) >= 0, strings.IndexByte(`^$?[]{}|\*+.`, e) >= 0:
				out.WriteByte('\\')
				out.WriteByte(e)
			case e == 'x':
				if i+2 >= len(expr) {
					return nil, bad(`has a \x without two hexadecimal digits`)
				}
				n, err := strconv.ParseUint(expr[i+1:i+3], 16, 8)
				if err != nil || n > 0x7f {
					return nil, bad(`has \x%s, which is not an ASCII character`, expr[i+1:i+3])
				}
				fmt.Fprintf(&out, `\x%02x`, n)
				i += 2
			default:
				return nil, bad(`has \%c, which CloudWatch does not list; \xhh names any character`, e)
			}
		case c == '[':
			if inClass {
				return nil, bad("has a [ inside a character class; escape it")
			}
			inClass, class = true, i+1
			out.WriteByte(c)
		case c == ']':
			// `[]` would open a class whose first member is the bracket.
			if inClass && (expr[class:i] == "" || expr[class:i] == "^") {
				return nil, bad("has an empty character class")
			}
			inClass = false
			out.WriteByte(c)
		case c == '(' || c == ')':
			return nil, bad(`uses parentheses, which CloudWatch does not support; \x28 matches one`)
		case !inClass && (c == '*' || c == '+' || c == '?' || c == '{'):
			if quantified {
				return nil, bad("has two quantifiers in a row")
			}
			after = true
			if c != '{' {
				out.WriteByte(c)
				break
			}
			end := strings.IndexByte(expr[i:], '}')
			if end < 0 {
				return nil, bad("has an unclosed {")
			}
			count, err := logRegexCount(expr[i+1 : i+end])
			if err != nil {
				return nil, bad("has {%s}: %v", expr[i+1:i+end], err)
			}
			out.WriteString(count)
			i += end
		case strings.IndexByte(`^$|*+?{}.`, c) >= 0:
			out.WriteByte(c)
		// The space is not on CloudWatch's list and is in its own example,
		// %^starting|^initializing|^shutting down%.
		case c == ' ', strings.IndexByte(":_#=@/;,-", c) >= 0,
			c >= '0' && c <= '9', c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
			out.WriteByte(c)
		default:
			return nil, bad(`has %q, which CloudWatch does not support; write it as \x%02X`, c, c)
		}
		quantified = after
	}
	if inClass {
		return nil, bad("has an unclosed [")
	}
	re, err := regexp.Compile(out.String())
	if err != nil {
		return nil, bad("does not parse: %v", err)
	}
	return re, nil
}

// logRegexCount reads {m}, {m,}, {,n} and {m,n}. RE2 takes {,n} literally.
func logRegexCount(text string) (string, error) {
	least, most, ranged := strings.Cut(strings.ReplaceAll(text, " ", ""), ",")
	if least == "" && ranged && most != "" {
		least = "0"
	}
	for _, n := range []string{least, most} {
		if _, err := strconv.ParseUint(n, 10, 16); err != nil && (n != "" || n == least) {
			return "", fmt.Errorf("a count is a number")
		}
	}
	if !ranged {
		return "{" + least + "}", nil
	}
	return "{" + least + "," + most + "}", nil
}

// logRegexTerm is a pattern that is one regular expression and nothing else.
type logRegexTerm struct{ re *regexp.Regexp }

func (f logRegexTerm) matches(message string) bool { return f.re.MatchString(message) }
