package gcp

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/cel"
)

// The Security Token Service: a token of somebody else's identity provider,
// exchanged for an access token here
// (docs.cloud.google.com/iam/docs/reference/sts/rest/v1/TopLevel/token, read
// 2026-12-24).

const (
	stsTokenPath      = "/v1/token"
	stsIntrospectPath = "/v1/introspect"

	exchangeGrant   = "urn:ietf:params:oauth:grant-type:token-exchange"
	tokenTypePrefix = "urn:ietf:params:oauth:token-type:"
)

// stsFields reads a request in either spelling: a client library posts a form
// with OAuth's names, the REST reference has a JSON document with its own.
func stsFields(r *http.Request) (func(form, field string) string, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '{' {
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
		return func(form, field string) string {
			if v := str(doc[field]); v != "" {
				return v
			}
			return str(doc[form])
		}, nil
	}
	values, err := url.ParseQuery(string(raw))
	return func(form, _ string) string { return values.Get(form) }, err
}

func (s *Server) serveSTS(w http.ResponseWriter, r *http.Request) string {
	if r.Method != http.MethodPost {
		writeOAuthError(w, "invalid_request", "the endpoint takes POST")
		return "sts: not a POST"
	}
	field, err := stsFields(r)
	if err != nil {
		writeOAuthError(w, "invalid_request", "the body cannot be read: %v", err)
		return "sts: unreadable body"
	}
	if r.URL.Path == stsIntrospectPath {
		writeJSON(w, http.StatusOK, s.introspect(field("token", "token")))
		return ""
	}
	for _, c := range []struct{ form, field, want string }{
		{"grant_type", "grantType", exchangeGrant},
		{"requested_token_type", "requestedTokenType", tokenTypePrefix + "access_token"},
	} {
		if got := field(c.form, c.field); got != c.want {
			writeOAuthError(w, "invalid_request", "Nimbus exchanges with a %s of %s, and not %q", c.form, c.want, got)
			return "sts: " + c.form + " " + got
		}
	}
	switch kind := field("subject_token_type", "subjectTokenType"); kind {
	case tokenTypePrefix + "jwt", tokenTypePrefix + "id_token":
	default:
		writeOAuthError(w, "invalid_request", "Nimbus exchanges OpenID Connect tokens (%sjwt or id_token), and not %q", tokenTypePrefix, kind)
		return "sts: token type " + kind
	}
	if field("actor_token", "actorToken") != "" {
		writeOAuthError(w, "invalid_request", "Nimbus does not serve identity delegation with an actor token")
		return "sts: actor token"
	}
	scope := field("scope", "scope")
	if scope == "" {
		writeOAuthError(w, "invalid_request", "the scope is required")
		return "sts: no scope"
	}
	caller, why := s.exchange(r.Context(), field("audience", "audience"), field("subject_token", "subjectToken"))
	if why != nil {
		writeOAuthError(w, why.code, "%s", why.text)
		return "sts: " + why.text
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":      s.mintToken(mintedToken{Member: caller, Scope: scope, Expires: time.Now().Add(tokenLifetime)}),
		"issued_token_type": tokenTypePrefix + "access_token",
		"token_type":        "Bearer",
		"expires_in":        int(tokenLifetime.Seconds()),
	})
	return ""
}

func (s *Server) introspect(token string) map[string]any {
	held, ok := s.tokens.get(token)
	if !ok || !s.poolWorks(held.Member) {
		return map[string]any{"active": false}
	}
	return map[string]any{"active": true, "scope": held.Scope, "exp": held.Expires.Unix(),
		"iss": "https://sts.googleapis.com/", "username": shownCaller(held.Member)}
}

type stsError struct{ code, text string }

func refuseToken(format string, args ...any) *stsError {
	return &stsError{"invalid_grant", fmt.Sprintf(format, args...)}
}

// exchange decides who a token of a provider is, or why it is nobody.
func (s *Server) exchange(ctx context.Context, audience, token string) (caller string, why *stsError) {
	name, ok := strings.CutPrefix(audience, "//iam.googleapis.com/")
	name = strings.Replace(name, "projects/"+s.cfg.ProjectID+"/", "projects/"+DefaultProjectNumber+"/", 1)
	pool, id, both := strings.Cut(strings.TrimPrefix(name, poolParent), "/providers/")
	if !ok || !both || !strings.HasPrefix(name, poolParent) || strings.Contains(id, "/") {
		return "", &stsError{"invalid_request", "Invalid value for audience. It is the full resource name of the provider, " + poolRoot + "{pool}/providers/{provider}"}
	}
	provider, aerr := s.loadPool(name)
	if aerr != nil || provider["state"] != "ACTIVE" || provider["disabled"] == true || !s.poolWorks("principal:"+poolRoot+pool+"/") {
		return "", &stsError{"invalid_target", "The target service indicated by the audience parameters is invalid. This might either be because the pool or provider is disabled or deleted or because it doesn't exist."}
	}
	claims, why := s.verifyExternal(ctx, mapOf(provider["oidc"]), name, token)
	if why != nil {
		return "", why
	}
	return mapIdentity(provider, pool, claims)
}

