package azure

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// The registry's credentials have to DECIDE, which until Milestone 27 they
// did not: registry:2 ran open, anything was accepted, and an
// imagePullSecret built from listCredentials worked because nothing checked
// it. The same shape as an unsigned AWS request resolving to the account
// root, and as a malformed Azure SAS being demoted to anonymous.

// newTokenTestServer is an ACR server WITH a signing key, so registry
// authentication is really on. The key is written into a temporary
// directory, which is also where its certificate lands.
func newTokenTestServer(t *testing.T) (*httptest.Server, *Server, *docker.Fake) {
	t.Helper()
	key, err := core.EnsureSigningKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := newTestServerWith(t, func(cfg *Config) {
		cfg.SigningKey = key
		cfg.RegistryTokenURL = "http://host.docker.internal:4705"
	})
	az := serverOf(t, srv)
	f := docker.NewFakeFor(t)
	f.Images[az.cfg.RegistryImage] = true
	az.useDocker(f)
	if !az.RegistryAuthOn() {
		t.Fatal("registry authentication is off, so nothing below is testing it")
	}
	return srv, az, f
}

// mustRegistry creates a registry and returns its id and admin password.
func mustRegistry(t *testing.T, srv *httptest.Server, name string) (id, password string) {
	t.Helper()
	rg := sub + "/resourceGroups/rg-acrtok"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id = rg + "/providers/Microsoft.ContainerRegistry/registries/" + name
	code, body := do(t, srv, "PUT", id, map[string]any{
		"location": "eastus", "sku": map[string]any{"name": "Basic"},
		"properties": map[string]any{"adminUserEnabled": true},
	})
	if code != 201 {
		t.Fatalf("PUT registry = %d: %v", code, body)
	}
	return id, registryPassword(id, "1")
}

