package azure

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/azure/keyvault"
	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
)

// Azure's other action axis.
//
// `dataActions` are not a policy attached to a resource -- they hang off
// the same caller-side role assignments everything else here does. They
// belong to this milestone anyway, because they are the reason an Azure
// learner cannot otherwise see why reading a SECRET is a different
// permission from reading the vault that holds it. Owner and Contributor
// carry `Actions: ["*"]` and no data actions at all, so a Contributor
// can delete a key vault and cannot read a secret out of it. Almost
// nobody expects that the first time.
//
// Two data planes ask: Key Vault's, and Storage's when the credential is a
// bearer token or a SAS signed with a user delegation key. Storage's Shared
// Key names nobody, so there is no principal for a role to belong to and the
// key alone decides, as in Azure.

// authorizeDataAction is the hook the Key Vault data plane calls. The
// action it is given was worked out by the keyvault package, beside the
// routing it mirrors.
func (s *Server) authorizeDataAction(r *http.Request, vault, action string) *keyvault.Denial {
	if !s.cfg.EnforceIAM {
		return nil
	}

	p := s.resolvePrincipal(r)
	if p.Unrestricted {
		return nil
	}

	if res := s.vaultResource(vault); res != nil && !vaultUsesRBAC(res) {
		return s.judgeAccessPolicies(r, res, p)
	}

	scope := s.vaultScope(vault)
	d := authz.Evaluate(authz.Request{
		Principal: p,
		Action:    action,
		Resource:  scope,
		// Which axis to match against. Without this a Contributor's
		// `Actions: ["*"]` would grant every data action, which is the
		// exact confusion this enforces away.
		Context: map[string]string{PlaneKey: DataPlane},
	}, s.rulesFor(p.ID))
	if d.Allowed {
		return nil
	}

	return &keyvault.Denial{
		// Key Vault's own refusal: 403 Forbidden, in its error
		// document. Not AuthorizationFailed -- that is ARM's, and a
		// data-plane client does not read ARM's shape.
		Status: http.StatusForbidden,
		Code:   "Forbidden",
		Message: fmt.Sprintf(
			"The user, group or application 'oid=%s' does not have permission to perform "+
				"action '%s' on scope '%s'. %s", p.ID, action, scope, d.Reason),
		Note: "denied: " + action + " for " + p.ID + " -- " + d.Reason,
	}
}

// vaultScope is the ARM id a vault's data actions are evaluated at, so
// that an assignment made at the subscription or the resource group
// inherits down to the data plane exactly as it does to the control
// plane.
//
// Found by NAME, because that is all the data plane has: a request
// arrives on `{vault}.{suffix}` and carries no subscription or resource
// group anywhere. A vault that ARM does not know about gets a scope that
// matches nothing, which refuses -- the right answer, since the data
// plane would 404 a moment later anyway.
func (s *Server) vaultScope(vault string) string {
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeKeyVault) && eq(r.Name, vault)
	}) {
		return res.ID
	}
	return "/vaults/" + strings.ToLower(vault)
}

// authorizeStorage is the hook the storage data plane calls for the storage
// credentials that name a principal: a bearer token, a user delegation key,
// and the SAS signed with one. Which actions an operation needs is worked out
// beside the operations, in storage/rbac.go.
//
// An empty action is an operation nobody has mapped. It is refused to anyone
// whose roles decide, and only to them.
//
// Off without --enforce-iam, as every other identity check is.
func (s *Server) authorizeStorage(req storage.RBACRequest) (bool, string) {
	if !s.cfg.EnforceIAM {
		return true, ""
	}
	p := s.principalFor(req.ObjectID)
	if p.Unrestricted {
		return true, ""
	}
	if req.Action == "" {
		return false, "Nimbus has no permission mapped to this operation"
	}
	scope := s.storageScope(req.Account, req.Container, req.Action)
	ar := authz.Request{Principal: p, Action: req.Action, Resource: scope}
	if req.Data {
		ar.Context = map[string]string{PlaneKey: DataPlane}
	}
	d := authz.Evaluate(ar, withFacts(s.rulesFor(p.ID), req.Facts))
	if d.Allowed {
		return true, ""
	}
	return false, d.Reason
}

// storageScope is the ARM id an account's, or a container's, queue's, table's
// or share's, actions are evaluated at. Found by account NAME because that is
// all the data plane has, as vaultScope is. Which of the three the name is
// comes from the action, which says so. An account ARM does not know gets a
// scope that matches nothing, which refuses.
func (s *Server) storageScope(account, name, action string) string {
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeStorageAccount) && eq(r.Name, account)
	}) {
		if name == "" {
			return res.ID
		}
		switch {
		case strings.Contains(action, "/queueServices/"):
			return res.ID + "/queueServices/default/queues/" + name
		case strings.Contains(action, "/tableServices/"):
			return res.ID + "/tableServices/default/tables/" + name
		case strings.Contains(action, "/fileServices/"):
			return res.ID + "/fileServices/default/shares/" + name
		}
		return res.ID + "/blobServices/default/containers/" + name
	}
	return "/nimbus/unknown-storage-account/" + account
}

