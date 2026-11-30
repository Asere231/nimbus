package gcp

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// OAuth: a service-account key, and the token it exchanges for.
//
// Every shape here was captured from gcloud 592.0.0 and the google
// provider 6.x against a recording listener, before any of this existed
// -- see docs/prompts/m26-gcp-oauth.md. The two clients do NOT agree
// about the assertion's `aud`, which is the single most important fact in
// this file.

const jwtBearer = "urn:ietf:params:oauth:grant-type:jwt-bearer"

// keyFile is the JSON document `privateKeyData` decodes to: the thing a
// client is actually given, and whose `token_uri` is what makes any of
// this reachable.
type keyFile struct {
	Type         string `json:"type"`
	ProjectID    string `json:"project_id"`
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
	ClientEmail  string `json:"client_email"`
	ClientID     string `json:"client_id"`
	AuthURI      string `json:"auth_uri"`
	TokenURI     string `json:"token_uri"`
}

// makeKey creates a service account and a key for it, and returns the
// decoded key file.
func makeKey(t *testing.T, s *Server, accountID string) keyFile {
	t.Helper()
	must(t, s, http.MethodPost, "/v1/projects/nimbus-local/serviceAccounts",
		`{"accountId":"`+accountID+`","serviceAccount":{"displayName":"`+accountID+`"}}`)
	email := s.serviceAccountEmail(accountID)
	doc := must(t, s, http.MethodPost,
		"/v1/projects/nimbus-local/serviceAccounts/"+email+"/keys", `{}`)

	data, _ := doc["privateKeyData"].(string)
	if data == "" {
		t.Fatalf("the key carries no privateKeyData: %v", doc)
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatalf("privateKeyData is not base64: %v", err)
	}
	var kf keyFile
	if err := json.Unmarshal(raw, &kf); err != nil {
		t.Fatalf("privateKeyData is not a JSON key file: %v\n%s", err, raw)
	}
	return kf
}

// signAssertion mints what a real client sends: an RS256 JWT whose `kid`
// is the key file's private_key_id.
func signAssertion(t *testing.T, kf keyFile, claims map[string]any) string {
	t.Helper()
	block, _ := pem.Decode([]byte(kf.PrivateKey))
	if block == nil {
		t.Fatal("the key file's private_key is not PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("parsing the key file's private_key: %v", err)
	}
	return signWith(t, parsed.(*rsa.PrivateKey), kf.PrivateKeyID, "RS256", claims)
}

func signWith(t *testing.T, key *rsa.PrivateKey, kid, alg string, claims map[string]any) string {
	t.Helper()
	b64 := func(v any) string {
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(body)
	}
	si := b64(map[string]any{"alg": alg, "typ": "JWT", "kid": kid}) + "." + b64(claims)
	sum := sha256.Sum256([]byte(si))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return si + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// tokenRequest posts the form a real client posts. Deliberately NOT
// through `call`: this endpoint takes a form rather than JSON and carries
// no credential of its own -- a client fetching a token has no token yet.
func tokenRequest(t *testing.T, s *Server, form url.Values) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, TokenPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var doc map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &doc)
	return rec.Code, doc
}

func accessTokenFor(t *testing.T, s *Server, kf keyFile, aud string) (int, map[string]any) {
	t.Helper()
	return tokenRequest(t, s, url.Values{
		"grant_type": {jwtBearer},
		"assertion": {signAssertion(t, kf, map[string]any{
			"iss":   kf.ClientEmail,
			"aud":   aud,
			"scope": "https://www.googleapis.com/auth/cloud-platform",
			"iat":   time.Now().Unix(),
			"exp":   time.Now().Add(time.Hour).Unix(),
		})},
	})
}

