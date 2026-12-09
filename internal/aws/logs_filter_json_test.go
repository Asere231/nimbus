package aws

import (
	"strings"
	"testing"
)

// JSON filter patterns: `{ $.level = "ERROR" }`.
//
// The event below is the example from AWS's filter-pattern page
// (FilterAndPatternSyntax.html), which is also where every operator and
// the precedence rule below come from. The page notes that the example
// must be entered on ONE line when testing, which is what a log event
// is anyway.
const awsExampleEvent = `{"eventType":"UpdateTrail",` +
	`"sourceIPAddress":"111.111.111.111",` +
	`"arrayKey":["value","another value"],` +
	`"objectList":[{"name":"a","id":1},{"name":"b","id":2}],` +
	`"SomeObject":null,` +
	`"cluster.name":"c"}`

// matchesPattern is the whole of what a filter pattern does: parse it,
// then ask it about one message.
func matchesPattern(t *testing.T, pattern, message string) bool {
	t.Helper()
	f, err := parseLogFilter(pattern)
	if err != nil {
		t.Fatalf("%q: %v", pattern, err)
	}
	return f.matches(message)
}

func TestAJSONFilterPatternSelectsOnFields(t *testing.T) {
	cases := []struct {
		pattern string
		want    bool
	}{
		// Strings take `=` and `!=`, which is all AWS's page lists.
		{`{ $.eventType = "UpdateTrail" }`, true},
		{`{ $.eventType = "CreateTrail" }`, false},
		{`{ $.eventType != "CreateTrail" }`, true},
		// A nested path, and an array index.
		{`{ $.objectList[0].name = "a" }`, true},
		{`{ $.objectList[1].name = "a" }`, false},
		{`{ $.arrayKey[1] = "another value" }`, true},
		// Numbers take all six operators.
		{`{ $.objectList[0].id = 1 }`, true},
		{`{ $.objectList[1].id > 1 }`, true},
		{`{ $.objectList[1].id >= 2 }`, true},
		{`{ $.objectList[0].id < 2 }`, true},
		{`{ $.objectList[0].id <= 1 }`, true},
		{`{ $.objectList[0].id != 2 }`, true},
		{`{ $.objectList[0].id > 1 }`, false},
		// A key containing a period needs bracket notation, with SINGLE
		// quotes -- AWS says double quotes there are a syntax error.
		{`{ $.['cluster.name'] = "c" }`, true},
		{`{ $.['cluster.name'] = "d" }`, false},
		// A wildcard inside a string value. The trailing, LEADING and
		// middle positions are all here because they exercise
		// different halves of the matcher: a pattern whose last
		// segment is empty never checks a suffix at all, so
		// `*Trail` is the only shape that catches a matcher which
		// forgets to.
		{`{ $.sourceIPAddress = "111.111.*" }`, true},
		{`{ $.sourceIPAddress = "112.*" }`, false},
		{`{ $.sourceIPAddress != "112.*" }`, true},
		{`{ $.eventType = "*Trail" }`, true},
		{`{ $.eventType = "*Trailz" }`, false},
		{`{ $.eventType = "Update*Trail" }`, true},
		{`{ $.eventType = "Update*Nope" }`, false},
		{`{ $.sourceIPAddress = "*.111.*" }`, true},
	}
	for _, tc := range cases {
		if got := matchesPattern(t, tc.pattern, awsExampleEvent); got != tc.want {
			t.Errorf("%s matched %v, want %v", tc.pattern, got, tc.want)
		}
	}
}

