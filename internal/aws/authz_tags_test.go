package aws

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func cond(op, key, values string) string { return `"` + op + `":{"` + key + `":` + values + `}` }

// The operators over a key with several values, which aws:TagKeys is.
func TestSetOperatorsAskAboutEveryValue(t *testing.T) {
	for _, c := range []struct {
		keys, op, values string
		want             bool
	}{
		{"team|env", "ForAllValues:StringEquals", `["team","env","x"]`, true},
		{"team|cost", "ForAllValues:StringEquals", `["team","env"]`, false},
		{"", "ForAllValues:StringEquals", `["team"]`, true}, // every one of none
		{"team|cost", "ForAnyValue:StringEquals", `["cost"]`, true},
		{"team|cost", "ForAnyValue:StringEquals", `["env"]`, false},
		{"", "ForAnyValue:StringEquals", `["team"]`, false},
		{"", "ForAnyValue:StringNotEquals", `["team"]`, false},
		{"", "ForAnyValue:StringEqualsIfExists", `["team"]`, true},
		{"team|cost", "ForAllValues:StringNotEquals", `["env"]`, true},
		{"team|cost", "ForAllValues:StringNotEquals", `["cost"]`, false},
		{"team|cost", "ForAnyValue:StringLike", `["c*"]`, true},
		{"Team", "ForAllValues:StringEquals", `["team"]`, false},
		{"team", "Null", `"false"`, true},
		{"", "Null", `"false"`, false},
	} {
		req := userRequest()
		if c.keys != "" {
			req.Context["aws:tagkeys"] = strings.ReplaceAll(c.keys, "|", multiValueSep)
		}
		d := decide(t, `{"Version":"2012-10-17","Statement":[`+varDoc("Allow", "*", cond(c.op, "aws:TagKeys", c.values))+`]}`, req)
		if d.Allowed != c.want || d.Unevaluated {
			t.Errorf("%s %s on %q: %+v, want %v", c.op, c.values, c.keys, d, c.want)
		}
	}
	// A key with one value is a set of one.
	if d := decide(t, condDoc("ForAllValues:StringEquals", "aws:username", "alice"), userRequest()); !d.Allowed {
		t.Errorf("on a single-valued key: %+v", d)
	}
	// It cannot be a policy variable.
	d := decide(t, `{"Version":"2012-10-17","Statement":[`+varDoc("Allow", "arn:aws:s3:::demo/${aws:TagKeys}", "")+`]}`, userRequest())
	if d.Allowed || !d.Unevaluated {
		t.Errorf("aws:TagKeys as a variable: %+v", d)
	}
}

