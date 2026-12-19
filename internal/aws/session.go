package aws

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
)

// What a role SESSION carries beyond its role: policies that narrow it, and
// tags that describe it.
//
// AssumeRole can narrow the session it starts: an inline policy, managed
// policies by ARN, or both, and the session may then do only what the role
// AND one of them allow. Nimbus dropped all of it until 2026-12-19, so a
// session handed out with a read-only policy could do whatever the role
// could. It can also tag the session, which is how an attribute-based policy
// learns who is behind a shared role; those were dropped too.
//
// # Where it is kept
//
// In the session token, as the deadline already is (sessiontoken.go), signed
// with the same secret:
//
//	nimbus/<session id>.<deadline>.<facts>.<mac>
//
// so nothing is stored, nothing needs cleaning up and a restart loses
// nothing. Two things make that safe:
//
//   - The access key of such a session is NOT the role's. It is derived from
//     the role and the facts together, so the key alone matches no role, and
//     a request that leaves the token out -- or sends another session's --
//     has no permissions rather than all of the role's.
//   - The mac covers the facts, so a session cannot edit its own limit.
//
// A session with none of this keeps the plain key and token it always had.

// sessionFacts is what travels in the token. The names are short because the
// token is a header on every request.
type sessionFacts struct {
	Role string `json:"r"`
	// Policy is the inline session policy, and PolicyArns the managed ones.
	Policy     string   `json:"p,omitempty"`
	PolicyArns []string `json:"a,omitempty"`
	// Tags are the session's own, a key and a value each, and Transitive the
	// keys of those a session started from this one inherits.
	Tags       [][2]string `json:"t,omitempty"`
	Transitive []string    `json:"x,omitempty"`
}

// plain reports whether the session is its role and nothing more.
func (f sessionFacts) plain() bool {
	return f.Policy == "" && len(f.PolicyArns) == 0 && len(f.Tags) == 0
}

func (f sessionFacts) encode() string {
	b, _ := json.Marshal(f)
	return base64.RawURLEncoding.EncodeToString(b)
}

// The limits on session policies, from the AssumeRole
// reference (read 2026-12-19), "The plaintext that you use for both inline and
// managed session policies can't exceed 2,048 characters" and "You can provide
// up to 10 managed policy ARNs".
const (
	maxSessionPolicyText = 2048
	maxSessionPolicyARNs = 10
)

// sessionFactsFrom reads and checks what an AssumeRole or an
// AssumeRoleWithWebIdentity asks the session to be limited to.
func (s *Server) sessionFactsFrom(roleARN string, p params) (sessionFacts, *apiError) {
	f := sessionFacts{Role: roleARN, Policy: p.str("Policy")}
	if f.Policy != "" {
		if _, err := compileDocument("the session policy", f.Policy, identityPolicy, ""); err != nil {
			return f, errorf(400, "MalformedPolicyDocument", "%v", err)
		}
	}
	for n := 1; p.str("PolicyArns.member."+strconv.Itoa(n)+".arn") != ""; n++ {
		f.PolicyArns = append(f.PolicyArns, p.str("PolicyArns.member."+strconv.Itoa(n)+".arn"))
	}
	if len(f.PolicyArns) > maxSessionPolicyARNs {
		return f, errorf(400, "ValidationError", "%d session policy ARNs were passed, and at most %d are allowed",
			len(f.PolicyArns), maxSessionPolicyARNs)
	}
	for _, arn := range f.PolicyArns {
		if doc := s.attachedDocument(attachedPolicy{PolicyArn: arn}); doc.Err != nil {
			// The reference documents no code for this. MalformedPolicyDocument
			// is the one it has for a session policy that cannot be used.
			return f, errorf(400, "MalformedPolicyDocument", "the session policy %s cannot be used: %v", arn, doc.Err)
		}
	}
	if size := f.policyText(); size > maxSessionPolicyText {
		return f, errorf(400, "PackedPolicyTooLarge", "the session policies are %d characters of plain text, and at most %d are allowed",
			size, maxSessionPolicyText)
	}
	return f, nil
}

func (f sessionFacts) policyText() int {
	n := len(f.Policy)
	for _, arn := range f.PolicyArns {
		n += len(arn)
	}
	return n
}

// packedSize is PackedPolicySize, the percentage of the allowance the
// policies and the tags use. AWS compresses both into a format it does not
// describe, so this is a percentage of the plain-text limits instead: zero
// for a session with neither, and rising with the same things.
func (f sessionFacts) packedSize() int {
	if f.plain() {
		return 0
	}
	n := 0
	for _, t := range f.Tags {
		n += len(t[0]) + len(t[1])
	}
	const allTags = maxSessionTags * (maxTagKey + maxTagValue)
	return max(1+f.policyText()*99/maxSessionPolicyText, 1+n*99/allTags)
}

// The limits on session tags, from the same reference: "You can pass up to 50
// session tags. The plaintext session tag keys can't exceed 128 characters, and
// the values can't exceed 256 characters."
const (
	maxSessionTags = 50
	maxTagKey      = 128
	maxTagValue    = 256
)

