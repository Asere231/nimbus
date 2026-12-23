package abac

import (
	"regexp"
	"strings"
)

type valueType int

const (
	typeString valueType = iota
	typeBool
	typeNumber
	typeDateTime
	typeGUID
	typeAny // a custom security attribute, whose type Entra ID holds
)

// Where an attribute comes from.
const (
	Resource    = "Resource"
	Request     = "Request"
	Environment = "Environment"
	Principal   = "Principal"
)

// Attribute is one a condition names. Name is one of the constants below, in
// Microsoft's spelling, and Key the tag or metadata name for the two that take
// one.
type Attribute struct {
	Source string
	Name   string
	Key    string

	text string // as it was written, for messages
	typ  valueType
	list bool // holds any number of values
}

func (a Attribute) String() string { return "@" + a.Source + "[" + a.text + "]" }

const (
	blobs           = "Microsoft.Storage/storageAccounts/blobServices/containers/blobs"
	roleAssignments = "Microsoft.Authorization/roleAssignments"

	AccountName      = "Microsoft.Storage/storageAccounts:name"
	IsHNSEnabled     = "Microsoft.Storage/storageAccounts:isHnsEnabled"
	EncryptionScope  = "Microsoft.Storage/storageAccounts/encryptionScopes:name"
	ContainerName    = "Microsoft.Storage/storageAccounts/blobServices/containers:name"
	ContainerMeta    = "Microsoft.Storage/storageAccounts/blobServices/containers/metadata"
	BlobPath         = blobs + ":path"
	IsCurrentVersion = blobs + ":isCurrentVersion"
	BlobPrefix       = blobs + ":prefix"
	ListInclude      = blobs + ":include"
	VersionID        = blobs + ":versionId"
	Snapshot         = blobs + ":snapshot"
	BlobTag          = blobs + "/tags"
	BlobTagKeys      = blobs + "/tags&$keys$&"
	QueueName        = "Microsoft.Storage/storageAccounts/queueServices/queues:name"
	RoleDefinitionID = roleAssignments + ":RoleDefinitionId"
	PrincipalID      = roleAssignments + ":PrincipalId"
	PrincipalType    = roleAssignments + ":PrincipalType"
	IsPrivateLink    = "isPrivateLink"
	PrivateEndpoint  = "Microsoft.Network/privateEndpoints"
	Subnet           = "Microsoft.Network/virtualNetworks/subnets"
	UtcNow           = "UtcNow"
	SecurityAttr     = "Microsoft.Directory/CustomSecurityAttributes/Id"
)

// attributes is every one Microsoft documents, read 2026-12-23 from
// "storage/blobs/storage-auth-abac-attributes",
// "storage/queues/queues-auth-abac-attributes" and "role-based-access-control/
// conditions-authorization-actions-attributes". Which operations each applies
// to is Facts' business.
var attributes = []struct {
	source, name string
	typ          valueType
	keyed, list  bool
}{
	{Resource, AccountName, typeString, false, false},
	{Resource, IsHNSEnabled, typeBool, false, false},
	{Resource, EncryptionScope, typeString, false, false},
	{Resource, ContainerName, typeString, false, false},
	{Resource, ContainerMeta, typeString, true, false},
	{Resource, BlobPath, typeString, false, false},
	{Resource, IsCurrentVersion, typeBool, false, false},
	{Resource, BlobTag, typeString, true, false},
	{Resource, BlobTagKeys, typeString, false, true},
	{Resource, QueueName, typeString, false, false},
	{Resource, RoleDefinitionID, typeGUID, false, false},
	{Resource, PrincipalID, typeGUID, false, false},
	{Resource, PrincipalType, typeString, false, false},
	{Request, BlobPrefix, typeString, false, false},
	{Request, ListInclude, typeString, false, true},
	{Request, VersionID, typeDateTime, false, false},
	{Request, Snapshot, typeDateTime, false, false},
	{Request, BlobTag, typeString, true, false},
	{Request, BlobTagKeys, typeString, false, true},
	{Request, RoleDefinitionID, typeGUID, false, false},
	{Request, PrincipalID, typeGUID, false, false},
	{Request, PrincipalType, typeString, false, false},
	{Environment, IsPrivateLink, typeBool, false, false},
	{Environment, PrivateEndpoint, typeString, false, false},
	{Environment, Subnet, typeString, false, false},
	{Environment, UtcNow, typeDateTime, false, false},
	{Principal, SecurityAttr, typeAny, true, false},
}

// tagKey is a tag's name as a condition writes it. The suffix is part of the
// form: keys are case sensitive, and Microsoft's own error for a name whose
// dollar signs a shell has eaten is "Resource attribute ...tags:Project<$> is
// not valid".
var tagKey = regexp.MustCompile(`^(.+)<\$key_case_sensitive\$>$`)

func parseAttribute(source, name string) (Attribute, error) {
	a := Attribute{Source: source, text: name}
	for _, known := range attributes {
		if source != known.source {
			continue
		}
		if !known.keyed {
			// "Attributes and values listed are considered
			// case-insensitive, unless stated otherwise."
			if strings.EqualFold(name, known.name) {
				a.Name, a.typ, a.list = known.name, known.typ, known.list
				return a, nil
			}
			continue
		}
		n := len(known.name)
		if len(name) <= n+1 || !strings.EqualFold(name[:n], known.name) || name[n] != ':' {
			continue
		}
		a.Name, a.Key, a.typ = known.name, name[n+1:], known.typ
		if known.name == BlobTag {
			m := tagKey.FindStringSubmatch(a.Key)
			if m == nil {
				break
			}
			a.Key = m[1]
		}
		return a, nil
	}
	switch source {
	case Resource, Request, Environment, Principal:
		return a, invalid("%s attribute %s is not valid.", source, name)
	}
	return a, invalid("@%s is not where an attribute comes from: @Resource, @Request, @Environment and @Principal are", source)
}