// waitForRegistryContainer waits until the registry's container has been
// started, and returns what Docker was asked to run.
//
// A registry PROVISIONS: the create answers "Creating" and a goroutine
// starts the container, so reading the run options the instant the PUT
// returns is a race. This package won it on a fast machine and LOST it on
// CI's Linux leg, reporting "no registry container was started" for a
// registry that was about to start one.
//
// The wait cannot be on provisioningState, which is the obvious move and
// is wrong here: waitForRegistry polls a real HTTP port, so against the
// Docker Fake -- which has nothing listening -- a registry never reaches
// Succeeded at all. Measured: it sits in Creating until the 90s deadline.
// So the thing to wait for is the container itself, which is also exactly
// what these tests are about.
func waitForRegistryContainer(t *testing.T, f *docker.Fake, name string) docker.RunOptions {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if opts, ok := f.LastRunOptionsFor(name); ok {
			return opts
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no registry container was started for %s", name)
	return docker.RunOptions{}
}

func tokenRequest(t *testing.T, srv *httptest.Server, user, password, query string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest("GET", srv.URL+registryTokenPath+"?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	if user != "" || password != "" {
		req.SetBasicAuth(user, password)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(body, &out)
	return res.StatusCode, out
}

// The whole point: the right credentials get a token and the wrong ones get
// nothing.
func TestTheRegistryTokenEndpointChecksTheCredentials(t *testing.T) {
	srv, _, _ := newTokenTestServer(t)
	_, password := mustRegistry(t, srv, "acrnimbus")

	code, out := tokenRequest(t, srv, "acrnimbus", password,
		"service=acrnimbus&scope=repository:app:pull,push")
	if code != 200 {
		t.Fatalf("a correct credential was refused: %d %v", code, out)
	}
	if out["access_token"] == "" || out["access_token"] == nil {
		t.Errorf("no access_token in %v", out)
	}
	// BOTH names, because the two clients read different ones: containerd
	// takes `token` and newer Docker daemons take `access_token`. A client
	// that finds neither reports a generic failure rather than the 401 it
	// would know how to act on.
	if out["token"] != out["access_token"] {
		t.Errorf("token and access_token disagree: %v", out)
	}

	for name, probe := range map[string]struct{ user, pw string }{
		"a wrong password":           {"acrnimbus", "not-the-password"},
		"a username that is nothing": {"nobody", password},
		// The password of a registry that does not exist, derived the same
		// way -- so this is a well-formed credential for the wrong thing.
		"another registry's password": {"acrnimbus", registryPassword("/subscriptions/x/other", "1")},
	} {
		code, out := tokenRequest(t, srv, probe.user, probe.pw, "service=acrnimbus")
		if code != 401 {
			t.Errorf("%s was accepted: %d %v", name, code, out)
		}
	}

	// No credentials at all is a 401 WITH a challenge, or a client has
	// nothing to retry with -- it discovers the realm from a 401 in the
	// first place.
	req, _ := http.NewRequest("GET", srv.URL+registryTokenPath+"?service=acrnimbus", nil)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Errorf("an unauthenticated request = %d, want 401", res.StatusCode)
	}
	if res.Header.Get("WWW-Authenticate") == "" {
		t.Error("the 401 carries no WWW-Authenticate, so a client treats it as final")
	}
}

// Either password works. That is the entire reason ACR has two: one can be
// rotated while the other still works.
func TestEitherRegistryPasswordIsAccepted(t *testing.T) {
	srv, _, _ := newTokenTestServer(t)
	id, _ := mustRegistry(t, srv, "acrnimbus")
	for _, which := range []string{"1", "2"} {
		code, out := tokenRequest(t, srv, "acrnimbus", registryPassword(id, which),
			"service=acrnimbus")
		if code != 200 {
			t.Errorf("password%s was refused: %d %v", which, code, out)
		}
	}
}

// The token has to be something the registry can verify: RS256, an x5c the
// rootcertbundle chains to, and the issuer the container is configured with.
func TestTheRegistryTokenIsVerifiableByTheRegistry(t *testing.T) {
	srv, az, _ := newTokenTestServer(t)
	_, password := mustRegistry(t, srv, "acrnimbus")
	code, out := tokenRequest(t, srv, "acrnimbus", password,
		"service=acrnimbus&scope=repository:team/app:pull,push")
	if code != 200 {
		t.Fatalf("token = %d %v", code, out)
	}
	tok, _ := out["access_token"].(string)
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("the token has %d parts, want 3: %q", len(parts), tok)
	}

	var header struct {
		Typ string   `json:"typ"`
		Alg string   `json:"alg"`
		X5c []string `json:"x5c"`
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("the header is not base64url: %v", err)
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		t.Fatal(err)
	}
	if header.Alg != "RS256" {
		t.Errorf("alg = %q, want RS256", header.Alg)
	}
	// x5c rather than libtrust's `kid`, because the registry gets from a
	// signature to a key by building a chain to its rootcertbundle -- a
	// bare JWKS key cannot be presented that way.
	if len(header.X5c) != 1 {
		t.Fatalf("x5c has %d entries, want the signing certificate", len(header.X5c))
	}
	certDER, err := base64.StdEncoding.DecodeString(header.X5c[0])
	if err != nil {
		t.Fatalf("x5c is not standard base64: %v", err)
	}
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		t.Fatalf("x5c does not hold a certificate: %v", err)
	}

	// And it is the SAME certificate the container is given as its
	// rootcertbundle. A different one with the same key still fails the
	// chain, which is the case --persist produces across a restart.
	pem, err := os.ReadFile(az.registryTokenCert)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pem), base64.StdEncoding.EncodeToString(certDER)[:40]) {
		t.Error("the token's x5c is not the certificate the registry verifies against")
	}

	// The signature verifies against that certificate's key.
	if err := cert.CheckSignature(x509.SHA256WithRSA,
		[]byte(parts[0]+"."+parts[1]), mustB64url(t, parts[2])); err != nil {
		t.Errorf("the token's signature does not verify: %v", err)
	}

	var claims struct {
		Iss    string `json:"iss"`
		Sub    string `json:"sub"`
		Aud    string `json:"aud"`
		Exp    int64  `json:"exp"`
		Nbf    int64  `json:"nbf"`
		Access []struct {
			Type    string   `json:"type"`
			Name    string   `json:"name"`
			Actions []string `json:"actions"`
		} `json:"access"`
	}
	if err := json.Unmarshal(mustB64url(t, parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	// The issuer must be exactly what the container is configured with, or
	// every token is refused and the registry says so only in its own log.
	if claims.Iss != registryTokenIssuer {
		t.Errorf("iss = %q, want %q", claims.Iss, registryTokenIssuer)
	}
	if claims.Aud != "acrnimbus" {
		t.Errorf("aud = %q, want the service", claims.Aud)
	}
	if claims.Sub != "acrnimbus" {
		t.Errorf("sub = %q, want the account", claims.Sub)
	}
	if claims.Nbf > time.Now().Unix() || claims.Exp <= time.Now().Unix() {
		t.Errorf("the token is not valid now: nbf=%d exp=%d", claims.Nbf, claims.Exp)
	}
	if len(claims.Access) != 1 {
		t.Fatalf("access has %d entries: %+v", len(claims.Access), claims.Access)
	}
	// A repository name legitimately contains a colon, so the scope is
	// split from its ENDS. Splitting on every colon turns
	// `repository:team/app:pull,push` into a scope for something else --
	// here the name has a slash, and the test below covers the colon.
	if claims.Access[0].Name != "team/app" {
		t.Errorf("the scope's name is %q, want team/app", claims.Access[0].Name)
	}
	if strings.Join(claims.Access[0].Actions, ",") != "pull,push" {
		t.Errorf("actions = %v", claims.Access[0].Actions)
	}
}

func mustB64url(t *testing.T, s string) []byte {
	t.Helper()
	out, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("not base64url: %v", err)
	}
	return out
}

