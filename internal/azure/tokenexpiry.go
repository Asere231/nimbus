package azure

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// An access token that has expired stops working.
//
// # What it was
//
// `handleToken` has issued an `exp` claim since Milestone 1 and nothing
// ever read it. Measured against the live server on 2026-12-15, before
// this file existed: a token whose `exp` was 1481982717 -- December 2016
// -- was accepted, and with Owner assigned to its `oid` it authorized an
// ARM read byte for byte as a fresh one did. The claim was issued,
// echoed, and ignored. The same was true of a VM's IMDS token, which
// shares `accessTokenClaims`.
//
// # Authentication, not authorization
//
// The refusal does NOT wait for `--enforce-iam`, and that is the same
// reasoning a storage SAS's `se` and a presigned URL's deadline already
// follow: an expired credential is not a caller whose permissions are in
// question, it is a credential that has stopped being one. Real ARM
// refuses it before any RBAC check runs, so putting it behind the flag
// would be a divergence in the one direction this emulator must not take
// -- something that works here and fails in production.
//
// Nothing is VERIFIED, and that is unchanged: the token Nimbus issues is
// signed with the literal string "nimbus-local-unsigned", so a client
// could mint itself a fresh `exp` and nothing would notice. That is the
// standing bargain here -- the credential IS the claim of identity -- and
// it does not make the expiry pointless. What this refuses is a
// credential that has AGED OUT, which is what happens to a real one, not
// a forgery, which no local emulator can detect anyway.
//
// # Absent is not expired
//
// A token carrying no `exp` has no deadline and is accepted. Three
// reasons, and the first alone settles it: every authorization test in
// this package issues one (see asPrincipal), `aks_access.go` reads one,
// and a token minted before this change carries none -- so reading absent
// as expired would refuse credentials that worked yesterday. It is also
// the same rule a Lambda's session token and a pre-2026-12-15 AWS session
// token follow on the other side, so the two clouds answer the question
// the same way.
//
// # The shape is Nimbus's choice, and no page gives it
//
// Checked on 2026-12-15. Microsoft's Entra error-code reference lists the
// codes for a token outside its window -- AADSTS500133 "Assertion isn't
// within its valid time range", AADSTS50013 (whose reasons include
// "-expired"), AADSTS50173 "The provided grant has expired" -- and gives
// **no HTTP status for any of them**, and never mentions Azure Resource
// Manager, `management.azure.com`, `ExpiredAuthenticationToken` or
// `InvalidAuthenticationToken`. The Azure REST API overview describes no
// error body and lists no codes. So 401 with
// `ExpiredAuthenticationToken` in ARM's own error document is Nimbus's
// choice, stated rather than presented as Azure's: 401 because the
// credential failed to authenticate rather than to authorize, and the two
// code spellings because the MESSAGE is the whole of the diagnosis and
// "expired an hour ago" and "not valid for another hour" send a person to
// two different places. Real Entra folds both into AADSTS500133.
//
// # No clock skew allowance
//
// None, matching the SAS path, the presigned-URL path and GCP's token
// registry. Client and server are the same machine here, so there is no
// skew to allow for, and an emulator refusing a credential over a clock
// difference could only ever be reporting its own clock.

// tokenRefusal is a bearer token that cannot authenticate. Not an
// `error`: it carries the status and code the response needs, and a
// concrete type avoids the typed-nil trap a shared `err` name sets.
type tokenRefusal struct {
	Status  int
	Code    string
	Message string
	Note    string
}

// bearerClaims decodes the claims of an unsigned bearer JWT, or nil for a
// request that carries none and for anything that cannot be read.
//
// One decoder for the expiry check and for `objectIDFromToken`, so the two
// cannot disagree about what a token says.
func bearerClaims(header string) map[string]any {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return nil
	}
	parts := strings.Split(strings.TrimSpace(strings.TrimPrefix(header, prefix)), ".")
	if len(parts) < 2 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims map[string]any
	if json.Unmarshal(payload, &claims) != nil {
		return nil
	}
	return claims
}