// storageAudience is the resource every storage client asks for a token to:
// azure-storage-*, az and azurerm all send https://storage.azure.com/.default.
const storageAudience = "https://storage.azure.com"

// storageBearer says why a bearer token does not authenticate a storage
// request, or "" when it does. Asked whether or not roles are enforced: this
// is WHO is calling, and a token that has expired, or was issued for another
// service, says nothing about that.
//
// Microsoft documents the answer -- "for requests made with an invalid OAuth
// bearer token, the server will return status code 401 (Unauthorized)", with
// the challenge -- and not its error code; InvalidAuthenticationInfo is from
// the storage error-code list and is Nimbus's choice.
func (s *Server) storageBearer(r *http.Request, account, service string) string {
	header := r.Header.Get("Authorization")
	claims := bearerClaims(header)
	if claims == nil {
		return "The bearer token could not be read: it is not a JWT."
	}
	if ref := checkBearerWindow(header, time.Now()); ref != nil {
		return "Lifetime validation failed. " + ref.Message
	}
	if str(claims["oid"]) == "" {
		return "The bearer token carries no oid claim, so it names no principal."
	}
	// The audience may also be one account's own endpoint, in Azure's spelling
	// or in Nimbus's, which is what an SDK's `audience` option asks for.
	aud := strings.TrimSuffix(str(claims["aud"]), "/")
	host := account + "." + service + "."
	if !eq(aud, storageAudience) && !eq(aud, "https://"+host+"core.windows.net") &&
		!eq(aud, "https://"+host+s.storageSuffix()) {
		return fmt.Sprintf("Audience validation failed. The token is for %q and storage needs one for %s.",
			aud, storageAudience)
	}
	if tid := str(claims["tid"]); tid != "" && !eq(tid, s.cfg.TenantID) {
		return fmt.Sprintf("Issuer validation failed. The token is from tenant %s and this storage account is in %s.",
			tid, s.cfg.TenantID)
	}
	return ""
}

func (s *Server) vaultResource(vault string) *core.Resource {
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeKeyVault) && eq(r.Name, vault)
	}) {
		return res
	}
	return nil
}

// vaultUsesRBAC is the vault's permission model. Microsoft ("Azure RBAC vs.
// access policies", read 2026-12-20): a vault uses Azure RBAC for its data
// plane when enableRbacAuthorization is true and its access policies
// otherwise; the two are not combined. Until 2026-12-20 Nimbus judged every
// vault by RBAC, so an access policy decided nothing and a vault in access
// policy mode was opened by a role assignment that real Key Vault ignores.
func vaultUsesRBAC(res *core.Resource) bool {
	v, _ := appProperties(res)["enableRbacAuthorization"].(bool)
	return v
}

// judgeAccessPolicies decides a request on a vault in access policy mode.
// An entry applies to the token's oid, in the vault's tenant; an entry that
// also names an applicationId is a compound identity, and applies only when
// the token's appid is that application. Permissions come from the request
// (keyvault.PolicyPermission).
func (s *Server) judgeAccessPolicies(r *http.Request, vault *core.Resource, p authz.Principal) *keyvault.Denial {
	kind, perm := keyvault.PolicyPermission(r, r.URL.Path)
	if perm == "" {
		return nil
	}
	props := appProperties(vault)
	claims := bearerClaims(r.Header.Get("Authorization"))
	appid := str(claims["appid"])
	if appid == "" {
		appid = str(claims["azp"])
	}
	held := 0
	for _, raw := range toList(props["accessPolicies"]) {
		e, _ := raw.(map[string]any)
		if !eq(str(e["objectId"]), p.ID) {
			continue
		}
		if t := str(e["tenantId"]); t != "" && !eq(t, str(props["tenantId"])) {
			continue
		}
		if a := str(e["applicationId"]); a != "" && !eq(a, appid) {
			continue
		}
		held++
		perms, _ := e["permissions"].(map[string]any)
		var granted []string
		for _, g := range toList(perms[kind]) {
			granted = append(granted, str(g))
		}
		if keyvault.PolicyAllows(granted, perm) {
			return nil
		}
	}
	why := "no access policy of the vault names this principal"
	if held > 0 {
		why = fmt.Sprintf("its access policy does not grant %s permission '%s'", kind, perm)
	}
	return &keyvault.Denial{
		// Key Vault's refusal for a missing policy, as a client reports it:
		// 403 Forbidden, code Forbidden, with the operation and the caller.
		Status: http.StatusForbidden,
		Code:   "Forbidden",
		Message: fmt.Sprintf("The user, group or application 'oid=%s' does not have %s %s permission on key vault '%s': %s. "+
			"The vault uses access policies, not Azure RBAC (enableRbacAuthorization is false).",
			p.ID, kind, perm, vault.Name, why),
		Note: "denied by access policy: " + kind + " " + perm + " for " + p.ID,
	}
}
