package abac

import (
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
)

// Facts are what a condition is evaluated against.
type Facts struct {
	Action string
	// SubOperations are the ones the request is, "Blob.List" for instance.
	SubOperations []string
	Now           time.Time
	// Attr answers for an attribute of the resource or the request. The
	// environment's and the principal's are answered here.
	Attr func(Attribute) Value
	// Partial marks a question with no request behind it, from the
	// explainer. A suboperation is then not known.
	Partial bool
}

// Value is what an attribute holds.
type Value struct {
	// Values is its values. An empty list is a real answer: a listing that
	// includes nothing, a write that sets no tags.
	Values []string
	// Missing says there is none, and why: the blob has no such tag, or the
	// operation has no such attribute.
	Missing string
	// Unknown says it cannot be told, and why.
	Unknown string
}

// Has is a value that is there.
func Has(values ...string) Value { return Value{Values: values} }

// Outcome is what a condition came to.
type Outcome struct {
	Met bool
	// Why explains one that is not met.
	Why string
	// Unevaluated says Nimbus could not tell, as opposed to telling no.
	Unevaluated bool
}

// Evaluate decides the condition.
//
// It is decided in three values, not two. A comparison with something that is
// not there is neither true nor false, and NOT of it is neither as well, so a
// condition about a tag cannot be met by a blob that lacks the tag whichever
// way round it is written. Microsoft does not say what happens; refusing is
// Nimbus's choice, and the reason names what was missing. `Exists` is how a
// condition allows for it.
func (c *Condition) Evaluate(f Facts) Outcome {
	r := c.root.eval(&f)
	return Outcome{Met: r.is == yes, Why: r.why, Unevaluated: r.is == maybe && r.cannot}
}

type truth int

const (
	no truth = iota
	yes
	maybe
)

type result struct {
	is     truth
	why    string // for no and maybe
	cannot bool   // a maybe because Nimbus does not know, not because nothing is there
}

func decided(b bool, why string) result {
	if b {
		return result{is: yes}
	}
	return result{is: no, why: why}
}

type node interface {
	eval(*Facts) result
	String() string
}

type logic struct {
	op  string
	all []node
}

func (l logic) String() string {
	parts := make([]string, len(l.all))
	for i, n := range l.all {
		parts[i] = n.String()
	}
	return "(" + strings.Join(parts, " "+l.op+" ") + ")"
}

func (l logic) eval(f *Facts) result {
	settles := no // what one term alone decides
	if l.op == "OR" {
		settles = yes
	}
	out := result{is: yes + no - settles}
	for _, n := range l.all {
		r := n.eval(f)
		if r.is == settles {
			return r
		}
		switch {
		case out.is != maybe && r.is == maybe, r.is == maybe && r.cannot && !out.cannot:
			out = r
		case out.is == no && r.why != "":
			// The last reason is the interesting one: the first term of an
			// OR is nearly always "it is another action".
			out.why = r.why
		}
	}
	return out
}

type not struct{ of node }

func (n not) String() string { return "!" + n.of.String() }

func (n not) eval(f *Facts) result {
	r := n.of.eval(f)
	switch r.is {
	case yes:
		return result{is: no, why: n.String()}
	case no:
		return result{is: yes}
	}
	return r
}

// matches is ActionMatches or SubOperationMatches. Azure compares action names
// without regard to case.
type matches struct {
	sub     bool
	pattern string
}

func (m matches) String() string {
	if m.sub {
		return "SubOperationMatches{'" + m.pattern + "'}"
	}
	return "ActionMatches{'" + m.pattern + "'}"
}

func (m matches) eval(f *Facts) result {
	pattern := strings.ToLower(m.pattern)
	if !m.sub {
		return decided(authz.Glob(pattern, strings.ToLower(f.Action)), m.String())
	}
	if f.Partial {
		return result{is: maybe, cannot: true, why: "it depends on the request: " + m.String()}
	}
	for _, s := range f.SubOperations {
		if authz.Glob(pattern, strings.ToLower(s)) {
			return result{is: yes}
		}
	}
	return result{is: no, why: m.String()}
}

type exists struct{ attr Attribute }

func (e exists) String() string { return "Exists " + e.attr.String() }

func (e exists) eval(f *Facts) result {
	v := f.value(e.attr)
	if v.Unknown != "" {
		return result{is: maybe, cannot: true, why: v.Unknown}
	}
	return decided(v.Missing == "" && len(v.Values) > 0, e.String())
}

type comparison struct {
	left, right operand
	op          operator
}

func (c comparison) String() string {
	return c.left.String() + " " + c.op.name + " " + c.right.String()
}

