package aws

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Asere231/nimbus/internal/authz"
)

// Access control lists: S3's permissions from before there were policies.
//
// A bucket and each object version have one, a list of who was granted what.
// Object Ownership decides whether they count. A new bucket is "Bucket owner
// enforced", where they do not: a request that would set one is refused, and
// reading one shows the owner alone. The other two settings switch them on.
// They are told apart by who owns an object another ACCOUNT writes, and here
// there is one account.
//
// So a grant can be to the owner, to everybody, to anybody who signs, or to
// the service that delivers access logs. One that counts is evaluated as a
// statement of the resource's own policy, which is how it is ranked beside
// the others: an explicit Deny anywhere still wins.
//
// docs.aws.amazon.com/AmazonS3/latest/userguide/acl-overview.html,
// about-object-ownership.html and access-control-block-public-access.html,
// read 2026-12-23.

type aclGrantee struct {
	XSI   string `xml:"xmlns:xsi,attr,omitempty" json:"-"`
	Type  string `xml:"xsi:type,attr,omitempty" json:"-"`
	ID    string `xml:"ID,omitempty" json:"id,omitempty"`
	Name  string `xml:"DisplayName,omitempty" json:"-"`
	URI   string `xml:"URI,omitempty" json:"uri,omitempty"`
	Email string `xml:"EmailAddress,omitempty" json:"-"`
}

type aclGrant struct {
	Grantee    aclGrantee `xml:"Grantee" json:"grantee"`
	Permission string     `xml:"Permission" json:"permission"`
}

type aclXML struct {
	XMLName xml.Name `xml:"AccessControlPolicy"`
	Xmlns   string   `xml:"xmlns,attr"`
	Owner   struct {
		ID          string `xml:"ID"`
		DisplayName string `xml:"DisplayName"`
	} `xml:"Owner"`
	Grants []aclGrant `xml:"AccessControlList>Grant"`
}

const (
	groupEverybody = "http://acs.amazonaws.com/groups/global/AllUsers"
	groupSigned    = "http://acs.amazonaws.com/groups/global/AuthenticatedUsers"
	groupLogs      = "http://acs.amazonaws.com/groups/s3/LogDelivery"
)

func (s *Server) s3OwnerID() string { return stableID(s.cfg.AccountID, 64) }

func (s *Server) ownerGrant() aclGrant {
	return aclGrant{Grantee: aclGrantee{ID: s.s3OwnerID()}, Permission: "FULL_CONTROL"}
}

func groupGrant(uri, permission string) aclGrant {
	return aclGrant{Grantee: aclGrantee{URI: uri}, Permission: permission}
}

// enforced says that the bucket has no ACLs, the setting of a new bucket.
func (b *bucket) enforced() bool { return b.Ownership == "" || b.Ownership == "BucketOwnerEnforced" }

// effectiveACL is what a list grants, which is what reading it answers: "an
// ACL that reflects the access permissions that Amazon S3 is enforcing,
// rather than the actual ACL". A nil list is the default, the owner's alone.
func (s *Server) effectiveACL(b *bucket, acl []aclGrant) []aclGrant {
	if b.enforced() || acl == nil {
		return []aclGrant{s.ownerGrant()}
	}
	if b.PublicAccess == nil || !b.PublicAccess.IgnorePublicAcls {
		return acl
	}
	return slices.DeleteFunc(slices.Clone(acl), aclGrant.public)
}

func (g aclGrant) public() bool {
	return g.Grantee.URI == groupEverybody || g.Grantee.URI == groupSigned
}

func (s *Server) writeACL(w http.ResponseWriter, b *bucket, acl []aclGrant) {
	doc := aclXML{Xmlns: s3Namespace}
	doc.Owner.ID, doc.Owner.DisplayName = s.s3OwnerID(), "nimbus"
	for _, g := range s.effectiveACL(b, acl) {
		g.Grantee.XSI, g.Grantee.Type = "http://www.w3.org/2001/XMLSchema-instance", "Group"
		if g.Grantee.ID != "" {
			g.Grantee.Type, g.Grantee.Name = "CanonicalUser", "nimbus"
		}
		doc.Grants = append(doc.Grants, g)
	}
	writeXML(w, 200, doc)
}

// --- reading one ------------------------------------------------------------

var aclPermissions = []string{"READ", "WRITE", "READ_ACP", "WRITE_ACP", "FULL_CONTROL"}

