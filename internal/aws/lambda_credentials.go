package aws

import (
	"net/http"
	"net/url"
	"strings"
)

// executionRoleCredentials are what a handler calls AWS with: its
// execution role's temporary credentials, as real Lambda hands the runtime
// AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_SESSION_TOKEN
// (docs.aws.amazon.com/lambda/latest/dg/configuration-envvars-runtime.html).
//
// The key is the one sts:AssumeRole and instance metadata derive for the
// role (sessionKeyFor), which principal.go maps back to it -- so with
// --enforce-iam each call is decided by the role's policies AS THEY ARE
// when the call is made, and editing a policy needs no redeploy. Until
// this existed every handler got the key "nimbus" and ran as the account
// root.
//
// Decided when the container starts: a role that does not exist, or whose
// trust policy does not let lambda.amazonaws.com assume it, gives the
// handler a temporary key matching NO role, which principal.go refuses
// rather than treating as root. Real Lambda would refuse the CREATE
// instead ("The role defined for the function cannot be assumed by
// Lambda"); Nimbus accepts it, a stated divergence, because a create
// checking its role would break every configuration that names a role it
// has not made -- the tests here among them.
func (s *Server) executionRoleCredentials(fn *lambdaFunction) map[string]string {
	// NO deadline, deliberately, and this is the one minting site that
	// has none. The credentials go into the container's environment at
	// `docker run`, and Docker cannot change a running container's
	// environment -- the fact GCE boot scripts already paid for. Real
	// Lambda refreshes them in place; Nimbus cannot. So a deadline here
	// would stop a function that merely stayed up, with no way at all to
	// recover, which is worse than a credential outliving its stated
	// life. Pinned by TestALambdasCredentialsCarryNoDeadline and recorded
	// under Known limits in docs/ROADMAP.md.
	session := sessionTokenWithoutDeadline(fn.Role, fn.FunctionName)
	if s.lambdaMayAssume(fn.Role) {
		return map[string]string{
			"AWS_ACCESS_KEY_ID":     sessionKeyFor(fn.Role),
			"AWS_SECRET_ACCESS_KEY": stableID(fn.Role+"/secret", 40),
			"AWS_SESSION_TOKEN":     session,
		}
	}
	// Derived from the function rather than the role, so it can never be
	// the session key of a role that exists.
	unmatched := "ASIA" + strings.ToUpper(stableID("unassumable/"+fn.FunctionArn, 16))
	return map[string]string{
		"AWS_ACCESS_KEY_ID":     unmatched,
		"AWS_SECRET_ACCESS_KEY": stableID(unmatched+"/secret", 40),
		"AWS_SESSION_TOKEN":     session,
	}
}

// lambdaMayAssume reports whether the role exists and trusts Lambda.
func (s *Server) lambdaMayAssume(roleARN string) bool {
	res, err := s.store.Get(roleARN)
	if err != nil || res.Type != typeRole {
		return false
	}
	var role iamRole
	if !s.loadResource(roleARN, &role) {
		return false
	}
	// There is no request here, so the condition context describes the
	// one the Lambda service would make: from loopback, over plain HTTP.
	stand := &http.Request{
		Method: http.MethodPost, URL: &url.URL{Path: "/"},
		RemoteAddr: "127.0.0.1:0", Header: http.Header{},
	}
	return s.serviceMayAssume(stand, "lambda.amazonaws.com", role).Allowed
}
