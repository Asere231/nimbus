package aws

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Instance credentials: an EC2 instance with an instance profile reads its
// role's credentials from IMDS, at the path botocore's
// InstanceMetadataFetcher asks for (latest/meta-data/iam/security-
// credentials/, then that path plus the role name), in the document AWS's
// own page shows: Code, LastUpdated, Type, AccessKeyId, SecretAccessKey,
// Token, Expiration (docs.aws.amazon.com/AWSEC2/latest/UserGuide/
// instance-metadata-security-credentials.html, read 2026-12-04).

const ec2Trust = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
	`"Principal":{"Service":"ec2.amazonaws.com"},"Action":"sts:AssumeRole"}]}`

const lambdaTrust = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
	`"Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}`

const s3ReadPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
	`"Action":["s3:GetObject","s3:ListBucket"],"Resource":"*"}]}`

func iamOK(t *testing.T, s *Server, form url.Values) {
	t.Helper()
	form.Set("Version", iamVersion)
	if code, body := query(t, s, "iam", form.Encode()); code != 200 {
		t.Fatalf("%s: %d %s", form.Get("Action"), code, body)
	}
}

// makeProfileRole creates a role with a trust policy and one inline policy,
// and an instance profile holding it, through the IAM API.
func makeProfileRole(t *testing.T, s *Server, role, trust, policy, profile string) {
	t.Helper()
	iamOK(t, s, url.Values{"Action": {"CreateRole"}, "RoleName": {role},
		"AssumeRolePolicyDocument": {trust}})
	iamOK(t, s, url.Values{"Action": {"PutRolePolicy"}, "RoleName": {role},
		"PolicyName": {"inline"}, "PolicyDocument": {policy}})
	iamOK(t, s, url.Values{"Action": {"CreateInstanceProfile"}, "InstanceProfileName": {profile}})
	iamOK(t, s, url.Values{"Action": {"AddRoleToInstanceProfile"},
		"InstanceProfileName": {profile}, "RoleName": {role}})
}

// runWithProfile runs one instance, naming the profile with the given
// parameter (IamInstanceProfile.Name or IamInstanceProfile.Arn), which is
// what aws-cli and the aws provider send.
func runWithProfile(t *testing.T, s *Server, param, value string) string {
	t.Helper()
	q := "Action=RunInstances&ImageId=ami-0abcdef1234567890&MinCount=1&MaxCount=1"
	if param != "" {
		q += "&" + param + "=" + url.QueryEscape(value)
	}
	body := mustEC2(t, s, q)
	var got struct {
		Instances []struct {
			ID string `xml:"instanceId"`
		} `xml:"instancesSet>item"`
	}
	if err := xml.Unmarshal(body, &got); err != nil || len(got.Instances) != 1 {
		t.Fatalf("RunInstances: %v\n%s", err, body)
	}
	return got.Instances[0].ID
}

func imds(t *testing.T, s *Server, id, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.instanceMetadata(id).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/latest/"+path, nil))
	return rec.Code, rec.Body.String()
}

type imdsCredentials struct {
	Code            string
	Message         string
	LastUpdated     string
	Type            string
	AccessKeyID     string `json:"AccessKeyId"`
	SecretAccessKey string
	Token           string
	Expiration      string
}

func readCredentials(t *testing.T, s *Server, id, role string) imdsCredentials {
	t.Helper()
	code, body := imds(t, s, id, "meta-data/iam/security-credentials/"+role)
	if code != 200 {
		t.Fatalf("credentials for %s = %d %s", role, code, body)
	}
	var c imdsCredentials
	if err := json.Unmarshal([]byte(body), &c); err != nil {
		t.Fatalf("credentials are not JSON: %v\n%s", err, body)
	}
	return c
}

