package gcp

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
)

// GCP IAM, evaluated.
//
// The third policy language on `internal/authz`, and the one that settles
// whether that core was really cloud-neutral: it has needed no change for
// any of them.
//
// GCP's model is the simplest of the three on paper -- a policy is a list
// of bindings, each a role and the members holding it, and a role is a set
// of permissions. What it shares with Azure, and does NOT share with AWS,
// is that a binding is a pure GRANT: there is no Deny, and no statement
// ordering to resolve. So, as with an Azure role assignment, a binding
// compiles to ONE rule answering "does this grant this permission", and
// the engine's deny-wins ordering simply never fires.
//
// Two things about scope:
//
//   - A binding in the PROJECT policy grants everywhere, because every
//     resource here belongs to the one project. That makes project-level
//     inheritance trivial where Azure's needed segment-aligned prefix
//     matching.
//   - A binding on a RESOURCE's own policy (a bucket, a topic, a Cloud Run
//     service) grants on that resource only.
//
// `roles/editor` is the one role that needs an exclusion rather than a
// plain allow-list, exactly as Azure's Contributor did -- which is why
// bindingRule carries `excluded` and is shaped like Azure's
// assignmentRule. Two clouds arriving at the same shape independently is
// the strongest evidence the interface is the right one.

// bindingRule is one binding -- a role held by a member -- ready to
// evaluate.
type bindingRule struct {
	scope       []string // the permissions this resource's policy can speak of; see policyScope
	source      string
	resource    string // "" means the whole project
	permissions []string
	excluded    []string
	unsupported error
	condition   string // the CEL expression of a conditional binding
}

func (b *bindingRule) Effect() authz.Effect { return authz.Allow }
func (b *bindingRule) Source() string       { return b.source }

func (b *bindingRule) Applies(req authz.Request) (bool, error) {
	// Scope first, so a binding on another resource says nothing about
	// this request -- including when its role is one Nimbus cannot read.
	if !coversResource(b.resource, req.Resource) || !withinScope(b.scope, req.Action) {
		return false, nil
	}
	if b.unsupported != nil {
		return false, b.unsupported
	}
	grants := grantsPermission(b.permissions, b.excluded, req.Action)
	if grants && b.condition != "" {
		if err := meets(b.condition, req, time.Now()); err != nil {
			return false, err
		}
	}
	return grants, nil
}

