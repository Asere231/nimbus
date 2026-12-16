package storage

import (
	"encoding/xml"
	"net/http/httptest"
	"strings"
	"testing"
)

// The TagsPredicate grammar, in both of its dialects.
//
// Microsoft documents TWO grammars for one idea, and says so outright on
// the "Manage and find Azure Blob data with blob index tags" page (read
// 2026-12-15): "There are two additional operators, not equal and logical
// or, that are allowed in the conditional `x-ms-if-tags` header for blob
// operations but do not exist in the `Find Blobs by Tags` operation."
//
//	header (x-ms-if-tags, x-ms-source-if-tags)
//	  = <> > >= < <= AND OR, parentheses,
//	  "A TagsPredicate might include at most 10 logical operations."
//	filter (where= on Find Blobs by Tags)
//	  = > >= < <= AND, plus @container; no <>, no OR, no stated limit
//
// Both: "Tag values must be enclosed in single quotes"; a tag name that is
// a regular SQL identifier may be bare and one with special characters
// "must be delimited with double quotes"; "All tag values are strings, and
// the supported binary relational operators use a lexicographic sorting of
// the tag values."
//
// An invalid expression is 400 on both surfaces; an unmet header predicate
// is 412. Microsoft names NO error code for either, on any page.
func TestTheTagsPredicateGrammar(t *testing.T) {
	tags := map[string]string{
		"Status":   "In Progress",
		"Priority": "05",
		"odd name": "x",
	}
	for _, tc := range []struct {
		expr string
		want bool
	}{
		// Equality, and the two ways to write a name.
		{`"Status" = 'In Progress'`, true},
		{`Status = 'In Progress'`, true},
		{`"Status" = 'Done'`, false},
		{`"odd name" = 'x'`, true},

		// Not equal, header-only.
		{`"Status" <> 'Done'`, true},
		{`"Status" <> 'In Progress'`, false},

		// Lexicographic ordering, which is the whole reason values are
		// padded: '05' < '10' as text, and '5' would not be.
		{`"Priority" >= '05'`, true},
		{`"Priority" > '05'`, false},
		{`"Priority" <= '05'`, true},
		{`"Priority" < '06'`, true},
		{`"Priority" > '100'`, false},

		// AND and OR.
		{`"Status" = 'In Progress' AND "Priority" = '05'`, true},
		{`"Status" = 'Done' AND "Priority" = '05'`, false},
		{`"Status" = 'Done' OR "Priority" = '05'`, true},
		{`"Status" = 'Done' OR "Priority" = '99'`, false},

		// Case: Microsoft's own CLI examples use lowercase `and`, while
		// the REST tables use `AND`, so both are accepted. Tag names and
		// values stay case-SENSITIVE ("Tag keys and values are
		// case-sensitive").
		{`"Status" = 'In Progress' and "Priority" = '05'`, true},
		{`"status" = 'In Progress'`, false},
		{`"Status" = 'in progress'`, false},

		// Precedence: AND binds tighter than OR. Microsoft states the
		// precedence NOWHERE -- it says only that parentheses "might be
		// used to group logical expressions and control canonical order
		// of operation" -- so this is NIMBUS'S READING of the SQL subset
		// it claims to be. The case is chosen so the two readings
		// DISAGREE: with AND tighter it is true, and folded left to
		// right it is (false OR false) AND true = false.
		{`"Status" = 'Done' OR "Priority" = '05' AND "Status" = 'In Progress'`, true},
		// Parentheses force the other answer, which is what they are for.
		{`("Status" = 'Done' OR "Priority" = '05') AND "Status" = 'In Progress'`, true},
		{`("Status" = 'Done' OR "Priority" = '99') AND "Status" = 'In Progress'`, false},
		{`"Status" = 'In Progress' AND ("Priority" = '99' OR "Priority" = '05')`, true},

		// An ABSENT tag makes EVERY comparison false, `<>` included.
		// Microsoft documents this nowhere, on either surface, so it is
		// NIMBUS'S CHOICE: it is SQL's three-valued UNKNOWN collapsed to
		// false, and it is what "the predicate must evaluate to true
		// against the blob's tags" reads as. Reading `<>` as true for an
		// absent tag would make a predicate about a tag match a blob that
		// has never heard of it.
		{`"nosuch" = 'x'`, false},
		{`"nosuch" <> 'x'`, false},
		{`"nosuch" > 'x'`, false},
		{`"nosuch" < 'x'`, false},
		{`"nosuch" >= 'x'`, false},
		{`"nosuch" <= 'x'`, false},
		{`"nosuch" = 'x' OR "Status" = 'In Progress'`, true},
		{`"nosuch" <> 'x' AND "Status" = 'In Progress'`, false},

		// An empty value is a real value: a tag may be "between zero and
		// 256 characters".
		{`"Status" = ''`, false},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			p, err := parseTagPredicate(tc.expr, tagDialectHeader)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if got := p.matches(tags, ""); got != tc.want {
				t.Errorf("= %v, want %v", got, tc.want)
			}
		})
	}
}

