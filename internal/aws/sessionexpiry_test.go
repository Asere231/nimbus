package aws

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A temporary credential that has expired stops working.
//
// Measured against the live server on 2026-12-15, before this existed:
// `aws sts assume-role` handed back key ASIA7C755B528F26B4B6 with an
// `Expiration` fifteen minutes out, and that key -- sent with a wrong
// secret AND a garbage session token -- still reported
// `arn:aws:iam::000000000000:role/reader` from `get-caller-identity` and
// still listed S3. The credential was a pure function of the role's ARN:
// no issuance, no session, no deadline. `Expiration` was decoration.

// asSession replays a request carrying both a session access key and a
// session token, which is what a temporary credential really is.
func asSession(t *testing.T, s *Server, key, token, service, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, nil)
	if service != "s3" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	}
	r.Header.Set("Authorization",
		"AWS4-HMAC-SHA256 Credential="+key+"/20261110/us-east-1/"+service+"/aws4_request, "+
			"SignedHeaders=host;x-amz-date, Signature=2c90a61f")
	if token != "" {
		r.Header.Set("X-Amz-Security-Token", token)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec
}

const probeRoleARN = "arn:aws:iam::000000000000:role/reader"

// The refusal, with AWS's own code and wording.
func TestAnExpiredSessionCredentialIsRefused(t *testing.T) {
	s := newTestServer(t)
	now := time.Now()
	expiredAt := now.Add(-time.Minute)
	token := s.sessionTokenFor(probeRoleARN, "sess", expiredAt)

	rec := asSession(t, s, sessionKeyFor(probeRoleARN), token, "s3", http.MethodGet, "/")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an expired session credential = %d, want 403\n%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// `ExpiredTokenException` with HTTP 403 and this exact sentence are
	// AWS's, from the STS CommonErrors page and from botocore's own sts
	// model on disk, which declares that spelling and no other.
	if !strings.Contains(body, "ExpiredTokenException") {
		t.Errorf("refusal does not carry ExpiredTokenException: %s", body)
	}
	if !strings.Contains(body, "The security token included in the request has expired") {
		t.Errorf("refusal does not carry AWS's wording: %s", body)
	}
	// WHEN, which AWS's sentence does not say and a person needs.
	if !strings.Contains(body, expiredAt.UTC().Format(time.RFC3339)) {
		t.Errorf("refusal does not say when it expired: %s", body)
	}
}

// The control the refusal means nothing without.
func TestALiveSessionCredentialIsAccepted(t *testing.T) {
	s := newTestServer(t)
	token := s.sessionTokenFor(probeRoleARN, "sess", time.Now().Add(time.Hour))
	rec := asSession(t, s, sessionKeyFor(probeRoleARN), token, "s3", http.MethodGet, "/")
	if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "ExpiredTokenException") {
		t.Fatalf("a live session credential was refused as expired: %s", rec.Body.String())
	}
}

// AUTHENTICATION, not authorization -- the same placement and the same
// reasoning as a presigned URL's deadline, which sits beside it in
// `route`. An expired credential is refused whether or not --enforce-iam
// is on, because real AWS has no mode in which it is not.
func TestAnExpiredSessionCredentialIsRefusedWithEnforcementOff(t *testing.T) {
	s := newTestServer(t) // enforcement off
	if s.cfg.EnforceIAM {
		t.Fatal("this test needs enforcement off to mean anything")
	}
	token := s.sessionTokenFor(probeRoleARN, "sess", time.Now().Add(-time.Minute))
	rec := asSession(t, s, sessionKeyFor(probeRoleARN), token, "s3", http.MethodGet, "/")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an expired credential with the flag off = %d, want 403\n%s",
			rec.Code, rec.Body.String())
	}
}

// The deadline is MAC'd, so it cannot be moved by whoever holds the token.
// This is the one half of an AWS credential Nimbus can honestly verify --
// it minted the token, so it holds the secret, the same rule that lets a
// GCS signed URL and an Azure SAS be checked and a presigned URL's
// signature not be.
func TestATamperedSessionDeadlineIsRefused(t *testing.T) {
	s := newTestServer(t)
	live := s.sessionTokenFor(probeRoleARN, "sess", time.Now().Add(-time.Minute))

	// Move the deadline far into the future, which is the useful attack:
	// a credential that has expired being given a longer life.
	parts := strings.Split(strings.TrimPrefix(live, sessionTokenPrefix), ".")
	if len(parts) != 3 {
		t.Fatalf("a session token is %d parts, want 3: %q", len(parts), live)
	}
	forged := sessionTokenPrefix + parts[0] + "." +
		encodeDeadline(time.Now().Add(100*time.Hour)) + "." + parts[2]
	if forged == live {
		t.Fatal("the forged token equals the real one, so this asserts nothing")
	}

	rec := asSession(t, s, sessionKeyFor(probeRoleARN), forged, "s3", http.MethodGet, "/")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a token with a moved deadline = %d, want 403\n%s", rec.Code, rec.Body.String())
	}
}

// Flipping one character of the MAC must be refused too, and the flip has
// to CHANGE the character rather than set it to a constant: writing "0"
// over a hex digit is a no-op one time in sixteen, which is how a GCS
// signed-URL test became a flake that passed locally every time.
func TestATamperedSessionMACIsRefused(t *testing.T) {
	s := newTestServer(t)
	live := s.sessionTokenFor(probeRoleARN, "sess", time.Now().Add(time.Hour))
	i := strings.LastIndex(live, ".")
	if i < 0 || i+1 >= len(live) {
		t.Fatalf("no mac in %q", live)
	}
	c := byte('a')
	if live[i+1] == 'a' {
		c = 'b'
	}
	forged := live[:i+1] + string(c) + live[i+2:]
	if forged == live {
		t.Fatal("the forged token equals the real one")
	}

	rec := asSession(t, s, sessionKeyFor(probeRoleARN), forged, "s3", http.MethodGet, "/")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a token with a tampered mac = %d, want 403\n%s", rec.Code, rec.Body.String())
	}
}

