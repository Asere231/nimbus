package aws

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
)

// What a role SESSION carries beyond its role.
//
// AssumeRole can narrow the session it starts: an inline policy, managed
// policies by ARN, or both, and the session may then do only what the role
// AND one of them allow. Nimbus dropped all of it until 2026-12-19, so a
// session handed out with a read-only policy could do whatever the role
// could.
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
}

// plain reports whether the session is its role and nothing more.
func (f sessionFacts) plain() bool { return f.Policy == "" && len(f.PolicyArns) == 0 }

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

// packedSize is PackedPolicySize, the percentage of the allowance used. AWS
// compresses into a format it does not describe, so this is a percentage of
// the plain-text limit instead: zero for a session with no policy, and
// rising with the same thing.
func (f sessionFacts) packedSize() int {
	if f.plain() {
		return 0
	}
	return 1 + f.policyText()*99/maxSessionPolicyText
}

// limits is the session's policies as one more layer (authz_layers.go). Any
// of them may allow a request; one of them must.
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
			return c, true
		}
	}
	return s.callerForKey(key)
}
