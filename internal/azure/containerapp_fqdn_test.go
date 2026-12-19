package azure

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// A container app's FQDN carries its ENVIRONMENT, as real Azure's does.
//
// Real Azure: `{app}.{envlabel}.{region}.azurecontainerapps.io`, where
// everything after the app is the environment's `defaultDomain`. Nimbus
// used to give every environment the same domain, so measured with az
// 2.90.0: an app named `web` in `cae-us` and another in `cae-eu` both
// reported `web.containerapps.nimbus.localhost:4811`, and four curls all
// reached `web-eu` -- the us app was unreachable. Two environments holding
// apps of one name is legal in Azure.
//
// The reason it was one label was TLS: a wildcard matches exactly one
// label. The fix mints a wildcard per environment, at handshake time, from
// the CA Nimbus already holds.

func fqdnEnvPath(rg, name string) string {
	return "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + rg +
		"/providers/Microsoft.App/managedEnvironments/" + name
}

func fqdnAppPath(rg, name string) string {
	return "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + rg +
		"/providers/Microsoft.App/containerApps/" + name
}

func fqdnAppBody(envID string) map[string]any {
	body := containerAppBody("nginx:alpine")
	body["properties"].(map[string]any)["managedEnvironmentId"] = envID
	return body
}

// fqdnServer is an app server whose provisioning fails fast against the
// Fake (the readiness probe can never succeed there), so a test can stand a
// real HTTP backend in for each app once provisioning has settled.
func fqdnServer(t *testing.T, dataDir string) (*Server, *core.Store) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: "https://localhost:4701", DataDir: dataDir,
		ClusterTimeout: 100 * time.Millisecond}, store, bus)
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	s.useDocker(f)
	return s, store
}

func sput(t *testing.T, s *Server, path string, body map[string]any) map[string]any {
	t.Helper()
	got := putResource(t, s, path, string(mustJSON(body)))
	return got
}

// twoEnvironments creates rg-us/cae (eastus) and rg-eu/cae ("West Europe"),
// with an app named web in each. The environments share a NAME on purpose:
// only the id tells them apart, which is what the derived label is for.
func twoEnvironments(t *testing.T, s *Server) (usApp, euApp map[string]any, usDomain, euDomain string) {
	t.Helper()
	sput(t, s, "/subscriptions/"+DefaultSubscriptionID+"/resourceGroups/rg-us", map[string]any{"location": "eastus"})
	sput(t, s, "/subscriptions/"+DefaultSubscriptionID+"/resourceGroups/rg-eu", map[string]any{"location": "westeurope"})
	us := sput(t, s, fqdnEnvPath("rg-us", "cae"), map[string]any{"location": "eastus"})
	eu := sput(t, s, fqdnEnvPath("rg-eu", "cae"), map[string]any{"location": "West Europe"})
	usDomain = str(us["properties"].(map[string]any)["defaultDomain"])
	euDomain = str(eu["properties"].(map[string]any)["defaultDomain"])
	usApp = sput(t, s, fqdnAppPath("rg-us", "web"), fqdnAppBody(fqdnEnvPath("rg-us", "cae")))
	euApp = sput(t, s, fqdnAppPath("rg-eu", "web"), fqdnAppBody(fqdnEnvPath("rg-eu", "cae")))
	return
}

