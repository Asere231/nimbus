package gcp

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// What decides whether an object may be written, replaced or deleted: the
// request's preconditions, holds on the object, and retention.
//
// All of it is checked inside the store's lock, in the step that writes. A
// check in a step of its own lets two uploads with ifGenerationMatch=0 both
// find nothing there.

// bucketRules is what a bucket's own settings say about its objects, read
// once per request.
type bucketRules struct {
	name         string
	link         string
	versioned    bool
	storageClass string
	defaultHold  bool
	retention    time.Duration // of the bucket's retention policy
	softDelete   time.Duration // 0 is off
	objectLock   bool          // objects may carry a retention of their own
	uniform      bool          // objects have no ACLs
	defaultACL   []any         // of new objects
	owner        string        // the entity that is writing
	components   int           // of a composed object
	location     string
	encryption   map[string]any // the bucket's settings
	seal         objectSeal     // of the object being written
}

func (s *Server) rulesOf(name string) (bucketRules, map[string]any, *apiError) {
	doc, aerr := s.loadBucket(name)
	if aerr != nil {
		return bucketRules{}, nil, aerr
	}
	return s.rulesFrom(name, doc), doc, nil
}

func (s *Server) rulesFrom(name string, doc map[string]any) bucketRules {
	r := bucketRules{name: name, link: s.bucketLink(name), storageClass: str(doc["storageClass"]),
		location: str(doc["location"]), encryption: mapOf(doc["encryption"])}
	r.versioned = mapOf(doc["versioning"])["enabled"] == true
	r.defaultHold = doc["defaultEventBasedHold"] == true
	r.retention = time.Duration(decimalOf(mapOf(doc["retentionPolicy"])["retentionPeriod"])) * time.Second
	r.softDelete = time.Duration(decimalOf(mapOf(doc["softDeletePolicy"])["retentionDurationSeconds"])) * time.Second
	r.uniform = uniformAccess(doc)
	if r.defaultACL, _ = doc["defaultObjectAcl"].([]any); r.defaultACL == nil {
		r.defaultACL = storedACL(projectPrivate)
	}
	r.objectLock = str(mapOf(doc["objectRetention"])["mode"]) == "Enabled"
	return r
}

// plainRules is a bucket of which nothing special was asked, for the objects
// Nimbus itself writes.
func (s *Server) plainRules(name string) bucketRules { return s.rulesFrom(name, nil) }

// decimalOf reads a 64-bit number, which Google writes as a string and a
// person writes as a number.
func decimalOf(v any) int64 {
	n, _ := strconv.ParseInt(asDecimal(v), 10, 64)
	return n
}

// --- preconditions ----------------------------------------------------------

// preconditions are ifGenerationMatch and its three siblings
// (docs.cloud.google.com/storage/docs/request-preconditions, read 2026-12-24).
type preconditions struct {
	want map[string]int64
}

func readPreconditions(q url.Values, prefix string) (preconditions, *apiError) {
	p := preconditions{want: map[string]int64{}}
	for _, name := range []string{"GenerationMatch", "GenerationNotMatch", "MetagenerationMatch", "MetagenerationNotMatch"} {
		raw := q.Get(prefix + name)
		if raw == "" {
			continue
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return p, badRequest("Invalid value %q for %s%s: it is not a number", raw, prefix, name)
		}
		p.want[name] = n
	}
	return p, nil
}

// check judges the live version, nil when there is none.
func (p preconditions) check(live map[string]any) *apiError {
	for name, want := range p.want {
		have, ok := int64(0), live != nil
		if ok {
			field := "generation"
			if strings.HasPrefix(name, "Meta") {
				field = "metageneration"
			}
			have = decimalOf(live[field])
		}
		if strings.HasSuffix(name, "NotMatch") {
			if !ok {
				return preconditionFailed("At least one of the pre-conditions you specified did not hold: there is no live version.")
			}
			if have == want {
				return errorf(http.StatusNotModified, "notModified", "FAILED_PRECONDITION", "Not Modified")
			}
			continue
		}
		if have != want || !ok && name == "MetagenerationMatch" {
			return preconditionFailed("At least one of the pre-conditions you specified did not hold.")
		}
	}
	return nil
}

// --- holds and retention ----------------------------------------------------

// retainedFrom is a stored field: when an event-based hold was released,
// which is when the bucket's retention period starts to count again.
const retainedFrom = "nimbusRetainedFrom"

// protectedUntil is the earliest an object may go, zero for no limit.
func (r bucketRules) protectedUntil(meta map[string]any) time.Time {
	var until time.Time
	if r.retention > 0 {
		from := orDefaultString(str(meta[retainedFrom]), str(meta["timeCreated"]))
		if t, err := time.Parse(time.RFC3339, from); err == nil {
			until = t.Add(r.retention)
		}
	}
	if t, err := time.Parse(time.RFC3339, str(mapOf(meta["retention"])["retainUntilTime"])); err == nil && t.After(until) {
		until = t
	}
	return until
}

// mayRemove refuses to delete or replace an object that is held or retained.
func (r bucketRules) mayRemove(meta map[string]any, now time.Time) *apiError {
	for field, kind := range map[string]string{"temporaryHold": "Temporary", "eventBasedHold": "Event-Based"} {
		if meta[field] == true {
			return errorf(http.StatusForbidden, "objectUnderActiveHold", "PERMISSION_DENIED",
				"Object '%s/%s' is under active %s hold and cannot be deleted, overwritten or archived until hold is removed.",
				r.name, str(meta["name"]), kind)
		}
	}
	if until := r.protectedUntil(meta); until.After(now) {
		return errorf(http.StatusForbidden, "retentionPolicyNotMet", "PERMISSION_DENIED",
			"Object '%s/%s' is subject to bucket's retention policy or object retention and cannot be deleted or overwritten until %s",
			r.name, str(meta["name"]), until.UTC().Format(time.RFC3339))
	}
	return nil
}

// changeRetention checks an object's new retention against the one it has
// (docs.cloud.google.com/storage/docs/object-lock, read 2026-12-24). override
// is the request's overrideUnlockedRetention.
func (r bucketRules) changeRetention(before, after map[string]any, override bool, now time.Time) *apiError {
	old, next := mapOf(before["retention"]), mapOf(after["retention"])
	oldMode, mode := str(old["mode"]), str(next["mode"])
	oldUntil, _ := time.Parse(time.RFC3339, str(old["retainUntilTime"]))
	until, err := time.Parse(time.RFC3339, str(next["retainUntilTime"]))
	if len(next) > 0 {
		switch {
		case !r.objectLock:
			return badRequest("The bucket %s does not have object retention enabled", r.name)
		case mode != "Locked" && mode != "Unlocked":
			return badRequest("A retention configuration needs a mode of Locked or Unlocked")
		case err != nil:
			return badRequest("A retention configuration needs a retainUntilTime")
		case after["eventBasedHold"] == true:
			return badRequest("An object cannot have both a retention configuration and an event-based hold")
		case !until.Equal(oldUntil) && !until.After(now):
			return badRequest("The retainUntilTime is not in the future")
		}
	}
	if oldMode == "" || mode == oldMode && !until.Before(oldUntil) {
		return nil
	}
	if oldMode == "Locked" {
		return forbidden("Object '%s/%s' has a locked retention configuration: it can be extended and nothing else", r.name, str(before["name"]))
	}
	if !override {
		return forbidden("Changing the retention configuration of '%s/%s' this way needs overrideUnlockedRetention=true", r.name, str(before["name"]))
	}
	return nil
}