// Scope parsing, which is where a quiet wrong answer lives: a repository
// name may contain a colon, and one parameter may carry several scopes.
func TestScopeParsing(t *testing.T) {
	for name, c := range map[string]struct {
		in   []string
		want string
	}{
		"the ordinary case": {[]string{"repository:app:pull,push"},
			"repository/app/pull,push"},
		// A name with a colon in it. Splitting on every colon files this
		// under a repository called `team`, which the client then cannot
		// push to for a reason nothing explains.
		"a name containing a colon": {[]string{"repository:team:app:pull"},
			"repository/team:app/pull"},
		"two scopes in one parameter": {[]string{"repository:a:pull repository:b:push"},
			"repository/a/pull repository/b/push"},
		"two parameters": {[]string{"repository:a:pull", "registry:catalog:*"},
			"repository/a/pull registry/catalog/*"},
		// Malformed rather than empty: these carry no action list at all,
		// so there is nothing to grant and nothing to guess.
		"no action list":     {[]string{"repository:app"}, ""},
		"nothing at all":     {[]string{""}, ""},
		"only a type":        {[]string{"repository"}, ""},
		"an empty action":    {[]string{"repository:app:"}, ""},
		"an empty parameter": {nil, ""},
	} {
		var got []string
		for _, entry := range registryAccess(c.in) {
			m := entry.(map[string]any)
			got = append(got, m["type"].(string)+"/"+m["name"].(string)+"/"+
				strings.Join(m["actions"].([]string), ","))
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: registryAccess(%q) = %q, want %q", name, c.in, got, c.want)
		}
	}
}