func (s *Server) checkGrant(g aclGrant) *apiError {
	who := g.Grantee
	switch {
	case who.Email != "":
		return errorf(400, "UnresolvableGrantByEmailAddress", "The e-mail address you provided does not match any account on record.")
	case who.ID != "" && who.ID != s.s3OwnerID():
		return errorf(400, "InvalidArgument", "Invalid id: %s is not the canonical user ID of the one account Nimbus has, %s", who.ID, s.s3OwnerID())
	case who.ID == "" && who.URI != groupEverybody && who.URI != groupSigned && who.URI != groupLogs:
		return errorf(400, "InvalidArgument", "Invalid group uri: %s", who.URI)
	case !slices.Contains(aclPermissions, g.Permission):
		return malformedXML(fmt.Errorf("Permission is %q; it must be one of %s", g.Permission, strings.Join(aclPermissions, ", ")))
	}
	return nil
}

// cannedACLs are the ready-made lists, without the owner's own grant.
var cannedACLs = map[string][]aclGrant{
	"private":                   {},
	"public-read":               {groupGrant(groupEverybody, "READ")},
	"public-read-write":         {groupGrant(groupEverybody, "READ"), groupGrant(groupEverybody, "WRITE")},
	"authenticated-read":        {groupGrant(groupSigned, "READ")},
	"bucket-owner-read":         {},
	"bucket-owner-full-control": {},
	"log-delivery-write":        {groupGrant(groupLogs, "WRITE"), groupGrant(groupLogs, "READ_ACP")},
}

var grantHeaders = map[string]string{
	"x-amz-grant-read": "READ", "x-amz-grant-write": "WRITE", "x-amz-grant-read-acp": "READ_ACP",
	"x-amz-grant-write-acp": "WRITE_ACP", "x-amz-grant-full-control": "FULL_CONTROL",
}

// headerACL reads the list a request's headers ask for, nil when they ask for
// none.
func (s *Server) headerACL(h http.Header, onBucket bool) ([]aclGrant, *apiError) {
	canned := h.Get("x-amz-acl")
	var granted []aclGrant
	for _, name := range sortedKeys(grantHeaders) {
		for _, one := range strings.Split(h.Get(name), ",") {
			if one = strings.TrimSpace(one); one == "" {
				continue
			}
			kind, v, _ := strings.Cut(one, "=")
			v = strings.Trim(strings.TrimSpace(v), `"`)
			g := aclGrant{Permission: grantHeaders[name]}
			switch strings.ToLower(strings.TrimSpace(kind)) {
			case "id":
				g.Grantee.ID = v
			case "uri":
				g.Grantee.URI = v
			case "emailaddress":
				g.Grantee.Email = v
			default:
				return nil, errorf(400, "InvalidArgument", "Argument format not recognized: %s", one)
			}
			if aerr := s.checkGrant(g); aerr != nil {
				return nil, aerr
			}
			granted = append(granted, g)
		}
	}
	switch {
	case canned == "":
		return granted, nil
	case granted != nil:
		return nil, errorf(400, "InvalidRequest", "Specifying both Canned ACLs and Header Grants is not allowed")
	case canned == "aws-exec-read":
		return nil, errorf(501, "NotImplemented", "aws-exec-read lets EC2 read an AMI bundle, and Nimbus has none")
	}
	acl, known := cannedACLs[canned]
	if !known || canned == "log-delivery-write" && !onBucket {
		return nil, errorf(400, "InvalidArgument", "The canned ACL %q is not one for this request", canned)
	}
	return append([]aclGrant{s.ownerGrant()}, acl...), nil
}

// requestedACL is the list a request sets, from its headers or, for ?acl, its
// body. It is refused where the bucket does not take it.
func (s *Server) requestedACL(b *bucket, h http.Header, body []byte, onBucket bool) ([]aclGrant, *apiError) {
	if b.enforced() {
		// Before anything else about it: whatever it says, it is not taken.
		if canned := h.Get("x-amz-acl"); canned != "" && canned != "private" && canned != "bucket-owner-full-control" {
			return nil, noACLs("x-amz-acl: " + canned)
		}
		for name := range grantHeaders {
			if h.Get(name) != "" {
				return nil, noACLs(name)
			}
		}
	}
	acl, aerr := s.headerACL(h, onBucket)
	if aerr != nil {
		return nil, aerr
	}
	if acl == nil && body != nil {
		var doc struct {
			Owner  struct{ ID string }
			Grants []aclGrant `xml:"AccessControlList>Grant"`
		}
		if aerr := decodeXML(body, "AccessControlPolicy", &doc); aerr != nil {
			return nil, aerr
		}
		if doc.Owner.ID != "" && doc.Owner.ID != s.s3OwnerID() {
			return nil, errorf(403, "AccessDenied", "Access Denied: an owner cannot be changed")
		}
		if len(doc.Grants) > 100 {
			return nil, malformedXML(fmt.Errorf("an ACL has at most 100 grants, not %d", len(doc.Grants)))
		}
		acl = []aclGrant{}
		for _, g := range doc.Grants {
			if aerr := s.checkGrant(g); aerr != nil && !b.enforced() {
				return nil, aerr
			}
			acl = append(acl, aclGrant{Grantee: aclGrantee{ID: g.Grantee.ID, URI: g.Grantee.URI}, Permission: g.Permission})
		}
	}
	if acl == nil {
		return nil, nil
	}
	if b.enforced() {
		// Only the owner's full control, in whatever words, is let through.
		if !slices.Equal(acl, []aclGrant{s.ownerGrant()}) {
			return nil, noACLs("this ACL")
		}
		return nil, nil
	}
	if b.PublicAccess != nil && b.PublicAccess.BlockPublicAcls && slices.ContainsFunc(acl, aclGrant.public) {
		return nil, errorf(403, "AccessDenied", "Access Denied because public ACLs are blocked by the BlockPublicAcls block public access setting.")
	}
	return acl, nil
}

