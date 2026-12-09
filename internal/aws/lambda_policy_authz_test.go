package aws

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A function's own resource policy, evaluated on the invoke path.
//
// It was stored and returned for GetPolicy since Lambda was built, and
// read by no decision -- the "accepted and inert" shape this file's
// neighbours keep finding. Two things had to be true before it could
// decide anything, and only the second is the evaluation: AddPermission
// stored EVERY principal under "Service", so an IAM caller could never
// match whatever the document said.

// lambdaCallAs is lambdaCall with a chosen access key, which is how a
// caller claims an identity here.
func lambdaCallAs(t *testing.T, s *Server, key, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization",
		"AWS4-HMAC-SHA256 Credential="+key+"/20261206/us-east-1/lambda/aws4_request, "+
			"SignedHeaders=content-type;host;x-amz-date, Signature=140c73865eeb")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

// createFn creates a function as the account root, which is unrestricted,
// so the test's own setup is never the thing being refused.
func createFn(t *testing.T, s *Server, name string) {
	t.Helper()
	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions", `{
		"FunctionName": "`+name+`", "Runtime": "python3.12",
		"Role": "arn:aws:iam::000000000000:role/lambda", "Handler": "app.handler",
		"Code": {"ZipFile": "`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("creating %s: %d %s", name, rec.Code, rec.Body)
	}
	waitSettled(t, s, name)
}

// addPermission is the AddPermission call, as the root.
func addPermission(t *testing.T, s *Server, fn, query, body string) *httptest.ResponseRecorder {
	t.Helper()
	path := "/2015-03-31/functions/" + fn + "/policy" + query
	rec, _ := lambdaCall(t, s, http.MethodPost, path, body)
	return rec
}

