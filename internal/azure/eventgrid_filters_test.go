package azure

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustFilters(t *testing.T, raw string) []advFilter {
	t.Helper()
	var a []any
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatal(err)
	}
	f, err := parseAdvancedFilters(a)
	if err != nil {
		t.Fatalf("parse %s: %v", raw, err)
	}
	return f
}

// Every operator, against Microsoft's own semantics, one event.
func TestEveryAdvancedFilterOperator(t *testing.T) {
	ev := []byte(`{"id":"1","eventType":"Contoso.Items.ItemReceived","subject":"/a/b",
		"data":{"n":5,"s":"Azure Data Factory","b":true,"nil":null,"arr":[1,7],"sarr":["red","Blue"],"inner":{"Deep":"x"}}}`)
	cases := []struct {
		filter string
		want   bool
	}{
		{`{"operatorType":"NumberIn","key":"data.n","values":[1,5]}`, true},
		{`{"operatorType":"NumberIn","key":"data.n","values":[1,2]}`, false},
		{`{"operatorType":"NumberNotIn","key":"data.n","values":[41,0]}`, true},
		{`{"operatorType":"NumberNotIn","key":"data.n","values":[5]}`, false},
		{`{"operatorType":"NumberLessThan","key":"data.n","value":6}`, true},
		{`{"operatorType":"NumberLessThan","key":"data.n","value":5}`, false},
		{`{"operatorType":"NumberGreaterThan","key":"data.n","value":4}`, true},
		{`{"operatorType":"NumberGreaterThan","key":"data.n","value":5}`, false},
		{`{"operatorType":"NumberLessThanOrEquals","key":"data.n","value":5}`, true},
		{`{"operatorType":"NumberLessThanOrEquals","key":"data.n","value":4}`, false},
		{`{"operatorType":"NumberGreaterThanOrEquals","key":"data.n","value":5}`, true},
		{`{"operatorType":"NumberGreaterThanOrEquals","key":"data.n","value":6}`, false},
		{`{"operatorType":"NumberInRange","key":"data.n","values":[[0,1],[5,9]]}`, true},
		{`{"operatorType":"NumberInRange","key":"data.n","values":[[6,9]]}`, false},
		{`{"operatorType":"NumberNotInRange","key":"data.n","values":[[6,9]]}`, true},
		{`{"operatorType":"NumberNotInRange","key":"data.n","values":[[5,5]]}`, false},
		{`{"operatorType":"BoolEquals","key":"data.b","value":true}`, true},
		{`{"operatorType":"BoolEquals","key":"data.b","value":false}`, false},
		// Strings ignore case.
		{`{"operatorType":"StringContains","key":"data.s","values":["microsoft","DATA"]}`, true},
		{`{"operatorType":"StringContains","key":"data.s","values":["aws"]}`, false},
		{`{"operatorType":"StringNotContains","key":"data.s","values":["aws"]}`, true},
		{`{"operatorType":"StringNotContains","key":"data.s","values":["factory"]}`, false},
		{`{"operatorType":"StringBeginsWith","key":"data.s","values":["azure"]}`, true},
		{`{"operatorType":"StringBeginsWith","key":"data.s","values":["data"]}`, false},
		{`{"operatorType":"StringNotBeginsWith","key":"data.s","values":["data"]}`, true},
		{`{"operatorType":"StringNotBeginsWith","key":"data.s","values":["AZ"]}`, false},
		{`{"operatorType":"StringEndsWith","key":"data.s","values":["FACTORY"]}`, true},
		{`{"operatorType":"StringEndsWith","key":"data.s","values":["azure"]}`, false},
		{`{"operatorType":"StringNotEndsWith","key":"data.s","values":["azure"]}`, true},
		{`{"operatorType":"StringNotEndsWith","key":"data.s","values":["factory"]}`, false},
		{`{"operatorType":"StringIn","key":"data.s","values":["azure data factory"]}`, true},
		{`{"operatorType":"StringIn","key":"data.s","values":["azure"]}`, false},
		{`{"operatorType":"StringNotIn","key":"data.s","values":["aws","bridge"]}`, true},
		{`{"operatorType":"StringNotIn","key":"data.s","values":["AZURE DATA FACTORY"]}`, false},
		{`{"operatorType":"StringNotIn","key":"data.s","values":["azure"]}`, true}, // a substring is not equal
		{`{"operatorType":"IsNullOrUndefined","key":"data.nil"}`, true},
		{`{"operatorType":"IsNullOrUndefined","key":"data.absent"}`, true},
		{`{"operatorType":"IsNullOrUndefined","key":"data.n"}`, false},
		{`{"operatorType":"IsNotNull","key":"data.n"}`, true},
		{`{"operatorType":"IsNotNull","key":"data.nil"}`, false},
		{`{"operatorType":"IsNotNull","key":"data.absent"}`, false},
		// Microsoft's Event Grid keys differ in case from the fields.
		{`{"operatorType":"StringIn","key":"EventType","values":["contoso.items.itemreceived"]}`, true},
		{`{"operatorType":"StringIn","key":"ID","values":["1"]}`, true},
		{`{"operatorType":"StringIn","key":"data.inner.deep","values":["x"]}`, true},
		// A value of the wrong type is ignored.
		{`{"operatorType":"StringIn","key":"data.n","values":["5"]}`, false},
		{`{"operatorType":"NumberIn","key":"data.s","values":[5]}`, false},
		{`{"operatorType":"StringNotIn","key":"data.n","values":["5"]}`, true},
	}
	for _, c := range cases {
		got := passesAdvancedFilters(mustFilters(t, "["+c.filter+"]"), false, ev)
		if got != c.want {
			t.Errorf("%s = %v, want %v", c.filter, got, c.want)
		}
	}
}

