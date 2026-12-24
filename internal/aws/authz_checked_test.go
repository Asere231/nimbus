package aws

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The checked table: every request Nimbus serves, the permission it asks for
// and the resource that permission is on, as AWS documents them. The sources
// and the day they were read are in testdata/iam_checked.json. No test can
// notice AWS changing a page; what these notice is Nimbus moving away from
// what was read.

type checkedCall struct {
	Service, Request string
	// Headers an S3 request carries that change what it needs.
	Headers map[string]string
	Body    map[string]any
	// Action is null where AWS has no permission for the call, which is
	// then either open to everybody (sts) or refused (s3).
	Action    *string
	Resources []string
	// Also are the other permissions the same request needs.
	Also []permission
}

func checkedAWS(t *testing.T) (calls []checkedCall, policies map[string]string) {
	t.Helper()
	raw, err := os.ReadFile("testdata/iam_checked.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Read     string
		Requests []checkedCall
		Policies []struct {
			Policy, Version, SHA256 string
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Read == "" || len(doc.Requests) == 0 || len(doc.Policies) == 0 {
		t.Fatal("the checked table is empty or undated")
	}
	policies = map[string]string{}
	for _, p := range doc.Policies {
		policies[p.Policy] = p.Version + " " + p.SHA256
	}
	return doc.Requests, policies
}

func (c checkedCall) request() *http.Request {
	switch c.Service {
	case "ec2", "iam", "sts":
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(c.Request))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
		return r
	}
	body, _ := json.Marshal(c.Body)
	if c.Service == "dynamodb" || c.Service == "logs" || c.Service == "sqs" {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		r.Header.Set("X-Amz-Target", c.Request)
		return r
	}
	method, path, _ := strings.Cut(c.Request, " ")
	r := httptest.NewRequest(method, path, strings.NewReader(string(body)))
	for name, v := range c.Headers {
		r.Header.Set(name, v)
	}
	return r
}

// seedChecked makes the things whose ARN a request does not spell out, and
// returns what the table's placeholders stand for.
func seedChecked(t *testing.T, s *Server) *strings.Replacer {
	t.Helper()
	iam := func(form url.Values) {
		form.Set("Version", iamVersion)
		if code, body := query(t, s, "iam", form.Encode()); code != 200 {
			t.Fatalf("%s: %d %s", form.Get("Action"), code, body)
		}
	}
	trust := []string{`{"Version":"2012-10-17","Statement":[]}`}
	iam(url.Values{"Action": {"CreateRole"}, "RoleName": {"pathed"}, "Path": {"/team/"},
		"AssumeRolePolicyDocument": trust})
	iam(url.Values{"Action": {"CreateRole"}, "RoleName": {"r"}, "AssumeRolePolicyDocument": trust})

	rt := &routeTable{RouteTableID: "rtb-seeded", VpcID: "vpc-1",
		AssociationSet: []routeAssociation{{RouteTableAssociationID: "rtbassoc-1"}}}
	if err := s.save(rt, typeRouteTbl, "", "vpc-1"); err != nil {
		t.Fatal(err)
	}

	stream := makeStreamTable(t, s, "streamed", "KEYS_ONLY")

	if code, body := jsonCallTo(t, s, "eks", http.MethodPost, "/clusters", `{"name":"c",
		"roleArn":"arn:aws:iam::000000000000:role/r","resourcesVpcConfig":{"subnetIds":[]},
		"accessConfig":{"authenticationMode":"API"}}`); code != 200 {
		t.Fatalf("creating the cluster: %d %s", code, body)
	}
	code, body := jsonCallTo(t, s, "eks", http.MethodPost, "/clusters/c/access-entries",
		`{"principalArn":"arn:aws:iam::000000000000:role/r"}`)
	if code != 200 {
		t.Fatalf("creating the access entry: %d %s", code, body)
	}
	var made struct {
		AccessEntry struct{ AccessEntryArn string }
	}
	if json.Unmarshal([]byte(body), &made) != nil || made.AccessEntry.AccessEntryArn == "" {
		t.Fatalf("no entry ARN in %s", body)
	}
	return strings.NewReplacer(
		"arn:aws:dynamodb:us-east-1:000000000000:table/streamed/stream/SEEDED", stream,
		"arn:aws:eks:us-east-1:000000000000:access-entry/c/role/000000000000/r/SEEDED", made.AccessEntry.AccessEntryArn)
}

func jsonCallTo(t *testing.T, s *Server, service, method, path, body string) (int, string) {
	t.Helper()
	rec := asKey(t, s, "nimbus", service, method, path, body)
	return rec.Code, rec.Body.String()
}

func TestEveryRequestAsksForWhatAWSDocuments(t *testing.T) {
	s := newEnforcingServer(t, "")
	seeded := seedChecked(t, s)
	calls, _ := checkedAWS(t)
	for _, c := range calls {
		got, ok := s.authzTarget(c.request(), c.Service)
		if c.Action == nil {
			if ok && got.Action != alwaysAllowed {
				t.Errorf("%s %s asks for %s, and AWS has no permission for it", c.Service, c.Request, got.Action)
			}
			continue
		}
		if !ok {
			t.Errorf("%s %s cannot be authorized, want %s", c.Service, c.Request, *c.Action)
			continue
		}
		want := make([]string, len(c.Resources))
		for i, r := range c.Resources {
			want[i] = seeded.Replace(r)
		}
		if have := append([]string{got.Resource}, got.Others...); got.Action != *c.Action || !reflect.DeepEqual(have, want) {
			t.Errorf("%s %s %v\n  asks for %s on %v\n  AWS says %s on %v", c.Service, c.Request, c.Body, got.Action, have, *c.Action, want)
		}
		if !reflect.DeepEqual(got.Also, c.Also) {
			t.Errorf("%s %s %v\n  also asks for %v\n  AWS says %v", c.Service, c.Request, c.Headers, got.Also, c.Also)
		}
	}
}

// The table must cover what is served, or a new action goes unchecked.
func TestEveryRoutedActionIsInTheCheckedTable(t *testing.T) {
	calls, _ := checkedAWS(t)
	seen := map[string]bool{}
	for _, c := range calls {
		name := c.Request
		if form, err := url.ParseQuery(c.Request); err == nil && form.Get("Action") != "" {
			name = form.Get("Action")
		}
		seen[c.Service+" "+name[strings.LastIndex(name, ".")+1:]] = true
	}
	for _, svc := range []struct{ service, file, function string }{
		{"sts", "sts.go", "(s *Server) serveSTS"},
		{"ec2", "ec2.go", "(s *Server) serveEC2"},
		{"iam", "iam.go", "(s *Server) serveIAM"},
		{"dynamodb", "dynamodb.go", "(s *Server) serveDynamoDB"},
		{"logs", "logs.go", "(s *Server) serveLogs"},
		{"sqs", "sqs.go", "(s *Server) sqsAction"},
	} {
		for _, action := range routedActions(t, svc.file, svc.function) {
			if !seen[svc.service+" "+action] {
				t.Errorf("%s %s is served and is not in testdata/iam_checked.json: read AWS's page for it and add it", svc.service, action)
			}
		}
	}
}

// The same for what is done to an S3 object, which no action names.
func TestEveryObjectOperationIsInTheCheckedTable(t *testing.T) {
	calls, _ := checkedAWS(t)
	seen := map[s3Op]bool{}
	for _, c := range calls {
		if c.Service == "s3" && strings.Contains(c.Request, " /b/k") {
			if op, aerr := objectOp(c.request()); aerr == nil {
				seen[op] = true
			}
		}
	}
	for _, o := range s3ObjectOps {
		for _, op := range []s3Op{o.op, o.copied} {
			if op != "" && !seen[op] {
				t.Errorf("%s is served and is not in testdata/iam_checked.json: read AWS's page for it and add it", op)
			}
		}
	}
}

func TestEveryBundledPolicyIsWhatAWSPublishes(t *testing.T) {
	_, policies := checkedAWS(t)
	seen := map[string]bool{}
	for arn, p := range awsManagedPolicies {
		name := arn[strings.LastIndex(arn, "/")+1:]
		seen[name] = true
		var doc any
		if err := json.Unmarshal(p.Document, &doc); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		canonical, _ := json.Marshal(doc)
		got := fmt.Sprintf("%s %x", p.Version, sha256.Sum256(canonical))
		if want, ok := policies[name]; !ok {
			t.Errorf("%s is bundled and was never checked against AWS's page", name)
		} else if got != want {
			t.Errorf("%s is no longer what AWS's page said:\n  Nimbus %s\n  AWS    %s", name, got, want)
		}
	}
	for name := range policies {
		if !seen[name] {
			t.Errorf("%s is in the checked table and not bundled", name)
		}
	}
}

// --- what the wrong resource let through ----------------------------------

func iamAs(t *testing.T, s *Server, key string, pairs ...string) (int, string) {
	t.Helper()
	form := url.Values{"Version": {iamVersion}}
	for i := 0; i+1 < len(pairs); i += 2 {
		form.Set(pairs[i], pairs[i+1])
	}
	rec := asKey(t, s, key, "iam", http.MethodPost, "/", form.Encode())
	return rec.Code, rec.Body.String()
}

// The permission is on the ROLE. Asked of the policy instead, "may attach my
// own policies" let a caller attach an admin policy to itself.
func TestAttachingAPolicyIsAPermissionOnTheRole(t *testing.T) {
	s := newEnforcingServer(t, "")
	const admin = "arn:aws:iam::aws:policy/AdministratorAccess"
	makeRole(t, s, "sneaky", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
		"Action":"iam:AttachRolePolicy","Resource":["arn:aws:iam::000000000000:policy/*","arn:aws:iam::aws:policy/*"]}]}`)
	makeRole(t, s, "granter", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
		"Action":"iam:AttachRolePolicy","Resource":"arn:aws:iam::000000000000:role/worker"}]}`)
	makeRole(t, s, "worker", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:ListQueues","Resource":"*"}]}`)

	// An InstanceProfileName the action ignores must not change the answer.
	for _, extra := range []string{"InstanceProfileName", "UserName"} {
		if code, body := iamAs(t, s, "sneaky", "Action", "AttachRolePolicy", "RoleName", "sneaky",
			"PolicyArn", admin, extra, "x"); code != 403 {
			t.Fatalf("a grant on policies attached one to a role: %d %s", code, body)
		}
	}
	if code, body := iamAs(t, s, "granter", "Action", "AttachRolePolicy", "RoleName", "worker",
		"PolicyArn", admin); code != 200 {
		t.Fatalf("a grant on the role was refused: %d %s", code, body)
	}
	if code, _ := iamAs(t, s, "granter", "Action", "AttachRolePolicy", "RoleName", "granter",
		"PolicyArn", admin); code != 403 {
		t.Errorf("a grant on one role reached another: %d", code)
	}
}

