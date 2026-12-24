package gcp

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	poolsAt    = "/v1/projects/nimbus-local/locations/global/workloadIdentityPools"
	poolNumber = "projects/100000000001/locations/global/workloadIdentityPools/"
	myProvider = "//iam.googleapis.com/" + poolNumber + "my-pool/providers/my-idp"
	mySet      = "principalSet:" + "//iam.googleapis.com/" + poolNumber + "my-pool/"
	idp        = "https://idp.example.com"
)

// issuer is an identity provider: an RSA key and an EC one.
type issuer struct {
	rsa *rsa.PrivateKey
	ec  *ecdsa.PrivateKey
}

func newIssuer(t *testing.T) issuer {
	t.Helper()
	r, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	e, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return issuer{r, e}
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (i issuer) jwks() string {
	x, y := make([]byte, 32), make([]byte, 32)
	i.ec.X.FillBytes(x)
	i.ec.Y.FillBytes(y)
	return fmt.Sprintf(`{"keys":[{"kty":"RSA","alg":"RS256","use":"sig","kid":"r","n":%q,"e":"AQAB"},{"kty":"EC","crv":"P-256","kid":"e","x":%q,"y":%q},{"kty":"RSA","use":"enc","kid":"other","n":"AA","e":"AQAB"}]}`,
		b64url(i.rsa.N.Bytes()), b64url(x), b64url(y))
}

// token signs claims, with what an ordinary token has filled in.
func (i issuer) token(t *testing.T, alg, kid string, change map[string]any) string {
	t.Helper()
	claims := map[string]any{"iss": idp, "sub": "repo:octo/web", "aud": myProvider, "iat": time.Now().Unix() - 5, "exp": time.Now().Unix() + 600,
		"repository": "octo/web", "groups": []string{"dev", "ops"}, "admin": true}
	for k, v := range change {
		if claims[k] = v; v == nil {
			delete(claims, k)
		}
	}
	h, _ := json.Marshal(map[string]any{"alg": alg, "kid": kid})
	c, _ := json.Marshal(claims)
	text := b64url(h) + "." + b64url(c)
	sum := sha256.Sum256([]byte(text))
	var sig []byte
	if kid == "e" {
		r, s, err := ecdsa.Sign(rand.Reader, i.ec, sum[:])
		if err != nil {
			t.Fatal(err)
		}
		sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	} else {
		var err error
		if sig, err = rsa.SignPKCS1v15(rand.Reader, i.rsa, crypto.SHA256, sum[:]); err != nil {
			t.Fatal(err)
		}
	}
	return text + "." + b64url(sig)
}

// federate makes the pool my-pool and its provider my-idp.
func federate(t *testing.T, s *Server, i issuer, more string) {
	t.Helper()
	must(t, s, "POST", poolsAt+"?workloadIdentityPoolId=my-pool", `{"displayName":"Mine"}`)
	keys, _ := json.Marshal(i.jwks())
	must(t, s, "POST", poolsAt+"/my-pool/providers?workloadIdentityPoolProviderId=my-idp",
		`{"oidc":{"issuerUri":"`+idp+`","jwksJson":`+string(keys)+`},"attributeMapping":{"google.subject":"assertion.sub","google.groups":"assertion.groups","attribute.repository":"assertion.repository"}`+more+`}`)
}

// swap exchanges a token the way google-auth does.
func swap(t *testing.T, s *Server, token string, change map[string]string) (int, map[string]any) {
	t.Helper()
	form := url.Values{"grant_type": {exchangeGrant}, "audience": {myProvider}, "scope": {cloudPlatform},
		"requested_token_type": {tokenTypePrefix + "access_token"}, "subject_token": {token}, "subject_token_type": {tokenTypePrefix + "jwt"}}
	for k, v := range change {
		form.Set(k, v)
	}
	r := httptest.NewRequest("POST", stsTokenPath, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	var doc map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &doc)
	return rec.Code, doc
}

func TestAFederatedIdentity(t *testing.T) {
	s := newEnforcingServerWithKey(t)
	i := newIssuer(t)
	federate(t, s, i, `,"attributeCondition":"assertion.admin == true && google.subject.startsWith('repo:') && 'dev' in google.groups && attribute.repository != 'octo/bad'"`)
	must(t, s, "POST", "/storage/v1/b?project=nimbus-local", `{"name":"demo",`+uniform+`}`)
	get := func(token string) int { code, _ := gcpAs(t, s, token, "GET", "/storage/v1/b/demo/o", ""); return code }
	code, doc := swap(t, s, i.token(t, "RS256", "r", nil), nil)
	token := str(doc["access_token"])
	if code != 200 || !strings.HasPrefix(token, "ya29.") || doc["issued_token_type"] != tokenTypePrefix+"access_token" || doc["token_type"] != "Bearer" || doc["expires_in"] != 3600.0 {
		t.Fatalf("exchanged: %d %v", code, doc)
	}
	for _, member := range []string{
		"principal:" + strings.TrimPrefix(mySet, "principalSet:") + "subject/repo:octo/web", mySet + "*", mySet + "group/ops", mySet + "attribute.repository/octo/web",
	} {
		setProject(t, s)
		if code := get(token); code != 403 {
			t.Fatalf("with no role: %d", code)
		}
		setProject(t, s, `{"role":"roles/storage.objectViewer","members":["`+member+`"]}`)
		if code := get(token); code != 200 {
			t.Errorf("a role for %s: %d", member, code)
		}
	}
	for _, member := range []string{
		"principal:" + strings.TrimPrefix(mySet, "principalSet:") + "subject/repo:octo/WEB", mySet + "group/other", mySet + "attribute.repository/octo", strings.Replace(mySet, "my-pool", "my-pool2", 1) + "*", mySet + "subject/repo:octo/web",
	} {
		setProject(t, s, `{"role":"roles/storage.objectViewer","members":["`+member+`"]}`)
		if code := get(token); code != 403 {
			t.Errorf("a role for %s: %d", member, code)
		}
	}
	if _, body := gcpAs(t, s, token, "GET", "/storage/v1/b/demo/o", ""); strings.Contains(body, "principalSet") {
		t.Errorf("the refusal lists its sets: %s", body)
	}
	if code, body := gcpAs(t, s, "", "POST", "/v1/projects/nimbus-local:setIamPolicy", `{"policy":{"bindings":[{"role":"roles/viewer","members":["`+strings.Replace(mySet, "100000000001", "nimbus-local", 1)+`*"]}]}}`); code != 400 {
		t.Errorf("a member with the project's ID: %d %s", code, body)
	}

	// It may act as a service account that says so.
	robot := makeSA(t, s, "robot")
	setProject(t, s, `{"role":"roles/storage.objectViewer","members":["serviceAccount:`+robot+`"]}`)
	if code, _ := ask(t, s, token, robot, "generateAccessToken", `{"scope":["`+cloudPlatform+`"]}`); code != 403 {
		t.Errorf("impersonating with no role: %d", code)
	}
	grantOn(t, s, robot, "roles/iam.workloadIdentityUser", mySet+"attribute.repository/octo/web")
	_, doc = ask(t, s, token, robot, "generateAccessToken", `{"scope":["`+cloudPlatform+`"]}`)
	if code := get(str(doc["accessToken"])); code != 200 {
		t.Errorf("as the account: %d", code)
	}

	// The JSON spelling, the other key, and the tokens it is told about.
	body, _ := json.Marshal(map[string]any{"grantType": exchangeGrant, "audience": strings.Replace(myProvider, "100000000001", "nimbus-local", 1), "scope": "https://www.googleapis.com/auth/pubsub",
		"requestedTokenType": tokenTypePrefix + "access_token", "subjectToken": i.token(t, "ES256", "e", nil), "subjectTokenType": tokenTypePrefix + "id_token"})
	code, out := gcpAs(t, s, "", "POST", stsTokenPath, string(body))
	var second map[string]any
	_ = json.Unmarshal([]byte(out), &second)
	if code != 200 {
		t.Fatalf("as JSON, with ES256: %d %s", code, out)
	}
	setProject(t, s, `{"role":"roles/storage.objectViewer","members":["`+mySet+`*"]}`)
	if code := get(str(second["access_token"])); code != 403 {
		t.Errorf("outside its scope: %d", code)
	}
	about := func(token string) map[string]any {
		_, out := gcpAs(t, s, "", "POST", stsIntrospectPath, "token="+url.QueryEscape(token))
		var doc map[string]any
		_ = json.Unmarshal([]byte(out), &doc)
		return doc
	}
	if doc := about(token); doc["active"] != true || doc["username"] != "principal:"+strings.TrimPrefix(mySet, "principalSet:")+"subject/repo:octo/web" {
		t.Errorf("introspected: %v", doc)
	}

	// Its pool switches it off, and on again.
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"PATCH", "/my-pool?updateMask=disabled", `{"disabled":true}`, 403}, {"PATCH", "/my-pool?updateMask=disabled", `{}`, 200}, {"DELETE", "/my-pool", ``, 403}, {"POST", "/my-pool:undelete", ``, 200}, {"PATCH", "/my-pool/providers/my-idp?updateMask=disabled", `{"disabled":true}`, 200},
	} {
		must(t, s, c.method, poolsAt+c.path, c.body)
		if code := get(token); code != c.want || about(token)["active"] != (c.want == 200) {
			t.Errorf("after %s %s: %d", c.method, c.path, code)
		}
	}
	if code, doc := swap(t, s, i.token(t, "RS256", "r", nil), nil); code != 400 || doc["error"] != "invalid_target" {
		t.Errorf("a provider that is disabled: %d %v", code, doc)
	}
}

