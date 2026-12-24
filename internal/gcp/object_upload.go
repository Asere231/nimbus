package gcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Uploads. A client picks the protocol by size, and all three have to work:
//
//   - media: the body is the bytes and the name is in the query;
//   - multipart: a multipart/related body whose FIRST part is the metadata
//     and whose second is the content;
//   - resumable: a POST that answers a session in Location, then PUTs with a
//     Content-Range. Every chunk but the last answers 308 with a Range naming
//     the bytes held so far, and a 200 too early makes the client stop.

// readUpload reads a body whole. One byte past the limit is asked for, so
// that a body too large is refused and not cut.
func readUpload(r io.Reader) ([]byte, *apiError) {
	data, err := io.ReadAll(io.LimitReader(r, maxObject+1))
	if err != nil {
		return nil, badRequest("reading the upload: %v", err)
	}
	if len(data) > maxObject {
		return nil, tooLarge()
	}
	return data, nil
}

func tooLarge() *apiError {
	return errorf(http.StatusRequestEntityTooLarge, "uploadTooLarge", "INVALID_ARGUMENT",
		"Nimbus keeps objects of up to %d MiB", maxObject>>20)
}

func (s *Server) serveUpload(w http.ResponseWriter, r *http.Request, b bucketRules, when preconditions) *apiError {
	q := r.URL.Query()
	if id := q.Get("upload_id"); id != "" {
		return s.resumeUpload(w, r, b, id, func(doc map[string]any) { writeJSON(w, http.StatusOK, s.objectDoc(r, b, doc)) })
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		return errorf(http.StatusMethodNotAllowed, "methodNotAllowed", "INVALID_ARGUMENT", "An upload is a POST")
	}
	meta := map[string]any{}
	var data []byte
	var aerr *apiError
	switch q.Get("uploadType") {
	case "resumable":
		if err := readJSON(r, &meta); err != nil {
			return badRequest("%v", err)
		}
		if meta == nil {
			meta = map[string]any{}
		}
		if ct := r.Header.Get("X-Upload-Content-Type"); ct != "" && meta["contentType"] == nil {
			meta["contentType"] = ct
		}
	case "multipart":
		meta, data, aerr = readMultipart(r)
	default:
		if data, aerr = readUpload(r.Body); aerr == nil {
			meta["contentType"] = r.Header.Get("Content-Type")
		}
	}
	if aerr != nil {
		return aerr
	}
	// The query's name is the object's, whatever the metadata says.
	name := orDefaultString(q.Get("name"), str(meta["name"]))
	if name == "" {
		return badRequest("Required parameter 'name' not specified")
	}
	if enc := q.Get("contentEncoding"); enc != "" {
		meta["contentEncoding"] = enc
	}
	headerDigests(r, meta)
	if aerr := askedACL(r, "predefinedAcl", "acl", meta, b.uniform, false); aerr != nil {
		return aerr
	}
	if aerr := s.mayWriteObject(r, b, name, meta); aerr != nil {
		return aerr
	}
	if aerr := s.sealWith(r, &b, q.Get("kmsKeyName")); aerr != nil {
		return aerr
	}
	if q.Get("uploadType") != "resumable" {
		return s.storeObject(w, r, b, name, data, meta, when)
	}
	// Refused now, before the client sends its bytes, as well as when they
	// are stored.
	_, live, _ := s.objects.version(b.name, name, "")
	if aerr := when.check(live); aerr != nil {
		return aerr
	}
	id := s.objects.newUpload(&uploadSession{bucket: b.name, name: name, meta: meta, when: when, by: s.resolvePrincipal(r), owner: b.owner, seal: b.seal})
	// Where to go next, so it is built from where the client came in.
	w.Header().Set("Location", s.requestBase(r)+"/upload/storage/v1/b/"+url.PathEscape(b.name)+
		"/o?uploadType=resumable&name="+url.QueryEscape(name)+"&upload_id="+id)
	w.Header().Set("X-GUploader-UploadID", id)
	writeJSON(w, http.StatusOK, map[string]any{})
	return nil
}

// mayWriteObject is what writing an object may need besides
// storage.objects.create.
func (s *Server) mayWriteObject(r *http.Request, b bucketRules, name string, meta map[string]any) *apiError {
	if meta["retention"] != nil {
		if aerr := s.mayAlso(r, "storage.objects.setRetention", b.name+"/"+name); aerr != nil {
			return aerr
		}
	}
	return s.mayOverwrite(r, b.name, name)
}

// uploadName is the name of the object an upload is about to make, without
// taking the body from the handler.
func uploadName(r *http.Request) string {
	q := r.URL.Query()
	if name := q.Get("name"); name != "" {
		return name
	}
	var meta map[string]any
	switch q.Get("uploadType") {
	case "resumable":
		_ = json.Unmarshal(peekBody(r), &meta)
	case "multipart":
		// The metadata is the first part, so its beginning is enough.
		part, err := multipart.NewReader(bytes.NewReader(peek(r, 1<<20)), boundaryOf(r.Header.Get("Content-Type"))).NextPart()
		if err == nil {
			_ = json.NewDecoder(part).Decode(&meta)
		}
	}
	return str(meta["name"])
}

// headerDigests reads the digests a client may send in headers.
func headerDigests(r *http.Request, meta map[string]any) {
	for _, one := range strings.Split(strings.Join(r.Header.Values("X-Goog-Hash"), ","), ",") {
		switch kind, value, _ := strings.Cut(strings.TrimSpace(one), "="); kind {
		case "md5":
			meta["md5Hash"] = value
		case "crc32c":
			meta["crc32c"] = value
		}
	}
}