func TestAnInstanceWithAProfileGetsItsRolesCredentials(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeProfileRole(t, s, "app", ec2Trust, s3ReadPolicy, "app-profile")
	id := runWithProfile(t, s, "IamInstanceProfile.Name", "app-profile")

	code, body := imds(t, s, id, "meta-data/iam/security-credentials/")
	if code != 200 || strings.TrimSpace(body) != "app" {
		t.Fatalf("the role listing = %d %q, want 200 \"app\"", code, body)
	}

	c := readCredentials(t, s, id, "app")
	roleARN := s.iamARN("role", "/", "app")
	if c.Code != "Success" || c.Type != "AWS-HMAC" {
		t.Errorf("Code/Type = %q/%q, want Success/AWS-HMAC", c.Code, c.Type)
	}
	// The SAME key sts:AssumeRole derives for this role, which is what lets
	// principal.go map a call made with it back to the role.
	if c.AccessKeyID != sessionKeyFor(roleARN) {
		t.Errorf("AccessKeyId = %q, want the role's derived key %q", c.AccessKeyID, sessionKeyFor(roleARN))
	}
	if c.SecretAccessKey == "" || c.Token == "" {
		t.Errorf("SecretAccessKey/Token empty: %+v", c)
	}
	// botocore parses Expiration with exactly this layout.
	exp, err := time.Parse("2006-01-02T15:04:05Z", c.Expiration)
	if err != nil {
		t.Fatalf("Expiration %q does not parse as %%Y-%%m-%%dT%%H:%%M:%%SZ: %v", c.Expiration, err)
	}
	if until := time.Until(exp); until < 50*time.Minute || until > 61*time.Minute {
		t.Errorf("Expiration is %v from now, want about an hour", until)
	}
	if _, err := time.Parse("2006-01-02T15:04:05Z", c.LastUpdated); err != nil {
		t.Errorf("LastUpdated %q: %v", c.LastUpdated, err)
	}

	code, body = imds(t, s, id, "meta-data/iam/info")
	var info struct {
		Code, LastUpdated, InstanceProfileArn, InstanceProfileId string
	}
	if code != 200 || json.Unmarshal([]byte(body), &info) != nil {
		t.Fatalf("iam/info = %d %s", code, body)
	}
	if info.Code != "Success" || info.InstanceProfileArn != s.iamARN("instance-profile", "/", "app-profile") ||
		!strings.HasPrefix(info.InstanceProfileId, "AIPA") {
		t.Errorf("iam/info = %+v", info)
	}

	// A role name that is not the profile's is not a path.
	if code, _ := imds(t, s, id, "meta-data/iam/security-credentials/other"); code != 404 {
		t.Errorf("credentials for a role the instance does not have = %d, want 404", code)
	}
}

func TestAProfileNamedByArnWorksToo(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeProfileRole(t, s, "app", ec2Trust, s3ReadPolicy, "app-profile")
	id := runWithProfile(t, s, "IamInstanceProfile.Arn", s.iamARN("instance-profile", "/", "app-profile"))
	if c := readCredentials(t, s, id, "app"); c.AccessKeyID != sessionKeyFor(s.iamARN("role", "/", "app")) {
		t.Errorf("AccessKeyId = %q", c.AccessKeyID)
	}
}

func TestTheMintedCredentialsAreTheRoles(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeProfileRole(t, s, "app", ec2Trust, s3ReadPolicy, "app-profile")
	asKey(t, s, "nimbus", "s3", http.MethodPut, "/data", "")
	asKey(t, s, "nimbus", "s3", http.MethodPut, "/data/a.txt", "hello")
	id := runWithProfile(t, s, "IamInstanceProfile.Name", "app-profile")
	c := readCredentials(t, s, id, "app")

	rec := asKey(t, s, c.AccessKeyID, "sts", http.MethodPost, "/", "Action=GetCallerIdentity&Version=2011-06-15")
	if !strings.Contains(rec.Body.String(), "role/app") {
		t.Errorf("GetCallerIdentity with the minted key = %d %s, want the role", rec.Code, rec.Body)
	}
	if rec := asKey(t, s, c.AccessKeyID, "s3", http.MethodGet, "/data/a.txt", ""); rec.Code != 200 {
		t.Errorf("a read the role grants = %d %s", rec.Code, rec.Body)
	}
	rec = asKey(t, s, c.AccessKeyID, "s3", http.MethodPut, "/data/b.txt", "nope")
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "s3:PutObject") {
		t.Errorf("a write the role does not grant = %d %s, want 403 naming s3:PutObject", rec.Code, rec.Body)
	}
}

func TestAnInstanceWithNoProfileHasNoCredentials(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeProfileRole(t, s, "app", ec2Trust, s3ReadPolicy, "app-profile")
	id := runWithProfile(t, s, "", "")
	for _, p := range []string{"meta-data/iam/", "meta-data/iam/info",
		"meta-data/iam/security-credentials/", "meta-data/iam/security-credentials/app"} {
		if code, body := imds(t, s, id, p); code != 404 {
			t.Errorf("%s on an instance with no profile = %d %q, want 404", p, code, body)
		}
	}
	// The rest of IMDS is unchanged.
	if code, body := imds(t, s, id, "meta-data/instance-id"); code != 200 || body != id {
		t.Errorf("instance-id = %d %q", code, body)
	}
}

