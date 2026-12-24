package gcp

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// What a token's SCOPE means, once enforcement is on.
//
// The scope was stored on the minted token and echoed back in the token
// response, and read by nothing that decides: `grep -rn '\.Scope'
// internal/gcp/*.go` returned two hits, both in oauth.go. So a token
// minted for `devstorage.read_only` could do anything its bindings
// allowed, which is the opposite of what a scope is for.
//
// The scopes and their descriptions come from Google's own list
// (developers.google.com/identity/protocols/oauth2/scopes, read
// 2026-12-08). That page gives no scope-to-permission mapping, so the
// mapping in scopes.go is derived from each scope's published description,
// which is quoted there beside it.

// mintedBearerWithScope is mintedBearer with a chosen scope, which is the
// thing under test. gcloud 592.0.0 sends SIX scopes in one
// space-separated string -- measured through a recording listener -- so
// the field is a set and not a single value.
func mintedBearerWithScope(t *testing.T, s *Server, accountID, scope string) (token, email string) {
	t.Helper()
	kf := makeKey(t, s, accountID)
	code, doc := tokenRequest(t, s, url.Values{
		"grant_type": {jwtBearer},
		"assertion": {signAssertion(t, kf, map[string]any{
			"iss":   kf.ClientEmail,
			"aud":   kf.TokenURI,
			"scope": scope,
			"iat":   time.Now().Unix(),
			"exp":   time.Now().Add(time.Hour).Unix(),
		})},
	})
	if code != 200 {
		t.Fatalf("minting a token scoped %q: %d %v", scope, code, doc)
	}
	tok, _ := doc["access_token"].(string)
	if tok == "" {
		t.Fatalf("no access_token: %v", doc)
	}
	return tok, kf.ClientEmail
}

// ownerOf binds roles/owner, so that IAM allows everything and the SCOPE
// is the only thing that can refuse. Without this the two mechanisms could
// not be told apart.
func ownerOf(t *testing.T, s *Server, email string) {
	t.Helper()
	setBinding(t, s, "roles/owner", "serviceAccount:"+email)
}

const (
	networksPath = "/compute/v1/projects/nimbus-local/global/networks"
	bucketsPath  = "/storage/v1/b"
)

// A storage-only scope cannot reach Compute, and a read-only one cannot
// write -- however much its bindings allow.
func TestAScopeNarrowsWhatAMintedTokenMayDo(t *testing.T) {
	s := newTestServer(t)
	token, email := mintedBearerWithScope(t, s,
		"app", "https://www.googleapis.com/auth/devstorage.read_only")
	ownerOf(t, s, email)
	s.cfg.EnforceIAM = true

	// Reading storage is what the scope says: "View your data in Google
	// Cloud Storage".
	if rec := asToken(t, s, token, http.MethodGet, bucketsPath, ""); rec.Code == 403 {
		t.Errorf("a devstorage.read_only token could not list buckets:\n%s", rec.Body)
	}
	// Writing storage is not.
	if rec := asToken(t, s, token, http.MethodPost,
		bucketsPath+"?project=nimbus-local", `{"name":"nope"}`); rec.Code != 403 {
		t.Errorf("a read-only scope created a bucket: %d\n%s", rec.Code, rec.Body)
	}
	// And Compute is a different service entirely, read or not.
	rec := asToken(t, s, token, http.MethodGet, networksPath, "")
	if rec.Code != 403 {
		t.Errorf("a storage scope reached Compute: %d\n%s", rec.Code, rec.Body)
	}
	// The refusal has to name the SCOPE, or somebody goes hunting through
	// IAM bindings for a permission the role plainly grants.
	if body := rec.Body.String(); !strings.Contains(body, "scope") {
		t.Errorf("the refusal does not mention the scope:\n%s", body)
	}
}

// cloud-platform is the scope everything asks for, and it permits
// everything: "See, edit, configure, and delete your Google Cloud data".
func TestCloudPlatformPermitsEverything(t *testing.T) {
	s := newTestServer(t)
	token, email := mintedBearerWithScope(t, s,
		"app", "https://www.googleapis.com/auth/cloud-platform")
	ownerOf(t, s, email)
	s.cfg.EnforceIAM = true

	if rec := asToken(t, s, token, http.MethodPost, networksPath,
		`{"name":"from-cloud-platform"}`); rec.Code == 403 {
		t.Errorf("cloud-platform was refused:\n%s", rec.Body)
	}
}

