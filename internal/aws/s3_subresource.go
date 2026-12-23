package aws

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// What an object carries beside its bytes: the headers it was uploaded with,
// its tags and its ACL.

// keptHeaders are sent back as they came. Nimbus acts on none of them: an
// object in GLACIER is read like any other, and nothing is encrypted.
var keptHeaders = []string{
	"Cache-Control", "Content-Disposition", "Content-Encoding", "Content-Language", "Expires",
	"x-amz-storage-class", "x-amz-website-redirect-location", "x-amz-server-side-encryption",
	"x-amz-server-side-encryption-aws-kms-key-id", "x-amz-server-side-encryption-bucket-key-enabled",
}

// isOwnHeader is one that a copy does not take from its source.
func isOwnHeader(name string) bool { return strings.HasPrefix(name, "x-amz-") }

func hasOwnHeader(h map[string]string) bool {
	for name := range h {
		if isOwnHeader(name) {
			return true
		}
	}
	return false
}

// uploadedInfo is everything a PUT, a copy or the start of a multipart upload
// says about the object, except its bytes.
func uploadedInfo(r *http.Request) (objectInfo, *apiError) {
	info := objectInfo{ContentType: r.Header.Get("Content-Type"), Metadata: objectMetadataOf(r),
		Headers: map[string]string{}}
	if info.ContentType == "" {
		info.ContentType = "binary/octet-stream"
	}
	for _, name := range keptHeaders {
		v := r.Header.Get(name)
		if name == "Content-Encoding" {
			v = withoutChunkedEncoding(v)
		}
		if v != "" {
			info.Headers[name] = v
		}
	}
	if sent := r.Header.Get("x-amz-tagging"); sent != "" {
		q, err := url.ParseQuery(sent)
		if err != nil {
			return info, errorf(400, "InvalidArgument", "The header 'x-amz-tagging' shall be encoded as UTF-8 then URLEncoded URL query parameters without tag name duplicates.")
		}
		for _, k := range paramNames(q) {
			for _, v := range q[k] {
				info.Tags = append(info.Tags, tag{Key: k, Value: v})
			}
		}
		if aerr := checkTags(info.Tags, 10); aerr != nil {
			return info, aerr
		}
	}
	return info, nil
}

// withoutChunkedEncoding drops aws-chunked, which is how the body travelled
// and says nothing about the object.
func withoutChunkedEncoding(v string) string {
	var kept []string
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" && !strings.EqualFold(part, "aws-chunked") {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, ",")
}

// checkTags is the limits on the tag set of an object, 10, or a bucket, 50
// (docs.aws.amazon.com/AmazonS3/latest/userguide/object-tagging.html, read
// 2026-12-13).
func checkTags(tags []tag, most int) *apiError {
	if len(tags) > most {
		return errorf(400, "BadRequest", "Tags cannot be greater than %d", most)
	}
	seen := map[string]bool{}
	for _, t := range tags {
		switch {
		case t.Key == "" || utf8.RuneCountInString(t.Key) > 128:
			return errorf(400, "InvalidTag", "The TagKey you have provided is invalid")
		case utf8.RuneCountInString(t.Value) > 256:
			return errorf(400, "InvalidTag", "The TagValue you have provided is invalid")
		case seen[t.Key]:
			return errorf(400, "InvalidTag", "Cannot provide multiple Tags with the same key")
		}
		seen[t.Key] = true
	}
	return nil
}

type taggingXML struct {
	XMLName xml.Name `xml:"Tagging"`
	Xmlns   string   `xml:"xmlns,attr"`
	TagSet  struct {
		Tags []tagXML `xml:"Tag"`
	} `xml:"TagSet"`
}

type tagXML struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

