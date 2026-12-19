package aws

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A Lambda handler calls AWS as its EXECUTION ROLE, as in real Lambda,
// where the runtime is given that role's temporary credentials as
// AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_SESSION_TOKEN. Measured
// before this existed: a function whose role granted only S3 reads ran as
// the account root and its PutObject was allowed.

// lambdaTrust and ec2Trust are in ec2_imds_creds_test.go.
const (
	readDataPolicy = `{"Version":"2012-10-17","Statement":[` +
		`{"Effect":"Allow","Action":"s3:ListBucket","Resource":"arn:aws:s3:::data"},` +
		`{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::data/*"}]}`
)

// newEnforcingLambdaServer is a Lambda server with --enforce-iam on.
func newEnforcingLambdaServer(t *testing.T) (*Server, *docker.Fake) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{
		PublicURL: "http://localhost:4702", DataDir: t.TempDir(),
		ClusterTimeout: 50 * time.Millisecond, EnforceIAM: true,
	}, store, bus)
	f := docker.NewFakeFor(t)
	for _, image := range runtimeImages {
		f.Images[image] = true
	}
	s.UseDocker(f)
	return s, f
}

// makeTrustedRole creates a role with the given trust and inline policy.
func makeTrustedRole(t *testing.T, s *Server, name, trust, policy string) string {
	t.Helper()
	iamOK(t, s, url.Values{"Action": {"CreateRole"}, "RoleName": {name},
		"AssumeRolePolicyDocument": {trust}})
	iamOK(t, s, url.Values{"Action": {"PutRolePolicy"}, "RoleName": {name},
		"PolicyName": {"inline"}, "PolicyDocument": {policy}})
	return "arn:aws:iam::000000000000:role/" + name
}

// createProbe creates a function with the given execution role and
// returns the environment its container was really started with -- read
// off the Docker stand-in, so this proves the wiring, not just lambdaEnv.
func createProbe(t *testing.T, s *Server, f *docker.Fake, name, role string) map[string]string {
	t.Helper()
	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions", `{
		"FunctionName": "`+name+`", "Runtime": "python3.12",
		"Role": "`+role+`", "Handler": "app.handler",
		"Code": {"ZipFile": "`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	waitSettled(t, s, name)
	for _, c := range f.Containers() {
		if strings.Contains(c.Name, name) {
			if opts, ok := f.LastRunOptionsFor(c.Name); ok {
				return opts.Env
			}
		}
	}
	t.Fatalf("no container was started for %s", name)
	return nil
}

// seedData makes bucket data with one object, as the root.
func seedData(t *testing.T, s *Server) {
	t.Helper()
	if rec := asKey(t, s, "nimbus", "s3", http.MethodPut, "/data", ""); rec.Code != 200 {
		t.Fatalf("bucket: %d %s", rec.Code, rec.Body)
	}
	if rec := asKey(t, s, "nimbus", "s3", http.MethodPut, "/data/o.txt", "hi"); rec.Code != 200 {
		t.Fatalf("object: %d %s", rec.Code, rec.Body)
	}
}

func TestAHandlerIsGivenItsExecutionRolesCredentials(t *testing.T) {
	s, f := newEnforcingLambdaServer(t)
	role := makeTrustedRole(t, s, "fnrole", lambdaTrust, readDataPolicy)
	env := createProbe(t, s, f, "probe", role)

	if got, want := env["AWS_ACCESS_KEY_ID"], sessionKeyFor(role); got != want {
		t.Errorf("AWS_ACCESS_KEY_ID = %q, want the role's session key %q", got, want)
	}
	if got, want := env["AWS_SECRET_ACCESS_KEY"], stableID(role+"/secret", 40); got != want {
		t.Errorf("AWS_SECRET_ACCESS_KEY = %q, want %q", got, want)
	}
	if tok := env["AWS_SESSION_TOKEN"]; !strings.HasPrefix(tok, "nimbus/") {
		t.Errorf("AWS_SESSION_TOKEN = %q, want a session token", tok)
	}

	// And the key resolves back to that role.
	rec := asKey(t, s, env["AWS_ACCESS_KEY_ID"], "sts", http.MethodPost, "/",
		"Action=GetCallerIdentity&Version=2011-06-15")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<Arn>"+role+"</Arn>") {
		t.Errorf("GetCallerIdentity with the handler's key = %d %s, want %s", rec.Code, rec.Body, role)
	}
}

