package aws

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// The condition keys that are about tags.
//
//	aws:PrincipalTag/{key}   a tag of whoever asks: the role's or user's own,
//	                         and a session's on top of them
//	aws:ResourceTag/{key}    a tag of what is being acted on
//	ec2:ResourceTag/{key}    the same, under EC2's older name
//	aws:RequestTag/{key}     a tag the request carries
//	aws:TagKeys              the keys of those tags, or the ones it removes
//
// Refused by name until 2026-12-19, so an attribute-based policy could not be
// used at all. The rules are IAM's "AWS global condition context keys" page,
// read that day: the tag's KEY matches in any case and its value does not, and
// aws:ResourceTag is present "when the requested resource already has attached
// tags or in requests that create a resource with an attached tag".
//
// # Per resource, not per request
//
// A request that names two resources is asked about each, and each has tags of
// its own. So the resource's tags are added in decide, beside the question,
// and the request's go only to the resources that will carry them: tagging an
// instance as it is launched says nothing about the subnet it lands in.
//
// # Where there are none
//
// S3 buckets: AWS evaluates their tags only once attribute-based access
// control has been switched on for the bucket, which is a setting Nimbus does
// not have, so the key is absent there as it is in AWS by default. Absent, and
// not refused: that is the answer, rather than a gap.

// tagKeyPrefixes are the keys whose name ends in a tag's own key.
var tagKeyPrefixes = []string{"aws:principaltag/", "aws:resourcetag/", "ec2:resourcetag/", "aws:requesttag/"}

// tagKeysKey is the one key here with several values. They travel in the
// context as one string, because every other key is one, with a separator no
// tag key may contain.
const (
	tagKeysKey    = "aws:tagkeys"
	multiValueSep = "\x1f"
)

func isTagConditionKey(lowerKey string) bool {
	for _, prefix := range tagKeyPrefixes {
		if strings.HasPrefix(lowerKey, prefix) && len(lowerKey) > len(prefix) {
			return true
		}
	}
	return false
}

// tagging is what a request says about tags. The zero value is a request
// that says nothing.
type tagging struct {
	// Tags are the ones it sets, and Removes the keys it takes away.
	Tags    []iamTag
	Removes []string
}

// setTags puts one family of tag keys in a context. Two keys that differ only
// in case are one to a policy, and AWS says only that it matches one "but not
// both"; the first is kept.
func setTags(ctx map[string]string, prefix string, tags []iamTag) {
	for _, t := range tags {
		name := prefix + strings.ToLower(t.Key)
		if _, taken := ctx[name]; !taken {
			ctx[name] = t.Value
		}
	}
}

func copyContext(ctx map[string]string) map[string]string {
	out := make(map[string]string, len(ctx)+4)
	for k, v := range ctx {
		out[k] = v
	}
	return out
}

// withRequestTags is a context for one of the resources a request names.
func withRequestTags(ctx map[string]string, t tagging) map[string]string {
	if len(t.Tags) == 0 && len(t.Removes) == 0 {
		return ctx
	}
	out := copyContext(ctx)
	setTags(out, "aws:requesttag/", t.Tags)
	keys := append([]string{}, t.Removes...)
	for _, tag := range t.Tags {
		keys = append(keys, tag.Key)
	}
	out[tagKeysKey] = strings.Join(keys, multiValueSep)
	return out
}

// withTags adds what Nimbus knows without the request: the caller's tags and
// the resource's. In decide, so that the enforcement point, the explainer and
// a trust policy all see them.
func (s *Server) withTags(c caller, resource string, ctx map[string]string) map[string]string {
	tags, stored := s.resourceTags(resource)
	out := copyContext(ctx)
	setTags(out, "aws:principaltag/", c.tags)
	if !stored {
		// It does not exist yet, so its tags are the ones it is being given.
		const prefix = "aws:requesttag/"
		for k, v := range ctx {
			if strings.HasPrefix(k, prefix) {
				tags = append(tags, iamTag{Key: strings.TrimPrefix(k, prefix), Value: v})
			}
		}
	}
	setTags(out, "aws:resourcetag/", tags)
	if strings.HasPrefix(resource, "arn:aws:ec2:") {
		setTags(out, "ec2:resourcetag/", tags)
	}
	return out
}

// resourceTags reads the tags of the resource an ARN names. stored is false
// when there is no such resource.
func (s *Server) resourceTags(resource string) (tags []iamTag, stored bool) {
	f := strings.SplitN(resource, ":", 6)
	if len(f) < 6 || f[2] == "s3" {
		return nil, false
	}
	id, rest := resource, f[5]
	switch f[2] {
	case "ec2":
		kind, name, _ := strings.Cut(rest, "/")
		if id = name; kind == "key-pair" {
			k := keyPairByName(s, name)
			if k == nil {
				return nil, false
			}
			id = k.KeyPairID
		}
		// A VPC's default network ACL is there, untagged, before it is stored.
		if kind == "network-acl" && !s.store.Exists(id) && s.findNACL(id) != nil {
			return nil, true
		}
	case "dynamodb":
		// An index and a stream have the table's.
		if parts := strings.Split(rest, "/"); len(parts) > 2 {
			id = strings.Join(f[:5], ":") + ":" + parts[0] + "/" + parts[1]
		}
	case "lambda":
		// So do a version and an alias: only the function can be tagged.
		if parts := strings.Split(rest, ":"); len(parts) > 2 && parts[0] == "function" {
			id = strings.Join(f[:5], ":") + ":" + parts[0] + ":" + parts[1]
		}
	case "logs":
		// And a stream has its group's.
		if group, ok := strings.CutPrefix(rest, "log-group:"); ok {
			group, _, _ = strings.Cut(group, ":")
			id = s.logGroupARN(group)
		}
	}
	res, err := s.store.Get(id)
	if err != nil || res.Cloud != "aws" {
		return nil, false
	}
	return tagsIn(res), true
}

