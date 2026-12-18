package keyvault

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// errCertMissing and errCertIssuerNotSelf stop a renewal that cannot be made.
// Neither reaches a client: a sweep has nobody to answer, so these are for
// the sweep's own bookkeeping and its count.
var (
	errCertMissing       = errors.New("the certificate is gone")
	errCertIssuerNotSelf = errors.New("the certificate's issuer is not Self")
)

// CERTIFICATE AUTO-RENEWAL: the certificate twin of the key rotation sweep.
//
// A certificate policy's `lifetime_actions` were stored and echoed back
// verbatim and never fired. Measured 2026-12-15 with azurerm 4.81.0: an
// `azurerm_key_vault_certificate` carrying `lifetime_action { action {
// action_type = "AutoRenew" } trigger { days_before_expiry = 30 } }` applied,
// planned clean, and read back intact -- so nothing was broken, and nothing
// renewed either.
//
// THE TWO VOCABULARIES ARE NOT THE SAME, which is the thing to know before
// reading either. A KEY's rotation policy lives at
// /keys/{name}/rotationpolicy with `Rotate` and `Notify` actions and
// `timeAfterCreate` / `timeBeforeExpiry` ISO-8601 triggers. A CERTIFICATE's
// lifetime actions live INSIDE its policy, carry `AutoRenew` and
// `EmailContacts` (CertificatePolicyAction, in azure-keyvault-certificates'
// enums), and trigger on `daysBeforeExpiry` or `lifetimePercentage` -- a
// number of days and a percentage, not durations. One concept spelled two
// ways, each invisible to the other's client.
//
// What a renewal DOES: a new version of all three objects -- the
// certificate, its key and its secret -- signed Self with a fresh key, for
// the same subject and SANs, carrying the same policy so the NEXT renewal is
// still scheduled. Older versions are untouched and stay addressable.
//
// What it deliberately does NOT do:
//   - EmailContacts never fires. Nimbus delivers no mail and has no Event
//     Grid delivery, so it is recorded and inert, exactly as a key policy's
//     Notify is. Renewing on it would do something the configuration did not
//     ask for.
//   - A non-Self issuer still cannot issue, renewal or not: a renewal signs
//     the same way the create did, and a create through a network CA is
//     refused in certs.go.

// certLifetimeAction is one entry of a certificate policy's lifetime_actions.
// Only the fields that decide a renewal are named; the policy itself is
// echoed back from the raw JSON, so anything else still round-trips.
type certLifetimeAction struct {
	Action struct {
		ActionType string `json:"action_type"`
	} `json:"action"`
	Trigger struct {
		DaysBeforeExpiry   int `json:"days_before_expiry"`
		LifetimePercentage int `json:"lifetime_percentage"`
	} `json:"trigger"`
}

// renewTrigger reads a stored policy's AutoRenew trigger, if it has one.
// Anything else -- EmailContacts, an action nobody implemented, no action at
// all -- answers false, and the certificate is left alone.
func renewTrigger(policy json.RawMessage) (certLifetimeAction, bool) {
	var pol struct {
		LifetimeActions []certLifetimeAction `json:"lifetime_actions"`
	}
	if len(policy) == 0 {
		return certLifetimeAction{}, false
	}
	if err := json.Unmarshal(policy, &pol); err != nil {
		return certLifetimeAction{}, false
	}
	for _, a := range pol.LifetimeActions {
		if strings.EqualFold(a.Action.ActionType, "AutoRenew") {
			return a, true
		}
	}
	return certLifetimeAction{}, false
}

