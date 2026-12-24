package gcp

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"strings"
	"time"
)

// Impersonation: the Service Account Credentials API, which gives a caller
// who may ask for it a token of another account, or that account's signature
// (docs.cloud.google.com/iam/docs/reference/credentials/rest/v1, read
// 2026-12-24).

// impersonationVerbs is the API's four methods and the permission each needs
// on the account.
var impersonationVerbs = map[string]string{
	"generateAccessToken": "iam.serviceAccounts.getAccessToken",
	"generateIdToken":     "iam.serviceAccounts.getOpenIdToken",
	"signBlob":            "iam.serviceAccounts.signBlob",
	"signJwt":             "iam.serviceAccounts.signJwt",
}

const implicitDelegation = "iam.serviceAccounts.implicitDelegation"

// impersonationOf reads the verb and the account out of a path, or neither.
func impersonationOf(parts []string) (account, verb string) {
	if len(parts) != 5 || parts[3] != "serviceAccounts" {
		return "", ""
	}
	account, verb, _ = strings.Cut(parts[4], ":")
	if impersonationVerbs[verb] == "" {
		return "", ""
	}
	return account, verb
}

// delegatesOf is the chain of accounts a request goes through.
func delegatesOf(r *http.Request) []string {
	var body map[string]any
	_ = json.Unmarshal(peekBody(r), &body)
	var out []string
	for _, name := range stringList(body["delegates"]) {
		out = append(out, lastSegment(name))
	}
	return out
}

// mayPassAlong checks a chain after its first link, which is the caller's own
// and was checked with the request: each delegate may act through the next,
// and the last one may do to the account what was asked.
func (s *Server) mayPassAlong(delegates []string, account, permission string) *apiError {
	if !s.cfg.EnforceIAM {
		return nil
	}
	for i, delegate := range delegates {
		next, needs := account, permission
		if i+1 < len(delegates) {
			next, needs = delegates[i+1], implicitDelegation
		}
		if denial, _ := s.decide("serviceAccount:"+delegate, needs, next, resourceAttributes(needs, next, "")); denial != nil {
			return denial
		}
	}
	return nil
}

func (s *Server) impersonate(w http.ResponseWriter, r *http.Request, project, account, verb string) *apiError {
	if project != "-" {
		return badRequest("Invalid form of account ID %s. Should be projects/-/serviceAccounts/{ACCOUNT_EMAIL_OR_UNIQUEID}", account)
	}
	var req map[string]any
	if err := readJSON(r, &req); err != nil {
		return badRequest("%v", err)
	}
	sa, aerr := s.loadServiceAccount(account)
	if aerr != nil {
		return aerr
	}
	delegates := stringList(req["delegates"])
	for i, name := range delegates {
		if !strings.HasPrefix(name, "projects/-/serviceAccounts/") {
			return badRequest("Invalid delegate %q. Should be projects/-/serviceAccounts/{ACCOUNT_EMAIL_OR_UNIQUEID}", name)
		}
		delegate, aerr := s.loadServiceAccount(name)
		if aerr != nil {
			return aerr
		}
		delegates[i] = delegate.Email
	}
	if aerr := s.mayPassAlong(delegates, sa.Email, impersonationVerbs[verb]); aerr != nil {
		return aerr
	}
	if sa.Disabled {
		return errorf(http.StatusBadRequest, "failedPrecondition", "FAILED_PRECONDITION", "Service account %s is disabled.", sa.Email)
	}
	var answer map[string]any
	switch verb {
	case "generateAccessToken":
		answer, aerr = s.generateAccessToken(sa.Email, req)
	case "generateIdToken":
		audience := str(req["audience"])
		if audience == "" {
			return badRequest("Request must have an audience")
		}
		answer = map[string]any{"token": s.signIDToken(sa.Email, audience, req["includeEmail"] == true)}
	case "signBlob":
		payload, err := decodeData(str(req["payload"]))
		if err != nil || len(payload) == 0 {
			return badRequest("signBlob needs a payload in base64")
		}
		answer, aerr = s.signAs(sa.Email, func(string) []byte { return payload }, func(sig []byte, _ string) (string, any) {
			return "signedBlob", base64.StdEncoding.EncodeToString(sig)
		})
	case "signJwt":
		answer, aerr = s.signJWT(sa.Email, str(req["payload"]))
	}
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, answer)
	return nil
}

