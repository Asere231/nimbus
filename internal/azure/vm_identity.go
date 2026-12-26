package azure

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/vm"
)

// A VM's instance metadata service, as far as its managed identity goes.
//
// Real IMDS is 169.254.169.254, which a container cannot reach without a
// route only root can add, so each VM's is served on its own port, as EC2's
// and GCE's are. The VM is told where with AZURE_POD_IDENTITY_AUTHORITY_HOST,
// which msal (managed_identity.py, `_obtain_token_on_azure_vm`, 1.39.0 and
// the 1.36.0 inside az 2.90.0) and azure-identity (1.27.1,
// _credentials/imds.py) both read in place of the literal address. This
// file used to say Azure had no such override at all; it does.
//
// Only the token path is served: GET /metadata/identity/oauth2/token with
// `Metadata: true`, answered with access_token, refresh_token, expires_in,
// expires_on, not_before, resource and token_type -- the fields and the
// string-typed numbers of Microsoft's documented example
// (learn.microsoft.com/en-us/entra/identity/managed-identities-azure-
// resources/how-to-use-vm-token, read 2026-12-04). The rest of Azure IMDS
// is not modelled and answers 404.
//
// The token is the identity's, not a lookalike: its oid is the identity's
// principalId, which is what a role assignment names, so with --enforce-iam
// ARM decides by the identity's own assignments. One existing rule carries
// over: a principal with NO assignments is unrestricted (principal.go).
//
// Refusals follow that page: a missing Metadata header is 400
// bad_request_102, and a VM with no identity -- or a selector naming one it
// does not have -- is 401 unauthorized_client. A missing resource is 400
// invalid_request, in Nimbus's wording.

const imdsTokenPath = "/metadata/identity/oauth2/token"

// vmIdentity is one identity a VM carries.
type vmIdentity struct {
	principalID, clientID, resourceID string
}

func (s *Server) vmMetadata(id string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != imdsTokenPath {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Metadata") != "true" {
			imdsError(w, 400, "bad_request_102", "Required metadata header not specified")
			return
		}
		res, err := s.store.Get(id)
		var body map[string]any
		if err != nil || json.Unmarshal(res.Body, &body) != nil {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		resource := q.Get("resource")
		if resource == "" {
			imdsError(w, 400, "invalid_request",
				"the resource parameter is required (Nimbus's wording)")
			return
		}
		ident, ok := chooseVMIdentity(id, body, q)
		if !ok {
			imdsError(w, 401, "unauthorized_client",
				"no managed identity on this virtual machine matches the request (Nimbus's wording)")
			return
		}

		now := time.Now().Unix()
		exp := now + 3600
		claims := s.accessTokenClaims(s.cfg.TenantID, resource, ident.principalID, ident.clientID, now, exp)
		claims["xms_mirid"] = ident.resourceID
		if eq(ident.resourceID, id) { // its own identity, and not one it shares
			claims[callerClaim] = s.callerProof(id, ident.principalID, exp)
		}
		writeJSON(w, 200, map[string]any{
			"access_token":  fakeJWT(claims),
			"refresh_token": "",
			"expires_in":    strconv.FormatInt(exp-now-1, 10),
			"expires_on":    strconv.FormatInt(exp, 10),
			"not_before":    strconv.FormatInt(now, 10),
			"resource":      resource,
			"token_type":    "Bearer",
		})
	})
}

// callerClaim is a claim of Nimbus's own in a machine's token. The rest of a
// token is unsigned, as everywhere in Nimbus, and anybody can write one. This
// part is made with the server's secret, so that the record names a machine as
// the caller only for a token that its own metadata server gave out.
const callerClaim = "nimbus_caller"

