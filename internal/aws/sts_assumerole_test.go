package aws

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Plain sts:AssumeRole and the role's own trust policy.
//
// The web-identity path (sts_webidentity.go) and the instance-credentials
// path (ec2_imds_creds.go) have consulted the trust policy since they were
// written; this one did not, so any caller could assume any role. The
// decision is the same `authz.Evaluate` over the same document -- what
// differs is the principal, which here is an ordinary IAM caller rather
// than an OIDC provider or an AWS service.

// assumeRoleAs calls AssumeRole with a credential scope naming `key`,
// which is how a caller claims an identity here.
func assumeRoleAs(t *testing.T, s *Server, key, roleARN string) (int, string) {
	t.Helper()
	form := url.Values{
		"Action":          {"AssumeRole"},
		"Version":         {stsVersion},
		"RoleArn":         {roleARN},
		"RoleSessionName": {"probe"},
	}
	rec := asKey(t, s, key, "sts", http.MethodPost, "/", form.Encode())
	return rec.Code, rec.Body.String()
}

// trustsService is the trust policy almost every role in the examples
// carries: it names an AWS service and no IAM principal at all, so no
// caller may assume it directly.
const trustsService = `{"Version":"2012-10-17","Statement":[{
  "Effect":"Allow","Action":"sts:AssumeRole",
  "Principal":{"Service":"ec2.amazonaws.com"}}]}`

// allowsAssumeRole is the CALLER's own identity policy. It has to allow
// sts:AssumeRole, because the generic authorization path already checks
// that (authz_request.go classifies the action with the role ARN as its
// resource) -- so without it a test would be refused before the trust
// policy was ever read, and would pass for the wrong reason.
const allowsAssumeRole = `{"Version":"2012-10-17","Statement":[{
  "Effect":"Allow","Action":"sts:AssumeRole","Resource":"*"}]}`

// makeRoleTrusting creates a role with a given trust policy and no
// permissions, through the IAM API so the test takes Terraform's path.
func makeRoleTrusting(t *testing.T, s *Server, name, trust string) string {
	t.Helper()
	form := url.Values{"Action": {"CreateRole"}, "Version": {iamVersion},
		"RoleName": {name}, "AssumeRolePolicyDocument": {trust}}
	if code, body := query(t, s, "iam", form.Encode()); code != 200 {
		t.Fatalf("creating role %s: %d %s", name, code, body)
	}
	return "arn:aws:iam::" + s.cfg.AccountID + ":role/" + name
}

// A caller the trust policy does not name cannot assume the role. This is
// the whole of the item: before it, the call succeeded for anybody.
func TestPlainAssumeRoleConsultsTheTrustPolicy(t *testing.T) {
	s := newEnforcingServer(t, "")
	// A wildcard identity policy, deliberately: the point is that holding
	// sts:* is not enough when the trust policy does not name you.
	makeRole(t, s, "app", `{"Version":"2012-10-17","Statement":[{
	  "Effect":"Allow","Action":"*","Resource":"*"}]}`)
	target := makeRoleTrusting(t, s, "target", trustsService)

	code, body := assumeRoleAs(t, s, "app", target)
	if code == 200 {
		t.Fatalf("a role trusting only ec2.amazonaws.com was assumed by role/app:\n%s", body)
	}
	if !strings.Contains(body, "AccessDenied") {
		t.Errorf("want AccessDenied, got %d:\n%s", code, body)
	}
	// The refusal must name both ends: which caller, and which role's
	// policy refused it. Naming only one sends somebody to the wrong file.
	if !strings.Contains(body, "role/app") {
		t.Errorf("the refusal does not name the caller:\n%s", body)
	}
	if !strings.Contains(body, target) {
		t.Errorf("the refusal does not name the role:\n%s", body)
	}
	// An identity policy allowing sts:* is NOT enough -- role/app above
	// has Action "*" on "*". Only the trust policy decides who may assume
	// a role, which is the thing that makes a trust policy a trust policy.
}

// And a trust policy that names the caller allows it, with real
// credentials coming back.
func TestATrustPolicyNamingTheCallerAllowsAssumeRole(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeRole(t, s, "app", allowsAssumeRole)
	callerARN := "arn:aws:iam::" + s.cfg.AccountID + ":role/app"
	target := makeRoleTrusting(t, s, "target", `{"Version":"2012-10-17","Statement":[{
	  "Effect":"Allow","Action":"sts:AssumeRole",
	  "Principal":{"AWS":"`+callerARN+`"}}]}`)

	code, body := assumeRoleAs(t, s, "app", target)
	if code != 200 {
		t.Fatalf("the named caller was refused: %d\n%s", code, body)
	}
	var doc assumeRoleResponse
	if err := xml.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Result.Credentials.AccessKeyID == "" {
		t.Errorf("no credentials came back:\n%s", body)
	}
	// The caller's own identity policy says nothing about sts, and that is
	// correct: the trust policy is the whole authorization, as it is on
	// the web-identity path.
}

// The account root assumes anything, because it is unrestricted and
// `authz.Evaluate` short-circuits before reading a document. That is what
// keeps every existing example applying with enforcement ON.
func TestTheRootCallerAssumesARoleItIsNotNamedIn(t *testing.T) {
	s := newEnforcingServer(t, "")
	target := makeRoleTrusting(t, s, "target", trustsService)

	// "nimbus" names no role, so it resolves to the account root.
	if code, body := assumeRoleAs(t, s, "nimbus", target); code != 200 {
		t.Fatalf("the root caller was refused: %d\n%s", code, body)
	}
}

// With the flag OFF nothing is refused, including this. A key that names a
// real role resolves to that role whether or not enforcement is on
// (resolveCaller does not consult the flag), so an unconditional check
// here would refuse a call that works today -- which is what
// TestWithEnforcementOffNothingIsRefused exists to prevent.
func TestAssumeRoleIsNotRefusedWithEnforcementOff(t *testing.T) {
	s := newTestServer(t)
	makeRole(t, s, "app", allowsAssumeRole)
	target := makeRoleTrusting(t, s, "target", trustsService)

	if code, body := assumeRoleAs(t, s, "app", target); code != 200 {
		t.Fatalf("AssumeRole was refused with enforcement off: %d\n%s", code, body)
	}
}

// A role that does not exist has no trust policy, so under enforcement
// nothing can allow the call. Before this, a made-up ARN was handed
// well-formed credentials, which made a typo in a Terraform assume_role
// block look like it had worked.
func TestAssumeRoleOnAMissingRoleIsRefusedUnderEnforcement(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeRole(t, s, "app", allowsAssumeRole)

	code, body := assumeRoleAs(t, s, "app",
		"arn:aws:iam::"+s.cfg.AccountID+":role/nosuchrole")
	if code == 200 {
		t.Fatalf("assuming a role that does not exist succeeded:\n%s", body)
	}
	if !strings.Contains(body, "AccessDenied") {
		t.Errorf("want AccessDenied, got %d:\n%s", code, body)
	}
	// The reason has to say the role is absent, or somebody goes looking
	// for a policy mistake in a role that was never created.
	if !strings.Contains(body, "nosuchrole") {
		t.Errorf("the refusal does not name the missing role:\n%s", body)
	}

	// And with the flag OFF it is unchanged: credentials for any ARN,
	// which is what TestAssumeRole has always asserted.
	off := newTestServer(t)
	if code, body := assumeRoleAs(t, off, "app",
		"arn:aws:iam::"+off.cfg.AccountID+":role/nosuchrole"); code != 200 {
		t.Errorf("a missing role was refused with enforcement off: %d\n%s", code, body)
	}
}