// verifyExternal checks a provider's token and answers what it says.
func (s *Server) verifyExternal(ctx context.Context, oidc map[string]any, name, token string) (map[string]any, *stsError) {
	parts := strings.Split(token, ".")
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if len(parts) != 3 || decodeJWTPart(parts[0], &header) != nil {
		return nil, refuseToken("the subject token is not a JWT")
	}
	claims, err := claimsOf(parts[1])
	if err != nil {
		return nil, refuseToken("the subject token's claims cannot be read: %v", err)
	}
	issuer := str(oidc["issuerUri"])
	if str(claims["iss"]) != issuer {
		return nil, refuseToken("The issuer in ID Token %s does not match the expected ones: %s", str(claims["iss"]), issuer)
	}
	var keys map[string]crypto.PublicKey
	if uploaded := str(oidc["jwksJson"]); uploaded != "" {
		keys, err = readKeySet([]byte(uploaded))
	} else {
		keys, err = s.issuerKeys(ctx, issuer)
	}
	if err != nil {
		return nil, refuseToken("Error connecting to the given credential's issuer: %v", err)
	}
	key := keys[header.Kid]
	if key == nil {
		return nil, refuseToken("the issuer has no key %q", header.Kid)
	}
	if !signatureHolds(key, header.Alg, parts) {
		return nil, refuseToken("the signature of the subject token does not verify")
	}

	now := time.Now()
	issued, hasIssued := claims["iat"].(int64)
	expires, hasExpires := claims["exp"].(int64)
	switch {
	case !hasIssued || !hasExpires:
		return nil, refuseToken("the subject token needs an iat and an exp")
	case !now.Before(time.Unix(expires, 0)):
		return nil, refuseToken("ID Token issued at %d is stale to sign-in.", issued)
	case now.Before(time.Unix(issued, 0)):
		return nil, refuseToken("the subject token was issued in the future")
	case now.Sub(time.Unix(issued, 0)) > 24*time.Hour:
		return nil, refuseToken("the subject token was issued more than 24 hours ago")
	}
	allowed := stringList(oidc["allowedAudiences"])
	if len(allowed) == 0 {
		allowed = []string{"//iam.googleapis.com/" + name, "https://iam.googleapis.com/" + name}
	}
	audiences := stringList(claims["aud"])
	if one := str(claims["aud"]); one != "" {
		audiences = []string{one}
	}
	for _, a := range audiences {
		if contains(allowed, a) {
			return claims, nil
		}
	}
	return nil, refuseToken("The audience in ID Token [%s] does not match the expected audience.", strings.Join(audiences, ", "))
}

// claimsOf keeps a whole number whole, whatever its size.
func claimsOf(part string) (map[string]any, error) {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var claims map[string]any
	if err := d.Decode(&claims); err != nil {
		return nil, err
	}
	plain, _ := plainNumbers(claims).(map[string]any)
	return plain, nil
}

func plainNumbers(v any) any {
	switch v := v.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		f, _ := v.Float64()
		return f
	case []any:
		for i := range v {
			v[i] = plainNumbers(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = plainNumbers(v[k])
		}
	}
	return v
}

func signatureHolds(key crypto.PublicKey, alg string, parts []string) bool {
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	// The algorithm is the key's and not the token's to choose.
	switch key := key.(type) {
	case *rsa.PublicKey:
		return alg == "RS256" && rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) == nil
	case *ecdsa.PublicKey:
		return alg == "ES256" && len(sig) == 64 &&
			ecdsa.Verify(key, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	}
	return false
}

// readKeySet reads a JSON Web Key Set's RSA and P-256 keys.
func readKeySet(raw []byte) (map[string]crypto.PublicKey, error) {
	var set struct {
		Keys []struct{ Kty, Kid, Use, N, E, Crv, X, Y string }
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, err
	}
	number := func(s string) *big.Int {
		b, _ := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
		return new(big.Int).SetBytes(b)
	}
	out := map[string]crypto.PublicKey{}
	for _, k := range set.Keys {
		switch {
		case k.Use != "" && k.Use != "sig":
		case k.Kty == "RSA":
			n, e := number(k.N), number(k.E)
			if n.BitLen() < 2048 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 {
				return nil, fmt.Errorf("the RSA key %q is not one of at least 2048 bits", k.Kid)
			}
			out[k.Kid] = &rsa.PublicKey{N: n, E: int(e.Int64())}
		case k.Kty == "EC" && k.Crv == "P-256":
			x, y := number(k.X), number(k.Y)
			point := make([]byte, 65)
			point[0] = 4
			if x.BitLen() > 256 || y.BitLen() > 256 {
				return nil, fmt.Errorf("the EC key %q is not on its curve", k.Kid)
			}
			x.FillBytes(point[1:33])
			y.FillBytes(point[33:])
			key := &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}
			if _, err := key.ECDH(); err != nil {
				return nil, fmt.Errorf("the EC key %q is not on its curve", k.Kid)
			}
			out[k.Kid] = key
		}
	}
	if len(out) == 0 {
		return nil, errors.New("it has no RSA or P-256 key for signatures")
	}
	return out, nil
}