// policyOf reads the stored document back through GetPolicy.
func policyOf(t *testing.T, s *Server, fn string) map[string]any {
	t.Helper()
	rec, doc := lambdaCall(t, s, http.MethodGet, "/2015-03-31/functions/"+fn+"/policy", "")
	if rec.Code != 200 {
		t.Fatalf("get-policy: %d %s", rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(str(doc["Policy"])), &out); err != nil {
		t.Fatalf("the policy is not JSON: %v\n%s", err, rec.Body)
	}
	return out
}

// firstPrincipal is the Principal element of the first statement.
func firstPrincipal(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	sts, _ := doc["Statement"].([]any)
	if len(sts) == 0 {
		t.Fatalf("no statements in %v", doc)
	}
	st, _ := sts[0].(map[string]any)
	p, _ := st["Principal"].(map[string]any)
	return p
}

// An IAM principal belongs under "AWS" and a service under "Service".
// Before this, EVERY principal went under "Service", so a document naming
// a role misstated the principal's KIND -- which is why nothing could ever
// match it, whatever the evaluation did.
func TestAddPermissionClassifiesThePrincipalByKind(t *testing.T) {
	s, _ := newEnforcingLambdaServer(t)
	createFn(t, s, "fn")

	roleARN := "arn:aws:iam::000000000000:role/reader"
	if rec := addPermission(t, s, "fn", "", `{"StatementId":"byrole",
		"Action":"lambda:InvokeFunction","Principal":"`+roleARN+`"}`); rec.Code != 201 {
		t.Fatalf("add-permission for a role: %d %s", rec.Code, rec.Body)
	}
	p := firstPrincipal(t, policyOf(t, s, "fn"))
	if got := str(p["AWS"]); got != roleARN {
		t.Errorf(`an IAM role went under %v, want {"AWS": %q}`, p, roleARN)
	}
	if _, bad := p["Service"]; bad {
		t.Errorf("an IAM role is not a service principal: %v", p)
	}

	// And a service name is still a service.
	createFn(t, s, "fn2")
	if rec := addPermission(t, s, "fn2", "", `{"StatementId":"bysvc",
		"Action":"lambda:InvokeFunction","Principal":"events.amazonaws.com"}`); rec.Code != 201 {
		t.Fatalf("add-permission for a service: %d %s", rec.Code, rec.Body)
	}
	p2 := firstPrincipal(t, policyOf(t, s, "fn2"))
	if got := str(p2["Service"]); got != "events.amazonaws.com" {
		t.Errorf(`a service went under %v, want {"Service": "events.amazonaws.com"}`, p2)
	}
}

// The resource policy grants an invoke the caller's OWN policies do not.
// That is what a resource policy is for, and the direction a bucket policy
// already works in.
func TestAFunctionPolicyGrantsAnInvokeTheIdentityPolicyDoesNot(t *testing.T) {
	s, _ := newEnforcingLambdaServer(t)
	createFn(t, s, "fn")
	// An identity policy that allows something else entirely, so the
	// caller resolves to a real principal and holds no lambda permission.
	makeRole(t, s, "caller", `{"Version":"2012-10-17","Statement":[{
	  "Effect":"Allow","Action":"s3:ListAllMyBuckets","Resource":"*"}]}`)

	// Without the function policy: refused.
	rec := lambdaCallAs(t, s, "caller", http.MethodPost,
		"/2015-03-31/functions/fn/invocations", `{}`)
	if rec.Code != 403 {
		t.Fatalf("an invoke with no grant anywhere = %d, want 403\n%s", rec.Code, rec.Body)
	}

	// With it: allowed. The invoke then fails for want of a container,
	// which is a different answer from 403 -- there is no Docker here, and
	// what is under test is the decision rather than the handler.
	if rec := addPermission(t, s, "fn", "", `{"StatementId":"s1",
		"Action":"lambda:InvokeFunction",
		"Principal":"arn:aws:iam::000000000000:role/caller"}`); rec.Code != 201 {
		t.Fatalf("add-permission: %d %s", rec.Code, rec.Body)
	}
	rec = lambdaCallAs(t, s, "caller", http.MethodPost,
		"/2015-03-31/functions/fn/invocations", `{}`)
	if rec.Code == 403 {
		t.Errorf("the function policy did not grant the invoke:\n%s", rec.Body)
	}
}

// A policy scoped to an ALIAS does not grant $LATEST. That is the whole
// reason aliases are nameable in a policy, and the cross-alias refusal is
// the demonstration available with one account.
func TestAFunctionPolicyScopedToAnAliasDoesNotGrantLatest(t *testing.T) {
	s, _ := newEnforcingLambdaServer(t)
	createFn(t, s, "fn")
	makeRole(t, s, "caller", `{"Version":"2012-10-17","Statement":[{
	  "Effect":"Allow","Action":"s3:ListAllMyBuckets","Resource":"*"}]}`)

	// Publish a version and an alias for it, as the root.
	if rec, _ := lambdaCall(t, s, http.MethodPost,
		"/2015-03-31/functions/fn/versions", `{}`); rec.Code != 201 {
		t.Fatalf("publishing: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions/fn/aliases",
		`{"Name":"prod","FunctionVersion":"1"}`); rec.Code != 201 {
		t.Fatalf("creating the alias: %d %s", rec.Code, rec.Body)
	}

	// The grant names the alias only.
	if rec := addPermission(t, s, "fn", "?Qualifier=prod", `{"StatementId":"prodonly",
		"Action":"lambda:InvokeFunction",
		"Principal":"arn:aws:iam::000000000000:role/caller"}`); rec.Code != 201 {
		t.Fatalf("add-permission: %d %s", rec.Code, rec.Body)
	}
	// The statement's Resource must be the QUALIFIED arn, or it grants the
	// wrong thing -- real AWS evaluates an alias against the alias's own
	// ARN, not the version behind it.
	sts, _ := policyOf(t, s, "fn")["Statement"].([]any)
	st, _ := sts[0].(map[string]any)
	if res := str(st["Resource"]); !strings.HasSuffix(res, ":function:fn:prod") {
		t.Errorf("the statement's resource is %q, want the qualified arn", res)
	}

	// Invoking the alias is allowed...
	if rec := lambdaCallAs(t, s, "caller", http.MethodPost,
		"/2015-03-31/functions/fn/invocations?Qualifier=prod", `{}`); rec.Code == 403 {
		t.Errorf("the alias invoke was refused:\n%s", rec.Body)
	}
	// ...and $LATEST is not.
	if rec := lambdaCallAs(t, s, "caller", http.MethodPost,
		"/2015-03-31/functions/fn/invocations", `{}`); rec.Code != 403 {
		t.Errorf("$LATEST was invoked under a policy naming only the alias: %d\n%s",
			rec.Code, rec.Body)
	}
}

// With the flag off nothing is refused, here as everywhere.
func TestAFunctionPolicyRefusesNothingWithEnforcementOff(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	createFn(t, s, "fn")
	makeRole(t, s, "caller", `{"Version":"2012-10-17","Statement":[{
	  "Effect":"Allow","Action":"s3:ListAllMyBuckets","Resource":"*"}]}`)

	if rec := lambdaCallAs(t, s, "caller", http.MethodPost,
		"/2015-03-31/functions/fn/invocations", `{}`); rec.Code == 403 {
		t.Errorf("an invoke was refused with enforcement off:\n%s", rec.Body)
	}
}
