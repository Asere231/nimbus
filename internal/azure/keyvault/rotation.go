package keyvault

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// KEY ROTATION: a policy stored on a key, a verb that rotates one now, and a
// sweep that rotates when the policy says to.
//
// The shape is the one both clients send. azurerm 4.81.0 PUTs, for
// `rotation_policy { automatic { time_before_expiry = "P30D" }
// expire_after = "P90D" notify_before_expiry = "P29D" }`,
//
//	{"attributes":{"expiryTime":"P90D"},"lifetimeActions":[
//	  {"action":{"type":"Notify"},"trigger":{"timeBeforeExpiry":"P29D"}},
//	  {"action":{"type":"Rotate"},"trigger":{"timeBeforeExpiry":"P30D"}}]}
//
// to /keys/{name}/rotationpolicy, and azure-keyvault-keys' KeyRotationPolicy
// model has the same fields. azurerm reads the policy back and compares its
// durations as STRINGS, so they are stored and returned exactly as sent.
//
// What a rotation does: a NEW version of the same type, size and operations,
// carrying the current version's tags, which becomes current. Older versions
// are untouched. If the policy has an expiryTime, the new version expires
// that long after it was made -- "the expiry time of the policy that will be
// applied on new key versions", in the SDK's own words.
//
// What is deliberately NOT done:
//   - Notify is stored and returned and never fires. In Azure it raises an
//     Event Grid event; nothing here delivers Key Vault events.
//   - No minimum is enforced on a Notify trigger: no page read states one. A
//     Rotate trigger and the expiry have theirs; see belowMinimum.
//   - Secrets and certificates do not rotate: the policy is a key's.

// RotationPolicy is a key's rotation policy. It is the wire shape, so a
// policy round-trips through json without a second representation.
type RotationPolicy struct {
	LifetimeActions []LifetimeAction `json:"lifetimeActions"`
	ExpiryTime      string           `json:"expiryTime,omitempty"`
	Created         time.Time        `json:"created"`
	Updated         time.Time        `json:"updated"`
}

// LifetimeAction is one trigger and what it does.
type LifetimeAction struct {
	Trigger LifetimeTrigger `json:"trigger"`
	Action  struct {
		Type string `json:"type"`
	} `json:"action"`
}

// LifetimeTrigger holds exactly one of its two durations.
type LifetimeTrigger struct {
	TimeAfterCreate  string `json:"timeAfterCreate,omitempty"`
	TimeBeforeExpiry string `json:"timeBeforeExpiry,omitempty"`
}

