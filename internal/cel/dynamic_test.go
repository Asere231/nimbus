package cel

import (
	"reflect"
	"testing"
)

func TestDynamicExpressions(t *testing.T) {
	vars := map[string]any{
		"assertion": map[string]any{
			"sub": "repo:octo/web:ref:main", "email": "Ann@Example.com", "admin": true, "n": int64(9007199254740993), "f": 1.5, "nothing": nil,
			"groups": []any{"dev", "ops"}, "https://x/y": "z", "act": map[string]any{"iss": "i"}, "act2": map[string]any{"iss": "j"}, "mixed": []any{"a", int64(1)},
			"arn": "arn:aws:sts::1:assumed-role/web/me", "department": []any{"a", "b"},
		},
		"attribute": map[string]any{"repo": "octo/web"},
	}
	for source, want := range map[string]any{
		`assertion.sub`: "repo:octo/web:ref:main", `assertion["https://x/y"]`: "z", `assertion['groups'][1]`: "ops", `"x::" + assertion.sub.extract("repo:{r}:")`: "x::octo/web",
		`assertion.arn.contains('assumed-role') ? assertion.arn.extract('{a}assumed-role/') + 'assumed-role/' + assertion.arn.extract('assumed-role/{r}/') : assertion.arn`: "arn:aws:sts::1:assumed-role/web",
		`!assertion.admin ? "a" : assertion.admin ? "b" : "c"`: "b", `assertion.email.split("@")[0]`: "Ann", `assertion.department.join(".")`: "a.b", `assertion.department.join()`: "ab",
		`'dev' in assertion.groups`: true, `'x' in assertion.groups`: false, `'sub' in assertion`: true, `"n" in ["m"]`: false,
		`has(assertion.act) && assertion.act.iss == 'i'`: true, `has(assertion.none)`: false, `has(assertion.act.none)`: false,
		`assertion.admin==true`: true, `assertion.admin == 'true'`: false, `assertion.nothing == null`: true, `assertion.n == 9007199254740992`: false, `assertion.f > 1`: true, `assertion.f == 1.5`: nil,
		`assertion.n - 1 == 9007199254740992`: true, `-1 < 0`: true, `1 <= 1 && 1 >= 1 && !(1 > 1)`: true, `"a" < "b"`: true, `"b" >= "c"`: false,
		`assertion.none == "a" || true`: true, `false && assertion.none == "a"`: false, `true || assertion.none == "a"`: true,
		`assertion.groups.exists(g, g == "ops")`: true, `assertion.groups.exists(g, g == "x")`: false, `assertion.groups.all(g, g.size() == 3)`: true, `assertion.groups.all(g, g == "ops")`: false,
		`assertion.groups.filter(g, g.startsWith("o"))`: []any{"ops"}, `assertion.groups.map(g, "g/" + g)`: []any{"g/dev", "g/ops"}, `assertion.mixed.exists(g, g.size() == 1)`: true,
		`assertion.email.lowerAscii()`: "ann@example.com", `assertion.email.upperAscii()`: "ANN@EXAMPLE.COM", `assertion.email.matches("^A.*com$")`: true, `assertion.email.endsWith("x")`: false,
		`" a ".trim()`: "a", `"a-b-c".replace("-", ".")`: "a.b.c", `size(assertion.groups) + size("é") + size(assertion.act)`: int64(4), `string(assertion.n)`: "9007199254740993", `string(true)`: "true", `int("7") + int(assertion.f)`: int64(8),
		`["a"] + ["b"] == ["a", "b"]`: true, `["a"] == ["b"]`: false, `["a"] == ["a", "b"]`: false, `assertion.act == attribute`: false, `assertion.act == assertion.act2`: false, `assertion.n == 9007199254740993.0`: nil, `assertion.f == assertion.f`: true, `assertion.n == assertion.f`: false, `["a"] == "a"`: false, `"a" == ["a"]`: false, `assertion.act == assertion.act`: true, `assertion.act == assertion`: false, `attribute.repo`: "octo/web",
	} {
		if want == nil {
			continue
		}
		e, err := ParseDynamic(source, "assertion", "attribute")
		if err != nil {
			t.Errorf("%s: %v", source, err)
			continue
		}
		if got, err := e.Eval(vars); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %#v, %v", source, got, err)
		}
	}
	// What has no answer says so.
	for _, source := range []string{
		`assertion.none`, `assertion.groups[2]`, `assertion.groups[-1]`, `assertion.groups["a"]`, `assertion.sub.x`, `assertion.sub && true`, `!assertion.sub`, `assertion.sub ? 1 : 2`, `"a" - "b"`, `"a" + 1`, `"a" < 1`, `-"a"`,
		`"a" in "abc"`, `size(1)`, `string(assertion.groups)`, `int("x")`, `assertion.groups.startsWith("a")`, `assertion.sub.startsWith(1)`, `assertion.sub.join(",")`, `assertion.mixed.join(",")`, `assertion.sub.exists(x, true)`,
		`assertion.sub.matches("(")`, `assertion.sub.extract("x")`, `assertion.mixed.all(g, g.size() == 1)`, `assertion.mixed.filter(g, g)`, `assertion.mixed.map(g, g.size())`, `has(assertion.sub.x)`, `assertion.none == 1 && true`, `attribute.none.size()`, `google.subject`,
	} {
		e, err := ParseDynamic(source, "assertion", "attribute", "google")
		if err != nil {
			t.Errorf("%s: %v", source, err)
			continue
		}
		if got, err := e.Eval(vars); err == nil {
			t.Errorf("%s answers %#v", source, got)
		}
	}
	for _, source := range []string{
		``, `other.sub`, `assertion.`, `assertion.sub.foo()`, `assertion.sub.split()`, `assertion.sub ==`, `foo(1)`, `has()`, `size(1, 2)`, `assertion.sub "x"`, `[1`, `(1`, `1 ? 2`, `1 ? 2 : `, `assertion["a"`, `assertion.groups.exists(1, true)`,
		`assertion.groups.exists(g)`, `assertion.groups.exists(g, g) && g`, `99999999999999999999`, `'a`, `a = b`, `{"a": 1}`, `!`, `-`,
	} {
		if _, err := ParseDynamic(source, "assertion"); err == nil {
			t.Errorf("%q was read", source)
		}
	}
	deep := ""
	for i := 0; i < 200; i++ {
		deep += "("
	}
	if _, err := ParseDynamic(deep + "1"); err == nil {
		t.Error("200 parentheses were read")
	}
}
