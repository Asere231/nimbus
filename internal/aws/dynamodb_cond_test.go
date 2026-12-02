package aws

import (
	"testing"
)

// DynamoDB condition expressions: precedence, parentheses, size() and
// nested paths.
//
// The precedence case is the one that matters most, because it was a
// SILENTLY WRONG ANSWER rather than a missing feature -- the old parser
// held a flat list of terms and evaluated them left to right, which is
// not DynamoDB's grouping.

// AND binds tighter than OR. Measured against the old flat evaluator
// before the rewrite, with an item where a=1, b=9, c=9:
//
//	a = 1 OR b = 2 AND c = 3
//	  DynamoDB:      a OR (b AND c)  -> true
//	  left to right: (a OR b) AND c  -> false
//
// Nothing in the suite caught that, which is why it is pinned here
// first.
func TestAndBindsTighterThanOr(t *testing.T) {
	item := map[string]any{
		"a": map[string]any{"N": "1"},
		"b": map[string]any{"N": "9"},
		"c": map[string]any{"N": "9"},
	}
	values := map[string]any{
		":one":   map[string]any{"N": "1"},
		":two":   map[string]any{"N": "2"},
		":three": map[string]any{"N": "3"},
		":nine":  map[string]any{"N": "9"},
	}

	for _, c := range []struct {
		expr string
		want bool
		why  string
	}{
		// a is 1, so the OR is satisfied however the AND turns out.
		{"a = :one OR b = :two AND c = :three", true, "a OR (b AND c)"},
		// Brackets change the meaning, and this is what the old
		// evaluator computed for the expression above.
		{"(a = :one OR b = :two) AND c = :three", false, "(a OR b) AND c"},
		// The same shape the other way round.
		{"b = :two AND c = :three OR a = :one", true, "(b AND c) OR a"},
		{"b = :two AND (c = :three OR a = :one)", false, "b AND (c OR a)"},
		// NOT binds tighter than AND.
		{"NOT a = :two AND b = :nine", true, "(NOT a) AND b"},
		{"NOT (a = :one AND b = :nine)", false, "NOT (a AND b)"},
	} {
		cond, aerr := parseCondition(c.expr, nil, values)
		if aerr != nil {
			t.Errorf("%s: %s", c.expr, aerr.Message)
			continue
		}
		if got := cond.matches(item); got != c.want {
			t.Errorf("%s (%s) = %v, want %v", c.expr, c.why, got, c.want)
		}
	}
}

// An expression must parse as a WHOLE. Evaluating the part that happened
// to parse is the FilterExpression trap -- fewer or more items than were
// asked for, with nothing saying so.
func TestAHalfParsedExpressionIsRefused(t *testing.T) {
	for _, expr := range []string{
		"a = :one b = :two", // two conditions with no join
		"(a = :one",         // unclosed
		"a = :one)",         // a stray close
		"NOT",               // nothing to negate
		"a = :one AND",      // ends where a condition belongs
	} {
		if _, aerr := parseCondition(expr, nil,
			map[string]any{":one": map[string]any{"N": "1"}, ":two": map[string]any{"N": "2"}}); aerr == nil {
			t.Errorf("%q was accepted", expr)
		}
	}
}

// --- nested paths --------------------------------------------------------

func nestedItem() map[string]any {
	return map[string]any{
		"id": map[string]any{"S": "1"},
		"profile": map[string]any{"M": map[string]any{
			"name": map[string]any{"S": "ada"},
			"address": map[string]any{"M": map[string]any{
				"city": map[string]any{"S": "london"},
			}},
		}},
		"tags": map[string]any{"L": []any{
			map[string]any{"S": "red"},
			map[string]any{"S": "blue"},
		}},
		"note":  map[string]any{"S": "hello"},
		"count": map[string]any{"N": "7"},
	}
}

