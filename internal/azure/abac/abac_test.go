package abac

import (
	"strings"
	"testing"
	"time"
)

const (
	readAction = "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read"
	container  = "@Resource[Microsoft.Storage/storageAccounts/blobServices/containers:name]"
	tagProject = "@Resource[Microsoft.Storage/storageAccounts/blobServices/containers/blobs/tags:Project<$key_case_sensitive$>]"
	newKeys    = "@Request[Microsoft.Storage/storageAccounts/blobServices/containers/blobs/tags&$keys$&]"
	snapshotID = "@Request[Microsoft.Storage/storageAccounts/blobServices/containers/blobs:snapshot]"
	versionID  = "@Request[Microsoft.Storage/storageAccounts/blobServices/containers/blobs:versionId]"
	current    = "@Resource[Microsoft.Storage/storageAccounts/blobServices/containers/blobs:isCurrentVersion]"
	include    = "@Request[Microsoft.Storage/storageAccounts/blobServices/containers/blobs:include]"
	roleID     = "@Request[Microsoft.Authorization/roleAssignments:RoleDefinitionId]"
)

// facts answers from a map of what a condition writes to its values. One left
// out is missing.
func facts(values map[string][]string) Facts {
	return Facts{
		Action: readAction, Now: time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC),
		Attr: func(a Attribute) Value {
			if v, ok := values[a.String()]; ok {
				return Value{Values: v}
			}
			return Value{Missing: a.String() + " is not there"}
		},
	}
}

func eval(t *testing.T, text string, f Facts) Outcome {
	t.Helper()
	c, err := Parse(text)
	if err != nil {
		t.Fatalf("%s\n  does not parse: %v", text, err)
	}
	return c.Evaluate(f)
}

// Each comparison Microsoft's format page works out, with its own answer, and
// each operator either side of its edge.
func TestTheOperators(t *testing.T) {
	f := facts(map[string][]string{container: {"abcd"}, current: {"true"}, versionID: {"2022-06-01T00:00:00.0000000Z"},
		roleID: {"5E467623-bb1f-42f4-a55d-6e525e11384b"}})
	for text, want := range map[string]bool{
		// From the page.
		container + " StringLike 'a*c?'":                                         true,
		container + " StringLike 'A*C?'":                                         false,
		container + " StringLike 'a*c'":                                          false,
		"{'red', 'blue'} ForAnyOfAnyValues:StringEquals {'blue', 'green'}":       true,
		"{'red', 'blue'} ForAnyOfAnyValues:StringEquals {'orange', 'green'}":     false,
		"{'red', 'blue'} ForAllOfAnyValues:StringEquals {'orange','red','blue'}": true,
		"{'red', 'blue'} ForAllOfAnyValues:StringEquals {'red', 'green'}":        false,
		"{10, 20} ForAnyOfAllValues:NumericLessThan {15, 18}":                    true,
		"{10, 20} ForAllOfAllValues:NumericLessThan {5, 15, 18}":                 false,
		"{10, 20} ForAllOfAllValues:NumericLessThan {25, 30}":                    true,
		"{10, 20} ForAllOfAllValues:NumericLessThan {15, 25, 30}":                false,
		"ActionMatches{'Microsoft.Storage/*'}":                                   true,
		"ActionMatches{'microsoft.storage/storageaccounts/*/blobs/READ'}":        true,
		"ActionMatches{'Microsoft.Storage/*/write'}":                             false,
		// The other operators.
		container + " StringEquals 'ABCD'":                                    false,
		container + " StringEqualsIgnoreCase 'ABCD'":                          true,
		container + " StringNotEquals 'ABCD'":                                 true,
		container + " StringNotEqualsIgnoreCase 'ABCD'":                       false,
		container + " StringStartsWith 'ab'":                                  true,
		container + " StringStartsWith 'AB'":                                  false,
		container + " StringStartsWithIgnoreCase 'AB'":                        true,
		container + " StringNotStartsWith 'ab'":                               false,
		container + " StringNotStartsWithIgnoreCase 'xb'":                     true,
		container + " StringNotLike 'a*'":                                     false,
		container + " StringLikeIgnoreCase 'A??D'":                            true,
		container + " StringNotLikeIgnoreCase 'A*'":                           false,
		current + " BoolEquals true":                                          true,
		current + " BoolNotEquals true":                                       false,
		"10 NumericEquals 10":                                                 true,
		"9 NumericGreaterThan 10":                                             false, // not as text
		"9 NumericLessThan 10":                                                true,
		"10 NumericGreaterThanEquals 10":                                      true,
		"-3 NumericLessThanEquals 2":                                          true,
		"3 NumericNotEquals 3":                                                false,
		versionID + " DateTimeEquals '2022-06-01T00:00:00.0Z'":                true,
		versionID + " DateTimeNotEquals '2022-06-01T00:00:00.000Z'":           false,
		versionID + " DateTimeLessThan '2022-06-01T00:00:00.0000001Z'":        true,
		versionID + " DateTimeLessThanEquals '2022-06-01T00:00:00.0Z'":        true,
		versionID + " DateTimeGreaterThan '2022-06-01T00:00:00.0Z'":           false,
		versionID + " DateTimeGreaterThanEquals '2022-06-01T00:00:00.0Z'":     true,
		"@Environment[UtcNow] DateTimeGreaterThan '2023-05-01T13:00:00.000Z'": true,
		"@Environment[UtcNow] DateTimeLessThan '2023-05-01T13:00:00.0Z'":      false,
		roleID + " GuidEquals 5e467623-BB1F-42f4-a55d-6e525e11384b":           true,
		roleID + " GuidNotEquals '5e467623-bb1f-42f4-a55d-6e525e11384b'":      false,
		roleID + " ForAnyOfAnyValues:GuidEquals {a795c7a0-d4a2-40c1-ae25-d81f01202912, 5e467623-bb1f-42f4-a55d-6e525e11384b}":    true,
		roleID + " ForAnyOfAllValues:GuidNotEquals {a795c7a0-d4a2-40c1-ae25-d81f01202912, 5e467623-bb1f-42f4-a55d-6e525e11384b}": false,
		"@Environment[isPrivateLink] BoolEquals true": false,
	} {
		if got := eval(t, text, f); got.Met != want || got.Unevaluated {
			t.Errorf("%s\n  is %+v, want %v", text, got, want)
		}
	}
}

