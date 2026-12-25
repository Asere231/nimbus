package aws

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
)

// Instance credentials: what an instance profile is FOR.
//
// An instance launched with a profile reads its role's credentials from
// IMDS, which is how code on EC2 authenticates with no key on disk. botocore
// asks for latest/meta-data/iam/security-credentials/ to learn the role
// name, then for that path plus the name, and requires AccessKeyId,
// SecretAccessKey, Token and Expiration (InstanceMetadataFetcher, botocore
// 1.38.34). AWS documents the whole document as Code, LastUpdated, Type,
// AccessKeyId, SecretAccessKey, Token, Expiration (docs.aws.amazon.com/
// AWSEC2/latest/UserGuide/instance-metadata-security-credentials.html, read
// 2026-12-04).
//
// The identity is REAL rather than a lookalike: the key is the one
// sts:AssumeRole derives for the role (sessionKeyFor), which principal.go
// already maps back to the role. So with --enforce-iam a call made with
// these credentials is evaluated against the role's own policies -- its
// full permissions, with no session policy, as on EC2.
//
// What is Nimbus's choice rather than AWS's documented behaviour, and so is
// said here: an instance with no profile, or a profile with no role, answers
// 404 on these paths (the page that would say otherwise did not load); the
// refusal Code for a role that does not trust EC2 is Nimbus's wording; and
// and the credentials are minted fresh on each read with an hour's
// Expiration.
//
// That Expiration IS enforced since 2026-12-15: the deadline rides in the
// session token, MAC'd, so a credential read from here stops working when
// it says it will. botocore refreshes a refreshable credential 15 minutes
// before its expiry, and re-reads these paths to do it, so nothing inside
// a container ever presents an expired one. See sessiontoken.go.

// instanceCredentialLifetime is how long a minted credential says it lasts.
const instanceCredentialLifetime = time.Hour

// serviceKind marks a principal that is an AWS service, which is what a
// role's trust policy names when an instance profile hands it to EC2.
const serviceKind = "service"

// serveInstanceIAM answers everything under meta-data/iam/. It reports
// whether the path was one of them.
func (s *Server) serveInstanceIAM(w http.ResponseWriter, r *http.Request, i *instance, path string) bool {
	rest, ok := strings.CutPrefix(path, "meta-data/iam")
	if !ok || (rest != "" && !strings.HasPrefix(rest, "/")) {
		return false
	}
	rest = strings.TrimPrefix(rest, "/")
	w.Header().Set("Content-Type", "text/plain")

	if i.IamInstanceProfile == nil {
		http.NotFound(w, r)
		return true
	}
	var prof iamInstanceProfile
	if !s.loadResource(i.IamInstanceProfile.Arn, &prof) {
		http.NotFound(w, r)
		return true
	}
	roleName := ""
	if len(prof.Roles) > 0 {
		roleName = prof.Roles[0].RoleName
	}

	now := time.Now().UTC()
	stamp := now.Format("2006-01-02T15:04:05Z")
	switch {
	case rest == "":
		listing := "info"
		if roleName != "" {
			listing += "\nsecurity-credentials/"
		}
		_, _ = io.WriteString(w, listing)
	case rest == "info":
		writeIMDSJSON(w, map[string]string{
			"Code":               "Success",
			"LastUpdated":        stamp,
			"InstanceProfileArn": prof.Arn,
			"InstanceProfileId":  prof.InstanceProfileID,
		})
	case rest == "security-credentials/" || rest == "security-credentials":
		if roleName == "" {
			http.NotFound(w, r)
			return true
		}
		_, _ = io.WriteString(w, roleName)
	case strings.HasPrefix(rest, "security-credentials/"):
		asked := strings.TrimPrefix(rest, "security-credentials/")
		if roleName == "" || asked != roleName {
			http.NotFound(w, r)
			return true
		}
		// Read fresh, so a trust policy changed since launch is the one
		// that decides.
		var role iamRole
		if s.loadIAM("role", roleName, &role) != nil {
			http.NotFound(w, r)
			return true
		}
		if d := s.ec2MayAssume(r, role); !d.Allowed {
			// 200 with Code and Message: what botocore logs and reads as
			// "no credentials" rather than retrying.
			writeIMDSJSON(w, map[string]string{
				"Code":        "AssumeRoleUnauthorizedAccess",
				"LastUpdated": stamp,
				"Message": "EC2 cannot assume the role " + role.Arn + ": its trust policy does not " +
					"allow ec2.amazonaws.com to perform sts:AssumeRole (Nimbus's wording; " +
					d.Reason + ")",
			})
			return true
		}
		// ONE deadline, in the token and in Expiration. botocore reads
		// Expiration and refreshes 15 minutes before it (advisory, 10
		// mandatory), so a container never presents an expired one --
		// this is what makes the hour real rather than decorative.
		deadline := now.Add(instanceCredentialLifetime).Truncate(time.Second)
		writeIMDSJSON(w, map[string]string{
			"Code":            "Success",
			"LastUpdated":     stamp,
			"Type":            "AWS-HMAC",
			"AccessKeyId":     sessionKeyFor(role.Arn),
			"SecretAccessKey": stableID(role.Arn+"/secret", 40),
			"Token":           s.sessionTokenFor(role.Arn, s.instanceSession(role.Arn, i.InstanceID), deadline),
			"Expiration":      deadline.Format("2006-01-02T15:04:05Z"),
		})
	default:
		http.NotFound(w, r)
	}
	return true
}

// ec2MayAssume asks the role's trust policy whether EC2 may assume it,
// which is what an instance profile requires of its role.
func (s *Server) ec2MayAssume(r *http.Request, role iamRole) authz.Decision {
	return s.serviceMayAssume(r, "ec2.amazonaws.com", role)
}

// serviceMayAssume asks the role's trust policy whether an AWS service --
// EC2 for an instance profile, Lambda for an execution role -- may assume
// it. The request supplies the condition context.
func (s *Server) serviceMayAssume(r *http.Request, service string, role iamRole) authz.Decision {
	rules := s.policies.rules([]policyDocument{{
		Source:   "the trust policy of " + role.Arn,
		Document: role.AssumeRolePolicyDocument,
		Kind:     resourcePolicy,
		Attached: role.Arn,
	}})
	principal := authz.Principal{ID: service, Name: service, Kind: serviceKind}
	return authz.Evaluate(authz.Request{
		Principal: principal,
		Action:    "sts:AssumeRole",
		Resource:  role.Arn,
		Context:   s.withTags(caller{}, role.Arn, s.conditionContext(r, principal)),
	}, rules)
}

func writeIMDSJSON(w http.ResponseWriter, v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	_, _ = w.Write(b)
}

// loadResource reads a stored body by id.
func (s *Server) loadResource(id string, into any) bool {
	res, err := s.store.Get(id)
	if err != nil {
		return false
	}
	return json.Unmarshal(res.Body, into) == nil
}