// isoDuration is ISO 8601's PnYnMnWnDTnHnMnS, which is what every duration
// in a rotation policy is written as.
var isoDuration = regexp.MustCompile(`^P(?:(\d+)Y)?(?:(\d+)M)?(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

// period is a parsed ISO 8601 duration. Years, months and days are calendar
// units -- P1M is not a fixed number of seconds -- so it is applied to an
// instant rather than converted to a time.Duration.
type period struct{ y, mo, d, h, mi, s int }

func parsePeriod(s string) (period, bool) {
	m := isoDuration.FindStringSubmatch(s)
	if m == nil || s == "P" || strings.HasSuffix(s, "T") {
		return period{}, false
	}
	n := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
	return period{y: n(1), mo: n(2), d: n(3)*7 + n(4), h: n(5), mi: n(6), s: n(7)}, true
}

// add applies the period in UTC: AddDate works in the time's own zone, and a
// daylight-saving boundary in a local zone would move the answer by an hour
// (the certificate-span lesson in CLAUDE.md).
func (p period) add(t time.Time, sign int) time.Time {
	t = t.UTC().AddDate(sign*p.y, sign*p.mo, sign*p.d)
	return t.Add(time.Duration(sign) * (time.Duration(p.h)*time.Hour +
		time.Duration(p.mi)*time.Minute + time.Duration(p.s)*time.Second))
}

// validatePolicy names the first thing about a policy that cannot be read,
// or returns "". Something unreadable is refused rather than ignored: a
// trigger that was silently dropped is a key that never rotates while its
// configuration says it does.
func validatePolicy(p *RotationPolicy) string {
	if p.ExpiryTime != "" {
		if _, ok := parsePeriod(p.ExpiryTime); !ok {
			return fmt.Sprintf("expiryTime %q is not an ISO 8601 duration such as P90D.", p.ExpiryTime)
		}
	}
	rotates := 0
	for i, a := range p.LifetimeActions {
		switch {
		case strings.EqualFold(a.Action.Type, "Rotate"):
			rotates++
		case strings.EqualFold(a.Action.Type, "Notify"):
		default:
			return fmt.Sprintf("lifetimeActions[%d] has action type %q; it must be Rotate or Notify.", i, a.Action.Type)
		}
		after, before := a.Trigger.TimeAfterCreate, a.Trigger.TimeBeforeExpiry
		switch {
		case after != "" && before != "":
			return fmt.Sprintf("lifetimeActions[%d] sets both timeAfterCreate and timeBeforeExpiry; a trigger has one.", i)
		case after == "" && before == "":
			return fmt.Sprintf("lifetimeActions[%d] has no trigger: set timeAfterCreate or timeBeforeExpiry.", i)
		}
		for _, d := range []string{after, before} {
			if d == "" {
				continue
			}
			if _, ok := parsePeriod(d); !ok {
				return fmt.Sprintf("lifetimeActions[%d] trigger %q is not an ISO 8601 duration such as P30D.", i, d)
			}
		}
	}
	if rotates > 1 {
		return "A rotation policy has at most one Rotate action; this one has " + strconv.Itoa(rotates) + "."
	}
	return belowMinimum(p)
}

// Microsoft's minimums, read 2026-12-19. The key-rotation page: "Rotation
// time: key rotation interval. The minimum value is seven days from creation
// and seven days from expiration time". The Update Key Rotation Policy
// reference, on expiryTime: "It should be at least 28 days."
const (
	minRotateMargin = 7 * 24 * time.Hour
	minKeyExpiry    = 28 * 24 * time.Hour
)

// belowMinimum names the first minimum a policy breaks, or returns "". Its
// durations have already been read by validatePolicy.
//
// Either trigger fixes one end of the interval and the policy's expiry gives
// the other, so both margins are checked whichever trigger was sent; with no
// expiryTime there is no other end, and only the one sent is. A month is not a
// fixed number of days, so the durations are laid out from one fixed date --
// not from today, or the same policy would be taken in May and refused in
// February. Only WRITING a policy is judged: one saved earlier still loads.
func belowMinimum(p *RotationPolicy) string {
	created := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	var expires time.Time
	if p.ExpiryTime != "" {
		d, _ := parsePeriod(p.ExpiryTime)
		if expires = d.add(created, 1); expires.Sub(created) < minKeyExpiry {
			return fmt.Sprintf("expiryTime %q is too short: it must be at least 28 days.", p.ExpiryTime)
		}
	}
	trig, ok := p.rotateTrigger()
	if !ok {
		return ""
	}
	sent := trig.TimeAfterCreate + trig.TimeBeforeExpiry // exactly one is set
	d, _ := parsePeriod(sent)
	tooSoon := fmt.Sprintf("The Rotate trigger %q is too soon: a rotation must be at least 7 days after the key version was created.", sent)
	tooLate := fmt.Sprintf("The Rotate trigger %q is too late: a rotation must be at least 7 days before the key version expires.", sent)
	if trig.TimeAfterCreate != "" {
		at := d.add(created, 1)
		if at.Sub(created) < minRotateMargin {
			return tooSoon
		}
		if !expires.IsZero() && expires.Sub(at) < minRotateMargin {
			return tooLate
		}
		return ""
	}
	if expires.IsZero() {
		if d.add(created, 1).Sub(created) < minRotateMargin {
			return tooLate
		}
		return ""
	}
	at := d.add(expires, -1)
	if expires.Sub(at) < minRotateMargin {
		return tooLate
	}
	if at.Sub(created) < minRotateMargin {
		return tooSoon
	}
	return ""
}

// rotateTrigger returns the policy's Rotate trigger, if it has one.
func (p *RotationPolicy) rotateTrigger() (LifetimeTrigger, bool) {
	if p == nil {
		return LifetimeTrigger{}, false
	}
	for _, a := range p.LifetimeActions {
		if strings.EqualFold(a.Action.Type, "Rotate") {
			return a.Trigger, true
		}
	}
	return LifetimeTrigger{}, false
}

// dueAt is when the current version should be replaced, or false if it never
// will be. timeBeforeExpiry is measured from the version's OWN expiry, so a
// version with none has nothing to be before and is never due -- rather than
// inventing an expiry the configuration never gave it.
func dueAt(trig LifetimeTrigger, cur *KeyVersion) (time.Time, bool) {
	if trig.TimeAfterCreate != "" {
		p, _ := parsePeriod(trig.TimeAfterCreate)
		return p.add(cur.Created, 1), true
	}
	if trig.TimeBeforeExpiry != "" && cur.Expires != nil {
		p, _ := parsePeriod(trig.TimeBeforeExpiry)
		return p.add(*cur.Expires, -1), true
	}
	return time.Time{}, false
}

// SetRotationPolicy stores a key's policy. Created is kept across updates.
func (v *Vault) SetRotationPolicy(name string, p *RotationPolicy, now time.Time) *RotationPolicy {
	v.mu.Lock()
	defer v.mu.Unlock()
	k := v.Keys[strings.ToLower(name)]
	if k == nil {
		return nil
	}
	p.Created, p.Updated = now, now
	if k.Policy != nil {
		p.Created = k.Policy.Created
	}
	if p.LifetimeActions == nil {
		p.LifetimeActions = []LifetimeAction{}
	}
	k.Policy = p
	return p
}

// RotateKey makes a new current version of a key, as of `now`.
//
// `onlyIfLatest`, when not empty, makes the rotation conditional on that
// still being the current version -- which is how the sweep avoids rotating
// twice when an on-demand rotate lands between its check and its write.
func (v *Vault) RotateKey(name string, now time.Time, onlyIfLatest string) (*KeyVersion, error) {
	v.mu.Lock()
	k := v.Keys[strings.ToLower(name)]
	if k == nil || k.Latest() == nil {
		v.mu.Unlock()
		return nil, errKeyMissing
	}
	cur := k.Latest()
	policy := k.Policy
	v.mu.Unlock()

	// Key generation is slow (an RSA 4096 takes a visible moment), so it
	// happens outside the lock.
	size := 0
	if cur.RSA != nil {
		size = cur.RSA.N.BitLen()
	}
	ver := &KeyVersion{
		Version: newVersion(),
		Kty:     cur.Kty, Curve: cur.Curve,
		Ops:     append([]string(nil), cur.Ops...),
		Tags:    copyTags(cur.Tags),
		Enabled: true,
		Created: now.UTC(), Updated: now.UTC(),
	}
	if err := generateMaterial(ver, size); err != nil {
		return nil, err
	}
	if policy != nil && policy.ExpiryTime != "" {
		if p, ok := parsePeriod(policy.ExpiryTime); ok {
			exp := p.add(ver.Created, 1)
			ver.Expires = &exp
		}
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	k = v.Keys[strings.ToLower(name)]
	if k == nil {
		return nil, errKeyMissing
	}
	if onlyIfLatest != "" && (k.Latest() == nil || k.Latest().Version != onlyIfLatest) {
		return nil, nil
	}
	k.Versions = append(k.Versions, ver)
	return ver.snapshot(), nil
}

var errKeyMissing = fmt.Errorf("key not found")

func copyTags(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// SweepRotation rotates every live key whose policy says it is due at `now`,
// and returns how many it rotated.
//
// `now` is a parameter rather than time.Now(), as in the S3 lifecycle and
// DynamoDB TTL sweeps: rotation is measured in days, so a test that could
// only ask about the present would be asserting nothing. Each rotation
// creates a version, which resets the clock it is measured from -- so a key
// rotates once per trigger, however often the sweep runs.
func (s *Store) SweepRotation(now time.Time) int {
	rotated := 0
	for _, v := range s.Vaults() {
		type due struct{ name, version string }
		var todo []due
		v.mu.Lock()
		for _, k := range v.Keys {
			trig, ok := k.Policy.rotateTrigger()
			cur := k.Latest()
			if !ok || cur == nil || v.Certs[strings.ToLower(k.Name)] != nil {
				continue
			}
			if at, ok := dueAt(trig, cur); ok && !now.Before(at) {
				todo = append(todo, due{k.Name, cur.Version})
			}
		}
		v.mu.Unlock()

		var made []struct {
			name string
			ver  *KeyVersion
		}
		for _, d := range todo {
			if ver, err := v.RotateKey(d.name, now, d.version); err == nil && ver != nil {
				rotated++
				made = append(made, struct {
					name string
					ver  *KeyVersion
				}{d.name, ver})
			}
		}
		if len(made) > 0 {
			s.Save(v)
		}
		for _, m := range made {
			s.keyVersionEvent(v, m.name, m.ver)
		}
	}
	return rotated
}

// serveRotationPolicy is GET and PUT /keys/{name}/rotationpolicy.
//
// GET with no policy is 404 RotationPolicyNotFound, which azurerm handles
// deliberately (response.WasNotFound in its read, v4.81.0). Removing the
// rotation_policy block does not DELETE anything: azurerm PUTs
// {"lifetimeActions":[]}, which is stored as an empty policy and read back
// as one, which its flatten turns into no block.
func (h *Handler) serveRotationPolicy(w http.ResponseWriter, r *http.Request, v *Vault, name string) string {
	k := v.Key(name)
	if k == nil {
		return h.keyNotFound(w, v, name)
	}
	switch r.Method {
	case http.MethodGet:
		v.mu.Lock()
		p := k.Policy
		v.mu.Unlock()
		if p == nil {
			WriteError(w, 404, "RotationPolicyNotFound", "Key %s has no rotation policy.", name)
			return ""
		}
		writeJSON(w, 200, h.policyJSON(v, name, p))
		return ""
	case http.MethodPut:
		var req struct {
			LifetimeActions []LifetimeAction `json:"lifetimeActions"`
			Attributes      struct {
				ExpiryTime string `json:"expiryTime"`
			} `json:"attributes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			WriteError(w, 400, "BadParameter", "The request body is not a valid rotation policy: %v", err)
			return ""
		}
		p := &RotationPolicy{LifetimeActions: req.LifetimeActions, ExpiryTime: req.Attributes.ExpiryTime}
		if msg := validatePolicy(p); msg != "" {
			WriteError(w, 400, "BadParameter", "%s", msg)
			return "refused rotation policy: " + msg
		}
		stored := v.SetRotationPolicy(name, p, time.Now().UTC())
		if stored == nil {
			return h.keyNotFound(w, v, name)
		}
		h.store.Save(v)
		writeJSON(w, 200, h.policyJSON(v, name, stored))
		return "set rotation policy for " + name
	}
	return methodNotAllowed(w, r)
}

