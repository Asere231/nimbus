package gcp

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Minted tokens, and what they mean.
//
// An access token here is opaque, as Google's is: `ya29.` and then
// nothing a client can read. So unlike the member-shaped token that came
// before it, it needs somewhere to resolve -- this registry.
//
// # In memory on purpose
//
// A token does not survive a restart, and should not. It is valid for an
// hour, nothing persists one in real GCP either, and the credential that
// MINTS it -- the service-account key -- does persist, so a client simply
// fetches another. This is not the log-group-index trap, where state
// discovered in one place was needed in another and lost: there is
// nothing to reattach, because the authority lives in the key.
//
// The registry hands out values rather than pointers, and everything in
// it is an immutable string, so there is no copy-on-the-way-in rule to
// get wrong here -- unlike the operation registries, where five data
// races all came from sharing a mutable pointer with a goroutine.

// accessTokenPrefix is what real Google access tokens start with. Worth
// matching: a client logs one, and a person reading the log should see
// something they recognise.
const accessTokenPrefix = "ya29."

type mintedToken struct {
	Member  string // the policy member this token speaks for
	Scope   string
	Expires time.Time
	Caller  string // the one resource it was given to, or "" where several may hold it
}

type tokenRegistry struct {
	mu sync.Mutex
	m  map[string]mintedToken
}

func newTokenRegistry() *tokenRegistry {
	return &tokenRegistry{m: map[string]mintedToken{}}
}

func (t *tokenRegistry) put(token string, v mintedToken) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.m[token] = v
	// Pruning on write rather than on a timer: the map only grows when
	// somebody mints, so that is exactly when it is worth tidying, and it
	// needs no goroutine to stop at shutdown.
	now := time.Now()
	for k, v := range t.m {
		if now.After(v.Expires) {
			delete(t.m, k)
		}
	}
}

// get reports the member a token speaks for, and whether it is live. An
// EXPIRED token is reported as absent rather than as its member: a
// credential that has stopped being one must not keep working.
func (t *tokenRegistry) get(token string) (mintedToken, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, ok := t.m[token]
	if !ok || time.Now().After(v.Expires) {
		return mintedToken{}, false
	}
	return v, true
}

// mintAccessToken issues an opaque token for a service account.
func (s *Server) mintAccessToken(email, scope string) string {
	return s.mintToken(mintedToken{Member: "serviceAccount:" + email, Scope: scope, Expires: time.Now().Add(tokenLifetime)})
}

// mintToken issues an opaque token. The registry holds the member exactly as
// a binding names it, so resolvePrincipal needs no translation of its own.
func (s *Server) mintToken(v mintedToken) string {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		// Derived rather than random, so a failure degrades to something
		// usable instead of to an empty token that would resolve to the
		// unrestricted default.
		sum := sha256.Sum256([]byte(v.Member + v.Scope + time.Now().String()))
		raw = sum[:]
	}
	token := accessTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	s.tokens.put(token, v)
	return token
}

// memberForToken is how resolvePrincipal asks about an opaque token.
func (s *Server) memberForToken(token string) (string, bool) {
	v, ok := s.tokens.get(token)
	return v.Member, ok
}

// --- ID tokens -------------------------------------------------------------

// mintIDToken answers a `target_audience` assertion.
//
// Signed for real, with the key Nimbus already has, rather than emitted
// with `alg: none` -- a token claiming RS256 in its header and carrying
// no signature is a lie about its own format, and this is the milestone
// where GCP stops taking signatures on faith. The public half is served
// at JWKSPath so anything that wants to check it can.
//
// Nimbus signs with its OWN key rather than the service account's,
// because only the public half of a service-account key is kept -- which
// is also what real GCP does: an ID token is signed by Google, not by the
// account it describes.
func (s *Server) mintIDToken(email, audience string) string {
	return s.signIDToken(email, audience, true)
}

// signIDToken leaves the account's address out unless it is asked for, as
// generateIdToken does. The subject names the account either way.
func (s *Server) signIDToken(email, audience string, withEmail bool) string {
	if s.signing == nil {
		return ""
	}
	now := time.Now()
	b64 := func(v any) string {
		body, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(body)
	}
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": s.signing.KeyID()}
	claims := map[string]any{
		// Real Google uses https://accounts.google.com. Nimbus names
		// itself, because an issuer is a claim about who signed and
		// borrowing Google's would be a false one.
		"iss": s.base(),
		"aud": audience,
		"sub": string(numericID(email)), // the account's unique id
		"azp": string(numericID(email)),
		"iat": now.Unix(),
		"exp": now.Add(tokenLifetime).Unix(),
	}
	if withEmail {
		claims["email"], claims["email_verified"] = email, true
	}
	si := b64(header) + "." + b64(claims)
	sig, err := s.signing.SignRS256([]byte(si))
	if err != nil {
		return ""
	}
	return si + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// verifyIDToken answers the account an ID token of ours names, or why it
// names none. audience decides whether the token was made for this receiver.
func (s *Server) verifyIDToken(raw string, audience func(string) bool) (email, why string) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", "the bearer token is not an ID token. Ask for one with the service's URL as its audience"
	}
	if s.signing == nil {
		return "", "Nimbus has no key to verify an ID token with"
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	var claims struct {
		Audience string `json:"aud"`
		Email    string `json:"email"`
		Subject  string `json:"sub"`
		Expires  int64  `json:"exp"`
	}
	if decodeJWTPart(parts[0], &header) != nil || decodeJWTPart(parts[1], &claims) != nil {
		return "", "the ID token cannot be read"
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err != nil || header.Alg != "RS256" || header.Kid != s.signing.KeyID() ||
		rsa.VerifyPKCS1v15(s.signing.RSAPublicKey(), crypto.SHA256, sum[:], sig) != nil {
		return "", "the ID token's signature does not verify"
	}
	if time.Now().Unix() > claims.Expires {
		return "", "the ID token has expired"
	}
	if !audience(claims.Audience) {
		return "", "the ID token is for " + claims.Audience + " and not for this service"
	}
	if claims.Email == "" {
		sa, aerr := s.loadServiceAccount(claims.Subject)
		if aerr != nil {
			return "", "the ID token names no account that exists"
		}
		return sa.Email, ""
	}
	return claims.Email, ""
}

// JWKSPath is where the public half of the ID-token signing key lives.
//
// `/oauth2/v3/certs` is Google's JWKS endpoint. The older
// `/oauth2/v1/certs` serves a different document -- a map of key id to an
// X.509 PEM -- and is NOT implemented, because nothing in either measured
// client flow fetches it and guessing a format is how this project
// acquires a fact it has to retract later.
const JWKSPath = "/oauth2/v3/certs"

func (s *Server) serveJWKS(w http.ResponseWriter, _ *http.Request) string {
	if s.signing == nil {
		writeError(w, notFound("Nimbus has no ID-token signing key"))
		return "jwks: no signing key"
	}
	writeJSON(w, http.StatusOK, s.signing.JWKS())
	return ""
}

// isMintedToken reports whether a token LOOKS like one Nimbus minted.
//
// Used to tell "an opaque credential" from "a member string somebody put
// in a configuration", which is what keeps every existing example working
// while an unknown minted-looking token can still be refused rather than
// silently becoming the unrestricted default.
func isMintedToken(token string) bool {
	return strings.HasPrefix(token, accessTokenPrefix)
}
