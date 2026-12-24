// Package cel evaluates the part of the Common Expression Language that
// Google Cloud's IAM conditions use
// (docs.cloud.google.com/iam/docs/conditions-attribute-reference, read
// 2026-12-24).
//
// Three answers and not two. An attribute may be absent -- resource.name on a
// resource that has none -- and Google says of such a condition that "that
// part of the condition is never interpreted as granting access". CEL's own
// rule gives exactly that: an error is carried up, `false && error` is false,
// `true || error` is true, and an expression that ends in an error grants
// nothing. So `resource.type != "x" || resource.name.startsWith("y")` still
// holds for a resource with a type and no name.
//
// What the language has and Nimbus does not know is Unsupported, by name, and
// what no condition may say is a syntax or a type error, which the policy's
// writer is told.
package cel

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // Windows has no zone files of its own
)

// Type is the type of a value.
type Type int

const (
	Bool Type = iota
	Int
	String
	Timestamp
	Duration
	List // of strings
)

func (t Type) String() string {
	return [...]string{"bool", "int", "string", "timestamp", "duration", "list"}[t]
}

// Attributes answers a condition's variables. The bool is false for one this
// request does not have, and a value that is an error is one that cannot be
// asked for here at all, not even with a default.
type Attributes func(name string) (any, bool)

// Expr is a condition that has been read and type-checked.
type Expr struct {
	source      string
	root        node
	unsupported string
}

// Unsupported names a construct the language has and Nimbus does not
// evaluate, and is empty for none.
func (e *Expr) Unsupported() string { return e.unsupported }

// absent is what evaluating an attribute the request does not have answers.
type absent struct{ name string }

func (a absent) Error() string { return "this request has no " + a.name }

// Eval answers the condition. An error means that it depends on something the
// request does not have, and grants nothing.
func (e *Expr) Eval(attrs Attributes) (bool, error) {
	if e.unsupported != "" {
		return false, fmt.Errorf("Nimbus does not evaluate %s", e.unsupported)
	}
	v, err := e.root.eval(attrs)
	if err != nil {
		return false, err
	}
	return v.(bool), nil
}

// Parse reads a condition. The variables of IAM conditions are built in.
func Parse(source string) (*Expr, error) {
	p := &parser{src: source}
	p.next()
	root := p.or()
	if p.err == nil && p.tok.kind != tEnd {
		p.fail("unexpected %q", p.tok.text)
	}
	if p.err == nil && root.typ() != Bool {
		p.fail("a condition is true or false, and this is a %s", root.typ())
	}
	if p.err != nil {
		return nil, p.err
	}
	return &Expr{source: source, root: root, unsupported: p.unsupported}, nil
}

// variables are the attributes and their types.
var variables = map[string]Type{
	"resource.name": String, "resource.type": String, "resource.service": String,
	"request.time": Timestamp, "request.path": String, "request.host": String,
}

// unsupportedNames and unsupportedCalls are what the language has and Nimbus
// has no value for, ever.
var unsupportedNames = map[string]Type{
	"request.auth.access_levels": List, "destination.ip": String, "destination.port": Int,
	"principal.type": String, "principal.subject": String,
}

var unsupportedCalls = map[string]Type{
	"resource.hasTagKey": Bool, "resource.hasTagKeyId": Bool, "resource.matchTag": Bool, "resource.matchTagId": Bool,
	"compute.isForwardingRuleCreationOperation": Bool, "compute.matchLoadBalancingSchemes": Bool, "inIpRange": Bool,
}

// --- evaluation -------------------------------------------------------------

type node interface {
	typ() Type
	eval(Attributes) (any, error)
}

type literal struct {
	t Type
	v any
}

func (l literal) typ() Type                    { return l.t }
func (l literal) eval(Attributes) (any, error) { return l.v, nil }

type variable struct {
	name string
	t    Type
}

func (v variable) typ() Type { return v.t }
func (v variable) eval(a Attributes) (any, error) {
	if value, ok := a(v.name); ok {
		return value, nil
	}
	return nil, absent{v.name}
}

// call is every operator and function but the logical ones: its arguments are
// all evaluated, and an error in one is its own.
type call struct {
	t    Type
	args []node
	fn   func(args []any) (any, error)
}

func (c call) typ() Type { return c.t }
func (c call) eval(a Attributes) (any, error) {
	values := make([]any, len(c.args))
	for i, arg := range c.args {
		v, err := arg.eval(a)
		if err != nil {
			return nil, err
		}
		values[i] = v
	}
	return c.fn(values)
}

