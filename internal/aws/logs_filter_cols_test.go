package aws

import (
	"strings"
	"testing"
)

// Space-delimited filter patterns: `[ip, user, status_code = 404]`.
//
// The lines and the patterns below are AWS's own, from its
// filter-pattern page (FilterAndPatternSyntax.html).
const apacheLine = `127.0.0.1 Prod frank [10/Oct/2000:13:25:15 -0700] ` +
	`"GET /index.html HTTP/1.0" 404 1534`

// The same shape, answering 200, so a filter has something to NOT
// match as well as something to match.
const okLine = `10.0.0.9 Dev ada [11/Oct/2000:01:02:03 -0700] ` +
	`"GET /ok.html HTTP/1.0" 200 12`

// A bracketed or double-quoted run is ONE field. AWS states it --
// "Characters between brackets ("[]") and double quotation marks ("")
// are considered single fields" -- and it is what makes the line above
// seven fields rather than thirteen.
//
// The delimiters are STRIPPED, which AWS does not state either way.
// Keeping them would make a client write the bracket into its own
// literal to match a field whose content is the timestamp. Nimbus's
// choice, and the reason it is a test rather than a comment is that
// nothing else would notice if it changed.
func TestBracketedAndQuotedRunsAreSingleFields(t *testing.T) {
	got := logSplitFields(apacheLine)
	want := []string{
		"127.0.0.1", "Prod", "frank",
		"10/Oct/2000:13:25:15 -0700",
		"GET /index.html HTTP/1.0",
		"404", "1534",
	}
	if len(got) != len(want) {
		t.Fatalf("split into %d fields, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("field %d = %q, want %q", i, got[i], want[i])
		}
	}

	// Degenerate lines must not panic or lose the rest of the line: a
	// log group holds whatever was written to it, and an unterminated
	// bracket is a line, not a pattern.
	for _, tc := range []struct {
		line string
		want int
	}{
		{"", 0},
		{"   ", 0},
		{"a  b", 2}, // a run of spaces is one delimiter
		{`[unterminated`, 1},
		{`"unterminated`, 1},
		{`a [b c] "d e" f`, 4},
	} {
		if n := len(logSplitFields(tc.line)); n != tc.want {
			t.Errorf("%q split into %d fields, want %d: %q",
				tc.line, n, tc.want, logSplitFields(tc.line))
		}
	}
}

func TestASpaceDelimitedPatternNamesColumnsPositionally(t *testing.T) {
	cases := []struct {
		pattern string
		want    bool
	}{
		{`[ip, user, username, timestamp, request, status_code, bytes]`, true},
		{`[ip = "127.0.0.1", user, username, timestamp, request, status_code, bytes]`, true},
		{`[ip = "10.0.0.1", user, username, timestamp, request, status_code, bytes]`, false},
		// The name says which POSITION, so a condition on the wrong one
		// does not match however right the value looks.
		{`[ip = "Prod", user, username, timestamp, request, status_code, bytes]`, false},
		{`[ip, user = "Prod", username, timestamp, request, status_code, bytes]`, true},
		// Numeric, on a field that is a string holding a number.
		{`[ip, user, username, timestamp, request, status_code = 404, bytes]`, true},
		{`[ip, user, username, timestamp, request, status_code >= 400, bytes]`, true},
		{`[ip, user, username, timestamp, request, status_code < 400, bytes]`, false},
		// A wildcard, including into a field that only exists because
		// brackets and quotes were honoured when splitting.
		{`[ip, user, username, timestamp = "10/Oct/2000*", request, status_code, bytes]`, true},
		{`[ip, user, username, timestamp, request = "GET *", status_code, bytes]`, true},
		{`[ip, user, username, timestamp, request = "POST *", status_code, bytes]`, false},
	}
	for _, tc := range cases {
		if got := matchesPattern(t, tc.pattern, apacheLine); got != tc.want {
			t.Errorf("%s matched %v, want %v", tc.pattern, got, tc.want)
		}
	}
}

