package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/azure/abac"
	"github.com/Asere231/nimbus/internal/azure/keyvault"
	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
)

// Azure RBAC, evaluated.
//
// `internal/authz` holds the decision and the order rules settle in, and
// knows no cloud's policy language. This file is the Azure half: role
// assignments and role definitions compiled into `authz.Rule`s.
//
// Three things make Azure cheaper than AWS was, and one makes it dearer.
//
//   - **The action name is DERIVABLE.** `parseTarget` already yields the
//     resource's full type, and an ARM action is exactly
//     `{type}/{read|write|delete}`, or `{type}/{verb}/action` for a POST.
//     S3 needed a hand-written table because AWS's own names are
//     inconsistent; ARM's are not, so there is no table here to drift.
//   - **Scope inheritance is ID-prefix matching**, the same shape the store
//     already uses to cascade a delete. An assignment at a resource group
//     governs everything beneath it, which is the part of RBAC a learner
//     most needs to see work.
//   - **A wildcard spans segments.** `Microsoft.Storage/*/read` really does
//     match `Microsoft.Storage/storageAccounts/blobServices/containers/read`
//     in Azure, so `authz.Glob` needs no segment awareness -- unlike a TLS
//     wildcard, which matches exactly one label (Milestone 2 learned that
//     the hard way).
//
// The dearer part: **`notActions` are SUBTRACTED, not denied.** An action
// excluded by one assignment's notActions is still allowed if another
// assignment grants it -- which is not what an explicit Deny does. So a
// whole assignment compiles to ONE rule answering "does this assignment
// grant this action", rather than to an Allow per pattern plus a Deny per
// exclusion. That keeps the semantics right and, usefully, needed nothing
// from the core: `authz.Rule` was general enough as written.

// assignmentRule is one role assignment, ready to evaluate.
type assignmentRule struct {
	source     string
	scope      string
	actions    []string
	notActions []string
	// Azure's OTHER action axis, and the one people are surprised by.
	// `actions` govern the RESOURCE -- creating a vault, reading its
	// properties -- and `dataActions` govern what is INSIDE it. They do
	// not mix: Owner and Contributor hold Actions ["*"] and no data
	// actions at all, so a Contributor can delete a key vault and
	// cannot read a secret out of it.
	dataActions    []string
	notDataActions []string
	unsupported    error
	// condition narrows what the role grants, and conditionErr is why one
	// that cannot be read narrows it to nothing. facts is the request it is
	// about; see withFacts.
	condition    *abac.Condition
	conditionErr error
	facts        abac.Facts
	// reaches are the extra scopes this assignment covers because its
	// own scope is a MANAGEMENT GROUP holding them: one entry per member
	// subscription, so everything under one is covered too. Empty for
	// every other scope, which is the usual case.
	//
	// They are filled from the store on each request, beside the
	// assignment itself, so a subscription that joined or left a group
	// seconds ago decides now -- the same reason rulesFor does not cache.
	reaches []string
}

// covers answers whether this assignment's scope reaches a resource,
// through its own scope or through the membership of the management group
// it is made at.
func (a *assignmentRule) covers(resource string) bool {
	if scopeCovers(a.scope, resource) {
		return true
	}
	for _, scope := range a.reaches {
		if scopeCovers(scope, resource) {
			return true
		}
	}
	return false
}

func (a *assignmentRule) Effect() authz.Effect { return authz.Allow }
func (a *assignmentRule) Source() string       { return a.source }

func (a *assignmentRule) Applies(req authz.Request) (bool, error) {
	// Scope first, so an assignment elsewhere in the tree says nothing
	// about this request -- including when the role behind it is one
	// Nimbus cannot read.
	if !a.covers(req.Resource) {
		return false, nil
	}
	if a.unsupported != nil {
		return false, a.unsupported
	}
	// Which axis, from the request rather than from the action's shape:
	// a data action is spelled like any other and only the caller knows
	// which plane it arrived on. Carried in Context, so `internal/authz`
	// needed no change for this either.
	grants := false
	if req.Context[PlaneKey] == DataPlane {
		grants = grantsAction(a.dataActions, a.notDataActions, req.Action)
	} else {
		grants = grantsAction(a.actions, a.notActions, req.Action)
	}
	if grants {
		return a.conditionMet(req.Action)
	}
	return false, nil
}