// checkBearerWindow reports why a bearer token cannot authenticate, or nil
// if it can.
//
// An UNREADABLE bearer is nil -- not a refusal. It resolved to the default
// identity before this existed, and a request that was served yesterday is
// served today; the thing refused here is a credential that SAYS it has
// expired. A malformed one being quietly demoted is a separate question
// with its own entry in docs/ROADMAP.md.
func checkBearerWindow(header string, now time.Time) *tokenRefusal {
	claims := bearerClaims(header)
	if claims == nil {
		return nil
	}

	// `exp` first: a token that is both past its exp and before its nbf
	// is nonsense, and "it expired" is the half a person is far likelier
	// to have caused.
	if exp, ok := unixClaim(claims["exp"]); ok && now.After(exp) {
		return &tokenRefusal{
			Status: http.StatusUnauthorized,
			Code:   "ExpiredAuthenticationToken",
			Message: "The access token expired at " + exp.UTC().Format(time.RFC3339) +
				". Request a new token and try again.",
			Note: "expired token, " + exp.UTC().Format(time.RFC3339),
		}
	}
	if nbf, ok := unixClaim(claims["nbf"]); ok && now.Before(nbf) {
		return &tokenRefusal{
			Status: http.StatusUnauthorized,
			Code:   "InvalidAuthenticationToken",
			Message: "The access token is not valid before " + nbf.UTC().Format(time.RFC3339) +
				". Check this machine's clock, or request a new token.",
			Note: "token not yet valid, " + nbf.UTC().Format(time.RFC3339),
		}
	}
	return nil
}

// unixClaim reads a numeric date claim. JSON numbers decode as float64,
// and a claim written by hand into a map in Go is an int or an int64 --
// the "a number set in Go is an int, the same number read back from JSON
// is a float64" trap this project already has a rule about, which is why
// all four are accepted rather than just the one this package happens to
// produce.
func unixClaim(v any) (time.Time, bool) {
	switch n := v.(type) {
	case float64:
		return time.Unix(int64(n), 0), true
	case int64:
		return time.Unix(n, 0), true
	case int:
		return time.Unix(int64(n), 0), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return time.Unix(i, 0), true
		}
	}
	return time.Time{}, false
}

// isIdentityPath marks the calls that BOOTSTRAP a credential, which must
// never be refused for carrying a stale one.
//
// A client whose cached token has gone stale asks for a new one, and some
// of them send the stale bearer along with that request -- so refusing
// the token endpoint here would make the one call that fixes the problem
// the one call that cannot be made. The same shape as the registry token
// realm, the AKS webhooks and a container app's log stream being routed
// ahead of authorization, and as AWS routing
// `AssumeRoleWithWebIdentity` ahead of its SigV4 dispatch.
//
// The metadata document is here for a different reason: `az cloud
// register` fetches it as its first act, before any token exists at all.
func isIdentityPath(p string) bool {
	switch {
	case p == "/metadata/endpoints":
		return true
	case strings.HasSuffix(p, "/oauth2/v2.0/token"), strings.HasSuffix(p, "/oauth2/token"):
		return true
	case strings.HasSuffix(p, "/.well-known/openid-configuration"):
		return true
	case strings.HasSuffix(p, "/discovery/instance"):
		return true
	}
	return false
}

// bearerExpired is the predicate the Key Vault data plane is given.
//
// Key Vault answers a request it cannot authenticate with its 401
// CHALLENGE rather than with ARM's error document, and that difference is
// deliberate: every Key Vault SDK is written to read a challenge, fetch a
// token for the resource it names and retry, so an expired token there
// SELF-HEALS. Being handed ARM's `ExpiredAuthenticationToken` instead
// would stop a client that was about to fix itself -- the same reasoning
// that already puts the challenge ahead of the 403 in handler.go. It also
// means an expired token and no token answer identically on that plane,
// which is what real Key Vault does.
func bearerExpired(r *http.Request) bool {
	return checkBearerWindow(r.Header.Get("Authorization"), time.Now()) != nil
}