func TestAServiceAccountKeyRoundTrips(t *testing.T) {
	s := newTestServer(t)
	kf := makeKey(t, s, "app")
	email := s.serviceAccountEmail("app")

	if kf.Type != "service_account" {
		t.Errorf("type = %q, want service_account", kf.Type)
	}
	if kf.ClientEmail != email {
		t.Errorf("client_email = %q, want %q", kf.ClientEmail, email)
	}
	// The whole mechanism: the credential names the endpoint. There is no
	// *_custom_endpoint for OAuth and none is needed -- google-auth
	// REQUIRES token_uri from the key file and posts the JWT-bearer flow
	// there.
	if !strings.HasSuffix(kf.TokenURI, TokenPath) {
		t.Errorf("token_uri = %q, want it to end in %q -- without this no client can reach Nimbus's token endpoint",
			kf.TokenURI, TokenPath)
	}
	if !strings.Contains(kf.PrivateKey, "PRIVATE KEY") {
		t.Errorf("private_key does not look like PEM: %q", truncateForTest(kf.PrivateKey))
	}

	// Listing a key must NOT carry private material: real GCP returns it
	// once, at create, and never again.
	list := must(t, s, http.MethodGet,
		"/v1/projects/nimbus-local/serviceAccounts/"+email+"/keys", "")
	keys, _ := list["keys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("listed %d keys, want 1: %v", len(keys), list)
	}
	entry, _ := keys[0].(map[string]any)
	if _, bad := entry["privateKeyData"]; bad {
		t.Error("a listed key carries privateKeyData; it is returned once, at create, and never again")
	}
	// Nor the public half: real GCP's listing is metadata only, and a GET
	// is what answers with key material. Asserted because the comment on
	// keyDocument claims it -- an injection that added publicKeyData here
	// went unnoticed while this test checked only the private field.
	if _, bad := entry["publicKeyData"]; bad {
		t.Error("a listed key carries publicKeyData; a listing is metadata and a GET is what returns material")
	}
	name, _ := entry["name"].(string)
	if !strings.HasSuffix(name, "/keys/"+kf.PrivateKeyID) {
		t.Errorf("the listed key is %q; its id should be the key file's private_key_id %q",
			name, kf.PrivateKeyID)
	}

	// A GET answers with the PUBLIC half, which is what verification needs
	// and all Nimbus keeps.
	got := must(t, s, http.MethodGet,
		"/v1/projects/nimbus-local/serviceAccounts/"+email+"/keys/"+kf.PrivateKeyID, "")
	if got["publicKeyData"] == nil {
		t.Errorf("a key read back carries no publicKeyData: %v", got)
	}

	if rec, _ := call(t, s, http.MethodDelete,
		"/v1/projects/nimbus-local/serviceAccounts/"+email+"/keys/"+kf.PrivateKeyID, ""); rec.Code != 200 {
		t.Errorf("delete: %d", rec.Code)
	}
	// And a key that is gone cannot mint a token any more.
	if code, doc := accessTokenFor(t, s, kf, kf.TokenURI); code == 200 {
		t.Errorf("a deleted key still minted a token: %v", doc)
	}
}

// The measured disagreement, and the reason `aud` must not be validated.
//
//	gcloud 592.0.0        aud = https://oauth2.googleapis.com/token  (the REAL Google URL)
//	google provider 6.x   aud = the token_uri it was given
//
// Checking the field against Nimbus's own URL rejects gcloud; checking it
// against Google's rejects Terraform. So neither is checked, and both are
// pinned here so nobody "fixes" it.
func TestBothClientsAudiencesAreAccepted(t *testing.T) {
	s := newTestServer(t)
	kf := makeKey(t, s, "app")

	for _, aud := range []string{
		"https://oauth2.googleapis.com/token", // what gcloud hard-codes
		kf.TokenURI,                           // what the provider uses
	} {
		code, doc := accessTokenFor(t, s, kf, aud)
		if code != 200 {
			t.Fatalf("aud %q was refused with %d: %v", aud, code, doc)
		}
		if doc["access_token"] == nil {
			t.Errorf("aud %q: no access_token: %v", aud, doc)
		}
		if doc["token_type"] != "Bearer" {
			t.Errorf("aud %q: token_type = %v, want Bearer", aud, doc["token_type"])
		}
	}
}

