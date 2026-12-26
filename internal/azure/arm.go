package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Hook lets a resource type add behaviour on top of the generic handler:
// validation, server-generated fields, keeping parents in sync, or starting a
// real local engine (k3s for AKS, a store for blobs, ...).
type Hook struct {
	// BeforePut can modify the body that will be stored, or return an
	// *armError to reject the request. existing is nil on create.
	BeforePut func(s *Server, t target, body map[string]any, existing map[string]any) *armError
	// AfterPut runs once the resource is stored.
	AfterPut func(s *Server, t target, body map[string]any)
	// BeforeDelete may refuse to delete one that exists.
	BeforeDelete func(s *Server, t target) *armError
	// AfterDelete runs once the resource (and its children) are gone. body is
	// the resource as it was last stored, because a hook cleaning up after a
	// resource usually needs more than its ID -- a vault's location, say.
	AfterDelete func(s *Server, t target, body map[string]any)
	// Backing is "real" when a local engine actually runs this type.
	Backing string
	// CreateStatus overrides the status a successful create returns. Most
	// types are happy with 201, but a few are declared long-running in the
	// SDK and their generated clients reject anything else:
	//
	//	performing Create: unexpected status 201 (201 Created)
	//
	// Storage accounts are the first such type. Zero means 201.
	CreateStatus int
	// DeleteStatus overrides the status a successful delete returns. Most
	// deletes are long-running and answer 202 with an async-operation header,
	// but some are synchronous and their clients reject the 202:
	//
	//	unexpected status 202 (202 Accepted) received with no body
	//
	// Zero means 202.
	DeleteStatus int
	// UpdateStatus overrides the status of a successful write that did
	// NOT create: a PUT on something that exists, or a PATCH. Zero means
	// 200. The same generated-client rule as CreateStatus, on the other
	// half of a write: Postgres flexible servers declare 202 as the ONLY
	// acceptable answer to both CreateOrUpdate and Update, so an apply
	// that changes one fails on the generic 200 however right the body.
	UpdateStatus int
	// DeleteReturnsBody makes a successful delete answer with the resource
	// that was removed, which is what ARM does for a few types -- role
	// assignments among them. Most types answer an empty body, so this is
	// opt-in rather than the default.
	DeleteReturnsBody bool
	// Provision runs in the BACKGROUND after the resource is stored, for types
	// backed by something that genuinely takes time to start -- a k3s
	// container, not a map entry.
	//
	// The write answers immediately with provisioningState "Creating" and an
	// operation the client can poll. When Provision returns, the resource
	// moves to Succeeded, or to Failed carrying the error, and the operation
	// does the same. A type without this stays fully synchronous.
	Provision func(s *Server, t target, body map[string]any) error
	// RunningState is the provisioningState a Provision type reports while
	// it runs. Empty means "Creating", which is right for a resource and
	// wrong for a deployment: ARM's deployment states are Accepted,
	// Running, Succeeded, Failed and Canceled, and a deployment read
	// "Creating" here for as long as it ran (measured with az 2.90.0).
	RunningState string
	// NewestOnly is for a type whose changes overlap, a site: one start at a
	// time, and only the newest is recorded. See site_turns.go.
	NewestOnly bool
	// Teardown removes what a resource of this type runs. It is called with
	// the record still there, marked as being deleted, and the record goes
	// once it returns; see delete.go. It must remove what an unfinished or a
	// failed start left as well as what is registered, and it returns an
	// error only when Docker could not be asked. AfterDelete still runs
	// after the record has gone, for bookkeeping.
	Teardown func(ctx context.Context, s *Server, t target) error
	// PatchCreates lets a PATCH create the resource instead of 404ing.
	//
	// Refusing a PATCH of something absent is right for an ordinary
	// resource -- you cannot patch what is not there -- and wrong for a
	// sub-resource that ARM treats as always existing alongside its
	// parent. A site's `config/web` is one: azurerm PATCHes it when
	// UPDATING a function app, nothing had ever been stored there, and
	// the apply failed with
	//
	//	updating Site Config for Linux App Service ...: unexpected status
	//	404 ... 'Microsoft.Web/sites/config/web' was not found
	PatchCreates bool
	// SkipSpecDefaults stops applySpecDefaults filling this type's fields
	// from Microsoft's published specs.
	//
	// Those defaults exist for "the types nobody wrote a hook for", and
	// for a type whose behaviour IS hand-written they can do harm: a
	// field Microsoft documents a default for, that the real client does
	// not send and defaults differently itself, becomes a permanent diff.
	// Measured on a function app, where the generated table filled
	// siteConfig.http20Enabled with true (Microsoft's default) while
	// azurerm's schema defaults it to false, so every plan after a clean
	// apply wanted to change it -- and filled properties.backup with
	// null, which azurerm flattens into a `backup` block the
	// configuration does not have. Present-and-null is not absent.
	SkipSpecDefaults bool
}

type armError struct {
	Status  int
	Code    string
	Message string
}

func (s *Server) hookFor(typ string) Hook { return s.hooks[strings.ToLower(typ)] }

func (s *Server) registerHook(typ string, h Hook) {
	s.hooks[strings.ToLower(typ)] = h
	// Every registration is recorded, children included, though only a
	// top-level key is ever looked up; no type is registered twice in two
	// casings. Guards for both were written first, and injections removing
	// them broke nothing.
	s.hookTypes[strings.ToLower(typ)] = typ
}

// canonicalType answers a type with its TOP-LEVEL part -- the namespace and
// the first type segment -- in the casing its hook was registered under,
// and the rest as the path sent it. A type no hook knows is left alone.
//
// parseTarget builds a type from the request path, so it carries whatever
// casing the client used, and az's azure-mgmt-trafficmanager 1.0.0 sends
// `trafficmanagerprofiles` all lower-case (as the spec's own path does).
// Real ARM corrects it: Microsoft's trafficmanager 2022-04-01 examples
// answer `Microsoft.Network/trafficManagerProfiles`. Measured 2026-12-06
// with az 2.90.0: before this, `az resource show` read the lower-case
// type. A survey of every hooked type against the paths az's SDKs send
// found Traffic Manager the only one that differs, so today only it
// changes. Bryan's scope: the type only, for hooked types; the id keeps
// the path's casing, a separate finding.
func (s *Server) canonicalType(typ string) string {
	parts := strings.SplitN(typ, "/", 3)
	if len(parts) < 2 {
		return typ
	}
	top, ok := s.hookTypes[strings.ToLower(parts[0]+"/"+parts[1])]
	if !ok {
		return typ
	}
	if len(parts) == 3 {
		return top + "/" + parts[2]
	}
	return top
}

