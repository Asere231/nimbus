package aws

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type session struct{ key, token string }

// assume starts a session of a role, with whatever else the form carries.
func assume(t *testing.T, s *Server, role string, more url.Values) (session, assumeRoleResponse) {
	t.Helper()
	form := url.Values{"Action": {"AssumeRole"}, "Version": {stsVersion},
		"RoleArn": {s.iamARN("role", "/", role)}, "RoleSessionName": {"sess"}}
	for k, v := range more {
		form[k] = v
	}
	code, body := query(t, s, "sts", form.Encode())
	if code != 200 {
		t.Fatalf("AssumeRole %v: %d %s", more, code, body)
	}
	var doc assumeRoleResponse
	if err := xml.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	return session{doc.Result.Credentials.AccessKeyID, doc.Result.Credentials.SessionToken}, doc
}

func asNarrowed(t *testing.T, s *Server, c session, service, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if service != "s3" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	}
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.key+"/20261110/us-east-1/"+service+
		"/aws4_request, SignedHeaders=host;x-amz-date, Signature=2c90a61f")
	if c.token != "" {
		r.Header.Set("X-Amz-Security-Token", c.token)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec
}

// A session policy was dropped: a session limited to ec2:DescribeVpcs created
// a bucket, inline and by ARN alike (measured 2026-12-19, aws-cli 1.40.33).
func TestASessionPolicyLimitsTheSession(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "docs")
	makeRole(t, s, "full", allowAll)
	makeRole(t, s, "reader", allowReads)
	makePolicy(t, s, "reads", allowReads)
	writes := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:PutObject","Resource":"*"}]}`
	reads, arn := url.Values{"Policy": {allowReads}}, url.Values{"PolicyArns.member.1.arn": {"arn:aws:iam::000000000000:policy/reads"}}
	can := func(c session) (read, write int) {
		return asNarrowed(t, s, c, "s3", http.MethodGet, "/docs?list-type=2", "").Code,
			asNarrowed(t, s, c, "s3", http.MethodPut, "/docs/x", "hello").Code
	}
	for _, c := range []struct {
		what, role  string
		with        url.Values
		read, write int
	}{
		{"no session policy", "full", nil, 200, 200},
		{"an inline one", "full", reads, 200, 403},
		{"a managed one", "full", arn, 200, 403},
		{"one of each, either of which may allow", "full",
			url.Values{"Policy": {writes}, "PolicyArns.member.1.arn": arn["PolicyArns.member.1.arn"]}, 200, 200},
		{"one that allows more than the role", "reader", url.Values{"Policy": {allowAll}}, 200, 403},
		{"one that denies", "full", url.Values{"Policy": {`{"Version":"2012-10-17","Statement":[
			{"Effect":"Allow","Action":"*","Resource":"*"},{"Effect":"Deny","Action":"s3:PutObject","Resource":"*"}]}`}}, 200, 403},
	} {
		sess, doc := assume(t, s, c.role, c.with)
		if read, write := can(sess); read != c.read || write != c.write {
			t.Errorf("%s: read %d write %d, want %d %d", c.what, read, write, c.read, c.write)
		}
		if (doc.Result.PackedPolicySize > 0) != (len(c.with) > 0) {
			t.Errorf("%s: PackedPolicySize %d", c.what, doc.Result.PackedPolicySize)
		}
	}

	limited, _ := assume(t, s, "full", reads)
	if rec := asNarrowed(t, s, limited, "s3", http.MethodPut, "/docs/x", "x"); !strings.Contains(rec.Body.String(), "own policy does not allow") {
		t.Errorf("the refusal does not blame the session: %s", rec.Body)
	}
	// It is still the role, which is what get-caller-identity is for.
	who := url.Values{"Action": {"GetCallerIdentity"}, "Version": {stsVersion}}.Encode()
	if rec := asNarrowed(t, s, limited, "sts", http.MethodPost, "/", who); !strings.Contains(rec.Body.String(), ":role/full") {
		t.Errorf("who is it: %s", rec.Body)
	}

	// Nothing a holder can do with the parts lifts the limit.
	plain, _ := assume(t, s, "full", nil)
	parts := strings.Split(limited.token, ".")
	edited := append([]string{}, parts...)
	edited[2] = sessionFacts{Role: s.iamARN("role", "/", "full"), Policy: allowAll}.encode()
	for what, c := range map[string]session{
		"the token left out":       {limited.key, ""},
		"another session's token":  {limited.key, plain.token},
		"the policy edited":        {limited.key, strings.Join(edited, ".")},
		"the policy cut out":       {limited.key, parts[0] + "." + parts[1] + "." + parts[3]},
		"an edit with its own key": {sessionKeyForFacts(sessionFacts{Role: s.iamARN("role", "/", "full"), Policy: allowAll}), strings.Join(edited, ".")},
	} {
		if read, write := can(c); read != 403 || write != 403 {
			t.Errorf("%s: read %d write %d, want 403 403", what, read, write)
		}
	}
	// The deadline still decides.
	facts, _ := s.factsOf(limited.token)
	if rec := asNarrowed(t, s, session{limited.key, s.sessionTokenWith(facts, "sess", time.Now().Add(-time.Minute))},
		"s3", http.MethodGet, "/docs?list-type=2", ""); !strings.Contains(rec.Body.String(), "ExpiredToken") {
		t.Errorf("an expired narrowed session: %d %s", rec.Code, rec.Body)
	}
}

