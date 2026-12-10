package azure

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Management groups: the scope ABOVE a subscription.
//
// They exist here for one reason: `az deployment mg create` needs a
// group to deploy into, and a deployment at that scope is the whole
// point of the type. A management group is not a resource somebody
// draws an architecture around -- it is a container for subscriptions,
// and Nimbus holds no subscription hierarchy.
//
// So they are deliberately FLAT. Real ARM nests them, with every group
// under a tenant root group and `properties.details.parent` naming its
// parent; Nimbus keeps one level, because a nesting nothing consults
// would be a claim the emulator cannot honour. Stated in the roadmap
// rather than implied by a `parent` field that never decides anything.

const typeManagementGroup = "Microsoft.Management/managementGroups"

// registerManagementGroupHooks adds the hook.
func registerManagementGroupHooks(s *Server) {
	s.registerHook(typeManagementGroup, Hook{
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			s.beforeManagementGroupPut(body, t)
			return nil
		},
		// 200, not the usual 201. `az account management-group create`
		// refuses a 201 outright -- `Operation returned an invalid
		// status 'Created'` -- while quoting a perfectly correct body
		// back, so it reads as a content problem and is a status
		// problem. The FOURTH time this exact confusion has come up
		// here, after storage accounts, `Microsoft.Web`'s creates and
		// the Key Vault certificate create. Measured against az 2.90.0.
		CreateStatus: 200,
	})
}

// beforeManagementGroupPut fills what a client reads back.
//
// A management group's id has NO subscription in it and no `providers`
// segment pointing at itself -- it is
// `/providers/Microsoft.Management/managementGroups/{name}`, which is
// the same kind of exception a resource group's id is: the generic
// builder would be wrong for the one type the scope is named after.
func (s *Server) beforeManagementGroupPut(b map[string]any, t target) {
	props, _ := b["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		b["properties"] = props
	}
	if props["displayName"] == nil || props["displayName"] == "" {
		// Real ARM defaults the display name to the group's id, which is
		// what `az account management-group list` shows in its NAME
		// column -- an empty one reads as a group with no name.
		props["displayName"] = t.Name
	}
	// The TENANT owns every management group, and that is the one piece
	// of hierarchy Nimbus does model, because it is the same for all of
	// them and needs no parent lookup.
	if props["tenantId"] == nil {
		props["tenantId"] = s.cfg.TenantID
	}
	b["name"] = t.Name
	b["id"] = t.ID
	b["type"] = typeManagementGroup
}

// --- which subscriptions belong to a group --------------------------------
//
// Membership is what gives the scope above a subscription its meaning.
// Without it a management group was a container holding nothing: measured
// 2026-12-10, a principal holding Reader AT a group saw no subscriptions,
// was refused the subscription and refused a resource group inside it,
// while the group object itself answered 200.
//
// It is recorded on the group, in a top-level `nimbusSubscriptions` field.
// Top-level and Nimbus-named for the reason nimbusContainer and
// nimbusSSHPort are: an extra field there is ignored by every client
// measured (azurerm plans clean over them), where one invented under
// `properties` would sit among fields real ARM defines.
//
// A subscription has exactly ONE parent, so joining a group leaves
// whichever group held it before. Without that it would be reachable from
// two groups at once and an assignment at either would govern it.

// mgSubscriptionsField is where a group records its members.
const mgSubscriptionsField = "nimbusSubscriptions"

// memberSubscriptions lists the subscription ids a group holds.
func memberSubscriptions(body map[string]any) []string {
	raw, _ := body[mgSubscriptionsField].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if id := str(v); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// managementGroupMembers returns the subscription ids a group holds, or
// nil for a group that does not exist.
func (s *Server) managementGroupMembers(group string) []string {
	res, err := s.store.Get(mgID(group))
	if err != nil {
		return nil
	}
	var body map[string]any
	if json.Unmarshal(res.Body, &body) != nil {
		return nil
	}
	return memberSubscriptions(body)
}

// subscriptionsUnder is every subscription SCOPE a management-group scope
// reaches. An empty answer for anything that is not a management-group
// scope, so a caller can use it unconditionally.
func (s *Server) subscriptionsUnder(scope string) []string {
	name, ok := managementGroupNameOf(scope)
	if !ok {
		return nil
	}
	ids := s.managementGroupMembers(name)
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, "/subscriptions/"+id)
	}
	return out
}

// managementGroupNameOf reads a group's name out of a scope that IS a
// management group, exactly -- not one of something inside it, which is
// governed by its own id.
func managementGroupNameOf(scope string) (string, bool) {
	const prefix = "/providers/microsoft.management/managementgroups/"
	lower := strings.ToLower(strings.TrimSuffix(scope, "/"))
	if !strings.HasPrefix(lower, prefix) {
		return "", false
	}
	name := strings.TrimSuffix(scope, "/")[len(prefix):]
	if name == "" || strings.Contains(name, "/") {
		return "", false
	}
	return name, true
}