// `&&` binds TIGHTER than `||`. AWS states it outright -- "the following
// standard order of operations: () > && > ||" -- and its own examples
// rule out the alternative: the two patterns below differ ONLY in the
// parentheses, and the page documents the first as matching and the
// second as not.
//
// This is the test that matters most in the file. A flat list of terms
// folded left to right -- the bug the DynamoDB condition parser was
// rewritten for -- computes `(A || B) && C` for the first pattern and
// answers FALSE, where AWS answers true. Silently wrong rows.
//
// The event is chosen so AWS's documented outcomes hold: the email
// matches (A true), the coordinate does not (B false), and the third
// action is DELETE rather than "nonmatch" (C false).
func TestJSONPrecedenceBindsAndTighterThanOr(t *testing.T) {
	const event = `{"user":{"id":1,"email":"John.Stiles@example.com"},` +
		`"coordinates":[[0,1],[2,3]],` +
		`"actions":["GET","PUT","DELETE"]}`

	// A || (B && C) -- true, because A is true.
	const or = `{ $.user.email = "John.Stiles@example.com" || ` +
		`$.coordinates[0][1] = "nonmatch" && $.actions[2] = "nonmatch" }`
	if !matchesPattern(t, or, event) {
		t.Error("`A || B && C` did not match: it was read as `(A || B) && C`, " +
			"which is a left-to-right fold rather than AWS's () > && > ||")
	}

	// (A || B) && C -- false, because C is false.
	const and = `{ ($.user.email = "John.Stiles@example.com" || ` +
		`$.coordinates[0][1] = "nonmatch") && $.actions[2] = "nonmatch" }`
	if matchesPattern(t, and, event) {
		t.Error("`(A || B) && C` matched, but C is false")
	}

	// And the plain readings, so a parser that got BOTH backwards cannot
	// pass by cancelling itself out.
	if !matchesPattern(t, `{ $.user.id = 1 && $.actions[0] = "GET" }`, event) {
		t.Error("a true && true did not match")
	}
	if matchesPattern(t, `{ $.user.id = 1 && $.actions[0] = "PUT" }`, event) {
		t.Error("a true && false matched")
	}
	if !matchesPattern(t, `{ $.user.id = 9 || $.actions[0] = "GET" }`, event) {
		t.Error("a false || true did not match")
	}
}

// A selector that does not resolve is ABSENT, which matches nothing --
// not even `!=`. AWS gives `NOT EXISTS` for asking about absence, so a
// comparison does not have to mean it too. The DynamoDB rule, one
// service over.
func TestAJSONSelectorThatDoesNotResolveDoesNotMatch(t *testing.T) {
	for _, pattern := range []string{
		`{ $.nothing = "x" }`,
		`{ $.nothing != "x" }`,
		`{ $.nothing > 1 }`,
		`{ $.objectList[9].name = "a" }`, // index past the end
		`{ $.eventType.deeper = "a" }`,   // walking into a string
		`{ $.objectList[0].name.x = "a" }`,
	} {
		if matchesPattern(t, pattern, awsExampleEvent) {
			t.Errorf("%s matched an absent field", pattern)
		}
	}
}

func TestJSONIsNullAndNotExists(t *testing.T) {
	const event = `{"a":null,"t":true,"f":false,"s":"x"}`
	cases := []struct {
		pattern string
		want    bool
	}{
		{`{ $.a IS NULL }`, true},
		{`{ $.s IS NULL }`, false},
		{`{ $.t IS TRUE }`, true},
		{`{ $.f IS TRUE }`, false},
		{`{ $.f IS FALSE }`, true},
		{`{ $.t IS FALSE }`, false},
		{`{ $.missing NOT EXISTS }`, true},
		// A field PRESENT and null exists. That distinction is the whole
		// reason both forms exist.
		{`{ $.a NOT EXISTS }`, false},
		{`{ $.s NOT EXISTS }`, false},
		// IS NULL on an absent field is not a match: it does not exist,
		// so there is nothing that is null.
		{`{ $.missing IS NULL }`, false},
	}
	for _, tc := range cases {
		if got := matchesPattern(t, tc.pattern, event); got != tc.want {
			t.Errorf("%s matched %v, want %v", tc.pattern, got, tc.want)
		}
	}
}

