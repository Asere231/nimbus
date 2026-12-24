package gcp

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Cloud Storage over the JSON API.
//
// Buckets are `core.Resource`s; objects are not -- there can be thousands
// of them and their names are case-sensitive, while the store's keys are
// not. That is the same split S3 got in Milestone 7, for the same two
// reasons.
//
// The JSON API addresses everything by path (`/storage/v1/b/{bucket}`), so
// unlike Azure's blob endpoint no bucket name ever becomes a hostname, and
// nothing here needs TLS or DNS.

func (s *Server) serveStorage(w http.ResponseWriter, r *http.Request, parts []string) string {
	// parts: storage / v1 / b [/ {bucket} [/ o [/ {object}]]]
	if len(parts) == 5 && parts[2] == "projects" && parts[4] == "serviceAccount" && r.Method == http.MethodGet {
		// The identity a notification is published as, which a
		// configuration grants the topic to.
		writeJSON(w, http.StatusOK, map[string]any{"kind": "storage#serviceAccount", "email_address": storageAgent()})
		return ""
	}
	if len(parts) < 3 || parts[0] != "storage" || parts[2] != "b" {
		writeError(w, notFound("Nimbus does not implement %s %s yet", r.Method, r.URL.Path))
		return "storage " + r.URL.Path
	}
	rest := parts[3:]

	switch {
	case len(rest) == 0 && r.Method == http.MethodGet:
		return s.bucketAnswer(w, s.listBuckets(w, r))
	case len(rest) == 0 && r.Method == http.MethodPost:
		return s.createBucket(w, r)
	case len(rest) == 1 && r.Method == http.MethodGet:
		return s.bucketAnswer(w, s.getBucket(w, r, rest[0]))
	case len(rest) == 1 && (r.Method == http.MethodPatch || r.Method == http.MethodPut):
		return s.bucketAnswer(w, s.changeBucket(w, r, rest[0]))
	case len(rest) == 1 && r.Method == http.MethodDelete:
		return s.bucketAnswer(w, s.deleteBucket(w, r, rest[0]))
	}

	// A bucket's own IAM policy, and a FOURTH convention for IAM in one
	// cloud. Pub/Sub and Cloud Run use colon verbs on the resource
	// (`:setIamPolicy`), resourcemanager uses one on the project, and
	// Cloud Storage uses a SUB-RESOURCE with the HTTP method carrying
	// the verb: GET /b/{b}/iam reads, PUT writes, POST /b/{b}/iam/
	// testPermissions asks. Its body is the Policy object itself rather
	// than {"policy": {...}}, which policyFromRequest absorbs.
	if len(rest) == 2 && rest[1] == "iam" {
		return s.bucketIAM(w, r, rest[0])
	}
	if len(rest) == 3 && rest[1] == "iam" && rest[2] == "testPermissions" {
		// The permissions are a repeated QUERY parameter here, not a
		// body -- the one place GCP asks this question with a GET-shaped
		// request.
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":        "storage#testIamPermissionsResponse",
			"permissions": s.heldPermissions(r, rest[0], r.URL.Query()["permissions"]),
		})
		return ""
	}

	// Anywhere Caches, which matter far more than they look.
	//
	// The provider asks for them INSIDE its force_destroy loop, and its own
	// code breaks out of that loop if the call errors -- so a 404 here does
	// not produce a 404 anywhere the user can see it. It silently skips
	// deleting the bucket's objects, and the destroy then fails on our own
	// "bucket is not empty" with nothing to connect the two. Measured
	// against google 6.50.0: the provider listed the object and deleted the
	// bucket without ever trying to delete the object.
	//
	// Nimbus emulates no caches, so the honest answer is an empty list --
	// and an empty list is also what keeps force_destroy working. This is
	// the S3 sub-resource lesson in its most expensive form yet: it is not
	// enough for an unimplemented sub-resource to fail politely.
	// `gcloud storage rm -r` asks for managed folders the same way, and gives
	// up on a 404 with the bucket and everything in it still there.
	if len(rest) == 2 && rest[0] != "" && r.Method == http.MethodGet && (rest[1] == "anywhereCaches" || rest[1] == "managedFolders") {
		writeJSON(w, http.StatusOK, map[string]any{
			"kind": "storage#" + rest[1], "items": []any{},
		})
		return ""
	}

	// `gcloud storage cp` asks for this before it uploads anything, to
	// decide whether the bucket is hierarchical. Measured; a 404 does not
	// stop the upload, but it puts a red line in the activity feed for
	// something that is working.
	if len(rest) == 2 && rest[1] == "storageLayout" && r.Method == http.MethodGet {
		return s.storageLayout(w, rest[0])
	}

	// Object paths. The object name may itself contain slashes, which is
	// why it is rejoined rather than read as one segment -- "img/logo.svg"
	// is one object, not two.
	if len(rest) >= 2 && rest[1] == "o" {
		p, ok := objectPathOf(r)
		if !ok {
			writeError(w, badRequest("Invalid object path %s", r.URL.Path))
			return "storage object: bad path"
		}
		if p.verb == "compose" {
			return s.composeObject(w, r, p.bucket, p.name)
		}
		return s.serveObject(w, r, p)
	}
	if (len(rest) == 2 || len(rest) == 3) && (rest[1] == "acl" || rest[1] == "defaultObjectAcl") {
		return s.bucketAnswer(w, s.serveACL(w, r, aclKind{collection: rest[1], bucket: rest[0]}, partAt(rest, 2)))
	}
	if (len(rest) == 2 || len(rest) == 3) && rest[1] == "notificationConfigs" {
		return s.bucketAnswer(w, s.serveNotifications(w, r, rest[0], partAt(rest, 2)))
	}
	if len(rest) == 2 && rest[1] == "lockRetentionPolicy" && r.Method == http.MethodPost {
		return s.bucketAnswer(w, s.lockRetentionPolicy(w, r, rest[0]))
	}

	// A resumable upload session: /storage/v1/b/{b}/o with upload_id.
	writeError(w, notFound("Nimbus does not implement %s %s yet", r.Method, r.URL.Path))
	return "storage " + r.Method + " " + r.URL.Path
}

