package keyvault

import (
	"strings"
	"testing"
	"time"
)

// Microsoft's minimums for a rotation policy. "Rotation time: key rotation
// interval. The minimum value is seven days from creation and seven days from
// expiration time" (key-rotation how-to), and expiryTime "should be at least 28
// days" (Update Key Rotation Policy reference), both read 2026-12-19. Before
// this, a policy rotating a key one SECOND after its creation answered 200.
func TestARotationPolicyBelowMicrosoftsMinimumsIsRefused(t *testing.T) {
	srv, _ := newTestVault(t)
	mustCreateKey(t, srv, "k", `{"kty":"EC","crv":"P-256"}`)
	policy := func(expiry, action, trigger, d string) string {
		attrs := ""
		if expiry != "" {
			attrs = `"attributes":{"expiryTime":"` + expiry + `"},`
		}
		return `{` + attrs + `"lifetimeActions":[{"action":{"type":"` + action + `"},"trigger":{"` + trigger + `":"` + d + `"}}]}`
	}
	const after, before = "timeAfterCreate", "timeBeforeExpiry"
	for _, c := range []struct {
		name, body string
		code       int
		says       string // what the refusal must name
	}{
		{"a second after creation", policy("P90D", "Rotate", after, "PT1S"), 400, "after the key version was created"},
		{"six days after creation", policy("P90D", "Rotate", after, "P6D"), 400, "after the key version was created"},
		{"seven days after creation", policy("P90D", "Rotate", after, "P7D"), 200, ""},
		{"a week after creation", policy("P90D", "Rotate", after, "P1W"), 200, ""},
		{"168 hours after creation", policy("P90D", "Rotate", after, "PT168H"), 200, ""},
		{"no expiry at all", policy("", "Rotate", after, "P7D"), 200, ""},
		{"six days before expiry", policy("P90D", "Rotate", before, "P6D"), 400, "before the key version expires"},
		{"six days before, policy without expiry", policy("", "Rotate", before, "P6D"), 400, "before the key version expires"},
		{"seven days before, policy without expiry", policy("", "Rotate", before, "P7D"), 200, ""},
		{"seven days before expiry", policy("P90D", "Rotate", before, "P7D"), 200, ""},
		// The same two bounds, reached from the other trigger.
		{"after, leaving 6 days to expiry", policy("P90D", "Rotate", after, "P84D"), 400, "before the key version expires"},
		{"after, leaving 7 days to expiry", policy("P90D", "Rotate", after, "P83D"), 200, ""},
		{"after the expiry itself", policy("P28D", "Rotate", after, "P60D"), 400, "before the key version expires"},
		{"before, 6 days after creation", policy("P90D", "Rotate", before, "P84D"), 400, "after the key version was created"},
		{"before, 7 days after creation", policy("P90D", "Rotate", before, "P83D"), 200, ""},
		{"expiry of 27 days", policy("P27D", "Rotate", after, "P7D"), 400, "28 days"},
		{"expiry of 28 days", policy("P28D", "Rotate", after, "P7D"), 200, ""},
		{"expiry of a month", policy("P1M", "Rotate", after, "P7D"), 200, ""},
		// No page states a minimum for Notify, so none is enforced.
		{"notify a day before expiry", policy("P90D", "Notify", before, "P1D"), 200, ""},
		{"notify a day after creation", policy("P90D", "Notify", after, "P1D"), 200, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, body, _ := call(t, srv, "PUT", "/keys/k/rotationpolicy?api-version=7.4", c.body)
			if code != c.code {
				t.Fatalf("= %d, want %d: %v", code, c.code, body)
			}
			if c.says != "" {
				if msg, _ := body["error"].(map[string]any)["message"].(string); !strings.Contains(msg, c.says) {
					t.Errorf("the refusal does not say %q: %s", c.says, msg)
				}
			}
		})
	}
}

// The minimums are a rule about WRITING a policy. One a --persist directory
// kept from before them must still load, and still rotate: refusing to load it
// would take the key, or its rotation, away from somebody's lab.
func TestAPolicySavedBeforeTheMinimumsStillLoadsAndFires(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	store.CreateVault("kv-nimbus")
	srv := serverFor(t, NewHandler(store))
	mustCreateKey(t, srv, "old", `{"kty":"EC","crv":"P-256"}`)
	v := store.Vault("kv-nimbus")
	p := &RotationPolicy{LifetimeActions: []LifetimeAction{{Trigger: LifetimeTrigger{TimeAfterCreate: "P1D"}}}}
	p.LifetimeActions[0].Action.Type = "Rotate"
	v.SetRotationPolicy("old", p, time.Now().UTC())
	store.Save(v)

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	if n := reloaded.SweepRotation(time.Now().Add(25 * time.Hour)); n != 1 {
		t.Errorf("a policy saved before the minimums rotated %d keys, want 1", n)
	}
}