// What is malformed is REFUSED, not read as a predicate that happens to
// match nothing -- which would be indistinguishable from a blob whose tags
// simply differ, the FilterExpression trap on a condition.
func TestAMalformedTagsPredicateIsRefused(t *testing.T) {
	for _, tc := range []struct{ name, expr, says string }{
		{"empty", ``, "empty"},
		{"a bare word on its own", `Status`, "operator"},
		{"an operator with no right side", `"Status" =`, "value"},
		{"an unclosed single quote", `"Status" = 'In Progress`, "quote"},
		{"an unclosed double quote", `"Status = 'x'`, "quote"},
		{"a value that is not quoted", `"Status" = Done`, "single quotes"},
		{"an unknown operator", `"Status" ~ 'x'`, "operator"},
		{"an unclosed parenthesis", `("Status" = 'x'`, "parenthes"},
		{"a stray closing parenthesis", `"Status" = 'x')`, "parenthes"},
		{"AND with nothing after it", `"Status" = 'x' AND`, "AND"},
		{"AND with nothing before it", `AND "Status" = 'x'`, "AND"},
		{"two operators", `"Status" = = 'x'`, "value"},
		{"trailing rubbish", `"Status" = 'x' nonsense`, "nonsense"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseTagPredicate(tc.expr, tagDialectHeader)
			if err == nil {
				t.Fatalf("%q parsed", tc.expr)
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("the refusal does not say %q: %v", tc.says, err)
			}
		})
	}
}

// "A TagsPredicate might include at most 10 logical operations." Counted
// as the AND and OR operators themselves, which is what "logical
// operations" reads as -- eleven comparisons joined by ten ANDs is ten.
func TestTheTenLogicalOperationLimit(t *testing.T) {
	term := func(n int) string { return `"a" = 'x'` }
	build := func(ops int) string {
		parts := make([]string, ops+1)
		for i := range parts {
			parts[i] = term(i)
		}
		return strings.Join(parts, " AND ")
	}
	if _, err := parseTagPredicate(build(10), tagDialectHeader); err != nil {
		t.Errorf("ten logical operations was refused: %v", err)
	}
	_, err := parseTagPredicate(build(11), tagDialectHeader)
	if err == nil {
		t.Fatal("eleven logical operations parsed")
	}
	if !strings.Contains(err.Error(), "10") {
		t.Errorf("the refusal does not name the limit: %v", err)
	}
}

// The FILTER dialect refuses the two operators Microsoft says it does not
// have, BY NAME. Accepting them would make an expression that works
// against Nimbus fail against real Azure -- the one direction this
// emulator must not fail in.
func TestTheFilterDialectRefusesWhatItDoesNotHave(t *testing.T) {
	for _, tc := range []struct{ name, expr, says string }{
		{"not equal", `"Status" <> 'Done'`, "<>"},
		{"logical or", `"Status" = 'x' OR "Status" = 'y'`, "OR"},
		{"lowercase or", `"Status" = 'x' or "Status" = 'y'`, "OR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseTagPredicate(tc.expr, tagDialectFilter)
			if err == nil {
				t.Fatalf("%q parsed in the filter dialect", tc.expr)
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("the refusal does not name the operator: %v", err)
			}
			if !strings.Contains(err.Error(), "Find Blobs by Tags") {
				t.Errorf("the refusal does not say which surface refuses it: %v", err)
			}
			// The HEADER dialect takes the same expression.
			if _, err := parseTagPredicate(tc.expr, tagDialectHeader); err != nil {
				t.Errorf("the header dialect refused it too: %v", err)
			}
		})
	}
}