// canonicalID gives the id's OWN `providers/{namespace}/{type}` pair -- the
// last one, which names the resource's type -- the casing its hook was
// registered under, and leaves everything else as sent: names, child
// segments, unhooked types, and the SCOPE of an extension resource, which
// is another resource's id. It is canonicalType applied to an id.
//
// Called only on CREATE: an id is stable once a resource exists, so one
// stored before this keeps its casing (Bryan's option A). Microsoft's
// trafficmanager 2022-04-01 examples (azure-rest-api-specs at 8e8e976d) hold
// 8 ids, all `trafficManagerProfiles`, while az's azure-mgmt-trafficmanager
// 1.0.0 creates through `trafficmanagerprofiles`. The store's key is
// lower-cased, so a lookup by either spelling finds the resource whatever
// this returns.
func (s *Server) canonicalID(id string) string {
	seg := strings.Split(id, "/")
	i := len(seg) - 3
	for ; i >= 0 && !strings.EqualFold(seg[i], "providers"); i-- {
	}
	if i < 0 {
		return id
	}
	top, ok := s.hookTypes[strings.ToLower(seg[i+1]+"/"+seg[i+2])]
	if !ok {
		return id
	}
	parts := strings.SplitN(top, "/", 2)
	seg[i+1], seg[i+2] = parts[0], parts[1]
	return strings.Join(seg, "/")
}

// handleARM is the generic Resource Manager implementation. It accepts any
// resource type (the "accepted" tier) and defers to hooks for richer ones.
func (s *Server) handleARM(w http.ResponseWriter, r *http.Request) string {
	t, ok := parseTarget(r.URL.Path)
	if !ok && hasEmptySegment(r.URL.Path) {
		// The status and code are Nimbus's: no Microsoft page read says
		// what ARM answers. See armSegments for the one that is allowed.
		writeError(w, 400, "InvalidResourcePath",
			"The path %s has an empty segment: a name or a type is missing between two slashes.", r.URL.Path)
		return "empty path segment"
	}
	if !ok {
		writeError(w, 404, "InvalidResourceType", "Nimbus does not recognise the path %q", r.URL.Path)
		return "unrecognised path"
	}
	t.caller = r.Header.Get("Authorization")
	if t.Subscription != "" {
		s.ensureSubscription(t.Subscription)
	}

	// Here rather than beside the permission check in route, because a
	// template's own resources arrive here and never pass through there.
	if ref := s.lockRefusal(t, r.Method); ref != nil {
		writeError(w, ref.Status, ref.Code, "%s", ref.Message)
		return "locked"
	}

	if note, done := s.shareRequest(w, r, t); done {
		return note
	}

	// Role definitions are not stored resources: Azure's built-in roles exist
	// in every subscription and nobody creates them, so they are served from
	// a table instead of the store. Both a list (filtered by role name) and a
	// read by GUID land here.
	if eq(t.Type, typeRoleDefinition) {
		return s.handleRoleDefinitions(w, r, t)
	}
	// Soft-deleted vaults and vault name availability are served the same
	// way: they are subscription-level Key Vault endpoints, not resources
	// anyone creates.
	if isKeyVaultSubscriptionPath(t) {
		return s.handleKeyVaultSubscriptionPath(w, r, t)
	}
	// Soft-deleted API Management services, the same shape for the same
	// reason: azurerm's destroy purges through them.
	if isAPIMDeletedServicePath(t) {
		return s.handleAPIMDeletedService(w, r, t)
	}
	// A deployment's operations list is a collection with no resources of its
	// own: it is served from what the deployment recorded as it ran.
	if isDeploymentOperationsPath(t) && r.Method == http.MethodGet {
		return s.handleDeploymentOperations(w, t)
	}
	// A site's config sub-resources are VIEWS on the site, not children
	// anybody creates. azurerm sends the app settings INSIDE the site body
	// and then reads them back from a path of their own, which 404s if it
	// is looked up in the store -- and the 404 fails the apply. Same
	// shape as a role definition: not a stored resource.
	if r.Method == http.MethodGet && (eq(t.Type, typeSiteConfig) || eq(t.Type, typeSitePublish)) {
		return s.handleSiteConfig(w, t)
	}

	// How a deployment of code to a site is going; az polls it.
	if r.Method == http.MethodGet && eq(t.Type, typeSiteDeployStatus) {
		return s.deploymentStatus(w, t)
	}

	// A container app's revision and its replica list are VIEWS on the
	// app as it is running, not stored resources -- see containerapp_logs.go.
	if isContainerAppRevisionView(r, t) {
		return s.handleContainerAppRevisionView(w, t)
	}
	if verb, ok := revisionVerb(r, t); ok {
		return s.revisionVerb(w, t, verb)
	}

	if s.serveInstanceView(w, r, t) || s.listDeletedWorkspaces(w, r, t) {
		return ""
	}

	// A job's executions are stored, and only Nimbus writes them.
	if isJobExecutionPath(t) {
		return s.handleJobExecutions(w, r, t)
	}

	// Azure Monitor alerts are fired by Nimbus and read through an API of
	// their own (monitor_alerts.go).
	if note, ok := s.serveAlerts(w, r, t); ok {
		return note
	}

	if readOnlyPath(t.Kind, r.Method) {
		// 405 is Nimbus's choice of refusal, the one it gives everywhere
		// else a method is not served.
		writeError(w, 405, "MethodNotAllowed",
			"%s is not supported on %s: the path names a list or a read-only view, not one resource.", r.Method, r.URL.Path)
		return "write on a path that only reads"
	}

	if eq(t.Type, typeLock) && t.Kind == "collection" {
		s.listLocks(w, r, t)
		return ""
	}

	switch t.Kind {
	case "subscriptions":
		s.listSubscriptions(w, r)
	case "subscription":
		s.getSubscription(w, t)
	case "locations":
		s.listLocations(w, t)
	case "providers":
		s.listProviders(w)
	case "provider", "providerRegister":
		writeJSON(w, 200, s.providerJSON(t.Namespace))
	case "resourceGroups":
		s.listByFilter(w, func(res *core.Resource) bool {
			return eq(res.Type, "Microsoft.Resources/resourceGroups") && eq(res.ParentID, "/subscriptions/"+t.Subscription)
		})
	case "mgSubscription":
		// A subscription's membership of a management group, which az
		// sends as PUT and DELETE on a path of its own.
		switch r.Method {
		case http.MethodPut:
			s.putManagementGroupSubscription(w, t)
		case http.MethodDelete:
			s.deleteManagementGroupSubscription(w, t)
		case http.MethodGet:
			if !hasString(s.managementGroupMembers(t.ManagementGroup), t.Subscription) {
				writeError(w, 404, "ResourceNotFound",
					"The subscription '%s' is not under management group '%s'.",
					t.Subscription, t.ManagementGroup)
				return ""
			}
			writeJSON(w, 200, mgSubscriptionJSON(t.ManagementGroup, t.Subscription))
		default:
			writeError(w, 405, "MethodNotAllowed",
				"%s is not allowed on a management group's subscriptions.", r.Method)
		}
	case "managementGroups":
		// `az account management-group list` and `az deployment mg
		// create` both read this. Management groups are flat here --
		// real ARM nests them, and nesting would need a parent field
		// nothing in Nimbus consults.
		//
		// A listing, so it is filtered and never refused, as the
		// subscription listing is: Microsoft's permission for it is "List
		// management groups for the authenticated user".
		visible := func(string) bool { return true }
		if p := s.resolvePrincipal(r); s.cfg.EnforceIAM && !p.Unrestricted {
			scopes := s.assignmentScopes(p.ID)
			visible = func(id string) bool {
				for _, scope := range scopes {
					if scopeCovers(scope, id) {
						return true
					}
				}
				return false
			}
		}
		s.listByFilter(w, func(res *core.Resource) bool {
			return eq(res.Type, "Microsoft.Management/managementGroups") && visible(res.ID)
		})
	case "subResources":
		// A subscription-wide resource list. azurerm populates its Key Vault
		// cache from this: it asks for every Microsoft.KeyVault/vaults in the
		// subscription so it can turn a vault URI back into a resource ID.
		want := resourceTypeFilter(r.URL.Query().Get("$filter"))
		subID := "/subscriptions/" + t.Subscription
		s.listByFilter(w, func(res *core.Resource) bool {
			if !strings.HasPrefix(strings.ToLower(res.ID), strings.ToLower(subID)+"/") {
				return false
			}
			if eq(res.Type, "Microsoft.Resources/resourceGroups") {
				return false // groups are not listed as resources
			}
			if eq(res.Type, typeAlert) {
				return false // read through its own API
			}
			if eq(res.Type, typeJobExecution) {
				return false // history, up to a hundred a job
			}
			if res.System {
				return false // a cluster's own pods, which ARM knows nothing of
			}
			return !eq(res.Type, typeRoleAssignment) && (want == "" || eq(res.Type, want))
		})
	case "rgResources":
		if !s.store.Exists(t.ID) {
			writeError(w, 404, "ResourceGroupNotFound", "Resource group '%s' could not be found.", t.ResourceGroup)
			return ""
		}
		// A role assignment stands on the group and is not one of its
		// resources: Microsoft's Resource Graph has them in a table of their
		// own (read 2026-12-23), and azurerm will not delete a group while
		// this list holds anything.
		s.listByFilter(w, func(res *core.Resource) bool { return eq(res.ParentID, t.ID) && !eq(res.Type, typeRoleAssignment) })
	case "rgAction":
		writeJSON(w, 200, map[string]any{})
		return "unimplemented resource group action: " + t.Action
	case "resourceGroup", "resource":
		return s.handleResource(w, r, t)
	case "collection":
		if r.Method == http.MethodPost {
			return s.handleAction(w, r, t)
		}
		s.listCollection(w, t)
	default:
		// Unreachable today, but a new target kind that forgot its case here
		// would otherwise return an empty 200 and be very hard to debug.
		writeError(w, 500, "InternalError", "Nimbus parsed %q as kind %q and has no handler for it", r.URL.Path, t.Kind)
		return "unhandled target kind: " + t.Kind
	}
	return ""
}