func (s *Server) serveObjectSubResource(w http.ResponseWriter, r *http.Request, op s3Op, b *bucket, key string) *apiError {
	versionID := r.URL.Query().Get("versionId")
	_, info, ok := readVersion(s.objects, b.Name, key, versionID)
	switch {
	case !ok && versionID != "":
		return noSuchVersion(b.Name, key)
	case !ok, info.DeleteMarker && versionID == "":
		return noSuchKey(b.Name, key)
	case info.DeleteMarker:
		return errorf(405, "MethodNotAllowed", "The specified method is not allowed against this resource.")
	}

	change := func(status int, edit func(*objectInfo)) *apiError {
		if !s.objects.update(b.Name, key, info.VersionID, edit) {
			return noSuchKey(b.Name, key) // deleted since it was read
		}
		writeVersionID(w, b, info.VersionID)
		w.WriteHeader(status)
		return nil
	}
	switch op {
	case opGetTagging:
		// An object with no tags has an empty set, where a bucket is a 404.
		doc := taggingXML{Xmlns: s3Namespace}
		for _, t := range info.Tags {
			doc.TagSet.Tags = append(doc.TagSet.Tags, tagXML(t))
		}
		writeVersionID(w, b, info.VersionID)
		writeXML(w, 200, doc)
		return nil

	case opPutTagging:
		var doc taggingXML
		if aerr := readSmallXML(r, &doc); aerr != nil {
			return aerr
		}
		var tags []tag
		for _, t := range doc.TagSet.Tags {
			tags = append(tags, tag(t))
		}
		if aerr := checkTags(tags, 10); aerr != nil {
			return aerr
		}
		return change(200, func(i *objectInfo) { i.Tags = tags })

	case opDeleteTagging:
		return change(204, func(i *objectInfo) { i.Tags = nil })

	case opGetACL:
		writeVersionID(w, b, info.VersionID)
		writeXML(w, 200, s.ownerACL())
		return nil

	case opPutACL:
		body, aerr := readS3Body(r, 1<<20)
		if aerr != nil {
			return aerr
		}
		if aerr := s.checkACL(r.Header, body); aerr != nil {
			return aerr
		}
		return change(200, func(*objectInfo) {})

	case opGetAttributes:
		return getAttributes(w, r, b, info)
	}
	return errorf(500, "InternalError", "%s is not an object's sub-resource", op)
}

func readSmallXML(r *http.Request, into any) *apiError {
	// The checksum the newer clients send frames even a small body.
	body, aerr := readS3Body(r, 1<<20)
	if aerr != nil {
		return aerr
	}
	if err := xml.Unmarshal(body, into); err != nil {
		return malformedXML(err)
	}
	return nil
}

func malformedXML(err error) *apiError {
	return errorf(400, "MalformedXML", "The XML you provided was not well-formed or did not validate against our published schema: %v", err)
}

// --- ACLs, which are refused ------------------------------------------------
//
// Nimbus decides who may do what from policies and does not evaluate an ACL.
// Until 2026-12-19 it stored one all the same: an upload as public-read
// answered 200 and read back as public, while an anonymous GET of it got 403.
//
// Refusing is also what AWS does by default. Its Object Ownership page (read
// that day): a bucket starts as "Bucket owner enforced", which disables ACLs,
// and then it "accepts only PUT requests that do not specify an ACL or PUT
// requests with bucket owner full control ACLs"; any other answers 400,
// AccessControlListNotSupported. `private` passes here as well, which grants
// the same thing while there is one account, and which clients send by
// default. A bucket whose ownership controls switch ACLs on is refused too:
// that setting is stored and the ACLs it allows are not evaluated.

// refusedACL is the refusal of a request whose headers ask for an ACL that
// grants anything to anybody but the owner.
func refusedACL(h http.Header) *apiError {
	for _, acl := range h.Values("x-amz-acl") {
		if acl != "" && acl != "private" && acl != "bucket-owner-full-control" {
			return noACL("x-amz-acl: " + acl)
		}
	}
	for name := range h {
		if lower := strings.ToLower(name); strings.HasPrefix(lower, "x-amz-grant-") {
			return noACL("the header " + lower)
		}
	}
	return nil
}

func noACL(what string) *apiError {
	return errorf(400, "AccessControlListNotSupported",
		"The bucket does not allow ACLs. Nimbus does not evaluate them, so %s is refused rather than "+
			"stored, and nothing was changed: grant access with a bucket policy", what)
}

