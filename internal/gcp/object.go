package gcp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
)

// Objects, and the three ways a client uploads one.
//
// GCS has one download path and three upload protocols, and a client picks
// between them by size and by whether it is streaming:
//
//   - `uploadType=media`: the body IS the bytes, the name is a query
//     parameter. The simplest, and what a small `gcloud storage cp` uses.
//   - `uploadType=multipart`: a multipart/related body whose first part is
//     the object's JSON metadata and whose second is the bytes. This is
//     what the Terraform provider sends.
//   - `uploadType=resumable`: a POST with the metadata that answers with a
//     session URI in `Location`, then one or more PUTs to that URI carrying
//     `Content-Range`. Each incomplete PUT answers **308** with a `Range`
//     header saying how much arrived. Anything large goes this way.
//
// All three end in the same place: bytes in the object store, one metadata
// document, and `md5Hash` and `crc32c` computed from the content. Those two
// are DIGESTS, not settings -- unlike Azure's Content-MD5, which must never
// be invented, GCS always reports them and a client compares them to decide
// whether an upload needs repeating.

func (s *Server) serveObject(w http.ResponseWriter, r *http.Request, bucket, object string) string {
	// A SIGNED URL carries its own authorization, so it is checked here
	// rather than in the authorization path: it names no principal, there
	// is nothing for `--enforce-iam` to resolve, and it is enforced
	// unconditionally -- the same reasoning a SAS follows on the Azure
	// side and a presigned URL's expiry on the AWS one. A request with no
	// signature is untouched. See signedurl.go.
	if aerr := s.verifySignedURL(r, bucket, object); aerr != nil {
		writeError(w, aerr)
		return "signed URL refused: " + aerr.Message
	}
	if _, aerr := s.loadBucket(bucket); aerr != nil {
		writeError(w, aerr)
		return "storage object: no bucket"
	}
	q := r.URL.Query()
	generation := q.Get("generation")

	switch r.Method {
	case http.MethodGet:
		if object == "" {
			return s.listObjects(w, r, bucket)
		}
		// One path, two answers: `alt=media` returns the BYTES, anything
		// else returns the metadata. A client that wanted metadata and got
		// bytes fails to parse them with no clue why.
		if q.Get("alt") == "media" {
			return s.downloadObject(w, bucket, object, generation)
		}
		return s.getObjectMeta(w, r, bucket, object, generation)

	case http.MethodPost:
		if object != "" {
			writeError(w, badRequest("POST to an object name is not an upload"))
			return "storage object: bad post"
		}
		return s.uploadObject(w, r, bucket)

	case http.MethodPut:
		// A PUT lands here only as a resumable session's data leg.
		return s.resumableChunk(w, r, bucket)

	case http.MethodPatch:
		return s.patchObject(w, r, bucket, object)

	case http.MethodDelete:
		// Deleting an object that is not there SUCCEEDS, which is what
		// makes a destroy idempotent -- the bucket is the thing that
		// refuses, not the object.
		//
		// A delete naming a GENERATION removes that one permanently, which
		// is how a client empties a versioned bucket. Without one, against
		// a versioned bucket, the live generation is ARCHIVED: the object
		// reads 404 and its history is still listable. GCS has no delete
		// marker, so there is no new generation to report -- a real
		// difference from S3 rather than a simplification.
		if generation != "" {
			s.objects.deleteGeneration(bucket, object, generation)
		} else {
			s.objects.delete(bucket, object, s.bucketVersioned(bucket))
		}
		w.WriteHeader(http.StatusNoContent)
		return ""
	}
	writeError(w, notFound("Nimbus does not implement %s on an object yet", r.Method))
	return "storage object " + r.Method
}

// uploadObject handles POST .../o, which is all three upload types.
func (s *Server) uploadObject(w http.ResponseWriter, r *http.Request, bucket string) string {
	q := r.URL.Query()
	switch q.Get("uploadType") {
	case "resumable":
		return s.startResumable(w, r, bucket)
	case "multipart":
		return s.uploadMultipart(w, r, bucket)
	default:
		// `media`, and an upload with no uploadType at all, which some
		// clients send.
		name := q.Get("name")
		if name == "" {
			writeError(w, badRequest("Required parameter 'name' not specified"))
			return "storage upload: no name"
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, maxObject))
		if err != nil {
			writeError(w, badRequest("%v", err))
			return "storage upload: unreadable"
		}
		meta := map[string]any{"contentType": r.Header.Get("Content-Type")}
		return s.storeObject(w, r, bucket, name, data, meta)
	}
}