func TestLikeAndItsEscapes(t *testing.T) {
	for _, c := range []struct {
		s, pattern string
		want       bool
	}{
		{"readonly/a.txt", "readonly/*", true}, {"readonly/", "readonly/*", true}, {"readonly", "readonly/*", false},
		{"a*b", `a\*b`, true}, {"axb", `a\*b`, false}, {"a?b", `a\?b`, true}, {"axb", `a\?b`, false},
		{`a\b`, `a\b`, true}, {"xaxbxc", "*a*b*c", true}, {"é", "?", true}, {"", "*", true}, {"", "?", false},
	} {
		if got := like(c.s, c.pattern); got != c.want {
			t.Errorf("like(%q, %q) = %v", c.s, c.pattern, got)
		}
	}
}

func TestLogic(t *testing.T) {
	const T, F = "1 NumericEquals 1", "1 NumericEquals 2"
	for text, want := range map[string]bool{
		T + " AND " + T: true, T + " AND " + F: false, F + " OR " + T: true, F + " || " + F: false, T + " && " + T: true,
		"NOT " + F: true, "!(" + T + ")": false, "! !(" + T + ")": true, F + " OR NOT " + F: true,
		"(" + F + " AND " + F + ") OR " + T:                     true,
		F + " AND (" + F + " OR " + T + ")":                     false,
		"(\r\n\t(" + T + "\n)\n)":                               true,
		"!(" + T + " AND NOT SubOperationMatches{'Blob.List'})": false,
	} {
		if got := eval(t, text, facts(nil)); got.Met != want {
			t.Errorf("%s is %v, want %v", text, got.Met, want)
		}
	}
	f := facts(nil)
	f.SubOperations = []string{"Blob.List"}
	if !eval(t, "SubOperationMatches{'blob.list'}", f).Met || eval(t, "SubOperationMatches{'Blob.Write.WithTagHeaders'}", f).Met {
		t.Error("a suboperation is not matched by its name")
	}
}

