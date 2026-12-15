package azure

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// An expired access token stops working.
//
// Until 2026-12-15 nothing here read `exp`. Measured against the live
// server before the fix: a token whose `exp` claim was 1481982717 --
// December 2016 -- was accepted, and with Owner assigned to its oid it
// authorized an ARM read exactly as a fresh one did. The claim was
// issued, echoed and ignored.

// jwtAt builds a token for `oid` whose validity window is offset from now.
// Separate from asPrincipal's helper deliberately: that one issues a token
// with NO exp at all, which every enforcement test in this package relies
// on, and an absent expiry must stay absent rather than being filled in
// here. See the "absent is not expired" test below.
// Owner, from the built-in catalogue: the broadest grant there is, so a
// refusal under it cannot be a permissions problem.
const roleOwner = "8e3af657-a8ff-443c-a75c-2fe8c4bcb635"

func jwtAt(oid string, iat, exp time.Time) string {
	claims := map[string]any{
		"oid": oid, "sub": oid, "tid": DefaultTenantID,
		"iat": iat.Unix(), "nbf": iat.Unix(), "exp": exp.Unix(),
	}
	return fakeJWT(claims)
}

// withToken sends an ARM request carrying a bearer token verbatim.
func withToken(t *testing.T, srv *httptest.Server, token, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, srv.URL+path+"?api-version=2023-09-01", rdr)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return res.StatusCode, out
}

func TestAnExpiredAccessTokenIsRefused(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")

	// The scene: a resource group the default identity makes, and Owner
	// on the principal under test, so that nothing but the expiry can be
	// the reason for a refusal.
	if code, body := do(t, srv, http.MethodPut, rgPath("rg"),
		map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("creating the resource group: %d %v", code, body)
	}
	assign(t, srv, "/subscriptions/"+DefaultSubscriptionID, roleOwner, appPrincipal)

	now := time.Now()
	expiredAt := now.Add(-time.Hour)
	token := jwtAt(appPrincipal, now.Add(-2*time.Hour), expiredAt)

	code, out := withToken(t, srv, token, http.MethodGet, rgPath("rg"), nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("an expired token = %d, want 401\n%v", code, out)
	}
	if got := errorCode(out); got != "ExpiredAuthenticationToken" {
		t.Errorf("refusal code = %q, want ExpiredAuthenticationToken", got)
	}
	// WHEN it expired, in the message. "401" on its own sends people to
	// look at their permissions, which is the one thing that is fine --
	// the same reason the SAS refusal quotes its own `se`.
	if msg := errorMessage(out); !strings.Contains(msg, expiredAt.UTC().Format(time.RFC3339)) {
		t.Errorf("refusal does not say when it expired: %q", msg)
	}
}

// The control the refusal means nothing without: the identical request
// with a live token is allowed.
func TestAFreshAccessTokenIsAccepted(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	if code, body := do(t, srv, http.MethodPut, rgPath("rg"),
		map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("creating the resource group: %d %v", code, body)
	}
	assign(t, srv, "/subscriptions/"+DefaultSubscriptionID, roleOwner, appPrincipal)

	now := time.Now()
	token := jwtAt(appPrincipal, now, now.Add(time.Hour))
	if code, out := withToken(t, srv, token, http.MethodGet, rgPath("rg"), nil); code != http.StatusOK {
		t.Fatalf("a fresh token was refused: %d %v", code, out)
	}
}

// AUTHENTICATION, not authorization: an expired credential is not a caller
// whose permissions are in question, it is a credential that has stopped
// being one. So the refusal does not wait for --enforce-iam, exactly as a
// storage SAS's expiry and a presigned URL's do not.
func TestAnExpiredAccessTokenIsRefusedWithEnforcementOff(t *testing.T) {
	srv, _ := newTestServer(t)

	now := time.Now()
	token := jwtAt(appPrincipal, now.Add(-2*time.Hour), now.Add(-time.Hour))

	code, out := withToken(t, srv, token, http.MethodPut, rgPath("rg"),
		map[string]any{"location": "eastus"})
	if code != http.StatusUnauthorized {
		t.Fatalf("an expired token with the flag off = %d, want 401\n%v", code, out)
	}
	if got := errorCode(out); got != "ExpiredAuthenticationToken" {
		t.Errorf("refusal code = %q, want ExpiredAuthenticationToken", got)
	}
}

