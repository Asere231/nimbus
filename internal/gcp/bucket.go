package gcp

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Changing a bucket. A PATCH merges, a PUT replaces every field a client may
// write, and both go through settleBucket, which refuses a setting that means
// nothing: one that is stored and never acts looks as if it worked.

func (s *Server) bucketAnswer(w http.ResponseWriter, aerr *apiError) string {
	if aerr == nil {
		return ""
	}
	writeError(w, aerr)
	return "storage bucket: " + aerr.Message
}

func (s *Server) getBucket(w http.ResponseWriter, r *http.Request, name string) *apiError {
	doc, aerr := s.loadBucket(name)
	if aerr != nil {
		return aerr
	}
	when, aerr := readPreconditions(r.URL.Query(), "if")
	if aerr != nil {
		return aerr
	}
	if aerr := when.check(doc); aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.bucketDoc(doc, wantsACL(r)))
	return nil
}

func wantsACL(r *http.Request) bool { return r.URL.Query().Get("projection") == "full" }

// bucketDoc is a bucket as a client is shown it, with its access control lists
// or without.
func (s *Server) bucketDoc(doc map[string]any, full bool) map[string]any {
	name := str(doc["name"])
	policy := mapOf(s.withTeamPolicy(doc)[iamPolicyField])
	b := s.rulesFrom(name, doc)
	doc = dropPrivate(cloneMap(doc))
	delete(doc, "defaultObjectAcl")
	if full && !b.uniform {
		list, _ := readACL(b.defaultACL, false)
		doc["acl"] = s.aclDocs(aclKind{collection: "acl", bucket: name}, s.bucketACL(policy))
		doc["defaultObjectAcl"] = s.aclDocs(aclKind{collection: "defaultObjectAcl", bucket: name}, list)
		doc["owner"] = map[string]any{"entity": teamOwners}
	}
	return doc
}

func (s *Server) listBuckets(w http.ResponseWriter, r *http.Request) *apiError {
	q := r.URL.Query()
	var entries []listEntry
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == TypeBucket }) {
		var doc map[string]any
		if json.Unmarshal(res.Body, &doc) == nil && strings.HasPrefix(res.Name, q.Get("prefix")) {
			entries = append(entries, listEntry{key: res.Name, meta: doc})
		}
	}
	page, next, aerr := objectPage(entries, q.Get("maxResults"), q.Get("pageToken"))
	if aerr != nil {
		return aerr
	}
	items := []any{}
	for _, e := range page {
		items = append(items, s.bucketDoc(e.meta, wantsACL(r)))
	}
	out := map[string]any{"kind": "storage#buckets", "items": items}
	if next != "" {
		out["nextPageToken"] = next
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// writableBucketFields are what a client may change on a bucket that exists
// (docs.cloud.google.com/storage/docs/json_api/v1/buckets, read 2026-12-24).
var writableBucketFields = map[string]bool{
	"autoclass": true, "billing": true, "cors": true, "defaultEventBasedHold": true,
	"defaultObjectAcl": true, "encryption": true, "iamConfiguration": true, "ipFilter": true, "labels": true,
	"lifecycle": true, "logging": true, "retentionPolicy": true, "rpo": true, "softDeletePolicy": true,
	"storageClass": true, "versioning": true, "website": true,
}

func (s *Server) changeBucket(w http.ResponseWriter, r *http.Request, name string) *apiError {
	var change map[string]any
	if err := readJSON(r, &change); err != nil {
		return badRequest("%v", err)
	}
	when, aerr := readPreconditions(r.URL.Query(), "if")
	if aerr != nil {
		return aerr
	}
	q := r.URL.Query()
	if change["acl"] != nil || change["defaultObjectAcl"] != nil || q.Get("predefinedAcl") != "" || q.Get("predefinedDefaultObjectAcl") != "" {
		if aerr := s.mayAlso(r, "storage.buckets.setIamPolicy", name); aerr != nil {
			return aerr
		}
	}
	doc, aerr := s.loadBucket(name)
	if aerr == nil {
		aerr = s.mayDefaultTo(change, str(doc["location"]))
	}
	if aerr != nil {
		return aerr
	}
	return s.updateBucket(w, r, name, func(doc map[string]any) *apiError {
		if aerr := when.check(doc); aerr != nil {
			return aerr
		}
		before := cloneMap(doc)
		if r.Method == http.MethodPut {
			for field := range before {
				if writableBucketFields[field] && field != "defaultObjectAcl" {
					delete(doc, field)
				}
			}
		}
		for field, value := range change {
			if writableBucketFields[field] {
				mergeField(doc, field, value)
			}
		}
		if aerr := settleBucket(before, doc, time.Now()); aerr != nil {
			return aerr
		}
		return s.settleBucketACL(r, change, doc)
	})
}

// settleBucketACL puts the lists a request gives where they are kept: a
// bucket's own in its IAM policy.
func (s *Server) settleBucketACL(r *http.Request, asked, doc map[string]any) *apiError {
	uniform := uniformAccess(doc)
	lists := map[string]any{"acl": asked["acl"], "defaultObjectAcl": asked["defaultObjectAcl"]}
	if aerr := askedACL(r, "predefinedAcl", "acl", lists, uniform, true); aerr != nil {
		return aerr
	}
	if aerr := askedACL(r, "predefinedDefaultObjectAcl", "defaultObjectAcl", lists, uniform, false); aerr != nil {
		return aerr
	}
	delete(doc, "acl")
	policy := mapOf(doc[iamPolicyField])
	if policy == nil {
		policy = s.defaultBucketPolicy(uniform)
	}
	if lists["acl"] != nil {
		list, _ := readACL(lists["acl"], true)
		policy = s.withBucketACL(policy, list)
	}
	if publicAccessPrevented(doc) && namesThePublic(policy) && lists["acl"] != nil {
		return preconditionFailed("The member bindings allUsers and allAuthenticatedUsers are not allowed since public access prevention is enforced.")
	}
	doc[iamPolicyField] = policy
	if lists["defaultObjectAcl"] != nil {
		doc["defaultObjectAcl"] = lists["defaultObjectAcl"]
	}
	return nil
}

func (s *Server) updateBucket(w http.ResponseWriter, r *http.Request, name string, change func(doc map[string]any) *apiError) *apiError {
	updated, aerr := s.rewriteBucket(name, change)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.bucketDoc(updated, wantsACL(r)))
	return nil
}

