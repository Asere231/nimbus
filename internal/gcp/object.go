package gcp

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Objects: the JSON API at /storage/v1/b/{bucket}/o. Uploads are in
// object_upload.go, downloads in object_download.go, listings in
// object_list.go, and what refuses a write in object_rules.go.

// objectPath is an object's address, read from the ESCAPED path. An object's
// name is one segment there, with its own slashes as %2F, which is the only
// thing that tells the object "a/compose" from the verb on the object "a".
// A name sent with bare slashes is accepted where nothing else can be meant.
type objectPath struct {
	bucket string
	name   string
	verb   string // compose, restore, rewriteTo, copyTo or acl
	// What a copy is to be written as.
	destBucket, destName string
	entity               string // of an ACL entry
}

func objectPathOf(r *http.Request) (objectPath, bool) {
	raw := r.URL.EscapedPath()
	_, rest, ok := strings.Cut(raw, "/b/")
	if !ok {
		return objectPath{}, false
	}
	bucket, rest, _ := strings.Cut(rest, "/")
	p := objectPath{bucket: unescapeSegment(bucket)}
	if rest == "o" || rest == "o/" {
		return p, true
	}
	rest, ok = strings.CutPrefix(rest, "o/")
	if !ok {
		return p, false
	}
	segs := strings.Split(rest, "/")
	n := len(segs)
	if n >= 2 && segs[1] == "acl" && n <= 3 {
		p.verb, p.name = "acl", unescapeSegment(segs[0])
		if n == 3 {
			p.entity = unescapeSegment(segs[2])
		}
		return p, true
	}
	if r.Method == http.MethodPost {
		if last := segs[n-1]; n >= 2 && (last == "compose" || last == "restore") {
			p.verb, p.name = last, decodeSegments(segs[:n-1])
			return p, true
		}
		for i := 1; i+2 < n; i++ {
			if segs[i] == "moveTo" && segs[i+1] == "o" {
				p.verb, p.name = "moveTo", decodeSegments(segs[:i])
				p.destBucket, p.destName = p.bucket, decodeSegments(segs[i+2:])
				return p, true
			}
			if (segs[i] == "rewriteTo" || segs[i] == "copyTo") && segs[i+1] == "b" && i+4 < n && segs[i+3] == "o" {
				p.verb, p.name = segs[i], decodeSegments(segs[:i])
				p.destBucket, p.destName = unescapeSegment(segs[i+2]), decodeSegments(segs[i+4:])
				return p, true
			}
		}
	}
	p.name = decodeSegments(segs)
	return p, true
}

func (s *Server) serveObject(w http.ResponseWriter, r *http.Request, p objectPath) string {
	rules, _, aerr := s.rulesOf(p.bucket)
	rules.owner = s.ownerOf(r)
	note := ""
	if aerr == nil {
		note, aerr = s.objectRequest(w, r, p, rules)
	}
	if aerr != nil {
		writeError(w, aerr)
		return "storage object: " + aerr.Message
	}
	return note
}

func (s *Server) objectRequest(w http.ResponseWriter, r *http.Request, p objectPath, rules bucketRules) (string, *apiError) {
	q := r.URL.Query()
	when, aerr := readPreconditions(q, "if")
	if aerr != nil {
		return "", aerr
	}
	uploading := strings.HasPrefix(r.URL.Path, "/upload/")
	switch {
	case p.verb == "acl":
		return "", s.serveACL(w, r, aclKind{collection: "acl", bucket: p.bucket, object: p.name, generation: q.Get("generation")}, p.entity)
	case p.verb == "rewriteTo" || p.verb == "copyTo" || p.verb == "moveTo":
		return "", s.copyObject(w, r, p, rules, when)
	case p.verb == "restore":
		return "", s.restoreObject(w, r, p, rules, when)
	case uploading && p.name == "":
		return "", s.serveUpload(w, r, rules, when)
	case p.name == "" && r.Method == http.MethodGet:
		return "", s.listObjects(w, r, rules)
	case p.name == "":
		return "", badRequest("An object is created by an upload, under /upload/storage/v1")
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		return "", s.getObject(w, r, rules, p.name, when)
	case r.Method == http.MethodPost:
		return "", badRequest("POST to an object name is not an upload")
	case r.Method == http.MethodPatch || r.Method == http.MethodPut:
		return "", s.updateObject(w, r, rules, p.name, when)
	case r.Method == http.MethodDelete:
		if aerr := s.objects.delete(rules, p.name, q.Get("generation"), when.check); aerr != nil {
			return "", aerr
		}
		w.WriteHeader(http.StatusNoContent)
		return "", nil
	}
	return "", notFound("Nimbus does not implement %s on an object yet", r.Method)
}