// `...` absorbs any number of unnamed fields, so the names AFTER it are
// anchored to the END of the line. That anchoring is the whole point of
// it: without it the names would still count from the start and `...`
// would mean nothing.
func TestTheEllipsisAnchorsTheNamesAfterItToTheEnd(t *testing.T) {
	cases := []struct {
		pattern string
		want    bool
	}{
		{`[..., request, status_code = 404, bytes]`, true},
		{`[..., request, status_code = 410, bytes]`, false},
		{`[..., bytes = 1534]`, true},
		{`[..., bytes = 9999]`, false},
		{`[..., request = "GET *", status_code, bytes]`, true},
		// Named before AND after: the head counts from the start, the
		// tail from the end, and the `...` covers whatever is between.
		{`[ip = "127.0.0.1", ..., bytes = 1534]`, true},
		{`[ip = "10.0.0.1", ..., bytes = 1534]`, false},
		{`[ip = "127.0.0.1", ..., bytes = 9999]`, false},
	}
	for _, tc := range cases {
		if got := matchesPattern(t, tc.pattern, apacheLine); got != tc.want {
			t.Errorf("%s matched %v, want %v", tc.pattern, got, tc.want)
		}
	}

	// The tail really is anchored to the end rather than to a fixed
	// offset: the same pattern must follow a line that grew.
	long := apacheLine + " extra 7777"
	if !matchesPattern(t, `[..., bytes = 7777]`, long) {
		t.Error("`[..., bytes = 7777]` did not follow the last field of a longer line")
	}
	if matchesPattern(t, `[..., bytes = 1534]`, long) {
		t.Error("`[..., bytes = 1534]` matched a field that is no longer last")
	}
}

// Every pattern AWS's page gives, against the line it gives.
//
// This is the closest thing to an oracle available offline, and it is
// what settled the field-count rule below: `[w1=ERROR, w2]` names two
// columns and its line has seven, so a pattern CANNOT be required to
// name every field.
func TestEveryDocumentedSpaceDelimitedPatternMatchesItsLine(t *testing.T) {
	const infoLine = "INFO 09/25/2014 12:00:00 GET /service/resource/67 1200"
	const errLine = "ERROR 09/25/2014 12:00:02 Failed to process request"
	cases := []struct {
		pattern string
		line    string
		want    bool
	}{
		{`[w1=ERROR, w2]`, errLine, true},
		{`[w1=ERROR, w2]`, infoLine, false},
		{`[w1=ERROR || w1=WARNING, w2]`, errLine, true},
		{`[w1=ERROR || w1=WARNING, w2]`, infoLine, false},
		{`[w1!=ERROR && w1!=WARNING, w2]`, infoLine, true},
		{`[w1!=ERROR && w1!=WARNING, w2]`, errLine, false},
		{`[logLevel, date, time, method, url, response_time]`, infoLine, true},
		{`[ip, user, username, timestamp, request =*.html*, status_code = 4*, bytes]`,
			apacheLine, true},
		{`[..., request =*.html*, status_code = 4*, bytes]`, apacheLine, true},
		{`[ip, user, username, timestamp, request =*.html*, ` +
			`status_code = 404 || status_code = 410, bytes]`, apacheLine, true},
	}
	for _, tc := range cases {
		if got := matchesPattern(t, tc.pattern, tc.line); got != tc.want {
			t.Errorf("%s against %q matched %v, want %v", tc.pattern, tc.line, got, tc.want)
		}
	}
}

// A line with FEWER fields than the pattern names cannot match: there
// is no field in that position to compare.
//
// The rule is "at least as many", NOT "exactly as many", and AWS states
// neither. It is the only reading under which all of its documented
// examples work, and it errs toward matching more rather than fewer --
// away from the empty answer that reads as "nothing has been logged
// yet". Nimbus's choice.
func TestALineWithFewerFieldsThanNamesDoesNotMatch(t *testing.T) {
	if matchesPattern(t, `[a, b, c, d]`, "one two three") {
		t.Error("a 4-column pattern matched a 3-field line")
	}
	if !matchesPattern(t, `[a, b, c]`, "one two three") {
		t.Error("a 3-column pattern did not match a 3-field line")
	}
	// At LEAST as many, so a longer line still matches.
	if !matchesPattern(t, `[a, b, c]`, "one two three four five") {
		t.Error("a 3-column pattern did not match a longer line")
	}
	// With an ellipsis the head and the tail must still both fit.
	if matchesPattern(t, `[a, b, ..., y, z]`, "one two three") {
		t.Error("a pattern naming 4 columns around an ellipsis matched a 3-field line")
	}
	if !matchesPattern(t, `[a, b, ..., y, z]`, "one two three four") {
		t.Error("a pattern naming 4 columns around an ellipsis did not match 4 fields")
	}
}