// Credentials for one registry must not open another. Two registries, two
// derived passwords, and each is refused at the other's service.
func TestOneRegistrysCredentialsDoNotOpenAnother(t *testing.T) {
	srv, _, _ := newTokenTestServer(t)
	_, pwA := mustRegistry(t, srv, "acrnimbusa")
	_, pwB := mustRegistry(t, srv, "acrnimbusb")

	if code, out := tokenRequest(t, srv, "acrnimbusa", pwA, "service=acrnimbusa"); code != 200 {
		t.Fatalf("a's own credential was refused: %d %v", code, out)
	}
	if code, _ := tokenRequest(t, srv, "acrnimbusa", pwB, "service=acrnimbusa"); code != 401 {
		t.Errorf("b's password opened a: %d", code)
	}
	// And a's credential naming b's service: the username decides which
	// registry, so this is a real credential pointed at the wrong one.
	if code, _ := tokenRequest(t, srv, "acrnimbusa", pwA, "service=acrnimbusb"); code != 401 {
		t.Errorf("a's credential was accepted for service b: %d", code)
	}
}

// The registry container must actually be TOLD to verify tokens, with all
// four settings and the bundle mounted. The endpoint working while the
// container runs open is this project's signature failure.
func TestTheRegistryContainerIsConfiguredForTokenAuth(t *testing.T) {
	srv, az, f := newTokenTestServer(t)
	id, _ := mustRegistry(t, srv, "acrnimbus")

	opts := waitForRegistryContainer(t, f, registryContainerName(id, "acrnimbus"))
	for k, want := range map[string]string{
		"REGISTRY_AUTH":                      "token",
		"REGISTRY_AUTH_TOKEN_REALM":          "http://host.docker.internal:4705" + registryTokenPath,
		"REGISTRY_AUTH_TOKEN_SERVICE":        "acrnimbus",
		"REGISTRY_AUTH_TOKEN_ISSUER":         registryTokenIssuer,
		"REGISTRY_AUTH_TOKEN_ROOTCERTBUNDLE": "/etc/nimbus/registry-token.crt",
	} {
		if opts.Env[k] != want {
			t.Errorf("%s = %q, want %q", k, opts.Env[k], want)
		}
	}
	// The realm must NOT name localhost. Measured on Docker Desktop
	// 29.9.2: a realm there times out from the daemon's VM, with an error
	// about a cancelled request that names nothing about Nimbus.
	if strings.Contains(opts.Env["REGISTRY_AUTH_TOKEN_REALM"], "localhost:") &&
		!strings.Contains(opts.Env["REGISTRY_AUTH_TOKEN_REALM"], "host.docker.internal") {
		t.Error("the realm names localhost, which the Docker daemon cannot reach")
	}
	// Read-only, because the registry only reads it -- and a writable bind
	// mount is how /var/task once left root-owned files on the host.
	if opts.VolumesRO[az.registryTokenCert] != "/etc/nimbus/registry-token.crt" {
		t.Errorf("the token certificate is not mounted read-only: %v %v",
			opts.VolumesRO, opts.Volumes)
	}
}

// With no signing key there is nothing to sign with, so the registry runs
// OPEN rather than verifying tokens nobody can issue -- which would refuse
// every pull with an error naming none of this.
func TestWithNoSigningKeyTheRegistryRunsOpen(t *testing.T) {
	srv, az, f := newACRTestServer(t)
	if az.RegistryAuthOn() {
		t.Fatal("authentication is on without a signing key")
	}
	id, _ := mustRegistry(t, srv, "acrnimbus")
	opts := waitForRegistryContainer(t, f, registryContainerName(id, "acrnimbus"))
	if opts.Env["REGISTRY_AUTH"] != "" {
		t.Errorf("REGISTRY_AUTH = %q with no key to sign with", opts.Env["REGISTRY_AUTH"])
	}
	// And the endpoint says so rather than answering an unsigned token.
	code, out := tokenRequest(t, srv, "acrnimbus", registryPassword("x", "1"), "service=acrnimbus")
	if code != 503 {
		t.Errorf("the token endpoint = %d %v, want 503 saying there is no key", code, out)
	}
}
