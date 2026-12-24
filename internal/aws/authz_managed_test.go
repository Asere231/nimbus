package aws

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/authz"
)

// What the policies somebody attaches to a node, a function or a person say.
func TestBundledPoliciesDecide(t *testing.T) {
	for _, c := range []struct {
		policy, action, resource string
		allowed                  bool
	}{
		{"service-role/AWSLambdaSQSQueueExecutionRole", "sqs:ReceiveMessage", "arn:aws:sqs:us-east-1:000000000000:q", true},
		{"service-role/AWSLambdaSQSQueueExecutionRole", "sqs:SendMessage", "arn:aws:sqs:us-east-1:000000000000:q", false},
		{"service-role/AWSLambdaDynamoDBExecutionRole", "dynamodb:GetRecords", "*", true},
		{"service-role/AWSLambdaDynamoDBExecutionRole", "dynamodb:PutItem", "*", false},
		{"service-role/AWSLambdaVPCAccessExecutionRole", "logs:PutLogEvents", "*", true},
		{"AmazonEKSWorkerNodePolicy", "eks:DescribeCluster", "*", true},
		{"AmazonEKSWorkerNodePolicy", "ec2:RunInstances", "*", false},
		{"AmazonEKS_CNI_Policy", "ec2:CreateTags", "arn:aws:ec2:us-east-1:000000000000:network-interface/eni-1", true},
		{"AmazonEKS_CNI_Policy", "ec2:CreateTags", "arn:aws:ec2:us-east-1:000000000000:instance/i-1", false},
		{"PowerUserAccess", "dynamodb:DeleteTable", "*", true},
		{"PowerUserAccess", "iam:CreateUser", "*", false},
		{"PowerUserAccess", "iam:ListRoles", "*", true},
		{"IAMReadOnlyAccess", "iam:GetRole", "*", true},
		{"IAMReadOnlyAccess", "iam:DeleteRole", "*", false},
		{"AmazonVPCReadOnlyAccess", "ec2:DescribeVpcs", "*", true},
		{"AmazonVPCReadOnlyAccess", "ec2:CreateVpc", "*", false},
	} {
		rules, err := managedPolicyRules(awsManagedPrefix + c.policy)
		if err != nil {
			t.Errorf("%s: %v", c.policy, err)
			continue
		}
		d := authz.Evaluate(authz.Request{Action: c.action, Resource: c.resource, Context: map[string]string{}}, rules)
		if d.Allowed != c.allowed {
			t.Errorf("%s, %s on %s: allowed %v (%s)", c.policy, c.action, c.resource, d.Allowed, d.Reason)
		}
	}
}

// The ones too long to be read by anybody stay out and say so.
func TestThePoliciesLeftOutRefuse(t *testing.T) {
	for _, name := range []string{"ReadOnlyAccess", "SecurityAudit", "job-function/ViewOnlyAccess", "CloudWatchFullAccessV2"} {
		if _, err := managedPolicyRules(awsManagedPrefix + name); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A bundled policy reads back with the version and the dates AWS gives it.
func TestABundledPolicyReadsAsAWSsOwn(t *testing.T) {
	s := newEnforcingServer(t, "")
	const arn = awsManagedPrefix + "AmazonSQSReadOnlyAccess"
	for _, c := range []struct {
		pairs []string
		says  []string
		not   string
	}{
		{[]string{"Action", "GetPolicy", "PolicyArn", arn}, []string{"<DefaultVersionId>v4<", "<CreateDate>2015-02-06T18:41:00Z<", "<UpdateDate>2024-05-24T18:16:00Z<"}, ""},
		{[]string{"Action", "GetPolicyVersion", "PolicyArn", arn, "VersionId", "v4"}, []string{"<VersionId>v4<", "ListMessageMoveTasks", "<CreateDate>2024-05-24T18:16:00Z<"}, ""},
		{[]string{"Action", "ListPolicyVersions", "PolicyArn", arn}, []string{"<VersionId>v4<"}, ""},
	} {
		code, body := iamAs(t, s, "nimbus", c.pairs...)
		if code != http.StatusOK {
			t.Fatalf("%v = %d %s", c.pairs, code, body)
		}
		for _, want := range c.says {
			if !strings.Contains(body, want) {
				t.Errorf("%v does not say %s: %s", c.pairs, want, body)
			}
		}
	}
	if code, body := iamAs(t, s, "nimbus", "Action", "GetPolicyVersion", "PolicyArn", arn, "VersionId", "v1"); code != 404 || !strings.Contains(body, "NoSuchEntity") {
		t.Errorf("a version that is not the default = %d %s", code, body)
	}
}

func TestListPoliciesTakesAScope(t *testing.T) {
	s := newEnforcingServer(t, "")
	if code, body := iamAs(t, s, "nimbus", "Action", "CreatePolicy", "PolicyName", "mine", "Path", "/team/", "PolicyDocument", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	for _, c := range []struct {
		pairs     []string
		mine, aws bool
	}{
		{nil, true, true}, {[]string{"Scope", "All"}, true, true}, {[]string{"Scope", "Local"}, true, false}, {[]string{"Scope", "AWS"}, false, true},
		{[]string{"PathPrefix", "/team/"}, true, false}, {[]string{"Scope", "AWS", "PathPrefix", "/"}, false, true}, {[]string{"PathPrefix", "/service-role/"}, false, false},
	} {
		code, body := iamAs(t, s, "nimbus", append([]string{"Action", "ListPolicies"}, c.pairs...)...)
		if code != 200 || strings.Contains(body, ">mine<") != c.mine || strings.Contains(body, ">AmazonSQSReadOnlyAccess<") != c.aws {
			t.Errorf("%v = %d, mine %v, AWS's %v", c.pairs, code, strings.Contains(body, ">mine<"), strings.Contains(body, ">AmazonSQSReadOnlyAccess<"))
		}
	}
	// Only what is on a role or a user, counted.
	const sqs = awsManagedPrefix + "AmazonSQSReadOnlyAccess"
	iamAs(t, s, "nimbus", "Action", "CreateRole", "RoleName", "r", "AssumeRolePolicyDocument", `{"Version":"2012-10-17","Statement":[]}`)
	iamAs(t, s, "nimbus", "Action", "CreateUser", "UserName", "u")
	iamAs(t, s, "nimbus", "Action", "AttachRolePolicy", "RoleName", "r", "PolicyArn", sqs)
	iamAs(t, s, "nimbus", "Action", "AttachUserPolicy", "UserName", "u", "PolicyArn", sqs)
	if _, body := iamAs(t, s, "nimbus", "Action", "ListPolicies", "OnlyAttached", "true"); strings.Count(body, "<PolicyName>") != 1 || !strings.Contains(body, "<AttachmentCount>2<") {
		t.Errorf("only what is attached: %s", body)
	}
	if _, body := iamAs(t, s, "nimbus", "Action", "GetPolicy", "PolicyArn", sqs); !strings.Contains(body, "<AttachmentCount>2<") {
		t.Errorf("GetPolicy: %s", body)
	}
	if code, body := iamAs(t, s, "nimbus", "Action", "ListPolicies", "Scope", "Mine"); code != 400 || !strings.Contains(body, "Scope") {
		t.Errorf("a scope there is not = %d %s", code, body)
	}
}
