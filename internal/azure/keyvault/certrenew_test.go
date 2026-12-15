package keyvault

import (
	"crypto/x509"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// CERTIFICATE AUTO-RENEWAL. A certificate policy's `lifetime_actions` were
// stored and echoed back verbatim and never fired. Measured 2026-12-15 with
// azurerm 4.81.0: an `azurerm_key_vault_certificate` with
// `lifetime_action { action { action_type = "AutoRenew" } trigger {
// days_before_expiry = 30 } }` applied, planned clean, and read back with
// `{"action":{"actionType":"AutoRenew"},"trigger":{"daysBeforeExpiry":30}}`
// intact -- so nothing was broken, and nothing renewed either. That is the
// certificate twin of the key rotation sweep, which has worked since
// 2026-12-03.
//
// Note the two vocabularies, which are NOT the same: a KEY's rotation policy
// has `Rotate` and `Notify` actions on a `lifetimeActions` list of its own at
// /keys/{name}/rotationpolicy, while a CERTIFICATE's `lifetime_actions` live
// inside its POLICY and carry `AutoRenew` and `EmailContacts`
// (CertificatePolicyAction in azure-keyvault-certificates' enums). One concept
// spelled two ways, each invisible to the other's client.

// renewPolicy is a certificate policy with one lifetime action.
func renewPolicy(action string, trigger string) string {
	return `{"policy":{"issuer":{"name":"Self"},` +
		`"key_props":{"kty":"RSA","key_size":2048},` +
		`"x509_props":{"subject":"CN=renew.example.com","validity_months":12,` +
		`"sans":{"dns_names":["renew.example.com"]}},` +
		`"lifetime_actions":[{"action":{"action_type":"` + action + `"},"trigger":{` + trigger + `}}]}}`
}

// A certificate whose AutoRenew trigger has passed gets a NEW version, with a
// new key version and a new secret version -- all three, because that is what
// a certificate is.
func TestACertificateWithAutoRenewIsRenewedWhenDue(t *testing.T) {
	srv, h := newTestVault(t)
	code, out, _ := call(t, srv, "POST", "/certificates/auto/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`))
	if code != 202 {
		t.Fatalf("create = %d: %v", code, out)
	}
	v := h.Store().Vault("kv-nimbus")
	before := v.Certificate("auto").Latest()
	leaf, err := x509.ParseCertificate(before.DER)
	if err != nil {
		t.Fatal(err)
	}

	// Nothing is due yet.
	if n := h.Store().SweepCertificates(time.Now().UTC()); n != 0 {
		t.Fatalf("swept %d certificates before anything was due", n)
	}
	if got := len(v.Certificate("auto").Versions); got != 1 {
		t.Fatalf("versions = %d after an early sweep", got)
	}

	// Twenty-nine days before it expires, a thirty-day trigger has fired.
	due := leaf.NotAfter.Add(-29 * 24 * time.Hour)
	if n := h.Store().SweepCertificates(due); n != 1 {
		t.Fatalf("swept %d certificates when one was due", n)
	}

	c := v.Certificate("auto")
	if len(c.Versions) != 2 {
		t.Fatalf("versions after a renewal = %d, want 2", len(c.Versions))
	}
	after := c.Latest()
	if after.Version == before.Version {
		t.Fatal("the renewal did not add a version")
	}
	// All three objects moved: a certificate IS three objects, and a renewal
	// that reused the old key would leave `kid` pointing at material the new
	// certificate was not signed with.
	if after.KeyVersion == before.KeyVersion {
		t.Error("the renewal reused the old key version")
	}
	if after.SecretVersion == before.SecretVersion {
		t.Error("the renewal reused the old secret version")
	}
	if v.Key("auto") == nil || len(v.Key("auto").Versions) != 2 {
		t.Errorf("the certificate's key has %v versions, want 2", v.Key("auto"))
	}
	if sec := v.Secret("auto"); sec == nil || len(sec.Versions) != 2 {
		t.Errorf("the certificate's secret did not gain a version")
	}
	// The old version is untouched and still readable by its id.
	if c.Version(before.Version) == nil {
		t.Error("the previous version is no longer addressable")
	}
	if string(c.Version(before.Version).DER) != string(before.DER) {
		t.Error("the previous version's bytes changed")
	}
}

// The renewed certificate is a REAL certificate for the same subject, signed
// by its own new key. A renewal that produced something unparseable, or for
// another subject, would be worse than not renewing at all.
func TestARenewedCertificateIsSignedForTheSameSubject(t *testing.T) {
	srv, h := newTestVault(t)
	if code, out, _ := call(t, srv, "POST", "/certificates/same/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`)); code != 202 {
		t.Fatalf("create = %d: %v", code, out)
	}
	v := h.Store().Vault("kv-nimbus")
	old, err := x509.ParseCertificate(v.Certificate("same").Latest().DER)
	if err != nil {
		t.Fatal(err)
	}
	h.Store().SweepCertificates(old.NotAfter.Add(-29 * 24 * time.Hour))

	ver := v.Certificate("same").Latest()
	leaf, err := x509.ParseCertificate(ver.DER)
	if err != nil {
		t.Fatalf("the renewed certificate does not parse: %v", err)
	}
	if leaf.Subject.CommonName != "renew.example.com" {
		t.Errorf("renewed subject = %q, want renew.example.com", leaf.Subject.CommonName)
	}
	if len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "renew.example.com" {
		t.Errorf("renewed SANs = %v", leaf.DNSNames)
	}
	// Signed by its own new key, and self-signed as the create is: a
	// non-Self issuer still cannot issue, renewal or not.
	if err := leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature); err != nil {
		t.Errorf("the renewed certificate's signature does not verify: %v", err)
	}
	key := v.Key("same").Latest()
	// The certificate carries the NEW key's public half.
	if !key.RSA.PublicKey.Equal(leaf.PublicKey) {
		t.Error("the renewed certificate was not signed with the renewed key")
	}
	// The expiry really moved forward.
	if !leaf.NotAfter.After(old.NotAfter) {
		t.Errorf("renewed NotAfter %v is not after the old %v", leaf.NotAfter, old.NotAfter)
	}
}

// The policy travels to the new version, or the next renewal would never be
// scheduled -- and azurerm, which reads the policy back and compares it,
// would see it vanish.
func TestARenewedCertificateKeepsItsPolicy(t *testing.T) {
	srv, h := newTestVault(t)
	if code, _, _ := call(t, srv, "POST", "/certificates/pol/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`)); code != 202 {
		t.Fatal("create failed")
	}
	v := h.Store().Vault("kv-nimbus")
	before := v.Certificate("pol").Latest()
	leaf, _ := x509.ParseCertificate(before.DER)
	h.Store().SweepCertificates(leaf.NotAfter.Add(-29 * 24 * time.Hour))

	after := v.Certificate("pol").Latest()
	var a, b any
	_ = json.Unmarshal(before.Policy, &b)
	if err := json.Unmarshal(after.Policy, &a); err != nil {
		t.Fatalf("the renewed version has no policy: %v", err)
	}
	if mustJSON(a) != mustJSON(b) {
		t.Errorf("the policy changed on renewal:\n got %s\nwant %s", mustJSON(a), mustJSON(b))
	}
	// And a second renewal is therefore scheduled off the NEW expiry.
	next, _ := x509.ParseCertificate(after.DER)
	if n := h.Store().SweepCertificates(next.NotAfter.Add(-29 * 24 * time.Hour)); n != 1 {
		t.Errorf("a renewed certificate does not renew again: swept %d", n)
	}
}

// lifetimePercentage is the other trigger: a share of the certificate's own
// lifetime, measured from when it was issued rather than back from its expiry.
func TestLifetimePercentageTriggersARenewal(t *testing.T) {
	srv, h := newTestVault(t)
	if code, out, _ := call(t, srv, "POST", "/certificates/pct/create?api-version=7.4",
		renewPolicy("AutoRenew", `"lifetime_percentage":80`)); code != 202 {
		t.Fatalf("create = %d: %v", code, out)
	}
	v := h.Store().Vault("kv-nimbus")
	leaf, _ := x509.ParseCertificate(v.Certificate("pct").Latest().DER)
	span := leaf.NotAfter.Sub(leaf.NotBefore)

	// At 79% nothing is due.
	at79 := leaf.NotBefore.Add(span * 79 / 100)
	if n := h.Store().SweepCertificates(at79); n != 0 {
		t.Errorf("swept %d at 79%% of the lifetime", n)
	}
	// At 81% it is.
	at81 := leaf.NotBefore.Add(span * 81 / 100)
	if n := h.Store().SweepCertificates(at81); n != 1 {
		t.Errorf("swept %d at 81%% of the lifetime, want 1", n)
	}
}

// EmailContacts is the other action a certificate policy can carry, and it
// does NOT renew. Nimbus delivers no mail -- there is no Event Grid or SMTP
// here -- so it is recorded and never fires, exactly as a key policy's
// Notify is. Renewing on it would do something the configuration did not ask
// for, which is worse than doing nothing.
func TestEmailContactsDoesNotRenew(t *testing.T) {
	srv, h := newTestVault(t)
	if code, _, _ := call(t, srv, "POST", "/certificates/mail/create?api-version=7.4",
		renewPolicy("EmailContacts", `"days_before_expiry":30`)); code != 202 {
		t.Fatal("create failed")
	}
	v := h.Store().Vault("kv-nimbus")
	leaf, _ := x509.ParseCertificate(v.Certificate("mail").Latest().DER)
	if n := h.Store().SweepCertificates(leaf.NotAfter.Add(-1 * time.Hour)); n != 0 {
		t.Errorf("EmailContacts renewed the certificate: swept %d", n)
	}
	if got := len(v.Certificate("mail").Versions); got != 1 {
		t.Errorf("versions = %d, want 1", got)
	}
}

// A certificate with no lifetime action at all is left alone, however close
// to expiry it is. Every certificate in every other test in this package has
// no policy action, so this is also the guard that the sweep does not renew
// the world.
func TestACertificateWithNoLifetimeActionIsLeftAlone(t *testing.T) {
	srv, h := newTestVault(t)
	if code, _, _ := call(t, srv, "POST", "/certificates/plain/create?api-version=7.4",
		`{"policy":{"issuer":{"name":"Self"},"x509_props":{"subject":"CN=plain"}}}`); code != 202 {
		t.Fatal("create failed")
	}
	v := h.Store().Vault("kv-nimbus")
	leaf, _ := x509.ParseCertificate(v.Certificate("plain").Latest().DER)
	if n := h.Store().SweepCertificates(leaf.NotAfter.Add(time.Hour)); n != 0 {
		t.Errorf("a certificate with no lifetime action was renewed: swept %d", n)
	}
}

// Two sweeps at one instant renew once. The key sweep needs the same guard,
// where it is `onlyIfLatest`: without it a sweep that ran twice -- or one
// that raced an on-demand renewal -- would stack versions for one trigger.
func TestASweptCertificateRenewsOnlyOnce(t *testing.T) {
	srv, h := newTestVault(t)
	if code, _, _ := call(t, srv, "POST", "/certificates/once/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`)); code != 202 {
		t.Fatal("create failed")
	}
	v := h.Store().Vault("kv-nimbus")
	leaf, _ := x509.ParseCertificate(v.Certificate("once").Latest().DER)
	due := leaf.NotAfter.Add(-29 * 24 * time.Hour)

	first := h.Store().SweepCertificates(due)
	second := h.Store().SweepCertificates(due)
	if first != 1 {
		t.Errorf("the first sweep renewed %d, want 1", first)
	}
	// The second sweep sees a certificate whose new expiry is a year out, so
	// its trigger has not fired again.
	if second != 0 {
		t.Errorf("the second sweep at the same instant renewed %d, want 0", second)
	}
	if got := len(v.Certificate("once").Versions); got != 2 {
		t.Errorf("versions = %d, want 2", got)
	}
}

// A soft-deleted certificate is not renewed: it is in the recycle bin, and
// renewing it would bring a version of something somebody deleted.
func TestADeletedCertificateIsNotRenewed(t *testing.T) {
	srv, h := newTestVault(t)
	if code, _, _ := call(t, srv, "POST", "/certificates/gone/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`)); code != 202 {
		t.Fatal("create failed")
	}
	v := h.Store().Vault("kv-nimbus")
	leaf, _ := x509.ParseCertificate(v.Certificate("gone").Latest().DER)
	if code, out, _ := call(t, srv, "DELETE", "/certificates/gone?api-version=7.4", ""); code != 200 {
		t.Fatalf("delete = %d: %v", code, out)
	}
	if n := h.Store().SweepCertificates(leaf.NotAfter.Add(-29 * 24 * time.Hour)); n != 0 {
		t.Errorf("a deleted certificate was renewed: swept %d", n)
	}
}

// The KEY sweep must not also rotate a certificate's key. It has skipped keys
// that back a certificate since key rotation was built; now that the
// certificate sweep renews them, that skip is what keeps one trigger from
// producing two new key versions.
func TestTheKeySweepStillLeavesACertificatesKeyAlone(t *testing.T) {
	srv, h := newTestVault(t)
	if code, _, _ := call(t, srv, "POST", "/certificates/bothsweeps/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`)); code != 202 {
		t.Fatal("create failed")
	}
	v := h.Store().Vault("kv-nimbus")
	// Give the certificate's KEY a rotation policy too, which a client can
	// do: the key is addressable under the certificate's name.
	if code, out, _ := call(t, srv, "PUT", "/keys/bothsweeps/rotationpolicy?api-version=7.4",
		`{"attributes":{"expiryTime":"P90D"},"lifetimeActions":[{"action":{"type":"Rotate"},`+
			`"trigger":{"timeAfterCreate":"P1D"}}]}`); code != 200 {
		t.Fatalf("set the key policy = %d: %v", code, out)
	}
	if n := h.Store().SweepRotation(time.Now().UTC().Add(2 * 24 * time.Hour)); n != 0 {
		t.Errorf("the key sweep rotated a certificate's key: rotated %d", n)
	}
	if got := len(v.Key("bothsweeps").Versions); got != 1 {
		t.Errorf("the certificate's key has %d versions, want 1", got)
	}
}

// A policy whose AutoRenew trigger a renewal could never satisfy is REFUSED
// at create, naming both numbers.
//
// This is where the behaviour moved. The earlier version of this test created
// such certificates and asserted the sweep ignored them -- which it does, and
// which is not enough: a client that wrote the policy was told nothing, and
// "accepted and inert" is the state this project keeps finding and does not
// want. What made it urgent was a measurement: `daysBeforeExpiry: 400` on a
// twelve-month certificate took it from 1 version to 6 in four seconds with
// az 2.90.0, because every renewal is also due at once.
func TestAnUnsatisfiableRenewalPolicyIsRefused(t *testing.T) {
	srv, _ := newTestVault(t)
	cases := []struct{ name, trigger, says string }{
		{"a trigger longer than the validity", `"days_before_expiry":400`, "360 days"},
		{"no trigger at all", ``, "needs a trigger"},
		{"a zero day trigger", `"days_before_expiry":0`, "needs a trigger"},
		{"a percentage of nothing", `"lifetime_percentage":0`, "needs a trigger"},
		{"a percentage over 99", `"lifetime_percentage":100`, "1 to 99"},
	}
	for _, c := range cases {
		code, out, _ := call(t, srv, "POST", "/certificates/unsat/create?api-version=7.4",
			renewPolicy("AutoRenew", c.trigger))
		if code != 400 {
			t.Errorf("%s = %d, want 400: %v", c.name, code, out)
			continue
		}
		if msg := mustJSON(out); !strings.Contains(msg, c.says) {
			t.Errorf("%s: the refusal does not mention %q: %s", c.name, c.says, msg)
		}
	}
}

// The sweep ALSO leaves such a certificate alone, for one stored before the
// create check existed -- which no create can revisit. Built directly,
// because the create path now refuses to make one.
func TestTheSweepLeavesAnUnsatisfiableTriggerAlone(t *testing.T) {
	srv, h := newTestVault(t)
	if code, out, _ := call(t, srv, "POST", "/certificates/legacy/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`)); code != 202 {
		t.Fatalf("create = %d: %v", code, out)
	}
	v := h.Store().Vault("kv-nimbus")
	// Rewrite the stored policy to the one a pre-check Nimbus could hold.
	cur := v.Certificate("legacy").Latest()
	stored := v.Certs["legacy"].Latest()
	stored.Policy = json.RawMessage(strings.TrimPrefix(strings.TrimSuffix(
		renewPolicy("AutoRenew", `"days_before_expiry":400`), "}"), `{"policy":`))
	leaf, _ := x509.ParseCertificate(cur.DER)
	if n := h.Store().SweepCertificates(leaf.NotAfter.Add(time.Hour)); n != 0 {
		t.Errorf("the sweep renewed a certificate whose trigger it cannot satisfy: swept %d", n)
	}
	if got := len(v.Certificate("legacy").Versions); got != 1 {
		t.Errorf("versions = %d, want 1", got)
	}
}

// The renewal is saved: a renewed certificate that vanished on restart would
// be worse than one that never renewed, because the client would have been
// told its new version existed.
func TestARenewalIsPersisted(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(store)
	h.BaseURI = func(name string) string { return "https://" + name + ".vault.nimbus.localhost:4701/" }
	store.CreateVault("kv-nimbus")
	srv := serverFor(t, h)

	if code, out, _ := call(t, srv, "POST", "/certificates/kept/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`)); code != 202 {
		t.Fatalf("create = %d: %v", code, out)
	}
	v := store.Vault("kv-nimbus")
	leaf, _ := x509.ParseCertificate(v.Certificate("kept").Latest().DER)
	if n := store.SweepCertificates(leaf.NotAfter.Add(-29 * 24 * time.Hour)); n != 1 {
		t.Fatalf("sweep renewed %d", n)
	}

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	c := reloaded.Vault("kv-nimbus").Certificate("kept")
	if c == nil || len(c.Versions) != 2 {
		t.Fatalf("after a reload the certificate has %v versions, want 2", c)
	}
	if k := reloaded.Vault("kv-nimbus").Key("kept"); k == nil || len(k.Versions) != 2 {
		t.Error("the renewed key version did not reload")
	}
}

// A policy naming an action Nimbus does not know is left alone rather than
// guessed at, and the certificate is not renewed on it.
func TestAnUnknownLifetimeActionDoesNotRenew(t *testing.T) {
	srv, h := newTestVault(t)
	if code, _, _ := call(t, srv, "POST", "/certificates/unknown/create?api-version=7.4",
		renewPolicy("SomethingElse", `"days_before_expiry":30`)); code != 202 {
		t.Fatal("create failed")
	}
	v := h.Store().Vault("kv-nimbus")
	leaf, _ := x509.ParseCertificate(v.Certificate("unknown").Latest().DER)
	if n := h.Store().SweepCertificates(leaf.NotAfter.Add(-time.Hour)); n != 0 {
		t.Errorf("an unknown action renewed the certificate: swept %d", n)
	}
	if !strings.Contains(string(v.Certificate("unknown").Latest().Policy), "SomethingElse") {
		t.Error("the unknown action was dropped from the stored policy")
	}
}

// The onlyIfLatest guard, asserted DIRECTLY.
//
// A timing test cannot reach it: the sweep's second pass legitimately finds
// nothing due, because a renewal moves the expiry a year out, so
// TestASweptCertificateRenewsOnlyOnce passes with the guard removed -- proven
// by injecting its removal. What the guard is for is a renewal that lands
// while another is in flight, which no test here can schedule. So the
// invariant is read off the function instead: a renewal conditional on a
// version that is no longer current must do nothing and say so, rather than
// stacking a second version on top. The same guard RotateKey has, for the
// same reason.
func TestARenewalConditionalOnAnOldVersionDoesNothing(t *testing.T) {
	srv, h := newTestVault(t)
	if code, out, _ := call(t, srv, "POST", "/certificates/cond/create?api-version=7.4",
		renewPolicy("AutoRenew", `"days_before_expiry":30`)); code != 202 {
		t.Fatalf("create = %d: %v", code, out)
	}
	v := h.Store().Vault("kv-nimbus")
	first := v.Certificate("cond").Latest().Version
	now := time.Now().UTC()

	// One renewal conditional on the version that really is current: it runs.
	ver, err := v.RenewCertificate("cond", now, first)
	if err != nil || ver == nil {
		t.Fatalf("the first renewal did not run: %v %v", ver, err)
	}
	if got := len(v.Certificate("cond").Versions); got != 2 {
		t.Fatalf("versions = %d, want 2", got)
	}

	// A second renewal conditional on the version that was current BEFORE it
	// must do nothing -- neither an error nor a version.
	ver, err = v.RenewCertificate("cond", now, first)
	if err != nil {
		t.Errorf("a stale conditional renewal errored instead of declining: %v", err)
	}
	if ver != nil {
		t.Error("a renewal conditional on an old version added a version anyway")
	}
	if got := len(v.Certificate("cond").Versions); got != 2 {
		t.Errorf("versions after the stale renewal = %d, want 2", got)
	}
	// And the key and secret did not gain a version either: the three move
	// together or not at all.
	if got := len(v.Key("cond").Versions); got != 2 {
		t.Errorf("the key has %d versions, want 2", got)
	}
	if got := len(v.Secret("cond").Versions); got != 2 {
		t.Errorf("the secret has %d versions, want 2", got)
	}
}