// PlaneKey and DataPlane mark a request as a data-plane one, which
// decides whether an assignment's actions or its dataActions apply.
const (
	PlaneKey  = "azure:plane"
	DataPlane = "data"
)

// grantsAction is Azure's own rule: an action is granted when some pattern
// in actions matches it and no pattern in notActions does. The patterns
// were lower-cased at compile time, because RBAC matching ignores case.
func grantsAction(actions, notActions []string, action string) bool {
	action = strings.ToLower(action)
	matched := false
	for _, p := range actions {
		if authz.Glob(p, action) {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	for _, p := range notActions {
		if authz.Glob(p, action) {
			return false
		}
	}
	return true
}

// scopeCovers reports whether a scope governs a resource ID.
//
// Segment-aligned, and NOT a plain prefix: a resource group called `rg-two`
// starts with `rg`, so `strings.HasPrefix` alone would silently widen every
// assignment made at `.../resourceGroups/rg` to cover it. Case-insensitive,
// because ARM resolves IDs that way and answers with whatever casing was
// used at creation -- so an assignment and a resource can legitimately
// disagree about it.
func scopeCovers(scope, resource string) bool {
	scope = shareScope(strings.TrimSuffix(strings.ToLower(scope), "/"))
	resource = shareScope(strings.TrimSuffix(strings.ToLower(resource), "/"))
	if scope == "" {
		// "/" is the root scope: the whole tenant.
		return true
	}
	if resource == scope {
		return true
	}
	return strings.HasPrefix(resource, scope+"/")
}

// --- the action an ARM request needs --------------------------------------

// readNameChecks are the name-availability POSTs Microsoft names `/read`
// rather than `/action`, so a Reader may ask. The providers disagree --
// PostgreSQL's is `/action` -- so it is a table, from Microsoft's permissions
// reference (azure-docs commit 56b41e87, read 2026-12-12).
var readNameChecks = map[string]bool{
	"microsoft.keyvault/checknameavailability":          true,
	"microsoft.storage/checknameavailability":           true,
	"microsoft.web/checknameavailability":               true,
	"microsoft.containerregistry/checknameavailability": true,
	"microsoft.apimanagement/checknameavailability":     true,
}

// armAction names the permission a request needs, and the scope it acts on.
//
// The scope is what an assignment is compared against: a resource's own ID,
// or for a collection the scope it sits in -- listing the VNets in a
// resource group is an action on that resource group.
//
// An empty action means "nothing here knows what this request needs", and
// the caller refuses rather than guessing: a gap that fails open is a
// permission nobody granted.
func armAction(t target, method string) (action, scope string) {
	verb := ""
	switch method {
	case http.MethodGet, http.MethodHead:
		verb = "read"
	case http.MethodPut, http.MethodPatch:
		verb = "write"
	case http.MethodDelete:
		verb = "delete"
	case http.MethodPost:
		verb = "action"
	default:
		return "", ""
	}

	switch t.Kind {
	case "resource", "collection":
		// The actions the Container Apps jobs page lists for these
		// (learn.microsoft.com/azure/container-apps/jobs, read
		// 2026-12-12) are not what their paths spell: reading one
		// execution is `execution`, and stopping one `stop/execution`,
		// by either path there is for it.
		switch {
		case eq(t.Type, typeJobExecution) && t.Kind == "resource" && verb == "read":
			return typeJob + "/execution/read", t.ID
		case eq(t.Type, typeJob+"/stop") && t.Kind == "resource" && verb == "action",
			eq(t.Type, typeJobExecution+"/stop") && verb == "action":
			return typeJob + "/stop/execution/action", t.ID
		}
		if method == http.MethodPost {
			// parseTarget puts a POST's verb on the end of Type, so the
			// action name is that plus "/action" -- exactly how Azure
			// spells it, but for the name checks in the table above.
			if readNameChecks[strings.ToLower(t.Type)] {
				return t.Type + "/read", t.ID
			}
			return t.Type + "/action", t.ID
		}
		return t.Type + "/" + verb, t.ID

	case "resourceGroup":
		// Not a provider type, and its real action name has
		// `subscriptions/` in the middle: Azure writes
		// Microsoft.Resources/subscriptions/resourceGroups/write.
		return "Microsoft.Resources/subscriptions/resourceGroups/" + verb, t.ID
	case "resourceGroups":
		return "Microsoft.Resources/subscriptions/resourceGroups/read",
			"/subscriptions/" + t.Subscription
	case "rgAction":
		return "Microsoft.Resources/subscriptions/resourceGroups/" + t.Action + "/action", t.ID
	case "rgResources":
		return "Microsoft.Resources/subscriptions/resourceGroups/resources/read", t.ID
	case "subscription":
		return "Microsoft.Resources/subscriptions/read", t.ID
	case "mgSubscription":
		// A subscription's membership of a management group. The three
		// action strings are verbatim from Microsoft's RBAC reference
		// (learn.microsoft.com/en-us/azure/role-based-access-control/
		// permissions/management-and-governance, Microsoft.Management
		// table, read 2026-12-10):
		//
		//	.../subscriptions/read   "Lists subscription under the given management group."
		//	.../subscriptions/write  "Associates existing subscription with the management group."
		//	.../subscriptions/delete "De-associates subscription from the management group."
		//
		// The SCOPE is where this diverges, deliberately and in one
		// direction. Neither page gives a scope for these strings on
		// their own; the management-groups guide (azure/governance/
		// management-groups/manage, read the same day) says a MOVE
		// needs permission "at each of the following layers" and puts
		// `Microsoft.management/managementgroups/subscriptions/write`
		// at the child subscription, with
		// `.../managementgroups/write` at BOTH the target and the
		// current parent group. Three scopes for one call, where this
		// function returns one -- so Nimbus checks the subscription,
		// which is the layer that page assigns to this exact string,
		// and does NOT also require write on either group.
		//
		// That errs toward allowing, so something permitted here could
		// be refused by real Azure. It is stated rather than hidden,
		// and it is narrow: the layers are only separable for a
		// principal holding rights on the subscription and not on the
		// group, and the guide adds that "if the target or the
		// existing parent management group is the root management
		// group, the permission requirements don't apply".
		switch method {
		case http.MethodPut:
			return "Microsoft.Management/managementGroups/subscriptions/write",
				"/subscriptions/" + t.Subscription
		case http.MethodDelete:
			return "Microsoft.Management/managementGroups/subscriptions/delete",
				"/subscriptions/" + t.Subscription
		case http.MethodGet, http.MethodHead:
			// A read of the membership is a read OF THE GROUP, which is
			// what the reference's own description says it lists.
			return "Microsoft.Management/managementGroups/subscriptions/read",
				mgID(t.ManagementGroup)
		}
		return "", ""
	case "subscriptions":
		return "Microsoft.Resources/subscriptions/read", "/"
	case "subResources":
		return "Microsoft.Resources/subscriptions/resources/read", t.ID
	case "locations":
		return "Microsoft.Resources/subscriptions/locations/read",
			"/subscriptions/" + t.Subscription
	case "providers", "provider":
		return "Microsoft.Resources/providers/read", "/subscriptions/" + t.Subscription
	case "providerRegister":
		// Microsoft names one per provider: Microsoft.App/register/action.
		return t.Namespace + "/" + strings.ToLower(t.Action) + "/action",
			"/subscriptions/" + t.Subscription
	}
	return "", ""
}

// --- compiling a principal's assignments ----------------------------------

// rulesFor gathers every role assignment naming a principal and compiles
// each into a rule.
//
// Assignments are read from the store on every request, which is cheap --
// it is in memory -- and means an assignment made seconds ago takes effect
// at once. Compiling is a handful of string lists; there is no policy
// document to re-parse the way AWS's IAM has, so unlike `policyCache` this
// needs no caching.
func (s *Server) rulesFor(principal string) []authz.Rule {
	var rules []authz.Rule
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeRoleAssignment)
	}) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) != nil {
			continue
		}
		props, _ := body["properties"].(map[string]any)
		if props == nil || !eq(str(props["principalId"]), principal) {
			continue
		}
		rule := compileAssignment(res.Name, props)
		if ar, ok := rule.(*assignmentRule); ok {
			ar.reaches = s.subscriptionsUnder(ar.scope)
		}
		rules = append(rules, rule)
	}
	return rules
}