func TestANestedPathResolvesThroughMapsAndLists(t *testing.T) {
	item := nestedItem()
	values := map[string]any{
		":ada":    map[string]any{"S": "ada"},
		":london": map[string]any{"S": "london"},
		":red":    map[string]any{"S": "red"},
		":blue":   map[string]any{"S": "blue"},
	}
	for _, c := range []struct {
		expr string
		want bool
	}{
		{"profile.name = :ada", true},
		{"profile.address.city = :london", true},
		{"tags[0] = :red", true},
		{"tags[1] = :blue", true},
		{"tags[0] = :blue", false},
		// A path that does not resolve is ABSENT rather than an error,
		// which is what makes attribute_not_exists mean what it says.
		{"attribute_not_exists(profile.missing)", true},
		{"attribute_exists(profile.name)", true},
		{"attribute_exists(profile.missing)", false},
		// Past the end of a list, and through a scalar as though it were
		// a map -- both absent, neither an error.
		{"attribute_not_exists(tags[9])", true},
		{"attribute_not_exists(note.inner)", true},
		{"begins_with(profile.name, :ada)", true},
	} {
		cond, aerr := parseCondition(c.expr, nil, values)
		if aerr != nil {
			t.Errorf("%s: %s", c.expr, aerr.Message)
			continue
		}
		if got := cond.matches(item); got != c.want {
			t.Errorf("%s = %v, want %v", c.expr, got, c.want)
		}
	}
}

// EVERY component of a path is resolved through
// ExpressionAttributeNames, not just the first. A path that resolved
// only its first component would silently read a literal `#n` as an
// attribute called `#n`.
func TestEveryComponentOfAPathIsSubstituted(t *testing.T) {
	item := nestedItem()
	names := map[string]string{"#p": "profile", "#n": "name"}
	values := map[string]any{":ada": map[string]any{"S": "ada"}}

	cond, aerr := parseCondition("#p.#n = :ada", names, values)
	if aerr != nil {
		t.Fatalf("#p.#n: %s", aerr.Message)
	}
	if !cond.matches(item) {
		t.Error("#p.#n did not resolve to profile.name")
	}
	// A mix of a placeholder and a literal, which is ordinary.
	cond, aerr = parseCondition("#p.name = :ada", names, values)
	if aerr != nil {
		t.Fatalf("#p.name: %s", aerr.Message)
	}
	if !cond.matches(item) {
		t.Error("#p.name did not resolve")
	}
	// A placeholder nobody declared is refused naming itself, rather
	// than read as an attribute literally called "#q".
	if _, aerr := parseCondition("#q = :ada", names, values); aerr == nil {
		t.Error("an undeclared name placeholder was accepted")
	}
}

// --- size() --------------------------------------------------------------

// size() is an OPERAND, not a condition: it turns the left side into a
// number. It is defined on the types real DynamoDB defines it on.
func TestSizeMeasuresTheTypesItIsDefinedOn(t *testing.T) {
	item := nestedItem()
	values := map[string]any{
		":zero":  map[string]any{"N": "0"},
		":one":   map[string]any{"N": "1"},
		":two":   map[string]any{"N": "2"},
		":three": map[string]any{"N": "3"},
		":five":  map[string]any{"N": "5"},
		":seven": map[string]any{"N": "7"},
	}
	for _, c := range []struct {
		expr string
		want bool
		why  string
	}{
		{"size(note) = :five", true, `"hello" is five characters`},
		{"size(tags) = :two", true, "two list members"},
		{"size(profile) = :two", true, "two map members"},
		{"size(note) > :one", true, "a size compares as a number"},
		{"size(tags[0]) = :five", false, `"red" is three characters, not five`},
		{"size(tags[0]) = :three", true, "a size of a nested path"},
		// A type size() is not defined on reports ABSENT rather than
		// zero: a zero would compare as a real number and make
		// `size(count) = :zero` true for a numeric attribute.
		{"size(count) = :zero", false, "size() is not defined on a number"},
		{"size(count) = :seven", false, "nor is it the number's value"},
		// A missing attribute has no size, so the comparison is false
		// rather than an error.
		{"size(missing) = :zero", false, "a missing attribute has no size"},
		{"attribute_not_exists(missing)", true, "but it is still absent"},
	} {
		cond, aerr := parseCondition(c.expr, nil, values)
		if aerr != nil {
			t.Errorf("%s (%s): %s", c.expr, c.why, aerr.Message)
			continue
		}
		if got := cond.matches(item); got != c.want {
			t.Errorf("%s (%s) = %v, want %v", c.expr, c.why, got, c.want)
		}
	}
}