func TestAHandlersCallsAreDecidedByItsRole(t *testing.T) {
	s, f := newEnforcingLambdaServer(t)
	seedData(t, s)
	role := makeTrustedRole(t, s, "fnrole", lambdaTrust, readDataPolicy)
	key := createProbe(t, s, f, "probe", role)["AWS_ACCESS_KEY_ID"]

	if rec := asKey(t, s, key, "s3", http.MethodGet, "/data", ""); rec.Code != 200 {
		t.Errorf("a list the role allows = %d %s", rec.Code, rec.Body)
	}
	if rec := asKey(t, s, key, "s3", http.MethodGet, "/data/o.txt", ""); rec.Code != 200 {
		t.Errorf("a read the role allows = %d %s", rec.Code, rec.Body)
	}
	rec := asKey(t, s, key, "s3", http.MethodPut, "/data/new.txt", "x")
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "s3:PutObject") ||
		!strings.Contains(rec.Body.String(), role) {
		t.Errorf("a write beyond the role = %d %s, want 403 naming s3:PutObject and %s", rec.Code, rec.Body, role)
	}
}

func TestAnUntrustedOrMissingRoleGivesTheHandlerAKeyThatIsRefused(t *testing.T) {
	s, f := newEnforcingLambdaServer(t)
	seedData(t, s)
	// The role grants the read, so a refusal can only come from the trust.
	untrusted := makeTrustedRole(t, s, "ec2role", ec2Trust, readDataPolicy)
	missing := "arn:aws:iam::000000000000:role/never-created"

	for name, role := range map[string]string{"untrusted": untrusted, "missing": missing} {
		env := createProbe(t, s, f, "probe-"+name, role)
		key := env["AWS_ACCESS_KEY_ID"]
		if key == "nimbus" || key == "" || !strings.HasPrefix(key, "ASIA") {
			t.Errorf("%s: AWS_ACCESS_KEY_ID = %q, want a temporary key", name, key)
		}
		if name == "untrusted" && key == sessionKeyFor(untrusted) {
			t.Errorf("untrusted: the handler was handed a role Lambda may not assume")
		}
		rec := asKey(t, s, key, "s3", http.MethodGet, "/data/o.txt", "")
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), "matches no role") {
			t.Errorf("%s: a read with the handler's key = %d %s, want 403 saying the key matches no role",
				name, rec.Code, rec.Body)
		}
	}
}

// A temporary key that matches no role -- one whose role was deleted, or
// one nobody issued -- is a principal with no policies, NOT the account
// root. A plain key like "nimbus" stays root, so the examples are unchanged.
func TestATemporaryKeyThatMatchesNoRoleIsRefusedNotRoot(t *testing.T) {
	s := newEnforcingServer(t, "")
	seedData(t, s)

	rec := asKey(t, s, "ASIA0123456789ABCDEF", "s3", http.MethodGet, "/data/o.txt", "")
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "matches no role") {
		t.Errorf("an unmatched ASIA key = %d %s, want 403 saying it matches no role", rec.Code, rec.Body)
	}

	// A key AssumeRole issued, for a role deleted since.
	makeRole(t, s, "gone", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`)
	key := sessionKeyFor("arn:aws:iam::000000000000:role/gone")
	if rec := asKey(t, s, key, "s3", http.MethodGet, "/data/o.txt", ""); rec.Code != 200 {
		t.Fatalf("before the delete = %d %s", rec.Code, rec.Body)
	}
	iamOK(t, s, url.Values{"Action": {"DeleteRolePolicy"}, "RoleName": {"gone"}, "PolicyName": {"inline"}})
	iamOK(t, s, url.Values{"Action": {"DeleteRole"}, "RoleName": {"gone"}})
	if rec := asKey(t, s, key, "s3", http.MethodGet, "/data/o.txt", ""); rec.Code != 403 {
		t.Errorf("a deleted role's key = %d %s, want 403", rec.Code, rec.Body)
	}

	if rec := asKey(t, s, "nimbus", "s3", http.MethodGet, "/data/o.txt", ""); rec.Code != 200 {
		t.Errorf("the plain key nimbus = %d %s, want root as before", rec.Code, rec.Body)
	}

	// EKS resolves a token's key through the same rule, so an unmatched
	// key is not the account root there either -- which is the creator a
	// CONFIG_MAP cluster admits.
	if got := s.principalForKey("ASIA0123456789ABCDEF", ""); got == s.accountARN() {
		t.Errorf("EKS maps an unmatched temporary key to the account root %s", got)
	}
}
