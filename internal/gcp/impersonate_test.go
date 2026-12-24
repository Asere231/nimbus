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
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const cloudPlatform = "https://www.googleapis.com/auth/cloud-platform"

func credentials(account, verb string) string {
	return "/v1/projects/-/serviceAccounts/" + account + ":" + verb
}

func ask(t *testing.T, s *Server, member, account, verb, body string) (int, map[string]any) {
	t.Helper()
	code, out := gcpAs(t, s, member, "POST", credentials(account, verb), body)
	var doc map[string]any
	_ = json.Unmarshal([]byte(out), &doc)
	if code != 200 {
		doc = map[string]any{"error": out}
	}
	return code, doc
}

func grantOn(t *testing.T, s *Server, account, role, member string) {
	t.Helper()
	must(t, s, "POST", "/v1/projects/nimbus-local/serviceAccounts/"+account+":setIamPolicy", `{"policy":{"bindings":[{"role":"`+role+`","members":["`+member+`"]}]}}`)
}

func TestImpersonation(t *testing.T) {
	s := newEnforcingServerWithKey(t)
	app, robot := makeSA(t, s, "app"), makeSA(t, s, "robot")
	me := "serviceAccount:" + app
	must(t, s, "POST", "/storage/v1/b?project=nimbus-local", `{"name":"demo",`+uniform+`}`)
	setProject(t, s, `{"role":"roles/storage.objectViewer","members":["serviceAccount:`+robot+`"]}`)
	bodies := map[string]string{
		"generateAccessToken": `{"scope":["` + cloudPlatform + `"]}`, "generateIdToken": `{"audience":"me"}`,
		"signBlob": `{"payload":"aGk="}`, "signJwt": `{"payload":"{\"sub\":\"x\"}"}`,
	}
	for verb, body := range bodies {
		if code, doc := ask(t, s, me, robot, verb, body); code != 403 || !strings.Contains(str(doc["error"]), impersonationVerbs[verb]) {
			t.Errorf("%s without a role: %d %v", verb, code, doc)
		}
	}
	grantOn(t, s, robot, "roles/iam.serviceAccountTokenCreator", me)
	for verb, body := range bodies {
		if code, doc := ask(t, s, me, robot, verb, body); code != 200 {
			t.Errorf("%s with Token Creator: %d %v", verb, code, doc)
		}
	}
	if code, _ := ask(t, s, me, app, "signBlob", bodies["signBlob"]); code != 403 {
		t.Errorf("as an account it has no role on: %d", code)
	}
	var sa serviceAccount
	raw, _ := json.Marshal(must(t, s, "GET", "/v1/projects/nimbus-local/serviceAccounts/"+robot, ""))
	_ = json.Unmarshal(raw, &sa)
	if code, doc := ask(t, s, me, string(sa.UniqueID), "generateAccessToken", bodies["generateAccessToken"]); code != 200 {
		t.Errorf("by its unique id: %d %v", code, doc)
	}

	// The token is the other account's, with the scope and life asked for.
	list := func(token string) int { code, _ := gcpAs(t, s, token, "GET", "/storage/v1/b/demo/o", ""); return code }
	_, doc := ask(t, s, me, robot, "generateAccessToken", `{"scope":["`+cloudPlatform+`"],"lifetime":"300s"}`)
	expires, _ := parsedTime(doc["expireTime"])
	if left := time.Until(expires); left < 295*time.Second || left > 301*time.Second || list(str(doc["accessToken"])) != 200 || list(me) != 403 {
		t.Errorf("the token: %v, for %v", doc, left)
	}
	held, _ := s.tokens.get(str(doc["accessToken"]))
	if time.Until(held.Expires) > 301*time.Second {
		t.Errorf("it lives until %v", held.Expires)
	}
	_, doc = ask(t, s, me, robot, "generateAccessToken", `{"scope":["https://www.googleapis.com/auth/pubsub"]}`)
	if code := list(str(doc["accessToken"])); code != 403 {
		t.Errorf("outside its scope: %d", code)
	}

	// Who the ID token names, with and without the address.
	for include, want := range map[string]any{"false": nil, "true": robot} {
		_, doc := ask(t, s, me, robot, "generateIdToken", `{"audience":"me","includeEmail":`+include+`}`)
		var claims map[string]any
		_ = decodeJWTPart(strings.Split(str(doc["token"]), ".")[1], &claims)
		email, why := s.verifyIDToken(str(doc["token"]), func(aud string) bool { return aud == "me" })
		if claims["email"] != want || claims["sub"] != string(sa.UniqueID) || email != robot {
			t.Errorf("includeEmail %s: %v, read as %q %s", include, claims, email, why)
		}
	}

	for _, c := range [][2]string{
		{"generateAccessToken", `{}`}, {"generateAccessToken", `{"scope":["x"],"lifetime":"3601s"}`}, {"generateAccessToken", `{"scope":["x"],"lifetime":"0s"}`}, {"generateAccessToken", `{"scope":["x"],"lifetime":"1h"}`},
		{"generateIdToken", `{}`}, {"signBlob", `{}`}, {"signBlob", `{"payload":"%"}`}, {"signJwt", `{}`}, {"signJwt", `{"payload":"[]"}`}, {"signJwt", `{"payload":"null"}`}, {"signJwt", `{"payload":"{} {}"}`},
		{"signJwt", fmt.Sprintf(`{"payload":"{\"exp\":%d}"}`, time.Now().Unix()-10)}, {"signJwt", fmt.Sprintf(`{"payload":"{\"exp\":%d}"}`, time.Now().Add(12*time.Hour+time.Minute).Unix())}, {"signJwt", `{"payload":"{\"exp\":\"soon\"}"}`},
		{"signBlob", `{"payload":"aGk=","delegates":["` + app + `"]}`},
	} {
		if code, doc := ask(t, s, "", robot, c[0], c[1]); code != 400 {
			t.Errorf("%s %s: %d %v", c[0], c[1], code, doc)
		}
	}
	if code, _ := gcpAs(t, s, "", "POST", "/v1/projects/nimbus-local/serviceAccounts/"+robot+":signBlob", bodies["signBlob"]); code != 400 {
		t.Errorf("with a project in the name: %d", code)
	}
	if code, _ := ask(t, s, "", "none@nowhere", "signBlob", bodies["signBlob"]); code != 404 {
		t.Errorf("an account that is not there: %d", code)
	}
	must(t, s, "POST", "/v1/projects/nimbus-local/serviceAccounts/"+robot+":disable", "")
	if code, _ := ask(t, s, me, robot, "generateAccessToken", bodies["generateAccessToken"]); code != 400 {
		t.Errorf("one that is disabled: %d", code)
	}
	token := s.signIDToken(robot, "me", false)
	must(t, s, "DELETE", "/v1/projects/nimbus-local/serviceAccounts/"+robot, "")
	if email, why := s.verifyIDToken(token, func(string) bool { return true }); email != "" || why == "" {
		t.Errorf("an ID token of one that is gone names %q", email)
	}
}

