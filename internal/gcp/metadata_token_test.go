package gcp

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// The metadata server's token endpoint: how code INSIDE Nimbus
// authenticates, with no key file at all.
//
// metadata.go has said since Milestone 11 that real GCE "mints access
// tokens at .../service-accounts/default/token" and that "Nimbus mints no
// tokens -- there is no OAuth here at all". This is that comment coming
// true.

// metadataServerFor gives an instance a service account and returns its
// metadata handler, which is what a container inside it talks to.
func metadataServerFor(t *testing.T, s *Server, email string) http.Handler {
	t.Helper()
	got := runInstance(t, s)
	link := str(got["selfLink"])
	if email != "" {
		// The shape the google provider sends for a `service_account`
		// block: an array, because an instance may in principle carry
		// several, and `default` is an alias for the first.
		if err := s.store.Update(link, func(body map[string]any) error {
			body["serviceAccounts"] = []any{map[string]any{
				"email": email,
				"scopes": []any{
					"https://www.googleapis.com/auth/cloud-platform",
					"https://www.googleapis.com/auth/devstorage.read_only",
				},
			}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return s.instanceMetadata(link)
}

func metaGet(t *testing.T, h http.Handler, path string) (int, string, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Metadata-Flavor", "Google")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String(), rec.Header()
}

const saPrefix = "/computeMetadata/v1/instance/service-accounts/"

func TestTheMetadataServerMintsATokenForTheInstancesServiceAccount(t *testing.T) {
	s, _ := instanceServer(t)
	email := "app@nimbus-local.iam.gserviceaccount.com"
	h := metadataServerFor(t, s, email)

	code, body, hdr := metaGet(t, h, saPrefix+"default/token")
	if code != 200 {
		t.Fatalf("token: %d %s", code, body)
	}
	// Real GCE sends this on every answer and some clients check it to
	// confirm they are on GCE at all.
	if hdr.Get("Metadata-Flavor") != "Google" {
		t.Errorf("Metadata-Flavor = %q", hdr.Get("Metadata-Flavor"))
	}
	if ct := hdr.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("the token answer is %q; it is a JSON document, unlike every other metadata value", ct)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		TokenType   string `json:"token_type"`
	}
	if err := json.Unmarshal([]byte(body), &tok); err != nil {
		t.Fatalf("the token answer is not JSON: %v\n%s", err, body)
	}
	if tok.TokenType != "Bearer" || tok.ExpiresIn <= 0 {
		t.Errorf("token_type = %q, expires_in = %d", tok.TokenType, tok.ExpiresIn)
	}

	// And it is a REAL credential: the next call carrying it is attributed
	// to the instance's service account. A token that looked right and
	// resolved to nothing would be the worst of both worlds.
	req := httptest.NewRequest(http.MethodGet, "/compute/v1/projects/nimbus-local/global/networks", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	if got := s.resolvePrincipal(req).ID; got != "serviceAccount:"+email {
		t.Errorf("the metadata token resolves to %q, want serviceAccount:%s", got, email)
	}

	// The account is reachable by email as well as by the `default` alias,
	// which is what real GCE does and what a client reading
	// `service-accounts/` and then following a name needs.
	code, byEmail, _ := metaGet(t, h, saPrefix+email+"/token")
	if code != 200 {
		t.Errorf("token by email: %d %s", code, byEmail)
	}
	// And ONLY by those two names. Real GCE 404s an account the instance
	// does not have; serving the instance's own token under any name
	// asked for is not an escalation -- the account is the same either
	// way -- but it answers a question nobody asked, and a caller that
	// mistyped an account would be told its token was fine.
	for _, wrong := range []string{
		"other@nimbus-local.iam.gserviceaccount.com/token",
		"notdefault/token",
	} {
		if code, body, _ := metaGet(t, h, saPrefix+wrong); code != 404 {
			t.Errorf("%s answered %d, want 404 -- the instance does not have that account: %s",
				wrong, code, body)
		}
	}
}

func TestTheMetadataServerAnswersTheAccountsOwnFields(t *testing.T) {
	s, _ := instanceServer(t)
	email := "app@nimbus-local.iam.gserviceaccount.com"
	h := metadataServerFor(t, s, email)

	if _, got, _ := metaGet(t, h, saPrefix+"default/email"); strings.TrimSpace(got) != email {
		t.Errorf("default/email = %q, want %q", got, email)
	}
	// Scopes are NEWLINE-separated plain text, not JSON: a client splits
	// on lines, and a JSON array would read as one long scope.
	_, scopes, _ := metaGet(t, h, saPrefix+"default/scopes")
	lines := strings.Fields(strings.TrimSpace(scopes))
	if len(lines) != 2 || lines[0] != "https://www.googleapis.com/auth/cloud-platform" {
		t.Errorf("default/scopes = %q, want two newline-separated scopes", scopes)
	}
	if _, aliases, _ := metaGet(t, h, saPrefix+"default/aliases"); strings.TrimSpace(aliases) != "default" {
		t.Errorf("default/aliases = %q, want default", aliases)
	}
	// The listing names both the alias and the email, each with a trailing
	// slash, because each is a directory.
	_, listing, _ := metaGet(t, h, saPrefix)
	for _, want := range []string{"default/", email + "/"} {
		if !strings.Contains(listing, want) {
			t.Errorf("the service-accounts listing is missing %q:\n%s", want, listing)
		}
	}
}

// An ID token, which is what a service-to-service caller presents. Signed
// for real, so something can check it against the JWKS.
func TestTheMetadataServerIssuesAnIdentityToken(t *testing.T) {
	s, _ := instanceServer(t)
	// An ID token is SIGNED, so this server needs the key. Set here
	// rather than on every GCP test server, because an RSA keygen per
	// test is a cost the other few hundred do not need to pay.
	key, err := core.EnsureSigningKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.signing = key
	email := "app@nimbus-local.iam.gserviceaccount.com"
	h := metadataServerFor(t, s, email)

	// The audience is REQUIRED: real GCE answers 400 without one, and
	// defaulting it would hand out a token for an audience nobody asked
	// for, which is the whole thing an audience exists to prevent.
	if code, body, _ := metaGet(t, h, saPrefix+"default/identity"); code != 400 {
		t.Errorf("identity with no audience answered %d, want 400: %s", code, body)
	}

	code, body, _ := metaGet(t, h, saPrefix+"default/identity?audience=https://example.test/svc")
	if code != 200 {
		t.Fatalf("identity: %d %s", code, body)
	}
	parts := strings.Split(strings.TrimSpace(body), ".")
	if len(parts) != 3 {
		t.Fatalf("an identity token is a JWT; this has %d parts: %q", len(parts), body)
	}
	var claims struct {
		Aud   string `json:"aud"`
		Email string `json:"email"`
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("the identity token's claims are not base64url: %v", err)
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatalf("the identity token's claims are not JSON: %v", err)
	}
	if claims.Aud != "https://example.test/svc" {
		t.Errorf("aud = %q, want the audience that was asked for", claims.Aud)
	}
	if claims.Email != email {
		t.Errorf("email = %q, want %q", claims.Email, email)
	}
}

// An instance with NO service account has no token to give, and says so.
// Real GCE 404s these paths, and inventing an account would hand out a
// credential the configuration never asked for.
func TestAnInstanceWithNoServiceAccountHasNoToken(t *testing.T) {
	s, _ := instanceServer(t)
	h := metadataServerFor(t, s, "")

	for _, path := range []string{
		saPrefix + "default/token",
		saPrefix + "default/email",
		saPrefix + "default/identity?audience=x",
	} {
		if code, body, _ := metaGet(t, h, path); code != 404 {
			t.Errorf("%s answered %d, want 404 -- an instance with no service account has none: %s",
				path, code, body)
		}
	}
}

// A token is minted only when one is ASKED for. A recursive dump walks
// every path, and minting there would issue tokens nobody uses -- and put
// a live credential into a blob a client logs.
func TestARecursiveDumpMintsNoToken(t *testing.T) {
	s, _ := instanceServer(t)
	h := metadataServerFor(t, s, "app@nimbus-local.iam.gserviceaccount.com")

	s.tokens.mu.Lock()
	before := len(s.tokens.m)
	s.tokens.mu.Unlock()

	_, body, _ := metaGet(t, h, "/computeMetadata/v1/?recursive=true")
	if strings.Contains(body, accessTokenPrefix) {
		t.Errorf("a recursive dump contains an access token:\n%s", body)
	}
	s.tokens.mu.Lock()
	after := len(s.tokens.m)
	s.tokens.mu.Unlock()
	if after != before {
		t.Errorf("a recursive dump minted %d token(s)", after-before)
	}
}
