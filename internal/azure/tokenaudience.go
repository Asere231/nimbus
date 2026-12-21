package azure

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// A token is for ONE resource, and ARM and Key Vault now say so
// (2026-12-20). Nimbus issues `aud` from the scope a client asked for, so a
// token Nimbus issued for storage, Key Vault or Event Grid used to be taken
// by ARM as readily as one for ARM, and the reverse on Key Vault. Storage and
// Event Grid already checked theirs.
//
// ARM's audiences are what clients ask Nimbus for: the registered cloud's
// own Resource Manager (az, azurerm, from the metadata document's
// authentication.audiences) and Azure's two spellings, which an SDK left at
// its default asks for (azure-mgmt's credential_scopes are
// https://management.azure.com/.default). The refusal is ARM's
// InvalidAuthenticationTokenAudience, 401; its message is the one ARM is
// widely reported to send, naming the allowed audiences, which Microsoft's
// pages do not list. A token with no aud at all is accepted, as an expiry
// that is absent is: no client of Nimbus sends one, and refusing it would
// refuse tokens that worked yesterday for no gain.

func (s *Server) armAudiences() []string {
	return []string{s.cfg.PublicURL, "https://management.azure.com", "https://management.core.windows.net"}
}

// audiencesOf is a token's aud, a string in a v1 or v2 Entra token and a
// list in a few others.
func audiencesOf(claims map[string]any) []string {
	switch v := claims["aud"].(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, a := range v {
			out = append(out, str(a))
		}
		return out
	}
	return nil
}

func audienceIn(got []string, allowed ...string) bool {
	for _, g := range got {
		for _, a := range allowed {
			if eq(strings.TrimSuffix(g, "/"), strings.TrimSuffix(a, "/")) {
				return true
			}
		}
	}
	return false
}

func (s *Server) checkARMAudience(header string) *tokenRefusal {
	claims := bearerClaims(header)
	got := audiencesOf(claims)
	if claims == nil || len(got) == 0 || audienceIn(got, s.armAudiences()...) {
		return nil
	}
	var allowed []string
	for _, a := range s.armAudiences() {
		allowed = append(allowed, "'"+a+"/'", "'"+a+"'")
	}
	return &tokenRefusal{
		Status: http.StatusUnauthorized,
		Code:   "InvalidAuthenticationTokenAudience",
		Message: fmt.Sprintf("The access token has been obtained for wrong audience or resource '%s'. "+
			"It should exactly match with one of the allowed audiences %s.", strings.Join(got, ","), strings.Join(allowed, ",")),
		Note: "token for another resource: " + strings.Join(got, ","),
	}
}

// vaultAudiences is what a Key Vault token may be for: Azure's
// https://vault.azure.net, which an SDK left at its default asks for, and
// Nimbus's own vault resource, which the 401 challenge names
// (https://vault.nimbus.localhost:{port}) and az and azurerm ask for.
func (s *Server) vaultAudiences() []string {
	return []string{"https://vault.azure.net", "https://" + s.keyVaultSuffix()}
}

// bearerUnusableForVault is the Key Vault data plane's question: can this
// token authenticate here? An expired one cannot, and neither can one for
// another resource. Both are answered with the 401 challenge, which names
// the resource to ask for, so a client holding the wrong token fetches the
// right one and retries; real Key Vault answers a wrong audience with 401
// too (keyvault.Handler.Expired).
func (s *Server) bearerUnusableForVault(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	if checkBearerWindow(header, time.Now()) != nil {
		return true
	}
	got := audiencesOf(bearerClaims(header))
	return len(got) > 0 && !audienceIn(got, s.vaultAudiences()...)
}