// Absent is NOT expired, for the same reason it is not on the Azure side.
// A token carrying no deadline -- the `nimbus/<32 hex>` form everything
// minted before 2026-12-15, and the form a Lambda still gets -- has no
// deadline to be past, and refusing it would break credentials that worked
// yesterday.
func TestASessionTokenWithNoDeadlineIsUnchanged(t *testing.T) {
	s := newTestServer(t)
	legacy := sessionTokenPrefix + stableID(probeRoleARN+"/sess", 32)
	rec := asSession(t, s, sessionKeyFor(probeRoleARN), legacy, "s3", http.MethodGet, "/")
	if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "ExpiredTokenException") {
		t.Fatalf("a deadline-less session token was refused as expired: %s", rec.Body.String())
	}
	// And a request with no session token at all, which is every example
	// here: `access_key = "rolename"` carries none.
	rec = asSession(t, s, sessionKeyFor(probeRoleARN), "", "s3", http.MethodGet, "/")
	if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "ExpiredTokenException") {
		t.Fatalf("a request with no session token was refused as expired: %s", rec.Body.String())
	}
}

// The ACCESS KEY is untouched, and that is the whole reason the deadline
// went into the session token instead.
//
// `callerForKey` maps a key back to its role by deriving each role's key
// and comparing, `--profile rolename` works because a key that is a role's
// NAME resolves to it, and both survive a restart because neither is
// stored. Putting a deadline in the key would have cost all three and
// needed a registry to reattach. Real AWS puts the expiry in the session
// token, which is opaque, so this is also the faithful place for it.
func TestTheAccessKeyStaysAPureFunctionOfTheRoleARN(t *testing.T) {
	if got := sessionKeyFor(probeRoleARN); got != sessionKeyFor(probeRoleARN) {
		t.Fatal("the access key is not stable")
	}
	// The value measured from the live server on 2026-12-15, before any
	// of this existed. Pinned so that a change to the key's derivation
	// cannot slip through as a change to its expiry.
	const measured = "ASIA7C755B528F26B4B6"
	if got := sessionKeyFor(probeRoleARN); got != measured {
		t.Errorf("sessionKeyFor(%s) = %q, want the measured %q", probeRoleARN, got, measured)
	}
}

// AssumeRole's `Expiration` and the deadline inside the session token are
// ONE deadline, and `DurationSeconds` decides it. Two values for one
// instant is how a client comes to believe a credential is good for longer
// than the server will honour it.
func TestAssumeRoleAgreesWithItsOwnSessionToken(t *testing.T) {
	s := newTestServer(t)
	form := url.Values{
		"Action": {"AssumeRole"}, "Version": {stsVersion},
		"RoleArn": {probeRoleARN}, "RoleSessionName": {"sess"},
		"DurationSeconds": {"900"},
	}
	code, body := query(t, s, "sts", form.Encode())
	if code != 200 {
		t.Fatalf("AssumeRole = %d: %s", code, body)
	}

	expiration := between(string(body), "<Expiration>", "</Expiration>")
	token := between(string(body), "<SessionToken>", "</SessionToken>")
	if expiration == "" || token == "" {
		t.Fatalf("AssumeRole answered no Expiration or no SessionToken:\n%s", body)
	}
	want, err := time.Parse(time.RFC3339, expiration)
	if err != nil {
		t.Fatalf("Expiration %q is not RFC3339: %v", expiration, err)
	}

	got, ok := deadlineOf(token)
	if !ok {
		t.Fatalf("the session token %q carries no deadline", token)
	}
	if !got.Equal(want.Truncate(time.Second)) {
		t.Errorf("the token's deadline is %s and Expiration says %s; they are one instant",
			got.UTC().Format(time.RFC3339), want.UTC().Format(time.RFC3339))
	}
	// And it really is about fifteen minutes out, so a test that compared
	// two wrong values to each other would still fail.
	if d := time.Until(got); d < 14*time.Minute || d > 16*time.Minute {
		t.Errorf("DurationSeconds=900 gave a deadline %v away", d)
	}
}

// A Lambda's execution-role credentials carry NO deadline, deliberately,
// and this pins the divergence so nobody closes it by accident.
//
// They are written into the container's environment at `docker run`, and
// Docker cannot change a running container's environment -- a fact this
// project already paid for with GCE boot scripts. Real Lambda refreshes
// them in place; Nimbus cannot. So a deadline here would stop a function
// that merely stayed up, with no way at all to recover, which is a worse
// answer than the credential outliving its stated life. docs/ROADMAP.md
// records it under Known limits.
func TestALambdasCredentialsCarryNoDeadline(t *testing.T) {
	s := newTestServer(t)
	env := s.executionRoleCredentials(&lambdaFunction{
		FunctionName: "writer",
		FunctionArn:  "arn:aws:lambda:us-east-1:000000000000:function:writer",
		Role:         probeRoleARN,
	})
	token := env["AWS_SESSION_TOKEN"]
	if token == "" {
		t.Fatal("a Lambda gets no session token at all")
	}
	if _, ok := deadlineOf(token); ok {
		t.Errorf("a Lambda's session token carries a deadline (%q), which its container can never refresh past", token)
	}
}