// readOnlyPath reports whether method would change something at a kind of
// path that has nothing to change. Each of those handlers answers with its
// list whatever the method, so until 2026-12-18 `DELETE .../virtualNetworks`
// -- a delete whose name was left off -- answered 200 and did nothing.
//
// A POST is an action on a collection path, a provider or a group, and stays.
func readOnlyPath(kind, method string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return false
	}
	switch kind {
	case "resource", "resourceGroup", "mgSubscription":
		return false // these judge the method themselves
	case "collection", "rgAction", "providerRegister":
		return method != http.MethodPost
	}
	return true
}

func (s *Server) handleResource(w http.ResponseWriter, r *http.Request, t target) string {
	switch r.Method {
	case http.MethodGet:
		res, err := s.store.Get(t.ID)
		if err != nil {
			if set, ok := s.networkRuleSetDefault(t); ok {
				writeJSON(w, 200, set)
				return ""
			}
			notFound(w, t)
			return ""
		}
		// A management group's $expand=children lists the subscriptions
		// it holds. Only on the expand, which is what real ARM gates it
		// on: a field that is always there would be flattened by a
		// client into configuration nobody wrote.
		if eq(t.Type, typeManagementGroup) && expandsChildren(r) {
			var body map[string]any
			if json.Unmarshal(res.Body, &body) == nil {
				writeJSON(w, 200, expandManagementGroupChildren(body))
				return ""
			}
		}
		if eq(t.Type, typeStorageAccount) {
			var body map[string]any
			if json.Unmarshal(res.Body, &body) == nil && s.withRestoreStatus(r, body, res.Name) {
				writeJSON(w, 200, body)
				return ""
			}
		}
		writeRaw(w, 200, s.withMessageCounts(res))
	case http.MethodHead:
		if s.store.Exists(t.ID) {
			w.WriteHeader(204)
		} else {
			w.WriteHeader(404)
		}
	case http.MethodPut:
		return s.put(w, r, t, false)
	case http.MethodPatch:
		return s.put(w, r, t, true)
	case http.MethodDelete:
		if h := s.hookFor(t.Type); h.BeforeDelete != nil && s.store.Exists(t.ID) {
			if aerr := h.BeforeDelete(s, t); aerr != nil {
				writeError(w, aerr.Status, aerr.Code, "%s", aerr.Message)
				return ""
			}
		}
		if running := s.runningUnder(t.ID); len(running) > 0 {
			s.deleteRunning(w, t, running)
			return ""
		}
		deleted, ok := s.removeResource(t.ID)
		if !ok {
			w.WriteHeader(204) // ARM: deleting something absent is a no-op
			return "already absent"
		}
		s.forceDeleted(r, t)
		if h := s.hookFor(t.Type); h.DeleteStatus != 0 {
			if h.DeleteReturnsBody && len(deleted) > 0 {
				writeRaw(w, h.DeleteStatus, deleted[len(deleted)-1].Body)
				return ""
			}
			w.WriteHeader(h.DeleteStatus)
			return ""
		}
		s.markDelete(w, t, s.ops.done(t.ID))
		w.WriteHeader(202)
	default:
		writeError(w, 405, "MethodNotAllowed", "%s is not supported on %s", r.Method, t.Type)
	}
	return ""
}