// uploadMultipart reads multipart/related: metadata first, then bytes.
func (s *Server) uploadMultipart(w http.ResponseWriter, r *http.Request, bucket string) string {
	boundary := boundaryOf(r.Header.Get("Content-Type"))
	if boundary == "" {
		writeError(w, badRequest("a multipart upload needs a boundary, and %q has none",
			r.Header.Get("Content-Type")))
		return "storage upload: no boundary"
	}
	mr := multipart.NewReader(io.LimitReader(r.Body, maxObject), boundary)

	meta := map[string]any{}
	var data []byte
	for i := 0; ; i++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeError(w, badRequest("reading the upload: %v", err))
			return "storage upload: bad multipart"
		}
		body, err := io.ReadAll(part)
		part.Close()
		if err != nil {
			writeError(w, badRequest("reading the upload: %v", err))
			return "storage upload: bad part"
		}
		// The FIRST part is the metadata and the second is the content --
		// by order, not by name: the parts of a multipart/related upload
		// carry no names at all.
		if i == 0 {
			_ = json.Unmarshal(body, &meta)
			continue
		}
		data = body
		if ct := part.Header.Get("Content-Type"); ct != "" && meta["contentType"] == nil {
			meta["contentType"] = ct
		}
	}
	name := str(meta["name"])
	if name == "" {
		name = r.URL.Query().Get("name")
	}
	if name == "" {
		writeError(w, badRequest("Required parameter 'name' not specified"))
		return "storage upload: no name"
	}
	return s.storeObject(w, r, bucket, name, data, meta)
}

// startResumable answers with the session URI a client then PUTs to.
//
// The URI goes in the `Location` header and carries an `upload_id`; the
// client treats it as opaque, which is what lets Nimbus point it back at
// its own port.
func (s *Server) startResumable(w http.ResponseWriter, r *http.Request, bucket string) string {
	var meta map[string]any
	if err := readJSON(r, &meta); err != nil {
		writeError(w, badRequest("%v", err))
		return "storage resumable: bad metadata"
	}
	if meta == nil {
		meta = map[string]any{}
	}
	name := str(meta["name"])
	if name == "" {
		name = r.URL.Query().Get("name")
	}
	if name == "" {
		writeError(w, badRequest("Required parameter 'name' not specified"))
		return "storage resumable: no name"
	}
	if ct := r.Header.Get("X-Upload-Content-Type"); ct != "" && meta["contentType"] == nil {
		meta["contentType"] = ct
	}
	if denial := s.mayOverwrite(r, bucket, name); denial != nil {
		writeError(w, denial) // before the client sends all its bytes
		return "denied: storage.objects.delete, to overwrite " + bucket + "/" + name
	}
	id := s.objects.newUpload(bucket, name, meta)
	w.Header().Set("Location", fmt.Sprintf("%s/upload/storage/v1/b/%s/o?uploadType=resumable&upload_id=%s",
		s.base(), bucket, id))
	writeJSON(w, http.StatusOK, map[string]any{})
	return ""
}

// resumableChunk takes one PUT of a session.
//
// An incomplete chunk answers **308 Resume Incomplete** with a `Range`
// header of the bytes held so far; the final one answers 200 with the
// object. A client that is told 200 too early stops sending and the object
// is silently truncated.
func (s *Server) resumableChunk(w http.ResponseWriter, r *http.Request, bucket string) string {
	id := r.URL.Query().Get("upload_id")
	up := s.objects.upload(id)
	if up == nil {
		writeError(w, notFound("No such upload session: %s", id))
		return "storage resumable: no session"
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxObject))
	if err != nil {
		writeError(w, badRequest("%v", err))
		return "storage resumable: unreadable"
	}

	total, complete := parseContentRange(r.Header.Get("Content-Range"), len(data))
	up.data = append(up.data, data...)
	if !complete && total >= 0 && int64(len(up.data)) < total {
		// 308, and the Range header is INCLUSIVE of both ends: bytes 0-99
		// means a hundred bytes.
		w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(up.data)-1))
		w.Header().Set("X-Range-MD5", "")
		w.WriteHeader(308)
		return ""
	}
	s.objects.finishUpload(id)
	return s.storeObject(w, r, bucket, up.name, up.data, up.meta)
}