func TestDelegation(t *testing.T) {
	s := newEnforcingServerWithKey(t)
	app, a, b, robot := makeSA(t, s, "app"), makeSA(t, s, "aaa"), makeSA(t, s, "bbb"), makeSA(t, s, "robot")
	const creator = "roles/iam.serviceAccountTokenCreator"
	chain := func(names ...string) int {
		for i := range names {
			names[i] = `"projects/-/serviceAccounts/` + names[i] + `"`
		}
		code, _ := ask(t, s, "serviceAccount:"+app, robot, "generateAccessToken", `{"scope":["x"],"delegates":[`+strings.Join(names, ",")+`]}`)
		return code
	}
	links := [][2]string{{a, app}, {b, a}, {robot, b}}
	for i, link := range links {
		if code := chain(a, b); code != 403 {
			t.Errorf("with %d of 3 links: %d", i, code)
		}
		grantOn(t, s, link[0], creator, "serviceAccount:"+link[1])
	}
	if code := chain(a, b); code != 200 {
		t.Errorf("the whole chain: %d", code)
	}
	for _, names := range [][]string{{b, a}, {b}, {a}, {}, {a, "none@x"}} {
		if code := chain(names...); code != 403 && code != 404 {
			t.Errorf("through %v: %d", names, code)
		}
	}
	s.cfg.EnforceIAM = false
	if code := chain(b, a); code != 200 {
		t.Errorf("when nothing is enforced: %d", code)
	}
	s.cfg.EnforceIAM = true
	// To act through an account is a permission of its own.
	grantOn(t, s, a, "roles/iam.workloadIdentityUser", "serviceAccount:"+app)
	if code := chain(a, b); code != 403 {
		t.Errorf("without implicitDelegation: %d", code)
	}
}

