package gcp

import "net/http"

// copyObject is copyTo, rewriteTo and moveTo
// (docs.cloud.google.com/storage/docs/json_api/v1/objects/rewrite, read
// 2026-12-24). A rewrite may be answered in several requests; Nimbus always
// finishes in the first, as the service does for an object that keeps its
// class and its location.
func (s *Server) copyObject(w http.ResponseWriter, r *http.Request, p objectPath, from bucketRules, when preconditions) *apiError {
	q := r.URL.Query()
	source, aerr := readPreconditions(q, "ifSource")
	if aerr != nil {
		return aerr
	}
	to, _, aerr := s.rulesOf(p.destBucket)
	if aerr != nil {
		return aerr
	}
	if p.destName == "" {
		return badRequest("The copy needs a destination object")
	}
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	generation := q.Get("sourceGeneration")
	if p.verb == "moveTo" {
		generation = "" // what moves is the live object
	}
	data, meta, ok := s.objects.version(from.name, p.name, generation)
	if !ok {
		return noSuchObject(from.name, p.name)
	}
	if aerr := source.check(meta); aerr != nil {
		return aerr
	}

	// A move changes no bytes, so its one key is the object's.
	headers := csekSourceHeaders
	if p.verb == "moveTo" && r.Header.Get(csekSourceHeaders+"Key") == "" {
		headers = csekHeaders
	}
	if aerr := s.unseal(r, headers, meta); aerr != nil {
		return aerr
	}

	// With no body the copy is described as the source is, but for its
	// ACL, its holds, its retention and its class; with one, as the body
	// says. A move keeps everything.
	next := body
	if len(body) == 0 || p.verb == "moveTo" {
		next = map[string]any{}
		for field, value := range meta {
			switch field {
			case "acl", "eventBasedHold", "temporaryHold", "retention", "storageClass":
				if p.verb == "moveTo" {
					next[field] = value
				}
			default:
				if writableObjectField(field) {
					next[field] = value
				}
			}
		}
	} else if next["contexts"] == nil && q.Get("dropContextGroups") == "" {
		next["contexts"] = meta["contexts"]
	}
	if aerr := askedACL(r, "destinationPredefinedAcl", "acl", next, to.uniform, false); aerr != nil {
		return aerr
	}
	to.owner = s.ownerOf(r)
	if n := decimalOf(meta["componentCount"]); n > 0 {
		to.components = int(n)
	}
	if aerr := s.mayWriteObject(r, to, p.destName, next); aerr != nil {
		return aerr
	}
	if p.verb == "moveTo" {
		to.seal = sealOf(meta)
	} else if aerr := s.sealWith(r, &to, q.Get("destinationKmsKeyName")); aerr != nil {
		return aerr
	}
	doc, aerr := s.objects.put(to, p.destName, data, next, when.check)
	if aerr != nil {
		return aerr
	}
	if p.verb == "moveTo" {
		if aerr := s.objects.delete(from, p.name, "", func(live map[string]any) *apiError {
			if live["generation"] != meta["generation"] {
				return preconditionFailed("The object %s changed while it was being moved", p.name)
			}
			return nil
		}); aerr != nil {
			return aerr
		}
	}
	shown := s.objectDoc(r, to, doc)
	if p.verb != "rewriteTo" {
		writeJSON(w, http.StatusOK, shown)
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind": "storage#rewriteResponse", "done": true, "resource": shown,
		"totalBytesRewritten": doc["size"], "objectSize": doc["size"],
	})
	return nil
}
