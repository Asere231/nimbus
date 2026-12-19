package azure

import (
	"strings"
)

// ARM paths look like:
//
//   /subscriptions/{sub}
//   /subscriptions/{sub}/resourceGroups/{rg}
//   /subscriptions/{sub}/resourceGroups/{rg}/providers/{ns}/{type}/{name}[/{childType}/{childName}...]
//   /subscriptions/{sub}/providers/{ns}/{type}/{name}               (subscription-scoped)
//   {any resource id}/providers/{ns}/{type}/{name}                   (extension resources, e.g. role assignments)
//
// An even number of type/name segments after providers/{ns} addresses one
// resource; an odd number addresses a collection (GET = list) or, on POST, an
// action on the resource before it (e.g. .../storageAccounts/x/listKeys).

// target is what an ARM path points at.
type target struct {
	Kind          string // subscription, subscriptions, resourceGroup, resourceGroups, rgResources, subResources, providers, provider, providerRegister, locations, resource, collection, managementGroups
	Subscription  string
	ResourceGroup string
	// ManagementGroup is set when the path is rooted at one, which is a
	// scope ABOVE a subscription. Empty for every other path.
	ManagementGroup string
	// Tenant is true when the path is rooted at the tenant itself --
	// `/providers/{ns}/...` with no subscription and no management group.
	// That is the widest scope ARM has, and the only one whose scope
	// prefix is the empty string, which is why it needs a flag rather
	// than being inferred from an empty field.
	Tenant    bool
	Namespace string
	ID        string // canonical ID of the resource (Kind == resource) or of the collection's parent
	Type      string // full type, e.g. Microsoft.Network/virtualNetworks/subnets
	Name      string
	ParentID  string // for resources: the containing resource (RG, VNet, subscription, ...)
	Action    string // last segment when a collection path is used with POST
	// caller is the request's Authorization header, kept because a template
	// deployment creates its resources later, in the background, and each
	// one is authorized as whoever sent the template.
	caller string
}

func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func eq(a, b string) bool { return strings.EqualFold(a, b) }

// armSegments is splitPath without the one empty segment a real client
// sends. az's generic resource commands fill in the template
//
//	.../providers/{ns}/{parentResourcePath}/{resourceType}/{name}
//
// and a top-level resource has no parent, so `az resource delete -g G -n X
// --resource-type Microsoft.Network/virtualNetworks` (and show, update,
// tag, create, invoke-action and `az lock`) asks for
// `.../providers/Microsoft.Network//virtualNetworks/X` (az 2.90.0, measured
// 2026-12-18). Kept, the empty segment made the type/name count odd, so the
// path read as a COLLECTION: every verb answered 200 with an empty list, a
// delete included, and az reported success over a resource nothing touched.
//
// Only that position, at each providers/{ns}, because an extension
// resource's scope can hold one too. Anywhere else an empty segment is a
// name somebody left out: closing up `virtualNetworks//subnets/s` would
// address a network called "subnets". hasEmptySegment refuses those.
func armSegments(p string) []string {
	seg := splitPath(p)
	out := make([]string, 0, len(seg))
	for i, x := range seg {
		if x == "" && i >= 2 && eq(seg[i-2], "providers") && seg[i-1] != "" {
			continue
		}
		out = append(out, x)
	}
	return out
}

// hasEmptySegment reports whether an ARM path still has an empty segment
// once az's own is dropped.
func hasEmptySegment(path string) bool {
	seg := armSegments(path)
	if len(seg) == 0 || !eq(seg[0], "subscriptions") && !eq(seg[0], "providers") {
		return false
	}
	for _, x := range seg {
		if x == "" {
			return true
		}
	}
	return false
}