// An access token has to BE a credential: the whole point is that the
// next call carries it and is attributed to the service account.
func TestAMintedTokenIdentifiesItsServiceAccount(t *testing.T) {
	s := newTestServer(t)
	kf := makeKey(t, s, "app")
	code, doc := accessTokenFor(t, s, kf, kf.TokenURI)
	if code != 200 {
		t.Fatalf("token: %d %v", code, doc)
	}
	token, _ := doc["access_token"].(string)
	if !strings.HasPrefix(token, "ya29.") {
		t.Errorf("access_token = %q; real Google tokens start ya29. and a client may log it", token)
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/projects/nimbus-local/serviceAccounts", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if got := s.resolvePrincipal(req).ID; got != "serviceAccount:"+kf.ClientEmail {
		t.Errorf("the minted token resolves to %q, want serviceAccount:%s", got, kf.ClientEmail)
	}
}

// gcloud asks for an ID token while validating a credential at
// activation: the assertion carries `target_audience` instead of `scope`,
// and the answer belongs in `id_token`.
func TestATargetAudienceRequestReturnsAnIDToken(t *testing.T) {
	s := newTestServer(t)
	kf := makeKey(t, s, "app")
	code, doc := tokenRequest(t, s, url.Values{
		"grant_type": {jwtBearer},
		"assertion": {signAssertion(t, kf, map[string]any{
			"iss":             kf.ClientEmail,
			"aud":             "https://oauth2.googleapis.com/token",
			"target_audience": "32555940559.apps.googleusercontent.com",
			"iat":             time.Now().Unix(),
			"exp":             time.Now().Add(time.Hour).Unix(),
		})},
	})
	if code != 200 {
		t.Fatalf("target_audience request: %d %v", code, doc)
	}
	if doc["id_token"] == nil {
		t.Errorf("a target_audience request answered no id_token: %v", doc)
	}
}

// Every way an assertion can be wrong, each refused for its own reason --
// and all of them with OAuth's error shape, because that is what a client
// is written to read.
func TestAForgedOrStaleAssertionIsRefused(t *testing.T) {
	s := newTestServer(t)
	kf := makeKey(t, s, "app")

	// Somebody else's key, with a kid Nimbus knows: the signature is the
	// only thing that can refuse this, which is the point of the
	// milestone.
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	good := map[string]any{
		"iss": kf.ClientEmail, "aud": kf.TokenURI,
		"scope": "https://www.googleapis.com/auth/cloud-platform",
		"iat":   time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	}
	expired := map[string]any{
		"iss": kf.ClientEmail, "aud": kf.TokenURI, "scope": "x",
		"iat": time.Now().Add(-2 * time.Hour).Unix(),
		"exp": time.Now().Add(-time.Hour).Unix(),
	}

	cases := []struct {
		name, assertion, wantIn string
	}{
		{"not a jwt", "nonsense", "three parts"},
		{"signed by another key", signWith(t, other, kf.PrivateKeyID, "RS256", good), "signature"},
		{"alg none", signWith(t, keyOf(t, kf), kf.PrivateKeyID, "none", good), "RS256"},
		{"an unknown kid", signWith(t, keyOf(t, kf), "deadbeef", "RS256", good), "key"},
		{"expired", signAssertion(t, kf, expired), "expired"},
		{"no iss", signAssertion(t, kf, map[string]any{
			"aud": kf.TokenURI, "scope": "x",
			"exp": time.Now().Add(time.Hour).Unix()}), "iss"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, doc := tokenRequest(t, s, url.Values{
				"grant_type": {jwtBearer}, "assertion": {c.assertion}})
			if code == 200 {
				t.Fatalf("the assertion was accepted: %v", doc)
			}
			if code != 400 {
				t.Errorf("status %d, want 400 -- OAuth's error status", code)
			}
			// OAuth's own shape: a client reads `error`, and a human reads
			// `error_description`.
			if doc["error"] != "invalid_grant" {
				t.Errorf("error = %v, want invalid_grant: %v", doc["error"], doc)
			}
			desc, _ := doc["error_description"].(string)
			if !strings.Contains(strings.ToLower(desc), strings.ToLower(c.wantIn)) {
				t.Errorf("error_description does not mention %q: %q", c.wantIn, desc)
			}
		})
	}

	// An unsupported grant type has its OWN code, which is not invalid_grant.
	code, doc := tokenRequest(t, s, url.Values{
		"grant_type": {"authorization_code"}, "code": {"x"}})
	if code != 400 || doc["error"] != "unsupported_grant_type" {
		t.Errorf("an unsupported grant answered %d %v, want 400 unsupported_grant_type", code, doc)
	}
}

