package azure

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Management locks (Microsoft.Authorization/locks).
//
// Until 2026-12-19 a lock was stored, listed and never read: a network with
// CanNotDelete was deleted. The rules are Microsoft's, from
// learn.microsoft.com/azure/azure-resource-manager/management/lock-resources
// (read 2026-12-19):
//
//   - CanNotDelete: "authorized users can read and modify a resource, but
//     they can't delete it".
//   - ReadOnly: "similar to restricting all authorized users to the
//     permissions that the Reader role provides", which blocks every POST
//     action too -- "Locks prevent the POST method", listKeys by name.
//   - "When you apply a lock at a parent scope, all resources within that
//     scope inherit the same lock", extension resources included, and "the
//     most restrictive lock in the inheritance chain takes precedence".
//   - One locked resource "blocks the whole delete operation" of its group:
//     "A partial deletion isn't possible".
//   - "Locks only apply to control plane Azure operations and not to data
//     plane operations."
//
// A lock "overrides any user permissions", so it is judged whoever asks and
// whether or not --enforce-iam is on.
const (
	typeLock         = "Microsoft.Authorization/locks"
	lockPathMarker   = "/providers/microsoft.authorization/locks/"
	lockReadOnly     = "ReadOnly"
	lockCanNotDelete = "CanNotDelete"
)

func registerLockHooks(s *Server) {
	s.registerHook(typeLock, Hook{
		// Microsoft's Delete pages give 200 and 204. az 2.90.0 exits 1 on a
		// 202 and azurerm 4.81.0 fails its destroy on one, each after the
		// lock was really gone.
		DeleteStatus: 200,
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			if t.ManagementGroup != "" || t.Tenant {
				// "You can't add a lock to management groups."
				return &armError{400, "InvalidLockScope",
					"A lock can be placed on a subscription, a resource group or a resource, not on " + t.ParentID + "."}
			}
			props, _ := body["properties"].(map[string]any)
			switch level := str(props["level"]); {
			case eq(level, lockReadOnly):
				props["level"] = lockReadOnly
			case eq(level, lockCanNotDelete):
				props["level"] = lockCanNotDelete
			default:
				// Kept, it would be a lock that locks nothing.
				return &armError{400, "InvalidLockLevel",
					"properties.level must be CanNotDelete or ReadOnly; got \"" + level + "\"."}
			}
			return nil
		},
	})
}

// lockScope is the id a lock protects: everything before the lock's own
// provider segment.
func lockScope(lockID string) string {
	i := strings.LastIndex(strings.ToLower(lockID), lockPathMarker)
	if i < 0 {
		return lockID
	}
	return lockID[:i]
}

// lockRefusal says why a lock stops this request, or nil.
func (s *Server) lockRefusal(t target, method string) *armError {
	if eq(t.Type, typeLock) {
		return nil // a lock is taken off by deleting it, so no lock guards one
	}
	action, _ := armAction(t, method)
	if strings.HasSuffix(action, "/read") {
		return nil
	}
	deleting := method == http.MethodDelete
	for _, res := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeLock) }) {
		var lock struct {
			Properties struct {
				Level string `json:"level"`
			} `json:"properties"`
		}
		if json.Unmarshal(res.Body, &lock) != nil {
			continue
		}
		scope, level := lockScope(res.ID), lock.Properties.Level
		blocked := false
		switch {
		case scopeCovers(scope, t.ID):
			blocked = deleting || eq(level, lockReadOnly)
		case deleting && scopeCovers(t.ID, scope):
			blocked = true // a lock on something inside it
		}
		if !blocked {
			continue
		}
		verb := "write"
		if deleting {
			verb = "delete"
		}
		// No Microsoft page read gives the status or the code, so both are
		// Nimbus's choice.
		return &armError{http.StatusConflict, "ScopeLocked",
			"The scope '" + t.ID + "' cannot perform " + verb + " operation because following scope(s) are locked: '" +
				scope + "' (" + level + " lock '" + res.Name + "'). Please remove the lock and try again."}
	}
	return nil
}

// lockedTemplate refuses a deployment that would write something a lock
// protects, before any of its resources is created.
func (s *Server) lockedTemplate(ids []string) *armError {
	for _, id := range ids {
		if t, ok := parseTarget(id); ok {
			if ref := s.lockRefusal(t, http.MethodPut); ref != nil {
				return ref
			}
		}
	}
	return nil
}

// listLocks lists the locks at a scope "and all lower scopes", which is how
// azure-cli 2.90.0 describes the call and what its `az lock show` and `az
// lock delete` search. atScope() narrows it to the scope itself.
func (s *Server) listLocks(w http.ResponseWriter, r *http.Request, t target) {
	only := strings.Contains(strings.ToLower(r.URL.Query().Get("$filter")), "atscope()")
	s.listByFilter(w, func(res *core.Resource) bool {
		if !eq(res.Type, typeLock) {
			return false
		}
		scope := lockScope(res.ID)
		return eq(scope, t.ID) || (!only && scopeCovers(t.ID, scope))
	})
}