// put creates, replaces (PUT) or merges (PATCH) a resource. Everything
// completes synchronously with provisioningState Succeeded, which the Azure
// SDK's provisioning-state poller accepts on its first check.
func (s *Server) put(w http.ResponseWriter, r *http.Request, t target, patch bool) string {
	body, err := readBody(r)
	if err != nil {
		writeError(w, 400, "InvalidRequestContent", "%v", err)
		return ""
	}

	// A vault's accessPolicies/{add,replace,remove} is an operation on the
	// vault, not a resource of its own; see keyvault_accesspolicy.go.
	if t.Kind == "resource" && eq(t.Type, typeVaultAccessPolicies) && !patch {
		return s.putAccessPolicies(w, t, body)
	}

	// Nothing here is a Managed HSM, and one was stored as though it were:
	// Succeeded, with no hsmUri. Asked before the parent check, which would
	// blame a missing parent for a child of one.
	if lt := strings.ToLower(t.Type) + "/"; strings.HasPrefix(lt, "microsoft.keyvault/managedhsms/") {
		writeError(w, 400, "InvalidRequest", "Nimbus has no Managed HSM: a key in one claims hardware that is not here. "+
			"A key vault (Microsoft.KeyVault/vaults) holds software keys, and Nimbus serves those.")
		return "a Managed HSM is refused"
	}

	// The parent must exist (a VNet needs its resource group, a subnet its VNet).
	// One parent never does: a role assignment at an AKS cluster's
	// {cluster}/namespaces/{ns} -- Microsoft's own documented scope for a
	// namespace-limited Kubernetes role -- names a Kubernetes namespace, not
	// an ARM resource, so only the CLUSTER has to exist. It used to 404
	// with ParentResourceNotFound.
	if t.Kind == "resource" && t.ParentID != "" && !s.store.Exists(t.ParentID) &&
		!s.isClusterNamespaceScope(t) && !s.isFileShareScope(t) && !s.autoCreatesDomainTopic(t) {
		if t.ResourceGroup != "" && !s.store.Exists("/subscriptions/"+t.Subscription+"/resourceGroups/"+t.ResourceGroup) {
			writeError(w, 404, "ResourceGroupNotFound", "Resource group '%s' could not be found.", t.ResourceGroup)
			return ""
		}
		writeError(w, 404, "ParentResourceNotFound", "Can not perform requested operation on nested resource. Parent resource '%s' not found.", t.ParentID)
		return ""
	}

	if aerr := s.refuseWhileDeleting(t); aerr != nil {
		writeError(w, aerr.Status, aerr.Code, "%s", aerr.Message)
		return ""
	}

	var existing map[string]any
	if res, err := s.store.Get(t.ID); err == nil {
		_ = json.Unmarshal(res.Body, &existing)
	}
	if patch {
		if existing == nil && !s.hookFor(t.Type).PatchCreates {
			notFound(w, t)
			return ""
		}
		for _, field := range []string{"id", "name", "type", "location", "properties"} {
			if v, sent := body[field]; sent && v == nil {
				writeError(w, 400, "InvalidRequestContent", "%q is null, and it cannot be removed.", field)
				return ""
			}
		}
		// A site's config/web is part of the site, and afterSiteConfigPut
		// merges what was sent into it. Merged here with what an earlier
		// patch sent, it undid whatever the site had been given since.
		if !eq(t.Type, typeSiteConfig) || !eq(t.Name, "web") {
			base := map[string]any{}
			if existing != nil {
				base = deepCopy(existing)
			}
			// The tags sent are all of them. azurerm removes one from a
			// virtual machine by sending the others (4.81.0, 2026-12-26);
			// merged, it stayed and every plan after wanted it gone.
			// A set with a null in it says itself that it is a merge.
			if tags, sent := body["tags"].(map[string]any); sent && !hasNull(tags) {
				delete(base, "tags")
			}
			body = mergeMaps(base, body)
		}
	}

	// Canonical fields every ARM resource carries.
	//
	// id and name come from the path, but only on create. ARM resolves IDs
	// case-insensitively while always answering with the casing used at
	// creation, and a resource's name is immutable. Taking them from the path
	// on every write would let a client that happens to use different casing
	// rename the resource under Terraform's feet, which then sees the name it
	// holds in state disagree with ours on every read.
	if existing != nil {
		if id, ok := existing["id"].(string); ok && id != "" {
			t.ID = id
		}
		if name, ok := existing["name"].(string); ok && name != "" {
			t.Name = name
		}
	} else {
		// A new resource's provider-type segments take their hook's
		// casing, as real ARM answers them; see canonicalID.
		t.ID = s.canonicalID(t.ID)
		t.ParentID = s.canonicalID(t.ParentID)
	}
	// A RESOURCE GROUP's location is immutable, exactly as in real ARM,
	// and a write that omits it is not a request to remove it.
	//
	// Two bugs lived here, and the entry in docs/ROADMAP.md described
	// neither correctly -- it said a location change was "silently kept",
	// when measurement showed the group really moved:
	//
	//   - changing the location SUCCEEDED, where real ARM refuses;
	//   - a PUT carrying only tags WIPED the location, because a PUT
	//     replaces the body and nothing carried the old value forward.
	//     The store's Location field drives the visualizer, so the group
	//     came out of that write with nowhere to be drawn.
	//
	// Refusing a change costs Terraform nothing: measured with azurerm
	// 4.x, `location` on `azurerm_resource_group` is ForceNew, so the
	// provider plans a replace and never sends a changing PUT. What CAN
	// reach this is `az group create` on an existing group and an ARM
	// template redeploy -- both of which real Azure refuses too.
	if t.Kind == "resourceGroup" && existing != nil {
		was, _ := existing["location"].(string)
		asked, named := body["location"].(string)
		switch {
		case was == "":
			// Nothing to protect or to carry forward.
		case !named || asked == "":
			// Immutable AND absent, so there is only one value it could
			// be. Carrying it forward rather than refusing keeps a
			// tags-only write working, which is an ordinary thing to send.
			body["location"] = was
		case !strings.EqualFold(normalizeLocation(asked), normalizeLocation(was)):
			// Compared NORMALISED, because ARM accepts a display name:
			// re-deploying with "West Europe" against a group stored as
			// "westeurope" asks for no change at all, and a raw string
			// comparison would refuse an idempotent apply.
			//
			// The wording is modelled on what Azure reports and is not
			// verified against it -- Nimbus never calls a real endpoint --
			// so it names both locations, which is the part a reader needs
			// whatever the exact phrasing.
			writeError(w, http.StatusConflict, "InvalidResourceGroupLocation",
				"Invalid resource group location %q. The resource group already exists in location %q, "+
					"and a resource group's location cannot be changed.", asked, was)
			return "resource group location cannot be changed"
		}
	}

	// From here on t carries the canonical identity, so hooks, the store key
	// and the async-operation URL all agree with what reads will report.
	body["id"] = t.ID
	body["name"] = t.Name
	t.Type = s.canonicalType(t.Type)
	body["type"] = t.Type
	if loc, ok := body["location"].(string); ok {
		body["location"] = normalizeLocation(loc)
	}
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
	}
	props["provisioningState"] = "Succeeded"
	body["properties"] = props

	// Any type can carry an identity block, so it is completed here rather
	// than in a per-type hook. Hooks run after this and can still override.
	fillIdentity(s, t, body, existing)

	// Fields Microsoft's own specs say the server owns, for the types nobody
	// wrote a hook for. Runs before the hook so a hook always wins.
	h := s.hookFor(t.Type)
	if !h.SkipSpecDefaults {
		applySpecDefaults(t, body)
	}
	if h.BeforePut != nil {
		if aerr := h.BeforePut(s, t, body, existing); aerr != nil {
			writeError(w, aerr.Status, aerr.Code, "%s", aerr.Message)
			return ""
		}
	}

	// Values a read must not answer with are saved beside the body, in the
	// same write.
	var secrets map[string]string
	if t.Kind == "resource" && hasSecrets(t.Type) {
		secrets = takeSecrets(body, s.secretsOf(t.ID))
	}
	if t.Kind == "resource" && isEventSubscriptionType(t.Type) {
		secrets = takeSubscriptionSecrets(body, s.secretsOf(t.ID))
	}

	// A type that provisions is saved as unfinished from its first write. The
	// state is what a restart finishes from, so a kill between saving the
	// resource and marking it would lose the work while the resource read
	// Succeeded. The hooks still see the body the client is owed.
	running := ""
	if h.Provision != nil && t.Kind == "resource" {
		if running = h.RunningState; running == "" {
			running = stateCreating
		}
	}
	raw, _ := json.Marshal(body)
	if props, ok := body["properties"].(map[string]any); ok && running != "" {
		settled := props["provisioningState"]
		props["provisioningState"] = running
		raw, _ = json.Marshal(body)
		props["provisioningState"] = settled
	}
	loc, _ := body["location"].(string)
	// Three tiers, which the visualizer draws and counts: a local engine
	// really runs it, the shape is modelled (a hook or the spec table), or it
	// is merely accepted and stored.
	backing := h.Backing
	if backing == "" {
		backing = "state"
		if s.isModelled(t.Type) {
			backing = "modelled"
		}
	}
	created := s.store.Put(&core.Resource{
		Cloud: "azure", ID: t.ID, Type: t.Type, Name: t.Name, ParentID: t.ParentID,
		Location: loc, Backing: backing, Body: raw, Secrets: secrets,
	})
	if h.AfterPut != nil {
		h.AfterPut(s, t, body)
	}

	status := 200
	if created && !patch {
		status = 201
		if h.CreateStatus != 0 {
			status = h.CreateStatus
		}
	} else if h.UpdateStatus != 0 {
		status = h.UpdateStatus
	}

	// A type that provisions something real answers now and finishes later.
	if running != "" {
		op := s.provisionLater(h, t, deepCopy(body))

		if res, err := s.store.Get(t.ID); err == nil {
			raw = res.Body
		}
		s.markAsyncOperation(w, t, op)
		writeRaw(w, status, raw)
		return "provisioning " + t.Type
	}
	// Re-read: an AfterPut hook may have enriched the stored body.
	if res, err := s.store.Get(t.ID); err == nil {
		raw = res.Body
	}
	// Only real resources advertise an async operation, matching ARM: a
	// resource group PUT is synchronous there. Adding the header here does NOT
	// speed up azurerm, which ignores it for resource groups — see the note on
	// TestResourceGroupWritesAreSynchronous.
	if t.Kind == "resource" {
		s.markAsync(w, t)
	}
	writeRaw(w, status, raw)
	if t.Kind == "resource" && !s.isModelled(t.Type) {
		return "accepted (state only): " + t.Type
	}
	return ""
}

