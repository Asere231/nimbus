package aws

import (
	"net/http"
	"strings"
	"testing"
)

// One statement of the current language, as compactly as a case can say it.
func varDoc(effect, resource, condition string) string {
	if condition != "" {
		condition = `,"Condition":{` + condition + `}`
	}
	return `{"Effect":"` + effect + `","Action":"s3:*","Resource":"` + resource + `"` + condition + `}`
}

func TestPolicyVariablesAreFilledIn(t *testing.T) {
	const all, demo = "arn:aws:s3:::*", "arn:aws:s3:::demo/"
	allow := varDoc("Allow", "*", "")
	// The caller is the user alice; see userRequest.
	for _, c := range []struct {
		what, key string
		docs      []string
		allowed   bool
	}{
		{"her own folder", "alice/x", []string{varDoc("Allow", demo+"${aws:username}/*", "")}, true},
		{"another's folder", "bob/x", []string{varDoc("Allow", demo+"${aws:username}/*", "")}, false},
		{"the key's case", "alice/x", []string{varDoc("Allow", demo+"${AWS:UserName}/*", "")}, true},
		{"a deny, which used to match nothing", "000000000000/x", []string{allow, varDoc("Deny", demo+"${aws:PrincipalAccount}/*", "")}, false},
		{"a deny about somebody else", "x/x", []string{allow, varDoc("Deny", demo+"${aws:PrincipalAccount}/*", "")}, true},
		{"a * that is a *", "a*b", []string{varDoc("Allow", demo+"a${*}b", "")}, true},
		{"a * that is not a wildcard", "aXb", []string{varDoc("Allow", demo+"a${*}b", "")}, false},
		{"a ? that is not a wildcard", "aXb", []string{varDoc("Allow", demo+"a${?}b", "")}, false},
		{"a $", "a$b", []string{varDoc("Allow", demo+"a${$}b", "")}, true},
		{"a default that is not needed", "alice", []string{varDoc("Allow", demo+"${aws:username, 'shared'}", "")}, true},

		{"StringEquals", "x", []string{varDoc("Allow", all, `"StringEquals":{"aws:userid":"AIDA${aws:username}"}`)}, false},
		{"StringEqualsIgnoreCase", "x", []string{varDoc("Allow", all, `"StringEqualsIgnoreCase":{"aws:userid":"AIDA${aws:username}"}`)}, true},
		{"ArnLike", "x", []string{varDoc("Allow", all, `"ArnLike":{"aws:PrincipalArn":"arn:aws:iam::*:user/${aws:username}"}`)}, true},
		{"StringLike, a literal *", "x", []string{varDoc("Allow", all, `"StringLike":{"aws:username":"a${*}"}`)}, false},
		{"StringNotEquals, equal", "x", []string{varDoc("Allow", all, `"StringNotEquals":{"aws:username":"${aws:username}"}`)}, false},
	} {
		req := userRequest()
		req.Resource = demo + c.key
		d := decide(t, `{"Version":"2012-10-17","Statement":[`+strings.Join(c.docs, ",")+`]}`, req)
		if d.Allowed != c.allowed || d.Unevaluated {
			t.Errorf("%s: %+v, want allowed=%v", c.what, d, c.allowed)
		}
	}
	starred := userRequest()
	starred.Context["aws:username"] = "a*"
	if d := decide(t, `{"Version":"2012-10-17","Statement":[`+varDoc("Allow", "*", `"StringLike":{"aws:username":"a${*}"}`)+`]}`, starred); !d.Allowed {
		t.Errorf("a name that really holds a *: %+v", d)
	}
	// NotResource: everybody's folder but her own.
	not := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","NotResource":"` + demo + `${aws:username}/*"}]}`
	for key, want := range map[string]bool{"alice/x": false, "bob/x": true} {
		req := userRequest()
		req.Resource = demo + key
		if d := decide(t, not, req); d.Allowed != want {
			t.Errorf("NotResource, %s: %+v", key, d)
		}
	}
}

// A key the request does not carry, which aws:username is for a role.
func TestAVariableWithNoValueMatchesNothing(t *testing.T) {
	role := userRequest()
	delete(role.Context, "aws:username")
	role.Resource = "arn:aws:s3:::demo/shared"
	for _, c := range []struct {
		what, doc string
		allowed   bool
	}{
		{"a resource", varDoc("Allow", "arn:aws:s3:::demo/${aws:username}*", ""), false},
		{"a resource with a default", varDoc("Allow", "arn:aws:s3:::demo/${aws:username, 'shared'}", ""), true},
		{"StringEquals", varDoc("Allow", "*", `"StringEquals":{"aws:userid":"${aws:username}"}`), false},
		{"StringNotEquals", varDoc("Allow", "*", `"StringNotEquals":{"aws:userid":"${aws:username}"}`), true},
		{"StringLike", varDoc("Allow", "*", `"StringLike":{"aws:userid":"*${aws:username}*"}`), false},
	} {
		if d := decide(t, `{"Version":"2012-10-17","Statement":[`+c.doc+`]}`, role); d.Allowed != c.allowed || d.Unevaluated {
			t.Errorf("%s: %+v, want allowed=%v", c.what, d, c.allowed)
		}
	}
}

// What cannot be filled in refuses by name, and only the requests it is about.
func TestAVariableNimbusCannotFillInIsRefused(t *testing.T) {
	for _, c := range []struct{ what, doc, names string }{
		{"a resource", varDoc("Allow", "arn:aws:s3:::demo/${aws:FederatedProvider}/*", ""), "aws:FederatedProvider"},
		{"a deny", varDoc("Allow", "*", "") + "," + varDoc("Deny", "arn:aws:s3:::demo/${saml:sub}*", ""), "saml:sub"},
		{"a condition", varDoc("Allow", "*", `"StringEquals":{"aws:userid":"${www.amazon.com:user_id}"}`), "www.amazon.com:user_id"},
		{"never closed", varDoc("Allow", "arn:aws:s3:::demo/${aws:username", ""), "never closed"},
		{"a date", varDoc("Allow", "*", `"DateLessThan":{"aws:CurrentTime":"${aws:CurrentTime}"}`), "string comparison"},
	} {
		req := userRequest()
		req.Resource = "arn:aws:s3:::demo/alice/x"
		d := decide(t, `{"Version":"2012-10-17","Statement":[`+c.doc+`]}`, req)
		if d.Allowed || !d.Unevaluated || !strings.Contains(d.Reason, c.names) {
			t.Errorf("%s: %+v, want a refusal naming %q", c.what, d, c.names)
		}
	}
	doc := `{"Version":"2012-10-17","Statement":[` + varDoc("Allow", "arn:aws:s3:::demo/*", "") + `,` +
		varDoc("Deny", "arn:aws:s3:::other/${saml:sub}", "") + `]}`
	if d := decide(t, doc, userRequest()); !d.Allowed {
		t.Errorf("a statement about another bucket refused this one: %+v", d)
	}
	not := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","NotResource":"arn:aws:s3:::demo/${saml:sub}"}]}`
	if d := decide(t, not, userRequest()); d.Allowed || !d.Unevaluated {
		t.Errorf("NotResource: %+v", d)
	}
}

// Under the older language they are plain text, which is what AWS does.
func TestVariablesNeedTheCurrentPolicyLanguage(t *testing.T) {
	req := userRequest()
	req.Resource = "arn:aws:s3:::demo/alice"
	for version, want := range map[string]bool{`"Version":"2012-10-17",`: true, `"Version":"2008-10-17",`: false, "": false} {
		doc := `{` + version + `"Statement":[` + varDoc("Allow", "arn:aws:s3:::demo/${aws:username}", "") + `]}`
		if d := decide(t, doc, req); d.Allowed != want || d.Unevaluated {
			t.Errorf("%s: %+v, want %v", version, d, want)
		}
	}
}

// Through the server, on a bucket policy too.
func TestABucketPolicyFillsInItsVariables(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "homes")
	makeRole(t, s, "app", `{"Version":"2012-10-17","Statement":[`+varDoc("Allow", "*", "")+`]}`)
	putBucketPolicy(t, s, "homes", `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":"*",
	  "Action":"s3:PutObject","Resource":"arn:aws:s3:::homes/${aws:PrincipalAccount}/*"}]}`)
	for key, want := range map[string]int{"000000000000/x": 403, "x": 200} {
		if rec := asKey(t, s, "app", "s3", http.MethodPut, "/homes/"+key, "x"); rec.Code != want {
			t.Errorf("PUT %s: %d %s, want %d", key, rec.Code, rec.Body, want)
		}
	}
}