// Any policy AWS manages can be attached; one Nimbus does not know refuses by
// name when it has to decide.
func TestAnAWSManagedPolicyCanBeAttached(t *testing.T) {
	s := newEnforcingServer(t, "")
	for role, policy := range map[string]string{"reader": "AmazonS3ReadOnlyAccess", "mystery": "SecurityAudit"} {
		makeRole(t, s, role, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:ListQueues","Resource":"*"}]}`)
		if code, body := iamAs(t, s, "nimbus", "Action", "AttachRolePolicy", "RoleName", role,
			"PolicyArn", "arn:aws:iam::aws:policy/"+policy); code != 200 {
			t.Fatalf("attaching %s: %d %s", policy, code, body)
		}
	}
	if rec := asKey(t, s, "reader", "s3", http.MethodGet, "/", ""); rec.Code != 200 {
		t.Errorf("a bundled policy grants nothing: %d %s", rec.Code, rec.Body)
	}
	rec := asKey(t, s, "mystery", "s3", http.MethodGet, "/", "")
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "SecurityAudit") {
		t.Errorf("an unknown policy did not refuse by name: %d %s", rec.Code, rec.Body)
	}
}

// A role with a path is found by its name alone, as every call sends it.
func TestARoleWithAPathIsFoundByName(t *testing.T) {
	s := newEnforcingServer(t, "")
	trust := `{"Version":"2012-10-17","Statement":[]}`
	create := []string{"Action", "CreateRole", "RoleName", "deep", "AssumeRolePolicyDocument", trust}
	if code, body := iamAs(t, s, "nimbus", append(create, "Path", "/team/")...); code != 200 {
		t.Fatalf("creating: %d %s", code, body)
	}
	code, body := iamAs(t, s, "nimbus", "Action", "GetRole", "RoleName", "deep")
	if code != 200 || !strings.Contains(body, "role/team/deep") {
		t.Errorf("reading it back: %d %s", code, body)
	}
	if code, _ := iamAs(t, s, "nimbus", create...); code != 409 {
		t.Errorf("a second role of the same name answered %d, want 409", code)
	}
	if code, body := iamAs(t, s, "nimbus", "Action", "DeleteRole", "RoleName", "deep"); code != 200 {
		t.Errorf("deleting it: %d %s", code, body)
	}
}