// provisionLater runs a type's Provision hook in the background and answers
// with the operation that follows it.
func (s *Server) provisionLater(h Hook, t target, body map[string]any) *operation {
	op := s.ops.start(t.ID)
	s.provisions.Add(1)
	if h.NewestOnly {
		// Taken here and not in the goroutine, which may run in any order.
		turn, n := s.takeSiteTurn(t.ID)
		go func() {
			defer s.provisions.Done()
			s.provisionSite(h, t, body, op, turn, n)
		}()
		return op
	}
	go func() {
		defer s.provisions.Done()
		s.provisionNow(h, t, body, op)
	}()
	return op
}

// provisionSite is provisionNow in its turn. One that has been superseded by
// the time its turn comes has nothing to do: the newer runs what it would
// have, and more.
func (s *Server) provisionSite(h Hook, t target, body map[string]any, op *operation, turn *siteTurn, n int) {
	// An older start may have ended between this change's save and its turn,
	// writing Succeeded over the Creating this change saved. Put it back --
	// but only while this turn is still the newest, and in the same step as
	// asking: a stop takes its turn before it settles, so a goroutine the
	// scheduler ran only after a stop had finished would otherwise write
	// Creating over a site that is stopped, with nothing left to settle it.
	// Measured 2026-12-18 under load: Stopped and Creating, no container.
	if res, err := s.store.Get(t.ID); err == nil && !res.Deleting {
		_ = s.store.Update(t.ID, func(body map[string]any) error {
			props, _ := body["properties"].(map[string]any)
			if props == nil || turn.superseded(n) {
				return errNoChange
			}
			switch props["provisioningState"] {
			case stateCreating, stateDeleting:
				return errNoChange
			}
			props["provisioningState"] = stateCreating
			return nil
		})
	}
	turn.run.Lock()
	defer turn.run.Unlock()
	if !turn.begin(n) {
		s.ops.finish(op.ID, nil)
		return
	}
	// What is started is what is saved NOW, at the start of this turn, not
	// what the caller read before it. An async deployment's goroutine reads
	// the site, a stop lands, and only then does the goroutine take its turn
	// -- the newest, so nothing calls it off -- and it started the stopped
	// site from the body it read while it ran: Stopped, Succeeded, and a
	// container. Measured 2026-12-18, once in 120 runs under load; the test
	// for it runs that start by hand.
	if res, err := s.store.Get(t.ID); err == nil {
		var saved map[string]any
		if json.Unmarshal(res.Body, &saved) == nil && saved != nil {
			body = saved
		}
	}
	provide := h.Provision
	h.Provision = func(s *Server, t target, body map[string]any) error {
		err := provide(s, t, body)
		if turn.superseded(n) {
			return errSuperseded
		}
		return err
	}
	s.provisionNow(h, t, body, op)
}

// errSuperseded ends a provision without recording anything on the resource.
var errSuperseded = errors.New("a newer change is being carried out")

// provision is provisionLater for a caller that waits.
func (s *Server) provision(h Hook, t target, body map[string]any, op *operation) {
	if h.NewestOnly {
		turn, n := s.takeSiteTurn(t.ID)
		s.provisionSite(h, t, body, op, turn, n)
		return
	}
	s.provisionNow(h, t, body, op)
}

// provisionNow runs a type's Provision hook and records the outcome on both the
// resource and the operation.
//
// Anything that goes wrong has to land somewhere the user will see it. A
// resource left on "Creating" with no failed operation is the worst outcome:
// Terraform waits, then times out after minutes, with nothing explaining why.
func (s *Server) provisionNow(h Hook, t target, body map[string]any, op *operation) {
	defer func() {
		// A panic in a hook must not take the server down, and must not leave
		// the operation InProgress forever either.
		if r := recover(); r != nil {
			aerr := &armError{Status: 500, Code: "ProvisioningFailed",
				Message: fmt.Sprintf("provisioning %s panicked: %v", t.Type, r)}
			s.failProvision(t, op, aerr)
		}
	}()

	err := h.Provision(s, t, body)
	if errors.Is(err, errSuperseded) {
		s.ops.finish(op.ID, nil)
		return
	}
	if eq(t.Type, typeFunctionApp) && isCodeSite(body) {
		s.settleCodeSite(t, body, err)
		err = nil
	}
	if err != nil {
		s.failProvision(t, op, &armError{
			Status: 500, Code: "ProvisioningFailed", Message: err.Error(),
		})
		return
	}
	if !eq(t.Type, typeFunctionApp) || !isCodeSite(body) {
		s.setProvisioningState(t.ID, "Succeeded")
	}
	s.ops.finish(op.ID, nil)
	s.bus.Publish(core.Event{
		Kind: "resource", Action: "update", Cloud: "azure",
		ResourceID: t.ID, ResourceType: t.Type, Name: t.Name,
		Note: "provisioned",
	})
}