// logical is && or ||. One side can settle it whatever the other's error is.
type logical struct {
	and  bool
	l, r node
}

func (logical) typ() Type { return Bool }
func (n logical) eval(a Attributes) (any, error) {
	l, lerr := n.l.eval(a)
	r, rerr := n.r.eval(a)
	settles := !n.and
	if lerr == nil && l.(bool) == settles || rerr == nil && r.(bool) == settles {
		return settles, nil
	}
	if lerr != nil {
		return nil, lerr
	}
	if rerr != nil {
		return nil, rerr
	}
	return !settles, nil
}

// attribute is api.getAttribute(name, default).
type attribute struct {
	name string
	def  node
}

func (n attribute) typ() Type { return n.def.typ() }
func (n attribute) eval(a Attributes) (any, error) {
	v, ok := a(n.name)
	if !ok {
		return n.def.eval(a)
	}
	if err, failed := v.(error); failed {
		return nil, err
	}
	if t := typeOf(v); t != n.def.typ() {
		return nil, fmt.Errorf("%s is a %s and its default a %s", n.name, t, n.def.typ())
	}
	return v, nil
}

func typeOf(v any) Type {
	switch v.(type) {
	case bool:
		return Bool
	case int64:
		return Int
	case time.Time:
		return Timestamp
	case time.Duration:
		return Duration
	case []string:
		return List
	}
	return String
}

func compare(op string, a, b any) bool {
	var c int
	switch x := a.(type) {
	case string:
		c = strings.Compare(x, b.(string))
	case int64:
		switch y := b.(int64); {
		case x < y:
			c = -1
		case x > y:
			c = 1
		}
	case time.Time:
		c = x.Compare(b.(time.Time))
	case time.Duration:
		c = int(max(-1, min(1, x-b.(time.Duration))))
	case bool:
		if x != b.(bool) {
			c = 1
		}
	}
	switch op {
	case "==":
		return c == 0
	case "!=":
		return c != 0
	case "<":
		return c < 0
	case "<=":
		return c <= 0
	case ">":
		return c > 0
	}
	return c >= 0
}

// extract is the part of a value that a template such as
// "projects/{project}/" picks out.
func extract(value, template string) string {
	open, end := strings.IndexByte(template, '{'), strings.IndexByte(template, '}')
	prefix, suffix := template[:open], template[end+1:]
	i := strings.Index(value, prefix)
	if i < 0 {
		return ""
	}
	rest := value[i+len(prefix):]
	if suffix == "" {
		return rest
	}
	j := strings.Index(rest, suffix)
	if j < 0 {
		return ""
	}
	return rest[:j]
}

func templateOK(t string) bool {
	open, end := strings.IndexByte(t, '{'), strings.IndexByte(t, '}')
	if open < 0 || end < open+2 || strings.Count(t, "{") != 1 || strings.Count(t, "}") != 1 {
		return false
	}
	for _, c := range t[open+1 : end] {
		if c != '_' && !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

// dateParts are the timestamp's get functions. All but getDate and
// getFullYear count from zero.
var dateParts = map[string]func(time.Time) int{
	"getDate":         func(t time.Time) int { return t.Day() },
	"getDayOfMonth":   func(t time.Time) int { return t.Day() - 1 },
	"getDayOfWeek":    func(t time.Time) int { return int(t.Weekday()) },
	"getDayOfYear":    func(t time.Time) int { return t.YearDay() - 1 },
	"getFullYear":     func(t time.Time) int { return t.Year() },
	"getHours":        func(t time.Time) int { return t.Hour() },
	"getMilliseconds": func(t time.Time) int { return t.Nanosecond() / 1e6 },
	"getMinutes":      func(t time.Time) int { return t.Minute() },
	"getMonth":        func(t time.Time) int { return int(t.Month()) - 1 },
	"getSeconds":      func(t time.Time) int { return t.Second() },
}

// zone reads a time zone: a name from the IETF database, or an offset.
func zone(name string) (*time.Location, error) {
	signed := name
	if name != "" && name[0] >= '0' && name[0] <= '9' {
		signed = "+" + name
	}
	if t, err := time.Parse("-07:00", signed); err == nil {
		_, offset := t.Zone()
		return time.FixedZone(name, offset), nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil || name == "" || name == "Local" {
		return nil, fmt.Errorf("%q is not a time zone", name)
	}
	return loc, nil
}