func readMultipart(r *http.Request) (map[string]any, []byte, *apiError) {
	boundary := boundaryOf(r.Header.Get("Content-Type"))
	if boundary == "" {
		return nil, nil, badRequest("a multipart upload needs a boundary, and %q has none", r.Header.Get("Content-Type"))
	}
	mr := multipart.NewReader(r.Body, boundary)
	meta := map[string]any{}
	var data []byte
	for i := 0; ; i++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			if i < 2 {
				return nil, nil, badRequest("a multipart upload has two parts, the metadata and the content; this has %d", i)
			}
			return meta, data, nil
		}
		if err != nil {
			return nil, nil, badRequest("reading the upload: %v", err)
		}
		body, aerr := readUpload(part)
		part.Close()
		if aerr != nil {
			return nil, nil, aerr
		}
		if i == 0 {
			if err := json.Unmarshal(body, &meta); err != nil {
				return nil, nil, badRequest("the first part of a multipart upload is the object's metadata: %v", err)
			}
			if meta == nil {
				meta = map[string]any{}
			}
			continue
		}
		data = body
		if ct := part.Header.Get("Content-Type"); ct != "" && meta["contentType"] == nil {
			meta["contentType"] = ct
		}
	}
}

func (s *Server) storeObject(w http.ResponseWriter, r *http.Request, b bucketRules, name string, data []byte, meta map[string]any, when preconditions) *apiError {
	doc, aerr := s.objects.put(b, name, data, meta, when.check)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.objectDoc(r, b, doc))
	return nil
}

// contentRange is a parsed Content-Range of an upload: "bytes 0-4/10",
// "bytes 0-4/*" while the size is not known, or "bytes */10" for a question.
type contentRange struct {
	first, last int64 // -1 for a question
	total       int64 // -1 for not known
}

func parseContentRange(header string) (contentRange, bool) {
	c := contentRange{first: -1, last: -1, total: -1}
	span, size, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(header), "bytes"), "/")
	span = strings.TrimSpace(span)
	if !ok {
		return c, false
	}
	var err error
	if size != "*" {
		if c.total, err = strconv.ParseInt(size, 10, 64); err != nil || c.total < 0 {
			return c, false
		}
	}
	if span == "*" {
		return c, true
	}
	a, z, ok := strings.Cut(span, "-")
	c.first, err = strconv.ParseInt(a, 10, 64)
	if !ok || err != nil {
		return c, false
	}
	if c.last, err = strconv.ParseInt(z, 10, 64); err != nil || c.first < 0 || c.last < c.first || c.total >= 0 && c.last >= c.total {
		return c, false
	}
	return c, true
}

// resumeUpload is one PUT of a resumable session: more bytes, or a question
// about how many have arrived
// (docs.cloud.google.com/storage/docs/performing-resumable-uploads, read
// 2026-12-24).
func (s *Server) resumeUpload(w http.ResponseWriter, r *http.Request, b bucketRules, id string, answer func(doc map[string]any)) *apiError {
	up := s.objects.upload(id)
	if up == nil || up.bucket != b.name {
		return notFound("No such upload session: %s", id)
	}
	up.mu.Lock()
	defer up.mu.Unlock()
	if r.Method == http.MethodDelete {
		s.objects.finishUpload(id)
		w.WriteHeader(499) // what a cancelled upload answers
		return nil
	}
	if up.done != nil {
		// The answer to the last chunk was lost, and the client asks again.
		answer(up.done)
		return nil
	}
	body, aerr := readUpload(r.Body)
	if aerr != nil {
		return aerr
	}
	header := r.Header.Get("Content-Range")
	if header == "" {
		up.data, up.total = body, int64(len(body))
	} else {
		c, ok := parseContentRange(header)
		if !ok {
			return badRequest("Invalid Content-Range %q", header)
		}
		if c.first >= 0 && int64(len(body)) != c.last-c.first+1 {
			return badRequest("The Content-Range %q covers %d bytes and the body has %d", header, c.last-c.first+1, len(body))
		}
		if c.first > int64(len(up.data)) {
			return badRequest("The upload holds %d bytes and this chunk begins at %d", len(up.data), c.first)
		}
		if c.total >= 0 {
			up.total = c.total
		}
		if up.total > maxObject || int64(len(up.data)+len(body)) > maxObject {
			return tooLarge()
		}
		// What was sent before is sent again after a lost answer; only the
		// bytes past the ones held are new.
		if have := int64(len(up.data)) - c.first; c.first >= 0 && have < int64(len(body)) {
			up.data = append(up.data, body[have:]...)
		}
	}
	if up.total < 0 || int64(len(up.data)) < up.total {
		if len(up.data) > 0 {
			w.Header().Set("Range", "bytes=0-"+strconv.Itoa(len(up.data)-1))
		}
		w.WriteHeader(http.StatusPermanentRedirect) // 308, "Resume Incomplete"
		return nil
	}
	// Whoever sends the bytes, it is the one who began who writes.
	if aerr := s.mayReplace(up.by, b.name, up.name); aerr != nil {
		return aerr
	}
	headerDigests(r, up.meta)
	b.owner, b.seal = up.owner, up.seal
	doc, aerr := s.objects.put(b, up.name, up.data, up.meta, up.when.check)
	if aerr != nil {
		return aerr
	}
	up.done, up.data = doc, nil
	answer(doc)
	return nil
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

func base64MD5(sum []byte) string { return base64.StdEncoding.EncodeToString(sum) }
