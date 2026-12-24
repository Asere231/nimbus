package gcp

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/authz"
)

// Objects on the XML API: /{bucket}/{object}, which is the address of a public
// object and of every signed URL. A request here that carries no credential is
// nobody's -- a browser opening a link -- so with --enforce-iam it reads only
// what is shared with allUsers. The JSON API differs on purpose: gcloud and
// Terraform reach it without a credential, as Nimbus's own unrestricted caller.

type principalKey struct{}

// asPrincipal is a request made by somebody its headers do not name.
func asPrincipal(r *http.Request, p authz.Principal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), principalKey{}, p))
}

// xmlPath reads the bucket and the object from the path as it was escaped.
func xmlPath(r *http.Request) (bucket, object string) {
	bucket, object, _ = strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/")
	return unescapeSegment(bucket), decodeSegments(strings.Split(object, "/"))
}

// isXMLRequest reports whether a request is for the XML API: its URL is
// signed, or its path begins with a bucket that no Google API is called.
func (s *Server) isXMLRequest(r *http.Request, parts []string) bool {
	if looksSigned(r) {
		return true
	}
	if len(parts) == 0 || apiFor(parts) != "" {
		return false
	}
	bucket, _ := xmlPath(r)
	return s.store.Exists(s.bucketLink(bucket))
}

// xmlSubresources are what the XML API has beside an object's bytes, none of
// which Nimbus serves there.
var xmlSubresources = []string{"acl", "compose", "cors", "encryption", "encryptionConfig", "lifecycle", "location", "logging", "partNumber", "retention", "storageClass", "tagging", "uploadId", "uploads", "versioning", "versions", "website"}

func (s *Server) serveXML(w http.ResponseWriter, r *http.Request) string {
	aerr := s.xmlRequest(w, r)
	if aerr == nil {
		return ""
	}
	writeXMLError(w, r, aerr)
	return "storage XML: " + aerr.Message
}