// callerSecretFrom is the same after a restart where there is a signing key.
func callerSecretFrom(key *core.SigningKey) []byte {
	if key != nil {
		if secret, err := key.Derive("azure/caller"); err == nil {
			return secret
		}
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	return secret
}

func (s *Server) callerProof(resourceID, principalID string, exp int64) string {
	mac := hmac.New(sha256.New, s.callerSecret)
	text, _ := json.Marshal([]any{strings.ToLower(resourceID), strings.ToLower(principalID), exp})
	mac.Write(text)
	return hex.EncodeToString(mac.Sum(nil))
}

// callerResource is the virtual machine that a request's token was given to, or
// "". The token names the resource its identity belongs to in xms_mirid, as on
// Azure. A user-assigned identity is a resource of its own that many machines
// may use, so its token proves no caller. See core.CalledBy.
func (s *Server) callerResource(r *http.Request) string {
	claims := bearerClaims(r.Header.Get("Authorization"))
	id := str(claims["xms_mirid"])
	exp, _ := claims["exp"].(float64)
	if id == "" || exp < float64(time.Now().Unix()) ||
		!hmac.Equal([]byte(s.callerProof(id, str(claims["oid"]), int64(exp))), []byte(str(claims[callerClaim]))) {
		return ""
	}
	res, err := s.store.Get(id)
	var body struct {
		Identity struct{ PrincipalID string }
	}
	if err != nil || !eq(res.Type, "Microsoft.Compute/virtualMachines") || json.Unmarshal(res.Body, &body) != nil ||
		!eq(body.Identity.PrincipalID, str(claims["oid"])) {
		return "" // the machine is gone, or has another identity since
	}
	return res.ID
}

// chooseVMIdentity picks the identity a token request is for. A selector
// -- client_id, object_id or msi_res_id, the parameters msal sends -- must
// name one the VM has. Without one, the system-assigned identity is used,
// or a lone user-assigned one; several user-assigned identities and no
// system one is ambiguous, which Azure also refuses.
func chooseVMIdentity(id string, body map[string]any, q map[string][]string) (vmIdentity, bool) {
	block, _ := body["identity"].(map[string]any)
	var system *vmIdentity
	var users []vmIdentity
	if block != nil {
		if strings.Contains(strings.ToLower(str(block["type"])), "systemassigned") && str(block["principalId"]) != "" {
			system = &vmIdentity{
				principalID: str(block["principalId"]),
				// ARM never returns a system identity's client id, so it is
				// derived, stably, from the VM.
				clientID:   identityGUID(id, "system-client"),
				resourceID: id,
			}
		}
		entries, _ := block["userAssignedIdentities"].(map[string]any)
		for key, v := range entries {
			e, _ := v.(map[string]any)
			users = append(users, vmIdentity{
				principalID: str(e["principalId"]),
				clientID:    str(e["clientId"]),
				resourceID:  key,
			})
		}
	}

	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	clientID, objectID, resID := get("client_id"), get("object_id"), get("msi_res_id")
	if clientID != "" || objectID != "" || resID != "" {
		all := users
		if system != nil {
			all = append([]vmIdentity{*system}, users...)
		}
		for _, c := range all {
			if (clientID != "" && eq(c.clientID, clientID)) ||
				(objectID != "" && eq(c.principalID, objectID)) ||
				(resID != "" && eq(c.resourceID, resID)) {
				return c, true
			}
		}
		return vmIdentity{}, false
	}
	if system != nil {
		return *system, true
	}
	if len(users) == 1 {
		return users[0], true
	}
	return vmIdentity{}, false
}

func imdsError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]any{"error": code, "error_description": description})
}

// Keeping a VM's metadata port across a restart.
//
// The address is baked into the container's environment when the container
// starts (AZURE_POD_IDENTITY_AUTHORITY_HOST, which msal and
// azure-identity both read in place of 169.254.169.254), so the only
// listener that is any use to a container that already exists is one on
// the port it was already told about. Recorded the way nimbusSSHPort is;
// see vm.MetadataConfig and internal/engines/vm/reattach.go.
func (s *Server) metadataConfig() *vm.MetadataConfig {
	return &vm.MetadataConfig{
		Handler: func(id string) http.Handler { return s.vmMetadata(id) },
		Port:    s.metadataPort,
		Record:  s.recordMetadataPort,
	}
}

func (s *Server) metadataPort(id string) int {
	var f struct {
		Port int `json:"nimbusMetadataPort"`
	}
	if r, err := s.store.Get(id); err == nil {
		_ = json.Unmarshal(r.Body, &f)
	}
	return f.Port
}

func (s *Server) recordMetadataPort(id string, port int) {
	_ = s.store.Update(id, func(body map[string]any) error {
		body["nimbusMetadataPort"] = port
		return nil
	})
}
