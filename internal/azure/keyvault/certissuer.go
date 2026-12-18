package keyvault

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// CERTIFICATE ISSUER RECORDS.
//
// Until 2026-12-15 `/certificates/issuers/...` fell through to the
// certificate handler, so `az keyvault certificate issuer create` answered
// "MethodNotAllowed: PUT is not supported on /certificates/issuers/myca" and
// `az keyvault certificate issuer list` answered "CertificateNotFound: A
// certificate with (name/id) ISSUERS was not found in this key vault" --
// blaming a certificate named `issuers`, which names nothing about issuers.
// azurerm 4.81.0's `azurerm_key_vault_certificate_issuer` failed the apply on
// the same 405. Both measured.
//
// A record is STORED METADATA and needs no network, which is what makes it
// servable offline: the CA it names is reached only when a certificate is
// issued THROUGH it, and that stays refused by name in certs.go. Storing an
// issuer does not make it able to issue, and a test pins that -- a client
// that could store an issuer and then have certificates silently self-signed
// under its name would be told its corporate CA had signed something it never
// saw.
//
// Microsoft's Set Certificate Issuer reference (read 2026-12-15) gives
// `PUT {vault}/certificates/issuers/{issuer-name}` with `provider` required
// and `attributes`, `credentials` and `org_details` optional, and success as
// 200. It names no list of valid provider values, so none is enforced.

// CertIssuer is one issuer record. It is the wire shape, so a record
// round-trips through json with no second representation -- azurerm reads
// account_id and org_id back and compares them.
type CertIssuer struct {
	Name        string            `json:"-"`
	Provider    string            `json:"provider"`
	Credentials *IssuerCreds      `json:"credentials,omitempty"`
	OrgDetails  *IssuerOrg        `json:"org_details,omitempty"`
	Attributes  *IssuerAttributes `json:"attributes,omitempty"`
}

// IssuerCreds is the CA account. The password is WRITE-ONLY: `json:"-"` on
// the way out, because a credential a client sent is never handed back, which
// is this project's rule for every secret it holds.
type IssuerCreds struct {
	AccountID string `json:"account_id,omitempty"`
	Password  string `json:"-"`
}

// issuerCredsWire is IssuerCreds as a client SENDS it, with the password.
type issuerCredsWire struct {
	AccountID string `json:"account_id"`
	Password  string `json:"pwd"`
}

type IssuerOrg struct {
	ID           string        `json:"id,omitempty"`
	AdminDetails []IssuerAdmin `json:"admin_details,omitempty"`
}

type IssuerAdmin struct {
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Email     string `json:"email,omitempty"`
	Phone     string `json:"phone,omitempty"`
}

type IssuerAttributes struct {
	Enabled *bool  `json:"enabled,omitempty"`
	Created *int64 `json:"created,omitempty"`
	Updated *int64 `json:"updated,omitempty"`
}

// issuerWire is the body a client sends. Credentials are read through their
// own type so the password reaches the store and never leaves it.
type issuerWire struct {
	Provider    string            `json:"provider"`
	Credentials *issuerCredsWire  `json:"credentials"`
	OrgDetails  *IssuerOrg        `json:"org_details"`
	Attributes  *IssuerAttributes `json:"attributes"`
}

// SetIssuer stores a record, replacing any of that name.
func (v *Vault) SetIssuer(iss *CertIssuer) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.Issuers == nil {
		v.Issuers = map[string]*CertIssuer{}
	}
	v.Issuers[strings.ToLower(iss.Name)] = iss
}

// snapshot copies an issuer record, so that a reader is not looking at one
// SetIssuer is replacing Attributes on. A shallow copy is enough: the record
// holds no slice of its own, and Attributes and the credentials are REPLACED
// rather than mutated in place. nil stays nil.
func (iss *CertIssuer) snapshot() *CertIssuer {
	if iss == nil {
		return nil
	}
	out := *iss
	return &out
}

// Issuer returns one record, or nil. Names are matched without regard to
// case, as every other name in this vault is.
func (v *Vault) Issuer(name string) *CertIssuer {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.Issuers[strings.ToLower(name)].snapshot()
}