// assignmentScopes are the scopes of every assignment a principal holds,
// whatever its role.
func (s *Server) assignmentScopes(principal string) []string {
	var scopes []string
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeRoleAssignment)
	}) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) != nil {
			continue
		}
		props, _ := body["properties"].(map[string]any)
		if props != nil && eq(str(props["principalId"]), principal) {
			scope := str(props["scope"])
			scopes = append(scopes, scope)
			// An assignment at a management group also stands at every
			// subscription the group holds, so the subscription is
			// visible and readable through it. Nothing for any other
			// scope.
			scopes = append(scopes, s.subscriptionsUnder(scope)...)
		}
	}
	return scopes
}

// subscriptionVisible says whether `GET /subscriptions` lists a
// subscription for a principal: it holds an assignment AT the
// subscription, ABOVE it (`/`), or BELOW it (a resource group, a
// resource). Which role does not matter -- a role on one cluster is a
// reason to work in that subscription, and reading the subscription
// itself is still decided by Microsoft.Resources/subscriptions/read. A
// principal with no assignment sees none. This is Nimbus's rule: real
// ARM lists "the subscriptions a caller can see", and the below-the-
// subscription case has not been measured against it.
func subscriptionVisible(subscriptionID string, scopes []string) bool {
	for _, scope := range scopes {
		if scopeCovers(scope, subscriptionID) || scopeCovers(subscriptionID, scope) {
			return true
		}
	}
	return false
}