// A token whose window has not opened yet. Real Entra reports both halves
// under one code (AADSTS500133, "Assertion isn't within its valid time
// range"); ARM's own shape is unmeasured, so Nimbus names the two apart,
// because the message is the whole of the diagnosis.
func TestATokenThatIsNotYetValidIsRefused(t *testing.T) {
	srv, _ := newTestServer(t)

	now := time.Now()
	token := jwtAt(appPrincipal, now.Add(time.Hour), now.Add(2*time.Hour))

	code, out := withToken(t, srv, token, http.MethodPut, rgPath("rg"),
		map[string]any{"location": "eastus"})
	if code != http.StatusUnauthorized {
		t.Fatalf("a not-yet-valid token = %d, want 401\n%v", code, out)
	}
	if got := errorCode(out); got != "InvalidAuthenticationToken" {
		t.Errorf("refusal code = %q, want InvalidAuthenticationToken", got)
	}
	if msg := errorMessage(out); !strings.Contains(msg, "not valid before") {
		t.Errorf("refusal does not say the window has not opened: %q", msg)
	}
}

// The two boundaries, asserted DIRECTLY rather than over HTTP.
//
// `exp` is a unix SECOND and the handler reads `time.Now()`, which
// carries a sub-second remainder, so a request-level test of "expires
// this instant" measures rounding rather than the comparison -- the first
// version of this test did exactly that and failed for that reason. With
// `now` chosen, the rule is exact: `exp` is the last instant the token is
// good for and `nbf` the first, which is the `now.After(exp)` /
// `now.Before(nbf)` pair the SAS path uses, so the two cannot disagree
// about a credential sitting on its own edge.
func TestTheValidityWindowIsInclusiveAtBothEnds(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	tok := func(nbf, exp time.Time) string {
		return fakeJWT(map[string]any{
			"oid": appPrincipal, "nbf": nbf.Unix(), "exp": exp.Unix(),
		})
	}

	cases := []struct {
		name     string
		nbf, exp time.Time
		code     string // "" for accepted
	}{
		{"exp is now", now.Add(-time.Hour), now, ""},
		{"exp was a second ago", now.Add(-time.Hour), now.Add(-time.Second), "ExpiredAuthenticationToken"},
		{"nbf is now", now, now.Add(time.Hour), ""},
		{"nbf is a second away", now.Add(time.Second), now.Add(time.Hour), "InvalidAuthenticationToken"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ref := checkBearerWindow("Bearer "+tok(c.nbf, c.exp), now)
			switch {
			case c.code == "" && ref != nil:
				t.Fatalf("refused %s: %s", c.name, ref.Message)
			case c.code != "" && ref == nil:
				t.Fatalf("accepted %s, want %s", c.name, c.code)
			case c.code != "" && ref.Code != c.code:
				t.Fatalf("code = %q, want %q", ref.Code, c.code)
			}
		})
	}
}

// An expiry that is PAST wins over an nbf that has not opened, because a
// token that is both is nonsense and "it expired" is the half a person is
// far likelier to have caused.
func TestAnExpiredTokenIsReportedAsExpiredEvenIfItsWindowNeverOpened(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	token := fakeJWT(map[string]any{
		"oid": appPrincipal,
		"nbf": now.Add(time.Hour).Unix(),
		"exp": now.Add(-time.Hour).Unix(),
	})
	ref := checkBearerWindow("Bearer "+token, now)
	if ref == nil {
		t.Fatal("a token outside its window at both ends was accepted")
	}
	if ref.Code != "ExpiredAuthenticationToken" {
		t.Errorf("code = %q, want ExpiredAuthenticationToken", ref.Code)
	}
}

// Absent is NOT expired. Every enforcement test in this package issues a
// token with no `exp` (see asPrincipal), `aks_access.go` reads one, and a
// configuration that predates this change carries none -- so a missing
// claim is a credential with no deadline, which is the same rule a Lambda's
// session token and a pre-2026-12-15 AWS one follow.
func TestATokenWithNoExpiryIsNotExpired(t *testing.T) {
	srv, _ := newTestServer(t)
	token := fakeJWT(map[string]any{"oid": appPrincipal, "tid": DefaultTenantID})
	if code, out := withToken(t, srv, token, http.MethodPut, rgPath("rg"),
		map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("a token with no exp was refused: %d %v", code, out)
	}
}

// An unreadable bearer is NOT refused as expired, and must not become
// anything new. It resolved to the default identity before this change --
// `objectIDFromToken` returns "" for anything it cannot decode -- and a
// request that was served yesterday is served today. The thing this change
// refuses is a credential that SAYS it has expired.
func TestAnUnreadableBearerIsUnchanged(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, token := range []string{"not-a-jwt", "a.b", "...", "x.!!!!.y"} {
		code, out := withToken(t, srv, token, http.MethodPut, rgPath("rg-"+strings.Map(keepAlnum, token)), nil)
		if code == http.StatusUnauthorized {
			t.Errorf("an unreadable bearer %q was refused 401: %v", token, out)
		}
	}
}