// An undeclared :value is refused even inside a size comparison, which
// is worth its own check: the size branch parses its operand separately,
// so a resolution it skipped would read as a missing attribute and
// silently not match.
func TestAnUndeclaredValueInASizeComparisonIsRefused(t *testing.T) {
	if _, aerr := parseCondition("size(note) = :nope", nil,
		map[string]any{":five": map[string]any{"N": "5"}}); aerr == nil {
		t.Error("an undeclared :value inside size() was accepted")
	}
}

// size() of a BINARY is the decoded byte count, which is what DynamoDB
// reports -- the stored base64 is about a third longer, so measuring the
// stored string would be wrong by that much.
func TestSizeOfABinaryIsTheDecodedLength(t *testing.T) {
	// "hello" base64-encodes to "aGVsbG8=", which is 8 characters and 5
	// bytes.
	item := map[string]any{"blob": map[string]any{"B": "aGVsbG8="}}
	values := map[string]any{
		":three": map[string]any{"N": "3"},
		":five":  map[string]any{"N": "5"},
		":eight": map[string]any{"N": "8"},
	}
	for expr, want := range map[string]bool{
		"size(blob) = :five":  true,
		"size(blob) = :eight": false,
	} {
		cond, aerr := parseCondition(expr, nil, values)
		if aerr != nil {
			t.Fatalf("%s: %s", expr, aerr.Message)
		}
		if got := cond.matches(item); got != want {
			t.Errorf("%s = %v, want %v", expr, got, want)
		}
	}
}

// Parentheses and the rest reach the real Scan path, not only the
// parser -- which is what a client actually exercises.
func TestTheNewExpressionsReachTheScanPath(t *testing.T) {
	s := withItemsTable(t)
	mustDynamo(t, s, "PutItem", `{"TableName":"items","Item":{
		"id":{"S":"1"},"ts":{"N":"1"},"kind":{"S":"x"},
		"profile":{"M":{"name":{"S":"ada"}}},"tags":{"L":[{"S":"red"}]}}}`)
	mustDynamo(t, s, "PutItem", `{"TableName":"items","Item":{
		"id":{"S":"2"},"ts":{"N":"2"},"kind":{"S":"y"},
		"profile":{"M":{"name":{"S":"bob"}}},"tags":{"L":[{"S":"red"},{"S":"blue"}]}}}`)

	for _, c := range []struct {
		expr  string
		count float64
	}{
		{"(kind = :x OR kind = :y) AND attribute_exists(profile)", 2},
		{"profile.name = :ada", 1},
		{"size(tags) > :one", 1},
		{"NOT kind = :x", 1},
	} {
		rec, doc := dynamo(t, s, "Scan", `{"TableName":"items",
			"FilterExpression": `+quoteJSON(c.expr)+`,
			"ExpressionAttributeValues": {":x":{"S":"x"},":y":{"S":"y"},
				":ada":{"S":"ada"},":one":{"N":"1"}}}`)
		if rec.Code != 200 {
			t.Errorf("%s: %d %v", c.expr, rec.Code, doc["message"])
			continue
		}
		if doc["Count"] != c.count {
			t.Errorf("%s: Count = %v, want %v", c.expr, doc["Count"], c.count)
		}
	}
}