// ListIssuers returns every record, in name order so two listings of one
// vault answer with the same order.
func (v *Vault) ListIssuers() []*CertIssuer {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]*CertIssuer, 0, len(v.Issuers))
	for _, iss := range v.Issuers {
		out = append(out, iss.snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// DeleteIssuer removes a record and returns it, or nil if there was none.
func (v *Vault) DeleteIssuer(name string) *CertIssuer {
	v.mu.Lock()
	defer v.mu.Unlock()
	key := strings.ToLower(name)
	iss := v.Issuers[key]
	if iss != nil {
		delete(v.Issuers, key)
	}
	return iss.snapshot()
}

// serveIssuers handles /certificates/issuers and /certificates/issuers/{name}.
func (h *Handler) serveIssuers(w http.ResponseWriter, r *http.Request, v *Vault, seg []string) string {
	if len(seg) == 0 || seg[0] == "" {
		if r.Method != http.MethodGet {
			WriteError(w, 405, "MethodNotAllowed",
				"%s is not supported on the issuer collection; address an issuer by name.", r.Method)
			return ""
		}
		items := []any{}
		for _, iss := range v.ListIssuers() {
			// A LIST entry is the id and the provider, which is what az
			// prints; the credentials belong to the single read.
			items = append(items, map[string]any{
				"id":       h.issuerID(v, iss.Name),
				"provider": iss.Provider,
			})
		}
		// An empty list is an EMPTY LIST, never a 404: a vault with no
		// issuers is the ordinary state of every vault here, and a 404 would
		// tell a client this vault cannot do issuers at all.
		writeJSON(w, 200, map[string]any{"value": items})
		return ""
	}

	name := seg[0]
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		var req issuerWire
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			WriteError(w, 400, "BadParameter", "The request body is not a valid issuer: %v", err)
			return ""
		}
		existing := v.Issuer(name)
		if r.Method == http.MethodPatch && existing == nil {
			return h.issuerNotFound(w, v, name)
		}

		iss := &CertIssuer{Name: name}
		if existing != nil {
			// A PATCH keeps what it does not mention, which is what `az
			// keyvault certificate issuer update` relies on.
			copied := *existing
			iss = &copied
			iss.Name = name
		}
		if req.Provider != "" {
			iss.Provider = req.Provider
		}
		if req.Credentials != nil {
			iss.Credentials = &IssuerCreds{
				AccountID: req.Credentials.AccountID,
				Password:  req.Credentials.Password,
			}
		}
		if req.OrgDetails != nil {
			iss.OrgDetails = req.OrgDetails
		}
		if req.Attributes != nil {
			iss.Attributes = req.Attributes
		}
		if iss.Provider == "" {
			WriteError(w, 400, "BadParameter",
				"An issuer needs a `provider`; Microsoft's Set Certificate Issuer reference "+
					"marks it required.")
			return "issuer with no provider: " + name
		}

		v.SetIssuer(iss)
		h.store.Save(v)
		writeJSON(w, 200, h.issuerJSON(v, iss))
		return "set certificate issuer " + name

	case http.MethodGet:
		iss := v.Issuer(name)
		if iss == nil {
			return h.issuerNotFound(w, v, name)
		}
		writeJSON(w, 200, h.issuerJSON(v, iss))
		return ""

	case http.MethodDelete:
		iss := v.DeleteIssuer(name)
		if iss == nil {
			return h.issuerNotFound(w, v, name)
		}
		h.store.Save(v)
		writeJSON(w, 200, h.issuerJSON(v, iss))
		return "deleted certificate issuer " + name
	}
	WriteError(w, 405, "MethodNotAllowed", "%s is not supported on an issuer.", r.Method)
	return ""
}

// issuerNotFound is the issuer's OWN not-found. Before issuers were served
// this path fell through and reported a CERTIFICATE named `issuers`, which
// pointed nowhere near the problem.
func (h *Handler) issuerNotFound(w http.ResponseWriter, v *Vault, name string) string {
	WriteError(w, 404, "IssuerNotFound",
		"A certificate issuer with (name/id) %s was not found in this key vault.", name)
	return ""
}

func (h *Handler) issuerID(v *Vault, name string) string {
	return h.baseURI(v) + "certificates/issuers/" + name
}

func (h *Handler) issuerJSON(v *Vault, iss *CertIssuer) map[string]any {
	out := map[string]any{"id": h.issuerID(v, iss.Name), "provider": iss.Provider}
	if iss.Credentials != nil {
		// The password is deliberately absent: write-only.
		out["credentials"] = map[string]any{"account_id": iss.Credentials.AccountID}
	}
	if iss.OrgDetails != nil {
		out["org_details"] = iss.OrgDetails
	}
	if iss.Attributes != nil {
		out["attributes"] = iss.Attributes
	}
	return out
}

// sortedIssuerNames gives the map's keys in order, so two saves of one vault
// write the same bytes.
func sortedIssuerNames(m map[string]*CertIssuer) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