func TestAProfileWithNoRoleHasNoCredentialsAndARoleAddedLaterDoes(t *testing.T) {
	s := newEnforcingServer(t, "")
	iamOK(t, s, url.Values{"Action": {"CreateRole"}, "RoleName": {"app"},
		"AssumeRolePolicyDocument": {ec2Trust}})
	iamOK(t, s, url.Values{"Action": {"CreateInstanceProfile"}, "InstanceProfileName": {"empty"}})
	id := runWithProfile(t, s, "IamInstanceProfile.Name", "empty")

	if code, body := imds(t, s, id, "meta-data/iam/security-credentials/"); code != 404 {
		t.Errorf("a profile with no role = %d %q, want 404", code, body)
	}

	// The role is read from the profile when asked, so adding one now is
	// seen at the next read -- and removing it is too.
	iamOK(t, s, url.Values{"Action": {"AddRoleToInstanceProfile"},
		"InstanceProfileName": {"empty"}, "RoleName": {"app"}})
	if c := readCredentials(t, s, id, "app"); c.AccessKeyID == "" {
		t.Errorf("after adding the role: %+v", c)
	}
	iamOK(t, s, url.Values{"Action": {"RemoveRoleFromInstanceProfile"},
		"InstanceProfileName": {"empty"}, "RoleName": {"app"}})
	if code, _ := imds(t, s, id, "meta-data/iam/security-credentials/app"); code != 404 {
		t.Errorf("after removing the role = %d, want 404", code)
	}
}

// A role whose trust policy does not let EC2 assume it is not minted. IMDS
// answers 200 with a Code and a Message, which is the shape botocore's
// InstanceMetadataFetcher logs and treats as "no credentials" (botocore
// 1.38.34, utils.py). The Code string is Nimbus's own.
func TestARoleThatDoesNotTrustEC2IsNotMinted(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeProfileRole(t, s, "fn", lambdaTrust, s3ReadPolicy, "fn-profile")
	id := runWithProfile(t, s, "IamInstanceProfile.Name", "fn-profile")

	c := readCredentials(t, s, id, "fn")
	if c.AccessKeyID != "" || c.SecretAccessKey != "" || c.Token != "" {
		t.Errorf("credentials minted for a role that does not trust ec2.amazonaws.com: %+v", c)
	}
	if c.Code == "" || c.Code == "Success" || !strings.Contains(c.Message, "ec2.amazonaws.com") {
		t.Errorf("refusal = %+v, want a Code and a Message naming ec2.amazonaws.com", c)
	}
}

func TestAnUnknownProfileIsRefused(t *testing.T) {
	s := newEnforcingServer(t, "")
	code, body := ec2(t, s, "Action=RunInstances&ImageId=ami-1&MinCount=1&MaxCount=1&IamInstanceProfile.Name=nosuch")
	if code != 400 || !strings.Contains(string(body), "InvalidParameterValue") || !strings.Contains(string(body), "nosuch") {
		t.Errorf("an unknown profile = %d %s, want 400 InvalidParameterValue naming it", code, body)
	}
}

// The aws provider reads iam_instance_profile back from DescribeInstances;
// measured with aws provider 5.x, not echoing it left a plan that wanted
// `+ iam_instance_profile = "tfapp"` after every apply.
func TestDescribeInstancesEchoesTheProfile(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeProfileRole(t, s, "app", ec2Trust, s3ReadPolicy, "app-profile")
	id := runWithProfile(t, s, "IamInstanceProfile.Name", "app-profile")
	body := mustEC2(t, s, "Action=DescribeInstances&InstanceId.1="+id)
	var got struct {
		Profile struct {
			Arn string `xml:"arn"`
			ID  string `xml:"id"`
		} `xml:"reservationSet>item>instancesSet>item>iamInstanceProfile"`
	}
	if err := xml.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Profile.Arn != s.iamARN("instance-profile", "/", "app-profile") || !strings.HasPrefix(got.Profile.ID, "AIPA") {
		t.Errorf("iamInstanceProfile = %+v\n%s", got.Profile, body)
	}
}