func (s *Server) xmlRequest(w http.ResponseWriter, r *http.Request) *apiError {
	bucket, object := xmlPath(r)
	b, doc, aerr := s.rulesOf(bucket)
	if aerr != nil {
		if signed := s.verifySigned(r, bucket); signed != nil && looksSigned(r) {
			return signed // what is wrong with the URL, before what it names
		}
		return aerr
	}
	if xmlCORS(w, r, doc) {
		return nil
	}
	q := r.URL.Query()
	if id := q.Get("upload_id"); id != "" && (r.Method == http.MethodPut || r.Method == http.MethodDelete) {
		return s.resumeUpload(w, r, b, id, func(doc map[string]any) { answerXMLWrite(w, doc) })
	}

	caller := authz.Principal{Kind: "anonymous"}
	switch {
	case looksSigned(r):
		if aerr := s.verifySigned(r, bucket); aerr != nil {
			return aerr
		}
		email := signerOf(r)
		caller = authz.Principal{ID: "serviceAccount:" + email, Name: email, Kind: "serviceAccount"}
	case bearerToken(r) != "" || !s.cfg.EnforceIAM:
		caller = s.resolvePrincipal(r)
	}
	r = asPrincipal(r, caller)

	if object == "" {
		return xmlNotHere("Nimbus serves objects on the XML API, and buckets on the JSON API")
	}
	for name := range q {
		if contains(xmlSubresources, name) || r.Method != http.MethodGet && r.Method != http.MethodHead && !signingParam(name) && name != "generation" && name != "userProject" {
			return xmlNotHere("Nimbus does not serve ?%s on the XML API", name)
		}
	}
	permission := map[string]string{http.MethodGet: "storage.objects.get", http.MethodHead: "storage.objects.get",
		http.MethodPut: "storage.objects.create", http.MethodPost: "storage.objects.create", http.MethodDelete: "storage.objects.delete"}[r.Method]
	if permission == "" {
		return errorf(http.StatusMethodNotAllowed, "methodNotAllowed", "INVALID_ARGUMENT", "The method %s is not allowed on an object", r.Method)
	}
	if aerr := s.mayAlso(r, permission, bucket+"/"+object); aerr != nil {
		return aerr
	}
	when, aerr := readPreconditions(headerPreconditions(r), "if")
	if aerr != nil {
		return aerr
	}

	b.owner = s.ownerOf(r)
	switch r.Method {
	case http.MethodDelete:
		if aerr := s.objects.delete(b, object, q.Get("generation"), when.check); aerr != nil {
			return aerr
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	case http.MethodPut, http.MethodPost:
		return s.xmlWrite(w, r, b, object, when)
	}
	data, meta, ok := s.objects.version(bucket, object, q.Get("generation"))
	if !ok {
		return noSuchObject(bucket, object)
	}
	if aerr := when.check(meta); aerr != nil {
		return aerr
	}
	if aerr := matchETag(r, str(meta["etag"])); aerr != nil {
		return aerr
	}
	if aerr := s.unseal(r, csekHeaders, meta); aerr != nil {
		return aerr
	}
	if v := q.Get("response-content-disposition"); v != "" {
		meta = with(meta, "contentDisposition", v)
	}
	if v := q.Get("response-content-type"); v != "" {
		meta = with(meta, "contentType", v)
	}
	return serveContent(w, r, data, meta)
}

// xmlWrite is a PUT of an object, or the POST that begins a resumable upload.
func (s *Server) xmlWrite(w http.ResponseWriter, r *http.Request, b bucketRules, object string, when preconditions) *apiError {
	if r.Header.Get("X-Goog-Copy-Source") != "" {
		return xmlNotHere("Nimbus copies objects on the JSON API, and not with x-goog-copy-source")
	}
	meta, aerr := headerMetadata(r, b)
	if aerr != nil {
		return aerr
	}
	resumable := r.Header.Get("X-Goog-Resumable")
	if r.Method == http.MethodPost && resumable != "start" {
		return xmlNotHere("A POST here begins a resumable upload, with x-goog-resumable: start; Nimbus does not serve form uploads")
	}
	if aerr := s.mayWriteObject(r, b, object, meta); aerr != nil {
		return aerr
	}
	if aerr := s.sealWith(r, &b, r.Header.Get("X-Goog-Encryption-Kms-Key-Name")); aerr != nil {
		return aerr
	}
	if r.Method == http.MethodPost {
		_, live, _ := s.objects.version(b.name, object, "")
		if aerr := when.check(live); aerr != nil {
			return aerr
		}
		id := s.objects.newUpload(&uploadSession{bucket: b.name, name: object, meta: meta, when: when, by: s.resolvePrincipal(r), owner: b.owner, seal: b.seal})
		w.Header().Set("Location", s.requestBase(r)+r.URL.EscapedPath()+"?upload_id="+id)
		w.Header().Set("X-GUploader-UploadID", id)
		w.WriteHeader(http.StatusCreated)
		return nil
	}
	data, aerr := readUpload(r.Body)
	if aerr != nil {
		return aerr
	}
	if span := r.Header.Get("X-Goog-Content-Length-Range"); span != "" {
		low, high, _ := strings.Cut(span, ",")
		from, err1 := strconv.ParseInt(strings.TrimSpace(low), 10, 64)
		to, err2 := strconv.ParseInt(strings.TrimSpace(high), 10, 64)
		if err1 != nil || err2 != nil || int64(len(data)) < from || int64(len(data)) > to {
			return badRequest("The body has %d bytes, and x-goog-content-length-range allows %s", len(data), span)
		}
	}
	doc, aerr := s.objects.put(b, object, data, meta, when.check)
	if aerr != nil {
		return aerr
	}
	answerXMLWrite(w, doc)
	return nil
}

func answerXMLWrite(w http.ResponseWriter, doc map[string]any) {
	h := w.Header()
	h.Set("ETag", `"`+str(doc["etag"])+`"`)
	h.Set("X-Goog-Generation", str(doc["generation"]))
	h.Set("X-Goog-Metageneration", str(doc["metageneration"]))
	h.Set("X-Goog-Stored-Content-Length", str(doc["size"]))
	h.Add("X-Goog-Hash", "crc32c="+str(doc["crc32c"]))
	h.Add("X-Goog-Hash", "md5="+str(doc["md5Hash"]))
	w.WriteHeader(http.StatusOK)
}

// headerPreconditions are the preconditions in the XML API's headers, under
// the names the JSON API gives them.
func headerPreconditions(r *http.Request) url.Values {
	out := url.Values{}
	for header, name := range map[string]string{"X-Goog-If-Generation-Match": "ifGenerationMatch", "X-Goog-If-Metageneration-Match": "ifMetagenerationMatch"} {
		if v := r.Header.Get(header); v != "" {
			out.Set(name, v)
		}
	}
	return out
}

// headerMetadata is an object's description in the headers of a PUT.
func headerMetadata(r *http.Request, b bucketRules) (map[string]any, *apiError) {
	meta := map[string]any{}
	for header, field := range map[string]string{
		"Content-Type": "contentType", "Cache-Control": "cacheControl", "Content-Disposition": "contentDisposition",
		"Content-Encoding": "contentEncoding", "Content-Language": "contentLanguage",
		"X-Goog-Custom-Time": "customTime", "X-Goog-Storage-Class": "storageClass", "Content-Md5": "md5Hash",
	} {
		if v := r.Header.Get(header); v != "" {
			meta[field] = v
		}
	}
	custom := map[string]any{}
	for name, values := range r.Header {
		if key, ok := strings.CutPrefix(strings.ToLower(name), "x-goog-meta-"); ok {
			custom[key] = strings.Join(values, ",")
		}
	}
	if len(custom) > 0 {
		meta["metadata"] = custom
	}
	headerDigests(r, meta)
	if mode := r.Header.Get("X-Goog-Object-Lock-Mode"); mode != "" {
		meta["retention"] = map[string]any{"mode": map[string]string{"GOVERNANCE": "Unlocked", "COMPLIANCE": "Locked"}[mode],
			"retainUntilTime": r.Header.Get("X-Goog-Object-Lock-Retain-Until-Date")}
	}
	if name := r.Header.Get("X-Goog-Acl"); name != "" {
		if b.uniform {
			return nil, noACLs()
		}
		// public-read is the JSON API's publicRead.
		words := strings.Split(name, "-")
		for i := 1; i < len(words); i++ {
			if words[i] != "" {
				words[i] = strings.ToUpper(words[i][:1]) + words[i][1:]
			}
		}
		list, aerr := predefinedACL(strings.Join(words, ""), false)
		if aerr != nil {
			return nil, aerr
		}
		meta["acl"] = storedACL(list)
	}
	return meta, nil
}

func xmlNotHere(format string, args ...any) *apiError {
	return errorf(http.StatusBadRequest, "notImplemented", "INVALID_ARGUMENT", format, args...)
}

// xmlCodes are the XML API's names for a status, but for the ones an error
// gives itself.
var xmlCodes = map[int]string{
	http.StatusBadRequest: "InvalidArgument", http.StatusForbidden: "AccessDenied", http.StatusNotFound: "NoSuchKey",
	http.StatusMethodNotAllowed: "MethodNotAllowed", http.StatusConflict: "Conflict", http.StatusPreconditionFailed: "PreconditionFailed",
	http.StatusRequestEntityTooLarge: "EntityTooLarge", http.StatusRequestedRangeNotSatisfiable: "InvalidRange",
}

func writeXMLError(w http.ResponseWriter, r *http.Request, e *apiError) {
	if e.Status == http.StatusNotModified {
		w.WriteHeader(e.Status)
		return
	}
	code := orDefaultString(xmlCodes[e.Status], "InternalError")
	switch {
	case e.Message == "The specified bucket does not exist.":
		code = "NoSuchBucket"
	case strings.HasPrefix(e.Message, "Provided MD5"), strings.HasPrefix(e.Message, "Provided CRC32C"):
		code = "BadDigest"
	case strings.Contains(e.Message, "does not verify"):
		code = "SignatureDoesNotMatch"
	case e.Reason == "notImplemented":
		code = "NotImplemented"
	}
	body, _ := xml.Marshal(struct {
		XMLName xml.Name `xml:"Error"`
		Code    string
		Message string
	}{Code: code, Message: e.Message})
	w.Header().Set("Content-Type", "application/xml; charset=UTF-8")
	w.WriteHeader(e.Status)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(xml.Header))
		_, _ = w.Write(body)
	}
}