// issuerKeys asks an issuer for its keys, as OpenID Connect Discovery says. It
// has to be on this machine: Nimbus does not go out to the internet, and a
// provider elsewhere is given its keys with jwksJson.
func (s *Server) issuerKeys(ctx context.Context, issuer string) (map[string]crypto.PublicKey, error) {
	raw, err := s.fetchLocal(ctx, strings.TrimSuffix(issuer, "/")+"/.well-known/openid-configuration")
	if err != nil {
		return nil, err
	}
	var found struct {
		Issuer string `json:"issuer"`
		Keys   string `json:"jwks_uri"`
	}
	if err := json.Unmarshal(raw, &found); err != nil {
		return nil, err
	}
	if found.Issuer != issuer {
		return nil, fmt.Errorf("the document at %s names the issuer %s", issuer, found.Issuer)
	}
	if raw, err = s.fetchLocal(ctx, found.Keys); err != nil {
		return nil, err
	}
	return readKeySet(raw)
}

func (s *Server) fetchLocal(ctx context.Context, address string) ([]byte, error) {
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	if pem, err := os.ReadFile(s.cfg.CAFile); err == nil {
		roots.AppendCertsFromPEM(pem)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	if req.URL.Scheme != "https" {
		return nil, fmt.Errorf("%s is not an https URL", address)
	}
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots}, DialContext: dialLocal},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", address, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// dialLocal connects to this machine and to nothing else, whatever a name
// resolves to at the moment it is asked.
func dialLocal(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	err = fmt.Errorf("Nimbus asks only issuers on this machine for their keys, and %s is not on it. Give the provider its keys in oidc.jwksJson", host)
	for _, a := range addrs {
		if !a.IP.IsLoopback() {
			continue
		}
		var conn net.Conn
		if conn, err = (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port)); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

// mapIdentity applies a provider's attribute mapping and condition.
func mapIdentity(provider map[string]any, pool string, claims map[string]any) (caller string, why *stsError) {
	google, custom := map[string]any{}, map[string]any{}
	attributes := map[string]string{}
	var groups []string
	size := 0
	for key, source := range mapOf(provider["attributeMapping"]) {
		e, err := cel.ParseDynamic(str(source), "assertion")
		if err != nil {
			return "", refuseToken("The mapping of %s cannot be read: %v", key, err)
		}
		v, err := e.Eval(map[string]any{"assertion": claims})
		if err != nil {
			return "", refuseToken("The mapped attribute '%s' could not be evaluated: %v", key, err)
		}
		texts := stringList(v)
		if key != "google.groups" {
			one, ok := v.(string)
			if !ok {
				return "", refuseToken("The mapped attribute '%s' must be of type STRING.", key)
			}
			texts = []string{one}
		} else if list, ok := v.([]any); !ok || len(list) != len(texts) {
			return "", refuseToken("The mapped attribute '%s' must be a list of strings.", key)
		}
		for _, text := range texts {
			size += len(text)
			if strings.ContainsAny(text, "\r\n") {
				return "", refuseToken("The mapped attribute '%s' holds a line break.", key)
			}
		}
		space, name, _ := strings.Cut(key, ".")
		switch {
		case key == "google.groups":
			groups = texts
			google[name] = v
		case space == "google":
			google[name] = v
		default:
			custom[name], attributes[name] = v, texts[0]
		}
	}
	subject := str(google["subject"])
	if subject == "" || len(subject) > 127 {
		return "", refuseToken("The mapped attribute 'google.subject' must have 1 to 127 bytes.")
	}
	if size > 8<<10 {
		return "", refuseToken("The mapped attributes have more than 8 KB.")
	}
	if source := str(provider["attributeCondition"]); source != "" {
		e, err := cel.ParseDynamic(source, "assertion", "google", "attribute")
		var v any
		if err == nil {
			v, err = e.Eval(map[string]any{"assertion": claims, "google": google, "attribute": custom})
		}
		if err != nil || v != true {
			return "", &stsError{"unauthorized_client", "The given credential is rejected by the attribute condition."}
		}
	}
	return federatedCaller(pool, subject, groups, attributes), nil
}