func TestTokensAProviderDoesNotTake(t *testing.T) {
	s := newTestServer(t)
	i, stranger := newIssuer(t), newIssuer(t)
	federate(t, s, i, `,"attributeCondition":"assertion.admin == true"`)
	now := time.Now().Unix()
	good := i.token(t, "RS256", "r", nil)
	parts := strings.Split(good, ".")
	none := b64url([]byte(`{"alg":"none","kid":"r"}`)) + "." + parts[1] + "."
	for what, token := range map[string]string{
		"no token": "", "nonsense": "a.b.c", "alg none": none, "a stranger's": stranger.token(t, "RS256", "r", nil), "a stranger's EC": stranger.token(t, "ES256", "e", nil), "an unknown key": i.token(t, "RS256", "x", nil),
		"another algorithm": i.token(t, "HS256", "r", nil), "RS256 said of an EC key": i.token(t, "RS256", "e", nil), "another issuer": i.token(t, "RS256", "r", map[string]any{"iss": idp + "/"}), "no issuer": i.token(t, "RS256", "r", map[string]any{"iss": nil}),
		"altered":          parts[0] + "." + b64url([]byte(`{"iss":"`+idp+`","sub":"root"}`)) + "." + parts[2],
		"another audience": i.token(t, "RS256", "r", map[string]any{"aud": "x"}), "no audience": i.token(t, "RS256", "r", map[string]any{"aud": nil}),
		"expired": i.token(t, "RS256", "r", map[string]any{"exp": now - 1}), "no expiry": i.token(t, "RS256", "r", map[string]any{"exp": nil}), "from the future": i.token(t, "RS256", "r", map[string]any{"iat": now + 100}),
		"too old": i.token(t, "RS256", "r", map[string]any{"iat": now - 86500}), "no iat": i.token(t, "RS256", "r", map[string]any{"iat": nil}),
		"the condition says no": i.token(t, "RS256", "r", map[string]any{"admin": false}), "the condition has no answer": i.token(t, "RS256", "r", map[string]any{"admin": nil}),
		"no subject": i.token(t, "RS256", "r", map[string]any{"sub": nil}), "an empty subject": i.token(t, "RS256", "r", map[string]any{"sub": ""}), "a long subject": i.token(t, "RS256", "r", map[string]any{"sub": strings.Repeat("a", 128)}), "a line break": i.token(t, "RS256", "r", map[string]any{"sub": "a\nprincipalSet:b"}),
		"a subject that is a number": i.token(t, "RS256", "r", map[string]any{"sub": 7}), "groups that are no list": i.token(t, "RS256", "r", map[string]any{"groups": "dev"}), "a group that is a number": i.token(t, "RS256", "r", map[string]any{"groups": []any{1}}),
		"too much": i.token(t, "RS256", "r", map[string]any{"repository": strings.Repeat("a", 9000)}),
	} {
		if code, doc := swap(t, s, token, nil); code != 400 || str(doc["error_description"]) == "" || doc["access_token"] != nil {
			t.Errorf("%s: %d %v", what, code, doc)
		}
	}
	for field, bad := range map[string]string{
		"grant_type": jwtBearer, "requested_token_type": "", "subject_token_type": "urn:ietf:params:aws:token-type:aws4_request", "scope": "", "actor_token": "x", "audience": "//iam.googleapis.com/" + poolNumber + "my-pool",
	} {
		if code, doc := swap(t, s, good, map[string]string{field: bad}); code != 400 {
			t.Errorf("%s %q: %d %v", field, bad, code, doc)
		}
	}
	for _, audience := range []string{myProvider + "2", strings.TrimPrefix(myProvider, "//iam.googleapis.com/"), myProvider + "/x", ""} {
		if code, _ := swap(t, s, good, map[string]string{"audience": audience}); code != 400 {
			t.Errorf("exchanged for %q: %d", audience, code)
		}
	}
	for method, body := range map[string]string{"GET": "", "POST": "{"} {
		if code, _ := gcpAs(t, s, "", method, stsTokenPath, body); code != 400 {
			t.Errorf("%s %q: %d", method, body, code)
		}
	}
	// Audiences of its own replace the default one.
	must(t, s, "PATCH", poolsAt+"/my-pool/providers/my-idp?updateMask=oidc.allowedAudiences", `{"oidc":{"allowedAudiences":["mine"]}}`)
	for aud, want := range map[string]int{myProvider: 400, "mine": 200} {
		if code, doc := swap(t, s, i.token(t, "RS256", "r", map[string]any{"aud": aud}), nil); code != want {
			t.Errorf("audience %s: %d %v", aud, code, doc)
		}
	}
	if code, _ := swap(t, s, i.token(t, "RS256", "r", map[string]any{"aud": []string{"x", "mine"}}), nil); code != 200 {
		t.Errorf("one of two audiences: %d", code)
	}
}

