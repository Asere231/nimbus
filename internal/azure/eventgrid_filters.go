package azure

import (
	"encoding/json"
	"fmt"
	"strings"
)

// EVENT GRID ADVANCED FILTERS, from event-filtering.md's include (read
// 2026-12-18). A subscription's filter.advancedFilters is a list of
// {operatorType, key, value | values}. Several filters are ANDed; the
// values of one filter are ORed. Eighteen operators:
//
//   - NumberIn, NumberNotIn, NumberLessThan, NumberGreaterThan,
//     NumberLessThanOrEquals, NumberGreaterThanOrEquals, NumberInRange,
//     NumberNotInRange
//   - BoolEquals
//   - StringContains, StringNotContains, StringBeginsWith,
//     StringNotBeginsWith, StringEndsWith, StringNotEndsWith, StringIn,
//     StringNotIn
//   - IsNullOrUndefined, IsNotNull
//
// The single-value operators (the four comparisons and BoolEquals) carry
// `value`, the rest `values`, a range being `[[lo, hi], ...]` -- what both
// az 2.90.0 and azurerm 4.81.0 send, measured. Microsoft's rules, each
// honoured: string comparisons ignore case; a key value whose type is not
// the filter's is ignored; an array key is examined element by element only
// when filter.enableAdvancedFilteringOnArrays is true; a key the event does
// not have is NOT matched for every operator except NumberNotIn and
// StringNotIn, which it matches; 25 filters and 25 values per subscription
// and 512 characters per string value.
//
// Three readings are Nimbus's, because the page does not settle them:
//   - NumberNotInRange is on neither of the page's missing-key lists; a
//     missing key MATCHES it, as it does its sibling NumberNotIn.
//   - An array key with enableAdvancedFilteringOnArrays off is a value of
//     the wrong type: ignored, so a positive operator does not match and a
//     negative one does.
//   - Each segment of a key is matched without regard to case, an exact
//     spelling preferred, since Microsoft's own keys (`ID`, `EventType`)
//     differ in case from the fields they name (`id`, `eventType`).
//
// A filter is evaluated against the event AS DELIVERED, so a CloudEvents
// subscription names `type` and an Event Grid one `EventType`; a
// CustomInputSchema subscription is evaluated against the Event Grid form,
// whose `data` is the original event (input-mappings.md), which is what
// makes Microsoft's "use the event data fields (like data.key1)" hold.

const (
	maxAdvancedFilters      = 25
	maxAdvancedFilterValues = 25
	maxFilterStringLength   = 512
)

type advFilter struct {
	op     string // canonical spelling
	key    string
	nums   []float64
	ranges [][2]float64
	strs   []string
	b      bool
}

// advancedOperators maps each operator, lower-cased, to its canonical name
// and its value shape: "" none, "num" one number, "nums" numbers, "ranges",
// "bool", "strs".
var advancedOperators = map[string][2]string{
	"numberin":                  {"NumberIn", "nums"},
	"numbernotin":               {"NumberNotIn", "nums"},
	"numberlessthan":            {"NumberLessThan", "num"},
	"numbergreaterthan":         {"NumberGreaterThan", "num"},
	"numberlessthanorequals":    {"NumberLessThanOrEquals", "num"},
	"numbergreaterthanorequals": {"NumberGreaterThanOrEquals", "num"},
	"numberinrange":             {"NumberInRange", "ranges"},
	"numbernotinrange":          {"NumberNotInRange", "ranges"},
	"boolequals":                {"BoolEquals", "bool"},
	"stringcontains":            {"StringContains", "strs"},
	"stringnotcontains":         {"StringNotContains", "strs"},
	"stringbeginswith":          {"StringBeginsWith", "strs"},
	"stringnotbeginswith":       {"StringNotBeginsWith", "strs"},
	"stringendswith":            {"StringEndsWith", "strs"},
	"stringnotendswith":         {"StringNotEndsWith", "strs"},
	"stringin":                  {"StringIn", "strs"},
	"stringnotin":               {"StringNotIn", "strs"},
	"isnullorundefined":         {"IsNullOrUndefined", ""},
	"isnotnull":                 {"IsNotNull", ""},
}