// parseContentRange reads `bytes {start}-{end}/{total}`, where the total
// may be `*` while the client still does not know it.
func parseContentRange(header string, chunk int) (total int64, complete bool) {
	if header == "" {
		// No Content-Range at all means the whole object in one PUT.
		return int64(chunk), true
	}
	spec := strings.TrimPrefix(header, "bytes ")
	_, size, ok := strings.Cut(spec, "/")
	if !ok || size == "*" {
		return -1, false
	}
	n, err := strconv.ParseInt(size, 10, 64)
	if err != nil {
		return -1, false
	}
	return n, false
}

// storeObject is where all three upload paths end.
func (s *Server) storeObject(w http.ResponseWriter, r *http.Request, bucket, name string, data []byte, meta map[string]any) string {
	if denial := s.mayOverwrite(r, bucket, name); denial != nil {
		writeError(w, denial)
		return "denied: storage.objects.delete, to overwrite " + bucket + "/" + name
	}
	doc, aerr := s.objects.put(s, bucket, name, data, meta, s.bucketVersioned(bucket))
	if aerr != nil {
		writeError(w, aerr)
		return "storage upload: " + aerr.Message
	}
	writeJSON(w, http.StatusOK, s.relinked(r, doc))
	return ""
}

// bucketVersioned reads versioning.enabled off the bucket.
//
// Read per request rather than cached: the provider's
// google_storage_bucket is a separate resource from its objects, so
// versioning can be turned on between two writes in one apply.
func (s *Server) bucketVersioned(bucket string) bool {
	doc, aerr := s.loadBucket(bucket)
	if aerr != nil {
		return false
	}
	v, _ := doc["versioning"].(map[string]any)
	enabled, _ := v["enabled"].(bool)
	return enabled
}

func (s *Server) getObjectMeta(w http.ResponseWriter, r *http.Request, bucket, name, generation string) string {
	_, doc, ok := readGeneration(s.objects, bucket, name, generation)
	if !ok {
		writeError(w, errorf(http.StatusNotFound, "notFound", "NOT_FOUND",
			"No such object: %s/%s", bucket, name))
		return "storage object: not found"
	}
	writeJSON(w, http.StatusOK, s.relinked(r, doc))
	return ""
}

func (s *Server) downloadObject(w http.ResponseWriter, bucket, name, generation string) string {
	data, doc, ok := readGeneration(s.objects, bucket, name, generation)
	if !ok {
		writeError(w, errorf(http.StatusNotFound, "notFound", "NOT_FOUND",
			"No such object: %s/%s", bucket, name))
		return "storage object: not found"
	}
	ct := str(doc["contentType"])
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("ETag", str(doc["etag"]))
	// The hashes travel on the download too, in the header a client checks
	// against what it read.
	w.Header().Set("X-Goog-Hash", "crc32c="+str(doc["crc32c"])+",md5="+str(doc["md5Hash"]))
	w.Header().Set("X-Goog-Generation", str(doc["generation"]))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return ""
}

func (s *Server) listObjects(w http.ResponseWriter, r *http.Request, bucket string) string {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	delimiter := q.Get("delimiter")

	// versions=true lists ARCHIVED generations as well as live ones, each
	// carrying the timeDeleted that says it is archived. This is the call
	// the provider makes inside its force_destroy loop -- measured -- so
	// answering it with only the live objects left a versioned bucket
	// impossible to destroy once it really had a history.
	if q.Get("versions") == "true" {
		return s.listGenerations(w, r, bucket, prefix, delimiter)
	}

	var items []map[string]any
	prefixes := map[string]bool{}
	for _, name := range sortedNames(s.objects.names(bucket)) {
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			continue
		}
		// A delimiter turns a flat key space into a listing with folders:
		// everything up to the next delimiter after the prefix collapses
		// into prefixes[]. An object name is not a path, but this is how a
		// client draws one.
		if delimiter != "" {
			rest := strings.TrimPrefix(name, prefix)
			if i := strings.Index(rest, delimiter); i >= 0 {
				prefixes[prefix+rest[:i+len(delimiter)]] = true
				continue
			}
		}
		if doc, ok := s.objects.meta(bucket, name); ok {
			items = append(items, doc)
		}
	}
	out := map[string]any{"kind": "storage#objects"}
	if len(items) > 0 {
		out["items"] = s.relinkedAll(r, items)
	}
	if len(prefixes) > 0 {
		var list []string
		for p := range prefixes {
			list = append(list, p)
		}
		out["prefixes"] = sortedNames(list)
	}
	writeJSON(w, http.StatusOK, out)
	return ""
}

