package azure

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/core"
)

// MICROSOFT ENTRA PUBLISHING to a custom topic or a domain.
//
// From authenticate-with-microsoft-entra-id.md (read 2026-12-18): the
// publisher sends an OAuth 2.0 access token, and its principal "must have
// the permission Microsoft.EventGrid/events/send/action", which the
// built-in role EventGrid Data Sender carries as a DATA action. azure-
// eventgrid 4.22.1 asks for the scope `https://eventgrid.azure.net/.default`
// and sends `Authorization: Bearer` on the first request, with no challenge
// (its _configuration.py). disableLocalAuth leaves this as the only way in.
//
// What Nimbus checks, and why:
//   - the token's validity window, as ARM's tokens are checked
//     (tokenexpiry.go): an expired token is refused, not merely distrusted;
//   - its AUDIENCE, which must be Event Grid's: a token minted for ARM or
//     a vault is not a credential for this endpoint, and accepting one
//     would let any token Nimbus ever issued publish. Nimbus issues `aud`
//     from the scope a client asked for, so a real client gets it right;
//   - with --enforce-iam, the send data action at the topic's or domain's
//     ARM id, inherited from its resource group and subscription as every
//     assignment is. Without it, a valid token publishes, as a Key Vault
//     token reads without it.
// A token that fails any of the first two is a 401; a principal without
// the permission is a 403 Forbidden. Microsoft's pages give neither status,
// so both are Nimbus's choices, matching the Key Vault data plane.

const (
	eventGridAudience   = "https://eventgrid.azure.net"
	eventGridSendAction = "Microsoft.EventGrid/events/send/action"
)

func (s *Server) entraPublishAuthorized(r *http.Request, res *core.Resource, now time.Time) (int, string) {
	header := r.Header.Get("Authorization")
	claims := bearerClaims("Bearer " + strings.TrimSpace(header[7:]))
	if claims == nil {
		return 401, "The bearer token is not a Microsoft Entra access token Nimbus can read."
	}
	if refusal := checkBearerWindow("Bearer "+strings.TrimSpace(header[7:]), now); refusal != nil {
		return 401, refusal.Message
	}
	aud := strings.TrimSuffix(str(claims["aud"]), "/")
	if !strings.EqualFold(aud, eventGridAudience) {
		return 401, fmt.Sprintf("The token's audience is %q; publishing to Event Grid needs a token for %s (scope %s/.default).",
			str(claims["aud"]), eventGridAudience, eventGridAudience)
	}
	if !s.cfg.EnforceIAM {
		return 0, ""
	}
	p := s.resolvePrincipal(r)
	if p.Unrestricted {
		return 0, ""
	}
	d := authz.Evaluate(authz.Request{
		Principal: p, Action: eventGridSendAction, Resource: res.ID,
		// The data axis: Contributor's Actions "*" does not carry it.
		Context: map[string]string{PlaneKey: DataPlane},
	}, s.rulesFor(p.ID))
	if d.Allowed {
		return 0, ""
	}
	return 403, fmt.Sprintf("The principal '%s' does not have permission to perform action '%s' on scope '%s'. %s",
		p.ID, eventGridSendAction, res.ID, d.Reason)
}
