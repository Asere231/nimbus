package azure

import (
	"strings"
	"testing"
)

// Parentheses in a `where`, and the precedence around them.
//
// `(a or b) and c` is ordinary KQL and used to be refused by name --
// which was the right answer while nothing could evaluate it, since the
// alternative is evaluating a grouping the server guessed at. The
// refusal is the thing worth removing, not the care behind it.

func condRows() []logLine {
	return []logLine{
		{Time: "2026-11-11T10:00:00Z", Table: "ContainerAppConsoleLogs", App: "web", Message: "started"},
		{Time: "2026-11-11T10:00:01Z", Table: "ContainerAppConsoleLogs", App: "web", Message: "GET /"},
		{Time: "2026-11-11T10:00:02Z", Table: "ContainerAppConsoleLogs", App: "api", Message: "GET /health"},
		{Time: "2026-11-11T10:00:03Z", Table: "ContainerAppConsoleLogs", App: "worker", Message: "tick"},
	}
}

func TestAWhereGroupsWithParentheses(t *testing.T) {
	rows := condRows()
	for _, c := range []struct {
		query string
		want  int
		why   string
	}{
		// The grouping decides, and the two readings differ: with the
		// brackets honoured this is (web or api) and "GET", which is two
		// rows; read as web or (api and "GET") it would be three.
		{`ContainerAppConsoleLogs | where (ContainerAppName_s == "web" or ` +
			`ContainerAppName_s == "api") and Log_s contains "GET"`, 2,
			"the brackets must bind the two names together"},

		// Without brackets, `and` binds tighter, so this IS
		// web or (api and "GET") -- three rows. The old splitter got
		// this right and it still has to.
		{`ContainerAppConsoleLogs | where ContainerAppName_s == "web" or ` +
			`ContainerAppName_s == "api" and Log_s contains "GET"`, 3,
			"and must bind tighter than or"},

		// Nested.
		{`ContainerAppConsoleLogs | where ((ContainerAppName_s == "web") or ` +
			`(ContainerAppName_s == "worker"))`, 3, "nested groups"},

		// A group on the right-hand side of an `and`.
		{`ContainerAppConsoleLogs | where Log_s contains "GET" and ` +
			`(ContainerAppName_s == "api" or ContainerAppName_s == "nobody")`, 1,
			"a group after an and"},

		// `not`, which is ordinary KQL and was not supported either.
		{`ContainerAppConsoleLogs | where not (ContainerAppName_s == "web")`, 2, "not"},
		{`ContainerAppConsoleLogs | where not ContainerAppName_s == "web"`, 2, "not without brackets"},
	} {
		table, err := runKQL(c.query, rows)
		if err != nil {
			t.Errorf("%s (%s): %v", c.query, c.why, err)
			continue
		}
		if len(table.Rows) != c.want {
			t.Errorf("%s (%s): %d rows, want %d", c.query, c.why, len(table.Rows), c.want)
		}
	}
}

// A function's brackets are NOT a group, which is the whole difficulty:
// a comparison legitimately contains a pair. The discriminator is the
// character immediately before the bracket -- a letter, digit or
// underscore makes it a function's argument list -- and KQL has no
// syntax where a function name is separated from its own bracket by a
// space, which is what makes that precise rather than a heuristic.
func TestAFunctionsBracketsAreNotAGroup(t *testing.T) {
	rows := condRows()
	for _, q := range []string{
		`ContainerAppConsoleLogs | where TimeGenerated > ago(3650d)`,
		`ContainerAppConsoleLogs | where TimeGenerated > ago(3650d) and ContainerAppName_s == "web"`,
		`ContainerAppConsoleLogs | where (TimeGenerated > ago(3650d)) and ` +
			`(ContainerAppName_s == "web" or ContainerAppName_s == "api")`,
	} {
		if _, err := runKQL(q, rows); err != nil {
			t.Errorf("%s: %v", q, err)
		}
	}
	// And the grouping still decides when a function is inside it.
	table, err := runKQL(`ContainerAppConsoleLogs | where (ContainerAppName_s == "web" or `+
		`ContainerAppName_s == "api") and TimeGenerated > ago(3650d)`, rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(table.Rows) != 3 {
		t.Errorf("%d rows, want 3", len(table.Rows))
	}
}

// A quoted value may contain anything at all -- brackets and the words
// `and`, `or` and `not` included. `Log_s contains "x and y"` is ONE
// comparison, which is the word-boundary rule the old splitter already
// needed for the `and` inside "android".
func TestAQuotedValueIsNotParsedAsSyntax(t *testing.T) {
	rows := []logLine{
		{Time: "2026-11-11T10:00:00Z", Table: "ContainerAppConsoleLogs", App: "web",
			Message: "x and y"},
		{Time: "2026-11-11T10:00:01Z", Table: "ContainerAppConsoleLogs", App: "web",
			Message: "a (nested) note"},
		{Time: "2026-11-11T10:00:02Z", Table: "ContainerAppConsoleLogs", App: "android",
			Message: "nothing"},
	}
	for _, c := range []struct {
		query string
		want  int
	}{
		{`ContainerAppConsoleLogs | where Log_s contains "x and y"`, 1},
		{`ContainerAppConsoleLogs | where Log_s contains "(nested)"`, 1},
		// The `and` inside a column VALUE, which is the original trap.
		{`ContainerAppConsoleLogs | where ContainerAppName_s == "android"`, 1},
		// And a quoted bracket inside a group.
		{`ContainerAppConsoleLogs | where (Log_s contains "(nested)" or Log_s contains "x and y")`, 2},
	} {
		table, err := runKQL(c.query, rows)
		if err != nil {
			t.Errorf("%s: %v", c.query, err)
			continue
		}
		if len(table.Rows) != c.want {
			t.Errorf("%s: %d rows, want %d", c.query, len(table.Rows), c.want)
		}
	}
}

// An expression that does not parse as a WHOLE is refused. Evaluating
// the part that happened to parse is the FilterExpression trap: fewer or
// more rows than were asked for, with nothing saying so.
func TestAMalformedConditionIsRefusedRatherThanPartlyApplied(t *testing.T) {
	rows := condRows()
	for _, c := range []struct{ query, names string }{
		{`ContainerAppConsoleLogs | where (ContainerAppName_s == "web"`, "unclosed"},
		{`ContainerAppConsoleLogs | where ContainerAppName_s == "web")`, "unexpected"},
		{`ContainerAppConsoleLogs | where ()`, "condition"},
		{`ContainerAppConsoleLogs | where ContainerAppName_s == "web" and`, "condition"},
	} {
		table, err := runKQL(c.query, rows)
		if err == nil {
			t.Errorf("%s was not refused (returned %d rows)", c.query, len(table.Rows))
			continue
		}
		if !strings.Contains(strings.ToLower(err.Error()), c.names) {
			t.Errorf("the refusal of %q does not say %q: %v", c.query, c.names, err)
		}
	}
}

// A keyword must STAND ALONE. `order` starts with `or` and `android`
// contains `and`, so a prefix match would cut an identifier in half --
// and the column names here really do contain them.
func TestAKeywordInsideAnIdentifierIsNotAKeyword(t *testing.T) {
	for _, c := range []struct {
		expr string
		at   int
		want int
	}{
		{"android", 0, 0},
		{"order", 0, 0},
		{"notable", 0, 0},
		{" and x", 0, 3},
		{" or x", 0, 2},
		{" not x", 0, 3},
	} {
		if got := keywordAt(c.expr, c.at); got != c.want {
			t.Errorf("keywordAt(%q) = %d, want %d", c.expr, got, c.want)
		}
	}
}