// A blob without the tag must not pass because of how the question is put.
func TestSomethingMissingIsNeitherTrueNorFalse(t *testing.T) {
	f := facts(nil)
	for _, text := range []string{
		tagProject + " StringEquals 'Cascade'", tagProject + " StringNotEquals 'Cascade'",
		"NOT " + tagProject + " StringEquals 'Cascade'", "!(!(" + tagProject + " StringEquals 'Cascade'))",
		tagProject + " ForAllOfAnyValues:StringEquals {'Cascade'}",
		"1 NumericEquals 1 AND " + tagProject + " StringNotEquals 'x'",
	} {
		got := eval(t, text, f)
		if got.Met || got.Unevaluated || !strings.Contains(got.Why, "tags:Project") {
			t.Errorf("%s\n  is %+v, want refused, naming the tag", text, got)
		}
	}
	for text, want := range map[string]bool{
		// Microsoft's own: this version, or the current one.
		versionID + " DateTimeEquals '2022-06-01T23:38:32.8883645Z' OR NOT Exists " + versionID: true,
		"Exists " + snapshotID:                      false,
		"NOT Exists " + snapshotID:                  true,
		"1 NumericEquals 1 OR Exists " + snapshotID: true,
	} {
		if got := eval(t, text, f); got.Met != want {
			t.Errorf("%s is %+v, want %v", text, got, want)
		}
	}
}

// A list may hold nothing, and that is an answer: a listing that includes no
// metadata satisfies "no metadata".
func TestAnEmptyListIsAnAnswer(t *testing.T) {
	f := facts(map[string][]string{include: {}, newKeys: {}})
	for text, want := range map[string]bool{
		include + " ForAllOfAllValues:StringNotEquals {'metadata'}":                     true,
		include + " ForAllOfAnyValues:StringEqualsIgnoreCase {'metadata', 'snapshots'}": true,
		newKeys + " ForAnyOfAnyValues:StringEquals {'Project'}":                         false,
		newKeys + " ForAllOfAnyValues:StringEquals {'Project'}":                         true,
		"Exists " + newKeys: false,
	} {
		if got := eval(t, text, f); got.Met != want {
			t.Errorf("%s is %+v, want %v", text, got, want)
		}
	}
	f = facts(map[string][]string{include: {"Metadata", "tags"}})
	if eval(t, include+" ForAllOfAnyValues:StringEqualsIgnoreCase {'metadata', 'snapshots'}", f).Met {
		t.Error("a listing that includes tags passed a condition that names two others")
	}
}

// What Nimbus cannot know is refused by name, and only when it matters.
func TestWhatNimbusCannotKnowIsSaidByName(t *testing.T) {
	f := facts(map[string][]string{container: {"docs"}})
	for name, text := range map[string]string{
		"CustomSecurityAttributes": "@Principal[Microsoft.Directory/CustomSecurityAttributes/Id:Engineering_Project] StringEquals " + container,
		"virtualNetworks/subnets":  "@Environment[Microsoft.Network/virtualNetworks/subnets] StringEqualsIgnoreCase '/subscriptions/x'",
		"privateEndpoints":         "NOT (@Environment[Microsoft.Network/privateEndpoints] StringEquals 'x')",
		"encryptionScopes":         "@Resource[Microsoft.Storage/storageAccounts/encryptionScopes:name] ForAnyOfAnyValues:StringEquals {'a'}",
	} {
		got := eval(t, text, f)
		if got.Met || !got.Unevaluated || !strings.Contains(got.Why, name) {
			t.Errorf("%s: %+v", name, got)
		}
		if !eval(t, "("+text+") OR "+container+" StringEquals 'docs'", f).Met {
			t.Errorf("%s: it refused a condition the container alone satisfies", name)
		}
		if got := eval(t, "("+text+") AND "+container+" StringEquals 'other'", f); got.Met || got.Unevaluated {
			t.Errorf("%s: %+v, and the container alone settles it", name, got)
		}
	}
	// It is reported ahead of something merely missing.
	if got := eval(t, tagProject+" StringEquals 'x' OR @Environment[Microsoft.Network/privateEndpoints] StringEquals 'x'", f); !got.Unevaluated {
		t.Errorf("%+v", got)
	}
}