func TestPools(t *testing.T) {
	s := newTestServer(t)
	i := newIssuer(t)
	op := must(t, s, "POST", poolsAt+"?workloadIdentityPoolId=my-pool", `{"displayName":"Mine","state":"DELETED"}`)
	pool := mapOf(op["response"])
	if op["done"] != true || pool["name"] != poolNumber+"my-pool" || pool["state"] != "ACTIVE" || pool["displayName"] != "Mine" {
		t.Errorf("created: %v", op)
	}
	if again := must(t, s, "GET", "/v1/"+str(op["name"]), ""); again["done"] != true {
		t.Errorf("the operation: %v", again)
	}
	if got := must(t, s, "GET", "/v1/"+poolNumber+"my-pool", ""); got["name"] != pool["name"] || got["@type"] != nil {
		t.Errorf("by its number: %v", got)
	}
	keys, _ := json.Marshal(i.jwks())
	const subject = `"attributeMapping":{"google.subject":"assertion.sub"}`
	provider := func(id, body string) (int, string) {
		return gcpAs(t, s, "", "POST", poolsAt+"/my-pool/providers?workloadIdentityPoolProviderId="+id, body)
	}
	oidc := `"oidc":{"issuerUri":"` + idp + `","jwksJson":` + string(keys) + `}`
	if code, body := provider("my-idp", `{`+oidc+`,`+subject+`}`); code != 200 || !strings.Contains(body, poolNumber+"my-pool/providers/my-idp/operations/") {
		t.Errorf("a provider: %d %s", code, body)
	} else {
		var op map[string]any
		_ = json.Unmarshal([]byte(body), &op)
		must(t, s, "GET", "/v1/"+str(op["name"]), "")
	}
	short, _ := rsa.GenerateKey(rand.Reader, 1024)
	off := b64url(make([]byte, 32))
	many := make([]string, 53)
	for n := range many {
		many[n] = fmt.Sprintf(`"attribute.a%d":"assertion.sub"`, n)
	}
	for _, bad := range []string{
		`{` + subject + `}`, `{` + oidc + `}`, `{"oidc":{"issuerUri":"http://x"},` + subject + `}`, `{"oidc":{"issuerUri":"https://"},` + subject + `}`, `{"oidc":{"issuerUri":"https://x?a=b"},` + subject + `}`, `{"oidc":{"issuerUri":"https://x#a"},` + subject + `}`,
		`{"aws":{"accountId":"1"},` + subject + `}`, `{"saml":{"idpMetadataXml":"x"},` + subject + `}`, `{"x509":{"trustStore":{"a":1}},` + subject + `}`,
		`{"oidc":{"issuerUri":"https://x","jwksJson":"{"},` + subject + `}`, `{"oidc":{"issuerUri":"https://x","jwksJson":"{\"keys\":[]}"},` + subject + `}`,
		`{"oidc":{"issuerUri":"https://x","jwksJson":"{\"keys\":[{\"kty\":\"RSA\",\"kid\":\"a\",\"e\":\"AQAB\",\"n\":\"` + b64url(short.N.Bytes()) + `\"}]}"},` + subject + `}`,
		`{"oidc":{"issuerUri":"https://x","jwksJson":"{\"keys\":[{\"kty\":\"RSA\",\"kid\":\"a\",\"e\":\"AQ\",\"n\":\"` + b64url(i.rsa.N.Bytes()) + `\"}]}"},` + subject + `}`,
		`{"oidc":{"issuerUri":"https://x","jwksJson":"{\"keys\":[{\"kty\":\"EC\",\"crv\":\"P-256\",\"x\":\"` + off + `\",\"y\":\"` + off + `\"}]}"},` + subject + `}`,
		`{"oidc":{"issuerUri":"https://x","jwksJson":"{\"keys\":[{\"kty\":\"EC\",\"crv\":\"P-256\",\"x\":\"` + off + `AAAA\",\"y\":\"` + strings.Repeat("_", 48) + `\"}]}"},` + subject + `}`,
		`{"oidc":{"issuerUri":"https://x","allowedAudiences":["a","a","a","a","a","a","a","a","a","a","a"]},` + subject + `}`, `{"oidc":{"issuerUri":"https://x","allowedAudiences":["` + strings.Repeat("a", 257) + `"]},` + subject + `}`,
		`{` + oidc + `,"attributeMapping":{"google.subject":"assertion.sub","attribute.Repo":"assertion.sub"}}`, `{` + oidc + `,"attributeMapping":{"google.subject":"assertion.sub","google.email":"assertion.sub"}}`, `{` + oidc + `,"attributeMapping":{"google.subject":"other.sub"}}`,
		`{` + oidc + `,"attributeMapping":{"google.subject":"assertion.sub",` + strings.Join(many, ",") + `}}`, `{` + oidc + `,"attributeMapping":{"google.subject":"assertion.` + strings.Repeat("a", 2048) + `"}}`,
		`{` + oidc + `,` + subject + `,"attributeCondition":"assertion.sub.foo()"}`, `{` + oidc + `,` + subject + `,"attributeCondition":"assertion.` + strings.Repeat("a", 4096) + `"}`, `{` + oidc + `,` + subject + `,"displayName":"` + strings.Repeat("a", 33) + `"}`,
	} {
		if code, body := provider("bad-one", bad); code != 400 {
			t.Errorf("a provider of %.200s: %d %s", bad, code, body)
		}
	}
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "?workloadIdentityPoolId=my-pool", `{}`, 409}, {"POST", "?workloadIdentityPoolId=abc", `{}`, 400}, {"POST", "?workloadIdentityPoolId=My-pool", `{}`, 400}, {"POST", "?workloadIdentityPoolId=gcp-pool", `{}`, 400}, {"POST", "", `{}`, 400},
		{"POST", "?workloadIdentityPoolId=pool-2", `{"mode":"TRUST_DOMAIN"}`, 400}, {"POST", "?workloadIdentityPoolId=pool-2", `{"inlineTrustConfig":{"a":1}}`, 400}, {"POST", "?workloadIdentityPoolId=pool-2", `{"description":"` + strings.Repeat("a", 257) + `"}`, 400},
		{"PATCH", "/my-pool?updateMask=state", `{}`, 400}, {"PATCH", "/my-pool", `{}`, 400}, {"PATCH", "/none?updateMask=disabled", `{}`, 404}, {"PATCH", "/my-pool?updateMask=displayName", `{"displayName":"` + strings.Repeat("a", 33) + `"}`, 400}, {"PATCH", "/my-pool/providers/my-idp?updateMask=oidc", `{}`, 400},
		{"GET", "/none", ``, 404}, {"DELETE", "/none", ``, 404}, {"POST", "/my-pool:undelete", ``, 400}, {"GET", "/none/providers", ``, 404}, {"POST", "/none/providers?workloadIdentityPoolProviderId=abcd", `{}`, 404}, {"GET", "/my-pool/x", ``, 404}, {"GET", "/my-pool/operations/none", ``, 404}, {"POST", "/my-pool", ``, 404}, {"GET", "?pageSize=x", ``, 400},
	} {
		if code, body := gcpAs(t, s, "", c.method, poolsAt+c.path, c.body); code != c.want {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	for path, want := range map[string]int{strings.Replace(poolsAt, "global", "us-central1", 1): 400, strings.Replace(poolsAt, "nimbus-local", "other", 1): 404} {
		if code, _ := gcpAs(t, s, "", "GET", path, ""); code != want {
			t.Errorf("%s: %d", path, code)
		}
	}

	names := func(path, field string) string {
		var out []string
		for _, v := range must(t, s, "GET", poolsAt+path, "")[field].([]any) {
			out = append(out, lastSegment(str(mapOf(v)["name"])))
		}
		return strings.Join(out, " ")
	}
	must(t, s, "POST", poolsAt+"?workloadIdentityPoolId=pool-2", ``)
	must(t, s, "DELETE", poolsAt+"/pool-2", ``)
	if a, b, c, d := names("", "workloadIdentityPools"), names("?showDeleted=true", "workloadIdentityPools"), names("/my-pool/providers", "workloadIdentityPoolProviders"), names("/pool-2/providers", "workloadIdentityPoolProviders"); a != "my-pool" || b != "my-pool pool-2" || c != "my-idp" || d != "" {
		t.Errorf("lists: %q %q %q %q", a, b, c, d)
	}
	if page := must(t, s, "GET", poolsAt+"?showDeleted=true&pageSize=1", ""); names("?showDeleted=true&pageToken="+str(page["nextPageToken"]), "workloadIdentityPools") != "pool-2" {
		t.Errorf("pages: %v", page)
	}
	gone := must(t, s, "GET", poolsAt+"/pool-2", "")
	if at, _ := parsedTime(gone["expireTime"]); gone["state"] != "DELETED" || time.Until(at) < 29*day {
		t.Errorf("deleted: %v", gone)
	}
	for path, want := range map[string]int{"?workloadIdentityPoolId=pool-2": 409, "/pool-2/providers?workloadIdentityPoolProviderId=abcd": 400} {
		if code, _ := gcpAs(t, s, "", "POST", poolsAt+path, map[int]string{409: `{}`, 400: `{` + oidc + `,` + subject + `}`}[want]); code != want {
			t.Errorf("%s of a deleted pool: %d", path, code)
		}
	}
	if code, _ := gcpAs(t, s, "", "DELETE", poolsAt+"/pool-2", ""); code != 400 {
		t.Errorf("deleting it twice: %d", code)
	}
	s.sweepPools(time.Now().Add(29 * day))
	must(t, s, "GET", poolsAt+"/pool-2", "")
	s.sweepPools(time.Now().Add(31 * day))
	if code, _ := gcpAs(t, s, "", "GET", poolsAt+"/pool-2", ""); code != 404 {
		t.Errorf("after thirty days: %d", code)
	}
	must(t, s, "GET", poolsAt+"/my-pool", "")
	doc := mapOf(must(t, s, "PATCH", poolsAt+"/my-pool/providers/my-idp?updateMask=attributeMapping,description", `{"attributeMapping":{"google.subject":"'x' + assertion.sub"},"description":"d"}`)["response"])
	if mapOf(doc["attributeMapping"])["google.subject"] != "'x' + assertion.sub" || doc["description"] != "d" || mapOf(doc["oidc"])["issuerUri"] != idp {
		t.Errorf("patched: %v", doc)
	}
}

// An issuer on this machine is asked for its keys, over TLS it can prove.
func TestAnIssuerOnThisMachine(t *testing.T) {
	s := newTestServer(t)
	i := newIssuer(t)
	var says string
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			fmt.Fprintf(w, `{"issuer":%q,"jwks_uri":%q}`, says, srv.URL+"/keys")
		case "/keys":
			_, _ = w.Write([]byte(i.jwks()))
		case "/moved/.well-known/openid-configuration":
			http.Redirect(w, r, "/.well-known/openid-configuration", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	says = srv.URL
	federate(t, s, i, "")
	try := func(issuer string) (int, map[string]any) {
		must(t, s, "PATCH", poolsAt+"/my-pool/providers/my-idp?updateMask=oidc", `{"oidc":{"issuerUri":"`+issuer+`"}}`)
		return swap(t, s, i.token(t, "RS256", "r", map[string]any{"iss": issuer}), nil)
	}
	if code, doc := try(srv.URL); code != 400 {
		t.Errorf("with a certificate nobody vouches for: %d %v", code, doc)
	}
	s.cfg.CAFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(s.cfg.CAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, doc := try(srv.URL); code != 200 {
		t.Errorf("with one from the CA: %d %v", code, doc)
	}
	for issuer, why := range map[string]string{srv.URL + "/moved": "answered 302", srv.URL + "/none": "answered 404", "https://192.0.2.1": "only issuers on this machine"} {
		if code, doc := try(issuer); code != 400 || !strings.Contains(str(doc["error_description"]), why) {
			t.Errorf("%s: %d %v", issuer, code, doc)
		}
	}
	says = "https://other"
	if code, doc := try(srv.URL); code != 400 || !strings.Contains(str(doc["error_description"]), "names the issuer") {
		t.Errorf("a document of another issuer: %d %v", code, doc)
	}
	if _, err := s.fetchLocal(t.Context(), strings.Replace(srv.URL, "https", "http", 1)); err == nil {
		t.Error("keys were asked for without TLS")
	}
	if n := plainNumbers(json.Number("1.5")); n != 1.5 || new(big.Int).SetInt64(plainNumbers(json.Number("9007199254740993")).(int64)).String() != "9007199254740993" {
		t.Error("numbers changed")
	}
}