func noACLs(what string) *apiError {
	return errorf(400, "AccessControlListNotSupported", "The bucket does not allow ACLs. (%s was refused: its Object Ownership is BucketOwnerEnforced)", what)
}

// --- what one allows ----------------------------------------------------------

// The policy permissions each ACL permission stands for, on a bucket and on an
// object. FULL_CONTROL is all of them.
var bucketACLActions = map[string][]string{
	"READ":  {"s3:ListBucket", "s3:ListBucketVersions", "s3:ListBucketMultipartUploads"},
	"WRITE": {"s3:PutObject"}, "READ_ACP": {"s3:GetBucketAcl"}, "WRITE_ACP": {"s3:PutBucketAcl"},
}

var objectACLActions = map[string][]string{
	"READ": {"s3:GetObject", "s3:GetObjectVersion"}, "READ_ACP": {"s3:GetObjectAcl", "s3:GetObjectVersionAcl"},
	"WRITE_ACP": {"s3:PutObjectAcl", "s3:PutObjectVersionAcl"},
}

// aclDocument is what a list grants one caller, as a policy on its resource.
func (s *Server) aclDocument(b *bucket, acl []aclGrant, arn string, meaning map[string][]string, p authz.Principal) (policyDocument, bool) {
	if b.enforced() || len(acl) == 0 {
		return policyDocument{}, false
	}
	var actions []string
	for _, g := range s.effectiveACL(b, acl) {
		switch g.Grantee.URI {
		case groupEverybody:
		case groupSigned:
			if p.Kind == "anonymous" || p.Kind == unmatchedSessionKind || p.Kind == "unknown" {
				continue
			}
		case groupLogs:
			if p.ID != logDelivery {
				continue
			}
		default:
			continue // the account's own grant, which its IAM policies hand on
		}
		if g.Permission == "FULL_CONTROL" {
			for _, permission := range sortedKeys(meaning) {
				actions = append(actions, meaning[permission]...)
			}
		} else {
			actions = append(actions, meaning[g.Permission]...)
		}
	}
	if len(actions) == 0 {
		return policyDocument{}, false
	}
	principal := any("*")
	if p.Kind == serviceKind {
		principal = map[string]string{"Service": p.ID}
	}
	// The document is only ever asked about the resource it hangs on, or an
	// object of that bucket.
	doc, _ := json.Marshal(map[string]any{"Version": "2012-10-17", "Statement": []any{map[string]any{
		"Sid": "ACL", "Effect": "Allow", "Principal": principal, "Action": actions, "Resource": []string{b.ARN, b.ARN + "/*"}}}})
	return policyDocument{Source: "the ACL of " + arn, Document: string(doc), Kind: resourcePolicy, Attached: b.ARN}, true
}

// s3PolicyDocs is everything attached to a bucket, and to the object version a
// request names.
func (s *Server) s3PolicyDocs(b *bucket, resource, versionID string, p authz.Principal) []policyDocument {
	docs := bucketPolicyDocs(b, p)
	if doc, ok := s.aclDocument(b, b.ACL, b.ARN, bucketACLActions, p); ok {
		docs = append(docs, doc)
	}
	if key, ok := strings.CutPrefix(resource, b.ARN+"/"); ok && !b.enforced() {
		if _, info, found := readVersion(s.objects, b.Name, key, versionID); found {
			if doc, ok := s.aclDocument(b, info.ACL, resource, objectACLActions, p); ok {
				docs = append(docs, doc)
			}
		}
	}
	return docs
}

// s3ConditionContext adds what an S3 request says that a policy can ask about.
func s3ConditionContext(ctx map[string]string, r *http.Request) {
	for _, name := range append(sortedKeys(grantHeaders), "x-amz-acl") {
		if v := r.Header.Get(name); v != "" {
			ctx["s3:"+name] = v
		}
	}
	if v := r.URL.Query().Get("versionId"); v != "" {
		ctx[versionIDKey] = v
	}
	lockConditionContext(ctx, r)
}

const versionIDKey = "s3:versionid"
