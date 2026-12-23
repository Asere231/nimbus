package aws

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Copying inside S3: CopyObject and UploadPartCopy.
//
// A copy is a PUT with no body and a header naming where the bytes are. With
// the header ignored, every copy wrote an empty object and answered 200, and
// `aws s3 mv`, which copies and then deletes the source, lost the file.

// copySource is the x-amz-copy-source header: "bucket/key", URL-encoded, with
// a leading slash or not, and "?versionId=" after it for an older version.
type copySource struct{ bucket, key, versionID string }

func parseCopySource(r *http.Request) (copySource, *apiError) {
	raw := r.Header.Get("x-amz-copy-source")
	path, query, _ := strings.Cut(raw, "?")
	bad := errorf(400, "InvalidArgument", "Copy Source must mention the source bucket and key: sourcebucket/sourcekey")
	decoded, err := url.PathUnescape(path)
	if err != nil {
		return copySource{}, bad
	}
	if strings.HasPrefix(decoded, "arn:") {
		return copySource{}, errorf(400, "NotImplemented", "Nimbus has no S3 access points to copy from: %s", decoded)
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(decoded, "/"), "/")
	if bucket == "" || key == "" {
		return copySource{}, bad
	}
	q, err := url.ParseQuery(query)
	if err != nil {
		return copySource{}, bad
	}
	return copySource{bucket, key, q.Get("versionId")}, nil
}

// readCopySource finds the source and checks the conditions on it. Whether the
// caller may read it is decided with the rest of the request, in
// s3ObjectTarget, before anything here says whether it exists.
func (s *Server) readCopySource(r *http.Request) ([]byte, objectInfo, *apiError) {
	src, aerr := parseCopySource(r)
	if aerr != nil {
		return nil, objectInfo{}, aerr
	}
	if _, aerr := s.loadBucket(src.bucket); aerr != nil {
		return nil, objectInfo{}, aerr
	}
	data, info, ok := readVersion(s.objects, src.bucket, src.key, src.versionID)
	switch {
	case !ok && src.versionID != "":
		return nil, info, noSuchVersion(src.bucket, src.key)
	case !ok, info.DeleteMarker && src.versionID == "":
		return nil, info, noSuchKey(src.bucket, src.key)
	case info.DeleteMarker:
		return nil, info, errorf(400, "InvalidRequest",
			"The source of a copy request may not specifically refer to a delete marker by version id.")
	}
	return data, info, sourceCondition(r, info)
}

func noSuchKey(bucket, key string) *apiError {
	return &apiError{Status: 404, Code: "NoSuchKey",
		Message: "The specified key does not exist.", Resource: "/" + bucket + "/" + key}
}

func noSuchVersion(bucket, key string) *apiError {
	return &apiError{Status: 404, Code: "NoSuchVersion",
		Message: "The specified version does not exist.", Resource: "/" + bucket + "/" + key}
}