// renewalDueAt says when a certificate with this trigger is due, reading its
// validity from the certificate itself rather than from a stored field: the
// DER is the authority on when it expires, and nothing else has to be kept in
// step with it.
//
// A trigger of zero is NOT a trigger. Reading `days_before_expiry: 0` as "due
// at the instant it expires" would renew on a policy that named no day, which
// is the FilterExpression trap with a clock on it -- a value that could not be
// read must leave the resource alone, not pick a default.
func renewalDueAt(act certLifetimeAction, der []byte) (time.Time, bool) {
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return time.Time{}, false
	}
	var at time.Time
	switch {
	case act.Trigger.DaysBeforeExpiry > 0:
		at = leaf.NotAfter.AddDate(0, 0, -act.Trigger.DaysBeforeExpiry)
	case act.Trigger.LifetimePercentage > 0 && act.Trigger.LifetimePercentage < 100:
		span := leaf.NotAfter.Sub(leaf.NotBefore)
		// Measured forward from when the certificate was issued, which is
		// what a percentage OF A LIFETIME means -- not back from its expiry,
		// as daysBeforeExpiry is.
		at = leaf.NotBefore.Add(span * time.Duration(act.Trigger.LifetimePercentage) / 100)
	default:
		return time.Time{}, false
	}

	// A due instant at or before the certificate was issued is a trigger a
	// RENEWAL CANNOT SATISFY, so the certificate is left alone.
	//
	// Measured 2026-12-15 with az 2.90.0, which is how this was found: a
	// 12-month certificate with `daysBeforeExpiry: 400` went from 1 version
	// to 6 in four seconds, because every renewal also expires in twelve
	// months and is therefore also due at once -- an unbounded loop
	// generating an RSA key per tick, the shape a Lambda triggered by the
	// table it writes to already has in this project. Refusing the policy at
	// create (see certs.go) stops a new one; this stops a certificate
	// persisted before that check existed, which no create can revisit.
	if !at.After(leaf.NotBefore) {
		return time.Time{}, false
	}
	return at, true
}

// RenewCertificate issues a new version of a certificate, as of `now`.
//
// `onlyIfLatest`, when not empty, makes the renewal conditional on that still
// being the current version, which is how the sweep avoids renewing twice
// when something else adds a version between its check and its write. The
// same guard RotateKey has, for the same reason.
func (v *Vault) RenewCertificate(name string, now time.Time, onlyIfLatest string) (*CertVersion, error) {
	v.mu.Lock()
	c := v.Certs[strings.ToLower(name)]
	if c == nil || c.Latest() == nil {
		v.mu.Unlock()
		return nil, errCertMissing
	}
	cur := c.Latest()
	policy := cur.Policy
	tags := cur.Tags
	v.mu.Unlock()

	var pol certPolicy
	if err := json.Unmarshal(policy, &pol); err != nil {
		return nil, err
	}
	// A renewal signs the same way the create did, so a non-Self issuer is
	// refused here too rather than quietly self-signed under a CA's name.
	if iss := pol.Issuer.Name; iss != "" && !strings.EqualFold(iss, "Self") {
		return nil, errCertIssuerNotSelf
	}

	kty, curve, size, ref := normaliseKeyType(pol.KeyProps.Kty, pol.KeyProps.Curve, pol.KeyProps.KeySize)
	if ref != "" {
		return nil, errCertMissing
	}
	// Key generation is slow, so it happens outside the lock, as RotateKey's
	// does.
	keyVer, err := newKeyVersion(kty, curve, size, []string{"sign", "verify"}, nil, Attributes{})
	if err != nil {
		return nil, err
	}
	der, err := selfSign(keyVer, pol, now)
	if err != nil {
		return nil, err
	}
	bundle, ct, err := certSecret(keyVer, der, pol.SecretProps.ContentType)
	if err != nil {
		return nil, err
	}
	secVer := newSecretVersion(bundle, ct, nil, Attributes{})

	v.mu.Lock()
	defer v.mu.Unlock()
	c = v.Certs[strings.ToLower(name)]
	if c == nil || c.Latest() == nil {
		return nil, errCertMissing
	}
	if onlyIfLatest != "" && c.Latest().Version != onlyIfLatest {
		// Something else renewed it first; this one is abandoned rather than
		// stacked on top.
		return nil, nil
	}
	ver := &CertVersion{DER: der, Policy: policy, Tags: tags}
	v.addCertVersionLocked(name, keyVer, secVer, ver)
	return ver, nil
}

