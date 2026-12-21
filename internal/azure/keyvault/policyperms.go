package keyvault

import (
	"net/http"
	"strings"
)

// PolicyPermission is what a vault's ACCESS POLICIES must grant for a
// data-plane request: the object kind (keys, secrets, certificates) and the
// permission name, in the vocabulary azure-mgmt-keyvault declares
// (KeyPermissions, SecretPermissions and CertificatePermissions in az
// 2.90.0's models/_enums.py, read 2026-12-20).
//
// It is derived from DataActionFor, the function RBAC is judged by, so the
// two models cannot disagree about what a request is. The one split the data
// actions do not make is get against list: a read data action covers both,
// while an access policy names them apart, so a collection read (a list, or
// a list of versions) is list and a read of one object is get. No Microsoft
// page tabulates request to permission; the mapping is Nimbus's reading of
// the two vocabularies, and "" means the request needs none.
func PolicyPermission(r *http.Request, path string) (kind, perm string) {
	action := DataActionFor(r, path)
	if action == "" {
		return "", ""
	}
	seg := splitPath(path)
	list := len(seg) < 2 || seg[1] == "" ||
		(len(seg) > 2 && strings.EqualFold(seg[len(seg)-1], "versions"))
	pick := func(single string) string {
		if list {
			return "list"
		}
		return single
	}
	a := strings.TrimPrefix(action, "Microsoft.KeyVault/vaults/")
	switch a {
	case "secrets/getSecret/action":
		return "secrets", "get"
	case "secrets/readMetadata/action":
		return "secrets", pick("get")
	case "secrets/setSecret/action", "secrets/update/action":
		return "secrets", "set"
	case "keys/read", "certificates/read":
		return strings.SplitN(a, "/", 2)[0], pick("get")
	case "keys/wrap/action":
		return "keys", "wrapKey"
	case "keys/unwrap/action":
		return "keys", "unwrapKey"
	case "keyrotationpolicies/read":
		return "keys", "getrotationpolicy"
	case "keyrotationpolicies/write":
		return "keys", "setrotationpolicy"
	case "certificatecontacts/write":
		return "certificates", "managecontacts"
	case "certificatecontacts/read":
		// Left open, as it is under RBAC: azurerm reads the contacts after
		// every read of the vault resource, and a refusal there crashes its
		// Key Vault client.
		return "", ""
	case "certificatecas/read":
		if len(seg) == 2 { // /certificates/issuers
			return "certificates", "listissuers"
		}
		return "certificates", "getissuers"
	case "certificatecas/write":
		return "certificates", "setissuers"
	case "certificatecas/delete":
		return "certificates", "deleteissuers"
	}
	// The rest name their permission in their own last word: keys/sign/action
	// is sign, secrets/delete is delete, certificates/import/action is import.
	parts := strings.Split(a, "/")
	kind = parts[0]
	perm = parts[1]
	return kind, perm
}

// PolicyAllows says whether a permission list grants perm. "all" grants
// every permission of its kind, and manageissuers every issuer permission
// (Microsoft: "Manage certificate authorities"). Case does not matter: az
// sends wrapKey, the portal has sent wrapkey.
func PolicyAllows(granted []string, perm string) bool {
	for _, g := range granted {
		switch {
		case strings.EqualFold(g, perm), strings.EqualFold(g, "all"):
			return true
		case strings.EqualFold(g, "manageissuers") && strings.HasSuffix(strings.ToLower(perm), "issuers"):
			return true
		}
	}
	return false
}