func (s *Server) generateAccessToken(email string, req map[string]any) (map[string]any, *apiError) {
	scopes := stringList(req["scope"])
	if len(scopes) == 0 {
		return nil, badRequest("Request must have at least one scope")
	}
	lifetime := tokenLifetime
	if given := str(req["lifetime"]); given != "" {
		d, ok := secondsOf(given)
		// Longer ones need an organization policy, and there is no organization.
		if !ok || d <= 0 || d > tokenLifetime {
			return nil, badRequest("Invalid lifetime %q: it is more than 0s and at most 3600s", given)
		}
		lifetime = d
	}
	expires := time.Now().Add(lifetime)
	token := s.mintToken(mintedToken{Member: "serviceAccount:" + email, Scope: strings.Join(scopes, " "), Expires: expires})
	return map[string]any{"accessToken": token, "expireTime": expires.UTC().Format(time.RFC3339)}, nil
}

// maxSignedLife is how far ahead a signed JWT may expire.
const maxSignedLife = 12 * time.Hour

func (s *Server) signJWT(email, payload string) (map[string]any, *apiError) {
	var claims map[string]any
	d := json.NewDecoder(strings.NewReader(payload))
	d.UseNumber()
	if err := d.Decode(&claims); err != nil || claims == nil || d.More() {
		return nil, badRequest("signJwt needs a payload that is a serialized JSON object")
	}
	if given, ok := claims["exp"]; ok {
		n, _ := given.(json.Number)
		exp, err := n.Int64()
		if left := time.Until(time.Unix(exp, 0)); err != nil || left < 0 || left > maxSignedLife {
			return nil, badRequest("The exp of the payload must be an integer timestamp that is not in the past and at most 12 hours in the future")
		}
	}
	var signed string
	return s.signAs(email, func(kid string) []byte {
		header, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": kid, "typ": "JWT"})
		signed = base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString([]byte(payload))
		return []byte(signed)
	}, func(sig []byte, _ string) (string, any) {
		return "signedJwt", signed + "." + base64.RawURLEncoding.EncodeToString(sig)
	})
}

// signAs signs with the account's system-managed key.
func (s *Server) signAs(email string, content func(kid string) []byte, shape func(sig []byte, kid string) (string, any)) (map[string]any, *apiError) {
	kid, key, aerr := s.systemKey(email)
	if aerr != nil {
		return nil, aerr
	}
	sum := sha256.Sum256(content(kid))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return nil, internalError(err)
	}
	field, value := shape(sig, kid)
	return map[string]any{"keyId": kid, field: value}, nil
}

// systemKeyField is where an account's system-managed key is kept, with its
// private half: nobody but Nimbus ever holds it, and no answer has it. Each
// account has its own, or whoever may sign as one account could sign as all.
const systemKeyField = "nimbusSystemKey"

// systemKey is the key an account signs with when it is asked to, made the
// first time it is needed.
func (s *Server) systemKey(email string) (kid string, key *rsa.PrivateKey, aerr *apiError) {
	if kid, key, ok := s.heldSystemKey(email); ok {
		return kid, key, nil
	}
	made, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", nil, internalError(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(made)
	if err != nil {
		return "", nil, internalError(err)
	}
	if err := s.store.Update(s.saResourceID(email), func(body map[string]any) error {
		if body[systemKeyField] == nil { // or another request made it meanwhile
			body[systemKeyField] = map[string]any{"id": hexID(40), "key": base64.StdEncoding.EncodeToString(der)}
		}
		return nil
	}); err != nil {
		return "", nil, notFound("Unknown service account %s", email)
	}
	kid, key, ok := s.heldSystemKey(email)
	if !ok {
		return "", nil, errorf(http.StatusInternalServerError, "internal", "INTERNAL", "the system-managed key of %s cannot be read", email)
	}
	return kid, key, nil
}

