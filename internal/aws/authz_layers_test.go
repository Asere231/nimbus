package aws

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const (
	allowAll   = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`
	allowReads = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":"*"}]}`
	boundaryP  = "arn:aws:iam::000000000000:policy/ceiling"
)

func iamCall(t *testing.T, s *Server, want int, form url.Values) string {
	t.Helper()
	form.Set("Version", iamVersion)
	code, body := query(t, s, "iam", form.Encode())
	if code != want {
		t.Fatalf("%s: %d, want %d: %s", form.Get("Action"), code, want, body)
	}
	return string(body)
}

func makePolicy(t *testing.T, s *Server, name, document string) {
	t.Helper()
	iamCall(t, s, 200, url.Values{"Action": {"CreatePolicy"}, "PolicyName": {name}, "PolicyDocument": {document}})
}

// A boundary was accepted and dropped: create-role answered 200, get-role
// showed none, and the role created the bucket its boundary forbids (measured
// 2026-12-19 with aws-cli 1.40.33; a user the same).
func TestAPermissionsBoundaryLimitsARoleAndAUser(t *testing.T) {
	for _, kind := range []string{"Role", "User"} {
		s := newEnforcingServer(t, "")
		makeBucket(t, s, "docs")
		makePolicy(t, s, "ceiling", allowReads)
		form := url.Values{"Action": {"Create" + kind}, kind + "Name": {"app"}, "PermissionsBoundary": {boundaryP},
			"AssumeRolePolicyDocument": {`{"Version":"2012-10-17","Statement":[]}`}}
		for what, body := range map[string]string{"create": iamCall(t, s, 200, form),
			"get": iamCall(t, s, 200, url.Values{"Action": {"Get" + kind}, kind + "Name": {"app"}})} {
			if !strings.Contains(body, "<PermissionsBoundaryType>PermissionsBoundaryPolicy</PermissionsBoundaryType>") ||
				!strings.Contains(body, "<PermissionsBoundaryArn>"+boundaryP+"</PermissionsBoundaryArn>") {
				t.Errorf("%s: %s does not show the boundary: %s", kind, what, body)
			}
		}
		makePolicy(t, s, "all", allowAll)
		iamCall(t, s, 200, url.Values{"Action": {"Attach" + kind + "Policy"}, kind + "Name": {"app"},
			"PolicyArn": {"arn:aws:iam::000000000000:policy/all"}})

		put := func() (int, string) {
			rec := asKey(t, s, "app", "s3", http.MethodPut, "/docs/x", "hello")
			return rec.Code, rec.Body.String()
		}
		if code, body := put(); code != 403 || !strings.Contains(body, "permissions boundary "+boundaryP) {
			t.Errorf("%s: a write past the boundary: %d %s", kind, code, body)
		}
		if rec := asKey(t, s, "app", "s3", http.MethodGet, "/docs?list-type=2", ""); rec.Code != 200 {
			t.Errorf("%s: a read both allow: %d %s", kind, rec.Code, rec.Body)
		}
		// nimbus can says what the server does.
		if c := s.ExplainOne("app", "s3:PutObject", "arn:aws:s3:::docs/x"); c.Allowed || !strings.Contains(c.Reason, "boundary") {
			t.Errorf("%s: the explainer says %+v", kind, c)
		}
		// Removing it lifts the ceiling; putting it back lowers it.
		iamCall(t, s, 200, url.Values{"Action": {"Delete" + kind + "PermissionsBoundary"}, kind + "Name": {"app"}})
		if code, body := put(); code != 200 {
			t.Errorf("%s: with no boundary: %d %s", kind, code, body)
		}
		if body := iamCall(t, s, 200, url.Values{"Action": {"Get" + kind}, kind + "Name": {"app"}}); strings.Contains(body, "PermissionsBoundary") {
			t.Errorf("%s: a deleted boundary still reads back: %s", kind, body)
		}
		iamCall(t, s, 200, url.Values{"Action": {"Put" + kind + "PermissionsBoundary"}, kind + "Name": {"app"}, "PermissionsBoundary": {boundaryP}})
		if code, _ := put(); code != 403 {
			t.Errorf("%s: with the boundary put back: %d", kind, code)
		}
		// Deleting the policy does not lift it: nobody can read the ceiling.
		iamCall(t, s, 200, url.Values{"Action": {"DeletePolicy"}, "PolicyArn": {boundaryP}})
		if rec := asKey(t, s, "app", "s3", http.MethodGet, "/docs?list-type=2", ""); rec.Code != 403 {
			t.Errorf("%s: with the boundary's policy deleted: %d", kind, rec.Code)
		}
	}
}

