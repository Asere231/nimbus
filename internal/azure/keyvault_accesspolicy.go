package azure

import (
	"net/http"
	"strings"
)

// Key Vault access policies, as azurerm_key_vault_access_policy drives them.
//
// PUT {vault}/accessPolicies/{add|replace|remove} is an OPERATION on the
// vault, not a resource: its body names entries, and the result is the
// vault's own properties.accessPolicies changing. azurerm then re-reads the
// VAULT until the entry appears (three reads in a row) or, after a remove,
// until it is gone. The generic path stored the operation as a child named
// "add", the vault never changed, and the create waited out its 30-minute
// timeout -- measured against the NovaBank IaC.

const typeVaultAccessPolicies = "Microsoft.KeyVault/vaults/accessPolicies"

// accessPolicyPermissionKinds are the permission lists an entry carries.
var accessPolicyPermissionKinds = []string{"keys", "secrets", "certificates", "storage"}

// putAccessPolicies applies one operation to the vault. It answers 200 with
// the entries it was given, as ARM does.
func (s *Server) putAccessPolicies(w http.ResponseWriter, t target, body map[string]any) string {
	kind := strings.ToLower(t.Name)
	if kind != "add" && kind != "replace" && kind != "remove" {
		writeError(w, 400, "InvalidOperationKind",
			"The access policy operation '%s' is not one of add, replace or remove.", t.Name)
		return ""
	}
	props, _ := body["properties"].(map[string]any)
	given, _ := props["accessPolicies"].([]any)

	// One Store.Update: read, change and write under the store's lock, so
	// two policies applied at once (azurerm runs them concurrently) cannot
	// each restore the vault the other one read.
	err := s.store.Update(t.ParentID, func(vault map[string]any) error {
		vp, _ := vault["properties"].(map[string]any)
		if vp == nil {
			vp = map[string]any{}
			vault["properties"] = vp
		}
		current, _ := vp["accessPolicies"].([]any)
		for _, g := range given {
			ge, _ := g.(map[string]any)
			if ge == nil {
				continue
			}
			current = applyAccessPolicy(current, ge, kind)
		}
		if current == nil {
			current = []any{}
		}
		vp["accessPolicies"] = current
		return nil
	})
	if err != nil {
		writeError(w, 404, "ResourceNotFound", "The Resource '%s' was not found.", t.ParentID)
		return ""
	}
	if given == nil {
		given = []any{}
	}
	// An access-policy write is the one Key Vault event the keyvault package
	// cannot see, so it is reported here (eventgrid_delivery.go).
	s.vaultAccessPolicyChanged(t.ParentID)
	writeJSON(w, 200, map[string]any{
		"id": t.ID, "name": t.Name, "type": typeVaultAccessPolicies,
		"properties": map[string]any{"accessPolicies": given},
	})
	return ""
}

// applyAccessPolicy applies one entry to the list. An entry is identified by
// its object and application ids: add unions permissions into a matching
// entry (or appends), replace swaps them, remove subtracts them and drops an
// entry left with none.
func applyAccessPolicy(list []any, given map[string]any, kind string) []any {
	idx := -1
	for i, e := range list {
		if em, _ := e.(map[string]any); em != nil && sameAccessPolicyPrincipal(em, given) {
			idx = i
			break
		}
	}
	switch kind {
	case "add":
		if idx < 0 {
			return append(list, deepCopy(given))
		}
		list[idx] = mergePermissions(list[idx].(map[string]any), given, unionPermission)
	case "replace":
		if idx < 0 {
			return append(list, deepCopy(given))
		}
		list[idx] = deepCopy(given)
	case "remove":
		if idx < 0 {
			return list
		}
		left := mergePermissions(list[idx].(map[string]any), given, subtractPermission)
		if permissionsEmpty(left) {
			return append(list[:idx:idx], list[idx+1:]...)
		}
		list[idx] = left
	}
	return list
}

func sameAccessPolicyPrincipal(a, b map[string]any) bool {
	return strings.EqualFold(str(a["objectId"]), str(b["objectId"])) &&
		strings.EqualFold(str(a["applicationId"]), str(b["applicationId"]))
}

func mergePermissions(have, given map[string]any, op func(a, b []any) []any) map[string]any {
	out := deepCopy(have)
	hp, _ := out["permissions"].(map[string]any)
	if hp == nil {
		hp = map[string]any{}
		out["permissions"] = hp
	}
	gp, _ := given["permissions"].(map[string]any)
	for _, k := range accessPolicyPermissionKinds {
		a, _ := hp[k].([]any)
		b, _ := gp[k].([]any)
		if r := op(a, b); r != nil {
			hp[k] = r
		} else {
			delete(hp, k)
		}
	}
	return out
}

// Permissions compare case-insensitively ("Get" and "get" are one), and
// keep the spelling they were first written with.
func unionPermission(a, b []any) []any {
	out := append([]any(nil), a...)
	for _, v := range b {
		if !containsFold(out, str(v)) {
			out = append(out, v)
		}
	}
	return out
}

func subtractPermission(a, b []any) []any {
	var out []any
	for _, v := range a {
		if !containsFold(b, str(v)) {
			out = append(out, v)
		}
	}
	return out
}

func containsFold(list []any, s string) bool {
	for _, v := range list {
		if strings.EqualFold(str(v), s) {
			return true
		}
	}
	return false
}

func permissionsEmpty(entry map[string]any) bool {
	p, _ := entry["permissions"].(map[string]any)
	for _, k := range accessPolicyPermissionKinds {
		if l, _ := p[k].([]any); len(l) > 0 {
			return false
		}
	}
	return true
}