// `@container` scopes a filter to one container, and it exists in the
// filter dialect ONLY -- it is not on the conditional-headers page at all.
// Microsoft: "The @ character is only allowed for filtering on a specific
// container name (for example, `@container = 'ContainerName'`)."
func TestTheContainerKeyword(t *testing.T) {
	tags := map[string]string{"Status": "x"}
	p, err := parseTagPredicate(`@container = 'c1' AND "Status" = 'x'`, tagDialectFilter)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !p.matches(tags, "c1") {
		t.Error("the blob in c1 does not match")
	}
	if p.matches(tags, "c2") {
		t.Error("a blob in c2 matches a predicate scoped to c1")
	}
	// Alone, with no tag condition at all.
	p, err = parseTagPredicate(`@container = 'c1'`, tagDialectFilter)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !p.matches(nil, "c1") || p.matches(nil, "c2") {
		t.Error("@container alone does not scope")
	}
	// Not in the header dialect, where there is no container to mean.
	if _, err := parseTagPredicate(`@container = 'c1'`, tagDialectHeader); err == nil {
		t.Error("@container parsed in the header dialect")
	}
	// Only `@container`, not any other @word.
	if _, err := parseTagPredicate(`@other = 'c1'`, tagDialectFilter); err == nil {
		t.Error("@other parsed")
	}
}

// "Same sided range operations on the same key are invalid (for example,
// `"Rank" > '10' AND "Rank" >= '15'`)" -- Microsoft's own example, on the
// find-blobs page, and the ONE invalidity it names beyond a syntax error.
// Filter only: the conditional-headers page says nothing of the kind.
func TestSameSidedRangeOnOneKeyIsRefusedInTheFilter(t *testing.T) {
	for _, tc := range []struct {
		name, expr string
		ok         bool
	}{
		{"Microsoft's own example", `"Rank" > '10' AND "Rank" >= '15'`, false},
		{"two lower bounds", `"Rank" >= '10' AND "Rank" > '15'`, false},
		{"two upper bounds", `"Rank" < '10' AND "Rank" <= '15'`, false},
		{"opposite sides are a range and are fine", `"Rank" >= '010' AND "Rank" < '100'`, true},
		{"the same side on DIFFERENT keys is fine", `"a" > '1' AND "b" > '2'`, true},
		{"equality twice is not a range", `"Rank" = '10' AND "Rank" = '15'`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseTagPredicate(tc.expr, tagDialectFilter)
			if tc.ok {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("parsed")
			}
			if !strings.Contains(err.Error(), "Rank") && !strings.Contains(err.Error(), "same") {
				t.Errorf("the refusal names neither the key nor the fault: %v", err)
			}
			// The HEADER dialect accepts it: Microsoft states this only
			// for the filter, and refusing it there would refuse
			// something the conditional-headers page permits.
			if _, err := parseTagPredicate(tc.expr, tagDialectHeader); err != nil {
				t.Errorf("the header dialect refused it: %v", err)
			}
		})
	}
}

// errorCodeOf reads the error code out of a response, from the header for
// a HEAD and from the body for everything else: net/http suppresses a HEAD
// body (which is why headlessWriter exists), so x-ms-error-code is the only
// place a HEAD's reason can be read.
func errorCodeOf(rec *httptest.ResponseRecorder) string {
	if c := rec.Header().Get("x-ms-error-code"); c != "" {
		return c
	}
	var doc struct {
		Code string `xml:"Code"`
	}
	_ = xml.Unmarshal(rec.Body.Bytes(), &doc)
	return doc.Code
}

// refusalNames reports whether a refusal mentions s, in the body or -- for
// a HEAD, which has none -- in x-ms-error-code.
func refusalNames(rec *httptest.ResponseRecorder, s string) bool {
	return strings.Contains(rec.Body.String(), s) ||
		strings.Contains(rec.Header().Get("x-ms-error-code"), s)
}