func (c comparison) eval(f *Facts) result {
	left, r := c.left.resolve(f)
	if r.why != "" {
		return r
	}
	right, r := c.right.resolve(f)
	if r.why != "" {
		return r
	}
	why := c.String()
	if !c.op.cross {
		return decided(c.op.compare(left[0], right[0]), why)
	}
	// "every value" of none is true and "at least one" of none is false,
	// which is why Microsoft's example for a required tag asks for the key
	// with ForAnyOfAnyValues beside a ForAllOfAnyValues on its value.
	one := func(l string) bool {
		for _, v := range right {
			if c.op.compare(l, v) != c.op.allRight {
				return !c.op.allRight
			}
		}
		return c.op.allRight
	}
	for _, l := range left {
		if one(l) != c.op.allLeft {
			return decided(!c.op.allLeft, why)
		}
	}
	return decided(c.op.allLeft, why)
}

// resolve is an operand's values, or a maybe that says why it has none.
func (o operand) resolve(f *Facts) ([]string, result) {
	if o.attr == nil {
		return o.values, result{}
	}
	v := f.value(*o.attr)
	switch {
	case v.Unknown != "":
		return nil, result{is: maybe, cannot: true, why: v.Unknown}
	case v.Missing != "":
		return nil, result{is: maybe, why: v.Missing}
	case len(v.Values) == 0 && !o.attr.list:
		return nil, result{is: maybe, why: o.attr.String() + " has no value"}
	}
	return v.Values, result{}
}

// value answers for an attribute. These are the same whatever the service.
func (f *Facts) value(a Attribute) Value {
	switch {
	case a.Source == Principal:
		return Value{Unknown: "Nimbus holds no custom security attributes, which are kept in Microsoft Entra ID, so it cannot evaluate " + a.String()}
	case a.Name == IsPrivateLink:
		// Nothing arrives over a private link here: every request comes
		// from this machine.
		return Has("false")
	case a.Name == PrivateEndpoint || a.Name == Subnet:
		return Value{Unknown: "Nimbus carries no network traffic, so it cannot tell which subnet or private endpoint a request came through and does not evaluate " + a.String()}
	case a.Name == EncryptionScope:
		return Value{Unknown: "Nimbus has no encryption scopes, so it does not evaluate " + a.String()}
	case a.Name == UtcNow:
		return Has(f.Now.UTC().Format(dateTimeLayout))
	case f.Attr == nil:
		return Value{Missing: a.String() + " does not apply to " + f.Action}
	}
	return f.Attr(a)
}

// --- operators ---------------------------------------------------------------

type operator struct {
	name              string
	typ               valueType
	cross             bool
	allLeft, allRight bool
	compare           func(l, r string) bool
}

var operators = buildOperators()

func buildOperators() map[string]operator {
	out := map[string]operator{}
	add := func(name string, typ valueType, cross bool, f func(l, r string) bool) {
		out[name] = operator{name: name, typ: typ, compare: f}
		if !cross {
			return
		}
		for prefix, all := range map[string][2]bool{
			"ForAnyOfAnyValues": {false, false}, "ForAllOfAnyValues": {true, false},
			"ForAnyOfAllValues": {false, true}, "ForAllOfAllValues": {true, true},
		} {
			full := prefix + ":" + name
			out[full] = operator{full, typ, true, all[0], all[1], f}
		}
	}
	lower := func(f func(l, r string) bool) func(l, r string) bool {
		return func(l, r string) bool { return f(strings.ToLower(l), strings.ToLower(r)) }
	}
	negate := func(f func(l, r string) bool) func(l, r string) bool {
		return func(l, r string) bool { return !f(l, r) }
	}
	equal := func(l, r string) bool { return l == r }

	// Microsoft lists no cross-product form for the Bool, DateTime and
	// StartsWith operators.
	add("BoolEquals", typeBool, false, equal)
	add("BoolNotEquals", typeBool, false, negate(equal))
	for name, f := range map[string]func(l, r string) bool{
		"Equals": equal, "StartsWith": strings.HasPrefix, "Like": like,
	} {
		cross := name != "StartsWith"
		add("String"+name, typeString, cross, f)
		add("String"+name+"IgnoreCase", typeString, cross, lower(f))
		add("StringNot"+name, typeString, cross, negate(f))
		add("StringNot"+name+"IgnoreCase", typeString, cross, negate(lower(f)))
	}
	add("GuidEquals", typeGUID, true, strings.EqualFold)
	add("GuidNotEquals", typeGUID, true, negate(strings.EqualFold))
	for name, f := range map[string]func(order int) bool{
		"Equals": func(o int) bool { return o == 0 }, "NotEquals": func(o int) bool { return o != 0 },
		"GreaterThan": func(o int) bool { return o > 0 }, "GreaterThanEquals": func(o int) bool { return o >= 0 },
		"LessThan": func(o int) bool { return o < 0 }, "LessThanEquals": func(o int) bool { return o <= 0 },
	} {
		add("Numeric"+name, typeNumber, true, func(l, r string) bool { return f(compareNumbers(l, r)) })
		add("DateTime"+name, typeDateTime, false, func(l, r string) bool { return f(compareTimes(l, r)) })
	}
	return out
}