// Conditions in different slots are ANDed: every one must hold. Within
// one slot `&&` binds tighter than `||`, which AWS states for the JSON
// form on the same page and leaves unsaid for this one -- so it is
// Nimbus's reading, chosen to be the same language twice rather than
// two.
func TestColumnConditionsCombineAcrossCommasAndWithinASlot(t *testing.T) {
	const line = "a 1 9 9"
	cases := []struct {
		pattern string
		want    bool
	}{
		{`[w1 = "a", w2 = 1, w3, w4]`, true},
		{`[w1 = "a", w2 = 2, w3, w4]`, false}, // one slot failing fails the line
		{`[w1 = "z", w2 = 1, w3, w4]`, false},
		// A || (B && C) -- true because A is true. A left-to-right fold
		// computes (A || B) && C and answers false, which is the
		// precedence bug in the other form's clothes.
		{`[w1 = "a" || w2 = 2 && w3 = 3, w2, w3, w4]`, true},
		// Parentheses group a condition, but only AFTER the name: every
		// slot must declare the position it stands for, so one starting
		// with `(` is refused rather than silently occupying a position
		// it does not name. AWS documents no parentheses for this form
		// at all.
		// A slot's FIRST token is that slot's own name, so a condition
		// there has to start with it -- naming another slot's column
		// first would declare it twice.
		{`[w1 = "a" && (w2 = 1 || w3 = 5), w2, w3, w4]`, true},
		{`[w1 = "a" && (w2 = 2 || w3 = 5), w2, w3, w4]`, false},
		{`[w1 = "z" && (w2 = 1 || w3 = 9), w2, w3, w4]`, false},
		{`[w1 = "z" || w2 = 1, w2, w3, w4]`, true},
		{`[w1 = "z" && w2 = 1, w2, w3, w4]`, false},
	}
	for _, tc := range cases {
		if got := matchesPattern(t, tc.pattern, line); got != tc.want {
			t.Errorf("%s matched %v, want %v", tc.pattern, got, tc.want)
		}
	}
}

func TestAMalformedColumnPatternIsRefused(t *testing.T) {
	cases := []struct {
		pattern string
		says    string
	}{
		// A second `...` cannot be placed: either anchoring would be a
		// guess, and AWS documents only one.
		{`[..., a, ..., b]`, "one `...`"},
		// A condition on a column nobody declared would silently match
		// nothing -- the empty-result trap.
		//
		// Only reachable from a slot holding MORE than one comparison,
		// which is narrower than it looks: a slot's first token always
		// declares its own name, so `[ip, user, nosuch = 1]` is fine --
		// it declares a third column called `nosuch`. The refusal is
		// for the second name in `b = 1 || nosuch = 2`, which refers to
		// a column the pattern never positions.
		{`[a, b = 1 || nosuch = 2]`, "not one of the columns"},
		{`[a, b = 1 && other > 2, c]`, "not one of the columns"},
		// A repeated name makes the reference ambiguous.
		{`[ip, user, ip]`, "twice"},
		{`[a, b]`, ""}, // the control: this one is fine
		{`[]`, "no columns"},
		{`[,]`, "empty"},
		{`[a, b`, "`[]`"},
		{`[a, b = ]`, ""},
		{`[a = %4(0|1)%]`, "parentheses"},
		{`[a = %4%, b = %5%, c = %6%]`, "at most 2"},
		{`[(a = 1), b]`, "name a column"},
	}
	for _, tc := range cases {
		_, err := parseLogFilter(tc.pattern)
		if tc.says == "" && tc.pattern == `[a, b]` {
			if err != nil {
				t.Errorf("%s was refused: %v", tc.pattern, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s was accepted", tc.pattern)
			continue
		}
		if tc.says != "" && !strings.Contains(err.Error(), tc.says) {
			t.Errorf("the refusal for %s does not name it: %v", tc.pattern, err)
		}
	}
}

func TestASpaceDelimitedPatternOverTheWire(t *testing.T) {
	s := newLogsTestServer(t)
	mustLogs(t, s, "CreateLogGroup", `{"logGroupName": "/aws/lambda/fn"}`)
	mustLogs(t, s, "CreateLogStream",
		`{"logGroupName": "/aws/lambda/fn", "logStreamName": "s"}`)
	mustLogs(t, s, "PutLogEvents", `{"logGroupName":"/aws/lambda/fn",`+
		`"logStreamName":"s","logEvents":[`+
		`{"timestamp":1000,"message":`+quoteJSON(apacheLine)+`},`+
		`{"timestamp":2000,"message":`+quoteJSON(okLine)+`}]}`)

	doc := mustLogs(t, s, "FilterLogEvents", `{"logGroupName":"/aws/lambda/fn",`+
		`"filterPattern":`+quoteJSON(`[..., status_code = 4*, bytes]`)+`}`)
	events := doc["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("`[..., status_code = 4*, bytes]` matched %d events, want 1: %v",
			len(events), events)
	}
	if !strings.Contains(str(events[0].(map[string]any)["message"]), "404") {
		t.Errorf("the wrong event came back: %v", events[0])
	}

	doc = mustLogs(t, s, "FilterLogEvents", `{"logGroupName":"/aws/lambda/fn",`+
		`"filterPattern":`+quoteJSON(`[ip, user, username, timestamp, request, code >= 200, bytes]`)+`}`)
	if n := len(doc["events"].([]any)); n != 2 {
		t.Errorf("`code >= 200` matched %d events, want 2", n)
	}
}
