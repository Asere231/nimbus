package gcp

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// The token endpoint: a service-account key exchanged for an access token.
//
// This is the last credential in the project that used to be taken on
// faith. GCP's bearer token WAS the policy member string, read verbatim
// with nothing behind it; now a key Nimbus issued signs an assertion and
// the signature decides, as IRSA's does on AWS (M25) and a SAS does on
// Azure (M22).
//
// # Why the credential reaches us at all
//
// There is no `oauth2_custom_endpoint`. `google-auth` REQUIRES
// `token_uri` from the key file and posts here because the key SAYS to --
// see sakeys.go. That is the whole mechanism, and it is why this endpoint
// can exist without a single client-side setting.
//
// # `aud` is NOT validated, and that is a measurement rather than laziness
//
// The two clients disagree about it, measured against a recording
// listener before any of this was written:
//
//	gcloud 592.0.0       aud = https://oauth2.googleapis.com/token   (the REAL Google URL)
//	google provider 6.x  aud = the token_uri it was given
//
// gcloud hard-codes Google's URL even while posting to localhost.
// Checking the field against our own URL rejects gcloud; checking it
// against Google's rejects Terraform. So it is not checked, and
// `TestBothClientsAudiencesAreAccepted` pins both so nobody "fixes" it.
//
// What IS checked is the signature, the expiry and the issuer -- the
// three things that decide whether this caller is who it claims to be.
//
// # Two shapes behind one grant type
//
// `scope=` wants an access token. `target_audience=` wants an ID token,
// which is what gcloud asks for while validating a credential during
// `auth activate-service-account`. Answering an access token to the
// second satisfied gcloud in measurement, but a client that asked for an
// id_token and got none would be right to complain.

// TokenPath is where the token endpoint lives. Nimbus chooses it, because
// the key file it issues is what tells a client where to go -- so this is
// one of the few addresses here that no client's configuration decides.
const TokenPath = "/token"

// jwtBearerGrant is the grant type a service-account key uses.
const jwtBearerGrant = "urn:ietf:params:oauth:grant-type:jwt-bearer"

// tokenLifetime is what Google issues: one hour. A client refreshes on
// its own, and a longer one would hide the refresh path rather than
// exercise it.
const tokenLifetime = time.Hour

// serveToken answers the OAuth 2.0 token endpoint.
//
// Routed before authorization, and it has to be: a client fetching a
// token has no token yet. The same exemption the GKE token-review webhook
// has, for the same reason.
func (s *Server) serveToken(w http.ResponseWriter, r *http.Request) string {
	if r.Method != http.MethodPost {
		// OAuth's own vocabulary, not Google's REST envelope: a client
		// here is an OAuth library and reads `error`.
		writeOAuthError(w, "invalid_request", "the token endpoint takes POST")
		return "token: not a POST"
	}
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, "invalid_request", "the body is not form-encoded: %v", err)
		return "token: unreadable form"
	}

	grant := r.PostFormValue("grant_type")
	if grant != jwtBearerGrant {
		// Named rather than ignored. An unimplemented grant that answered
		// a token would hand out a credential for a flow nobody checked.
		writeOAuthError(w, "unsupported_grant_type",
			"Nimbus implements %s only, not %q", jwtBearerGrant, grant)
		return "token: unsupported grant " + grant
	}

	claims, aerr := s.verifyAssertion(r.PostFormValue("assertion"))
	if aerr != nil {
		writeOAuthError(w, "invalid_grant", "%s", aerr.Message)
		return "token: " + aerr.Message
	}

	// An ID token request, which is what gcloud sends at activation.
	if claims.TargetAudience != "" {
		idToken := s.mintIDToken(claims.Issuer, claims.TargetAudience)
		writeJSON(w, http.StatusOK, map[string]any{
			"id_token": idToken, "token_type": "Bearer",
			"expires_in": int(tokenLifetime.Seconds()),
		})
		return ""
	}

	token := s.mintAccessToken(claims.Issuer, claims.Scope)
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": token, "token_type": "Bearer",
		"expires_in": int(tokenLifetime.Seconds()),
		// Echoed because a client may compare what it asked for with what
		// it got; Google narrows a scope it will not grant, and Nimbus
		// grants what was asked.
		"scope": claims.Scope,
	})
	return ""
}

