package cel

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const object = "projects/_/buckets/acme-orders-aaa/objects/data_lake/orders/order_date=2019-11-03/aef87g87ae0876"

func attrs(name string) (any, bool) {
	v, ok := map[string]any{
		"resource.type": "storage.googleapis.com/Object", "resource.name": object,
		"request.time": time.Date(2026, 1, 4, 23, 5, 6, 7e6, time.UTC), // a Sunday
		"iam.googleapis.com/modifiedGrantsByRole": []string{"roles/a", "roles/b"},
		"refuses": errors.New("not here"), "number": int64(1),
	}[name]
	return v, ok
}

func TestEval(t *testing.T) {
	for src, want := range map[string]string{
		`true`: "true", `false`: "false", `!true`: "false", `!!true`: "true", `(true)`: "true",
		`resource.type == "storage.googleapis.com/Object"`:    "true",
		`resource.type == 'storage.googleapis.com/Bucket'`:    "false",
		`resource.type != "x" && resource.type != "y"`:        "true",
		`resource.name.startsWith("projects/_/buckets/acme")`: "true",
		`resource.name.endsWith("0876")`:                      "true",
		`resource.name.endsWith("0877")`:                      "false",
		// && binds tighter than ||.
		`true || false && false`:   "true",
		`(true || false) && false`: "false",
		`false && false || true`:   "true",
		// What is absent settles nothing, and does not stop what is settled.
		`resource.service == "x"`:                                                                    "absent",
		`resource.service != "x"`:                                                                    "absent",
		`!(resource.service == "x")`:                                                                 "absent",
		`resource.service == "x" || true`:                                                            "true",
		`true || resource.service == "x"`:                                                            "true",
		`resource.service == "x" || false`:                                                           "absent",
		`resource.service == "x" && false`:                                                           "false",
		`false && resource.service == "x"`:                                                           "false",
		`resource.service == "x" && true`:                                                            "absent",
		`request.path.startsWith("/a") || request.host == "h"`:                                       "absent",
		`resource.name.extract("/order_date={date}/") == "2019-11-03"`:                               "true",
		`resource.name.extract("buckets/{name}/") == "acme-orders-aaa"`:                              "true",
		`resource.name.extract("/orders/{empty}order_date") == ""`:                                   "true",
		`resource.name.extract("{start}/objects/data_lake") == "projects/_/buckets/acme-orders-aaa"`: "true",
		`resource.name.extract("orders/{end}") == "order_date=2019-11-03/aef87g87ae0876"`:            "true",
		`resource.name.extract("{all}") == resource.name`:                                            "true",
		`resource.name.extract("/orders/{none}/order_date=") == ""`:                                  "true",
		`resource.name.extract("/orders/order_date=2019-11-03/{id}/data_lake") == ""`:                "true",
		`resource.name.extract("nowhere/{x}") == ""`:                                                 "true",
		`date(resource.name.extract("/order_date={date}/")) < request.time`:                          "true",
		`timestamp(resource.name) < request.time`:                                                    "absent",
		`request.time < timestamp("2027-01-01T00:00:00Z")`:                                           "true",
		`request.time > timestamp("2027-01-01T00:00:00Z")`:                                           "false",
		`request.time >= date("2026-01-04")`:                                                         "true",
		`request.time <= date("2026-01-04") + duration("23h")`:                                       "false",
		`date("2026-01-05") - duration("3600s") <= request.time`:                                     "true",
		`duration("60s") == duration("1m")`:                                                          "true",
		`duration("60s") < duration("1h")`:                                                           "true",
		`request.time.getDate() == 4 && request.time.getDayOfMonth() == 3`:                           "true",
		`request.time.getDayOfWeek() == 0 && request.time.getDayOfYear() == 3`:                       "true",
		`request.time.getFullYear() == 2026 && request.time.getMonth() == 0`:                         "true",
		`request.time.getHours() == 23 && request.time.getMinutes() == 5`:                            "true",
		`request.time.getSeconds() == 6 && request.time.getMilliseconds() == 7`:                      "true",
		`request.time.getDayOfWeek("Europe/Berlin") == 1`:                                            "true",
		`request.time.getHours("+01:00") == 0 && request.time.getHours("-05:30") == 17`:              "true",
		`request.time.getHours("02:00") == 1`:                                                        "true",
		`1 + 2 == 3 && 1 - 2 == -1 && 2 > 1 && 1 <= 1 && 1 >= 1 && 1 < 2 && 1 != 2`:                  "true",
		`2 < 1 || 1 > 2`:                "false",
		`"b" > "a"`:                     "true",
		`true == true && true != false`: "true",
		`"a" in ["b", "a"]`:             "true",
		`"c" in ["b", "a"]`:             "false",
		`"it\'s" == 'it\'s' && "\\" != "\n" && "\t" == "\t"`:                                                         "true",
		`api.getAttribute("iam.googleapis.com/modifiedGrantsByRole", []).hasOnly(["roles/a", "roles/b", "roles/c"])`: "true",
		`api.getAttribute("iam.googleapis.com/modifiedGrantsByRole", []).hasOnly(["roles/a"])`:                       "false",
		`api.getAttribute("refuses", "p") == "p"`:                                                                    "absent",
		`api.getAttribute("iam.googleapis.com/modifiedGrantsByRole", "") == ""`:                                      "absent",
		`api.getAttribute("number", 2) == 1 && api.getAttribute("resource.type", "x") != "x"`:                        "true",
		`api.getAttribute("request.time", request.time) == request.time`:                                             "true",
		`api.getAttribute("no/such", "").startsWith("p")`:                                                            "false",
		`api.getAttribute("no/such", "p").startsWith("p")`:                                                           "true",
	} {
		e, err := Parse(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		got := "false"
		switch ok, err := e.Eval(attrs); {
		case err != nil:
			got = "absent"
		case ok:
			got = "true"
		}
		if got != want || e.Unsupported() != "" {
			t.Errorf("%s is %s, want %s", src, got, want)
		}
	}
}

func TestWhatIsNoCondition(t *testing.T) {
	for src, says := range map[string]string{
		``: "ends too soon", `(((`: "ends too soon", `(true`: `expected ")"`, `true)`: "unexpected", `true true`: "unexpected",
		`resource.name`: "is a string", `resource.owner == "x"`: "resource.owner", `resource == "x"`: `"resource"`, `resource.`: "after",
		`resource.name == 1`: "does not compare", `true < false`: "does not compare", `["a"] == ["a"]`: "does not compare", `1 == 1 == true`: "unexpected",
		`resource.name && true`: "&& takes a bool", `true || "x"`: "|| takes a bool", `!"x"`: "! takes a bool", `-"x" == 1`: "- takes a int",
		`resource.name.contains("x")`: "no function contains", `resource.name.matches("x")`: "no function matches", `resource.name.size == 1`: "size",
		`resource.name.startsWith(1)`: "takes one string", `resource.name.startsWith()`: "takes one string", `resource.name.extract("x")`: "template", `resource.name.extract("{a}{b}")`: "template", `resource.name.extract("{}")`: "template",
		`resource.name.extract("{a b}")`: "template", `resource.name.extract(resource.type) == ""`: "takes one string",
		`request.time < "2026-01-01"`: "does not compare", `request.time < timestamp("soon")`: "not a timestamp", `request.time < date("2026-13-01")`: "not a date",
		`request.time < timestamp(1)`: "takes one string", `duration("long") == duration("1s")`: "not a duration", `duration() == duration("1s")`: "takes one string",
		`request.time.getHours("Mars/Base") == 1`: "not a time zone", `request.time.getHours(1) == 1`: "takes one string", `request.time + 1 == request.time`: "cannot be added",
		`"a" in "abc"`: "in takes a list", `1 in ["a"]`: "in takes a string", `"a" in [1]`: "holds strings", `"a" in ["a"`: `expected "]"`,
		`api.getAttribute("x") == ""`: "a name and a default", `api.getAttribute(resource.name, "") == ""`: "a name and a default", `foo("x")`: "foo", `api.getAttribute("x", []).hasOnly("a")`: "takes one list",
		`"open`: "not closed", `"\q" == "q"`: "escape", `"x\`: "not closed", `a @ b`: "unexpected", `@`: "unexpected", `99999999999999999999 == 1`: "too large", `true.x`: `"x"`, `resource.name.1`: "after the dot",
		strings.Repeat("(", 200) + "true" + strings.Repeat(")", 200): "too deeply",
	} {
		if _, err := Parse(src); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want it to say %s", src, err, says)
		}
	}
}

// What the language has and Nimbus does not is named, and never granted --
// not even by the half of the expression that could be read.
func TestWhatNimbusDoesNotEvaluateIsNamed(t *testing.T) {
	for src, name := range map[string]string{
		`resource.matchTag("a/b", "c")`: "resource.matchTag", `true || resource.hasTagKey("k")`: "resource.hasTagKey",
		`"x" in request.auth.access_levels`: "access_levels", `destination.port == 22 || true`: "destination.port",
		`principal.subject.endsWith("@x.com")`: "principal.subject", `!compute.isForwardingRuleCreationOperation()`: "isForwardingRule",
	} {
		e, err := Parse(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		if ok, err := e.Eval(attrs); ok || err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v %v, want it refused naming %s", src, ok, err, name)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(`resource.name.extract("{a}") == "x" && request.time < timestamp("2026-01-01T00:00:00Z")`)
	f.Fuzz(func(t *testing.T, src string) {
		if e, err := Parse(src); err == nil {
			_, _ = e.Eval(attrs)
		}
	})
}