// A missing key: only NumberNotIn and StringNotIn match (Microsoft), and
// NumberNotInRange (Nimbus's reading).
func TestAMissingKeyMatchesOnlyTheNotInOperators(t *testing.T) {
	ev := []byte(`{"data":{}}`)
	match := map[string]bool{"NumberNotIn": true, "StringNotIn": true, "NumberNotInRange": true,
		"IsNullOrUndefined": true}
	for _, spec := range advancedOperators {
		op, shape := spec[0], spec[1]
		f := map[string]any{"operatorType": op, "key": "data.k"}
		switch shape {
		case "num":
			f["value"] = 1.0
		case "bool":
			f["value"] = true
		case "nums":
			f["values"] = []any{1.0}
		case "ranges":
			f["values"] = []any{[]any{0.0, 2.0}}
		case "strs":
			f["values"] = []any{"x"}
		}
		raw, _ := json.Marshal([]any{f})
		if got := passesAdvancedFilters(mustFilters(t, string(raw)), true, ev); got != match[op] {
			t.Errorf("%s on a missing key = %v, want %v", op, got, match[op])
		}
	}
}

// Arrays are looked into only when enableAdvancedFilteringOnArrays is on.
func TestArrayKeysNeedTheFlag(t *testing.T) {
	ev := []byte(`{"data":{"arr":[1,7],"sarr":["red","Blue"]}}`)
	in := mustFilters(t, `[{"operatorType":"NumberIn","key":"data.arr","values":[7]}]`)
	if passesAdvancedFilters(in, false, ev) {
		t.Error("an array key matched with arrays off")
	}
	if !passesAdvancedFilters(in, true, ev) {
		t.Error("an array key did not match with arrays on")
	}
	notIn := mustFilters(t, `[{"operatorType":"StringNotIn","key":"data.sarr","values":["blue"]}]`)
	if passesAdvancedFilters(notIn, true, ev) {
		t.Error("StringNotIn matched an array holding the value")
	}
	gt := mustFilters(t, `[{"operatorType":"NumberGreaterThan","key":"data.arr","value":5}]`)
	if !passesAdvancedFilters(gt, true, ev) {
		t.Error("NumberGreaterThan did not match an element above it")
	}
}