// waitForProvisions waits for every resource's background provisioning to
// finish.
//
// It exists for tests. Provisioning's last act is a save, and Store.Update
// makes the new provisioningState visible BEFORE it writes state.json -- so
// a test that polls for Failed or Succeeded can see it while that write is
// still to come, and then return with the write landing in its deleted temp
// directory. Waiting for the goroutine itself is the only signal that covers
// the write. The AWS side's waitForEKSStarts is the same shape.
func (s *Server) waitForProvisions() { s.provisions.Wait() }

func (s *Server) failProvision(t target, op *operation, aerr *armError) {
	// The state and the reason go in ONE write, which is not tidiness.
	//
	// The reason goes on the RESOURCE as well as on the operation,
	// because a client that reads the resource rather than polling the
	// operation is otherwise told only that it failed. `az deployment
	// ... show` is exactly that client, and real ARM puts
	// properties.error there. Found by a test whose failure message read
	// "the deployment failed: <nil>".
	//
	// Writing them SEPARATELY -- a setProvisioningState followed by an
	// Update adding the error -- left an observable instant in which the
	// resource said `Failed` with no reason at all. A poller is
	// specifically looking for that state, so it is the most likely
	// moment for it to read. Measured on CI's `-race` leg, whose
	// slowdown widened the window: the test reported `Failed with no
	// error recorded` while passing locally every time. One
	// `store.Update` holds the store's lock across read, change and
	// write, so a reader sees the state and the reason together or
	// neither -- the same reason every parent/child mirror goes through
	// Update rather than get-then-put.
	_ = s.store.Update(t.ID, func(body map[string]any) error {
		props, _ := body["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
		}
		if props["provisioningState"] == stateDeleting {
			return errNoChange // the failure is the delete's own doing
		}
		props["provisioningState"] = "Failed"
		props["error"] = map[string]any{"code": aerr.Code, "message": aerr.Message}
		body["properties"] = props
		return nil
	})
	s.ops.finish(op.ID, aerr)
	s.bus.Publish(core.Event{
		Kind: "resource", Action: "update", Cloud: "azure",
		ResourceID: t.ID, ResourceType: t.Type, Name: t.Name,
		Status: aerr.Status, Note: "provisioning failed: " + aerr.Message,
	})
}

// setProvisioningState rewrites just properties.provisioningState on a stored
// resource, leaving everything else as it was.
func (s *Server) setProvisioningState(id, state string) {
	// A resource that was deleted while provisioning simply is not there any
	// more, which is not an error worth reporting to anybody.
	_ = s.store.Update(id, func(body map[string]any) error {
		props, _ := body["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
		}
		if props["provisioningState"] == stateDeleting {
			return errNoChange // a start or an adoption that ended too late
		}
		props["provisioningState"] = state
		body["properties"] = props
		return nil
	})
}

// errNoChange abandons a store.Update without storing anything. It is for
// the case where the body turned out not to be the shape the caller needs,
// which is never worth failing a request over.
var errNoChange = errors.New("nothing to change")

// runDeleteHooks runs AfterDelete for every resource a cascade removed, not
// just the one that was addressed.
//
// store.Delete returns them deepest first, and that order is kept: a child
// cleans up before its parent, so it can still see the parent while doing so.
// Without this, deleting a resource group would silently leave behind whatever
// real engines its contents were running.
func (s *Server) runDeleteHooks(deleted []*core.Resource) {
	for _, res := range deleted {
		h := s.hookFor(res.Type)
		if h.AfterDelete == nil {
			continue
		}
		// Rebuild the target from the stored resource: the path that triggered
		// the delete addressed an ancestor, so t cannot be reused.
		dt, ok := parseTarget(res.ID)
		if !ok {
			dt = target{Kind: "resource", ID: res.ID, Type: res.Type, Name: res.Name, ParentID: res.ParentID}
		}
		var body map[string]any
		_ = json.Unmarshal(res.Body, &body)
		h.AfterDelete(s, dt, body)
	}
}

// handleAction answers POST actions such as listKeys. Unknown actions return
// an empty object and are flagged in the activity feed, so missing features
// are easy to spot while you work.
func (s *Server) handleAction(w http.ResponseWriter, r *http.Request, t target) string {
	body, err := readBody(r)
	if err != nil {
		writeError(w, 400, "InvalidRequestContent", "%v", err)
		return ""
	}
	// validate and what-if are asked about a deployment that does not exist
	// yet -- that is the point of them -- so they come before the existence
	// check every other action needs.
	if s.deploymentAction(w, t, body) {
		return ""
	}
	// A site's config sub-resources are VIEWS on the site, not stored
	// resources, so the existence check below would 404 them -- and
	// azurerm reads the app settings with a POST to /list, because they
	// are secrets like a storage account's keys. Measured: the 404 fails
	// the apply with "reading App Settings ... was not found".
	if out, ok := s.siteConfigAction(t); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if s.sitePublishXML(w, t) {
		return ""
	}
	if s.siteLifecycleAction(w, r, t) {
		return ""
	}
	if out, ok := s.webNameAction(t, body); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if out, ok := s.messagingNameAction(t, body); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if status, out, ok := s.functionKeysAction(t); ok {
		writeJSON(w, status, out)
		return ""
	}
	if t.ID != "" && !s.store.Exists(t.ID) {
		writeError(w, 404, "ResourceNotFound", "The Resource '%s' was not found.", t.ID)
		return ""
	}
	if s.vmPowerAction(w, t) {
		return ""
	}
	if out, ok := s.clusterAction(t, body); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if s.restoreBlobRanges(w, t, body, time.Now()) {
		return ""
	}
	if out, ok := s.storageAccountAction(t, body); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if out, ok := s.registryAction(t); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if out, ok := s.workspaceAction(t); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if s.secretsAction(w, t) {
		return ""
	}
	if out, ok := s.eventSubscriptionAction(t); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if out, ok := s.containerAppAction(t); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if status, out, ok := s.messagingKeysAction(t, body); ok {
		writeJSON(w, status, out)
		return ""
	}
	if status, out, ok := s.eventGridAction(t, body); ok {
		writeJSON(w, status, out)
		return ""
	}
	if out, ok := s.apimAction(t); ok {
		writeJSON(w, 200, out)
		return ""
	}
	if out, ok := s.redisAction(t); ok {
		writeJSON(w, 200, out)
		return ""
	}
	writeJSON(w, 200, map[string]any{})
	return "unimplemented action: " + t.Action
}

// resourceTypeFilter pulls the type out of an OData filter such as
// "resourceType eq 'Microsoft.KeyVault/vaults'". An unrecognised filter means
// no filter: over-reporting is recoverable, inventing a match is not.
func resourceTypeFilter(filter string) string {
	low := strings.ToLower(filter)
	i := strings.Index(low, "resourcetype eq ")
	if i < 0 {
		return ""
	}
	rest := strings.TrimSpace(filter[i+len("resourcetype eq "):])
	if rest == "" || (rest[0] != '\'' && rest[0] != '"') {
		return ""
	}
	quote := rest[0]
	end := strings.IndexByte(rest[1:], quote)
	if end < 0 {
		return ""
	}
	return rest[1 : 1+end]
}