// The reason is the comparison that failed, not that the action matched.
func TestTheReasonIsTheComparison(t *testing.T) {
	got := eval(t, "((!(ActionMatches{'"+readAction+"'})) OR ("+container+" StringEquals 'docs'))",
		facts(map[string][]string{container: {"else"}}))
	if want := container + " StringEquals 'docs'"; got.Why != want {
		t.Errorf("why = %s, want %s", got.Why, want)
	}
	if strings.Contains(got.Why, "else") {
		t.Error("the reason gives away the value, which the caller may not be allowed to read")
	}
}

func TestWhatIsRefused(t *testing.T) {
	for want, texts := range map[string][]string{
		"ambiguous": {"1 NumericEquals 1 AND 1 NumericEquals 1 OR 1 NumericEquals 1",
			"1 NumericEquals 1 || 1 NumericEquals 1 && 1 NumericEquals 1"},
		"is not valid": {
			"@Resource[Microsoft.Storage/storageAccounts/blobServices/containers/blobs/tags:Project<$>] StringEquals 'x'",
			"@Resource[Microsoft.Storage/storageAccounts/blobServices/containers/blobs/tags:Project] StringEquals 'x'",
			"@Resource[Microsoft.Storage/storageAccounts:colour] StringEquals 'x'",
			"@Resource[Microsoft.Storage/storageAccounts/blobServices/containers/blobs:prefix] StringEquals 'x'",
			"@Resource[Microsoft.Storage/storageAccounts/blobServices/containers/metadata:] StringEquals 'x'"},
		"is not where":  {"@Subject[x] StringEquals 'x'"},
		"use a ForAny":  {container + " StringEquals {'a', 'b'}", newKeys + " StringEquals 'a'"},
		"compares sets": {container + " ForAnyOfAnyValues:StringEquals 'a'"},
		"does not compare": {container + " BoolEquals true", container + " StringEquals 5", current + " StringEquals 'true'",
			versionID + " DateTimeEquals '2022-06-01'", versionID + " DateTimeEquals '2022-06-01T00:00:00Z'", roleID + " GuidEquals 'Owner'"},
		"UtcNow takes":        {"@Environment[UtcNow] DateTimeEquals '2022-06-01T00:00:00.0Z'"},
		"comparison operator": {container, container + " Equals 'a'", container + " ForAnyOfAnyValues:BoolEquals {true}", container + " ForAnyOfAnyValues:StringStartsWith {'a'}"},
		"closing quote":       {container + " StringEquals 'a"},
		"of one kind":         {"{1, 'a'} ForAnyOfAnyValues:NumericEquals {1}"},
		"a set is written":    {container + " ForAnyOfAnyValues:StringEquals {'a' 'b'}"},
		"quoted pattern":      {"ActionMatches{x}", "ActionMatches{''}"},
		"was not expected":    {"1 NumericEquals 1)", "1 NumericEquals 1 1"},
		"was expected":        {"", "(", "()", "(1 NumericEquals 1", "AND", "{} ForAnyOfAnyValues:NumericEquals {1}", "1.5 NumericEquals 1"},
		"not part of":         {"1 NumericEquals 1 ; drop", "‘a’ StringEquals 'a'"},
		"an attribute is":     {"@Resource StringEquals 'a'"},
		"Exists takes":        {"Exists 'a'"},
		"deep":                {strings.Repeat("(", 5000) + "1 NumericEquals 1", strings.Repeat("!", 5000) + "x"},
		"longer":              {strings.Repeat(" ", 70000)},
	} {
		for _, text := range texts {
			if _, err := Parse(text); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%.80q: %v, want %q", text, err, want)
			}
		}
	}
}

// A question with no request behind it cannot say which suboperation.
func TestAPartialQuestionDoesNotGuess(t *testing.T) {
	f := facts(nil)
	f.Partial = true
	got := eval(t, "!(ActionMatches{'"+readAction+"'} AND NOT SubOperationMatches{'Blob.List'})", f)
	if got.Met || !got.Unevaluated || !strings.Contains(got.Why, "depends on the request") {
		t.Errorf("%+v", got)
	}
}