// check refuses a comparison whose sides do not fit its operator.
func (c comparison) check() error {
	for _, o := range []operand{c.left, c.right} {
		if o.set && !c.op.cross {
			return invalid("%s compares one value, and %s is a set: use a ForAnyOfAnyValues operator or one like it", c.op.name, o)
		}
		if o.attr != nil && o.attr.list && !c.op.cross {
			return invalid("%s compares one value, and %s can hold several: use a ForAnyOfAnyValues operator or one like it", c.op.name, o)
		}
		if o.attr != nil {
			if o.typ != c.op.typ && o.typ != typeAny {
				return invalid("%s does not compare %s", c.op.name, o)
			}
			if o.attr.Name == UtcNow && c.op.name != "DateTimeGreaterThan" && c.op.name != "DateTimeLessThan" {
				return invalid("UtcNow takes DateTimeGreaterThan and DateTimeLessThan only, not %s", c.op.name)
			}
			continue
		}
		for _, v := range o.values {
			if !fits(v, o.typ, c.op.typ) {
				return invalid("%s does not compare %s", c.op.name, o)
			}
		}
	}
	// {'a'} for one value of a cross operator is how every example is
	// written, so a bare one beside it is refused.
	if c.op.cross {
		for _, o := range []operand{c.left, c.right} {
			if o.attr == nil && !o.set {
				return invalid("%s compares sets, and %s is not one: write {%s}", c.op.name, o, o)
			}
		}
	}
	return nil
}

// fits says whether a literal of one kind can be compared as another. A date
// and a GUID may be quoted.
func fits(v string, is, want valueType) bool {
	switch {
	case is == want:
		return true
	case is != typeString:
		return false
	case want == typeGUID:
		return guidText.MatchString(v)
	case want == typeDateTime:
		_, ok := parseTime(v)
		return ok
	}
	return false
}

// dateTimeLayout is the documented form, yyyy-mm-ddThh:mm:ss.mmmmmmmZ.
const dateTimeLayout = "2006-01-02T15:04:05.0000000Z"

// parseTime reads one to seven fractional digits; every example has them.
func parseTime(s string) (time.Time, bool) {
	dot := strings.IndexByte(s, '.')
	if dot < 0 || !strings.HasSuffix(s, "Z") || len(s)-dot-2 < 1 || len(s)-dot-2 > 7 {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02T15:04:05Z", s)
	return t, err == nil
}

func compareTimes(l, r string) int {
	a, _ := parseTime(l)
	b, _ := parseTime(r)
	return a.Compare(b)
}

func compareNumbers(l, r string) int {
	a, _ := strconv.ParseInt(l, 10, 64)
	b, _ := strconv.ParseInt(r, 10, 64)
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// like is StringLike: `*` any run, `?` one character, and a backslash before
// either for the character itself.
func like(s, pattern string) bool {
	text, pat := []rune(s), []rune(pattern)
	type piece struct {
		r    rune
		wild rune // '*', '?' or 0
	}
	var pieces []piece
	for i := 0; i < len(pat); i++ {
		switch {
		case pat[i] == '\\' && i+1 < len(pat) && (pat[i+1] == '*' || pat[i+1] == '?'):
			i++
			pieces = append(pieces, piece{r: pat[i]})
		case pat[i] == '*' || pat[i] == '?':
			pieces = append(pieces, piece{wild: pat[i]})
		default:
			pieces = append(pieces, piece{r: pat[i]})
		}
	}
	i, j, star, mark := 0, 0, -1, 0
	for i < len(text) {
		switch {
		case j < len(pieces) && (pieces[j].wild == '?' || pieces[j].wild == 0 && pieces[j].r == text[i]):
			i++
			j++
		case j < len(pieces) && pieces[j].wild == '*':
			star, mark = j, i
			j++
		case star >= 0:
			mark++
			i, j = mark, star+1
		default:
			return false
		}
	}
	for j < len(pieces) && pieces[j].wild == '*' {
		j++
	}
	return j == len(pieces)
}