func grantsPermission(permissions, excluded []string, permission string) bool {
	permission = strings.ToLower(permission)
	matched := false
	for _, p := range permissions {
		if authz.Glob(p, permission) {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	for _, p := range excluded {
		if authz.Glob(p, permission) {
			return false
		}
	}
	return true
}

func eqFold(a, b string) bool { return strings.EqualFold(a, b) }

// --- compiling a principal's bindings -------------------------------------

// rulesFor gathers every binding naming a member and compiles each.
//
// The project policy is read from the store on each request, which is
// cheap and means a binding set seconds ago takes effect at once -- the
// same reasoning as Azure's assignments, and unlike AWS's IAM documents
// there is no JSON policy to re-parse, so no cache is needed.
func (s *Server) rulesFor(member string) []authz.Rule {
	var rules []authz.Rule
	policy := s.readPolicy(s.projectPolicyPlace())
	bindings, _ := policy["bindings"].([]any)
	for i, raw := range bindings {
		b, _ := raw.(map[string]any)
		if b == nil {
			continue
		}
		if !s.bindingNames(b, member, false) {
			continue
		}
		rules = append(rules, compileBinding(
			fmt.Sprintf("project IAM binding #%d (%s)", i+1, str(b["role"])),
			str(b["role"]), "", b["condition"]))
	}
	// And every binding attached to a resource of its own. The two sets
	// are simply concatenated: a resource binding is another binding,
	// which is GCP's whole model and why this cloud needed no
	// combination rule of its own.
	return append(rules, s.resourceRulesFor(member)...)
}

// compileBinding turns one binding into a rule. A role Nimbus does not
// bundle REFUSES and names itself -- never grants nothing, which is
// indistinguishable from a role that does not cover the permission.
//
// A condition is kept on the rule and evaluated for each request: it was
// stored, read back and ignored until 2026-12-19, and a binding that had
// expired a year earlier still granted.
func compileBinding(source, role, resource string, condition any) *bindingRule {
	rule := &bindingRule{source: source, resource: resource}
	if c, ok := condition.(map[string]any); ok && len(c) > 0 {
		if rule.condition = str(c["expression"]); rule.condition == "" {
			rule.condition = "(no expression)"
		}
	}

	def, ok := gcpRoles[role]
	if !ok {
		rule.unsupported = fmt.Errorf(
			"Nimbus does not bundle the role %s, so it cannot tell what that binding grants; "+
				"bundled roles: %s", role, strings.Join(bundledRoleNames(), ", "))
		return rule
	}
	rule.permissions = lowerAll(expandBraces(def.Permissions))
	rule.excluded = lowerAll(expandBraces(def.Excluded))
	return rule
}

// expandBraces writes out the catalogue's shorthand:
// `pubsub.topics.{get,list}` is two permissions.
func expandBraces(in []string) []string {
	var out []string
	for _, s := range in {
		before, rest, ok := strings.Cut(s, "{")
		if !ok {
			out = append(out, s)
			continue
		}
		for _, verb := range strings.Split(strings.TrimSuffix(rest, "}"), ",") {
			out = append(out, before+verb)
		}
	}
	return out
}

func lowerAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}

func bundledRoleNames() []string {
	out := make([]string, 0, len(gcpRoles))
	for name := range gcpRoles {
		out = append(out, name)
	}
	// Stable, so an error message does not change between runs.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// --- the enforcement point ------------------------------------------------

// authorize decides whether a request may proceed, returning nil when it
// may and the refusal when it may not, plus the note for the feed.
func (s *Server) authorize(r *http.Request, parts []string) (*apiError, string) {
	p := s.resolvePrincipal(r)
	// Unrestricted before classification: whether a permission is mapped
	// is a question about policy, and this identity has none. The lesson
	// AWS's root paid for.
	if p.Unrestricted {
		return nil, ""
	}

	permission, resource := permissionFor(r, parts)
	if permission == "pubsub.topics.detachSubscription" {
		// It is the topic's to allow, and the path names the subscription.
		sub, _ := s.loadPubSub("subscriptions", resource)
		resource = lastSegment(str(sub["topic"]))
	}
	if _, verb := impersonationOf(parts); verb != "" {
		// Through a chain, the caller needs its first account and not the
		// one at its end. mayPassAlong checks the rest.
		if delegates := delegatesOf(r); len(delegates) > 0 {
			permission, resource = implicitDelegation, delegates[0]
		}
		if sa, aerr := s.loadServiceAccount(resource); aerr == nil {
			resource = sa.Email // it may be named by its unique id
		}
	}
	// testIamPermissions needs NO permission, as GetCallerIdentity does on
	// AWS: it is the call you make to find out what you may do, and a
	// setup where you cannot ask that until you already have access is one
	// nobody can debug. Found by a test that bound storage.objectViewer
	// and was then refused the very question.
	if strings.HasSuffix(permission, ".testIamPermissions") || permission == noPermission {
		return nil, ""
	}
	if permission == "" {
		return permissionDenied(p, r.Method+" "+r.URL.Path,
				fmt.Sprintf("Nimbus cannot yet work out which permission %s %s needs, "+
					"so with --enforce-iam it is refused rather than allowed", r.Method, r.URL.Path)),
			"denied: unmapped request " + r.Method + " " + r.URL.Path
	}

	if denial, note := s.mayDo(r, p, permission, resource); denial != nil {
		return denial, note
	}
	for _, need := range s.alsoNeeds(r, parts) {
		if denial, note := s.mayDo(r, p, need.Action, need.Resource); denial != nil {
			return denial, note
		}
	}
	return nil, ""
}

// mayOverwrite refuses a write that would replace an object the caller may
// not delete. Cloud Storage's IAM table gives objects.insert, compose, copy
// and rewrite `storage.objects.delete` as well as create, "only required if
// the request causes an object with the same name to be overwritten"
// (docs.cloud.google.com/storage/docs/access-control/iam-json, footnote 7,
// read 2026-12-12), which is why Storage Object Creator can add and never
// replace. Checked where the object is stored, because an upload's name can
// be in its body.
func (s *Server) mayOverwrite(r *http.Request, bucket, object string) *apiError {
	if !s.cfg.EnforceIAM {
		return nil
	}
	p := s.resolvePrincipal(r)
	if p.Unrestricted {
		return nil
	}
	if _, _, exists := s.objects.version(bucket, object, ""); !exists {
		return nil
	}
	denial, _ := s.mayDo(r, p, "storage.objects.delete", bucket+"/"+object)
	return denial
}

// mayReplace is mayOverwrite for a caller whose request is over.
func (s *Server) mayReplace(p authz.Principal, bucket, object string) *apiError {
	if _, _, exists := s.objects.version(bucket, object, ""); !exists || p.Unrestricted || !s.cfg.EnforceIAM {
		return nil
	}
	const permission = "storage.objects.delete"
	resource := bucket + "/" + object
	denial, _ := s.decide(p.ID, permission, resource, resourceAttributes(permission, resource, ""))
	return denial
}

// mayDo decides one permission on one resource.
func (s *Server) mayDo(r *http.Request, p authz.Principal, permission, resource string) (*apiError, string) {
	// The SCOPE is checked before the bindings, because it is a property
	// of the credential rather than of the identity: a token minted for
	// `devstorage.read_only` may not write, whatever roles the account
	// behind it holds. Checking it second would refuse with a message
	// about a permission the role plainly grants, which sends somebody
	// hunting through the policy for a binding that is already there.
	//
	// Only a token Nimbus MINTED carries a scope. The examples configure
	// the google provider with `access_token = "nimbus"`, a literal that
	// resolves through the unrestricted default above and never reaches
	// here -- a scope is a property of an OAuth token, not of every
	// credential.
	if scopes, minted := s.scopesOfToken(bearerToken(r)); minted && !scopePermits(scopes, permission) {
		held := strings.Join(scopes, " ")
		if held == "" {
			held = "(none)"
		}
		return permissionDenied(p, permission,
				fmt.Sprintf("the access token's scopes do not cover it: %s", held)),
			"denied: " + permission + " outside the token's scope -- " + held
	}

	return s.decide(p.ID, permission, resource, s.requestAttributes(r, permission, resource))
}

// decide is one permission on one resource for one caller, whatever the
// credential was. An empty caller is nobody: only allUsers names them. attrs is
// what a binding's condition may ask about.
func (s *Server) decide(caller, permission, resource string, attrs map[string]string) (*apiError, string) {
	kind, name, _ := strings.Cut(caller, ":")
	p := authz.Principal{ID: shownCaller(caller), Name: shownCaller(name), Kind: kind}
	if caller == "" {
		p = authz.Principal{ID: "an anonymous caller", Name: "anonymous", Kind: "anonymous"}
	}
	if s.accountDisabled(caller) {
		why := "the service account is disabled"
		return permissionDenied(p, permission, why), "denied: " + permission + " for " + p.ID + " -- " + why
	}
	d := authz.Evaluate(authz.Request{
		Principal: p, Action: permission, Resource: resource, Context: attrs,
	}, s.rulesFor(caller))
	if d.Allowed || s.aclGrants(caller, permission, resource, strings.Fields(attrs[generationsAttr])...) {
		return nil, ""
	}
	return permissionDenied(p, permission, d.Reason),
		"denied: " + permission + " for " + p.ID + " -- " + d.Reason
}

// permissionDenied is Google's refusal: 403 with the PERMISSION_DENIED
// status. 403 and never 5xx -- a retried refusal is five lines in the feed
// instead of one, as AWS's errors.go already says.
func permissionDenied(p authz.Principal, permission, reason string) *apiError {
	return errorf(http.StatusForbidden, "forbidden", "PERMISSION_DENIED",
		"Permission '%s' denied on resource (or it may not exist). %s", permission, reason)
}

// heldPermissions filters a list down to the ones the caller actually has,
// which is what testIamPermissions is for. With enforcement off every
// permission is held, because nothing is refused.
// `resource` is what the question is about. It is not optional: a
// binding attached to one resource is scoped to it, so asking with an
// empty resource reports a member holding none of the permissions its
// own resource policy grants -- which is the opposite of what this call
// exists to prevent.
func (s *Server) heldPermissions(r *http.Request, resource string, asked []string) []string {
	if !s.cfg.EnforceIAM {
		return asked
	}
	p := s.resolvePrincipal(r)
	if p.Unrestricted {
		return asked
	}
	held := []string{}
	for _, permission := range asked {
		if denial, _ := s.mayDo(r, p, permission, resource); denial == nil {
			held = append(held, permission)
		}
	}
	return held
}

// --- explaining ------------------------------------------------------------

// ExplainAccess answers what a member may do to one resource.
//
// The permissions are derived from the store's own type string, which
// carries the service: `compute.googleapis.com/Network` is
// `compute.networks.*`. Same derivation as the enforcement point's, so
// the two cannot disagree about what a permission is called.
func (s *Server) ExplainAccess(principal, resourceID, resourceType string) authz.Report {
	p := s.principalFor(principal)
	report := authz.Report{
		Principal: p.ID, Kind: p.Kind, Unrestricted: p.Unrestricted,
		Enforcing: s.cfg.EnforceIAM, Resource: resourceID,
	}
	prefix, collection := permissionPartsFor(resourceType)
	if prefix == "" {
		return report
	}
	actions := []string{
		prefix + collection + ".get",
		prefix + collection + ".create",
		prefix + collection + ".delete",
		prefix + collection + ".setIamPolicy",
	}
	// A bucket's CONTENTS are what people actually ask about, and they are
	// a different permission family from the bucket itself -- so a member
	// holding roles/storage.objectAdmin showed four denials on a bucket it
	// could write every object in. The same distinction S3 needs between
	// s3:ListBucket on the bucket and s3:GetObject on `bucket/*`.
	if collection == "buckets" {
		actions = append(actions,
			"storage.objects.list", "storage.objects.get",
			"storage.objects.create", "storage.objects.delete")
	}
	for _, action := range actions {
		report.Checks = append(report.Checks, s.explain(p, action, resourceID))
	}
	return report
}

// ExplainOne answers a single question, which is what `nimbus can` asks.
func (s *Server) ExplainOne(principal, action, resource string) authz.Check {
	return s.explain(s.principalFor(principal), action, resource)
}

// explain is one check with the attributes a request about this resource
// would carry, as far as its name or its address tells them.
func (s *Server) explain(p authz.Principal, action, resource string) authz.Check {
	name, path := resource, ""
	if _, rest, ok := strings.Cut(resource, "/b/"); ok {
		name = strings.Replace(rest, "/o/", "/", 1)
	} else if i := strings.Index(resource, "projects/"); i >= 0 {
		path = resource[i:]
		if strings.Contains(path, "/keyRings/") {
			resource, name = path, path
		}
	}
	check := authz.Explain(p, resource, []string{action}, s.rulesFor(p.ID), resourceAttributes(action, name, path))[0]
	if !check.Allowed && s.aclGrants(p.ID, action, name) {
		check = authz.Check{Action: action, Allowed: true, Rule: "the object's ACL", Reason: "the object's ACL allows it"}
	}
	return check
}

func (s *Server) principalFor(principal string) authz.Principal {
	if principal == "" {
		principal = s.cfg.Principal
	}
	if !isMember(principal) {
		return authz.Principal{
			ID: "nimbus-default", Name: "the default identity",
			Kind: "serviceAccount", Unrestricted: true,
		}
	}
	kind, name, _ := strings.Cut(principal, ":")
	return authz.Principal{ID: principal, Name: name, Kind: kind}
}

// permissionPartsFor turns a store type into a permission prefix and
// collection: "compute.googleapis.com/Subnetwork" is compute and
// subnetworks.
func permissionPartsFor(resourceType string) (prefix, collection string) {
	host, kind, ok := strings.Cut(resourceType, "/")
	if !ok || kind == "" {
		return "", ""
	}
	prefix, _, _ = strings.Cut(host, ".")
	if prefix == "" {
		return "", ""
	}
	// Kind is singular and TitleCase; a collection is plural and
	// lowerCamelCase. `ServiceAccount` becomes `serviceAccounts`.
	collection = strings.ToLower(kind[:1]) + kind[1:] + "s"
	if strings.HasPrefix(kind, "WorkloadIdentityPool") {
		prefix = "iam.googleapis.com/" // spelled out, on Google's own page
		return prefix, collection
	}
	return prefix + ".", collection
}
