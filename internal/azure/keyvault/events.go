package keyvault

import (
	"crypto/x509"
	"sort"
	"strings"
	"time"
)

// Key Vault EVENTS: what the vault reports about its objects, for Event Grid
// to deliver.
//
// Microsoft defines ten (event-grid/event-schema-key-vault.md, read
// 2026-12-17): New Version Created, Near Expiry and Expired for keys,
// secrets and certificates, and Vault Access Policy Changed. This package
// reports the first nine; an access policy is an ARM operation, so the azure
// package reports that one itself. Nothing here knows what a subscription is
// or where an event goes -- the sink does -- which is the separation
// Handler.Authorize and Handler.Expired already keep.
//
// What fires, and when:
//   - NewVersionCreated: a key's create, import, on-demand rotation and
//     sweep rotation; a secret's set; a certificate's create and renewal.
//     NOT a restore or a recover, which bring back versions that already
//     existed, and NOT the key and secret a certificate makes -- the
//     certificate reports itself. That last is Nimbus's choice: no page read
//     says whether Azure also reports the two, and doing so would wake a
//     subscriber filtered on SecretNewVersionCreated (a rotation function)
//     every time a certificate renewed.
//   - NearExpiry: a secret's and a certificate's at thirty days before the
//     CURRENT version's expiry ("The event is triggered 30 days before the
//     expiration date"); a key's at its rotation policy's NOTIFY trigger
//     ("The event time can be configured using key rotation policy"), and
//     not at all without one -- the configuration did not ask.
//   - Expired: at the current version's expiry.
//
// Each Near Expiry and Expired fires ONCE per version, and what has fired is
// persisted with the vault, so a --persist restart does not report it again.
// An object first seen already past both instants reports both, Near Expiry
// first. A key or secret that backs a certificate reports nothing of its
// own, for the same reason a certificate's create reports only itself.

// Event is one thing a vault reports. The azure package turns it into an
// Event Grid event: it knows the vault's ARM id and URI, which this package
// does not.
type Event struct {
	Type       string // e.g. "Microsoft.KeyVault.SecretNewVersionCreated"
	Vault      string // the vault's name, as created
	ObjectType string // "Key", "Secret" or "Certificate"
	ObjectName string
	Version    string
	NotBefore  *time.Time
	Expires    *time.Time
	Time       time.Time
}

const eventPrefix = "Microsoft.KeyVault."

// nearExpiryWindow is how long before expiry a secret or a certificate
// reports Near Expiry. Microsoft's figure, not configurable for those two.
const nearExpiryWindow = 30 * 24 * time.Hour

// SetEventSink installs the function events are handed to. nil reports
// nothing, which is what a Store with no Event Grid behind it does.
func (s *Store) SetEventSink(f func(Event)) {
	s.sinkMu.Lock()
	s.sink = f
	s.sinkMu.Unlock()
}

// emit hands an event to the sink. It must be called with NO vault lock
// held: the sink reads the ARM store and writes a queue.
func (s *Store) emit(e Event) {
	s.sinkMu.RLock()
	f := s.sink
	s.sinkMu.RUnlock()
	if f == nil {
		return
	}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	f(e)
}

func (s *Store) newVersionEvent(v *Vault, objType, name, version string, nbf, exp *time.Time) {
	s.emit(Event{
		Type: eventPrefix + objType + "NewVersionCreated", Vault: v.Name,
		ObjectType: objType, ObjectName: name, Version: version,
		NotBefore: nbf, Expires: exp,
	})
}

func (s *Store) keyVersionEvent(v *Vault, name string, ver *KeyVersion) {
	if ver != nil {
		s.newVersionEvent(v, "Key", name, ver.Version, ver.NotBefore, ver.Expires)
	}
}

func (s *Store) secretVersionEvent(v *Vault, name string, ver *SecretVersion) {
	if ver != nil {
		s.newVersionEvent(v, "Secret", name, ver.Version, ver.NotBefore, ver.Expires)
	}
}