// `IS NOT` and `EXISTS` are refused because AWS ITSELF does not support
// them: "The variables IS NOT and EXISTS currently aren't supported."
// Refusing them by name is fidelity rather than a gap.
func TestJSONRefusesWhatAWSItselfDoesNotSupport(t *testing.T) {
	for _, pattern := range []string{
		`{ $.a IS NOT NULL }`,
		`{ $.a EXISTS }`,
	} {
		_, err := parseLogFilter(pattern)
		if err == nil {
			t.Errorf("%s was accepted, but AWS does not support it", pattern)
			continue
		}
		if !strings.Contains(err.Error(), "AWS") {
			t.Errorf("the refusal for %s does not say whose limit it is: %v", pattern, err)
		}
	}
}

// Regex (`%...%`) and wildcard selectors (`$.*`) are REFUSED by name.
//
// Regex because Go's RE2 accepts a strict superset of CloudWatch's
// dialect -- CloudWatch forbids `(` and `)` outright -- so building it
// on `regexp` would make a pattern work here and fail in real
// CloudWatch, which is the one direction an emulator must not fail in.
// A wildcard selector because it carries quotas of its own that nothing
// here would enforce.
func TestJSONRefusesRegexAndWildcardSelectors(t *testing.T) {
	cases := []struct {
		pattern string
		says    string
	}{
		{`{ $.eventType = %Trail% }`, "regular expression"},
		{`{ $.* = "c" }`, "wildcard"},
		{`{ $.arrayKey[*] = "value" }`, "wildcard"},
	}
	for _, tc := range cases {
		_, err := parseLogFilter(tc.pattern)
		if err == nil {
			t.Errorf("%s was accepted", tc.pattern)
			continue
		}
		if !strings.Contains(err.Error(), tc.says) {
			t.Errorf("the refusal for %s does not name it: %v", tc.pattern, err)
		}
	}
}

// A message that is not JSON has no fields to select on, so a JSON
// pattern does not match it. It must not ERROR either: one odd line in a
// group cannot be allowed to fail the whole query.
func TestANonJSONMessageDoesNotMatchAJSONPattern(t *testing.T) {
	for _, message := range []string{
		"ERROR connection refused",
		"",
		"{not json at all",
		"[1,2,3]", // JSON, but an array has no properties
		`"a string"`,
	} {
		if matchesPattern(t, `{ $.level = "ERROR" }`, message) {
			t.Errorf("a JSON pattern matched %q", message)
		}
	}
}

// A selector pointing AT an array or object does not match, which AWS
// states: "the filter pattern won't match the log format".
func TestAJSONSelectorOnAnObjectOrArrayDoesNotMatch(t *testing.T) {
	for _, pattern := range []string{
		`{ $.arrayKey = "value" }`,
		`{ $.arrayKey != "value" }`,
		`{ $.objectList = "a" }`,
		`{ $.arrayKey IS NULL }`,
	} {
		if matchesPattern(t, pattern, awsExampleEvent) {
			t.Errorf("%s matched a container", pattern)
		}
	}
}

