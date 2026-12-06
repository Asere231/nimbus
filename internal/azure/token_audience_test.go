package azure

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// A `.default` scope's audience is the resource the scope names.
//
// Measured 2026-12-05 against a scratch server, posting to
// /{tenant}/oauth2/v2.0/token with client_credentials, as MSAL does:
//
//	6dae42f8-4368-4678-94ff-3960e28e3630/.default -> 6dae42f8-.../
//	https://management.core.windows.net//.default -> https://management.core.windows.net//
//	https://vault.azure.net/.default              -> https://vault.azure.net/
//	resource=6dae42f8-... (v1 form)               -> 6dae42f8-...
//
// The endpoint trimmed `.default` and kept the `/` before it, so EVERY
// `.default` audience gained a slash: a bare app id became `{guid}/`,
// which a real Entra v2 token never carries, and ARM's own scope (az asks
// for `https://management.core.windows.net/` + `/.default`) came out with
// a double slash. The scope is `{resource}/.default`, so the resource is
// the scope with `/.default` removed -- the same value the v1 `resource=`
// form already answered with.

func tokenAudience(t *testing.T, form url.Values) string {
	t.Helper()
	srv, _ := newTestServer(t)
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", appPrincipal)
	form.Set("client_secret", "nimbus")
	res, err := srv.Client().PostForm(srv.URL+"/"+DefaultTenantID+"/oauth2/v2.0/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	claims := jwtClaims(str(out["access_token"]))
	if claims == nil {
		t.Fatalf("no token: %v", out)
	}
	return str(claims["aud"])
}

func TestADefaultScopeAudienceIsTheResourceItNames(t *testing.T) {
	cases := map[string]string{
		"6dae42f8-4368-4678-94ff-3960e28e3630/.default":                "6dae42f8-4368-4678-94ff-3960e28e3630",
		"6dae42f8-4368-4678-94ff-3960e28e3630/.default offline_access": "6dae42f8-4368-4678-94ff-3960e28e3630",
		"https://management.core.windows.net//.default":                "https://management.core.windows.net/",
		"https://management.azure.com/.default":                        "https://management.azure.com",
		"https://vault.azure.net/.default":                             "https://vault.azure.net",
		"api://my-app/.default":                                        "api://my-app",
	}
	for scope, want := range cases {
		if got := tokenAudience(t, url.Values{"scope": {scope}}); got != want {
			t.Errorf("scope %q: aud = %q, want %q", scope, got, want)
		}
	}
}

// What did not change: a scope that is not `.default`, the v1 `resource=`
// form, and a request naming neither.
func TestANonDefaultAudienceIsUnchanged(t *testing.T) {
	if got := tokenAudience(t, url.Values{"scope": {"https://graph.microsoft.com/User.Read"}}); got != "https://graph.microsoft.com/User.Read" {
		t.Errorf("a non-.default scope: aud = %q", got)
	}
	if got := tokenAudience(t, url.Values{"resource": {"https://vault.azure.net/"}}); got != "https://vault.azure.net/" {
		t.Errorf("the v1 resource form: aud = %q", got)
	}
	// The server's own URL with a slash, as before; the port differs per
	// test server, so check the shape.
	if got := tokenAudience(t, url.Values{}); !strings.HasPrefix(got, "https://127.0.0.1:") || !strings.HasSuffix(got, "/") {
		t.Errorf("no scope and no resource: aud = %q", got)
	}
}

// AKS token review accepts BOTH spellings: az caches a token for up to an
// hour, so one minted before the fix still carries the slash.
func TestAKSTokenReviewAcceptsTheBareAndTheSlashedAudience(t *testing.T) {
	srv, az, _ := newAKSAccessServer(t, true)
	for _, aud := range []string{aksServerID, aksServerID + "/"} {
		tok := fakeJWT(map[string]any{"oid": aksReader, "tid": DefaultTenantID, "aud": aud})
		if ok, u := reviewAKS(t, srv, az, tok); !ok {
			t.Errorf("a token with aud %q was not authenticated: %v", aud, u)
		}
	}
}