// compileAssignment turns one assignment into a rule. A role definition
// Nimbus does not know compiles to a rule that REFUSES and names it --
// never one that grants nothing, which is indistinguishable from a role
// that simply does not cover the action. The same decision as an unknown
// AWS managed policy.
func compileAssignment(name string, props map[string]any) authz.Rule {
	scope := str(props["scope"])
	defID := str(props["roleDefinitionId"])
	guid := defID
	if i := strings.LastIndex(defID, "/"); i >= 0 {
		guid = defID[i+1:]
	}

	rule := &assignmentRule{scope: scope}

	role := roleByGUID(guid)
	if role == nil {
		rule.source = fmt.Sprintf("role assignment %s at %s", name, scope)
		rule.unsupported = fmt.Errorf(
			"Nimbus does not know the role definition %s, so it cannot tell what that "+
				"assignment grants; it serves Azure's built-in roles only", guid)
		return rule
	}

	rule.source = fmt.Sprintf("role assignment %s (%s) at %s", name, role.Name, scope)
	if text := strings.TrimSpace(str(props["condition"])); text != "" {
		rule.condition, rule.conditionErr = abac.Parse(text)
	}
	rule.actions = lowerAll(role.Actions)
	rule.notActions = lowerAll(notActionsFor(role.GUID))
	rule.dataActions = lowerAll(role.DataActions)
	rule.notDataActions = lowerAll(notDataActionsFor(role.GUID))
	return rule
}

func lowerAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}

// --- the enforcement point ------------------------------------------------

