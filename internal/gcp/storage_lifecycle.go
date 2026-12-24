package gcp

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Object Lifecycle Management
// (docs.cloud.google.com/storage/docs/lifecycle, read 2026-12-24). Google
// acts within about a day of a condition being met, and Nimbus within
// seconds: what is right against the first is right against the second.

type lifecycleRule struct {
	action, class string
	when          map[string]any
}

var lifecycleConditions = map[string]string{
	"age": "days", "daysSinceCustomTime": "days", "daysSinceNoncurrentTime": "days", "numNewerVersions": "days",
	"createdBefore": "date", "customTimeBefore": "date", "noncurrentTimeBefore": "date",
	"isLive": "bool", "matchesPrefix": "names", "matchesSuffix": "names", "matchesStorageClass": "classes",
	"sizeAboveBytes": "bytes", "sizeBelowBytes": "bytes",
}

// checkLifecycle refuses a configuration no rule of which could be meant: "an
// action or condition that does not exist".
func checkLifecycle(bucket map[string]any) *apiError {
	config := mapOf(bucket["lifecycle"])
	rules, ok := config["rule"].([]any)
	if config["rule"] != nil && !ok {
		return badRequest("lifecycle.rule is a list")
	}
	names := 0
	for _, raw := range rules {
		action, when := mapOf(mapOf(raw)["action"]), mapOf(mapOf(raw)["condition"])
		kind := str(action["type"])
		switch kind {
		case "Delete":
		case "SetStorageClass":
			if aerr := checkStorageClass(str(action["storageClass"])); aerr != nil {
				return aerr
			}
			if str(action["storageClass"]) == "" {
				return badRequest("A SetStorageClass action names a storageClass")
			}
			if mapOf(bucket["autoclass"])["enabled"] == true {
				return badRequest("SetStorageClass cannot be used on a bucket with Autoclass")
			}
		case "AbortIncompleteMultipartUpload":
			for c := range when {
				if c != "age" && c != "matchesPrefix" && c != "matchesSuffix" {
					return badRequest("The condition %s cannot be used with AbortIncompleteMultipartUpload", c)
				}
			}
		default:
			return badRequest("%q is not a lifecycle action", kind)
		}
		if len(when) == 0 {
			return badRequest("A lifecycle rule needs at least one condition")
		}
		for c, v := range when {
			switch lifecycleConditions[c] {
			case "":
				return badRequest("%q is not a lifecycle condition", c)
			case "days", "bytes":
				if n, err := strconv.ParseInt(asDecimal(v), 10, 64); err != nil || n < 0 {
					return badRequest("The condition %s takes a number", c)
				}
			case "date":
				if _, err := time.Parse(time.DateOnly, str(v)); err != nil {
					return badRequest("The condition %s takes a date, YYYY-MM-DD", c)
				}
			case "bool":
				if _, ok := v.(bool); !ok {
					return badRequest("The condition %s is true or false", c)
				}
			case "names", "classes":
				list := stringList(v)
				if len(list) == 0 {
					return badRequest("The condition %s takes a list", c)
				}
				if lifecycleConditions[c] == "names" {
					names += len(list)
				}
				for i, one := range list {
					if contains(list[:i], one) {
						return badRequest("The condition %s names %q twice", c, one)
					}
					if lifecycleConditions[c] == "classes" {
						if aerr := checkStorageClass(one); aerr != nil {
							return aerr
						}
					}
				}
			}
		}
	}
	if len(rules) > 100 {
		return badRequest("A bucket has up to 100 lifecycle rules")
	}
	if names > 1000 {
		return badRequest("A bucket's rules name up to 1000 prefixes and suffixes")
	}
	if len(rules) == 0 {
		delete(bucket, "lifecycle")
	}
	return nil
}

func lifecycleRules(bucket map[string]any) []lifecycleRule {
	raw, _ := mapOf(bucket["lifecycle"])["rule"].([]any)
	var out []lifecycleRule
	for _, one := range raw {
		action := mapOf(mapOf(one)["action"])
		if kind := str(action["type"]); kind == "Delete" || kind == "SetStorageClass" {
			out = append(out, lifecycleRule{action: kind, class: str(action["storageClass"]), when: mapOf(mapOf(one)["condition"])})
		}
	}
	return out
}

// sweepLifecycle carries out every bucket's rules as they stand at now.
func (s *Server) sweepLifecycle(now time.Time) {
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == TypeBucket }) {
		var doc map[string]any
		if json.Unmarshal(res.Body, &doc) != nil {
			continue
		}
		if rules := lifecycleRules(doc); len(rules) > 0 {
			s.objects.lifecycle(s.rulesFrom(res.Name, doc), rules, now)
		}
	}
}