// mayAlso is a permission a request needs besides the one its path asks for,
// decided where the request has been read far enough to know.
func (s *Server) mayAlso(r *http.Request, permission, resource string) *apiError {
	if !s.cfg.EnforceIAM {
		return nil
	}
	p := s.resolvePrincipal(r)
	if p.Unrestricted {
		return nil
	}
	denial, _ := s.mayDo(r, p, permission, resource)
	return denial
}

// objectDoc is an object as this client is shown it: its links lead back to
// where it asked, and what is worked out from the bucket is filled in.
func (s *Server) objectDoc(r *http.Request, b bucketRules, meta map[string]any) map[string]any {
	doc := dropPrivate(cloneMap(meta))
	if meta["eventBasedHold"] != true {
		if until := b.protectedUntil(meta); !until.IsZero() {
			doc["retentionExpirationTime"] = until.UTC().Format("2006-01-02T15:04:05.000Z")
		}
	}
	if s.unseal(r, csekHeaders, meta) != nil {
		withoutHashes(doc)
	}
	delete(doc, "acl")
	if wantsACL(r) && !b.uniform {
		k := aclKind{collection: "acl", bucket: b.name, object: str(meta["name"]), generation: str(meta["generation"])}
		doc["acl"] = s.aclDocs(k, b.objectACL(meta))
		doc["owner"] = map[string]any{"entity": orDefaultString(str(meta[objectOwner]), teamOwners)}
	}
	return s.relinked(r, doc)
}

func (s *Server) getObject(w http.ResponseWriter, r *http.Request, b bucketRules, name string, when preconditions) *apiError {
	q := r.URL.Query()
	if q.Get("softDeleted") == "true" {
		for _, meta := range s.objects.generations(b.name, true) {
			if str(meta["name"]) == name && str(meta["generation"]) == q.Get("generation") {
				writeJSON(w, http.StatusOK, s.objectDoc(r, b, meta))
				return nil
			}
		}
		return noSuchObject(b.name, name)
	}
	data, meta, ok := s.objects.version(b.name, name, q.Get("generation"))
	if !ok {
		return noSuchObject(b.name, name)
	}
	if aerr := when.check(meta); aerr != nil {
		return aerr
	}
	if aerr := matchETag(r, str(meta["etag"])); aerr != nil {
		return aerr
	}
	if q.Get("alt") == "media" {
		if aerr := s.unseal(r, csekHeaders, meta); aerr != nil {
			return aerr
		}
		return serveContent(w, r, data, meta)
	}
	if given, aerr := suppliedKey(r, csekHeaders); aerr != nil {
		return aerr
	} else if given != "" {
		if aerr := s.unseal(r, csekHeaders, meta); aerr != nil {
			return aerr
		}
	}
	w.Header().Set("ETag", str(meta["etag"]))
	writeJSON(w, http.StatusOK, s.objectDoc(r, b, meta))
	return nil
}

// matchETag honours If-Match and If-None-Match on a read.
func matchETag(r *http.Request, etag string) *apiError {
	has := func(header string) bool {
		for _, one := range strings.Split(r.Header.Get(header), ",") {
			if one = strings.Trim(strings.TrimSpace(one), `"`); one == "*" || one == etag {
				return true
			}
		}
		return false
	}
	if r.Header.Get("If-Match") != "" && !has("If-Match") {
		return preconditionFailed("The object's ETag is not the one asked for.")
	}
	if r.Header.Get("If-None-Match") != "" && has("If-None-Match") {
		return errorf(http.StatusNotModified, "notModified", "FAILED_PRECONDITION", "Not Modified")
	}
	return nil
}

