package sqlfilter

import (
	"strings"
	"testing"
	"time"
)

func lookup(name string) (any, bool) {
	v, ok := map[string]any{"color": "red", "size": int64(7), "price": 2.5, "ok": true, "big": int64(9007199254740993), "sys.Label": "a_b",
		"attributes.sensors": []string{"motion", "heat"}, "attributes.floor": int64(3), "authenticationName": "client1", "my prop": "x", "Label": "the sender's own"}[name]
	return v, ok
}

func TestServiceBusFilters(t *testing.T) {
	for q, want := range map[string]bool{
		"1=1": true, "1 = 0": false, "color = 'red'": true, "color='red' AND size > 7": false, "size >= 7 and price < 3": true,
		"color = 'blue' OR color = 'red' AND size = 8": false, "color = 'red' OR size = 8 AND size = 9": true, "(color = 'red' OR size = 8) AND size = 9": false,
		"missing = 'x'": false, "NOT missing = 'x'": false, "missing IS NULL": true, "color IS NULL": false, "color IS NOT NULL": true, "EXISTS(color)": true, "NOT EXISTS(missing)": true,
		"color IN ('blue', 'red')": true, "color NOT IN ('blue')": true, "missing NOT IN ('blue')": false, "color LIKE 'r%'": true, "color LIKE '_ed'": true, "color LIKE '_e'": false,
		"color NOT LIKE '%z%'": true, "sys.Label LIKE 'a\\_b' ESCAPE '\\'": true, "color LIKE 'r\\_d' ESCAPE '\\'": false, "ok": true, "NOT ok": false, "ok = FALSE": false, "TRUE": true,
		"big = 9007199254740992": false, "size = 7.0": true, "color = 7": false, "color <> 'blue'": true, "[my prop] = 'x'": true, "sys.[Label] = 'a_b'": true, "size > -1": true,
		"color = 'blue' OR missing = 1 OR ok": true,
	} {
		f, err := Parse(ServiceBus, q)
		if err != nil {
			t.Errorf("%s: %v", q, err)
		} else if f.Match(lookup) != want {
			t.Errorf("%s = %v", q, !want)
		}
	}
	for _, q := range []string{"", "color", "color =", "(color = 'a'", "color = 'a", "size + 1 = 2", "@p = 1", "newid() = 1", "color IN ['a']", "color IN (size)", "color = 'a' size", "color IS 1", "size NOT = 1", "color LIKE 3", "1 2", "'a'"} {
		if q == "color" {
			continue // a boolean property may stand alone
		}
		if _, err := Parse(ServiceBus, q); err == nil {
			t.Errorf("%q was read", q)
		}
	}
}

func TestClientGroupQueries(t *testing.T) {
	for q, want := range map[string]bool{
		`(attributes.sensors = "motion" or attributes.sensors = "humidity") or attributes.type = "home"`: true,
		`attributes.sensors IN ["humidity", "heat"] and attributes.floor <= 5`:                           true,
		`authenticationName IN ['client1', 'client2']`:                                                   true,
		`attributes.sensors <> 'motion'`:                                                                 false, `attributes.sensors != 'cold'`: true, `'heat' = attributes.sensors`: true, `attributes.none = 'a'`: false, `attributes.floor > 3`: false,
	} {
		f, err := Parse(ClientGroup, q)
		if err != nil {
			t.Errorf("%s: %v", q, err)
		} else if f.Match(lookup) != want {
			t.Errorf("%s = %v", q, !want)
		}
	}
	for _, q := range []string{"not attributes.a = 1", "attributes.a LIKE 'x'", "attributes.a IS NULL", "attributes.a IN ('a')", "attributes.a"} {
		if _, err := Parse(ClientGroup, q); err == nil {
			t.Errorf("%q was read", q)
		}
	}
}

// A pattern of several wildcards takes time in proportion to the text, and not
// to every way of dividing it.
func TestLikeWithManyWildcards(t *testing.T) {
	text := strings.Repeat("a", 5000)
	match := func(q string) bool {
		f, err := Parse(ServiceBus, q)
		if err != nil {
			t.Fatal(err)
		}
		return f.Match(func(string) (any, bool) { return text, true })
	}
	done := make(chan bool, 1)
	go func() { done <- match("x LIKE '" + strings.Repeat("%a", 12) + "%b'") }()
	select {
	case yes := <-done:
		if yes {
			t.Error("matched")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a rule holds up its message")
	}
	for q, want := range map[string]bool{"x LIKE '%a%a%'": true, "x LIKE '%'": true, "x LIKE ''": false} {
		if match(q) != want {
			t.Errorf("%s = %v", q, !want)
		}
	}
	for _, c := range []struct {
		text, pattern string
		want          bool
	}{{"abcabd", "%ab_", true}, {"abcabd", "ab%bd", true}, {"abab", "%ab", true}, {"aab", "a%b", true}, {"100%", "100!%", true}, {"100x", "100!%", false}, {"a%b", "%!%b", true}, {"", "%", true}, {"", "_", false}, {"ñandú", "_and_", true}, {"abc", "abc%d", false}} {
		text = c.text
		if got := match("x LIKE '" + c.pattern + "' ESCAPE '!'"); got != c.want {
			t.Errorf("%q LIKE %q = %v", c.text, c.pattern, got)
		}
	}
}

func TestTheNamesAConditionUses(t *testing.T) {
	f, err := Parse(ServiceBus, "sys.Label = 'x' AND (sys.[To] LIKE 'a%' OR EXISTS(n)) AND [my prop] IN (1) AND ok")
	if err != nil || strings.Join(f.Names, ",") != "sys.Label,sys.To,n,my prop,ok" {
		t.Errorf("%v %v", f.Names, err)
	}
}
