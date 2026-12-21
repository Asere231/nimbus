package azure

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func armWithToken(t *testing.T, srv *httptest.Server, path string, claims map[string]any) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+fakeJWT(claims))
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b := new(strings.Builder)
	_, _ = io.Copy(b, res.Body)
	return res.StatusCode, b.String()
}

func TestARMRefusesATokenForAnotherResource(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	path := "/subscriptions/" + DefaultSubscriptionID + "/resourcegroups?api-version=2021-04-01"
	for aud, want := range map[string]int{
		az.cfg.PublicURL:                       200,
		az.cfg.PublicURL + "/":                 200,
		"https://management.azure.com/":        200,
		"https://management.core.windows.net/": 200,
		"":                                     200, // no aud claim at all
		"https://storage.azure.com":            401,
		"https://vault.azure.net":              401,
		"https://" + az.keyVaultSuffix():       401,
		"https://eventgrid.azure.net":          401,
	} {
		claims := map[string]any{"oid": DefaultObjectID, "tid": DefaultTenantID}
		if aud != "" {
			claims["aud"] = aud
		}
		code, body := armWithToken(t, srv, path, claims)
		if code != want {
			t.Errorf("aud %q: %d %s", aud, code, body)
		}
		if want == 401 && (!strings.Contains(body, "InvalidAuthenticationTokenAudience") || !strings.Contains(body, aud)) {
			t.Errorf("aud %q: the refusal does not name it: %s", aud, body)
		}
	}
	// Asking for a token is never refused for the token it carries.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/"+DefaultTenantID+"/oauth2/v2.0/token",
		strings.NewReader("grant_type=client_credentials&client_id=x&scope=https%3A%2F%2Fstorage.azure.com%2F.default"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+fakeJWT(map[string]any{"aud": "https://storage.azure.com"}))
	if res, err := srv.Client().Do(req); err != nil || res.StatusCode != 200 {
		t.Errorf("the token endpoint: %v %v", res, err)
	}
}

// Key Vault answers a token for another resource with its challenge, which
// names the resource to ask for.
func TestKeyVaultChallengesATokenForAnotherResource(t *testing.T) {
	srv, _ := newTestServer(t)
	host, _ := makeVault(t, srv, "kv-aud")
	az := serverOf(t, srv)
	for aud, want := range map[string]int{
		"https://vault.azure.net":        200,
		"https://" + az.keyVaultSuffix(): 200,
		"https://storage.azure.com":      401,
		az.cfg.PublicURL:                 401,
	} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/secrets?api-version=7.4", nil)
		req.Host = host
		req.Header.Set("Authorization", "Bearer "+fakeJWT(map[string]any{"aud": aud, "oid": DefaultObjectID, "tid": DefaultTenantID}))
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("aud %q: %d", aud, res.StatusCode)
		}
		if want == 401 && !strings.Contains(res.Header.Get("WWW-Authenticate"), az.keyVaultSuffix()) {
			t.Errorf("aud %q: the challenge does not name the vault resource: %q", aud, res.Header.Get("WWW-Authenticate"))
		}
	}
}