func mgID(name string) string {
	return "/providers/Microsoft.Management/managementGroups/" + name
}

// putManagementGroupSubscription adds a subscription to a group, taking it
// out of any other group first.
//
// 200, not 201: `az account management-group create` refuses a 201
// outright, and the same generated client serves this call.
func (s *Server) putManagementGroupSubscription(w http.ResponseWriter, t target) {
	group := t.ManagementGroup
	if !s.store.Exists(mgID(group)) {
		writeError(w, 404, "ResourceNotFound",
			"The management group '%s' could not be found.", group)
		return
	}
	if !s.store.Exists("/subscriptions/" + t.Subscription) {
		writeError(w, 404, "SubscriptionNotFound",
			"The subscription '%s' could not be found.", t.Subscription)
		return
	}

	// Out of every other group first. A subscription has one parent, and
	// the store is walked rather than a reverse index kept: a second
	// place recording the same fact is the log-group index's bug waiting
	// to happen, and there are a handful of groups at most.
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeManagementGroup) && !eq(r.ID, mgID(group))
	}) {
		s.removeMember(res.ID, t.Subscription)
	}
	// Through Update, so a second membership written at the same instant
	// cannot restore the list this one read.
	_ = s.store.Update(mgID(group), func(body map[string]any) error {
		ids := memberSubscriptions(body)
		for _, id := range ids {
			if eq(id, t.Subscription) {
				return errNoChange
			}
		}
		body[mgSubscriptionsField] = append(anyList(ids), t.Subscription)
		return nil
	})

	writeJSON(w, 200, mgSubscriptionJSON(group, t.Subscription))
}

// deleteManagementGroupSubscription takes a subscription out of a group.
// Removing one that is not there succeeds, as a delete should.
func (s *Server) deleteManagementGroupSubscription(w http.ResponseWriter, t target) {
	s.removeMember(mgID(t.ManagementGroup), t.Subscription)
	writeJSON(w, 200, map[string]any{})
}

func (s *Server) removeMember(groupID, subscription string) {
	_ = s.store.Update(groupID, func(body map[string]any) error {
		ids := memberSubscriptions(body)
		kept := make([]any, 0, len(ids))
		for _, id := range ids {
			if !eq(id, subscription) {
				kept = append(kept, id)
			}
		}
		if len(kept) == len(ids) {
			return errNoChange
		}
		body[mgSubscriptionsField] = kept
		return nil
	})
}

func anyList(in []string) []any {
	out := make([]any, 0, len(in))
	for _, v := range in {
		out = append(out, v)
	}
	return out
}

// mgSubscriptionJSON is the association ARM answers with.
func mgSubscriptionJSON(group, subscription string) map[string]any {
	return map[string]any{
		"id":     mgID(group) + "/subscriptions/" + subscription,
		"name":   subscription,
		"type":   "Microsoft.Management/managementGroups/subscriptions",
		"tenant": nil,
	}
}

// expandManagementGroupChildren adds `properties.children` to a group's
// body, for a read that asked for it.
//
// Only on $expand=children, which is what real ARM gates it on -- a field
// that is always there is the "an empty object echoed back is not the same
// as absent" trap, and a client would flatten an empty list into
// configuration nobody wrote.
func expandManagementGroupChildren(body map[string]any) map[string]any {
	out := make(map[string]any, len(body))
	for k, v := range body {
		out[k] = v
	}
	props, _ := out["properties"].(map[string]any)
	copied := map[string]any{}
	for k, v := range props {
		copied[k] = v
	}
	children := []any{}
	for _, id := range memberSubscriptions(body) {
		children = append(children, map[string]any{
			"type":        "/subscriptions",
			"id":          "/subscriptions/" + id,
			"name":        id,
			"displayName": id,
		})
	}
	copied["children"] = children
	out["properties"] = copied
	// The members are bookkeeping, not something a client reads.
	delete(out, mgSubscriptionsField)
	return out
}

// hasString is a case-insensitive membership test, since ARM resolves ids
// without regard to case.
func hasString(list []string, want string) bool {
	for _, v := range list {
		if eq(v, want) {
			return true
		}
	}
	return false
}

// expandsChildren reads $expand, which arrives as `children` or
// `children,path` depending on the client.
func expandsChildren(r *http.Request) bool {
	for _, v := range r.URL.Query()["$expand"] {
		for _, part := range strings.Split(v, ",") {
			if eq(strings.TrimSpace(part), "children") {
				return true
			}
		}
	}
	return false
}