// Several filters AND; one filter's values OR.
func TestFiltersAndAndValuesOr(t *testing.T) {
	ev := []byte(`{"subject":"/providers/Microsoft.Compute/virtualMachines/vm1","data":{}}`)
	or := mustFilters(t, `[{"operatorType":"StringContains","key":"Subject","values":["/providers/microsoft.devtestlab/","/providers/Microsoft.Compute/virtualMachines/"]}]`)
	if !passesAdvancedFilters(or, false, ev) {
		t.Error("one value of two did not match")
	}
	and := mustFilters(t, `[{"operatorType":"StringContains","key":"Subject","values":["/providers/microsoft.devtestlab/"]},
		{"operatorType":"StringContains","key":"Subject","values":["/providers/Microsoft.Compute/virtualMachines/"]}]`)
	if passesAdvancedFilters(and, false, ev) {
		t.Error("two filters passed when one did not")
	}
}

func TestAdvancedFiltersAreCheckedAtCreate(t *testing.T) {
	long := strings.Repeat("x", 513)
	many := "["
	for i := 0; i < 26; i++ {
		if i > 0 {
			many += ","
		}
		many += `{"operatorType":"IsNotNull","key":"data.k"}`
	}
	many += "]"
	vals := `[{"operatorType":"StringIn","key":"k","values":[` + strings.TrimSuffix(strings.Repeat(`"v",`, 26), ",") + `]}]`
	cases := []struct{ raw, want string }{
		{`[{"operatorType":"StringRegex","key":"k","values":["a"]}]`, "StringRegex"},
		{`[{"operatorType":"StringIn","values":["a"]}]`, "no key"},
		{`[{"operatorType":"NumberLessThan","key":"k","value":"5"}]`, "number"},
		{`[{"operatorType":"BoolEquals","key":"k","value":"true"}]`, "true or false"},
		{`[{"operatorType":"NumberIn","key":"k","values":["1"]}]`, "numbers"},
		{`[{"operatorType":"NumberInRange","key":"k","values":[[1]]}]`, "pairs"},
		{`[{"operatorType":"StringIn","key":"k","values":[1]}]`, "strings"},
		{`[{"operatorType":"StringIn","key":"k","values":[]}]`, "at least one"},
		{`[{"operatorType":"StringIn","key":"k","values":["` + long + `"]}]`, "512"},
		{many, "at most 25 advanced filters"},
		{vals, "at most 25 advanced filter values"},
	}
	for _, c := range cases {
		var a []any
		if err := json.Unmarshal([]byte(c.raw), &a); err != nil {
			t.Fatal(err)
		}
		_, err := parseAdvancedFilters(a)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%.60s: err %v, want it to mention %q", c.raw, err, c.want)
		}
	}
	// The operator name is matched without regard to case.
	if _, err := parseAdvancedFilters([]any{map[string]any{"operatorType": "stringin", "key": "k", "values": []any{"a"}}}); err != nil {
		t.Errorf("lower-case operator refused: %v", err)
	}
}

// A subscription with advanced filters delivers only what passes them,
// from a source that already existed (Key Vault).
func TestAdvancedFiltersDecideDeliveryFromASystemSource(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.scoped("af"), map[string]any{
		"destination": queueDest(f.acct, "kv"),
		"filter": map[string]any{"advancedFilters": []any{
			map[string]any{"operatorType": "StringBeginsWith", "key": "data.ObjectName", "values": []any{"keep"}},
		}},
	})
	f.setSecret(t, "keep-me", `{"value":"v"}`)
	f.setSecret(t, "drop-me", `{"value":"v"}`)
	got := subjects(f.messages(t, "kv"))
	if len(got) != 1 || got[0] != "keep-me" {
		t.Errorf("delivered %v, want only keep-me", got)
	}
	_, read := do(t, f.srv, "GET", f.scoped("af"), nil)
	p, _ := read["properties"].(map[string]any)
	filt, _ := p["filter"].(map[string]any)
	if len(asSlice(filt["advancedFilters"])) != 1 {
		t.Errorf("advancedFilters did not round-trip: %v", filt)
	}
}
