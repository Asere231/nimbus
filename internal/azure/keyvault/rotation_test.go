package keyvault

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// azurermPolicy is the body azurerm 4.81.0 PUTs for
//
//	rotation_policy {
//	  automatic { time_before_expiry = "P30D" }
//	  expire_after         = "P90D"
//	  notify_before_expiry = "P29D"
//	}
//
// captured byte for byte from a TF_LOG=DEBUG apply against Nimbus. The order
// of the actions is the provider's (Notify first), and azurerm compares what
// it reads back as STRINGS, so the policy must come back exactly as sent.
const azurermPolicy = `{"attributes":{"expiryTime":"P90D"},"lifetimeActions":[` +
	`{"action":{"type":"Notify"},"trigger":{"timeBeforeExpiry":"P29D"}},` +
	`{"action":{"type":"Rotate"},"trigger":{"timeBeforeExpiry":"P30D"}}]}`

func putPolicy(t *testing.T, srv *httptest.Server, name, body string) map[string]any {
	t.Helper()
	code, out, _ := call(t, srv, "PUT", "/keys/"+name+"/rotationpolicy?api-version=7.4", body)
	if code != 200 {
		t.Fatalf("PUT rotation policy for %s = %d: %v", name, code, out)
	}
	return out
}

func TestARotationPolicyRoundTripsExactly(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateKey(t, srv, "rot", `{"kty":"RSA","key_size":2048,"key_ops":["sign","verify"]}`)

	var sent map[string]any
	_ = json.Unmarshal([]byte(azurermPolicy), &sent)

	put := putPolicy(t, srv, "rot", azurermPolicy)
	code, got, _ := call(t, srv, "GET", "/keys/rot/rotationpolicy?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("GET rotation policy = %d: %v", code, got)
	}
	for label, body := range map[string]map[string]any{"PUT response": put, "GET": got} {
		if mustJSON(body["lifetimeActions"]) != mustJSON(sent["lifetimeActions"]) {
			t.Errorf("%s lifetimeActions = %s, want exactly %s",
				label, mustJSON(body["lifetimeActions"]), mustJSON(sent["lifetimeActions"]))
		}
		attrs, _ := body["attributes"].(map[string]any)
		if attrs["expiryTime"] != "P90D" {
			t.Errorf("%s expiryTime = %v, want P90D", label, attrs["expiryTime"])
		}
		if attrs["created"] == nil || attrs["updated"] == nil {
			t.Errorf("%s attributes carry no created/updated: %v", label, attrs)
		}
		if body["id"] != "https://kv-nimbus.vault.nimbus.localhost:4701/keys/rot/rotationpolicy" {
			t.Errorf("%s id = %v", label, body["id"])
		}
	}
}

// Removing the rotation_policy block makes azurerm PUT {"lifetimeActions":[]}
// with no attributes (expandKeyVaultKeyRotationPolicy, v4.81.0) -- there is
// no DELETE. Its flatten then turns an empty list into no block, so the
// read-back must be an empty list and no expiryTime, not the old policy.
func TestAnEmptyPolicyClearsTheOldOne(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateKey(t, srv, "rot", `{"kty":"RSA","key_size":2048}`)
	putPolicy(t, srv, "rot", azurermPolicy)
	putPolicy(t, srv, "rot", `{"lifetimeActions":[]}`)

	_, got, _ := call(t, srv, "GET", "/keys/rot/rotationpolicy?api-version=7.4", "")
	if acts, ok := got["lifetimeActions"].([]any); !ok || len(acts) != 0 {
		t.Errorf("lifetimeActions = %v, want an empty list", got["lifetimeActions"])
	}
	if attrs, _ := got["attributes"].(map[string]any); attrs["expiryTime"] != nil {
		t.Errorf("expiryTime survived an empty policy: %v", attrs["expiryTime"])
	}
}

func TestAnUnreadableRotationPolicyIsRefusedByName(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateKey(t, srv, "rot", `{"kty":"RSA","key_size":2048}`)
	cases := []struct{ name, body, named string }{
		{"duration in words", `{"lifetimeActions":[{"action":{"type":"Rotate"},"trigger":{"timeAfterCreate":"30 days"}}]}`, "30 days"},
		{"expiry not a duration", `{"attributes":{"expiryTime":"soon"},"lifetimeActions":[]}`, "soon"},
		{"unknown action", `{"lifetimeActions":[{"action":{"type":"Delete"},"trigger":{"timeAfterCreate":"P30D"}}]}`, "Delete"},
		{"both triggers", `{"lifetimeActions":[{"action":{"type":"Rotate"},"trigger":{"timeAfterCreate":"P30D","timeBeforeExpiry":"P10D"}}]}`, "both"},
		{"no trigger", `{"lifetimeActions":[{"action":{"type":"Rotate"},"trigger":{}}]}`, "trigger"},
		{"two rotates", `{"lifetimeActions":[{"action":{"type":"Rotate"},"trigger":{"timeAfterCreate":"P30D"}},{"action":{"type":"rotate"},"trigger":{"timeAfterCreate":"P60D"}}]}`, "Rotate"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, body, _ := call(t, srv, "PUT", "/keys/rot/rotationpolicy?api-version=7.4", c.body)
			if code != 400 {
				t.Fatalf("= %d, want 400: %v", code, body)
			}
			msg, _ := body["error"].(map[string]any)["message"].(string)
			if !strings.Contains(msg, c.named) {
				t.Errorf("refusal does not name %q: %s", c.named, msg)
			}
		})
	}
	// A refused policy leaves no policy behind.
	if code, _, _ := call(t, srv, "GET", "/keys/rot/rotationpolicy?api-version=7.4", ""); code != 404 {
		t.Errorf("after only refused PUTs the policy reads %d, want 404", code)
	}
}