// checkACL is refusedACL for a PUT ?acl, on a bucket or an object, which may
// say it in a document instead. The owner's full control is the one thing
// such a document may grant.
func (s *Server) checkACL(h http.Header, body []byte) *apiError {
	if aerr := refusedACL(h); aerr != nil || h.Get("x-amz-acl") != "" {
		return aerr
	}
	var doc struct {
		Grants []struct {
			ID         string `xml:"Grantee>ID"`
			URI        string `xml:"Grantee>URI"`
			Email      string `xml:"Grantee>EmailAddress"`
			Permission string `xml:"Permission"`
		} `xml:"AccessControlList>Grant"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		return malformedXML(err)
	}
	owner := false
	for _, g := range doc.Grants {
		if g.ID != s.s3OwnerID() || g.URI != "" || g.Email != "" {
			return noACL(fmt.Sprintf("a grant of %s to %s", g.Permission, g.URI+g.ID+g.Email))
		}
		owner = owner || g.Permission == "FULL_CONTROL"
	}
	if !owner {
		return noACL("an ACL without the owner's FULL_CONTROL")
	}
	return nil
}

func (s *Server) s3OwnerID() string { return stableID(s.cfg.AccountID, 64) }

type aclXML struct {
	XMLName xml.Name `xml:"AccessControlPolicy"`
	Xmlns   string   `xml:"xmlns,attr"`
	Owner   struct {
		ID          string `xml:"ID"`
		DisplayName string `xml:"DisplayName"`
	} `xml:"Owner"`
	Grant struct {
		Grantee struct {
			XSI         string `xml:"xmlns:xsi,attr"`
			Type        string `xml:"xsi:type,attr"`
			ID          string `xml:"ID"`
			DisplayName string `xml:"DisplayName"`
		} `xml:"Grantee"`
		Permission string `xml:"Permission"`
	} `xml:"AccessControlList>Grant"`
}

// ownerACL is the one ACL there is: the owner's full control.
func (s *Server) ownerACL() aclXML {
	doc := aclXML{Xmlns: s3Namespace}
	doc.Owner.ID, doc.Owner.DisplayName = s.s3OwnerID(), "nimbus"
	g := &doc.Grant
	g.Grantee.XSI, g.Grantee.Type = "http://www.w3.org/2001/XMLSchema-instance", "CanonicalUser"
	g.Grantee.ID, g.Grantee.DisplayName, g.Permission = doc.Owner.ID, "nimbus", "FULL_CONTROL"
	return doc
}

// --- attributes -------------------------------------------------------------

func getAttributes(w http.ResponseWriter, r *http.Request, b *bucket, info objectInfo) *apiError {
	doc := struct {
		XMLName      xml.Name `xml:"GetObjectAttributesResponse"`
		Xmlns        string   `xml:"xmlns,attr"`
		ETag         string   `xml:"ETag,omitempty"`
		Parts        *int     `xml:"ObjectParts>PartsCount,omitempty"`
		StorageClass string   `xml:"StorageClass,omitempty"`
		Size         *int64   `xml:"ObjectSize,omitempty"`
	}{Xmlns: s3Namespace}
	asked := strings.Split(strings.Join(r.Header.Values("x-amz-object-attributes"), ","), ",")
	for _, name := range asked {
		switch strings.TrimSpace(name) {
		case "ETag":
			doc.ETag = strings.Trim(info.ETag, `"`) // no quotes, here alone
		case "ObjectSize":
			doc.Size = &info.Size
		case "StorageClass":
			doc.StorageClass = storageClass(info)
		case "ObjectParts":
			// Only an object uploaded in parts has any.
			if _, n, ok := strings.Cut(strings.Trim(info.ETag, `"`), "-"); ok {
				if count, err := strconv.Atoi(n); err == nil {
					doc.Parts = &count
				}
			}
		case "Checksum": // absent, as for an object uploaded with none
		default:
			return errorf(400, "InvalidArgument", "Invalid attribute name specified in x-amz-object-attributes: %q", name)
		}
	}
	writeVersionID(w, b, info.VersionID)
	w.Header().Set("Last-Modified", info.LastModified.Format(http.TimeFormat))
	writeXML(w, 200, doc)
	return nil
}

func storageClass(info objectInfo) string {
	if c := info.Headers["x-amz-storage-class"]; c != "" {
		return c
	}
	return "STANDARD"
}