func (h *Handler) policyJSON(v *Vault, name string, p *RotationPolicy) map[string]any {
	attrs := map[string]any{"created": p.Created.Unix(), "updated": p.Updated.Unix()}
	if p.ExpiryTime != "" {
		attrs["expiryTime"] = p.ExpiryTime
	}
	acts := p.LifetimeActions
	if acts == nil {
		acts = []LifetimeAction{}
	}
	return map[string]any{
		"id":              h.baseURI(v) + "keys/" + name + "/rotationpolicy",
		"lifetimeActions": acts,
		"attributes":      attrs,
	}
}

// rotateKey is POST /keys/{name}/rotate: `az keyvault key rotate` and the
// SDK's rotate_key. It answers the new version's bundle.
func (h *Handler) rotateKey(w http.ResponseWriter, r *http.Request, v *Vault, name string) string {
	if r.Method != http.MethodPost {
		return methodNotAllowed(w, r)
	}
	if v.Key(name) == nil {
		return h.keyNotFound(w, v, name)
	}
	// A certificate's key is managed by the certificate: rotating it alone
	// would leave the certificate's x509 naming a key it no longer holds.
	if v.Certificate(name) != nil {
		WriteError(w, 400, "BadParameter",
			"Key %s backs a certificate of the same name and is managed by it; rotate the certificate instead.", name)
		return "refused rotating a certificate's key: " + name
	}
	ver, err := v.RotateKey(name, time.Now(), "")
	if err != nil {
		if err == errKeyMissing {
			return h.keyNotFound(w, v, name)
		}
		WriteError(w, 500, "InternalError", "Rotating key %s failed: %v", name, err)
		return ""
	}
	h.store.Save(v)
	h.store.keyVersionEvent(v, name, ver)
	writeJSON(w, 200, h.keyBundleJSON(v, v.Key(name), ver))
	return "rotated key " + name
}
