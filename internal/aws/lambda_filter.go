package aws

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Event filtering: which records a mapping hands to its function.
//
// A pattern has the shape of the event. Each leaf is a LIST of what the value
// may be, any one of which is enough, and every key must match. A mapping has
// up to ten patterns, and one that matches is enough. A record no pattern
// matches is skipped, not failed: the function never hears of it.
//
// An operator Nimbus does not know is refused when the mapping is made.
// Treating it as "matches nothing" would be a mapping that never fires, with
// nothing to say why.

const (
	maxFilters       = 10 // five without a quota increase, as AWS documents
	maxPatternLength = 4096
)

type filterCriteria struct {
	Filters []struct {
		Pattern string `json:"Pattern"`
	} `json:"Filters,omitempty"`
}

// compile parses every pattern, refusing one that could not be evaluated.
func (c *filterCriteria) compile() ([]map[string]any, error) {
	if c == nil {
		return nil, nil
	}
	if len(c.Filters) > maxFilters {
		return nil, fmt.Errorf("a mapping has at most %d filters; this has %d", maxFilters, len(c.Filters))
	}
	var out []map[string]any
	for _, f := range c.Filters {
		if len(f.Pattern) > maxPatternLength {
			return nil, fmt.Errorf("a filter pattern is at most %d characters", maxPatternLength)
		}
		pattern, ok := exactJSON([]byte(f.Pattern)).(map[string]any)
		if !ok {
			return nil, fmt.Errorf("the pattern %q is not a JSON object", f.Pattern)
		}
		if err := checkPattern(pattern); err != nil {
			return nil, err
		}
		out = append(out, pattern)
	}
	return out, nil
}

// exactJSON decodes with every number as the text it was written as, because
// Lambda compares numbers that way: 300 and 300.0 are not equal.
func exactJSON(data []byte) any {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil || dec.More() {
		return nil
	}
	return v
}

func checkPattern(pattern map[string]any) error {
	if len(pattern) == 0 {
		return errors.New("an empty object in a filter pattern matches nothing")
	}
	for key, want := range pattern {
		if key == "$or" {
			list, ok := want.([]any)
			if !ok || len(list) < 2 {
				return errors.New(`"$or" takes a list of two or more patterns`)
			}
			for _, one := range list {
				sub, ok := one.(map[string]any)
				if !ok {
					return errors.New(`"$or" takes a list of patterns`)
				}
				if err := checkPattern(sub); err != nil {
					return err
				}
			}
			continue
		}
		switch w := want.(type) {
		case map[string]any:
			if err := checkPattern(w); err != nil {
				return err
			}
		case []any:
			if len(w) == 0 {
				return fmt.Errorf("the list for %q is empty, which matches nothing", key)
			}
			for _, one := range w {
				if err := checkOperator(key, one); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("the value for %q must be a list or an object", key)
		}
	}
	return nil
}

func checkOperator(key string, one any) error {
	op, ok := one.(map[string]any)
	if !ok {
		if _, isList := one.([]any); isList {
			return fmt.Errorf("the list for %q holds another list", key)
		}
		return nil
	}
	if len(op) != 1 {
		return fmt.Errorf("the entry for %q must hold one operator", key)
	}
	for name, arg := range op {
		switch name {
		case "exists":
			if _, ok := arg.(bool); !ok {
				return errors.New(`"exists" takes true or false`)
			}
		case "prefix", "suffix", "equals-ignore-case":
			if _, ok := arg.(string); !ok {
				return fmt.Errorf("%q takes a string", name)
			}
		case "anything-but":
			switch a := arg.(type) {
			case []any:
				for _, v := range a {
					if !isScalar(v) {
						return errors.New(`"anything-but" takes strings or numbers`)
					}
				}
			default:
				if !isScalar(arg) {
					return errors.New(`"anything-but" takes a string, a number or a list of them`)
				}
			}
		case "numeric":
			if _, err := numericTests(arg); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%q is not a filter operator Lambda has", name)
		}
	}
	return nil
}

func isScalar(v any) bool {
	switch v.(type) {
	case string, json.Number:
		return true
	}
	return false
}

type numericTest struct {
	op    string
	bound float64
}

func numericTests(arg any) ([]numericTest, error) {
	list, _ := arg.([]any)
	if len(list) != 2 && len(list) != 4 {
		return nil, errors.New(`"numeric" takes an operator and a number, or two of each`)
	}
	var out []numericTest
	for i := 0; i < len(list); i += 2 {
		op, _ := list[i].(string)
		n, ok := list[i+1].(json.Number)
		if !ok || !strings.Contains(" = < <= > >= ", " "+op+" ") {
			return nil, errors.New(`"numeric" takes =, <, <=, > or >= and a number`)
		}
		bound, err := n.Float64()
		if err != nil {
			return nil, err
		}
		out = append(out, numericTest{op, bound})
	}
	return out, nil
}

// matchesFilters is whether one of the patterns matches, or there are none.
func matchesFilters(patterns []map[string]any, event any) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, p := range patterns {
		if matchPattern(p, event) {
			return true
		}
	}
	return false
}