// rewriteBucket changes a bucket's document in one step.
func (s *Server) rewriteBucket(name string, change func(doc map[string]any) *apiError) (map[string]any, *apiError) {
	var updated map[string]any
	var refused *apiError
	err := s.store.Update(s.bucketLink(name), func(doc map[string]any) error {
		if refused = change(doc); refused != nil {
			return errNoChange
		}
		doc["updated"] = timestamp()
		doc["metageneration"] = bumpString(doc["metageneration"])
		doc["etag"] = etagOf(name + "/" + str(doc["metageneration"]))
		updated = cloneMap(doc)
		return nil
	})
	if refused != nil {
		return nil, refused
	}
	if err != nil {
		if _, aerr := s.loadBucket(name); aerr != nil {
			return nil, aerr
		}
		return nil, internalError(err)
	}
	return updated, nil
}

const (
	day              = 24 * time.Hour
	maxRetention     = 3155760000 // seconds, 100 years
	defaultSoftSecs  = 604800
	softDeleteMin    = 3 * 86400
	softDeleteBefore = 90 * 86400
)

// settleBucket checks the bucket a change would leave, against the one there
// was, and fills in what the service says about it.
func settleBucket(before, doc map[string]any, now time.Time) *apiError {
	if aerr := checkStorageClass(str(doc["storageClass"])); aerr != nil {
		return aerr
	}
	doc["storageClass"] = orDefaultString(str(doc["storageClass"]), "STANDARD")
	doc["versioning"] = orDefault(doc["versioning"], map[string]any{"enabled": false})

	iam := cloneMap(mapOf(doc["iamConfiguration"]))
	iam["uniformBucketLevelAccess"] = orDefault(iam["uniformBucketLevelAccess"], map[string]any{"enabled": false})
	switch str(iam["publicAccessPrevention"]) {
	case "enforced", "inherited":
	case "", "unspecified":
		iam["publicAccessPrevention"] = "inherited"
	default:
		return badRequest("Invalid value %q for publicAccessPrevention: it is enforced or inherited", str(iam["publicAccessPrevention"]))
	}
	uniform := mapOf(iam["uniformBucketLevelAccess"])
	was := mapOf(mapOf(before["iamConfiguration"])["uniformBucketLevelAccess"])
	locked, _ := time.Parse(time.RFC3339, str(was["lockedTime"]))
	switch {
	case uniform["enabled"] != true && was["enabled"] == true && !now.Before(locked):
		return preconditionFailed("Uniform bucket-level access has been on for 90 days and can no longer be turned off")
	case uniform["enabled"] != true:
		iam["uniformBucketLevelAccess"] = map[string]any{"enabled": false}
	case was["enabled"] == true:
		iam["uniformBucketLevelAccess"] = was
	default:
		iam["uniformBucketLevelAccess"] = map[string]any{"enabled": true, "lockedTime": now.Add(90 * day).UTC().Format("2006-01-02T15:04:05.000Z")}
	}
	doc["iamConfiguration"] = iam

	if aerr := settleEncryption(mapOf(before["encryption"]), doc, now); aerr != nil {
		return aerr
	}
	if aerr := checkLifecycle(doc); aerr != nil {
		return aerr
	}
	if aerr := settleRetention(mapOf(before["retentionPolicy"]), doc, now); aerr != nil {
		return aerr
	}
	return settleSoftDelete(mapOf(before["softDeletePolicy"]), doc, now)
}

