package keyvault

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// KEY VAULT EVENTS. Microsoft defines ten (event-schema-key-vault.md, read
// 2026-12-17): New Version Created, Near Expiry and Expired for each of keys,
// secrets and certificates, plus Vault Access Policy Changed. Until this
// change a key rotation policy's Notify was stored, round-tripped and never
// fired, and nothing in the package said an object had changed. These tests
// pin what the package REPORTS; delivering a report to an Event Grid
// subscriber is the azure package's job, which knows nothing of this one's
// types beyond Event.

type recorder struct {
	mu  sync.Mutex
	got []Event
}

func (r *recorder) sink(e Event) { r.mu.Lock(); r.got = append(r.got, e); r.mu.Unlock() }

func (r *recorder) take() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.got
	r.got = nil
	return out
}

func (r *recorder) types() []string {
	var out []string
	for _, e := range r.take() {
		out = append(out, e.Type+" "+e.ObjectName)
	}
	return out
}

func recordEvents(h *Handler) *recorder {
	r := &recorder{}
	h.Store().SetEventSink(r.sink)
	return r
}

func want(t *testing.T, got []string, exp ...string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(exp, "|") {
		t.Errorf("events:\n got  %q\n want %q", got, exp)
	}
}

func TestASecretSetReportsANewVersion(t *testing.T) {
	srv, h := newTestVault(t)
	rec := recordEvents(h)
	code, out, _ := call(t, srv, "PUT", "/secrets/db?api-version=7.4",
		`{"value":"x","attributes":{"exp":1900000000,"nbf":1800000000}}`)
	if code != 200 {
		t.Fatalf("set = %d: %v", code, out)
	}
	evs := rec.take()
	if len(evs) != 1 {
		t.Fatalf("got %d events, want 1: %+v", len(evs), evs)
	}
	e := evs[0]
	if e.Type != "Microsoft.KeyVault.SecretNewVersionCreated" || e.ObjectType != "Secret" ||
		e.ObjectName != "db" || e.Vault != "kv-nimbus" || e.Version != lastSegment(out["id"].(string)) {
		t.Errorf("event %+v does not describe the version just set (%v)", e, out["id"])
	}
	if e.Expires == nil || e.Expires.Unix() != 1900000000 || e.NotBefore == nil || e.NotBefore.Unix() != 1800000000 {
		t.Errorf("event carries nbf %v exp %v, want the version's own", e.NotBefore, e.Expires)
	}
	if e.Time.IsZero() {
		t.Error("event has no time")
	}
}

// Every path that makes a version reports one: create, import, an on-demand
// rotation and a rotation by the sweep.
func TestEveryNewKeyVersionIsReported(t *testing.T) {
	srv, h := newTestVault(t)
	rec := recordEvents(h)
	mustCreateKey(t, srv, "k", `{"kty":"EC","crv":"P-256"}`)
	want(t, rec.types(), "Microsoft.KeyVault.KeyNewVersionCreated k")

	priv, _ := rsa.GenerateKey(rand.Reader, 2048)
	if code, out, _ := call(t, srv, "PUT", "/keys/imp?api-version=7.4", importBody(rsaJWK(priv), nil)); code != 200 {
		t.Fatalf("import = %d: %v", code, out)
	}
	want(t, rec.types(), "Microsoft.KeyVault.KeyNewVersionCreated imp")

	if code, out, _ := call(t, srv, "POST", "/keys/k/rotate?api-version=7.4", ""); code != 200 {
		t.Fatalf("rotate = %d: %v", code, out)
	}
	want(t, rec.types(), "Microsoft.KeyVault.KeyNewVersionCreated k")

	putPolicy(t, srv, "k", `{"lifetimeActions":[{"action":{"type":"Rotate"},"trigger":{"timeAfterCreate":"P7D"}}]}`)
	rec.take()
	if n := h.Store().SweepRotation(time.Now().Add(8 * 24 * time.Hour)); n != 1 {
		t.Fatalf("sweep rotated %d", n)
	}
	want(t, rec.types(), "Microsoft.KeyVault.KeyNewVersionCreated k")
}

