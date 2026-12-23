package sqlfilter

import "testing"

func lookup(name string) (any, bool) {
	v, ok := map[string]any{"color": "red", "size": int64(7), "price": 2.5, "ok": true, "big": int64(9007199254740993), "sys.Label": "a_b",
		"attributes.sensors": []string{"motion", "heat"}, "attributes.floor": int64(3), "authenticationName": "client1", "my prop": "x", "Label": "a_b"}[name]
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