func TestTheSameAppNameInTwoEnvironmentsGetsTwoFQDNs(t *testing.T) {
	s, _ := fqdnServer(t, "")
	usApp, euApp, usDomain, euDomain := twoEnvironments(t, s)

	for _, c := range []struct{ domain, region string }{{usDomain, "eastus"}, {euDomain, "westeurope"}} {
		want := regexp.MustCompile(`^cae-[0-9a-f]{8}\.` + c.region + `\.containerapps\.nimbus\.localhost:4701$`)
		if !want.MatchString(c.domain) {
			t.Errorf("defaultDomain %q is not {envlabel}.%s.containerapps.nimbus.localhost:4701", c.domain, c.region)
		}
	}
	if usDomain == euDomain {
		t.Fatalf("two environments share the domain %q", usDomain)
	}

	usFQDN, euFQDN := ingressFQDN(t, usApp), ingressFQDN(t, euApp)
	if usFQDN == euFQDN {
		t.Fatalf("two apps named web in two environments share the FQDN %q", usFQDN)
	}
	if usFQDN != "web."+usDomain || euFQDN != "web."+euDomain {
		t.Errorf("an app's fqdn is not {app}.{defaultDomain}: %q / %q", usFQDN, euFQDN)
	}
	usRev := str(usApp["properties"].(map[string]any)["latestRevisionFqdn"])
	if !strings.HasSuffix(usRev, "."+usDomain) || strings.Count(usRev, ".") != strings.Count(usDomain, ".")+1 {
		t.Errorf("latestRevisionFqdn %q is not {revision}.{defaultDomain}", usRev)
	}
}

// backend is a stand-in for an app's container: it answers its own name.
func backend(t *testing.T, name string) int {
	t.Helper()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(name))
	}))
	t.Cleanup(b.Close)
	u, _ := url.Parse(b.URL)
	port, _ := strconv.Atoi(u.Port())
	return port
}

// standIn waits for the app's provisioning to settle (it fails fast against
// the Fake), then registers a real HTTP backend as its running container.
func standIn(t *testing.T, s *Server, id, answer string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, _ := getResource(t, s, id)
		state := str(got["properties"].(map[string]any)["provisioningState"])
		if state == "Failed" || state == "Succeeded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not settle: %q", id, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.apps.Put(&run.Service{ResourceID: id, Name: lastPathSegment(id), Port: backend(t, answer)})
}