// A number comparison is NUMERIC, not textual. AWS documents
// `{ $.number[0] = 1e+3 }` as matching, and `1e+3` is not the text
// `1000` -- so a parser comparing the rendered strings answers false
// where AWS answers true.
//
// A QUOTED number is text, which is the other half: `"404"` must not be
// read as the number 404, or a pattern asking about a string field
// silently becomes an arithmetic one.
func TestJSONNumericComparisonIsNumericNotTextual(t *testing.T) {
	const event = `{"n":1000,"big":1e9,"neg":-5,"code":"404","frac":1.5}`
	cases := []struct {
		pattern string
		want    bool
	}{
		{`{ $.n = 1e+3 }`, true},
		{`{ $.n = 1000 }`, true},
		{`{ $.big > 1e8 }`, true},
		{`{ $.neg < 0 }`, true},
		{`{ $.neg = -5 }`, true},
		{`{ $.frac > 1 }`, true},
		{`{ $.frac < 1 }`, false},
		// A numeric literal against a numeric STRING compares
		// numerically: `status_code = 404` against the field "404" is
		// AWS's own documented case, in the space-delimited form.
		{`{ $.code = 404 }`, true},
		{`{ $.code >= 400 }`, true},
		// Quoted, so textual -- and the text really is "404".
		{`{ $.code = "404" }`, true},
		// The case that makes `quoted` load-bearing rather than
		// cosmetic: as TEXT, "1e+3" is not "1000", so a quoted literal
		// read as a number would match where it must not.
		{`{ $.n = "1e+3" }`, false},
		{`{ $.n = "1000" }`, true},
		// Ordering against a non-number is FALSE rather than an error:
		// an event whose field is the wrong type simply does not match,
		// exactly as DynamoDB's `>` against a string does not.
		{`{ $.code > "400" }`, false},
	}
	for _, tc := range cases {
		if got := matchesPattern(t, tc.pattern, event); got != tc.want {
			t.Errorf("%s matched %v, want %v", tc.pattern, got, tc.want)
		}
	}
}

// A pattern that does not parse as a WHOLE is refused. Evaluating the
// part that happened to parse is the FilterExpression trap: fewer or
// more events than were asked for, with nothing saying so.
func TestAMalformedJSONPatternIsRefused(t *testing.T) {
	for _, pattern := range []string{
		`{ $.a = "x"`,           // unclosed brace
		`{ }`,                   // empty
		`{ $.a }`,               // an operand with no condition
		`{ $.a = }`,             // an operator with no literal
		`{ $.a = "x" $.b = 1 }`, // two conditions with no operator between
		`{ a = "x" }`,           // not a selector
		`{ $.a ~ "x" }`,         // not an operator
		`{ ($.a = 1 }`,          // unclosed paren
		`{ $.a = "unterminated }`,
		`{ $.["double.quoted"] = 1 }`, // AWS: a syntax error
	} {
		if _, err := parseLogFilter(pattern); err == nil {
			t.Errorf("%s was accepted", pattern)
		}
	}
}

// The whole way through: a JSON pattern over FilterLogEvents, which is
// the only call that takes one.
func TestAJSONPatternOverTheWire(t *testing.T) {
	s := newLogsTestServer(t)
	mustLogs(t, s, "CreateLogGroup", `{"logGroupName": "/aws/lambda/fn"}`)
	mustLogs(t, s, "CreateLogStream",
		`{"logGroupName": "/aws/lambda/fn", "logStreamName": "s"}`)
	mustLogs(t, s, "PutLogEvents", `{"logGroupName":"/aws/lambda/fn",`+
		`"logStreamName":"s","logEvents":[`+
		`{"timestamp":1000,"message":`+quoteJSON(`{"level":"ERROR","code":500}`)+`},`+
		`{"timestamp":2000,"message":`+quoteJSON(`{"level":"INFO","code":200}`)+`},`+
		`{"timestamp":3000,"message":"not json at all"}]}`)

	doc := mustLogs(t, s, "FilterLogEvents", `{"logGroupName":"/aws/lambda/fn",`+
		`"filterPattern":`+quoteJSON(`{ $.level = "ERROR" }`)+`}`)
	events := doc["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("`{ $.level = \"ERROR\" }` matched %d events, want 1: %v", len(events), events)
	}
	if !strings.Contains(str(events[0].(map[string]any)["message"]), "ERROR") {
		t.Errorf("the wrong event came back: %v", events[0])
	}

	// A numeric condition, and one that matches both.
	doc = mustLogs(t, s, "FilterLogEvents", `{"logGroupName":"/aws/lambda/fn",`+
		`"filterPattern":`+quoteJSON(`{ $.code >= 200 }`)+`}`)
	if n := len(doc["events"].([]any)); n != 2 {
		t.Errorf("`{ $.code >= 200 }` matched %d events, want 2", n)
	}
}
