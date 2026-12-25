package aws

import (
	"encoding/xml"
	"net/http"
	"strings"
	"time"
)

// STS: who am I, and let me pretend to be somebody else.
//
// GetCallerIdentity is the first call almost anything makes -- the aws CLI
// uses it as a connectivity check, and the Terraform provider calls it
// unless skip_credentials_validation is set -- so it is also the smallest
// end-to-end proof that routing, the Query protocol and the XML namespaces
// all work.

const stsVersion = "2011-06-15"

func (s *Server) serveSTS(w http.ResponseWriter, r *http.Request) string {
	p, err := readParams(r)
	if err != nil {
		writeError(w, "sts", errorf(400, "MalformedInput", "reading the request: %v", err))
		return "bad sts request"
	}
	action := p.str("Action")
	switch action {
	case "GetCallerIdentity":
		s.getCallerIdentity(w, r)
	case "AssumeRole":
		s.assumeRole(w, r, p)
	case "AssumeRoleWithWebIdentity":
		s.assumeRoleWithWebIdentity(w, r, p)
	default:
		writeError(w, "sts", invalidAction("sts", action))
		return "unimplemented: sts " + action
	}
	return ""
}

type getCallerIdentityResponse struct {
	XMLName xml.Name `xml:"GetCallerIdentityResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		Arn     string `xml:"Arn"`
		UserID  string `xml:"UserId"`
		Account string `xml:"Account"`
	} `xml:"GetCallerIdentityResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

// getCallerIdentity answers with the principal the request RESOLVES to,
// not a fixed name. It is the one call whose whole job is to say who you
// are, so once a request can be attributed to a role it has to say so --
// otherwise there is no way to check which identity a tool is using before
// finding out the hard way, through a denial.
func (s *Server) getCallerIdentity(w http.ResponseWriter, r *http.Request) {
	c := s.resolveCaller(r, "sts")

	doc := getCallerIdentityResponse{Xmlns: namespaceFor("sts")}
	doc.Result.Account = s.cfg.AccountID
	doc.Result.Arn = c.Principal.ID
	if doc.Result.Arn == "" {
		doc.Result.Arn = s.accountARN()
	}
	// An opaque, stable id: AIDA for a user, AROA for a role. Derived from
	// the ARN rather than random so that two calls agree, which is the
	// rule every other id in Nimbus follows.
	prefix := "AIDA"
	if c.Principal.Kind == "role" {
		prefix = "AROA"
	}
	doc.Result.UserID = prefix + strings.ToUpper(stableID(doc.Result.Arn, 17))
	doc.Metadata.RequestID = requestID()
	writeXML(w, 200, doc)
}

type assumeRoleResponse struct {
	XMLName xml.Name `xml:"AssumeRoleResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Result  struct {
		Credentials struct {
			AccessKeyID     string `xml:"AccessKeyId"`
			SecretAccessKey string `xml:"SecretAccessKey"`
			SessionToken    string `xml:"SessionToken"`
			Expiration      string `xml:"Expiration"`
		} `xml:"Credentials"`
		AssumedRoleUser struct {
			Arn           string `xml:"Arn"`
			AssumedRoleID string `xml:"AssumedRoleId"`
		} `xml:"AssumedRoleUser"`
		PackedPolicySize int `xml:"PackedPolicySize"`
	} `xml:"AssumeRoleResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

// assumeRole hands back credentials that are never checked, because Nimbus
// never checks a signature. They are well-formed so that a client which
// parses or stores them is happy, and derived from the role so that two
// calls for the same role agree.
//
// What IS checked is the role's own trust policy, since 2026-12-08. The
// web-identity path and the instance-credentials path have consulted it
// since they were written; this one did not, so any caller could assume
// any role -- and the caller's identity policy, which the generic
// authorization path does check, is the wrong question: holding sts:* says
// nothing about whether a particular role is willing to be assumed. That
// asymmetry is the whole of what a trust policy is.
func (s *Server) assumeRole(w http.ResponseWriter, r *http.Request, p params) {
	roleARN := p.str("RoleArn")
	if roleARN == "" {
		writeError(w, "sts", errorf(400, "ValidationError",
			"1 validation error detected: Value null at 'roleArn' failed to satisfy constraint: Member must not be null"))
		return
	}
	sessionName := p.str("RoleSessionName")
	if sessionName == "" {
		sessionName = "nimbus"
	}
	if aerr := checkSessionName(sessionName); aerr != nil {
		writeError(w, "sts", aerr)
		return
	}
	name := roleARN
	if i := strings.LastIndex(roleARN, "/"); i >= 0 {
		name = roleARN[i+1:]
	}

	// The role may legitimately not be there. With the flag off this call
	// has always issued credentials for any ARN at all -- nothing is
	// verified, so there was nothing to look up -- and the examples and
	// TestAssumeRole rely on it. A role is addressed by ARN here and by
	// RoleName everywhere else in IAM, so the name is read off the ARN
	// rather than a second lookup path being invented.
	var role iamRole
	found := s.loadIAM("role", name, &role) == nil

	// Gated on --enforce-iam, unlike the two sibling paths, and the
	// difference is the principal rather than a change of heart. There the
	// principal is an OIDC provider or an AWS service, neither of which
	// has an "unmapped caller is root" fallback to land in, so the trust
	// policy is the only authorization there is and it decides always.
	// Here the caller is an ordinary IAM principal, and `resolveCaller`
	// does NOT consult the flag -- an access key that names a role
	// resolves to that role either way. So an unconditional check would
	// refuse a call that works today with the flag off, which is what
	// TestWithEnforcementOffNothingIsRefused exists to prevent.
	c := s.resolveCaller(r, "sts")
	if s.cfg.EnforceIAM {
		switch {
		case !found && !c.Principal.Unrestricted:
			// No role means no trust policy, and the trust policy is the
			// whole authorization for this call -- so there is nothing
			// that could allow it. Refused rather than handed credentials
			// for a role that is not there. What real STS answers when the
			// role is missing cannot be checked offline, so the message
			// says what Nimbus found rather than claiming AWS's wording.
			w.Header().Set(deniedReasonHeader, "no such role")
			writeError(w, "sts", errorf(403, "AccessDenied",
				"%s is not authorized to perform sts:AssumeRole on %s: "+
					"no role named %q exists in this account, so no trust policy allows it",
				describePrincipal(c.Principal), roleARN, name))
			return
		case found:
			actions := []string{"sts:AssumeRole"}
			if passesSessionTags(p) {
				actions = append(actions, "sts:TagSession")
			}
			for _, action := range actions {
				if d := s.callerMayAssume(r, c, role, action, tagging{Tags: readIAMTags(p)}); !d.Allowed {
					w.Header().Set(deniedReasonHeader, d.Reason)
					writeError(w, "sts", errorf(403, "AccessDenied",
						"%s is not authorized to perform %s on %s: %s",
						describePrincipal(c.Principal), action, role.Arn, d.Reason))
					return
				}
			}
		}
	}

	// The name IAM stored, when there is one, so the response agrees with
	// the resource rather than with the request's spelling.
	if found {
		name = role.RoleName
	}

	facts, aerr := s.sessionFactsFrom(roleARN, p)
	if aerr == nil {
		aerr = facts.addSessionTags(p, c.passesOn)
	}
	if aerr != nil {
		writeError(w, "sts", aerr)
		return
	}

	duration := time.Duration(p.intOr("DurationSeconds", 3600)) * time.Second

	doc := assumeRoleResponse{Xmlns: namespaceFor("sts")}
	creds := &doc.Result.Credentials
	// Derived from the role, which is what lets a later request carrying
	// this key be mapped BACK to the role -- see principal.go. The one
	// definition lives there, because two copies would drift and the
	// symptom would be a principal silently becoming root.
	creds.AccessKeyID = sessionKeyForFacts(facts)
	creds.SecretAccessKey = stableID(roleARN+"/secret", 40)
	// ONE deadline, in the token and in Expiration: two values for one
	// instant is how a client comes to believe a credential is good for
	// longer than the server will honour it. See sessiontoken.go.
	deadline := time.Now().Add(duration).Truncate(time.Second)
	creds.SessionToken = s.sessionTokenWith(facts, sessionName, deadline)
	creds.Expiration = deadline.UTC().Format(time.RFC3339)
	doc.Result.PackedPolicySize = facts.packedSize()
	doc.Result.AssumedRoleUser.Arn = "arn:aws:sts::" + s.cfg.AccountID +
		":assumed-role/" + name + "/" + sessionName
	doc.Result.AssumedRoleUser.AssumedRoleID = "AROA" + strings.ToUpper(stableID(roleARN, 17)) + ":" + sessionName
	doc.Metadata.RequestID = requestID()
	writeXML(w, 200, doc)
}