// tagsIn finds a stored resource's tags, whichever of the three shapes its
// service keeps them in.
func tagsIn(res *core.Resource) []iamTag {
	var body map[string]any
	if json.Unmarshal(res.Body, &body) != nil {
		return nil
	}
	for _, field := range []string{"tagSet", "tags", "nimbusTags", "Tags"} {
		switch v := body[field].(type) {
		case []any:
			return tagList(v)
		case map[string]any:
			return sortedTags(stringMap(v))
		}
	}
	return nil
}

// tagList reads [{"Key": k, "Value": v}], in either casing.
func tagList(v any) []iamTag {
	var out []iamTag
	for _, t := range objList(v) {
		key, value := str(t["Key"]), str(t["Value"])
		if key == "" {
			key, value = str(t["key"]), str(t["value"])
		}
		if key != "" {
			out = append(out, iamTag{Key: key, Value: value})
		}
	}
	return out
}

func sortedTags(m map[string]string) []iamTag {
	var out []iamTag
	for k, v := range m {
		out = append(out, iamTag{Key: k, Value: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// --- what each service's request says about tags --------------------------
//
// Which actions take a tag is AWS's service reference for each (read
// 2026-12-19). It is decided by the ACTION: a request can carry a parameter
// its action ignores, and a policy must not be satisfied by one.

// ec2TaggedOnCreate is the kinds of resource a create can tag as it makes
// them.
var ec2TaggedOnCreate = map[string][]string{
	"CreateVpc": {"vpc"}, "CreateSubnet": {"subnet"}, "CreateInternetGateway": {"internet-gateway"},
	"CreateRouteTable": {"route-table"}, "CreateSecurityGroup": {"security-group"},
	"AllocateAddress": {"elastic-ip"}, "CreateNetworkAcl": {"network-acl"},
	"CreateNatGateway": {"natgateway"}, "ImportKeyPair": {"key-pair"},
	"RunInstances": {"instance", "volume", "network-interface"},
}

// ec2Tagging is per resource: only the things being made are given the tags,
// and a tag specification is for one kind of them.
func (s *Server) ec2Tagging(p params, action string) func(string) tagging {
	switch action {
	case "CreateTags", "DeleteTags":
		var t tagging
		for _, tag := range readEC2Tags(p) {
			if action == "DeleteTags" {
				t.Removes = append(t.Removes, tag.Key)
			} else {
				t.Tags = append(t.Tags, iamTag(tag))
			}
		}
		return func(string) tagging { return t }
	}
	byKind := map[string]tagging{}
	for _, kind := range ec2TaggedOnCreate[action] {
		var t tagging
		for _, tag := range readTagSpecifications(p, kind) {
			t.Tags = append(t.Tags, iamTag(tag))
		}
		byKind[kind] = t
	}
	return func(resource string) tagging {
		kind, _, _ := strings.Cut(resource[strings.LastIndex(resource, ":")+1:], "/")
		return byKind[kind]
	}
}

// readEC2Tags is the tags CreateTags and DeleteTags name.
func readEC2Tags(p params) []tag {
	var out []tag
	for i := 1; p.str(fmt.Sprintf("Tag.%d.Key", i)) != ""; i++ {
		out = append(out, tag{Key: p.str(fmt.Sprintf("Tag.%d.Key", i)), Value: p.str(fmt.Sprintf("Tag.%d.Value", i))})
	}
	return out
}

func iamTagging(p params, action string) tagging {
	switch action {
	case "UntagRole", "UntagUser":
		// The handler takes away the keys of both.
		t := tagging{Removes: p.list("TagKeys.member", "")}
		for _, tag := range readIAMTags(p) {
			t.Removes = append(t.Removes, tag.Key)
		}
		return t
	case "TagRole", "TagUser", "CreateRole", "CreateUser", "CreatePolicy",
		"CreateInstanceProfile", "CreateOpenIDConnectProvider":
		return tagging{Tags: readIAMTags(p)}
	}
	return tagging{}
}

func dynamoTagging(action string, body map[string]any) tagging {
	switch action {
	case "CreateTable", "TagResource":
		return tagging{Tags: tagList(body["Tags"])}
	case "UntagResource":
		return tagging{Removes: strList(body["TagKeys"])}
	}
	return tagging{}
}

func logsTagging(action string, body map[string]any) tagging {
	switch action {
	case "CreateLogGroup", "TagResource", "TagLogGroup":
		return tagging{Tags: sortedTags(stringMap(body["tags"]))}
	case "UntagResource", "UntagLogGroup":
		if keys := stringList(body["tagKeys"]); len(keys) > 0 {
			return tagging{Removes: keys}
		}
		return tagging{Removes: stringList(body["tags"])}
	}
	return tagging{}
}

// bodyTags reads the tags of a REST call, which are a map in its JSON body.
func bodyTags(r *http.Request, field string) func(string) tagging {
	var body map[string]any
	if readJSON(r, &body) != nil {
		return nil
	}
	return sameTags(tagging{Tags: sortedTags(stringMap(body[field]))})
}