// passesSessionTags reports whether an AssumeRole asks for session tags, which
// is a second permission: sts:TagSession, from the caller and from the role's
// trust policy alike.
func passesSessionTags(p params) bool {
	return len(readIAMTags(p)) > 0 || p.str("TransitiveTagKeys.member.1") != ""
}

// addSessionTags reads an AssumeRole's tags into the session, and adds the
// transitive ones the caller's own session hands on.
//
// The reference gives each rule and no error code for any of them, so they
// are all ValidationError, which is what it has for a request that breaks a
// constraint.
func (f *sessionFacts) addSessionTags(p params, inherited []iamTag) *apiError {
	refuse := func(format string, args ...any) *apiError { return errorf(400, "ValidationError", format, args...) }
	seen := map[string]string{}
	for _, t := range inherited {
		f.Tags = append(f.Tags, [2]string{t.Key, t.Value})
		f.Transitive = append(f.Transitive, t.Key)
		seen[strings.ToLower(t.Key)] = "is inherited from the session that is assuming the role, and an inherited tag cannot be changed"
	}
	tags := readIAMTags(p)
	if len(tags) > maxSessionTags {
		return refuse("%d session tags were passed, and at most %d are allowed", len(tags), maxSessionTags)
	}
	for _, t := range tags {
		lower := strings.ToLower(t.Key)
		switch {
		case len([]rune(t.Key)) > maxTagKey || len([]rune(t.Value)) > maxTagValue:
			return refuse("the session tag %q is too long: a key has at most %d characters and a value %d", truncate(t.Key, 40), maxTagKey, maxTagValue)
		case strings.HasPrefix(lower, "aws:"):
			return refuse("the session tag key %q is reserved: no key may begin with aws:", t.Key)
		case seen[lower] != "":
			return refuse("the session tag %q %s", t.Key, seen[lower])
		}
		seen[lower] = "is passed twice, and a tag's key is the same one in any case"
		f.Tags = append(f.Tags, [2]string{t.Key, t.Value})
	}
	for _, key := range p.list("TransitiveTagKeys.member", "") {
		if !hasTag(tags, key) {
			return refuse("the transitive tag key %q is not one of the session tags passed", key)
		}
		f.Transitive = append(f.Transitive, key)
	}
	return nil
}

func hasTag(tags []iamTag, key string) bool {
	for _, t := range tags {
		if strings.EqualFold(t.Key, key) {
			return true
		}
	}
	return false
}

// tagCaller gives a caller the session's tags. They come before the role's,
// because the first of two with one key is the one that counts: "New session
// tags override existing assumed role ... tags with the same tag key,
// regardless of character case".
func (f sessionFacts) tagCaller(c *caller) {
	var own []iamTag
	for _, t := range f.Tags {
		own = append(own, iamTag{Key: t[0], Value: t[1]})
	}
	c.tags = append(own, c.tags...)
	for _, t := range own {
		for _, key := range f.Transitive {
			if strings.EqualFold(key, t.Key) {
				c.passesOn = append(c.passesOn, t)
				break
			}
		}
	}
}

// sessionLimit is the session's policies as one more layer (authz_layers.go).
// Any of them may allow a request; one of them must.
func (s *Server) sessionLimit(f sessionFacts) []limit {
	if f.Policy == "" && len(f.PolicyArns) == 0 {
		return nil
	}
	var docs []policyDocument
	if f.Policy != "" {
		docs = append(docs, policyDocument{Source: "the session policy", Document: f.Policy})
	}
	for _, arn := range f.PolicyArns {
		doc := s.attachedDocument(attachedPolicy{PolicyArn: arn})
		doc.Source = "session policy " + arn
		docs = append(docs, doc)
	}
	return []limit{{name: "the session's own policy", docs: docs}}
}

// sessionKeyForFacts is the access key of a session, which is the role's own
// when the session is nothing more than the role.
func sessionKeyForFacts(f sessionFacts) string {
	if f.plain() {
		return sessionKeyFor(f.Role)
	}
	return "ASIA" + strings.ToUpper(stableID(f.Role+"\x00"+f.encode(), 16))
}

// factsOf reads a token's facts, checking the mac. ok is false for a token
// with none, which is most of them.
func (s *Server) factsOf(token string) (sessionFacts, bool) {
	parts := strings.Split(strings.TrimPrefix(token, sessionTokenPrefix), ".")
	if !strings.HasPrefix(token, sessionTokenPrefix) || len(parts) != 4 || !s.sessionMACMatches(parts) {
		return sessionFacts{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[2])
	var f sessionFacts
	if err != nil || json.Unmarshal(raw, &f) != nil {
		return sessionFacts{}, false
	}
	return f, true
}

// callerForCredential is callerForKey for a request, which has a session
// token beside its key. Only the two together name a narrowed session.
func (s *Server) callerForCredential(key, token string) (caller, bool) {
	if f, ok := s.factsOf(token); ok && key == sessionKeyForFacts(f) {
		var role iamRole
		if s.loadIAM("role", roleNameFromARN(f.Role), &role) == nil && role.Arn == f.Role {
			c := s.callerForRole(role)
			c.limits = append(c.limits, s.sessionLimit(f)...)
			f.tagCaller(&c)
			return c, true
		}
	}
	return s.callerForKey(key)
}