func getVia(t *testing.T, s *Server, host string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestEachFQDNReachesItsOwnApp(t *testing.T) {
	s, _ := fqdnServer(t, "")
	usApp, euApp, _, _ := twoEnvironments(t, s)
	standIn(t, s, fqdnAppPath("rg-us", "web"), "web-us")
	standIn(t, s, fqdnAppPath("rg-eu", "web"), "web-eu")

	for _, c := range []struct{ fqdn, want string }{
		{ingressFQDN(t, usApp), "web-us"}, {ingressFQDN(t, euApp), "web-eu"},
	} {
		// Several times, and in upper case: a name match would answer
		// whichever app came first, every time.
		for i := 0; i < 3; i++ {
			code, body := getVia(t, s, strings.ToUpper(c.fqdn))
			if code != 200 || body != c.want {
				t.Errorf("%s answered %d %q, want %q", c.fqdn, code, body, c.want)
			}
		}
	}
	// A host under the suffix that names no app is a 404, not some app.
	if code, body := getVia(t, s, "web.nope-00000000.eastus."+s.containerAppsSuffix()); code != 404 {
		t.Errorf("an unknown app host answered %d %q", code, body)
	}
}

// One environment, one app: the FQDN is the app plus the domain, and it
// does not move between reads, across an update, or across a restart.
func TestAnAppsFQDNSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	s, _ := fqdnServer(t, dir)
	usApp, _, _, _ := twoEnvironments(t, s)
	fqdn := ingressFQDN(t, usApp)
	again := sput(t, s, fqdnAppPath("rg-us", "web"), fqdnAppBody(fqdnEnvPath("rg-us", "cae")))
	if got := ingressFQDN(t, again); got != fqdn {
		t.Fatalf("an update moved the fqdn: %q then %q", fqdn, got)
	}
	standIn(t, s, fqdnAppPath("rg-us", "web"), "web-us")
	// The app's provisioning ends in a background save of state.json --
	// it cannot reach Succeeded against the Fake, so it writes Failed. Left
	// running, that save raced the reload below (on Windows: "The process
	// cannot access the file because it is being used by another process")
	// and landed after the test returned, failing t.TempDir's cleanup with
	// "directory not empty". Waiting for the goroutine covers the save,
	// which polling provisioningState cannot.
	s.waitForProvisions()

	// state.json is written after a change is visible, so the reload is
	// retried until it has caught up.
	deadline := time.Now().Add(10 * time.Second)
	for {
		s2, store2 := fqdnServer(t, dir)
		if store2.Exists(fqdnAppPath("rg-us", "web")) {
			got, _ := getResource(t, s2, fqdnAppPath("rg-us", "web"))
			if ingressFQDN(t, got) != fqdn {
				t.Fatalf("after a restart the fqdn is %q, was %q", ingressFQDN(t, got), fqdn)
			}
			s2.apps.Put(&run.Service{ResourceID: fqdnAppPath("rg-us", "web"), Name: "web", Port: backend(t, "web-us")})
			if code, body := getVia(t, s2, fqdn); code != 200 || body != "web-us" {
				t.Errorf("after a restart %s answered %d %q", fqdn, code, body)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the app never reached state.json")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// An app written before this change has a ONE-label fqdn stored. It keeps
// it, and it keeps working, until it is rewritten.
func TestAnOldOneLabelFQDNStillRoutes(t *testing.T) {
	s, store := fqdnServer(t, "")
	twoEnvironments(t, s)
	id := fqdnAppPath("rg-us", "web")
	standIn(t, s, id, "web-us")
	old := "web." + s.containerAppsSuffix()
	if err := store.Update(id, func(body map[string]any) error {
		body["properties"].(map[string]any)["configuration"].(map[string]any)["ingress"].(map[string]any)["fqdn"] = old
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, body := getVia(t, s, old); code != 200 || body != "web-us" {
		t.Errorf("an old one-label fqdn answered %d %q", code, body)
	}
}

// --- TLS --------------------------------------------------------------------

func fqdnCerts(t *testing.T) (*core.Certs, *x509.CertPool) {
	t.Helper()
	certs, err := core.EnsureCerts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pem, err := os.ReadFile(certs.CACert)
	if err != nil {
		t.Fatal(err)
	}
	pool.AppendCertsFromPEM(pem)
	return certs, pool
}

// A name under a live environment's domain gets a certificate minted for
// that environment, which verifies against the Nimbus CA.
func TestAMintedCertificateVerifiesForAnEnvironmentsApps(t *testing.T) {
	s, _ := fqdnServer(t, "")
	usApp, euApp, _, _ := twoEnvironments(t, s)
	certs, pool := fqdnCerts(t)
	minter, err := core.NewMinter(certs)
	if err != nil {
		t.Fatal(err)
	}
	get := s.GetCertificate(minter)

	for _, app := range []map[string]any{usApp, euApp} {
		name := hostOnly(ingressFQDN(t, app))
		crt, err := get(&tls.ClientHelloInfo{ServerName: name})
		if err != nil || crt == nil {
			t.Fatalf("no certificate for %s: %v", name, err)
		}
		leaf, err := x509.ParseCertificate(crt.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: pool}); err != nil {
			t.Errorf("the certificate for %s does not verify: %v", name, err)
		}
		if span := leaf.NotAfter.Sub(leaf.NotBefore); span > 398*24*time.Hour {
			t.Errorf("the minted certificate spans %s; macOS refuses a long span", span)
		}
	}
}

// Nothing is minted for a name under no live environment, nor for two
// labels under one: a client cannot have a certificate for any name it
// likes. A nil certificate means "use the server's own".
func TestNoCertificateIsMintedForANameUnderNoEnvironment(t *testing.T) {
	s, _ := fqdnServer(t, "")
	_, _, usDomain, _ := twoEnvironments(t, s)
	certs, _ := fqdnCerts(t)
	minter, err := core.NewMinter(certs)
	if err != nil {
		t.Fatal(err)
	}
	get := s.GetCertificate(minter)
	for _, name := range []string{
		"web.nope-00000000.eastus." + ContainerAppsSuffix,
		"a.b." + hostOnly(usDomain),
		"web." + ContainerAppsSuffix,
		"localhost",
		"evil.example.com",
	} {
		crt, err := get(&tls.ClientHelloInfo{ServerName: name})
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if crt != nil {
			t.Errorf("a certificate was minted for %s", name)
		}
	}
}
