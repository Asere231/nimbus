package storage

import (
	"net/http"
	"strconv"
	"strings"
)

// The identities a user delegation SAS can name besides its key's owner, from
// Microsoft's create-user-delegation-sas page (read 2026-12-19):
//
//	sduoid   the one user who may use the token: "the caller must also send a
//	         Bearer token; its oid claim must match sduoid"
//	skdutid  that user's tenant, when it is not the account's: "the caller must
//	         present a Bearer token whose tid claim matches", the key must have
//	         been asked for with the same DelegatedUserTid, and the account
//	         must have allowCrossTenantDelegationSas set
//	saoid    a user the key's owner vouches for: the owner must hold
//	         runAsSuperUser or manageOwnership, and no ACL is checked
//	suoid    the same, but the service checks that user's POSIX ACLs before
//	         every operation (checkSignedUser, aclcheck.go)
//
// All four are signed, so none can be edited or dropped. The page gives no
// error codes for these checks; the ones here are Nimbus's choice.

// checkDelegatedUser decides a user-bound SAS against the caller's own token.
func (h *Handler) checkDelegatedUser(r *http.Request, a *Account, svc Service, tok *sasToken) *accessRefusal {
	if tok.delegatedOID == "" {
		return nil
	}
	oid, tid, isBearer := bearerClaims(r.Header.Get("Authorization"))
	if !isBearer {
		return authFailed("This SAS is bound to user " + tok.delegatedOID +
			" (sduoid), so the request must also carry that user's bearer token, and it carries none.")
	}
	if h.Expired != nil && h.Expired(r) {
		return authFailed("The bearer token sent with this user-bound SAS has expired.")
	}
	if h.Bearer != nil {
		if why := h.Bearer(r, a.Name, string(svc)); why != "" {
			return authFailed("The bearer token sent with this user-bound SAS does not authenticate: " + why)
		}
	}
	if !strings.EqualFold(oid, tok.delegatedOID) {
		return refuse("AuthorizationPermissionMismatch", "This SAS is bound to user "+tok.delegatedOID+
			" (sduoid), and the bearer token beside it belongs to "+strconv.Quote(oid)+".")
	}
	// With no skdutid, "the end user should be in the same entra tenant as the
	// storage account", which is the tenant that issued the key.
	tenant, field := tok.keyTenantID, "sktid, as it names no skdutid"
	if tok.delegatedTenant != "" {
		tenant, field = tok.delegatedTenant, "skdutid"
	}
	if !strings.EqualFold(tid, tenant) {
		return refuse("AuthorizationPermissionMismatch", "This SAS is bound to a user of tenant "+tenant+
			" ("+field+"), and the bearer token beside it is from tenant "+strconv.Quote(tid)+".")
	}
	if !strings.EqualFold(tenant, tok.keyTenantID) && !h.settings(a).CrossTenantDelegation {
		return refuse("AuthorizationPermissionMismatch", "This SAS is bound to a user of another tenant ("+tenant+
			"), which storage account "+a.Name+" does not allow: its allowCrossTenantDelegationSas property is not true.")
	}
	return nil
}

// The two actions either of which lets a principal vouch for another user.
var vouchingActions = []string{
	"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/runAsSuperUser/action",
	"Microsoft.Storage/storageAccounts/blobServices/containers/blobs/manageOwnership/action",
}

// checkVouchedUser decides the half of saoid and suoid that is about the key's
// OWNER: whether they may sign for somebody else. Like every role check it decides only under
// --enforce-iam.
func (h *Handler) checkVouchedUser(r *http.Request, a *Account, svc Service, container string, tok *sasToken) *accessRefusal {
	if tok.signedUser() == "" || h.Authorize == nil {
		return nil
	}
	for _, action := range vouchingActions {
		if ok, _ := h.Authorize(RBACRequest{
			ObjectID: tok.keyObjectID, Account: a.Name, Container: container, Action: action, Data: true,
			Facts: h.facts(r, a, svc, "vouching for another user"),
		}); ok {
			return nil
		}
	}
	return refuse("AuthorizationPermissionMismatch", "This SAS names an end user's object id (saoid or suoid), so the principal "+
		"its key was issued to, "+tok.keyObjectID+", needs a role with "+strings.Join(vouchingActions, " or ")+
		" on container "+strconv.Quote(container)+", and has none.")
}