// The token endpoint needs no credential, and could not: a client fetching
// a token has none yet. The same exemption the GKE token-review webhook
// has, and it has to hold with --enforce-iam on.
func TestTheTokenEndpointNeedsNoCredential(t *testing.T) {
	s := newTestServer(t)
	kf := makeKey(t, s, "app")
	s.cfg.EnforceIAM = true

	code, doc := accessTokenFor(t, s, kf, kf.TokenURI)
	if code != 200 {
		t.Fatalf("with --enforce-iam the token endpoint refused a valid assertion: %d %v", code, doc)
	}
}

// Nimbus keeps only the PUBLIC half, so no response and nothing persisted
// can leak private material after the one create that returns it. Walks
// every response at any depth, because a check that read one field would
// pass while another path leaked -- the Key Vault lesson from M23.
func TestNoPrivateKeyMaterialIsReadBack(t *testing.T) {
	s := newTestServer(t)
	kf := makeKey(t, s, "app")
	email := s.serviceAccountEmail("app")

	for _, path := range []string{
		"/v1/projects/nimbus-local/serviceAccounts/" + email + "/keys",
		"/v1/projects/nimbus-local/serviceAccounts/" + email + "/keys/" + kf.PrivateKeyID,
		"/v1/projects/nimbus-local/serviceAccounts/" + email,
	} {
		rec, _ := call(t, s, http.MethodGet, path, "")
		if strings.Contains(rec.Body.String(), "PRIVATE KEY") {
			t.Errorf("%s leaks private key material:\n%s", path, rec.Body)
		}
	}
	// And not in what is persisted either.
	res, err := s.store.Get(s.saResourceID(email))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.Body), "PRIVATE KEY") {
		t.Error("the stored service account holds private key material")
	}
}

func keyOf(t *testing.T, kf keyFile) *rsa.PrivateKey {
	t.Helper()
	block, _ := pem.Decode([]byte(kf.PrivateKey))
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.(*rsa.PrivateKey)
}

func truncateForTest(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}

// `token_uri` is an INSTRUCTION TO GO SOMEWHERE, not an identity, so it is
// built from the host the create request arrived on -- the rule links.go
// states for an object's mediaLink, measured there from inside a container
// where "localhost" is the container. A key minted through one address and
// handed a client on another would send it nowhere.
func TestAKeyFilePointsAtTheHostItWasCreatedThrough(t *testing.T) {
	s := newTestServer(t)
	must(t, s, http.MethodPost, "/v1/projects/nimbus-local/serviceAccounts",
		`{"accountId":"app","serviceAccount":{}}`)
	email := s.serviceAccountEmail("app")

	for _, host := range []string{"localhost:4703", "host.docker.internal:4703"} {
		req := httptest.NewRequest(http.MethodPost,
			"/v1/projects/nimbus-local/serviceAccounts/"+email+"/keys", strings.NewReader(`{}`))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer nimbus")
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s: create key: %d %s", host, rec.Code, rec.Body)
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(doc["privateKeyData"].(string))
		if err != nil {
			t.Fatal(err)
		}
		var kf keyFile
		if err := json.Unmarshal(raw, &kf); err != nil {
			t.Fatal(err)
		}
		if want := "http://" + host + TokenPath; kf.TokenURI != want {
			t.Errorf("a key created through %s carries token_uri %q, want %q",
				host, kf.TokenURI, want)
		}
	}
}