func (s *Server) copyObject(w http.ResponseWriter, r *http.Request, b *bucket, key string) *apiError {
	if aerr := refusedHeader(r); aerr != nil {
		return aerr
	}
	cond, aerr := writeCondition(r)
	if aerr != nil {
		return aerr
	}
	data, source, aerr := s.readCopySource(r)
	if aerr != nil {
		return aerr
	}

	// What the copy carries. The storage class, the encryption and the
	// website redirect are never copied: those are the copy's
	// own, from this request or the default.
	sent, aerr := s.uploadedInfo(r, b)
	if aerr != nil {
		return aerr
	}
	replaced, aerr := directive(r, "x-amz-metadata-directive")
	if aerr != nil {
		return aerr
	}
	info := sent
	if !replaced {
		info.ContentType, info.Metadata = source.ContentType, source.Metadata
		info.Headers = map[string]string{}
		for name, v := range source.Headers {
			if !isOwnHeader(name) {
				info.Headers[name] = v
			}
		}
		for name, v := range sent.Headers {
			if isOwnHeader(name) {
				info.Headers[name] = v
			}
		}
	}
	retagged, aerr := directive(r, "x-amz-tagging-directive")
	if aerr != nil {
		return aerr
	}
	if !retagged {
		info.Tags = source.Tags
	}

	// Onto itself with nothing to change. From memory of S3's answer: no page
	// of AWS's documentation was found that gives it (looked 2026-12-13).
	src, _ := parseCopySource(r)
	_, current, _ := s.objects.get(b.Name, key)
	if src.bucket == b.Name && src.key == key && source.VersionID == current.VersionID &&
		!replaced && !hasOwnHeader(sent.Headers) {
		return errorf(400, "InvalidRequest", "This copy request is illegal because it is trying to copy an "+
			"object to itself without changing the object's metadata, storage class, website redirect "+
			"location or encryption attributes.")
	}

	stored, aerr := s.writeObject(b, key, data, info, cond, s.causeOf(w, r, "ObjectCreated:Copy"))
	if aerr != nil {
		return aerr
	}
	s.writeSourceVersion(w, src, source)
	writeVersionID(w, b, stored.VersionID)
	writeXML(w, 200, struct {
		XMLName      xml.Name `xml:"CopyObjectResult"`
		Xmlns        string   `xml:"xmlns,attr"`
		LastModified string   `xml:"LastModified"`
		ETag         string   `xml:"ETag"`
	}{Xmlns: s3Namespace, LastModified: stored.LastModified.Format(time.RFC3339), ETag: stored.ETag})
	return nil
}

// directive reads a COPY or REPLACE header, COPY when it is absent.
func directive(r *http.Request, name string) (replace bool, aerr *apiError) {
	switch r.Header.Get(name) {
	case "", "COPY":
		return false, nil
	case "REPLACE":
		return true, nil
	}
	return false, errorf(400, "InvalidArgument", "%s must be COPY or REPLACE", name)
}

func (s *Server) writeSourceVersion(w http.ResponseWriter, src copySource, info objectInfo) {
	if b, aerr := s.loadBucket(src.bucket); aerr == nil && b.Versioning != "" {
		w.Header().Set("x-amz-copy-source-version-id", info.VersionID)
	}
}

// uploadPartCopy is a part whose bytes are another object's, or a range of
// them. `aws s3 cp` between two S3 paths sends these for anything over 8 MB.
func (s *Server) uploadPartCopy(w http.ResponseWriter, r *http.Request, bucket, key, uploadID string) *apiError {
	up := s.uploads.get(uploadID, bucket, key)
	if up == nil {
		return noSuchUpload(uploadID, bucket, key)
	}
	number, aerr := partNumber(r)
	if aerr != nil {
		return aerr
	}
	data, source, aerr := s.readCopySource(r)
	if aerr != nil {
		return aerr
	}
	if spec := r.Header.Get("x-amz-copy-source-range"); spec != "" {
		first, last, ok := strings.Cut(strings.TrimPrefix(spec, "bytes="), "-")
		start, err1 := strconv.ParseInt(first, 10, 64)
		end, err2 := strconv.ParseInt(last, 10, 64)
		if !strings.HasPrefix(spec, "bytes=") || !ok || err1 != nil || err2 != nil || start < 0 || end < start {
			return errorf(400, "InvalidArgument",
				"The x-amz-copy-source-range value must be of the form bytes=first-last where first and last are the zero-based offsets of the first and last bytes to copy")
		}
		// Never shortened: a part smaller than was asked for is a hole in
		// the finished object.
		if end >= int64(len(data)) {
			return errorf(400, "InvalidArgument", "Range specified is not valid for source object of size: %d", len(data))
		}
		data = data[start : end+1]
	}
	etag, aerr := s.uploads.addPart(up, number, data)
	if aerr != nil {
		return aerr
	}
	s.raisePart(w, r, up, "MultipartUpload:PartCopied", number, len(data), etag)
	src, _ := parseCopySource(r)
	s.writeSourceVersion(w, src, source)
	writeXML(w, 200, struct {
		XMLName      xml.Name `xml:"CopyPartResult"`
		Xmlns        string   `xml:"xmlns,attr"`
		LastModified string   `xml:"LastModified"`
		ETag         string   `xml:"ETag"`
	}{Xmlns: s3Namespace, LastModified: time.Now().UTC().Format(time.RFC3339), ETag: etag})
	return nil
}