func (s *Server) listCollection(w http.ResponseWriter, t target) {
	if s.serveWebAppStacks(w, t) {
		return
	}
	// The SCOPE ROOT this collection is asked at, which is not always a
	// subscription. Composing "/subscriptions/" + t.Subscription for a
	// management-group or tenant path gives a bare "/subscriptions/" --
	// the empty-scope-built-into-an-id trap that produced a
	// ParentResourceNotFound naming a group with no name.
	scopeRoot := "/subscriptions/" + t.Subscription
	switch {
	case t.Tenant:
		// The tenant's scope prefix is the empty string, so a
		// tenant-wide list is matched by the TYPE path alone below
		// rather than by a prefix.
		scopeRoot = ""
	case t.ManagementGroup != "":
		// Not currently load-bearing, and said so rather than defended:
		// an injection removing this case broke no test, because for the
		// types Nimbus has at that scope the `ParentID` branch below
		// answers the same question. It is kept for two reasons -- the
		// two branches diverge for a NESTED resource at that scope, and
		// composing "/subscriptions/" + "" here is the
		// empty-scope-built-into-an-id trap this project has already
		// paid for once. The TENANT case above IS load-bearing, because
		// the tenant has no prefix at all.
		scopeRoot = "/providers/Microsoft.Management/managementGroups/" + t.ManagementGroup
	}

	s.listByFilter(w, func(res *core.Resource) bool {
		if !eq(res.Type, t.Type) {
			return false
		}
		// A TENANT-scope list. Scoped by what the id does NOT contain,
		// because the tenant has no prefix of its own: a tenant
		// deployment's id is `/providers/Microsoft.Resources/deployments/x`
		// and nothing else sits directly there.
		if t.Tenant {
			id := strings.ToLower(res.ID)
			return !strings.HasPrefix(id, "/subscriptions/") &&
				!strings.HasPrefix(id, "/providers/microsoft.management/")
		}
		if eq(t.ID, scopeRoot) { // scope-wide list, e.g. all VNets
			if !strings.HasPrefix(strings.ToLower(res.ID), strings.ToLower(scopeRoot)+"/") {
				return false
			}
			// A DEPLOYMENT's scope is part of its identity, which is not
			// true of the types this cross-group list exists for. Asking
			// /subscriptions/{s}/providers/Microsoft.Network/virtualNetworks
			// means "every VNet in the subscription, wherever it lives";
			// asking the same of deployments means "the deployments made
			// AT subscription scope", because a group-scope deployment is
			// addressed under its group and `az deployment group list`
			// is the call that finds it. Measured: without this,
			// `az deployment sub list` reported a resource-group
			// deployment as a subscription one.
			if eq(t.Type, typeDeployment) {
				return !strings.Contains(strings.ToLower(res.ID), "/resourcegroups/")
			}
			return true
		}
		return eq(res.ParentID, t.ID)
	})
}

func (s *Server) listByFilter(w http.ResponseWriter, f func(*core.Resource) bool) {
	items := []json.RawMessage{}
	for _, res := range s.store.List(f) {
		items = append(items, s.withMessageCounts(res))
	}
	writeJSON(w, 200, map[string]any{"value": items})
}

func notFound(w http.ResponseWriter, t target) {
	if t.Kind == "resourceGroup" {
		writeError(w, 404, "ResourceGroupNotFound", "Resource group '%s' could not be found.", t.Name)
		return
	}
	writeError(w, 404, "ResourceNotFound", "The Resource '%s/%s' under resource group '%s' was not found.", t.Type, t.Name, t.ResourceGroup)
}