// parseTarget turns an ARM URL path into a target. ok is false for paths that
// are not ARM paths at all.
func parseTarget(path string) (t target, ok bool) {
	seg := armSegments(path)
	if len(seg) == 0 || hasEmptySegment(path) {
		return t, false
	}

	// The SCOPE ROOT, which is not always a subscription. ARM has four,
	// and a deployment can be made at any of them:
	//
	//	/subscriptions/{sub}/resourceGroups/{rg}/...   group
	//	/subscriptions/{sub}/...                       subscription
	//	/providers/Microsoft.Management/managementGroups/{mg}/...
	//	/providers/{ns}/...                            tenant
	//
	// Everything after the root goes through the same provider-path
	// machinery below, so the two wider scopes needed a root rather than
	// a parallel parser.
	var subID string
	var rest []string
	switch {
	case eq(seg[0], "subscriptions"):
		if len(seg) == 1 {
			t.Kind = "subscriptions"
			return t, true
		}
		t.Subscription = seg[1]
		subID = "/subscriptions/" + seg[1]
		rest = seg[2:]

	case isManagementGroupPath(seg):
		// /providers/Microsoft.Management/managementGroups[/{mg}[/...]]
		if len(seg) == 3 {
			t.Kind = "managementGroups"
			return t, true
		}
		t.ManagementGroup = seg[3]
		subID = "/providers/Microsoft.Management/managementGroups/" + seg[3]
		if len(seg) == 4 {
			t.Kind = "resource"
			t.ID = subID
			t.Type = "Microsoft.Management/managementGroups"
			t.Name = seg[3]
			// A management group's parent is the TENANT, which has no id
			// of its own -- so it is left empty rather than invented.
			// Real ARM nests management groups under one another; Nimbus
			// keeps them flat, which is stated in the roadmap.
			return t, true
		}
		// A subscription's MEMBERSHIP of this group, which is its own
		// path rather than a resource under it:
		// .../managementGroups/{mg}/subscriptions/{subscriptionId}.
		// Measured from az 2.90.0 with --debug, `az account
		// management-group subscription add` sends exactly that, PUT,
		// api-version 2021-04-01, and `remove` the same path with
		// DELETE.
		if len(seg) == 6 && eq(seg[4], "subscriptions") {
			t.Kind = "mgSubscription"
			t.Subscription = seg[5]
			t.ID = subID + "/subscriptions/" + seg[5]
			return t, true
		}
		rest = seg[4:]

	case eq(seg[0], "providers"):
		// Rooted at the tenant: the scope prefix is the empty string,
		// which is correct here and is exactly why `Tenant` is a flag.
		// An empty field standing in for a scope is what produced
		// "ParentResourceNotFound: Parent resource
		// '/subscriptions/.../resourceGroups/' not found" at
		// subscription scope.
		t.Tenant = true
		rest = seg

	default:
		return t, false
	}

	if len(rest) == 0 {
		t.Kind, t.ID = "subscription", subID
		return t, true
	}

	// Find the LAST providers/{ns} so extension resources resolve to their own type.
	last := -1
	for i := 0; i+1 < len(rest); i++ {
		if eq(rest[i], "providers") {
			last = i
		}
	}

	if last == -1 {
		switch {
		case eq(rest[0], "locations") && len(rest) == 1:
			t.Kind = "locations"
		case eq(rest[0], "providers") && len(rest) == 1:
			t.Kind = "providers"
		case eq(rest[0], "resources") && len(rest) == 1:
			// Every resource in the subscription, with an optional $filter.
			// azurerm's Key Vault cache uses this to map a vault URI back to
			// a resource ID, and fails the whole operation if it 404s.
			t.Kind = "subResources"
			t.ID = subID
		case eq(rest[0], "resourceGroups") && len(rest) == 1:
			t.Kind = "resourceGroups"
		case eq(rest[0], "resourceGroups") && len(rest) == 2:
			t.Kind = "resourceGroup"
			t.ResourceGroup = rest[1]
			t.ID = subID + "/resourceGroups/" + rest[1]
			t.Type = "Microsoft.Resources/resourceGroups"
			t.Name = rest[1]
			t.ParentID = subID
		case eq(rest[0], "resourceGroups") && len(rest) == 3 && eq(rest[2], "resources"):
			t.Kind = "rgResources"
			t.ResourceGroup = rest[1]
			t.ID = subID + "/resourceGroups/" + rest[1]
		case eq(rest[0], "resourceGroups") && len(rest) == 3:
			t.Kind = "rgAction"
			t.ResourceGroup = rest[1]
			t.ID = subID + "/resourceGroups/" + rest[1]
			t.Action = rest[2]
		default:
			return t, false
		}
		return t, true
	}

	// Subscription-level provider operations: /providers/{ns} and /providers/{ns}/register
	if last == 0 && len(rest) == 2 {
		t.Kind, t.Namespace = "provider", rest[1]
		return t, true
	}
	if last == 0 && len(rest) == 3 && (eq(rest[2], "register") || eq(rest[2], "unregister")) {
		t.Kind, t.Namespace, t.Action = "providerRegister", rest[1], rest[2]
		return t, true
	}

	scope := canonicalScope(subID, rest[:last])
	if len(rest) >= 2 && eq(rest[0], "resourceGroups") {
		t.ResourceGroup = rest[1]
	}
	t.Namespace = rest[last+1]
	pairs := rest[last+2:]
	if len(pairs) == 0 {
		return t, false
	}

	base := scope + "/providers/" + t.Namespace
	types := []string{t.Namespace}
	cur := base
	parent := scope
	for i := 0; i < len(pairs); i += 2 {
		types = append(types, pairs[i])
		if i+1 < len(pairs) {
			parent = cur
			if i == 0 {
				parent = scope
			}
			cur = cur + "/" + pairs[i] + "/" + pairs[i+1]
		}
	}

	if len(pairs)%2 == 0 {
		t.Kind = "resource"
		t.ID = cur
		t.Type = strings.Join(types, "/")
		t.Name = pairs[len(pairs)-1]
		t.ParentID = parent
		return t, true
	}

	// Odd: a collection under `cur`, or an action on `cur`.
	t.Kind = "collection"
	t.Type = strings.Join(types, "/")
	t.ID = cur
	if len(pairs) == 1 {
		t.ID = scope
	}
	t.Action = pairs[len(pairs)-1]
	return t, true
}

// canonicalScope rebuilds the scope part of an ID with ARM's canonical casing
// for the well-known segments.
func canonicalScope(subID string, seg []string) string {
	out := subID
	for i := 0; i < len(seg); i++ {
		s := seg[i]
		switch {
		case eq(s, "resourceGroups"):
			s = "resourceGroups"
		case eq(s, "providers"):
			s = "providers"
		}
		out += "/" + s
	}
	return out
}

// normalizeLocation turns "East US" into "eastus", like Azure does.
func normalizeLocation(l string) string {
	return strings.ToLower(strings.ReplaceAll(l, " ", ""))
}

// isManagementGroupPath reports whether a path is rooted at a management
// group. Matched on the literal provider and type, because
// `/providers/{ns}/...` at tenant scope is otherwise the same shape.
func isManagementGroupPath(seg []string) bool {
	return len(seg) >= 3 && eq(seg[0], "providers") &&
		eq(seg[1], "Microsoft.Management") && eq(seg[2], "managementGroups")
}