// authorize decides whether an ARM request may proceed, returning nil when
// it may and the refusal when it may not, plus the note for the activity
// feed. A denial nobody can see is worse than no enforcement, because then
// an apply simply fails.
//
// Only ARM paths are judged. The identity endpoints -- the token, the
// metadata document, OpenID discovery, instance discovery -- are the
// bootstrap: a client has no principal until it has a token, so refusing
// those would make the flag unusable. An operation poll is likewise not a
// resource action; the write that started it was already authorized.
func (s *Server) authorize(r *http.Request) (*armError, string) {
	t, ok := parseTarget(r.URL.Path)
	if !ok {
		return nil, ""
	}

	// Listing subscriptions is never refused: it answers with the ones
	// the caller can see, which listSubscriptions decides. Judging it as
	// a read at scope `/` let only a root-scope assignment through, so a
	// principal holding Reader at its subscription could not `az login`.
	if (t.Kind == "subscriptions" || t.Kind == "managementGroups") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		return nil, ""
	}

	// Nor is asking how an operation is going. The URL holds a random id
	// that only an allowed request is answered with, and Nimbus puts every
	// one at the subscription: judged there, a caller whose role is on one
	// resource group could start a deployment and not follow it. Measured
	// with az 2.90.0 on 2026-12-12, `az deployment group create` made the
	// network and then exited on "Microsoft.Resources/operations/read".
	// That name is Nimbus's own; Azure has one per resource type.
	if isOperationPath(r.URL.Path) && r.Method == http.MethodGet {
		return nil, ""
	}

	p := s.resolvePrincipal(r)

	// Reading ONE subscription follows the same rule as listing them.
	// This exemption named only the plural until 2026-12-10, so a
	// principal whose assignment is BELOW the subscription was refused
	// the very subscription the listing had just shown it -- measured
	// with az 2.90.0, `az rest` listed it and was then Forbidden reading
	// it. What settles the direction is that the LISTING already returns
	// the whole subscription object, so refusing the read protects
	// nothing and only makes two calls disagree about one subscription.
	//
	// Visibility is a READ rule, so only GET and HEAD take this path; a
	// write still goes through the action. And a caller with no
	// assignment anywhere is not visible to it, so an empty listing and
	// a refused read still agree.
	if t.Kind == "subscription" && (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		!p.Unrestricted && subscriptionVisible(t.ID, s.assignmentScopes(p.ID)) {
		return nil, ""
	}

	// An unrestricted principal is allowed before the request is even
	// classified. Whether an action is mapped is a question about POLICY,
	// and this identity has none -- the lesson AWS's root paid for.
	if p.Unrestricted {
		return nil, ""
	}

	action, scope := armAction(t, r.Method)
	if action == "" {
		return authorizationFailed(p, r.Method+" "+r.URL.Path, scope,
				fmt.Sprintf("Nimbus cannot yet work out which permission %s %s needs, "+
					"so with --enforce-iam it is refused rather than allowed", r.Method, r.URL.Path)),
			"denied: unmapped ARM request " + r.Method + " " + r.URL.Path
	}

	d := authz.Evaluate(authz.Request{
		Principal: p,
		Action:    action,
		Resource:  scope,
	}, withFacts(s.rulesFor(p.ID), s.armFacts(r, t)))
	if d.Allowed {
		return nil, ""
	}
	return authorizationFailed(p, action, scope, d.Reason),
		"denied: " + action + " for " + p.ID + " -- " + d.Reason
}

// authorizationFailed is the refusal, in the shape real Azure sends it.
//
// `AuthorizationFailed` with a 403, and a message naming the principal,
// the action and the scope -- which is what Azure's own message does, and
// what makes a failed apply legible without a debug log.
func authorizationFailed(p authz.Principal, action, scope, reason string) *armError {
	return &armError{
		Status: http.StatusForbidden,
		Code:   "AuthorizationFailed",
		Message: fmt.Sprintf(
			"The client '%s' with object id '%s' does not have authorization to perform action '%s' "+
				"over scope '%s' or the scope is invalid. %s",
			p.Name, p.ID, action, scope, reason),
	}
}

// --- explaining ------------------------------------------------------------

