package aws

import (
	"encoding/xml"
	"fmt"
	"slices"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Replication: a bucket whose new objects are copied to others.
//
// A copy keeps its key, its VERSION ID, its metadata and tags, its ACL and its
// lock. Only what is written after the configuration is copied. A replica is
// not copied on, so two buckets can replicate to each other, and deleting a
// version is not repeated at the other end, which is the point: a mistake or
// an intruder does not empty both. Delete markers are, if the rule says so.
//
// AWS does this some time after the upload. Nimbus does it before answering,
// so there is no moment when the copy is behind, and x-amz-replication-status
// goes straight to COMPLETED, or FAILED.
//
// docs.aws.amazon.com/AmazonS3/latest/userguide/replication-add-config.html
// and replication-what-is-isnot-replicated.html, read 2026-12-23.

type replicationXML struct {
	XMLName xml.Name          `xml:"ReplicationConfiguration"`
	Role    string            `xml:"Role"`
	Rules   []replicationRule `xml:"Rule"`
}

type statusXML struct {
	Status string `xml:"Status"`
}

func (s *statusXML) on() bool { return s != nil && s.Status == "Enabled" }

type replicationRule struct {
	ID       string             `xml:"ID"`
	Priority *int               `xml:"Priority"`
	Prefix   string             `xml:"Prefix"`
	Filter   *replicationFilter `xml:"Filter"`
	Status   string             `xml:"Status"`
	Source   *struct {
		KMS      *statusXML `xml:"SseKmsEncryptedObjects"`
		Replicas *statusXML `xml:"ReplicaModifications"`
	} `xml:"SourceSelectionCriteria"`
	Existing    *statusXML `xml:"ExistingObjectReplication"`
	Markers     *statusXML `xml:"DeleteMarkerReplication"`
	Destination struct {
		Bucket       string
		Account      string
		StorageClass string
		Translation  *struct{ Owner string } `xml:"AccessControlTranslation"`
		KMSKey       string                  `xml:"EncryptionConfiguration>ReplicaKmsKeyID"`
		Time         *statusXML              `xml:"ReplicationTime"`
		Metrics      *statusXML              `xml:"Metrics"`
	}
}

type replicationFilter struct {
	Prefix string    `xml:"Prefix"`
	Tag    *tagXML   `xml:"Tag"`
	Not    *notMatch `xml:"Not"`
	And    *struct {
		Prefix string    `xml:"Prefix"`
		Tags   []tagXML  `xml:"Tag"`
		Not    *notMatch `xml:"Not"`
	} `xml:"And"`
}

type notMatch struct {
	Prefix *string `xml:"Prefix"`
	Tag    *tagXML `xml:"Tag"`
	Or     *struct {
		Prefixes []string `xml:"Prefix"`
		Tags     []tagXML `xml:"Tag"`
	} `xml:"Or"`
}

// terms are a rule's prefix, the tags an object must all have, and the
// prefixes and tags any of which leaves it out.
func (rule *replicationRule) terms() (prefix string, tags []tagXML, noPrefix []string, noTags []tagXML) {
	prefix = rule.Prefix
	f := rule.Filter
	if f == nil {
		return
	}
	prefix = f.Prefix
	if f.Tag != nil {
		tags = append(tags, *f.Tag)
	}
	not := f.Not
	if f.And != nil {
		prefix, tags = f.And.Prefix, append(tags, f.And.Tags...)
		if f.And.Not != nil {
			not = f.And.Not
		}
	}
	if not != nil {
		if not.Prefix != nil {
			noPrefix = append(noPrefix, *not.Prefix)
		}
		if not.Tag != nil {
			noTags = append(noTags, *not.Tag)
		}
		if not.Or != nil {
			noPrefix, noTags = append(noPrefix, not.Or.Prefixes...), append(noTags, not.Or.Tags...)
		}
	}
	return
}

func (rule *replicationRule) byTag() bool {
	_, tags, _, noTags := rule.terms()
	return len(tags)+len(noTags) > 0
}

func (rule *replicationRule) matches(info objectInfo) bool {
	prefix, tags, noPrefix, noTags := rule.terms()
	has := func(t tagXML) bool { return slices.Contains(info.Tags, tag(t)) }
	if rule.Status != "Enabled" || !strings.HasPrefix(info.Key, prefix) || slices.ContainsFunc(noTags, has) ||
		slices.ContainsFunc(noPrefix, func(p string) bool { return strings.HasPrefix(info.Key, p) }) {
		return false
	}
	for _, t := range tags {
		if !has(t) {
			return false
		}
	}
	return true
}

func bucketNameOf(arn string) string { return strings.TrimPrefix(arn, "arn:aws:s3:::") }

// checkReplication reads a configuration and says what is wrong with it. It
// answers the document to keep, with a name for each rule that had none.
func (s *Server) checkReplication(b *bucket, body []byte) ([]byte, *apiError) {
	var doc replicationXML
	if aerr := decodeXML(body, "ReplicationConfiguration", &doc); aerr != nil {
		return nil, aerr
	}
	bad := func(format string, args ...any) ([]byte, *apiError) {
		return nil, errorf(400, "InvalidRequest", format, args...)
	}
	switch {
	case b.Versioning != "Enabled":
		return bad("Versioning must be 'Enabled' on the bucket to apply a replication configuration")
	case !strings.HasPrefix(doc.Role, "arn:aws:iam::"):
		return nil, errorf(400, "InvalidArgument", "Invalid Role specified in replication configuration")
	case len(doc.Rules) == 0 || len(doc.Rules) > 1000:
		return nil, malformedXML(fmt.Errorf("a replication configuration has 1 to 1,000 rules, not %d", len(doc.Rules)))
	}
	ids, priorities := map[string]bool{}, map[int]bool{}
	for i := range doc.Rules {
		rule := &doc.Rules[i]
		if rule.ID != "" && ids[rule.ID] {
			return nil, errorf(400, "InvalidArgument", "Rule Id must be unique")
		}
		ids[rule.ID] = true
		if rule.Status != "Enabled" && rule.Status != "Disabled" {
			return nil, malformedXML(fmt.Errorf("Status is %q; it must be Enabled or Disabled", rule.Status))
		}
		if rule.Filter != nil {
			if rule.Markers == nil {
				return bad("DeleteMarkerReplication must be specified for this version of Cross Region Replication configuration schema. Please refer to S3 Developer Guide for more information.")
			}
			if rule.Priority == nil && len(doc.Rules) > 1 {
				return bad("Priority must be specified for this version of Cross Region Replication configuration schema. Please refer to S3 Developer Guide for more information.")
			}
			if rule.Markers.on() && rule.byTag() {
				return bad("Delete marker replication is not supported if any Tag filter is specified. Please refer to S3 Developer Guide for more information.")
			}
		}
		if rule.Priority != nil {
			if priorities[*rule.Priority] {
				return bad("Found duplicated priorities. Please provide unique priorities")
			}
			priorities[*rule.Priority] = true
		}
		if rule.Existing.on() {
			return nil, errorf(501, "NotImplemented", "Nimbus does not replicate the objects a bucket already has; copy them in place and they are replicated as new")
		}
		to := rule.Destination
		target, aerr := s.loadBucket(bucketNameOf(to.Bucket))
		switch {
		case !strings.HasPrefix(to.Bucket, "arn:aws:s3:::") || aerr != nil:
			return bad("Destination bucket must exist.")
		case target.Name == b.Name:
			return bad("Destination bucket cannot be the same as the source bucket.")
		case target.Versioning != "Enabled":
			return bad("Destination bucket must have versioning enabled.")
		case b.Lock != nil && target.Lock == nil:
			return bad("The destination bucket must have Object Lock enabled, as the source bucket has")
		case to.Account != "" && to.Account != s.cfg.AccountID:
			return bad("Account %s does not own the destination bucket", to.Account)
		case to.Translation != nil && (to.Translation.Owner != "Destination" || to.Account == ""):
			return bad("AccessControlTranslation needs an Owner of Destination, and the Account")
		case rule.Source != nil && rule.Source.KMS.on() && to.KMSKey == "":
			return bad("ReplicaKmsKeyID must be specified if SseKmsEncryptedObjects tag is present.")
		}
	}
	return nameRules(body, doc.Rules), nil
}

// nameRules puts an ID into each rule sent without one, and leaves the rest of
// the document as it was: a client compares it with what it sent.
func nameRules(body []byte, rules []replicationRule) []byte {
	parts := strings.Split(string(body), "<Rule>")
	if len(parts) != len(rules)+1 {
		return body
	}
	for i, rule := range rules {
		if rule.ID == "" {
			parts[i+1] = "<ID>" + uuidLike() + "</ID>" + parts[i+1]
		}
	}
	return []byte(strings.Join(parts, "<Rule>"))
}

// replication is the bucket's configuration, nil when it has none.
func (b *bucket) replication() *replicationXML {
	raw := b.document("replication")
	if raw == "" {
		return nil
	}
	var doc replicationXML
	if decodeXML([]byte(raw), "ReplicationConfiguration", &doc) != nil {
		return nil
	}
	return &doc
}

// rulesFor is the rule that applies for each destination: of several to one
// bucket, the one with the highest priority.
func (c *replicationXML) rulesFor(info objectInfo) []*replicationRule {
	best := map[string]*replicationRule{}
	for i := range c.Rules {
		rule := &c.Rules[i]
		if !rule.matches(info) {
			continue
		}
		if strings.HasPrefix(info.Headers["x-amz-server-side-encryption"], "aws:kms") && (rule.Source == nil || !rule.Source.KMS.on()) {
			continue // encrypted under a key, which a rule has to opt into
		}
		held := best[rule.Destination.Bucket]
		if held == nil || rule.Priority != nil && held.Priority != nil && *rule.Priority > *held.Priority {
			best[rule.Destination.Bucket] = rule
		}
	}
	var out []*replicationRule
	for _, name := range sortedKeys(best) {
		out = append(out, best[name])
	}
	return out
}

const (
	replicaStatus   = "REPLICA"
	replicatedDone  = "COMPLETED"
	replicatedFault = "FAILED"
)

// replicate copies a new version, or a delete marker, to every bucket its
// rules name, and records how that went on the source. It is called with the
// source's turn held (replicating), so two writes of one key arrive in the
// order they were made.
func (s *Server) replicate(b *bucket, config *replicationXML, data []byte, info objectInfo) {
	status := ""
	for _, rule := range config.rulesFor(info) {
		if info.DeleteMarker && !(rule.Markers.on() || rule.Filter == nil && rule.Markers == nil) {
			continue
		}
		if why := s.replicateTo(b, config.Role, rule, data, info); why != "" {
			status = replicatedFault
			s.replicationFailed(b, rule, info, why)
		} else if status == "" {
			status = replicatedDone
		}
	}
	if status != "" {
		s.objects.update(b.Name, info.Key, info.VersionID, func(i *objectInfo) { i.Replication = status })
	}
}

func (s *Server) replicationFailed(b *bucket, rule *replicationRule, info objectInfo, why string) {
	s.bus.Publish(core.Event{Kind: "request", Action: "replication", Cloud: "aws", Method: "PUT", Status: 403,
		Path: "/" + bucketNameOf(rule.Destination.Bucket) + "/" + info.Key, Note: "replicating from " + b.Name + ": " + why})
	if rule.Destination.Metrics.on() {
		s.raise(b, info, s.s3InternalCause("Replication:OperationFailedReplication", "s3.amazonaws.com"))
	}
}

// replicaBucket is where a rule copies to, if S3 may write there as the role.
func (s *Server) replicaBucket(b *bucket, role string, rule *replicationRule, info objectInfo, actions ...string) (*bucket, string) {
	target, aerr := s.loadBucket(bucketNameOf(rule.Destination.Bucket))
	switch {
	case aerr != nil:
		return nil, "the destination bucket does not exist"
	case target.Versioning != "Enabled":
		return nil, "the destination bucket no longer has versioning enabled"
	}
	if s.cfg.EnforceIAM {
		var r iamRole
		if s.loadIAM("role", roleNameFromARN(role), &r) != nil || r.Arn != role {
			return nil, "the role " + role + " does not exist"
		}
		if d := s.serviceMayAssume(standInRequest(), "s3.amazonaws.com", r); !d.Allowed {
			return nil, "S3 may not assume the role: " + d.Reason
		}
	}
	for _, action := range actions {
		on := target.ARN + "/" + info.Key
		if strings.HasPrefix(action, "s3:Get") {
			on = b.ARN + "/" + info.Key
		}
		if d := s.roleMay(role, action, on); !d.Allowed {
			return nil, "the role may not " + action + ": " + d.Reason
		}
	}
	return target, ""
}

func (s *Server) replicateTo(b *bucket, role string, rule *replicationRule, data []byte, info objectInfo) string {
	if info.DeleteMarker {
		target, why := s.replicaBucket(b, role, rule, info, "s3:ReplicateDelete")
		if why != "" {
			return why
		}
		marker := info
		marker.Replication = replicaStatus
		s.objects.putReplica(target.Name, info.Key, nil, marker)
		s.raise(target, marker, s.s3InternalCause("ObjectRemoved:DeleteMarkerCreated", "s3.amazonaws.com"))
		return ""
	}
	actions := []string{"s3:GetObjectVersionForReplication", "s3:ReplicateObject"}
	if len(info.Tags) > 0 {
		actions = append(actions, "s3:GetObjectVersionTagging", "s3:ReplicateTags")
	}
	if info.ACL != nil {
		actions = append(actions, "s3:GetObjectVersionAcl")
	}
	if info.Lock != nil {
		actions = append(actions, "s3:GetObjectRetention", "s3:GetObjectLegalHold")
	}
	target, why := s.replicaBucket(b, role, rule, info, actions...)
	if why != "" {
		return why
	}
	copied := info
	copied.Replication = replicaStatus
	if rule.Destination.Translation != nil {
		copied.ACL = nil // it belongs to the destination's owner now
	}
	copied.Headers = map[string]string{}
	for name, v := range info.Headers {
		copied.Headers[name] = v
	}
	if class := rule.Destination.StorageClass; class != "" {
		copied.Headers["x-amz-storage-class"] = class
	}
	if key := rule.Destination.KMSKey; key != "" && strings.HasPrefix(copied.Headers["x-amz-server-side-encryption"], "aws:kms") {
		copied.Headers["x-amz-server-side-encryption-aws-kms-key-id"] = key
	}
	copied.Lock = target.Lock.withDefault(info.Lock, info.LastModified)
	s.objects.putReplica(target.Name, info.Key, data, copied)
	s.raise(target, copied, s.s3InternalCause("ObjectCreated:Put", "s3.amazonaws.com"))
	return ""
}

// replicateChange repeats a change of tags, ACL or lock on the copies a
// version already has. A change made ON a copy goes back only where the rule
// asks for replica modifications.
func (s *Server) replicateChange(b *bucket, config *replicationXML, info objectInfo) {
	done := map[string]bool{}
	for i := range config.Rules {
		rule := &config.Rules[i]
		name := bucketNameOf(rule.Destination.Bucket)
		if rule.Status != "Enabled" || done[name] || info.Replication == replicaStatus && (rule.Source == nil || !rule.Source.Replicas.on()) {
			continue
		}
		if _, there, ok := s.objects.getVersion(name, info.Key, info.VersionID); !ok || there.DeleteMarker {
			continue
		}
		done[name] = true
		target, why := s.replicaBucket(b, config.Role, rule, info, "s3:GetObjectVersionForReplication", "s3:ReplicateObject", "s3:ReplicateTags")
		if why != "" {
			s.replicationFailed(b, rule, info, why)
			continue
		}
		s.objects.update(target.Name, info.Key, info.VersionID, func(i *objectInfo) {
			i.Tags = info.Tags
			if info.Lock != nil {
				i.Lock = info.Lock
			}
			if rule.Destination.Translation == nil {
				i.ACL = info.ACL
			}
		})
	}
}