func (s *Store) certVersionEvent(v *Vault, name string, ver *CertVersion) {
	if ver == nil {
		return
	}
	nbf, exp := certWindow(ver.DER)
	s.newVersionEvent(v, "Certificate", name, ver.Version, nbf, exp)
}

func certWindow(der []byte) (nbf, exp *time.Time) {
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil
	}
	a, b := leaf.NotBefore.UTC(), leaf.NotAfter.UTC()
	return &a, &b
}

// notifyAt is a key's Near Expiry instant: its rotation policy's Notify
// trigger, measured as a Rotate trigger is.
func (p *RotationPolicy) notifyAt(cur *KeyVersion) (time.Time, bool) {
	if p == nil {
		return time.Time{}, false
	}
	for _, a := range p.LifetimeActions {
		if strings.EqualFold(a.Action.Type, "Notify") {
			return dueAt(a.Trigger, cur)
		}
	}
	return time.Time{}, false
}

// SweepExpiry reports every Near Expiry and Expired that is due at `now` and
// has not been reported, and returns how many. `now` is an argument, as in
// the rotation and renewal sweeps, so a test can ask about day 70.
func (s *Store) SweepExpiry(now time.Time) int {
	sent := 0
	for _, v := range s.Vaults() {
		var due []Event
		v.mu.Lock()
		if v.Notified == nil {
			v.Notified = map[string]bool{}
		}
		check := func(objType, name, version string, near, exp *time.Time, nbf *time.Time) {
			for _, c := range []struct {
				kind string
				at   *time.Time
			}{{"NearExpiry", near}, {"Expired", exp}} {
				if c.at == nil || now.Before(*c.at) {
					continue
				}
				mark := strings.ToLower(objType + "/" + name + "/" + version + "/" + c.kind)
				if v.Notified[mark] {
					continue
				}
				v.Notified[mark] = true
				due = append(due, Event{
					Type: eventPrefix + objType + c.kind, Vault: v.Name,
					ObjectType: objType, ObjectName: name, Version: version,
					NotBefore: nbf, Expires: exp, Time: now.UTC(),
				})
			}
		}
		for _, k := range v.Keys {
			cur := k.Latest()
			if cur == nil || cur.Expires == nil || v.Certs[strings.ToLower(k.Name)] != nil {
				continue
			}
			var near *time.Time
			if at, ok := k.Policy.notifyAt(cur); ok {
				near = &at
			}
			check("Key", k.Name, cur.Version, near, cur.Expires, cur.NotBefore)
		}
		for _, sec := range v.Secrets {
			cur := sec.Latest()
			if cur == nil || cur.Expires == nil || v.Certs[strings.ToLower(sec.Name)] != nil {
				continue
			}
			near := cur.Expires.Add(-nearExpiryWindow)
			check("Secret", sec.Name, cur.Version, &near, cur.Expires, cur.NotBefore)
		}
		for _, c := range v.Certs {
			cur := c.Latest()
			if cur == nil {
				continue
			}
			nbf, exp := certWindow(cur.DER)
			if exp == nil {
				continue
			}
			near := exp.Add(-nearExpiryWindow)
			check("Certificate", c.Name, cur.Version, &near, exp, nbf)
		}
		v.mu.Unlock()

		if len(due) == 0 {
			continue
		}
		// Map order is random; a subscriber reading a queue deserves the
		// same order twice. Near Expiry before Expired for one object.
		sort.SliceStable(due, func(i, j int) bool {
			if due[i].ObjectName != due[j].ObjectName {
				return due[i].ObjectName < due[j].ObjectName
			}
			return strings.HasSuffix(due[i].Type, "NearExpiry") && !strings.HasSuffix(due[j].Type, "NearExpiry")
		})
		s.Save(v)
		for _, e := range due {
			s.emit(e)
			sent++
		}
	}
	return sent
}

func sortedNotified(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, on := range m {
		if on {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