// assertionClaims is the part of the JWT that decides anything.
type assertionClaims struct {
	Issuer         string `json:"iss"`
	Audience       string `json:"aud"`
	Scope          string `json:"scope"`
	TargetAudience string `json:"target_audience"`
	Expiry         *int64 `json:"exp"`
	IssuedAt       *int64 `json:"iat"`
}

// verifyAssertion is where the signature decides.
//
// Each failure says which one it was. A single "invalid assertion" for
// all of them is how somebody spends an afternoon on a clock skew -- the
// argument the SAS work and the IRSA work both made, and the reason the
// messages name the field.
func (s *Server) verifyAssertion(raw string) (*assertionClaims, *apiError) {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 3 {
		return nil, badRequest(
			"the assertion is not a JWT: three parts separated by dots, this has %d", len(parts))
	}

	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodeJWTPart(parts[0], &header); err != nil {
		return nil, badRequest("the assertion header: %v", err)
	}
	// `alg: none` is the oldest JWT attack there is, and the algorithm is
	// OURS to require rather than the token's to choose.
	if header.Alg != "RS256" {
		return nil, badRequest(
			"the assertion is signed with %q; a service-account key signs RS256", header.Alg)
	}

	var claims assertionClaims
	if err := decodeJWTPart(parts[1], &claims); err != nil {
		return nil, badRequest("the assertion claims: %v", err)
	}
	if claims.Issuer == "" {
		return nil, badRequest("the assertion carries no iss, so it names no service account")
	}

	// The `kid` is the key file's private_key_id, which is how the public
	// half is found again. Looked up on the account the `iss` names, so a
	// key id from one account cannot speak for another.
	pub, aerr := s.publicKeyFor(claims.Issuer, header.Kid)
	if aerr != nil {
		return nil, aerr
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, badRequest("the assertion signature is not base64url: %v", err)
	}
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		return nil, badRequest(
			"the assertion signature does not verify against key %s of %s",
			header.Kid, claims.Issuer)
	}

	now := time.Now()
	if claims.Expiry == nil {
		return nil, badRequest("the assertion carries no exp")
	}
	if exp := time.Unix(*claims.Expiry, 0); now.After(exp) {
		return nil, badRequest("the assertion expired at %s", exp.UTC().Format(time.RFC3339))
	}
	// `aud` is deliberately not checked -- see the note at the top of this
	// file. The two real clients send different values for it.
	return &claims, nil
}

// publicKeyFor finds the public half of one key of one service account.
func (s *Server) publicKeyFor(email, kid string) (*rsa.PublicKey, *apiError) {
	keys, aerr := s.serviceAccountKeys(email)
	if aerr != nil {
		return nil, badRequest("no service account %s", email)
	}
	if s.accountDisabled("serviceAccount:" + email) {
		return nil, badRequest("the service account %s is disabled", email)
	}
	if kid == "" {
		return nil, badRequest("the assertion header names no key (kid)")
	}
	for _, k := range keys {
		if k.ID != kid {
			continue
		}
		pub, err := rsaPublicFromPEM(k.PublicKey)
		if err != nil {
			return nil, internalError(fmt.Errorf("key %s: %w", kid, err))
		}
		return pub, nil
	}
	return nil, badRequest("%s has no key %s; it may have been deleted", email, kid)
}

// rsaPublicFromPEM reads a stored public half. Shared with the signed-URL
// verifier, which needs the same thing for a different reason -- one
// parser rather than two that could disagree about what a key is.
func rsaPublicFromPEM(material string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(material))
	if block == nil {
		return nil, fmt.Errorf("not PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("not an RSA key")
	}
	return pub, nil
}

func decodeJWTPart(seg string, into any) error {
	body, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return fmt.Errorf("not base64url: %w", err)
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("not JSON: %w", err)
	}
	return nil
}

// writeOAuthError answers in OAuth 2.0's shape rather than Google's REST
// envelope. A client at this endpoint is an OAuth library: it reads
// `error` to decide and `error_description` for a human, and finds
// neither in a `{"error":{"code":...}}` document.
func writeOAuthError(w http.ResponseWriter, code, format string, args ...any) {
	writeJSON(w, http.StatusBadRequest, map[string]any{
		"error":             code,
		"error_description": fmt.Sprintf(format, args...),
	})
}