// updateObject changes an object's metadata. A PATCH merges and a PUT
// replaces every field a client may write.
func (s *Server) updateObject(w http.ResponseWriter, r *http.Request, b bucketRules, name string, when preconditions) *apiError {
	var change map[string]any
	if err := readJSON(r, &change); err != nil {
		return badRequest("%v", err)
	}
	q := r.URL.Query()
	if change["retention"] != nil {
		if aerr := s.mayAlso(r, "storage.objects.setRetention", b.name+"/"+name); aerr != nil {
			return aerr
		}
	}
	if change == nil {
		change = map[string]any{}
	}
	if aerr := askedACL(r, "predefinedAcl", "acl", change, b.uniform, false); aerr != nil {
		return aerr
	}
	if change["acl"] != nil {
		if aerr := s.mayAlso(r, "storage.objects.setIamPolicy", b.name+"/"+name); aerr != nil {
			return aerr
		}
	}
	override := q.Get("overrideUnlockedRetention") == "true"
	if override {
		if aerr := s.mayAlso(r, "storage.objects.overrideUnlockedRetention", b.name+"/"+name); aerr != nil {
			return aerr
		}
	}
	meta, aerr := s.objects.change(b.name, name, q.Get("generation"), func(before map[string]any) (map[string]any, *apiError) {
		if aerr := when.check(before); aerr != nil {
			return nil, aerr
		}
		after := cloneMap(before)
		if r.Method == http.MethodPut {
			for field := range before {
				if writableObjectField(field) && field != "storageClass" && field != "acl" && field != "customTime" {
					delete(after, field)
				}
			}
		}
		for field, value := range change {
			// An object's class changes by rewriting it.
			if writableObjectField(field) && field != "storageClass" {
				mergeField(after, field, value)
			}
		}
		if aerr := customTimeRises(before, after); aerr != nil {
			return nil, aerr
		}
		now := time.Now()
		if aerr := b.changeRetention(before, after, override, now); aerr != nil {
			return nil, aerr
		}
		if before["eventBasedHold"] == true && after["eventBasedHold"] != true {
			after[retainedFrom] = now.UTC().Format(time.RFC3339Nano)
		}
		after["updated"] = timestamp()
		after["metageneration"] = bumpString(before["metageneration"])
		return after, nil
	})
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.objectDoc(r, b, meta))
	return nil
}

// customTimeRises keeps an object's custom time once it is set: it "cannot be
// removed and cannot be set to an earlier datetime".
func customTimeRises(before, after map[string]any) *apiError {
	was, set := parsedTime(before["customTime"])
	now, ok := parsedTime(after["customTime"])
	switch {
	case after["customTime"] != nil && !ok:
		return badRequest("Invalid value for customTime: %s", str(after["customTime"]))
	case set && (!ok || now.Before(was)):
		return badRequest("The customTime of an object cannot be removed or set to an earlier time")
	}
	return nil
}

func parsedTime(v any) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, str(v))
	return t, err == nil
}

// ownerOf is the entity that owns what this request makes. With no identity
// of its own that is the project's owners.
func (s *Server) ownerOf(r *http.Request) string {
	if p := s.resolvePrincipal(r); !p.Unrestricted && isMember(p.ID) {
		return s.entityOf(p.ID)
	}
	return teamOwners
}

// mergeField applies one field of a JSON merge patch: null removes it, an
// object merges into the one that is there, anything else replaces it.
func mergeField(doc map[string]any, field string, value any) {
	if value == nil {
		delete(doc, field)
		return
	}
	in, ok := value.(map[string]any)
	if !ok {
		doc[field] = value
		return
	}
	merged := cloneMap(mapOf(doc[field]))
	for k, v := range in {
		mergeField(merged, k, v)
	}
	doc[field] = merged
}

func (s *Server) restoreObject(w http.ResponseWriter, r *http.Request, p objectPath, b bucketRules, when preconditions) *apiError {
	generation := r.URL.Query().Get("generation")
	if generation == "" {
		return badRequest("Required parameter 'generation' not specified")
	}
	if aerr := s.mayAlso(r, "storage.objects.create", b.name+"/"+p.name); aerr != nil {
		return aerr
	}
	if aerr := s.mayOverwrite(r, b.name, p.name); aerr != nil {
		return aerr
	}
	meta, aerr := s.objects.restore(b, p.name, generation, r.URL.Query().Get("copySourceAcl") == "true", when.check)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.objectDoc(r, b, meta))
	return nil
}

func decodeSegments(segs []string) string {
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		out = append(out, unescapeSegment(seg))
	}
	return strings.Join(out, "/")
}

func unescapeSegment(seg string) string {
	if decoded, err := url.PathUnescape(seg); err == nil {
		return decoded
	}
	return seg
}
