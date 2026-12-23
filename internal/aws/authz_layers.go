package aws

import (
	"net/http"

	"github.com/Asere231/nimbus/internal/authz"
)

// The layers that can only take away.
//
// An identity policy and a resource policy each GRANT, and within one account
// either is enough, which is why their documents are simply concatenated
// (rulesDocs). A permissions boundary and a session policy grant nothing:
// each is a limit the request must ALSO be allowed by. AWS, "How AWS
// enforcement code logic evaluates requests" (read 2026-12-19): a boundary or
// a session policy with no applicable Allow is an implicit deny, and an
// explicit Deny in any policy is final.
//
// So a decision is: the grants say yes, and then every limit says yes.
//
// # What a resource policy can step over
//
// One thing gets past a limit's IMPLICIT deny: a resource policy that grants
// to the caller directly. Same page: permissions granted to "an IAM user ARN
// ... are not limited by an implicit deny in an identity-based policy or
// permissions boundary", while those granted to "an IAM role ARN are limited
// by an implicit deny in a permissions boundary or session policy"; and a
// grant to everybody narrowed by `aws:PrincipalArn` is not limited either. An
// explicit Deny in a limit is never stepped over.
//
// Nimbus does not match a grant to a role SESSION's ARN, which AWS also lets
// past; that errs toward refusing.

// decide is the whole answer to "may this caller do this to this", used by
// the enforcement point and by both explainers, so they cannot differ.
func (s *Server) decide(c caller, action, resource string, ctx map[string]string) authz.Decision {
	ctx = s.withTags(c, resource, ctx)
	req := authz.Request{Principal: c.Principal, Action: action, Resource: resource, Context: ctx}
	d := authz.Evaluate(req, s.policies.rules(s.rulesDocs(c, resource, ctx[versionIDKey])))
	if !d.Allowed || len(c.limits) == 0 {
		return d
	}
	for _, limit := range c.limits {
		l := authz.Evaluate(req, s.policies.rules(limit.docs))
		if l.Allowed {
			continue
		}
		if l.Source == "" && s.grantedDirectly(c, req) {
			// No source is an implicit deny: nothing in the limit spoke.
			continue
		}
		if l.Source == "" {
			l.Reason = limit.name + " does not allow " + action + " on " + resource +
				", and it limits what the caller's other policies may grant"
		}
		return l
	}
	return d
}

// limit is one layer a request must also be allowed by. Its documents are
// alternatives: a session given an inline policy and two managed ones may do
// what any of the three allows.
type limit struct {
	name string
	docs []policyDocument
}

// grantedDirectly reports whether the RESOURCE's own policy allows a request
// by naming this caller in a way a limit's implicit deny does not reach.
func (s *Server) grantedDirectly(c caller, req authz.Request) bool {
	var direct []authz.Rule
	for _, rule := range s.policies.rules(s.resourcePolicies(req.Resource, "", c.Principal)) {
		st, ok := rule.(*iamStatement)
		if !ok || st.principals == nil || st.effect != authz.Allow {
			continue
		}
		if c.Principal.Kind == "user" && containsString(st.principals.ids, c.Principal.ID) ||
			st.principals.any && st.hasConditionOn("aws:principalarn") {
			direct = append(direct, rule)
		}
	}
	return len(direct) > 0 && authz.Evaluate(req, direct).Allowed
}

func (st *iamStatement) hasConditionOn(key string) bool {
	for _, c := range st.conditions {
		if c.key == key {
			return true
		}
	}
	return false
}

// explain is decide in the shape the inspector and `nimbus can` read.
func (s *Server) explain(c caller, action, resource string) authz.Check {
	d := s.decide(c, action, resource, s.explainContext(c.Principal))
	return authz.Check{Action: action, Allowed: d.Allowed, Rule: d.Source, Reason: d.Reason, Unevaluated: d.Unevaluated}
}

// --- permissions boundaries -----------------------------------------------

// permissionsBoundary is a managed policy used as the ceiling on what a role
// or user may do. Accepted and dropped until 2026-12-19: a create-role with
// one answered 200, get-role showed none, and the role did what the boundary
// forbids.
type permissionsBoundary struct {
	// The only value in botocore's enum.
	Type string `xml:"PermissionsBoundaryType" json:"type"`
	Arn  string `xml:"PermissionsBoundaryArn" json:"arn"`
}

// boundaryFrom reads the PermissionsBoundary parameter, or nil when the
// request carries none. A policy that does not exist is refused: a ceiling
// nobody can read would refuse everything the principal tried, much later and
// somewhere else.
func (s *Server) boundaryFrom(p params) (*permissionsBoundary, *apiError) {
	arn := p.str("PermissionsBoundary")
	if arn == "" {
		return nil, nil
	}
	if res, err := s.store.Get(arn); err != nil || res.Type != typePolicy {
		if _, err := managedPolicyDocument(arn); err != nil {
			return nil, errorf(404, "NoSuchEntity", "Scope ARN: %s does not exist or is not attachable. "+
				"Nimbus knows the managed policies of this account and the AWS managed ones it bundles.", arn)
		}
	}
	return &permissionsBoundary{Type: "PermissionsBoundaryPolicy", Arn: arn}, nil
}

// putBoundary is Put/DeleteRolePermissionsBoundary and the two user calls.
func (s *Server) putBoundary(w http.ResponseWriter, p params, nameParam, kind string, put bool, element string) *apiError {
	var b *permissionsBoundary
	if put {
		var aerr *apiError
		if b, aerr = s.boundaryFrom(p); aerr != nil {
			return aerr
		}
		if b == nil {
			return errorf(400, "ValidationError", "PermissionsBoundary is required")
		}
	}
	name := p.str(nameParam)
	err := s.store.Update(s.iamEntityARN(kind, name), func(body map[string]any) error {
		if b == nil {
			delete(body, "permissionsBoundary")
			return nil
		}
		body["permissionsBoundary"] = map[string]any{"type": b.Type, "arn": b.Arn}
		return nil
	})
	if err != nil {
		return noSuchEntity(kind, name)
	}
	writeIAMEmpty(w, element)
	return nil
}

// boundaryLimit is the boundary as a layer, read at the time of the request,
// so an edit to the policy counts at once and a policy deleted since refuses.
func (s *Server) boundaryLimit(b *permissionsBoundary, arn string) []limit {
	if b == nil {
		return nil
	}
	doc := s.attachedDocument(attachedPolicy{PolicyArn: b.Arn})
	doc.Source = "permissions boundary " + b.Arn + " on " + arn
	return []limit{{name: "the " + doc.Source, docs: []policyDocument{doc}}}
}