// A certificate is three objects, and Nimbus reports the CERTIFICATE alone,
// on its create and on a renewal. Whether Azure also reports the key and the
// secret it made is not stated anywhere read; reporting them would wake a
// subscriber filtered on SecretNewVersionCreated -- a rotation function --
// every time a certificate renewed. Nimbus's choice, stated.
func TestACertificateReportsItselfNotItsKeyAndSecret(t *testing.T) {
	srv, h := newTestVault(t)
	rec := recordEvents(h)
	code, out, _ := call(t, srv, "POST", "/certificates/c/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`))
	if code != 202 {
		t.Fatalf("create = %d: %v", code, out)
	}
	want(t, rec.types(), "Microsoft.KeyVault.CertificateNewVersionCreated c")

	leaf, _ := x509.ParseCertificate(h.Store().Vault("kv-nimbus").Certificate("c").Latest().DER)
	if n := h.Store().SweepCertificates(leaf.NotAfter.Add(-29 * 24 * time.Hour)); n != 1 {
		t.Fatalf("renewed %d", n)
	}
	want(t, rec.types(), "Microsoft.KeyVault.CertificateNewVersionCreated c")
}

// A restore and a recover bring back versions that already existed, so they
// report nothing: "a new certificate or new certificate version is created"
// is not what either does.
func TestRestoreAndRecoverReportNothing(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateKey(t, srv, "k1", `{"kty":"EC","crv":"P-256"}`)
	_, doc, _ := call(t, srv, "POST", "/keys/k1/backup?api-version=7.4", "")
	blob := backupValue(t, doc)
	call(t, srv, "PUT", "/secrets/s1?api-version=7.4", `{"value":"v"}`)
	rec := recordEvents(h)

	call(t, srv, "DELETE", "/secrets/s1?api-version=7.4", "")
	if code, out, _ := call(t, srv, "POST", "/deletedsecrets/s1/recover?api-version=7.4", ""); code != 200 {
		t.Fatalf("recover = %d: %v", code, out)
	}
	call(t, srv, "DELETE", "/keys/k1?api-version=7.4", "")
	call(t, srv, "DELETE", "/deletedkeys/k1?api-version=7.4", "")
	enc := base64.RawURLEncoding.EncodeToString(blob)
	if code, out, _ := call(t, srv, "POST", "/keys/restore?api-version=7.4", `{"value":"`+enc+`"}`); code != 200 {
		t.Fatalf("restore = %d: %v", code, out)
	}
	want(t, rec.types())
}

// A secret's Near Expiry is thirty days before its exp ("The event is
// triggered 30 days before the expiration date") and Expired is at it. Each
// fires ONCE for the version, however often the sweep runs.
func TestASecretNearsExpiryThirtyDaysOutThenExpires(t *testing.T) {
	srv, h := newTestVault(t)
	exp := time.Now().UTC().Add(100 * 24 * time.Hour).Truncate(time.Second)
	call(t, srv, "PUT", "/secrets/s?api-version=7.4", `{"value":"x","attributes":{"exp":`+i64s(exp.Unix())+`}}`)
	rec := recordEvents(h)

	h.Store().SweepExpiry(exp.Add(-30*24*time.Hour - time.Second))
	want(t, rec.types())
	h.Store().SweepExpiry(exp.Add(-30 * 24 * time.Hour))
	want(t, rec.types(), "Microsoft.KeyVault.SecretNearExpiry s")
	h.Store().SweepExpiry(exp.Add(-time.Second))
	want(t, rec.types())
	h.Store().SweepExpiry(exp)
	want(t, rec.types(), "Microsoft.KeyVault.SecretExpired s")
	h.Store().SweepExpiry(exp.Add(time.Hour))
	want(t, rec.types())
}

// "Triggered when the CURRENT version ... is about to expire": an older
// version reaching its own expiry is not the object expiring, and a new
// version restarts the reckoning.
func TestOnlyTheCurrentVersionNearsExpiry(t *testing.T) {
	srv, h := newTestVault(t)
	soon := time.Now().UTC().Add(5 * 24 * time.Hour).Unix()
	later := time.Now().UTC().Add(400 * 24 * time.Hour).Unix()
	call(t, srv, "PUT", "/secrets/s?api-version=7.4", `{"value":"a","attributes":{"exp":`+i64s(soon)+`}}`)
	call(t, srv, "PUT", "/secrets/s?api-version=7.4", `{"value":"b","attributes":{"exp":`+i64s(later)+`}}`)
	rec := recordEvents(h)
	h.Store().SweepExpiry(time.Unix(soon, 0).Add(time.Hour))
	want(t, rec.types())
}

// A key's Near Expiry comes from its rotation policy's NOTIFY action, which
// is what the action is for ("Notification time: key near expiry event
// interval for Event Grid notification"). With no Notify there is no Near
// Expiry -- the configuration did not ask for one -- but Expired still fires.
func TestAKeysNearExpiryIsItsNotifyTrigger(t *testing.T) {
	srv, h := newTestVault(t)
	exp := time.Now().UTC().Add(60 * 24 * time.Hour).Truncate(time.Second)
	mustCreateKey(t, srv, "n", `{"kty":"EC","crv":"P-256","attributes":{"exp":`+i64s(exp.Unix())+`}}`)
	putPolicy(t, srv, "n", `{"lifetimeActions":[{"action":{"type":"Notify"},"trigger":{"timeBeforeExpiry":"P7D"}}]}`)
	mustCreateKey(t, srv, "plain", `{"kty":"EC","crv":"P-256","attributes":{"exp":`+i64s(exp.Unix())+`}}`)
	rec := recordEvents(h)

	h.Store().SweepExpiry(exp.Add(-7*24*time.Hour - time.Second))
	want(t, rec.types())
	h.Store().SweepExpiry(exp.Add(-7 * 24 * time.Hour))
	want(t, rec.types(), "Microsoft.KeyVault.KeyNearExpiry n")
	h.Store().SweepExpiry(exp)
	got := rec.types()
	if len(got) != 2 || !contains(got, "Microsoft.KeyVault.KeyExpired n") || !contains(got, "Microsoft.KeyVault.KeyExpired plain") {
		t.Errorf("at exp: %q, want KeyExpired for both and no KeyNearExpiry for plain", got)
	}
}

// A certificate's key and secret are managed by it: the certificate reports
// its own Near Expiry (thirty days before NotAfter) and they report nothing,
// for the same reason a certificate's create reports only itself.
func TestACertificateNearsExpiryAndItsKeyAndSecretDoNot(t *testing.T) {
	srv, h := newTestVault(t)
	call(t, srv, "POST", "/certificates/c/create?api-version=7.4", renewPolicy("EmailContacts", `"days_before_expiry":10`))
	leaf, _ := x509.ParseCertificate(h.Store().Vault("kv-nimbus").Certificate("c").Latest().DER)
	// The key and the secret carry no expiry of their own as created, so
	// the guard that keeps them quiet would be untested: give each one.
	soon := i64s(time.Now().UTC().Add(time.Hour).Unix())
	if code, out, _ := call(t, srv, "PATCH", "/keys/c?api-version=7.4", `{"attributes":{"exp":`+soon+`}}`); code != 200 {
		t.Fatalf("patch the certificate's key = %d: %v", code, out)
	}
	if code, out, _ := call(t, srv, "PATCH", "/secrets/c?api-version=7.4", `{"attributes":{"exp":`+soon+`}}`); code != 200 {
		t.Fatalf("patch the certificate's secret = %d: %v", code, out)
	}
	rec := recordEvents(h)
	h.Store().SweepExpiry(leaf.NotAfter.Add(-30*24*time.Hour - time.Second))
	want(t, rec.types())
	h.Store().SweepExpiry(leaf.NotAfter.Add(-30 * 24 * time.Hour))
	want(t, rec.types(), "Microsoft.KeyVault.CertificateNearExpiry c")
	h.Store().SweepExpiry(leaf.NotAfter)
	want(t, rec.types(), "Microsoft.KeyVault.CertificateExpired c")
}

// What has been reported is persisted, so a restart does not report it
// again: a subscriber would otherwise receive the same Near Expiry on every
// start of a --persist Nimbus.
func TestAReportedExpiryIsNotReportedAgainAfterAReload(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(store)
	h.Login = "https://localhost:4701/00000000-0000-0000-0000-000000000001"
	h.BaseURI = func(name string) string { return "https://" + strings.ToLower(name) + ".vault.nimbus.localhost:4701/" }
	store.CreateVault("kv-nimbus")
	srv := serverFor(t, h)
	exp := time.Now().UTC().Add(10 * 24 * time.Hour)
	call(t, srv, "PUT", "/secrets/s?api-version=7.4", `{"value":"x","attributes":{"exp":`+i64s(exp.Unix())+`}}`)
	rec := recordEvents(h)
	store.SweepExpiry(time.Now().UTC())
	want(t, rec.types(), "Microsoft.KeyVault.SecretNearExpiry s")

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	rec2 := &recorder{}
	reloaded.SetEventSink(rec2.sink)
	reloaded.SweepExpiry(time.Now().UTC())
	want(t, rec2.types())
}

// A sink that is never set reports nothing and breaks nothing.
func TestNoSinkIsHarmless(t *testing.T) {
	srv, h := newTestVault(t)
	call(t, srv, "PUT", "/secrets/s?api-version=7.4", `{"value":"x","attributes":{"exp":1}}`)
	h.Store().SweepExpiry(time.Now())
}

func i64s(n int64) string { return strconv.FormatInt(n, 10) }

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
