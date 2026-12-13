package keyvault

import (
	"net/http"
	"strings"
)

// One name, three objects: who holds it, from both sides.
//
// certificateHoldsName keeps a plain key or secret off a certificate's name.
// certificateNameBlocker is the other direction: what keeps a certificate off
// a name, when one is created and when one is restored.

// certificateNameBlocker says what holds a name a certificate wants, or "".
// low is the name in lower case, and the caller holds the vault's lock.
//
// adding is a new version of a certificate already there, whose own live key
// and secret are then no obstacle. A DELETED one still is: the new version
// would start a second key under the name, and a recover would replace it.
//
// Deleted objects hold their names because they can be recovered. Microsoft's
// soft-delete page (read 2026-12-13): "a key vault object can't be created in
// a given vault if that key vault contains an object with the same name and
// which is in a deleted state". For a LIVE plain key or secret no page says
// what Azure does. Refusing is Nimbus's choice, and the one that loses no
// data.
func (v *Vault) certificateNameBlocker(low string, adding bool) string {
	const deleted = "is deleted but recoverable; recover or purge it first"
	if v.DeletedCerts[low] != nil {
		return "a certificate of that name " + deleted
	}
	if v.Certs[low] != nil && !adding {
		return "a certificate of that name already exists"
	}
	var held []string
	add := func(kind string, live, gone bool) {
		switch {
		case live && !adding:
			held = append(held, "a "+kind+" of that name already exists")
		case gone:
			held = append(held, "a "+kind+" of that name "+deleted)
		}
	}
	add("key", v.Keys[low] != nil, v.DeletedKeys[low] != nil)
	add("secret", v.Secrets[low] != nil, v.Deleted[low] != nil)
	return strings.Join(held, ", and ")
}

// certificateHoldsName refuses a standalone key or secret whose name a
// certificate already holds, and reports whether it refused.
//
// A certificate is three objects under one name: creating it also creates an
// addressable key and secret with that name, which Key Vault manages. So such
// a write is not a new object -- it adds an UNMANAGED version to a managed
// one, and the certificate's own secret then disappears behind it. Measured
// with az 2.90.0 on 2026-12-09, before this guard: `az keyvault secret set -n
// cert1 --value hijacked` answered 200 and `az keyvault secret show -n cert1`
// then returned "hijacked" with a null contentType, where the PKCS#12 bundle
// had been -- and that unversioned read is how a client loads a certificate's
// private key. The certificate, its kid and sid, and `certificate download`
// were all still intact, which is why this is a narrow guard rather than a
// change to how certificates are stored.
//
// BOTH THE REFUSAL AND THE STATUS ARE NIMBUS'S CHOICES, and nothing here is
// Azure's documented behaviour. Checked 2026-12-09: about-certificates and
// general/about-keys-secrets-certificates state that "an addressable key and
// secret are also created with the same name" and that an object-name "must
// be unique within a key vault" -- not qualified by object type -- but
// neither says such a create is refused. general/common-error-codes lists ten
// codes with no HTTP statuses at all and nothing about managed objects or
// name conflicts; its ConflictError is about concurrent operations on one
// item, so it does not fit. 409 Conflict is used because the key and secret
// create paths ALREADY answer 409 Conflict for the neighbouring case of a
// name held by a soft-deleted object, which makes this consistent with
// Nimbus's own vocabulary instead of newly invented. Refusing is the safe
// direction too: should real Azure permit this, Nimbus refuses something that
// works there, where the opposite would be works-locally-fails-in-production.
//
// The check is in the HANDLERS and not in the store, because a refusal is a
// client-facing answer with a status and a code, which a store method has no
// way to express.
func (h *Handler) certificateHoldsName(w http.ResponseWriter, v *Vault, kind, name string) bool {
	c := v.Certificate(name)
	if c == nil {
		return false
	}
	WriteError(w, 409, "Conflict",
		"The name %s is held by a certificate in this vault, whose own %s is managed by it; "+
			"a standalone %s cannot be created under that name. Use a different name, or "+
			"delete and purge the certificate first.", name, kind, kind)
	return true
}