// --- buckets ---------------------------------------------------------------

func (s *Server) loadBucket(name string) (map[string]any, *apiError) {
	res, err := s.store.Get(s.bucketLink(name))
	if err != nil || res.Type != TypeBucket {
		return nil, errorf(http.StatusNotFound, "notFound", "NOT_FOUND",
			"The specified bucket does not exist.")
	}
	var doc map[string]any
	if err := json.Unmarshal(res.Body, &doc); err != nil {
		return nil, internalError(err)
	}
	return doc, nil
}

// fillBucket adds everything a client reads back off a bucket.
//
// Extracted because Nimbus creates one for itself -- the bucket that holds
// the source archives `gcloud functions deploy` uploads -- and a bucket that
// was filled differently from one a client asked for would read differently,
// which is the sort of divergence nothing notices until a plan will not
// settle.
func (s *Server) fillBucket(body map[string]any, name string) {
	body["kind"] = "storage#bucket"
	body["id"] = name
	body["name"] = name
	body["selfLink"] = s.bucketLink(name)
	body["projectNumber"] = DefaultProjectNumber
	body["metageneration"] = "1"
	body["location"] = strings.ToUpper(orDefaultString(str(body["location"]), "US"))
	body["locationType"] = "multi-region"
	body["storageClass"] = orDefaultString(str(body["storageClass"]), "STANDARD")
	body["timeCreated"] = orDefault(body["timeCreated"], timestamp())
	body["updated"] = timestamp()
	body["etag"] = etagOf(name)
	body["versioning"] = orDefault(body["versioning"], map[string]any{"enabled": false})
	if body["iamConfiguration"] == nil {
		_ = settleBucket(map[string]any{}, body, time.Now())
	}
}

func (s *Server) saveBucket(doc map[string]any) *apiError {
	name := str(doc["name"])
	body, err := json.Marshal(doc)
	if err != nil {
		return internalError(err)
	}
	s.store.Put(&core.Resource{
		Cloud: "gcp", ID: s.bucketLink(name), Type: TypeBucket, Name: name,
		ParentID: s.projectSelfLink(), Location: str(doc["location"]),
		Backing: "real", Body: body,
	})
	return nil
}