// matchPattern looks inside a list for ONE element that matches the whole
// pattern, so two conditions cannot be met by two different elements.
func matchPattern(pattern map[string]any, event any) bool {
	if list, ok := event.([]any); ok {
		for _, one := range list {
			if matchPattern(pattern, one) {
				return true
			}
		}
		return false
	}
	doc, _ := event.(map[string]any)
	for key, want := range pattern {
		if key == "$or" {
			matched := false
			for _, one := range want.([]any) {
				matched = matched || matchPattern(one.(map[string]any), event)
			}
			if !matched {
				return false
			}
			continue
		}
		value, present := doc[key]
		switch w := want.(type) {
		case map[string]any:
			// Descended into even when absent: {"exists": false} below it
			// is then true.
			if !matchPattern(w, value) {
				return false
			}
		case []any:
			if !matchLeaf(w, value, present) {
				return false
			}
		}
	}
	return true
}

func matchLeaf(allowed []any, value any, present bool) bool {
	if _, node := value.(map[string]any); node {
		present = false // "exists" is about leaves only
	}
	values := []any{value}
	if list, ok := value.([]any); ok {
		values = list
	}
	for _, one := range allowed {
		if op, ok := one.(map[string]any); ok {
			if want, ok := op["exists"].(bool); ok {
				if want == present {
					return true
				}
				continue
			}
		}
		if !present {
			continue
		}
		for _, v := range values {
			if matchValue(one, v) {
				return true
			}
		}
	}
	return false
}

func matchValue(want, value any) bool {
	op, ok := want.(map[string]any)
	if !ok {
		return want == value
	}
	text, isText := value.(string)
	for name, arg := range op {
		switch name {
		case "prefix":
			return isText && strings.HasPrefix(text, arg.(string))
		case "suffix":
			return isText && strings.HasSuffix(text, arg.(string))
		case "equals-ignore-case":
			return isText && strings.EqualFold(text, arg.(string))
		case "anything-but":
			list, ok := arg.([]any)
			if !ok {
				list = []any{arg}
			}
			for _, not := range list {
				if not == value {
					return false
				}
			}
			return isScalar(value)
		case "numeric":
			n, ok := value.(json.Number)
			if !ok {
				return false
			}
			got, err := n.Float64()
			tests, _ := numericTests(arg)
			for _, t := range tests {
				switch t.op {
				case "=":
					ok = ok && got == t.bound
				case "<":
					ok = ok && got < t.bound
				case "<=":
					ok = ok && got <= t.bound
				case ">":
					ok = ok && got > t.bound
				case ">=":
					ok = ok && got >= t.bound
				}
			}
			return ok && err == nil
		}
	}
	return false
}