func settleRetention(old, doc map[string]any, now time.Time) *apiError {
	policy := mapOf(doc["retentionPolicy"])
	period, had := decimalOf(policy["retentionPeriod"]), decimalOf(old["retentionPeriod"])
	locked := old["isLocked"] == true
	if len(policy) == 0 {
		delete(doc, "retentionPolicy")
		if locked {
			return forbidden("The retention policy is locked and cannot be removed")
		}
		return nil
	}
	if period <= 0 || period >= maxRetention {
		return badRequest("The retentionPeriod is a number of seconds, more than 0 and less than %d", maxRetention)
	}
	if locked && period < had {
		return forbidden("Cannot reduce retention duration of a locked Retention Policy")
	}
	next := map[string]any{"retentionPeriod": strconv.FormatInt(period, 10), "effectiveTime": old["effectiveTime"]}
	if period != had {
		next["effectiveTime"] = now.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	if locked {
		next["isLocked"] = true
	}
	doc["retentionPolicy"] = next
	return nil
}

func settleSoftDelete(old, doc map[string]any, now time.Time) *apiError {
	policy := mapOf(doc["softDeletePolicy"])
	secs := int64(defaultSoftSecs)
	if policy["retentionDurationSeconds"] != nil {
		secs = decimalOf(policy["retentionDurationSeconds"])
	}
	if secs != 0 && (secs < softDeleteMin || secs >= softDeleteBefore) {
		return badRequest("The softDeletePolicy keeps objects for 0 seconds, or for %d up to %d", softDeleteMin, softDeleteBefore)
	}
	next := map[string]any{"retentionDurationSeconds": strconv.FormatInt(secs, 10), "effectiveTime": old["effectiveTime"]}
	if next["effectiveTime"] == nil || secs > decimalOf(old["retentionDurationSeconds"]) {
		next["effectiveTime"] = now.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	doc["softDeletePolicy"] = next
	return nil
}

// lockRetentionPolicy makes a bucket's retention policy permanent. The
// metageneration is required, so that nobody locks a policy they have not
// just read.
func (s *Server) lockRetentionPolicy(w http.ResponseWriter, r *http.Request, name string) *apiError {
	if r.URL.Query().Get("ifMetagenerationMatch") == "" {
		return badRequest("Required parameter 'ifMetagenerationMatch' not specified")
	}
	when, aerr := readPreconditions(r.URL.Query(), "if")
	if aerr != nil {
		return aerr
	}
	return s.updateBucket(w, r, name, func(doc map[string]any) *apiError {
		if aerr := when.check(doc); aerr != nil {
			return aerr
		}
		policy := mapOf(doc["retentionPolicy"])
		if policy == nil {
			return badRequest("The bucket %s has no retention policy to lock", name)
		}
		doc["retentionPolicy"] = with(policy, "isLocked", true)
		return nil
	})
}

func (s *Server) deleteBucket(w http.ResponseWriter, r *http.Request, name string) *apiError {
	doc, aerr := s.loadBucket(name)
	if aerr != nil {
		return aerr
	}
	when, aerr := readPreconditions(r.URL.Query(), "if")
	if aerr != nil {
		return aerr
	}
	if aerr := when.check(doc); aerr != nil {
		return aerr
	}
	if s.objects.count(name) > 0 {
		return errorf(http.StatusConflict, "conflict", "FAILED_PRECONDITION", "The bucket you tried to delete is not empty.")
	}
	_, _ = s.store.Delete(s.bucketLink(name))
	s.objects.forget(name)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