// POST /keys/{name}/rotate is `az keyvault key rotate` and the SDK's
// rotate_key: a NEW version, of the same type, size and operations, which
// becomes current. Nothing about the old version changes.
func TestRotateMakesANewCurrentVersion(t *testing.T) {
	srv, _ := newTestVault(t)
	first := mustCreateKey(t, srv, "rot", `{"kty":"RSA","key_size":3072,"key_ops":["sign","verify"],"tags":{"team":"pay"}}`)
	putPolicy(t, srv, "rot", azurermPolicy)

	code, rotated, _ := call(t, srv, "POST", "/keys/rot/rotate?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("rotate = %d: %v", code, rotated)
	}
	oldKid := first["key"].(map[string]any)["kid"].(string)
	newKey := rotated["key"].(map[string]any)
	if newKey["kid"] == oldKid {
		t.Fatal("rotate returned the same version")
	}
	if newKey["n"] == first["key"].(map[string]any)["n"] {
		t.Error("the rotated version has the same key material")
	}
	if got := len(decodeB64(t, newKey["n"].(string))) * 8; got != 3072 {
		t.Errorf("rotated key size = %d bits, want 3072 like the version it replaced", got)
	}
	if mustJSON(newKey["key_ops"]) != mustJSON([]string{"sign", "verify"}) {
		t.Errorf("rotated key_ops = %v", newKey["key_ops"])
	}
	if tags, _ := rotated["tags"].(map[string]any); tags["team"] != "pay" {
		t.Errorf("rotated version lost its tags: %v", rotated["tags"])
	}

	// The policy's expiryTime is applied to the NEW version.
	attrs := rotated["attributes"].(map[string]any)
	created, _ := attrs["created"].(float64)
	exp, _ := attrs["exp"].(float64)
	if exp != created+90*24*3600 {
		t.Errorf("rotated version exp = %v, want created + P90D = %v", exp, created+90*24*3600)
	}

	_, latest, _ := call(t, srv, "GET", "/keys/rot?api-version=7.4", "")
	if latest["key"].(map[string]any)["kid"] != newKey["kid"] {
		t.Error("a read after rotation does not return the new version")
	}
	code, old, _ := call(t, srv, "GET", "/keys/rot/"+lastSegment(oldKid)+"?api-version=7.4", "")
	if code != 200 || old["key"].(map[string]any)["n"] != first["key"].(map[string]any)["n"] {
		t.Errorf("the old version changed or vanished: %d %v", code, old)
	}
	if _, ok := old["attributes"].(map[string]any)["exp"]; ok {
		t.Error("rotation gave the OLD version an expiry")
	}

	// A key that backs a certificate is managed by it and is not rotated on
	// its own: the certificate would then point at a key it does not hold.
	mustCreateCert(t, srv, "web", selfSignedPolicy("CN=web.nimbus.localhost"))
	code, body, _ := call(t, srv, "POST", "/keys/web/rotate?api-version=7.4", "")
	if code != 400 || !strings.Contains(mustJSON(body), "certificate") {
		t.Errorf("rotating a certificate's key = %d %v, want 400 naming the certificate", code, body)
	}
	if code, _, _ := call(t, srv, "POST", "/keys/absent/rotate?api-version=7.4", ""); code != 404 {
		t.Errorf("rotating a missing key = %d, want 404", code)
	}
}