// ExplainAccess answers what a principal may do to one resource.
//
// The actions are DERIVED from the resource's own type, which is the same
// property that makes the enforcement point need no table: an ARM type
// plus read/write/delete is exactly what the permissions are called. So
// this cannot drift from what is enforced, because both compute the name
// the same way.
func (s *Server) ExplainAccess(principal, resourceID, resourceType string) authz.Report {
	p := s.principalFor(principal)
	report := authz.Report{
		Principal: p.ID, Kind: p.Kind, Unrestricted: p.Unrestricted,
		Enforcing: s.cfg.EnforceIAM, Resource: resourceID,
	}
	if resourceType == "" {
		return report
	}
	actions := []string{
		resourceType + "/read",
		resourceType + "/write",
		resourceType + "/delete",
	}
	rules := s.rulesFor(p.ID)
	for _, action := range actions {
		report.Checks = append(report.Checks, s.explainOnPlane(p, resourceID, action, rules))
	}

	// A key vault's DATA actions, which are the interesting ones and
	// are invisible from its control-plane permissions: a Contributor
	// passes all three checks above and can read nothing inside. This
	// is the Milestone 14 lesson about a bucket's contents, one cloud
	// over -- a container's own permissions are not what people want to
	// know about it.
	if eq(resourceType, typeKeyVault) {
		for _, action := range keyvault.DataActions() {
			report.Checks = append(report.Checks,
				s.explainOnPlane(p, resourceID, action, rules))
		}
	}
	// A storage account's contents are the same surprise.
	if eq(resourceType, typeStorageAccount) {
		for _, action := range storage.DataActions() {
			report.Checks = append(report.Checks, s.explainOnPlane(p, resourceID, action, rules))
		}
	}
	return report
}

// ExplainOne answers a single question, which is what `nimbus can` asks.
func (s *Server) ExplainOne(principal, action, resource string) authz.Check {
	p := s.principalFor(principal)
	return s.explainOnPlane(p, resource, action, s.rulesFor(p.ID))
}

// explainOnPlane evaluates one action on whichever axis it belongs to.
//
// Getting this wrong would be worse than not answering: asked whether a
// Contributor may read a secret, a control-plane evaluation says YES,
// because Contributor holds `Actions: ["*"]`. That is precisely the
// confusion dataActions exist to remove, so the explainer would be
// teaching the thing the enforcement just stopped.
func (s *Server) explainOnPlane(p authz.Principal, resource, action string, rules []authz.Rule) authz.Check {
	req := authz.Request{Principal: p, Action: action, Resource: resource}
	if isDataAction(action) {
		req.Context = map[string]string{PlaneKey: DataPlane}
	}
	d := authz.Evaluate(req, withFacts(rules, s.partialFacts(action, resource)))
	// The refusal's wording is about a request; this is a question.
	if _, on, asked := strings.Cut(d.Reason, dependsOnRequest); asked && d.Unevaluated {
		d.Reason = dependsOnRequest + on
	}
	return authz.Check{
		Action: action, Allowed: d.Allowed, Rule: d.Source,
		Reason: d.Reason, Unevaluated: d.Unevaluated,
	}
}

// isDataAction asks the data plane itself, rather than guessing from the
// action's shape: `Microsoft.KeyVault/vaults/secrets/delete` is a data
// action and `Microsoft.KeyVault/vaults/delete` is not, and no pattern
// separates those two.
func isDataAction(action string) bool {
	for _, a := range keyvault.DataActions() {
		if eq(a, action) {
			return true
		}
	}
	for _, a := range messagingDataActions {
		if eq(a, action) {
			return true
		}
	}
	return storage.IsDataAction(action)
}

// principalFor resolves a named principal, or the default identity when
// no name is given -- so the inspector has something to show before
// anyone has chosen a principal to ask about.
func (s *Server) principalFor(principal string) authz.Principal {
	if principal == "" {
		principal = s.cfg.Principal
	}
	if principal == "" || eq(principal, DefaultObjectID) ||
		eq(principal, principalFromClientID(s.cfg.ClientID)) {
		return authz.Principal{
			ID: DefaultObjectID, Name: "the default identity",
			Kind: "servicePrincipal", Unrestricted: true,
		}
	}
	return authz.Principal{ID: principal, Name: principal, Kind: "servicePrincipal"}
}