// SweepCertificates renews every live certificate whose policy says it is due
// at `now`, and returns how many it renewed.
//
// Two things it must not touch. A SOFT-DELETED certificate is in the recycle
// bin, and renewing it would add a version of something somebody deleted. And
// a certificate whose key also carries a KEY rotation policy is renewed here
// only: SweepRotation has skipped keys that back a certificate since key
// rotation was built, which is what keeps one trigger from producing two new
// key versions.
func (s *Store) SweepCertificates(now time.Time) int {
	renewed := 0
	for _, v := range s.Vaults() {
		type due struct{ name, version string }
		var todo []due
		v.mu.Lock()
		for _, c := range v.Certs {
			cur := c.Latest()
			// A soft-deleted certificate needs no check of its own:
			// DeleteCertificate removes it from v.Certs and puts it in
			// v.DeletedCerts, so this loop never sees one. A
			// `!c.Deleted.IsZero()` guard here looked load-bearing and was
			// unreachable -- proven by injecting its removal, which broke no
			// test, and then by reading the delete. The TEST stays, because
			// "a deleted certificate is not renewed" is a true statement
			// about behaviour whether a map or a branch guarantees it.
			if cur == nil {
				continue
			}
			act, ok := renewTrigger(cur.Policy)
			if !ok {
				continue
			}
			if at, ok := renewalDueAt(act, cur.DER); ok && !now.Before(at) {
				todo = append(todo, due{c.Name, cur.Version})
			}
		}
		v.mu.Unlock()

		var made []string
		var vers []*CertVersion
		for _, d := range todo {
			if ver, err := v.RenewCertificate(d.name, now, d.version); err == nil && ver != nil {
				renewed++
				made = append(made, d.name)
				vers = append(vers, ver)
			}
		}
		if len(made) > 0 {
			s.Save(v)
		}
		for i := range made {
			s.certVersionEvent(v, made[i], vers[i])
		}
	}
	return renewed
}

// validateRenewalPolicy refuses an AutoRenew trigger a renewal could never
// satisfy, naming both numbers.
//
// Refused at CREATE rather than left to be silently ignored by the sweep,
// because a client that wrote `days_before_expiry: 400` on a twelve-month
// certificate has made a mistake and deserves to be told -- "accepted and
// inert" is the state this project keeps finding and does not want.
//
// Microsoft's pages give NO bound for either trigger against the validity
// period, so the refusal and its 400 are Nimbus's choices. It errs toward
// refusing: if Azure permits this, Nimbus refuses something that works
// there, where the reverse -- accepting it -- is a certificate that renews
// on every sweep for ever, which is worse than a refusal and was measured.
func validateRenewalPolicy(pol *certPolicy) string {
	act, ok := renewTriggerFromPolicy(pol)
	if !ok {
		return ""
	}
	months := pol.X509Props.ValidityMonths
	if months == 0 {
		months = 12
	}
	// The same 30-day month selfSign uses, so the check and the certificate
	// agree about how long a month is.
	validityDays := months * 30
	switch {
	case act.Trigger.DaysBeforeExpiry >= validityDays:
		return fmt.Sprintf("A lifetime action cannot renew %d days before expiry on a certificate "+
			"valid for %d months (%d days): every renewal would be due the moment it was issued. "+
			"Use a trigger inside the validity period.",
			act.Trigger.DaysBeforeExpiry, months, validityDays)
	case act.Trigger.DaysBeforeExpiry == 0 && act.Trigger.LifetimePercentage == 0:
		return "An AutoRenew lifetime action needs a trigger: set days_before_expiry or " +
			"lifetime_percentage."
	case act.Trigger.LifetimePercentage != 0 &&
		(act.Trigger.LifetimePercentage < 1 || act.Trigger.LifetimePercentage > 99):
		return fmt.Sprintf("A lifetime_percentage of %d is outside 1 to 99.",
			act.Trigger.LifetimePercentage)
	}
	return ""
}

// renewTriggerFromPolicy reads the AutoRenew action off a DECODED policy, for
// the create path, which has the struct rather than the raw JSON.
func renewTriggerFromPolicy(pol *certPolicy) (certLifetimeAction, bool) {
	for _, a := range pol.LifetimeActions {
		if strings.EqualFold(a.Action.ActionType, "AutoRenew") {
			return a, true
		}
	}
	return certLifetimeAction{}, false
}
