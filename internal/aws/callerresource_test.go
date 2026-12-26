package aws

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// lastCall is the record of the newest API call.
func lastCall(t *testing.T, s *Server) core.Event {
	t.Helper()
	list := s.bus.RecentEvents(200)
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Kind == "request" && list[i].Action == "call" {
			return list[i]
		}
	}
	t.Fatal("no call is on record")
	return core.Event{}
}

// withToken sends a request as an SDK does with temporary credentials.
func withToken(s *Server, key, token, service, method, path, target, body string) int {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+key+"/20261106/us-east-1/"+service+"/aws4_request, SignedHeaders=host, Signature=x")
	if token != "" {
		r.Header.Set("X-Amz-Security-Token", token)
	}
	if target != "" {
		r.Header.Set("X-Amz-Target", target)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec.Code
}

func TestTheRecordNamesTheFunctionThatCalled(t *testing.T) {
	s, f := newEnforcingLambdaServer(t)
	role := makeTrustedRole(t, s, "shared", lambdaTrust, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`)
	one, two := createProbe(t, s, f, "one", role), createProbe(t, s, f, "two", role)
	if one["AWS_ACCESS_KEY_ID"] != two["AWS_ACCESS_KEY_ID"] {
		t.Fatal("the two share a role, so the key alone must not tell them apart")
	}
	key := one["AWS_ACCESS_KEY_ID"]
	for _, table := range []string{"orders", "other"} {
		withToken(s, "nimbus", "", "dynamodb", "POST", "/", "DynamoDB_20120810.CreateTable",
			`{"TableName":"`+table+`","KeySchema":[{"AttributeName":"id","KeyType":"HASH"}],"AttributeDefinitions":[{"AttributeName":"id","AttributeType":"S"}],"BillingMode":"PAY_PER_REQUEST"}`)
	}
	if e := lastCall(t, s); e.CallerID != "" {
		t.Errorf("a person's key has the caller %q", e.CallerID)
	}
	for name, env := range map[string]map[string]string{"one": one, "two": two} {
		code := withToken(s, key, env["AWS_SESSION_TOKEN"], "dynamodb", "POST", "/", "DynamoDB_20120810.PutItem", `{"TableName":"orders","Item":{"id":{"S":"1"}}}`)
		e := lastCall(t, s)
		if code != 200 || e.CallerID != s.lambdaARN(name) || e.ResourceID != s.dynamoTableARN("orders") {
			t.Errorf("%s: %d, from %q to %q", name, code, e.CallerID, e.ResourceID)
		}
	}
	// Nothing else with the role's key is a function: a person's session on the
	// same role under the function's own name, a token somebody made up, none.
	c := assumeAs(t, s, role, "one")
	for what, token := range map[string]string{"a person's session": c, "an invented token": "nimbus/" + strings.Repeat("0", 32), "one made from the role and the name": "nimbus/" + stableID(role+"/one", 32), "no token": ""} {
		withToken(s, key, token, "dynamodb", "POST", "/", "DynamoDB_20120810.Scan", `{"TableName":"orders"}`)
		if e := lastCall(t, s); e.CallerID != "" {
			t.Errorf("%s has the caller %q", what, e.CallerID)
		}
	}
	// A batch over one table names it, one over two names neither.
	s.reachedIs(t, `{"RequestItems":{"orders":{"Keys":[{"id":{"S":"1"}}]}}}`, "DynamoDB_20120810.BatchGetItem", s.dynamoTableARN("orders"))
	s.reachedIs(t, `{"RequestItems":{"orders":{},"other":{}}}`, "DynamoDB_20120810.BatchGetItem", "")
	s.reachedIs(t, `{"TableName":"absent"}`, "DynamoDB_20120810.Scan", "")
}

func (s *Server) reachedIs(t *testing.T, body, target, want string) {
	t.Helper()
	withToken(s, "nimbus", "", "dynamodb", "POST", "/", target, body)
	if e := lastCall(t, s); e.ResourceID != want {
		t.Errorf("%s %s reached %q, want %q", target, body, e.ResourceID, want)
	}
}

// assumeAs is a person's session on a role that trusts the account.
func assumeAs(t *testing.T, s *Server, role, session string) string {
	t.Helper()
	s.cfg.EnforceIAM = false
	defer func() { s.cfg.EnforceIAM = true }()
	rec := asKey(t, s, "nimbus", "sts", http.MethodPost, "/", "Action=AssumeRole&Version=2011-06-15&RoleArn="+role+"&RoleSessionName="+session)
	_, rest, _ := strings.Cut(rec.Body.String(), "<SessionToken>")
	token, _, ok := strings.Cut(rest, "</SessionToken>")
	if !ok {
		t.Fatalf("AssumeRole = %d %s", rec.Code, rec.Body)
	}
	return token
}

func TestTheRecordNamesTheInstanceThatCalled(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeProfileRole(t, s, "app", ec2Trust, s3ReadPolicy, "app-profile")
	asKey(t, s, "nimbus", "s3", http.MethodPut, "/data", "")
	id := runWithProfile(t, s, "IamInstanceProfile.Name", "app-profile")
	c := readCredentials(t, s, id, "app")
	if withToken(s, c.AccessKeyID, c.Token, "s3", "GET", "/data", "", "") != 200 || lastCall(t, s).CallerID != id {
		t.Errorf("the caller is %q, want %s", lastCall(t, s).CallerID, id)
	}
	// Nor is a token that was written on.
	withToken(s, c.AccessKeyID, c.Token[:len(c.Token)-4]+"zzzz", "s3", "GET", "/data", "", "")
	if e := lastCall(t, s); e.CallerID != "" || e.Status != 403 {
		t.Errorf("an altered token: %d from %q", e.Status, e.CallerID)
	}
	// A person may name a session after the instance. It is not the instance.
	token := assumeAs(t, s, s.iamARN("role", "/", "app"), id)
	if withToken(s, c.AccessKeyID, token, "s3", "GET", "/data", "", ""); lastCall(t, s).CallerID != "" {
		t.Errorf("a person's session has the caller %q", lastCall(t, s).CallerID)
	}
	// Nor with a role whose path ends as another's session begins.
	for _, r := range []string{s.iamARN("role", "/", "app") + "/ec2", s.iamARN("role", "/", "app") + "/instance"} {
		withToken(s, c.AccessKeyID, assumeAs(t, s, r, id), "s3", "GET", "/data", "", "")
		if got := lastCall(t, s).CallerID; got != "" {
			t.Errorf("a session of %s has the caller %q", r, got)
		}
	}
	if s.callerMAC("a", "b/c", "d") == s.callerMAC("a", "b", "c/d") || s.callerMAC("lambda", "r", "i") == s.callerMAC("instance", "r", "i") {
		t.Error("two callers have one proof")
	}
	// STS refuses a name that its own model does not allow.
	s.cfg.EnforceIAM = false
	for _, name := range []string{"ec2/" + id, "x", strings.Repeat("x", 65)} {
		for _, action := range []string{"AssumeRole", "AssumeRoleWithWebIdentity"} {
			rec := asKey(t, s, "nimbus", "sts", http.MethodPost, "/", "Action="+action+"&Version=2011-06-15&WebIdentityToken=x&RoleArn="+s.iamARN("role", "/", "app")+"&RoleSessionName="+name)
			if rec.Code != 400 || action == "AssumeRole" && !strings.Contains(rec.Body.String(), "roleSessionName") {
				t.Errorf("%s with the name %q = %d %s", action, name, rec.Code, rec.Body)
			}
		}
	}
}

func TestAQueueAndALogGroupAreOnTheRecordToo(t *testing.T) {
	s := newEnforcingServer(t, "")
	withToken(s, "nimbus", "", "sqs", "POST", "/", "AmazonSQS.CreateQueue", `{"QueueName":"jobs"}`)
	withToken(s, "nimbus", "", "sqs", "POST", "/", "AmazonSQS.SendMessage", `{"QueueUrl":"http://localhost:4702/000000000000/jobs","MessageBody":"x"}`)
	if e := lastCall(t, s); e.Status != 200 || !strings.HasSuffix(e.ResourceID, ":jobs") {
		t.Errorf("a message reached %q (%d)", e.ResourceID, e.Status)
	}
	withToken(s, "nimbus", "", "logs", "POST", "/", "Logs_20140328.CreateLogGroup", `{"logGroupName":"g"}`)
	withToken(s, "nimbus", "", "logs", "POST", "/", "Logs_20140328.DescribeLogStreams", `{"logGroupName":"g"}`)
	if e := lastCall(t, s); e.ResourceID != s.logGroupARN("g") {
		t.Errorf("a log group: %q", e.ResourceID)
	}
}