// An index is its own resource: a grant on the table does not reach it, and a
// grant on it does not reach the table.
func TestAnIndexIsNotItsTable(t *testing.T) {
	s := newEnforcingServer(t, "")
	const table = "arn:aws:dynamodb:us-east-1:000000000000:table/events"
	makeStreamTable(t, s, "events", "KEYS_ONLY")
	allow := func(resource string) string {
		return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"dynamodb:*","Resource":"` + resource + `"}]}`
	}
	makeRole(t, s, "tables", allow(table))
	makeRole(t, s, "indexes", allow(table+"/index/*"))
	scan := func(key, action, body string) int {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("X-Amz-Target", "DynamoDB_20120810."+action)
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+key+"/20261110/us-east-1/dynamodb/aws4_request, SignedHeaders=host, Signature=x")
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		return rec.Code
	}
	plain, index := `{"TableName":"events"}`, `{"TableName":"events","IndexName":"by"}`
	for _, c := range []struct {
		key, action, body string
		refused           bool
	}{
		{"tables", "Scan", plain, false},
		{"tables", "Scan", index, true},
		{"indexes", "Scan", index, false},
		{"indexes", "Scan", plain, true},
		// An IndexName means nothing to a write, and must not buy one.
		{"indexes", "DeleteTable", index, true},
	} {
		if code := scan(c.key, c.action, c.body); (code == 403) != c.refused {
			t.Errorf("%s %s %s answered %d, refused should be %v", c.key, c.action, c.body, code, c.refused)
		}
	}
}

// A request must be judged as what it does. A delete carrying ?uploads was
// judged as a write, so a caller who could only write could delete.
func TestAFlagDoesNotChangeWhatADeleteIs(t *testing.T) {
	s := newEnforcingServer(t, "")
	asKey(t, s, "nimbus", "s3", http.MethodPut, "/b", "")
	asKey(t, s, "nimbus", "s3", http.MethodPut, "/b/k", "x")
	makeRole(t, s, "writer", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
		"Action":["s3:PutObject","s3:PutBucketTagging","s3:ListBucketVersions"],"Resource":["arn:aws:s3:::b","arn:aws:s3:::b/*"]}]}`)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodDelete, "/b/k?uploads", ""},
		{http.MethodGet, "/b/k?uploads", ""},
		{http.MethodDelete, "/b?versions", ""},
	} {
		if rec := asKey(t, s, "writer", "s3", c.method, c.path, c.body); rec.Code != 403 {
			t.Errorf("%s %s answered %d to a caller who may only write", c.method, c.path, rec.Code)
		}
	}
	// Two sub-resources at once are one request, the same one every time.
	for range 40 {
		r := httptest.NewRequest(http.MethodPut, "/b?tagging&policy", nil)
		if got := subResource(r); got != "policy" {
			t.Fatalf("the request is about ?%s this time", got)
		}
	}
}