func (s *Server) heldSystemKey(email string) (kid string, key *rsa.PrivateKey, ok bool) {
	res, err := s.store.Get(s.saResourceID(email))
	if err != nil {
		return "", nil, false
	}
	var body struct {
		Held struct {
			ID  string `json:"id"`
			Key []byte `json:"key"`
		} `json:"nimbusSystemKey"`
	}
	if json.Unmarshal(res.Body, &body) != nil {
		return "", nil, false
	}
	parsed, err := x509.ParsePKCS8PrivateKey(body.Held.Key)
	if err != nil {
		return "", nil, false
	}
	key, ok = parsed.(*rsa.PrivateKey)
	return body.Held.ID, key, ok
}

// publicKeysOf is every key a signature of an account can have been made
// with, by id.
func (s *Server) publicKeysOf(email string) (map[string]*rsa.PublicKey, *apiError) {
	keys, aerr := s.serviceAccountKeys(email)
	if aerr != nil {
		return nil, aerr
	}
	out := map[string]*rsa.PublicKey{}
	for _, k := range keys {
		if pub, err := rsaPublicFromPEM(k.PublicKey); err == nil {
			out[k.ID] = pub
		}
	}
	if kid, key, ok := s.heldSystemKey(email); ok {
		out[kid] = &key.PublicKey
	}
	return out, nil
}

// certsPrefix is where Google serves the public keys of an account, for
// whoever checks its signatures. robotCerts is the address a key file has.
const (
	certsPrefix = "/service_accounts/v1/metadata/"
	robotCerts  = "/robot/v1/metadata/"
)

func isCertsPath(path string) bool {
	return strings.HasPrefix(path, certsPrefix) || strings.HasPrefix(path, robotCerts)
}

func (s *Server) serveCerts(w http.ResponseWriter, r *http.Request) string {
	parts := pathParts(r.URL.Path)
	if len(parts) != 5 || r.Method != http.MethodGet {
		writeError(w, notFound("Nimbus does not serve %s %s", r.Method, r.URL.Path))
		return "certs: no such document"
	}
	email := parts[4]
	keys, aerr := s.publicKeysOf(email)
	if aerr != nil {
		writeError(w, aerr)
		return "certs: " + aerr.Message
	}
	byID := map[string]any{}
	jwks := []any{}
	for kid, pub := range keys {
		switch parts[3] {
		case "x509":
			cert, err := s.certificateFor(email, pub)
			if err != nil {
				writeError(w, internalError(err))
				return "certs: " + err.Error()
			}
			byID[kid] = cert
		case "raw":
			der, _ := x509.MarshalPKIXPublicKey(pub)
			byID[kid] = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
		case "jwk":
			jwks = append(jwks, map[string]any{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": kid,
				"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())})
		default:
			writeError(w, notFound("Nimbus does not serve %s", r.URL.Path))
			return "certs: no such document"
		}
	}
	if parts[3] == "jwk" {
		byID["keys"] = jwks
	}
	writeJSON(w, http.StatusOK, byID)
	return ""
}

// certificateFor wraps a public key in a certificate, signed by Nimbus, since
// only the public half of a key somebody downloaded is kept.
func (s *Server) certificateFor(email string, pub *rsa.PublicKey) (string, error) {
	now := time.Now()
	signer, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", err
	}
	issuer := &x509.Certificate{Subject: pkix.Name{CommonName: "Nimbus"}}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: email},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
	}, issuer, pub, signer)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}