func (s *Server) createBucket(w http.ResponseWriter, r *http.Request) string {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, badRequest("%v", err))
		return "storage create: bad body"
	}
	name := str(body["name"])
	if name == "" {
		writeError(w, badRequest("Required field 'name' not specified"))
		return "storage create: no name"
	}
	if s.store.Exists(s.bucketLink(name)) {
		// GCS's own wording, and a 409: the provider reads this to tell
		// "already yours" from "taken by somebody else".
		writeError(w, errorf(http.StatusConflict, "conflict", "ALREADY_EXISTS",
			"You already own this bucket. Please select another name."))
		return "storage create: exists"
	}

	if r.URL.Query().Get("enableObjectRetention") == "true" {
		if aerr := s.mayAlso(r, "storage.buckets.enableObjectRetention", name); aerr != nil {
			writeError(w, aerr)
			return "storage create: " + aerr.Message
		}
		body["objectRetention"] = map[string]any{"mode": "Enabled"}
	} else {
		delete(body, "objectRetention") // the query's to say, and no other's
	}
	full := body["acl"] != nil || body["defaultObjectAcl"] != nil || r.URL.Query().Get("projection") == "full"
	aerr := s.mayDefaultTo(body, str(body["location"]))
	if aerr == nil {
		aerr = settleBucket(map[string]any{}, body, time.Now())
	}
	if aerr == nil {
		aerr = s.settleBucketACL(r, body, body)
	}
	if aerr != nil {
		writeError(w, aerr)
		return "storage create: " + aerr.Message
	}
	s.fillBucket(body, name)

	if aerr := s.saveBucket(body); aerr != nil {
		writeError(w, aerr)
		return "storage create: " + aerr.Message
	}
	writeJSON(w, http.StatusOK, s.bucketDoc(body, full))
	return ""
}

// storageLayout says the bucket is a flat one. A hierarchical namespace
// bucket is a different product with folder operations of its own, and
// Nimbus does not emulate it -- saying so plainly is what keeps a client
// from trying.
func (s *Server) storageLayout(w http.ResponseWriter, name string) string {
	if _, aerr := s.loadBucket(name); aerr != nil {
		writeError(w, aerr)
		return "storage layout: no bucket"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind":                  "storage#storageLayout",
		"bucket":                name,
		"location":              "US",
		"locationType":          "multi-region",
		"hierarchicalNamespace": map[string]any{"enabled": false},
		"customPlacementConfig": map[string]any{},
	})
	return ""
}

func orDefaultString(have, fallback string) string {
	if have == "" {
		return fallback
	}
	return have
}

// bumpString increments a number that lives on the wire as a string.
func bumpString(v any) string {
	n, _ := strconv.ParseInt(str(v), 10, 64)
	return strconv.FormatInt(n+1, 10)
}

// sortedNames is a stable listing order, so two reads of a bucket agree and
// a client paging through sees each object once.
func sortedNames(names []string) []string {
	sort.Strings(names)
	return names
}

// bucketIAM serves GET and PUT on /b/{bucket}/iam.
func (s *Server) bucketIAM(w http.ResponseWriter, r *http.Request, name string) string {
	place := bucketPolicyPlace(s.bucketLink(name))
	if _, aerr := s.loadBucket(name); aerr != nil {
		writeError(w, aerr)
		return "no such bucket"
	}
	var out map[string]any
	switch r.Method {
	case http.MethodGet:
		out = s.policyFor(r, place)
	case http.MethodPut, http.MethodPost:
		policy, aerr := policyFromRequest(r)
		if aerr == nil {
			delete(policy, "kind")
			delete(policy, "resourceId")
			out, aerr = s.writePolicy(place, policy)
		}
		if aerr != nil {
			writeError(w, aerr)
			return "bucket iam: " + aerr.Message
		}
	default:
		writeError(w, notFound("Nimbus does not implement %s on a bucket's IAM policy", r.Method))
		return "bucket iam " + r.Method
	}
	out["kind"] = "storage#policy"
	out["resourceId"] = "projects/_/buckets/" + name
	writeJSON(w, http.StatusOK, out)
	return ""
}