// coldness orders the storage classes: a rule only moves an object down, and
// of two that match, the colder one wins.
var coldness = map[string]int{"STANDARD": 0, "MULTI_REGIONAL": 0, "REGIONAL": 0, "DURABLE_REDUCED_AVAILABILITY": 0, "NEARLINE": 1, "COLDLINE": 2, "ARCHIVE": 3}

func (s *objectStore) lifecycle(b bucketRules, rules []lifecycleRule, now time.Time) {
	defer s.deliver()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range s.namesLocked(b.name) {
		gens := s.data[b.name][name]
		// From the oldest on, as they are found: deleting one does not
		// change how many are newer than another.
		for _, o := range gens {
			if softDeleted(o.meta) {
				continue
			}
			action, class := "", ""
			for _, rule := range rules {
				if !rule.matches(o.meta, gens, now) {
					continue
				}
				if rule.action == "Delete" {
					action = "Delete"
					break
				}
				if coldness[rule.class] > max(coldness[class], coldness[str(o.meta["storageClass"])]) {
					action, class = "SetStorageClass", rule.class
				}
			}
			s.act(b, name, o, action, class, now)
		}
	}
}

func (s *objectStore) act(b bucketRules, name string, o storedObject, action, class string, now time.Time) {
	gens := s.data[b.name][name]
	i := findGeneration(gens, str(o.meta["generation"]))
	switch action {
	case "Delete":
		var next []storedObject
		var aerr *apiError
		kind := eventDelete
		if i == liveIndex(gens) {
			kind = goneKind(b)
			next, aerr = b.retire(gens, now)
		} else {
			next, aerr = b.remove(gens, i, now)
		}
		if aerr != nil {
			return // held or retained, and tried again at the next sweep
		}
		s.emit(objectEvent{kind: kind, meta: with(o.meta, "timeDeleted", timestamp())})
		s.keep(b.name, name, next)
	case "SetStorageClass":
		at := now.UTC().Format("2006-01-02T15:04:05.000Z")
		out := append([]storedObject{}, gens...)
		out[i].meta = with(with(with(o.meta, "storageClass", class), "updated", at), "timeStorageClassUpdated", at)
		s.keep(b.name, name, out)
	}
}

// matches reports whether a version meets every condition of a rule.
func (rule lifecycleRule) matches(meta map[string]any, gens []storedObject, now time.Time) bool {
	created, _ := parsedTime(meta["timeCreated"])
	custom, hasCustom := parsedTime(meta["customTime"])
	gone, noncurrent := parsedTime(meta["timeDeleted"])
	name, size := str(meta["name"]), decimalOf(meta["size"])
	date := func(v any) time.Time { t, _ := time.Parse(time.DateOnly, str(v)); return t }
	since := func(t time.Time, v any) bool { return !now.Before(t.Add(time.Duration(decimalOf(v)) * day)) }
	some := func(v any, has func(string) bool) bool {
		for _, one := range stringList(v) {
			if has(one) {
				return true
			}
		}
		return false
	}
	for c, v := range rule.when {
		ok := false
		switch c {
		case "age":
			ok = since(created, v)
			if decimalOf(v) == 0 { // "satisfied at midnight UTC after the object is created"
				ok = !now.Before(created.UTC().Truncate(day).Add(day))
			}
		case "createdBefore":
			ok = created.Before(date(v))
		case "customTimeBefore":
			ok = hasCustom && custom.UTC().Truncate(day).Before(date(v))
		case "daysSinceCustomTime":
			ok = hasCustom && since(custom, v)
		case "daysSinceNoncurrentTime":
			ok = noncurrent && since(gone, v)
		case "noncurrentTimeBefore":
			ok = noncurrent && gone.UTC().Truncate(day).Before(date(v))
		case "isLive":
			ok = v == !noncurrent
		case "numNewerVersions":
			ok = int64(newerVersions(meta, gens)) >= decimalOf(v)
		case "matchesPrefix":
			ok = some(v, func(p string) bool { return strings.HasPrefix(name, p) })
		case "matchesSuffix":
			ok = some(v, func(p string) bool { return strings.HasSuffix(name, p) })
		case "matchesStorageClass":
			ok = some(v, func(p string) bool { return p == str(meta["storageClass"]) })
		case "sizeAboveBytes":
			ok = size > decimalOf(v)
		case "sizeBelowBytes":
			ok = size < decimalOf(v)
		}
		if !ok {
			return false
		}
	}
	return true
}

func newerVersions(meta map[string]any, gens []storedObject) int {
	n := 0
	for _, o := range gens {
		if !softDeleted(o.meta) && decimalOf(o.meta["generation"]) > decimalOf(meta["generation"]) {
			n++
		}
	}
	return n
}