// A boundary grants nothing, and one that is not there is refused when it is
// set rather than when the role is first used.
func TestABoundaryGrantsNothingAndMustExist(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "docs")
	makePolicy(t, s, "ceiling", allowAll)
	makeRole(t, s, "app", allowReads)
	iamCall(t, s, 200, url.Values{"Action": {"PutRolePermissionsBoundary"}, "RoleName": {"app"}, "PermissionsBoundary": {boundaryP}})
	if rec := asKey(t, s, "app", "s3", http.MethodPut, "/docs/x", "x"); rec.Code != 403 {
		t.Errorf("a boundary allowing everything granted a write: %d", rec.Code)
	}
	missing := "arn:aws:iam::000000000000:policy/none"
	for _, form := range []url.Values{
		{"Action": {"CreateRole"}, "RoleName": {"r2"}, "PermissionsBoundary": {missing}},
		{"Action": {"CreateUser"}, "UserName": {"u2"}, "PermissionsBoundary": {missing}},
		{"Action": {"PutRolePermissionsBoundary"}, "RoleName": {"app"}, "PermissionsBoundary": {missing}},
	} {
		if body := iamCall(t, s, 404, form); !strings.Contains(body, "NoSuchEntity") || !strings.Contains(body, missing) {
			t.Errorf("%s: %s", form.Get("Action"), body)
		}
	}
	iamCall(t, s, 404, url.Values{"Action": {"GetRole"}, "RoleName": {"r2"}})
	iamCall(t, s, 400, url.Values{"Action": {"PutRolePermissionsBoundary"}, "RoleName": {"app"}})
	iamCall(t, s, 404, url.Values{"Action": {"DeleteUserPermissionsBoundary"}, "UserName": {"nobody"}})
	// An AWS managed policy Nimbus bundles is a boundary too.
	iamCall(t, s, 200, url.Values{"Action": {"PutRolePermissionsBoundary"}, "RoleName": {"app"},
		"PermissionsBoundary": {"arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess"}})
}

// Which grants of a bucket policy get past a boundary that merely lacks an
// Allow: AWS says one naming the USER does, one naming the ROLE does not, and
// one to everybody narrowed by aws:PrincipalArn does. A Deny stops them all.
func TestWhichResourceGrantsABoundaryLimits(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "docs")
	makePolicy(t, s, "ceiling", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"ec2:*","Resource":"*"}]}`)
	makePolicy(t, s, "forbids", `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"s3:*","Resource":"*"}]}`)
	makeRole(t, s, "arole", allowAll)
	iamCall(t, s, 200, url.Values{"Action": {"PutRolePermissionsBoundary"}, "RoleName": {"arole"}, "PermissionsBoundary": {boundaryP}})
	iamCall(t, s, 200, url.Values{"Action": {"CreateUser"}, "UserName": {"auser"}, "PermissionsBoundary": {boundaryP}})

	const role, user = "arn:aws:iam::000000000000:role/arole", "arn:aws:iam::000000000000:user/auser"
	grant := func(principal, condition string) string {
		return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":` + principal +
			`,"Action":"s3:PutObject","Resource":"arn:aws:s3:::docs/*"` + condition + `}]}`
	}
	byARN := func(arn string) string { return `,"Condition":{"ArnEquals":{"aws:PrincipalArn":"` + arn + `"}}` }
	for _, c := range []struct {
		what, key, policy string
		want              int
	}{
		{"naming the role", "arole", grant(`{"AWS":"`+role+`"}`, ""), 403},
		{"naming the user", "auser", grant(`{"AWS":"`+user+`"}`, ""), 200},
		{"everybody, the role by condition", "arole", grant(`"*"`, byARN(role)), 200},
		{"everybody, another role by condition", "arole", grant(`"*"`, byARN(role+"x")), 403},
		{"everybody", "arole", grant(`"*"`, ""), 403},
	} {
		putBucketPolicy(t, s, "docs", c.policy)
		if rec := asKey(t, s, c.key, "s3", http.MethodPut, "/docs/x", "x"); rec.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.what, rec.Code, rec.Body, c.want)
		}
	}
	iamCall(t, s, 200, url.Values{"Action": {"PutUserPermissionsBoundary"}, "UserName": {"auser"},
		"PermissionsBoundary": {"arn:aws:iam::000000000000:policy/forbids"}})
	putBucketPolicy(t, s, "docs", grant(`{"AWS":"`+user+`"}`, ""))
	if rec := asKey(t, s, "auser", "s3", http.MethodPut, "/docs/x", "x"); rec.Code != 403 || !strings.Contains(rec.Body.String(), "explicitly denies") {
		t.Errorf("past a boundary that denies: %d %s", rec.Code, rec.Body)
	}
}