// One policy per case, one request, through the server.
func TestTagKeysDecide(t *testing.T) {
	s := newEnforcingServer(t, "")
	ec2 := func(key string, form url.Values) (int, string) {
		form.Set("Version", "2016-11-15")
		rec := asKey(t, s, key, "ec2", http.MethodPost, "/", form.Encode())
		return rec.Code, rec.Body.String()
	}
	id := func(body, open string) string {
		_, rest, _ := strings.Cut(body, "<"+open+">")
		id, _, _ := strings.Cut(rest, "<")
		return id
	}
	vpc := func(team string) string {
		_, body := ec2("nimbus", url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.0.0.0/16"}, "TagSpecification.1.ResourceType": {"vpc"},
			"TagSpecification.1.Tag.1.Key": {"Team"}, "TagSpecification.1.Tag.1.Value": {team}})
		return id(body, "vpcId")
	}
	mine, theirs := vpc("a"), vpc("b")
	if _, body := ec2("nimbus", url.Values{"Action": {"ImportKeyPair"}, "KeyName": {"k"}, "PublicKeyMaterial": {"ssh-ed25519 AAAA"},
		"TagSpecification.1.ResourceType": {"key-pair"}, "TagSpecification.1.Tag.1.Key": {"team"}, "TagSpecification.1.Tag.1.Value": {"a"}}); !strings.Contains(body, "team") {
		t.Fatal(body)
	}
	call := func(service, target, body string) func(string) int {
		return func(key string) int {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			r.Header.Set("X-Amz-Target", target)
			r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+key+"/20261110/us-east-1/"+service+"/aws4_request, Signature=x")
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, r)
			return rec.Code
		}
	}
	ec2As := func(form url.Values) func(string) int {
		return func(key string) int {
			code, body := ec2(key, form)
			if code != 200 && !strings.Contains(body, "UnauthorizedOperation") {
				return 1 // refused for a reason of its own, so it was allowed
			}
			return code
		}
	}
	newVPC := func(kind, k, v string) url.Values {
		return url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.0.0.0/16"}, "TagSpecification.1.ResourceType": {kind},
			"TagSpecification.1.Tag.1.Key": {k}, "TagSpecification.1.Tag.1.Value": {v}}
	}
	dynamo := "DynamoDB_20120810."
	if code := call("dynamodb", dynamo+"CreateTable", `{"TableName":"tagged","KeySchema":[{"AttributeName":"pk","KeyType":"HASH"}],
		"AttributeDefinitions":[{"AttributeName":"pk","AttributeType":"S"}],"BillingMode":"PAY_PER_REQUEST","Tags":[{"Key":"team","Value":"a"}]}`)("nimbus"); code != 200 {
		t.Fatalf("create table: %d", code)
	}
	if code := call("logs", "Logs_20140328.CreateLogGroup", `{"logGroupName":"/g","tags":{"team":"a"}}`)("nimbus"); code != 200 {
		t.Fatalf("create log group: %d", code)
	}
	resource, request := cond("StringEquals", "aws:ResourceTag/team", `"a"`), cond("StringEquals", "aws:RequestTag/team", `"a"`)
	keys := cond("ForAllValues:StringEquals", "aws:TagKeys", `["team"]`)
	for i, c := range []struct {
		what, action, cond string
		do                 func(string) int
		want               bool
	}{
		{"a tagged resource", "ec2:DeleteVpc", resource, ec2As(url.Values{"Action": {"DeleteVpc"}, "VpcId": {mine}}), true},
		{"another team's", "ec2:DeleteVpc", resource, ec2As(url.Values{"Action": {"DeleteVpc"}, "VpcId": {theirs}}), false},
		{"EC2's own name for it", "ec2:DeleteVpc", cond("StringEquals", "ec2:ResourceTag/Team", `"b"`), ec2As(url.Values{"Action": {"DeleteVpc"}, "VpcId": {theirs}}), true},
		{"a value's case counts", "ec2:DeleteVpc", cond("StringEquals", "aws:ResourceTag/team", `"B"`), ec2As(url.Values{"Action": {"DeleteVpc"}, "VpcId": {theirs}}), false},
		{"a key pair, which is found by name", "ec2:DeleteKeyPair", resource, ec2As(url.Values{"Action": {"DeleteKeyPair"}, "KeyName": {"k"}}), true},
		{"a create with the tag", "ec2:CreateVpc", request, ec2As(newVPC("vpc", "team", "a")), true},
		{"a create with the wrong one", "ec2:CreateVpc", request, ec2As(newVPC("vpc", "team", "z")), false},
		{"a create with none", "ec2:CreateVpc", request, ec2As(url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.0.0.0/16"}}), false},
		{"a tag meant for another kind", "ec2:CreateVpc", request, ec2As(newVPC("instance", "team", "a")), false},
		{"what a create makes has the tag too", "ec2:CreateVpc", resource, ec2As(newVPC("vpc", "team", "a")), true},
		{"a tag its action ignores", "ec2:DeleteVpc", request, ec2As(url.Values{"Action": {"DeleteVpc"}, "VpcId": {theirs}, "Tag.1.Key": {"team"}, "Tag.1.Value": {"a"},
			"TagSpecification.1.ResourceType": {"vpc"}, "TagSpecification.1.Tag.1.Key": {"team"}, "TagSpecification.1.Tag.1.Value": {"a"}}), false},
		{"tagging, the key allowed", "ec2:CreateTags", keys, ec2As(url.Values{"Action": {"CreateTags"}, "ResourceId.1": {theirs}, "Tag.1.Key": {"team"}, "Tag.1.Value": {"b"}}), true},
		{"tagging, one key not", "ec2:CreateTags", keys, ec2As(url.Values{"Action": {"CreateTags"}, "ResourceId.1": {theirs}, "Tag.1.Key": {"team"}, "Tag.1.Value": {"b"}, "Tag.2.Key": {"x"}, "Tag.2.Value": {"y"}}), false},
		{"untagging, the key not", "ec2:DeleteTags", keys, ec2As(url.Values{"Action": {"DeleteTags"}, "ResourceId.1": {theirs}, "Tag.1.Key": {"x"}}), false},

		{"a table", "dynamodb:PutItem", resource, call("dynamodb", dynamo+"PutItem", `{"TableName":"tagged","Item":{"pk":{"S":"1"}}}`), true},
		{"untagging it", "dynamodb:UntagResource", keys, call("dynamodb", dynamo+"UntagResource", `{"ResourceArn":"arn:aws:dynamodb:us-east-1:000000000000:table/tagged","TagKeys":["x"]}`), false},
		{"a log group", "logs:DescribeLogStreams", resource, call("logs", "Logs_20140328.DescribeLogStreams", `{"logGroupName":"/g"}`), true},
		{"a stream of it", "logs:CreateLogStream", resource, call("logs", "Logs_20140328.CreateLogStream", `{"logGroupName":"/g","logStreamName":"s"}`), true},
		{"a new one, tagged", "logs:CreateLogGroup", request, call("logs", "Logs_20140328.CreateLogGroup", `{"logGroupName":"/h","tags":{"team":"a"}}`), true},
		{"a new one, not", "logs:CreateLogGroup", request, call("logs", "Logs_20140328.CreateLogGroup", `{"logGroupName":"/i"}`), false},
	} {
		role := "case" + string(rune('a'+i))
		makeRole(t, s, role, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"`+c.action+`","Resource":"*","Condition":{`+c.cond+`}}]}`)
		if code := c.do(role); (code == 200 || code == 1) != c.want {
			t.Errorf("%s: %d, want allowed=%v", c.what, code, c.want)
		}
	}
}

// What a launch says about its volumes is not about the instance.
func TestALaunchTagsEachKindOfResourceItsOwnWay(t *testing.T) {
	p := params{Values: url.Values{
		"TagSpecification.1.ResourceType": {"volume"}, "TagSpecification.1.Tag.1.Key": {"v"}, "TagSpecification.1.Tag.1.Value": {"1"},
		"TagSpecification.2.ResourceType": {"instance"}, "TagSpecification.2.Tag.1.Key": {"i"}, "TagSpecification.2.Tag.1.Value": {"1"},
		"TagSpecification.3.ResourceType": {"subnet"}, "TagSpecification.3.Tag.1.Key": {"s"}, "TagSpecification.3.Tag.1.Value": {"1"},
	}}
	if got := readTagSpecifications(p, "instance"); len(got) != 1 || got[0].Key != "i" {
		t.Errorf("the instance's tags: %v", got)
	}
	s := newEnforcingServer(t, "")
	on := s.ec2Tagging(p, "RunInstances")
	for kind, want := range map[string]string{"instance": "i", "volume": "v", "subnet": "", "image": ""} {
		var got string
		for _, tag := range on(s.ec2ARN(kind, "*")).Tags {
			got += tag.Key
		}
		if got != want {
			t.Errorf("%s is given %q, want %q", kind, got, want)
		}
	}
}

// Where each service keeps its tags, by the ARN a policy question uses.
func TestAResourcesTagsAreFoundByItsARN(t *testing.T) {
	s := newEnforcingServer(t, "")
	iamCall(t, s, 200, url.Values{"Action": {"CreateRole"}, "RoleName": {"r"}, "AssumeRolePolicyDocument": {allowAll}, "Tags.member.1.Key": {"team"}, "Tags.member.1.Value": {"a"}})
	iamCall(t, s, 200, url.Values{"Action": {"CreateUser"}, "UserName": {"u"}, "Tags.member.1.Key": {"team"}, "Tags.member.1.Value": {"a"}})
	fn := &lambdaFunction{FunctionName: "f", FunctionArn: s.lambdaARN("f"), NimbusTags: map[string]string{"team": "a"}}
	if aerr := s.saveFunction(fn); aerr != nil {
		t.Fatal(aerr)
	}
	if code, body := jsonCallTo(t, s, "eks", http.MethodPost, "/clusters", `{"name":"c","roleArn":"arn:aws:iam::000000000000:role/r",
		"resourcesVpcConfig":{"subnetIds":[]},"tags":{"team":"a"}}`); code != 200 {
		t.Fatalf("cluster: %d %s", code, body)
	}
	for _, arn := range []string{s.iamARN("role", "/", "r"), s.iamARN("user", "/", "u"), s.lambdaARN("f"), s.lambdaARN("f") + ":prod", s.eksClusterARN("c")} {
		tags, stored := s.resourceTags(arn)
		if b, _ := json.Marshal(tags); !stored || string(b) != `[{"key":"team","value":"a"}]` {
			t.Errorf("%s: %s stored=%v", arn, b, stored)
		}
	}
	for _, arn := range []string{"*", "arn:aws:s3:::b", s.lambdaARN("none")} {
		if tags, stored := s.resourceTags(arn); stored || tags != nil {
			t.Errorf("%s: %v %v", arn, tags, stored)
		}
	}
	// A role's and a user's own tags are their principal's.
	doc := `{"Version":"2012-10-17","Statement":[` + varDoc("Allow", "arn:aws:s3:::home-${aws:PrincipalTag/team}/*", "") + `]}`
	iamCall(t, s, 200, url.Values{"Action": {"PutRolePolicy"}, "RoleName": {"r"}, "PolicyName": {"p"}, "PolicyDocument": {doc}})
	for resource, want := range map[string]bool{"arn:aws:s3:::home-a/x": true, "arn:aws:s3:::home-b/x": false} {
		if got := s.ExplainOne("r", "s3:GetObject", resource); got.Allowed != want {
			t.Errorf("%s: %+v", resource, got)
		}
	}
}

func TestSessionTags(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "home-a")
	makeBucket(t, s, "home-b")
	doc := `{"Version":"2012-10-17","Statement":[` + varDoc("Allow", "arn:aws:s3:::home-${aws:PrincipalTag/team}/*", "") +
		`,{"Effect":"Allow","Action":"sts:*","Resource":"*"}]}`
	makeRole(t, s, "shared", doc)
	makeRoleTrusting(t, s, "next", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":["sts:AssumeRole","sts:TagSession"]}]}`)
	iamCall(t, s, 200, url.Values{"Action": {"PutRolePolicy"}, "RoleName": {"next"}, "PolicyName": {"p"}, "PolicyDocument": {doc}})
	iamCall(t, s, 200, url.Values{"Action": {"TagRole"}, "RoleName": {"shared"}, "Tags.member.1.Key": {"Team"}, "Tags.member.1.Value": {"b"}})
	tag := func(k, v string) url.Values { return url.Values{"Tags.member.1.Key": {k}, "Tags.member.1.Value": {v}} }
	check := func(what string, c session, a, b int) {
		t.Helper()
		for bucket, want := range map[string]int{"home-a": a, "home-b": b} {
			if rec := asNarrowed(t, s, c, "s3", http.MethodPut, "/"+bucket+"/x", "x"); rec.Code != want {
				t.Errorf("%s, %s: %d, want %d", what, bucket, rec.Code, want)
			}
		}
	}
	plain, _ := assume(t, s, "shared", nil)
	check("the role's own tag", plain, 403, 200)
	tagged, reply := assume(t, s, "shared", tag("team", "a"))
	check("a session tag over it", tagged, 200, 403)
	if reply.Result.PackedPolicySize == 0 {
		t.Error("PackedPolicySize does not count the tags")
	}

	// A session hands on only what it was told to.
	chain := func(from session, with url.Values) (session, int, string) {
		form := url.Values{"Action": {"AssumeRole"}, "Version": {stsVersion}, "RoleArn": {s.iamARN("role", "/", "next")}, "RoleSessionName": {"nn"}}
		for k, v := range with {
			form[k] = v
		}
		rec := asNarrowed(t, s, from, "sts", http.MethodPost, "/", form.Encode())
		var doc assumeRoleResponse
		_ = xml.Unmarshal(rec.Body.Bytes(), &doc)
		return session{doc.Result.Credentials.AccessKeyID, doc.Result.Credentials.SessionToken}, rec.Code, rec.Body.String()
	}
	next, code, body := chain(tagged, nil)
	if code != 200 {
		t.Fatalf("chain: %d %s", code, body)
	}
	check("chained, not transitive", next, 403, 403)
	keep := tag("team", "a")
	keep.Set("TransitiveTagKeys.member.1", "Team")
	tagged, _ = assume(t, s, "shared", keep)
	next, _, _ = chain(tagged, nil)
	check("chained, transitive", next, 200, 403)
	next, _, _ = chain(next, nil)
	check("and once more", next, 200, 403)
	// One of two: only the one named goes on.
	some := tag("env", "x")
	some.Set("Tags.member.2.Key", "team")
	some.Set("Tags.member.2.Value", "a")
	some.Set("TransitiveTagKeys.member.1", "env")
	both, _ := assume(t, s, "shared", some)
	check("two tags, its own session", both, 200, 403)
	next, _, _ = chain(both, nil)
	check("two tags, the other one transitive", next, 403, 403)
	if _, code, body := chain(tagged, tag("TEAM", "b")); code != 400 || !strings.Contains(body, "inherited") {
		t.Errorf("changing an inherited tag: %d %s", code, body)
	}
}