func (s *Server) patchObject(w http.ResponseWriter, r *http.Request, bucket, name string) string {
	var patch map[string]any
	if err := readJSON(r, &patch); err != nil {
		writeError(w, badRequest("%v", err))
		return "storage object patch: bad body"
	}
	doc, ok := s.objects.patchMeta(bucket, name, patch)
	if !ok {
		writeError(w, errorf(http.StatusNotFound, "notFound", "NOT_FOUND",
			"No such object: %s/%s", bucket, name))
		return "storage object patch: not found"
	}
	writeJSON(w, http.StatusOK, s.relinked(r, doc))
	return ""
}

// boundaryOf reads the boundary out of a Content-Type, leniently.
//
// `gcloud storage cp` sends
//
//	multipart/related; boundary='===============1505451749338133828=='
//
// with the boundary in SINGLE quotes. RFC 2045 allows a bare token or a
// double-quoted string and nothing else, so `mime.ParseMediaType` refuses
// it outright -- "mime: invalid media parameter" -- and the upload fails
// with an error that blames the request rather than the quoting. The same
// shape of problem as `az deployment` splicing a template into a body and
// calling it JSON: the client is what it is, and a local emulator that
// only accepts the standard spelling does not work with the standard
// tools.
//
// So: try the strict parser first, and fall back to reading the parameter
// by hand and stripping whichever quotes are around it.
func boundaryOf(contentType string) string {
	if _, params, err := mime.ParseMediaType(contentType); err == nil {
		if b := params["boundary"]; b != "" {
			return b
		}
	}
	for _, part := range strings.Split(contentType, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "boundary") {
			continue
		}
		value = strings.TrimSpace(value)
		// Only a MATCHING pair is stripped: a boundary legitimately ends
		// in "==", and trimming those would corrupt it.
		for _, q := range []string{"'", "\""} {
			if len(value) >= 2 && strings.HasPrefix(value, q) && strings.HasSuffix(value, q) {
				return value[1 : len(value)-1]
			}
		}
		return value
	}
	return ""
}

// base64MD5 is how GCS reports md5Hash: base64 of the raw digest, not hex.
func base64MD5(sum []byte) string { return base64.StdEncoding.EncodeToString(sum) }

// readGeneration is the live generation, or a named one. One helper rather
// than a branch at each call site, because the metadata read and the
// download ask the same question and a generation is legal on both.
func readGeneration(store *objectStore, bucket, name, generation string) ([]byte, map[string]any, bool) {
	if generation == "" {
		return store.get(bucket, name)
	}
	return store.getGeneration(bucket, name, generation)
}

// listGenerations answers GET .../o?versions=true: every generation of
// every matching object, oldest first within a name.
//
// A separate function rather than a flag threaded through listObjects,
// because the two answer different questions and the delimiter means
// something slightly different in each -- a prefix collapsed here stands
// for generations, not objects.
func (s *Server) listGenerations(w http.ResponseWriter, r *http.Request, bucket, prefix, delimiter string) string {
	var items []map[string]any
	prefixes := map[string]bool{}
	for _, doc := range s.objects.generations(bucket) {
		name := str(doc["name"])
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			continue
		}
		if delimiter != "" {
			rest := strings.TrimPrefix(name, prefix)
			if i := strings.Index(rest, delimiter); i >= 0 {
				prefixes[prefix+rest[:i+len(delimiter)]] = true
				continue
			}
		}
		items = append(items, doc)
	}
	out := map[string]any{"kind": "storage#objects"}
	if len(items) > 0 {
		out["items"] = s.relinkedAll(r, items)
	}
	if len(prefixes) > 0 {
		var list []string
		for p := range prefixes {
			list = append(list, p)
		}
		out["prefixes"] = sortedNames(list)
	}
	writeJSON(w, http.StatusOK, out)
	return ""
}