func TestASessionPolicyThatCannotBeUsedIsRefused(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeRole(t, s, "full", allowAll)
	many := url.Values{}
	for i := 1; i <= 11; i++ {
		many.Set(fmt.Sprintf("PolicyArns.member.%d.arn", i), "arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess")
	}
	long := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"` + strings.Repeat("a", 2048) + `"}]}`
	for what, c := range map[string]struct {
		with url.Values
		code string
	}{
		"junk":               {url.Values{"Policy": {"junk"}}, "MalformedPolicyDocument"},
		"a Principal":        {url.Values{"Policy": {`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"*","Resource":"*"}]}`}}, "MalformedPolicyDocument"},
		"a missing ARN":      {url.Values{"PolicyArns.member.1.arn": {"arn:aws:iam::000000000000:policy/none"}}, "MalformedPolicyDocument"},
		"eleven ARNs":        {many, "ValidationError"},
		"more than it takes": {url.Values{"Policy": {long}}, "PackedPolicyTooLarge"},
	} {
		form := url.Values{"Action": {"AssumeRole"}, "Version": {stsVersion},
			"RoleArn": {s.iamARN("role", "/", "full")}, "RoleSessionName": {"sess"}}
		for k, v := range c.with {
			form[k] = v
		}
		if code, body := query(t, s, "sts", form.Encode()); code != 400 || !strings.Contains(string(body), c.code) {
			t.Errorf("%s: %d %s, want %s", what, code, body, c.code)
		}
	}
}

// The role's own boundary is another layer under the session's.
func TestABoundaryAndASessionPolicyBothApply(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "docs")
	makePolicy(t, s, "ceiling", allowReads)
	makeRole(t, s, "full", allowAll)
	iamCall(t, s, 200, url.Values{"Action": {"PutRolePermissionsBoundary"}, "RoleName": {"full"}, "PermissionsBoundary": {boundaryP}})
	sess, _ := assume(t, s, "full", url.Values{"Policy": {allowAll}})
	if rec := asNarrowed(t, s, sess, "s3", http.MethodPut, "/docs/x", "x"); rec.Code != 403 {
		t.Errorf("a session policy lifted the boundary: %d", rec.Code)
	}
}

// Who a session is does not change with what it may do, so a cluster knows it.
func TestANarrowedSessionIsItsRoleToEKS(t *testing.T) {
	s := newEKSTestServer(t)
	makeRole(t, s, "ops", allowAll)
	sess, _ := assume(t, s, "ops", url.Values{"Policy": {allowReads}})
	if got := s.principalForKey(sess.key, sess.token); got != roleARN("ops") {
		t.Errorf("with its token: %s", got)
	}
	if got := s.principalForKey(sess.key, ""); got == roleARN("ops") || got == s.accountARN() {
		t.Errorf("without it: %s", got)
	}
	// A token nobody signed names nobody, which the AWS API settles before it
	// asks and a cluster's webhook does not.
	forged := sessionFacts{Role: roleARN("ops"), Policy: allowAll}
	if got := s.principalForKey(sessionKeyForFacts(forged), "nimbus/a.b."+forged.encode()+".c"); got == roleARN("ops") {
		t.Error("a forged session token was believed")
	}
}

// A pod's credentials can be narrowed the same way.
func TestAPodsSessionPolicyLimitsIt(t *testing.T) {
	s := newIRSAServer(t)
	issuer, role := irsaSetup(t, s, "demo", "app")
	iamCall(t, s, 200, url.Values{"Action": {"PutRolePolicy"}, "RoleName": {"app"}, "PolicyName": {"all"}, "PolicyDocument": {allowAll}})
	form := url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "Version": {stsVersion}, "RoleArn": {role},
		"RoleSessionName": {"pod"}, "Policy": {allowReads}, "WebIdentityToken": {signSAToken(t, s, saClaimsFor(issuer, "demo", "app"))}}
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	var doc assumeRoleWithWebIdentityResponse
	if err := xml.Unmarshal(rec.Body.Bytes(), &doc); rec.Code != 200 || err != nil {
		t.Fatalf("assume: %d %v %s", rec.Code, err, rec.Body)
	}
	c, ok := s.callerForCredential(doc.Result.Credentials.AccessKeyID, doc.Result.Credentials.SessionToken)
	if !ok || c.ID != role {
		t.Fatalf("the credentials map to %+v", c.Principal)
	}
	ctx := s.explainContext(c.Principal)
	if !s.decide(c, "s3:GetObject", "arn:aws:s3:::b/k", ctx).Allowed || s.decide(c, "s3:PutObject", "arn:aws:s3:::b/k", ctx).Allowed {
		t.Error("the session policy does not decide")
	}
}
