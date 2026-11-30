package gcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// What a minted token MEANS, once enforcement is on.
//
// The credential decides who you are; the policy decides what you may do.
// Before Milestone 26 the first half did not exist on GCP -- the token WAS
// the member string, so "who you are" was whatever a configuration said.

// mintedBearer runs the real token exchange and returns the opaque token,
// so these tests exercise the same path a client does rather than poking
// the registry.
func mintedBearer(t *testing.T, s *Server, accountID string) (token, email string) {
	t.Helper()
	kf := makeKey(t, s, accountID)
	code, doc := accessTokenFor(t, s, kf, kf.TokenURI)
	if code != 200 {
		t.Fatalf("minting a token for %s: %d %v", accountID, code, doc)
	}
	tok, _ := doc["access_token"].(string)
	if tok == "" {
		t.Fatalf("no access_token: %v", doc)
	}
	return tok, kf.ClientEmail
}

// asToken replays a request carrying an opaque minted token, which is what
// a client holds after the exchange.
func asToken(t *testing.T, s *Server, token, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *strings.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	var req *http.Request
	if r != nil {
		req = httptest.NewRequest(method, path, r)
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

// The whole point of the milestone: a token obtained with a key is subject
// to the bindings of the service account that key belongs to.
func TestAMintedTokenIsGovernedByItsBindings(t *testing.T) {
	s := newTestServer(t)
	token, email := mintedBearer(t, s, "app")
	setBinding(t, s, "roles/compute.viewer", "serviceAccount:"+email)
	s.cfg.EnforceIAM = true

	// compute.viewer grants compute.*.get and compute.*.list.
	if rec := asToken(t, s, token, http.MethodGet,
		"/compute/v1/projects/nimbus-local/global/networks", ""); rec.Code != 200 {
		t.Errorf("a compute.viewer token could not LIST networks: %d %s", rec.Code, rec.Body)
	}
	// And nothing else. The refusal must name the permission, because that
	// is the one thing somebody has to go and grant.
	rec := asToken(t, s, token, http.MethodPost,
		"/compute/v1/projects/nimbus-local/global/networks", `{"name":"nope"}`)
	if rec.Code != 403 {
		t.Fatalf("a compute.viewer token CREATED a network: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "compute.networks.create") {
		t.Errorf("the refusal does not name the permission:\n%s", rec.Body)
	}
	// And it must name the service account rather than the token, which is
	// opaque and tells a reader nothing.
	if !strings.Contains(rec.Body.String(), email) {
		t.Errorf("the refusal does not name the service account:\n%s", rec.Body)
	}
}

// Two accounts, two keys, two tokens: each one is only ever the account it
// was minted for. A token that could speak for a different account would
// make bindings decorative.
func TestEachTokenIsOnlyItsOwnServiceAccount(t *testing.T) {
	s := newTestServer(t)
	readerToken, readerEmail := mintedBearer(t, s, "reader")
	writerToken, writerEmail := mintedBearer(t, s, "writer")
	setBinding(t, s, "roles/compute.networkAdmin", "serviceAccount:"+writerEmail)
	s.cfg.EnforceIAM = true

	path := "/compute/v1/projects/nimbus-local/global/networks"
	if rec := asToken(t, s, writerToken, http.MethodPost, path,
		`{"name":"from-writer","autoCreateSubnetworks":false}`); rec.Code != 200 {
		t.Errorf("the networkAdmin token could not create a network: %d %s", rec.Code, rec.Body)
	}
	rec := asToken(t, s, readerToken, http.MethodPost, path, `{"name":"from-reader"}`)
	if rec.Code != 403 {
		t.Errorf("the unbound token (%s) created a network: %d %s", readerEmail, rec.Code, rec.Body)
	}
}

// The permission a key operation needs is `iam.serviceAccountKeys.*`, not
// `iam.keys.*`. Derived from the last path segment alone it is the latter,
// which no role grants -- so a caller holding exactly the right role would
// have been refused, with nothing saying why. The fourth exception to
// GCP's otherwise derivable permission names.
func TestKeyOperationsUseGooglesOwnPermissionNames(t *testing.T) {
	email := "app@nimbus-local.iam.gserviceaccount.com"
	base := "/v1/projects/nimbus-local/serviceAccounts/" + email + "/keys"

	for _, c := range []struct{ method, path, want string }{
		{http.MethodPost, base, "iam.serviceAccountKeys.create"},
		{http.MethodGet, base, "iam.serviceAccountKeys.list"},
		{http.MethodGet, base + "/abc", "iam.serviceAccountKeys.get"},
		{http.MethodDelete, base + "/abc", "iam.serviceAccountKeys.delete"},
	} {
		req := httptest.NewRequest(c.method, c.path, nil)
		got, _ := permissionFor(req, pathParts(c.path))
		if got != c.want {
			t.Errorf("%s %s needs %q, want %q", c.method, c.path, got, c.want)
		}
	}
}

// A role that grants key administration must actually let somebody create
// a key -- the "a curated role must be able to do what its own description
// says" rule, which Key Vault Reader failed in Milestone 23.
func TestAKeyAdminCanCreateAKey(t *testing.T) {
	s := newTestServer(t)
	token, email := mintedBearer(t, s, "admin")
	setBinding(t, s, "roles/iam.serviceAccountKeyAdmin", "serviceAccount:"+email)
	s.cfg.EnforceIAM = true

	rec := asToken(t, s, token, http.MethodPost,
		"/v1/projects/nimbus-local/serviceAccounts/"+email+"/keys", `{}`)
	if rec.Code != 200 {
		t.Errorf("roles/iam.serviceAccountKeyAdmin could not create a key: %d %s", rec.Code, rec.Body)
	}
	// And it can SEE the accounts whose keys it manages, which the key
	// wildcard alone does not cover. Asserted because the catalogue entry
	// claims it: an injection removing those two permissions changed no
	// test until this existed, which is a claim with nothing behind it.
	if rec := asToken(t, s, token, http.MethodGet,
		"/v1/projects/nimbus-local/serviceAccounts", ""); rec.Code != 200 {
		t.Errorf("the key admin could not LIST service accounts: %d %s", rec.Code, rec.Body)
	}
	if rec := asToken(t, s, token, http.MethodGet,
		"/v1/projects/nimbus-local/serviceAccounts/"+email, ""); rec.Code != 200 {
		t.Errorf("the key admin could not GET its own service account: %d %s", rec.Code, rec.Body)
	}
	// It is a KEY admin, not an account admin: creating a service account
	// is a different grant, and real GCP keeps them apart because handing
	// out a credential and managing an identity are different powers.
	if rec := asToken(t, s, token, http.MethodPost,
		"/v1/projects/nimbus-local/serviceAccounts",
		`{"accountId":"sneaky","serviceAccount":{}}`); rec.Code != 403 {
		t.Errorf("the key admin created a service account: %d %s", rec.Code, rec.Body)
	}
}

// An unrecognised token can do NOTHING under enforcement, rather than
// everything. The resolution half is tested in oauth_test.go; this is the
// half that matters to a client -- that it is refused on the wire.
func TestAnUnrecognisedTokenIsRefusedOnTheWire(t *testing.T) {
	s := newTestServer(t)
	s.cfg.EnforceIAM = true
	rec := asToken(t, s, "ya29.made-up", http.MethodGet,
		"/compute/v1/projects/nimbus-local/global/networks", "")
	if rec.Code != 403 {
		t.Errorf("a made-up access token was served: %d %s", rec.Code, rec.Body)
	}
}

// The explainer and the enforcement must agree, which on this cloud they
// do by construction -- `nimbus can` asks the same evaluator. What is
// worth pinning is that a MINTED token's identity is a member string the
// explainer can be asked about at all: an opaque token nobody can name
// would make the inspector useless exactly where it is needed.
func TestAMintedTokenHasAnExplainableIdentity(t *testing.T) {
	s := newTestServer(t)
	token, email := mintedBearer(t, s, "app")

	req := httptest.NewRequest(http.MethodGet, "/compute/v1/projects/nimbus-local/global/networks", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	p := s.resolvePrincipal(req)
	if p.ID != "serviceAccount:"+email {
		t.Fatalf("the token resolves to %q, want serviceAccount:%s", p.ID, email)
	}
	// The same string a binding names, so an explanation about it is an
	// explanation about the token.
	if !isMember(p.ID) {
		t.Errorf("%q is not a policy member, so no binding can name it", p.ID)
	}
}