// Scopes are ADDITIVE: the question is whether ANY scope in the set
// permits the permission. gcloud sends `openid`, `userinfo.email`,
// `appengine.admin` and `sqlservice.login` beside the ones that matter
// here, so a rule of "every scope must be mapped" would refuse gcloud's
// own token.
func TestScopesAreAdditiveAndAnUnknownOneGrantsNothing(t *testing.T) {
	s := newTestServer(t)
	token, email := mintedBearerWithScope(t, s, "app",
		"openid https://www.googleapis.com/auth/userinfo.email "+
			"https://www.googleapis.com/auth/devstorage.read_only")
	ownerOf(t, s, email)
	s.cfg.EnforceIAM = true

	// The storage scope still carries the storage read.
	if rec := asToken(t, s, token, http.MethodGet, bucketsPath, ""); rec.Code == 403 {
		t.Errorf("an additive set lost its storage scope:\n%s", rec.Body)
	}
	// And the unknown ones add nothing -- Compute is still refused.
	if rec := asToken(t, s, token, http.MethodGet, networksPath, ""); rec.Code != 403 {
		t.Errorf("an unknown scope granted Compute: %d\n%s", rec.Code, rec.Body)
	}

	// A set of nothing but unknown scopes grants nothing at all.
	only, email2 := mintedBearerWithScope(t, s, "two", "https://example.com/auth/made-up")
	ownerOf(t, s, email2)
	if rec := asToken(t, s, only, http.MethodGet, bucketsPath, ""); rec.Code != 403 {
		t.Errorf("an entirely unknown scope set granted a read: %d\n%s", rec.Code, rec.Body)
	}
}

// An EMPTY scope set grants nothing, which is what a real GCE instance
// with no scopes can do.
func TestAnEmptyScopeGrantsNothing(t *testing.T) {
	s := newTestServer(t)
	token, email := mintedBearerWithScope(t, s, "app", "")
	ownerOf(t, s, email)
	s.cfg.EnforceIAM = true

	if rec := asToken(t, s, token, http.MethodGet, bucketsPath, ""); rec.Code != 403 {
		t.Errorf("a token with no scope read a bucket: %d\n%s", rec.Code, rec.Body)
	}
}

// A credential that is not a minted token has no scope, so nothing is
// narrowed. That is what keeps every example applying: they configure the
// provider with `access_token = "nimbus"`, a literal that resolves through
// the unrestricted default rather than the token registry.
func TestALiteralTokenIsNotNarrowedByAnyScope(t *testing.T) {
	s := newTestServer(t)
	s.cfg.EnforceIAM = true

	if rec := asToken(t, s, "nimbus", http.MethodPost, networksPath,
		`{"name":"from-literal"}`); rec.Code == 403 {
		t.Errorf("a literal access token was narrowed by a scope:\n%s", rec.Body)
	}
}

// With the flag off nothing is refused, scopes included.
func TestAScopeRefusesNothingWithEnforcementOff(t *testing.T) {
	s := newTestServer(t)
	token, email := mintedBearerWithScope(t, s, "app", "")
	ownerOf(t, s, email)

	if rec := asToken(t, s, token, http.MethodGet, bucketsPath, ""); rec.Code == 403 {
		t.Errorf("an empty scope was refused with enforcement off:\n%s", rec.Body)
	}
}

// The scope gcloud --impersonate-service-account asks for, and all it is for.
func TestTheIAMScopeIsForIAM(t *testing.T) {
	s := newEnforcingServer(t, "")
	token, email := mintedBearerWithScope(t, s, "low", scopePrefix+"iam")
	ownerOf(t, s, email)
	must(t, s, "POST", "/v1/projects/nimbus-local/serviceAccounts", `{"accountId":"top"}`)
	top := "/v1/projects/-/serviceAccounts/top@nimbus-local.iam.gserviceaccount.com"
	if code, body := gcpAs(t, s, "", "POST", top+":setIamPolicy", `{"policy":{"bindings":[{"role":"roles/iam.serviceAccountTokenCreator","members":["serviceAccount:`+email+`"]}]}}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := gcpAs(t, s, token, "POST", top+":generateAccessToken", `{"scope":["https://www.googleapis.com/auth/cloud-platform"]}`); code != 200 {
		t.Errorf("impersonating: %d %s", code, body)
	}
	if code, _ := gcpAs(t, s, token, "GET", "/v1/projects/nimbus-local/topics", ""); code != 403 {
		t.Errorf("Pub/Sub with it: %d", code)
	}
}