func writeRaw(w http.ResponseWriter, status int, raw []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("x-ms-request-id", newUUID())
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// --- subscriptions, locations, providers ----------------------------------

func (s *Server) ensureSubscription(sub string) {
	id := "/subscriptions/" + sub
	if s.store.Exists(id) {
		return
	}
	body, _ := json.Marshal(subscriptionJSON(sub, s.cfg.TenantID))
	s.store.Put(&core.Resource{Cloud: "azure", ID: id, Type: "Microsoft.Resources/subscriptions", Name: sub, Backing: "state", Body: body})
}

func subscriptionJSON(sub, tenant string) map[string]any {
	return map[string]any{
		"id":             "/subscriptions/" + sub,
		"subscriptionId": sub,
		"tenantId":       tenant,
		"displayName":    "Nimbus Local",
		"state":          "Enabled",
		"subscriptionPolicies": map[string]any{
			"locationPlacementId": "Public_2014-09-01",
			"quotaId":             "PayAsYouGo_2014-09-01",
			"spendingLimit":       "Off",
		},
		"authorizationSource": "RoleBased",
	}
}

// listSubscriptions answers with the subscriptions the caller can see:
// all of them without --enforce-iam or for an unrestricted caller, and
// otherwise those subscriptionVisible allows -- an empty list, never a
// refusal, for a caller with no assignment.
func (s *Server) listSubscriptions(w http.ResponseWriter, req *http.Request) {
	isSub := func(r *core.Resource) bool { return eq(r.Type, "Microsoft.Resources/subscriptions") }
	if !s.cfg.EnforceIAM {
		s.listByFilter(w, isSub)
		return
	}
	p := s.resolvePrincipal(req)
	if p.Unrestricted {
		s.listByFilter(w, isSub)
		return
	}
	scopes := s.assignmentScopes(p.ID)
	s.listByFilter(w, func(r *core.Resource) bool { return isSub(r) && subscriptionVisible(r.ID, scopes) })
}

func (s *Server) getSubscription(w http.ResponseWriter, t target) {
	res, _ := s.store.Get(t.ID)
	writeRaw(w, 200, res.Body)
}

var locations = []string{"eastus", "eastus2", "westus", "westus2", "westus3", "centralus", "southcentralus", "northcentralus", "canadacentral", "brazilsouth", "northeurope", "westeurope", "uksouth", "francecentral", "germanywestcentral", "swedencentral", "eastasia", "southeastasia", "japaneast", "australiaeast", "centralindia", "koreacentral"}

func (s *Server) listLocations(w http.ResponseWriter, t target) {
	out := []any{}
	for _, l := range locations {
		out = append(out, map[string]any{
			"id":          "/subscriptions/" + t.Subscription + "/locations/" + l,
			"name":        l,
			"displayName": l,
			"metadata":    map[string]any{"regionType": "Physical"},
		})
	}
	writeJSON(w, 200, map[string]any{"value": out})
}

// Every namespace reports Registered, so Terraform's automatic provider
// registration finds nothing to do.
var namespaces = []string{
	"Microsoft.Resources", "Microsoft.Network", "Microsoft.Storage", "Microsoft.Compute", "Microsoft.ContainerService",
	"Microsoft.ContainerRegistry", "Microsoft.KeyVault", "Microsoft.Web", "Microsoft.Sql", "Microsoft.DBforPostgreSQL",
	"Microsoft.DBforMySQL", "Microsoft.DocumentDB", "Microsoft.ServiceBus", "Microsoft.EventHub", "Microsoft.EventGrid",
	"Microsoft.Insights", "Microsoft.OperationalInsights", "Microsoft.ManagedIdentity", "Microsoft.Authorization",
	"Microsoft.App", "Microsoft.ContainerInstance", "Microsoft.Cache", "Microsoft.ApiManagement", "Microsoft.Cdn",
	"Microsoft.AppConfiguration", "Microsoft.Monitor", "Microsoft.AlertsManagement", "Microsoft.Security",
	"Microsoft.PolicyInsights", "Microsoft.Maintenance", "Microsoft.Network", "Microsoft.Kubernetes",
	"Microsoft.KubernetesConfiguration", "Microsoft.Advisor", "Microsoft.Automation", "Microsoft.Batch",
	"Microsoft.CognitiveServices", "Microsoft.DataFactory", "Microsoft.Databricks", "Microsoft.Devices",
	"Microsoft.Logic", "Microsoft.MachineLearningServices", "Microsoft.Management", "Microsoft.NotificationHubs",
	"Microsoft.RecoveryServices", "Microsoft.Relay", "Microsoft.Search", "Microsoft.SignalRService",
	"Microsoft.StreamAnalytics", "Microsoft.Synapse", "Microsoft.Dashboard", "Microsoft.DesktopVirtualization",
	"Microsoft.HealthcareApis", "Microsoft.Maps", "Microsoft.Purview", "Microsoft.ServiceFabric",
}

// providerJSON is one namespace's registration, with the resource types
// Nimbus can name an API version for.
//
// `az resource show --ids X` with no --api-version reads this first and
// looks X's type up in resourceTypes (case-insensitively; for a child, the
// top-level type), taking the first version that is not a preview. With
// the list empty it failed "Resource type containerApps not found." for
// every type in every namespace. The spec table is the one place a real
// API version is recorded per type, so it is the first source;
// measuredAPIVersions adds hooked types the table does not cover. A type in
// neither is left out rather than given a version nobody measured, and az
// still says "not found" for it. Names are lower-cased keys, which az
// compares case-insensitively.
//
// Each type also carries LOCATIONS, and a hooked type is named in its
// hook's casing. Both are for `az containerapp env create` and `az
// containerapp create`, which check the location against this listing
// before sending anything (containerapp/_utils.py `_ensure_location_allowed`,
// az 2.90.0, read 2026-12-11): the type is found with Python's ==, EXACTLY
// and case-sensitively ("managedEnvironments", "containerApps",
// "workspaces"), and each listed location is lower-cased with spaces and
// parentheses removed before comparing. With no locations both commands
// failed ("List of eligible locations: ."), and with locations but the
// lower-case `managedenvironments` they would have failed the same way.
// The locations are the subscription's own list -- what `az account
// list-locations` shows -- so there is one list of regions; real ARM gives
// display names ("East US"), which az normalises to the same thing.
// Nimbus itself still accepts any location on a PUT, so ARM and Terraform
// are unchanged and only az's client-side check sees the list. Spec-only
// types have no cased source and stay lower-case; az resource show matches
// case-insensitively, so it is unaffected.
func (s *Server) providerJSON(ns string) map[string]any {
	types := []any{}
	prefix := strings.ToLower(ns) + "/"
	versions := map[string]string{}
	for typ, info := range specTypes {
		if strings.HasPrefix(typ, prefix) {
			versions[typ] = info.APIVersion
		}
	}
	for typ, v := range measuredAPIVersions {
		if _, inTable := versions[typ]; strings.HasPrefix(typ, prefix) && !inTable {
			versions[typ] = v
		}
	}
	names := make([]string, 0, len(versions))
	for typ := range versions {
		names = append(names, typ)
	}
	sort.Strings(names)
	locs := make([]any, 0, len(locations))
	for _, l := range locations {
		locs = append(locs, l)
	}
	for _, typ := range names {
		name := strings.TrimPrefix(typ, prefix)
		if cased, ok := s.hookTypes[typ]; ok {
			name = cased[strings.Index(cased, "/")+1:]
		}
		types = append(types, map[string]any{
			"resourceType": name,
			"apiVersions":  []any{versions[typ]},
			"locations":    locs,
		})
	}
	return map[string]any{
		"id":                "/providers/" + ns,
		"namespace":         ns,
		"registrationState": "Registered",
		"resourceTypes":     types,
	}
}

// measuredAPIVersions is the api-version az 2.90.0 itself sends for the
// hooked top-level types the spec table does not cover, captured with
// --debug from each type's own commands: on 2026-12-05 `az network vnet`,
// `az storage account`, `az keyvault` and `az aks show`; on 2026-12-06 `az
// identity`, `az acr show`, `az eventgrid topic`, `az monitor
// log-analytics workspace`, `az network traffic-manager profile`, `az
// apim`, `az role assignment` and `az deployment group`; on 2026-12-12 `az
// containerapp job start`. Nimbus ignores the
// version a request carries, so the value matters only to the client: az
// resolves it here, then sends it back. A preview is listed as measured;
// az's resolver takes it when a type has no stable version.
//
// Management groups are the one hooked top-level type left out: az
// refuses their tenant-scope id client-side (azure.mgmt.core.tools requires
// /subscriptions/), so no listed version would ever be read.
var measuredAPIVersions = map[string]string{
	"microsoft.app/jobs":                               "2025-07-01",
	"microsoft.network/virtualnetworks":                "2025-07-01",
	"microsoft.storage/storageaccounts":                "2025-08-01",
	"microsoft.keyvault/vaults":                        "2026-02-01",
	"microsoft.containerservice/managedclusters":       "2026-05-01",
	"microsoft.managedidentity/userassignedidentities": "2025-05-31-preview",
	"microsoft.containerregistry/registries":           "2026-03-01-preview",
	"microsoft.eventgrid/topics":                       "2021-10-15-preview",
	"microsoft.operationalinsights/workspaces":         "2025-02-01",
	"microsoft.network/trafficmanagerprofiles":         "2024-04-01-preview",
	"microsoft.apimanagement/service":                  "2022-08-01",
	"microsoft.authorization/roleassignments":          "2022-04-01",
	"microsoft.resources/deployments":                  "2025-04-01",
}

func (s *Server) listProviders(w http.ResponseWriter) {
	out := []any{}
	seen := map[string]bool{}
	for _, ns := range namespaces {
		if seen[strings.ToLower(ns)] {
			continue
		}
		seen[strings.ToLower(ns)] = true
		out = append(out, s.providerJSON(ns))
	}
	writeJSON(w, 200, map[string]any{"value": out})
}

// --- small JSON helpers ----------------------------------------------------

func hasNull(m map[string]any) bool {
	for _, v := range m {
		if v == nil {
			return true
		}
	}
	return false
}

func deepCopy(m map[string]any) map[string]any {
	raw, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// mergeMaps applies a PATCH body as JSON Merge Patch does (RFC 7396): nested
// objects merge, a null removes the field, everything else replaces. Azure's
// REST API guidelines ask for exactly that: "A field with a value of null
// instructs the service to delete the field."
func mergeMaps(dst, src map[string]any) map[string]any {
	for k, v := range src {
		if v == nil {
			delete(dst, k)
			continue
		}
		if sv, ok := v.(map[string]any); ok {
			dv, _ := dst[k].(map[string]any)
			if dv == nil {
				dv = map[string]any{}
			}
			v = mergeMaps(dv, sv)
		}
		dst[k] = v
	}
	return dst
}