func keepAlnum(r rune) rune {
	if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
		return r
	}
	return -1
}

// The bootstrap must not be refused. A client whose cached token has gone
// stale asks for a new one, and some of them send the stale bearer along
// with that request -- so refusing the token endpoint for a stale bearer
// would make the one call that fixes the problem the one call that cannot
// be made. Same shape as the registry token realm and the AKS webhooks
// being routed ahead of authorization.
func TestTheIdentityEndpointsAreNotRefusedForAStaleBearer(t *testing.T) {
	srv, _ := newTestServer(t)
	now := time.Now()
	stale := jwtAt(appPrincipal, now.Add(-2*time.Hour), now.Add(-time.Hour))

	for _, path := range []string{
		"/" + DefaultTenantID + "/oauth2/v2.0/token",
		"/" + DefaultTenantID + "/.well-known/openid-configuration",
		"/" + DefaultTenantID + "/discovery/instance",
		"/metadata/endpoints",
	} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+stale)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		code := res.StatusCode
		res.Body.Close()
		if code == http.StatusUnauthorized {
			t.Errorf("%s was refused 401 for a stale bearer, which is the call that fixes it", path)
		}
	}
}

// A request with NO token at all is the default identity and stays
// unrestricted. Turning this on must cost nothing for a configuration
// that says nothing about identity.
func TestARequestWithNoTokenIsUnaffected(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	if code, out := do(t, srv, http.MethodPut, rgPath("rg"),
		map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("the default identity was refused: %d %v", code, out)
	}
}

// --- the Key Vault data plane ---------------------------------------------

// On Key Vault's data plane an expired token is CHALLENGED, not handed
// ARM's error document, and that difference is the point: every Key Vault
// SDK reads a challenge, fetches a token for the resource it names and
// retries, so a stale token self-heals there. ARM's
// `ExpiredAuthenticationToken` would stop a client that was one fetch away
// from working -- the same reasoning that already puts the challenge ahead
// of the 403 in keyvault/handler.go.
func TestAnExpiredTokenIsChallengedOnTheKeyVaultDataPlane(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := sub + "/resourceGroups/rg-kv"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	if code, body := do(t, srv, "PUT", rg+"/providers/Microsoft.KeyVault/vaults/kv-exp",
		map[string]any{"location": "eastus", "properties": map[string]any{
			"tenantId": DefaultTenantID,
			"sku":      map[string]any{"family": "A", "name": "standard"},
		}}); code >= 300 {
		t.Fatalf("creating the vault: %d %v", code, body)
	}

	u, _ := url.Parse(srv.URL)
	host := "kv-exp." + KeyVaultSuffix + ":" + u.Port()
	now := time.Now()

	send := func(token string) (int, http.Header) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/secrets/s?api-version=7.4", nil)
		req.Host = host
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET secret: %v", err)
		}
		defer res.Body.Close()
		_, _ = io.ReadAll(res.Body)
		return res.StatusCode, res.Header
	}

	// The reference: no token at all is challenged.
	noneCode, noneHdr := send("")
	if noneCode != http.StatusUnauthorized || noneHdr.Get("WWW-Authenticate") == "" {
		t.Fatalf("no token = %d, challenge %q; want 401 with a challenge",
			noneCode, noneHdr.Get("WWW-Authenticate"))
	}

	// An expired token answers IDENTICALLY, which is what real Key Vault
	// does and what makes the retry work.
	expCode, expHdr := send(jwtAt(appPrincipal, now.Add(-2*time.Hour), now.Add(-time.Hour)))
	if expCode != noneCode {
		t.Errorf("an expired token = %d, want the same %d a missing one gets", expCode, noneCode)
	}
	if expHdr.Get("WWW-Authenticate") != noneHdr.Get("WWW-Authenticate") {
		t.Errorf("expired-token challenge = %q, want %q",
			expHdr.Get("WWW-Authenticate"), noneHdr.Get("WWW-Authenticate"))
	}

	// And a live token gets PAST the challenge -- the control without
	// which "challenged" could just mean "nothing authenticates here".
	liveCode, _ := send(jwtAt(appPrincipal, now, now.Add(time.Hour)))
	if liveCode == http.StatusUnauthorized {
		t.Errorf("a live token was challenged too, so the challenge says nothing about expiry")
	}
}