// parseAdvancedFilters reads and checks a subscription's advancedFilters.
// The error is the reason, worded for the 400 the create answers.
func parseAdvancedFilters(raw []any) ([]advFilter, error) {
	if len(raw) > maxAdvancedFilters {
		return nil, fmt.Errorf("a subscription may have at most %d advanced filters; got %d", maxAdvancedFilters, len(raw))
	}
	var out []advFilter
	total := 0
	for i, item := range raw {
		m, _ := item.(map[string]any)
		if m == nil {
			return nil, fmt.Errorf("advancedFilters[%d] is not an object", i)
		}
		opName := str(m["operatorType"])
		spec, ok := advancedOperators[strings.ToLower(opName)]
		if !ok {
			return nil, fmt.Errorf("advancedFilters[%d].operatorType %q is not one of Event Grid's advanced filter operators", i, opName)
		}
		f := advFilter{op: spec[0], key: str(m["key"])}
		if f.key == "" {
			return nil, fmt.Errorf("advancedFilters[%d] (%s) has no key", i, f.op)
		}
		values := asSlice(m["values"])
		switch spec[1] {
		case "num":
			n, ok := m["value"].(float64)
			if !ok {
				return nil, fmt.Errorf("advancedFilters[%d] (%s) needs a number as value", i, f.op)
			}
			f.nums = []float64{n}
		case "bool":
			b, ok := m["value"].(bool)
			if !ok {
				return nil, fmt.Errorf("advancedFilters[%d] (%s) needs true or false as value", i, f.op)
			}
			f.b = b
		case "nums":
			for _, v := range values {
				n, ok := v.(float64)
				if !ok {
					return nil, fmt.Errorf("advancedFilters[%d] (%s) values must be numbers; got %v", i, f.op, v)
				}
				f.nums = append(f.nums, n)
			}
		case "ranges":
			for _, v := range values {
				pair := asSlice(v)
				lo, ok1 := elem(pair, 0).(float64)
				hi, ok2 := elem(pair, 1).(float64)
				if len(pair) != 2 || !ok1 || !ok2 {
					return nil, fmt.Errorf("advancedFilters[%d] (%s) values must be [low, high] pairs of numbers; got %v", i, f.op, v)
				}
				f.ranges = append(f.ranges, [2]float64{lo, hi})
			}
		case "strs":
			for _, v := range values {
				s, ok := v.(string)
				if !ok {
					return nil, fmt.Errorf("advancedFilters[%d] (%s) values must be strings; got %v", i, f.op, v)
				}
				if len(s) > maxFilterStringLength {
					return nil, fmt.Errorf("advancedFilters[%d] (%s) has a value of %d characters; the limit is %d", i, f.op, len(s), maxFilterStringLength)
				}
				f.strs = append(f.strs, s)
			}
		}
		switch spec[1] {
		case "nums", "ranges", "strs":
			if len(values) == 0 {
				return nil, fmt.Errorf("advancedFilters[%d] (%s) needs at least one value", i, f.op)
			}
			total += len(values)
		case "num", "bool":
			total++
		}
		out = append(out, f)
	}
	if total > maxAdvancedFilterValues {
		return nil, fmt.Errorf("a subscription may have at most %d advanced filter values across all its filters; got %d", maxAdvancedFilterValues, total)
	}
	return out, nil
}

func elem(a []any, i int) any {
	if i < len(a) {
		return a[i]
	}
	return nil
}

// lookupKey walks a dotted key into an event. present is false when the
// event has no such field.
func lookupKey(ev map[string]any, key string) (any, bool) {
	var cur any = ev
	for _, seg := range strings.Split(key, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, found := m[seg]
		if !found {
			for k, kv := range m {
				if strings.EqualFold(k, seg) {
					v, found = kv, true
					break
				}
			}
		}
		if !found {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

// passesAdvancedFilters is the AND of every filter against one event.
func passesAdvancedFilters(filters []advFilter, arrays bool, event []byte) bool {
	if len(filters) == 0 {
		return true
	}
	var ev map[string]any
	if json.Unmarshal(event, &ev) != nil {
		return false
	}
	for _, f := range filters {
		if !f.matches(ev, arrays) {
			return false
		}
	}
	return true
}

func (f advFilter) matches(ev map[string]any, arrays bool) bool {
	v, present := lookupKey(ev, f.key)
	switch f.op {
	case "IsNullOrUndefined":
		return !present || v == nil
	case "IsNotNull":
		return present && v != nil
	}
	if !present {
		switch f.op {
		case "NumberNotIn", "StringNotIn", "NumberNotInRange":
			return true
		}
		return false
	}
	// The key's values: the value itself, or an array's elements when
	// arrays are enabled. An array otherwise is a value of the wrong type.
	vals := []any{v}
	if a, ok := v.([]any); ok {
		if arrays {
			vals = a
		} else {
			vals = nil
		}
	}
	var nums []float64
	var strs []string
	var bools []bool
	for _, x := range vals {
		switch t := x.(type) {
		case float64:
			nums = append(nums, t)
		case string:
			strs = append(strs, strings.ToLower(t))
		case bool:
			bools = append(bools, t)
		}
	}
	anyNum := func(test func(n float64) bool) bool {
		for _, n := range nums {
			if test(n) {
				return true
			}
		}
		return false
	}
	anyStr := func(test func(k, f string) bool) bool {
		for _, want := range f.strs {
			w := strings.ToLower(want)
			for _, k := range strs {
				if test(k, w) {
					return true
				}
			}
		}
		return false
	}
	inRanges := func(n float64) bool {
		for _, r := range f.ranges {
			if n >= r[0] && n <= r[1] {
				return true
			}
		}
		return false
	}
	inNums := func(n float64) bool {
		for _, x := range f.nums {
			if n == x {
				return true
			}
		}
		return false
	}
	equal := func(k, w string) bool { return k == w }
	switch f.op {
	case "NumberIn":
		return anyNum(inNums)
	case "NumberNotIn":
		return !anyNum(inNums)
	case "NumberLessThan":
		return anyNum(func(n float64) bool { return n < f.nums[0] })
	case "NumberGreaterThan":
		return anyNum(func(n float64) bool { return n > f.nums[0] })
	case "NumberLessThanOrEquals":
		return anyNum(func(n float64) bool { return n <= f.nums[0] })
	case "NumberGreaterThanOrEquals":
		return anyNum(func(n float64) bool { return n >= f.nums[0] })
	case "NumberInRange":
		return anyNum(inRanges)
	case "NumberNotInRange":
		return !anyNum(inRanges)
	case "BoolEquals":
		for _, b := range bools {
			if b == f.b {
				return true
			}
		}
		return false
	case "StringContains":
		return anyStr(strings.Contains)
	case "StringNotContains":
		return !anyStr(strings.Contains)
	case "StringBeginsWith":
		return anyStr(strings.HasPrefix)
	case "StringNotBeginsWith":
		return !anyStr(strings.HasPrefix)
	case "StringEndsWith":
		return anyStr(strings.HasSuffix)
	case "StringNotEndsWith":
		return !anyStr(strings.HasSuffix)
	case "StringIn":
		return anyStr(equal)
	case "StringNotIn":
		return !anyStr(equal)
	}
	return false
}