func TestPassingSessionTagsIsAPermission(t *testing.T) {
	s := newEnforcingServer(t, "")
	trust := func(action, cond string) string {
		return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":` + action + cond + `}]}`
	}
	team := `,"Condition":{"StringEquals":{"aws:RequestTag/team":["a","c"]},"ForAllValues:StringEquals":{"aws:TagKeys":["team"]}}`
	for name, doc := range map[string]string{"closed": trust(`"sts:AssumeRole"`, ""), "open": trust(`["sts:AssumeRole","sts:TagSession"]`, ""), "narrow": trust(`["sts:AssumeRole","sts:TagSession"]`, team)} {
		iamCall(t, s, 200, url.Values{"Action": {"CreateRole"}, "RoleName": {name}, "AssumeRolePolicyDocument": {doc}})
	}
	makeRole(t, s, "may", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["sts:AssumeRole","sts:TagSession"],"Resource":"*"}]}`)
	makeRole(t, s, "maynot", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sts:AssumeRole","Resource":"*"}]}`)
	for _, c := range []struct {
		who, role, key, value string
		want                  int
	}{
		{"may", "open", "team", "a", 200},
		{"may", "open", "", "", 200},
		{"may", "closed", "", "", 200},
		{"may", "closed", "team", "a", 403},
		{"maynot", "open", "", "", 200},
		{"maynot", "open", "team", "a", 403},
		{"may", "narrow", "team", "a", 200},
		{"may", "narrow", "team", "b", 403},
		{"may", "narrow", "env", "a", 403},
	} {
		form := url.Values{"Action": {"AssumeRole"}, "Version": {stsVersion}, "RoleArn": {s.iamARN("role", "/", c.role)}, "RoleSessionName": {"nn"}}
		if c.key != "" {
			form.Set("Tags.member.1.Key", c.key)
			form.Set("Tags.member.1.Value", c.value)
		}
		rec := asKey(t, s, c.who, "sts", http.MethodPost, "/", form.Encode())
		if rec.Code != c.want || (c.want == 403 && c.key == "team" && !strings.Contains(rec.Body.String(), "sts:")) {
			t.Errorf("%+v: %d %s", c, rec.Code, rec.Body)
		}
	}
}