// A key belongs to ONE service account. The `kid` is looked up on the
// account the assertion's `iss` names, so a key id from one account
// cannot sign for another -- otherwise anybody holding any valid key
// could speak for every service account in the project.
func TestAKeyCannotSignForAnotherServiceAccount(t *testing.T) {
	s := newTestServer(t)
	mine := makeKey(t, s, "app")
	must(t, s, http.MethodPost, "/v1/projects/nimbus-local/serviceAccounts",
		`{"accountId":"admin","serviceAccount":{}}`)
	victim := s.serviceAccountEmail("admin")

	// My key, my kid, signed by me -- claiming to be somebody else.
	code, doc := tokenRequest(t, s, url.Values{
		"grant_type": {jwtBearerGrant},
		"assertion": {signAssertion(t, mine, map[string]any{
			"iss":   victim,
			"aud":   mine.TokenURI,
			"scope": "https://www.googleapis.com/auth/cloud-platform",
			"iat":   time.Now().Unix(),
			"exp":   time.Now().Add(time.Hour).Unix(),
		})},
	})
	if code == 200 {
		t.Fatalf("a key of %s minted a token for %s: %v", mine.ClientEmail, victim, doc)
	}
	if doc["error"] != "invalid_grant" {
		t.Errorf("error = %v, want invalid_grant: %v", doc["error"], doc)
	}
}

// An access token that is not one Nimbus minted must not become the
// UNRESTRICTED default identity. Before this, any token that was not
// member-shaped fell through to it -- so presenting a made-up `ya29.`
// token was more powerful than presenting nothing, which is the GCP twin
// of the AWS unsigned-request bug and the Azure malformed-SAS bug.
func TestAnUnrecognisedAccessTokenIsNotUnrestricted(t *testing.T) {
	s := newTestServer(t)
	for _, token := range []string{
		"ya29.completely-made-up",
		"ya29.", // the prefix alone
	} {
		req := httptest.NewRequest(http.MethodGet, "/v1/projects/nimbus-local/serviceAccounts", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		p := s.resolvePrincipal(req)
		if p.Unrestricted {
			t.Errorf("the unrecognised token %q resolved to an UNRESTRICTED principal (%s)",
				token, p.ID)
		}
	}
	// A member-shaped token is untouched, which is what keeps every
	// existing example and CI job working.
	req := httptest.NewRequest(http.MethodGet, "/v1/projects/nimbus-local/serviceAccounts", nil)
	req.Header.Set("Authorization", "Bearer nimbus")
	if !s.resolvePrincipal(req).Unrestricted {
		t.Error(`the token "nimbus" stopped being the unrestricted default; every example uses it`)
	}
}

// An EXPIRED token is not a credential. The registry reports it absent
// rather than reporting its member, so it cannot keep working past its
// hour -- the same rule a presigned URL's deadline follows on AWS.
func TestAnExpiredTokenStopsWorking(t *testing.T) {
	s := newTestServer(t)
	// Put a LIVE token in and then backdate it, rather than inserting one
	// already expired: `put` prunes expired entries as it writes, so an
	// already-stale token never reaches the map and `get` is never asked
	// the question. The first version of this test did exactly that and
	// passed with `get`'s expiry check deleted.
	member := "serviceAccount:app@nimbus-local.iam.gserviceaccount.com"
	s.tokens.put("ya29.stale", mintedToken{Member: member, Expires: time.Now().Add(time.Hour)})
	if _, ok := s.memberForToken("ya29.stale"); !ok {
		t.Fatal("a live token did not resolve, so this test cannot say anything about expiry")
	}
	s.tokens.mu.Lock()
	v := s.tokens.m["ya29.stale"]
	v.Expires = time.Now().Add(-time.Minute)
	s.tokens.m["ya29.stale"] = v
	s.tokens.mu.Unlock()

	if _, ok := s.memberForToken("ya29.stale"); ok {
		t.Error("an expired token still resolved to its service account")
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/projects/nimbus-local/serviceAccounts", nil)
	req.Header.Set("Authorization", "Bearer ya29.stale")
	if p := s.resolvePrincipal(req); p.Unrestricted {
		t.Errorf("an expired token resolved to an unrestricted principal (%s)", p.ID)
	}
}