// What an account signs is checked as Google's own services check it, with the
// keys Nimbus publishes for it, and another account's key does not pass for it.
func TestASystemManagedKeySigns(t *testing.T) {
	s, kf := signedServer(t)
	robot, other := makeSA(t, s, "robot"), makeSA(t, s, "other")
	sign := func(account, payload string) (string, []byte) {
		_, doc := ask(t, s, "", account, "signBlob", `{"payload":"`+base64.StdEncoding.EncodeToString([]byte(payload))+`"}`)
		sig, _ := base64.StdEncoding.DecodeString(str(doc["signedBlob"]))
		return str(doc["keyId"]), sig
	}
	kid, sig := sign(robot, "hi")
	sum := sha256.Sum256([]byte("hi"))
	published := func(kind, account string) map[string]any {
		return must(t, s, "GET", "/service_accounts/v1/metadata/"+kind+"/"+account, "")
	}
	block, _ := pem.Decode([]byte(str(published("x509", robot)[kid])))
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || rsa.VerifyPKCS1v15(cert.PublicKey.(*rsa.PublicKey), crypto.SHA256, sum[:], sig) != nil {
		t.Errorf("with the published certificate: %v", err)
	}
	pub, err := rsaPublicFromPEM(str(published("raw", robot)[kid]))
	if err != nil || !pub.Equal(cert.PublicKey) {
		t.Errorf("the raw key: %v", err)
	}
	jwk := mapOf(published("jwk", robot)["keys"].([]any)[0])
	if n, _ := base64.RawURLEncoding.DecodeString(str(jwk["n"])); jwk["kid"] != kid || pub.N.Cmp(cert.PublicKey.(*rsa.PublicKey).N) != 0 || string(n) != string(pub.N.Bytes()) || jwk["e"] != "AQAB" {
		t.Errorf("the JWK: %v", jwk)
	}
	if must(t, s, "GET", "/robot/v1/metadata/x509/"+kf.ClientEmail, "")[kf.PrivateKeyID] == nil {
		t.Error("the address in a key file has not its key")
	}
	for path, want := range map[string]int{"/service_accounts/v1/metadata/x509/none": 404, "/service_accounts/v1/metadata/x/" + robot: 404, "/service_accounts/v1/metadata/x509": 404} {
		if code, _ := gcpAs(t, s, "", "GET", path, ""); code != want {
			t.Errorf("%s: %d", path, code)
		}
	}
	// It stays the same key, even when it is first asked for twice at once,
	// and nobody is shown its private half.
	ids := make([]string, 4)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() { defer wg.Done(); ids[i], _ = sign(other, "x") }()
	}
	wg.Wait()
	if again, _ := sign(robot, "x"); again != kid || ids[0] != ids[1] || ids[1] != ids[2] || ids[2] != ids[3] || ids[0] == kid || ids[0] == "" {
		t.Errorf("keys %q, %q and %v", kid, again, ids)
	}
	must(t, s, "PATCH", "/v1/projects/nimbus-local/serviceAccounts/"+robot, `{"serviceAccount":{"displayName":"r"},"updateMask":"displayName"}`)
	if again, _ := sign(robot, "x"); again != kid {
		t.Error("an update of the account changed its key")
	}
	for _, path := range []string{"", "/" + robot, "/" + robot + "/keys"} {
		if _, body := gcpAs(t, s, "", "GET", "/v1/projects/nimbus-local/serviceAccounts"+path, ""); strings.Contains(body, "SystemKey") || strings.Contains(body, `"key"`) {
			t.Errorf("%s shows the key: %s", path, body)
		}
	}

	// A signed JWT is an assertion the token endpoint takes.
	exchange := func(signer, issuer string) int {
		claims, _ := json.Marshal(fmt.Sprintf(`{"iss":%q,"scope":"x","aud":"y","exp":%d}`, issuer, time.Now().Add(time.Hour).Unix()))
		_, doc := ask(t, s, "", signer, "signJwt", `{"payload":`+string(claims)+`}`)
		code, _ := tokenRequest(t, s, url.Values{"grant_type": {jwtBearer}, "assertion": {str(doc["signedJwt"])}})
		return code
	}
	if code := exchange(robot, robot); code != 200 {
		t.Errorf("an assertion signed with signJwt: %d", code)
	}
	if code := exchange(robot, other); code != 400 {
		t.Errorf("one in another account's name: %d", code)
	}
}