// The sweep is the automatic half. `now` is a parameter, as the S3
// lifecycle and DynamoDB TTL sweeps take it, because rotation is measured in
// days: a test that could only ask about the present would assert nothing.
func TestTheSweepRotatesAtItsTriggerAndNotBefore(t *testing.T) {
	srv, h := newTestVault(t)
	mustCreateKey(t, srv, "after", `{"kty":"EC","crv":"P-256"}`)
	putPolicy(t, srv, "after", `{"lifetimeActions":[{"action":{"type":"Rotate"},"trigger":{"timeAfterCreate":"P30D"}}]}`)
	v := h.Store().Vault("kv-nimbus")
	created := v.Key("after").Latest().Created

	if n := h.Store().SweepRotation(created.Add(30*24*time.Hour - time.Second)); n != 0 {
		t.Fatalf("one second before the trigger, the sweep rotated %d", n)
	}
	if got := len(v.Key("after").Versions); got != 1 {
		t.Fatalf("versions before the trigger = %d, want 1", got)
	}
	at := created.Add(30 * 24 * time.Hour)
	if n := h.Store().SweepRotation(at); n != 1 {
		t.Fatalf("at the trigger the sweep rotated %d, want 1", n)
	}
	k := v.Key("after")
	if len(k.Versions) != 2 || k.Latest().Version == k.Versions[0].Version {
		t.Fatalf("after the trigger: %d versions, latest %s", len(k.Versions), k.Latest().Version)
	}
	// Once per version: the rotation reset the clock it is measured from.
	if n := h.Store().SweepRotation(at); n != 0 {
		t.Errorf("a second sweep at the same instant rotated %d more", n)
	}
	if _, body, _ := call(t, srv, "GET", "/keys/after?api-version=7.4", ""); lastSegment(body["key"].(map[string]any)["kid"].(string)) != k.Latest().Version {
		t.Error("a read after an automatic rotation does not return the new version")
	}

	// timeBeforeExpiry is measured from the CURRENT version's exp. A
	// version with no exp has nothing to be before, so it never fires --
	// however far in the future the sweep is asked about.
	mustCreateKey(t, srv, "before", `{"kty":"EC","crv":"P-256"}`)
	putPolicy(t, srv, "before", azurermPolicy)
	// (The sweep covers every key, and "after" legitimately rotates again
	// ten years on, so the assertion is about "before" alone.)
	h.Store().SweepRotation(time.Now().Add(10 * 365 * 24 * time.Hour))
	if got := len(v.Key("before").Versions); got != 1 {
		t.Errorf("a version with no expiry was rotated by timeBeforeExpiry: %d versions", got)
	}
	// Rotating once applies expiryTime (P90D), after which P30D before it
	// is a real instant.
	call(t, srv, "POST", "/keys/before/rotate?api-version=7.4", "")
	exp := *v.Key("before").Latest().Expires
	if n := h.Store().SweepRotation(exp.Add(-30*24*time.Hour - time.Second)); n != 0 {
		t.Errorf("rotated before exp - P30D")
	}
	if n := h.Store().SweepRotation(exp.Add(-30 * 24 * time.Hour)); n != 1 {
		t.Errorf("did not rotate at exp - P30D")
	}

	// Notify never rotates, and a deleted key is not rotated.
	mustCreateKey(t, srv, "notify", `{"kty":"EC","crv":"P-256"}`)
	putPolicy(t, srv, "notify", `{"lifetimeActions":[{"action":{"type":"Notify"},"trigger":{"timeAfterCreate":"P1D"}}]}`)
	mustCreateKey(t, srv, "gone", `{"kty":"EC","crv":"P-256"}`)
	putPolicy(t, srv, "gone", `{"lifetimeActions":[{"action":{"type":"Rotate"},"trigger":{"timeAfterCreate":"P1D"}}]}`)
	call(t, srv, "DELETE", "/keys/gone?api-version=7.4", "")
	h.Store().SweepRotation(time.Now().Add(5 * 365 * 24 * time.Hour))
	if got := len(v.Key("notify").Versions); got != 1 {
		t.Errorf("a Notify-only policy rotated the key: %d versions", got)
	}
	if k := v.DeletedKey("gone"); k == nil || len(k.Versions) != 1 {
		t.Errorf("a deleted key was rotated")
	}
}

func TestARotationPolicySurvivesAReload(t *testing.T) {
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
	mustCreateKey(t, srv, "durable", `{"kty":"RSA","key_size":2048}`)
	before := putPolicy(t, srv, "durable", azurermPolicy)

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h2 := NewHandler(reloaded)
	h2.Login, h2.BaseURI = h.Login, h.BaseURI
	srv2 := serverFor(t, h2)

	code, after, _ := call(t, srv2, "GET", "/keys/durable/rotationpolicy?api-version=7.4", "")
	if code != 200 {
		t.Fatalf("the policy did not survive the reload: %d %v", code, after)
	}
	if mustJSON(after) != mustJSON(before) {
		t.Errorf("policy changed across a reload:\n before %s\n after  %s", mustJSON(before), mustJSON(after))
	}
}

func TestRotationHasItsOwnDataActions(t *testing.T) {
	const prefix = "Microsoft.KeyVault/vaults/"
	cases := []struct{ method, path, want string }{
		{"POST", "/keys/k/rotate", "keys/rotate/action"},
		{"GET", "/keys/k/rotationpolicy", "keyrotationpolicies/read"},
		{"PUT", "/keys/k/rotationpolicy", "keyrotationpolicies/write"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, c.path+"?api-version=7.4", nil)
		if got := DataActionFor(r, r.URL.Path); got != prefix+c.want {
			t.Errorf("%s %s = %q, want %q", c.method, c.path, got, prefix+c.want)
		}
	}
}