func TestSessionTagsThatBreakARuleAreRefused(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeRole(t, s, "full", allowAll)
	many := url.Values{}
	for i := 1; i <= 51; i++ {
		many.Set("Tags.member."+strconv.Itoa(i)+".Key", "k"+strconv.Itoa(i))
	}
	for what, with := range map[string]url.Values{
		"51 tags":                  many,
		"a long key":               {"Tags.member.1.Key": {strings.Repeat("k", 129)}},
		"a long value":             {"Tags.member.1.Key": {"k"}, "Tags.member.1.Value": {strings.Repeat("v", 257)}},
		"a reserved key":           {"Tags.member.1.Key": {"aws:x"}},
		"one key twice":            {"Tags.member.1.Key": {"k"}, "Tags.member.2.Key": {"K"}},
		"transitive and not a tag": {"Tags.member.1.Key": {"k"}, "TransitiveTagKeys.member.1": {"other"}},
	} {
		form := url.Values{"Action": {"AssumeRole"}, "Version": {stsVersion}, "RoleArn": {s.iamARN("role", "/", "full")}, "RoleSessionName": {"nn"}}
		for k, v := range with {
			form[k] = v
		}
		if code, body := query(t, s, "sts", form.Encode()); code != 400 || !strings.Contains(string(body), "ValidationError") {
			t.Errorf("%s: %d %s", what, code, body)
		}
	}
}

// A role's trust policy may be about the role's own tags.
func TestATrustPolicySeesTheRolesTags(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeRoleTrusting(t, s, "r", `{"Version":"2012-10-17","Statement":[
	  {"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"},
	  {"Effect":"Deny","Principal":"*","Action":"sts:AssumeRole","Condition":{"StringEquals":{"aws:ResourceTag/state":"locked"}}}]}`)
	may := func() bool {
		var role iamRole
		if err := s.loadIAM("role", "r", &role); err != nil {
			t.Fatal(err)
		}
		return s.serviceMayAssume(httptest.NewRequest(http.MethodPost, "/", nil), "lambda.amazonaws.com", role).Allowed
	}
	if !may() {
		t.Error("an untagged role was refused")
	}
	iamCall(t, s, 200, url.Values{"Action": {"TagRole"}, "RoleName": {"r"}, "Tags.member.1.Key": {"State"}, "Tags.member.1.Value": {"locked"}})
	if may() {
		t.Error("the Deny on a locked role did not fire")
	}
}
