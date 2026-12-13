package aws

import (
	"encoding/xml"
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
	if acl := r.Header.Get("x-amz-acl"); acl != "" {
		if _, ok := cannedGrants[acl]; !ok {
			return info, errorf(400, "InvalidArgument", "x-amz-acl %q is not one Nimbus stores", acl)
		}
		info.ACL = acl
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
		if aerr := checkTags(info.Tags); aerr != nil {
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

// checkTags is the limits on an object's tag set
// (docs.aws.amazon.com/AmazonS3/latest/userguide/object-tagging.html, read
// 2026-12-13).
func checkTags(tags []tag) *apiError {
	if len(tags) > 10 {
		return errorf(400, "BadRequest", "Object tags cannot be greater than 10")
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
		if aerr := checkTags(tags); aerr != nil {
			return aerr
		}
		return change(200, func(i *objectInfo) { i.Tags = tags })

	case opDeleteTagging:
		return change(204, func(i *objectInfo) { i.Tags = nil })

	case opGetACL:
		writeVersionID(w, b, info.VersionID)
		writeXML(w, 200, s.objectACL(info.ACL))
		return nil

	case opPutACL:
		acl, aerr := s.requestedACL(r)
		if aerr != nil {
			return aerr
		}
		return change(200, func(i *objectInfo) { i.ACL = acl })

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
		return errorf(400, "MalformedXML", "The XML you provided was not well-formed or did not validate against our published schema: %v", err)
	}
	return nil
}

// --- the ACL, stored and never evaluated ----------------------------------

const (
	allUsers           = "http://acs.amazonaws.com/groups/global/AllUsers"
	authenticatedUsers = "http://acs.amazonaws.com/groups/global/AuthenticatedUsers"
)

type groupGrant struct{ group, permission string }

// cannedGrants is each canned ACL and what it grants beside the owner's full
// control. The bucket's owner is the object's here: there is one account.
var cannedGrants = map[string][]groupGrant{
	"private": nil, "bucket-owner-read": nil, "bucket-owner-full-control": nil,
	"public-read":        {{allUsers, "READ"}},
	"public-read-write":  {{allUsers, "READ"}, {allUsers, "WRITE"}},
	"authenticated-read": {{authenticatedUsers, "READ"}},
}

type aclXML struct {
	XMLName xml.Name `xml:"AccessControlPolicy"`
	Xmlns   string   `xml:"xmlns,attr"`
	Owner   struct {
		ID          string `xml:"ID"`
		DisplayName string `xml:"DisplayName"`
	} `xml:"Owner"`
	Grants []grantXML `xml:"AccessControlList>Grant"`
}

type grantXML struct {
	Grantee struct {
		XSI         string `xml:"xmlns:xsi,attr"`
		Type        string `xml:"xsi:type,attr"`
		ID          string `xml:"ID,omitempty"`
		DisplayName string `xml:"DisplayName,omitempty"`
		URI         string `xml:"URI,omitempty"`
	} `xml:"Grantee"`
	Permission string `xml:"Permission"`
}

func (s *Server) objectACL(canned string) aclXML {
	doc := aclXML{Xmlns: s3Namespace}
	doc.Owner.ID, doc.Owner.DisplayName = stableID(s.cfg.AccountID, 64), "nimbus"
	owner := grantXML{Permission: "FULL_CONTROL"}
	owner.Grantee.XSI, owner.Grantee.Type = "http://www.w3.org/2001/XMLSchema-instance", "CanonicalUser"
	owner.Grantee.ID, owner.Grantee.DisplayName = doc.Owner.ID, "nimbus"
	doc.Grants = []grantXML{owner}
	for _, g := range cannedGrants[canned] {
		grant := grantXML{Permission: g.permission}
		grant.Grantee.XSI, grant.Grantee.Type, grant.Grantee.URI = owner.Grantee.XSI, "Group", g.group
		doc.Grants = append(doc.Grants, grant)
	}
	return doc
}

// requestedACL is the canned ACL a PUT ?acl asks for, by header or by a
// document that grants exactly what one does. Any other document is refused:
// stored as the nearest one, it would read back as something nobody wrote.
func (s *Server) requestedACL(r *http.Request) (string, *apiError) {
	if aerr := refusedHeader(r); aerr != nil {
		return "", aerr
	}
	if acl := r.Header.Get("x-amz-acl"); acl != "" {
		if _, ok := cannedGrants[acl]; !ok {
			return "", errorf(400, "InvalidArgument", "x-amz-acl %q is not one Nimbus stores", acl)
		}
		return acl, nil
	}
	var doc struct {
		Grants []struct {
			ID         string `xml:"Grantee>ID"`
			URI        string `xml:"Grantee>URI"`
			Permission string `xml:"Permission"`
		} `xml:"AccessControlList>Grant"`
	}
	if aerr := readSmallXML(r, &doc); aerr != nil {
		return "", aerr
	}
	owner, groups := 0, map[groupGrant]bool{}
	for _, g := range doc.Grants {
		if g.URI == "" && g.ID == stableID(s.cfg.AccountID, 64) && g.Permission == "FULL_CONTROL" {
			owner++
			continue
		}
		groups[groupGrant{g.URI, g.Permission}] = true
	}
	for _, name := range []string{"private", "public-read", "public-read-write", "authenticated-read"} {
		same := owner == 1 && len(groups) == len(cannedGrants[name])
		for _, g := range cannedGrants[name] {
			same = same && groups[g]
		}
		if same {
			return name, nil
		}
	}
	return "", errorf(400, "NotImplemented",
		"Nimbus stores an object ACL that grants what a canned ACL does, and no other; nothing was changed")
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
