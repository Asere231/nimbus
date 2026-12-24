package gcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// One IAM policy, wherever it hangs: on the project, a bucket, a topic, a
// service or a service account.
//
// Every setIamPolicy goes through writePolicy, which refuses what Google
// refuses -- a role that cannot exist, a member of no known kind, an etag
// somebody else has moved past -- because a policy stored with a mistake in
// it is read back whole and grants nothing, and nobody is told.

// projectPolicyField holds the project's own policy. Every other resource
// uses iamPolicyField.
const projectPolicyField = "iamPolicy"

// policyPlace is where one policy is kept.
type policyPlace struct {
	id    string // store id of the resource that carries it
	field string
	kind  string // "project", "bucket" or "" for everything else
}

func (s *Server) projectPolicyPlace() policyPlace {
	return policyPlace{id: s.projectSelfLink(), field: projectPolicyField, kind: "project"}
}

func bucketPolicyPlace(id string) policyPlace {
	return policyPlace{id: id, field: iamPolicyField, kind: "bucket"}
}

func resourcePolicyPlace(id string) policyPlace { return policyPlace{id: id, field: iamPolicyField} }

// policyEtag changes when the policy does, which is what lets a client that
// read an old one be told. Derived, so that a restart does not move it.
func policyEtag(id string, policy map[string]any) string {
	body, _ := json.Marshal([]any{policy["bindings"], policy["auditConfigs"], policy["version"]})
	if bindings, _ := policy["bindings"].([]any); len(bindings) == 0 && policy["auditConfigs"] == nil {
		body = nil
	}
	return etagOf(id + "\x00" + string(body))
}

func finishPolicy(place policyPlace, policy map[string]any) map[string]any {
	out := cloneMap(policy)
	out["version"] = 1
	if hasConditions(out) {
		out["version"] = 3
	}
	if place.kind == "project" && out["bindings"] == nil {
		out["bindings"] = []any{}
	}
	out["etag"] = policyEtag(place.id, out)
	return out
}

func (s *Server) readPolicy(place policyPlace) map[string]any {
	stored := map[string]any{}
	if res, err := s.store.Get(place.id); err == nil {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) == nil {
			if place.kind == "bucket" {
				body = s.withTeamPolicy(body)
			}
			if p, ok := body[place.field].(map[string]any); ok {
				stored = p
			}
		}
	}
	return finishPolicy(place, stored)
}

// policyFor is the policy as this caller asked for it.
func (s *Server) policyFor(r *http.Request, place policyPlace) map[string]any {
	policy := s.readPolicy(place)
	if hasConditions(policy) && requestedVersion(r) < 3 {
		return asVersionOne(policy)
	}
	return policy
}

// writePolicy replaces the policy, and answers it as a client reads it back.
func (s *Server) writePolicy(place policyPlace, policy map[string]any) (map[string]any, *apiError) {
	if aerr := checkPolicy(place, policy); aerr != nil {
		return nil, aerr
	}
	version := decimalOf(policy["version"])
	if hasConditions(policy) {
		if version != 3 {
			return nil, badRequest("A policy with a condition has to say \"version\": 3")
		}
		if why := s.acceptsConditions(place); why != "" {
			return nil, badRequest("Conditions cannot be used here: %s", why)
		}
	}
	given := str(policy["etag"])
	var refused *apiError
	err := s.store.Update(place.id, func(body map[string]any) error {
		if place.kind == "bucket" {
			body[place.field] = s.withTeamPolicy(body)[place.field]
		}
		current, _ := body[place.field].(map[string]any)
		if given != "" && given != policyEtag(place.id, finishPolicy(place, current)) {
			refused = stalePolicy(place)
			return errNoChange
		}
		if given != "" && version < 3 && hasConditions(current) {
			// Only a policy sent with no etag may write over conditions its
			// sender has not seen.
			refused = badRequest("The current policy has conditions, and this one was read or written without \"version\": 3")
			return errNoChange
		}
		if place.kind == "bucket" && publicAccessPrevented(body) && namesThePublic(policy) {
			refused = preconditionFailed("The member bindings allUsers and allAuthenticatedUsers are not allowed since public access prevention is enforced.")
			return errNoChange
		}
		delete(policy, "etag")
		body[place.field] = policy
		return nil
	})
	if refused != nil {
		return nil, refused
	}
	if err != nil && !errors.Is(err, errNoChange) {
		return nil, internalError(err)
	}
	return s.readPolicy(place), nil
}

// stalePolicy is what a read-modify-write that lost the race is told. Cloud
// Storage says 412, every other service 409 ABORTED.
func stalePolicy(place policyPlace) *apiError {
	if place.kind == "bucket" {
		return preconditionFailed("The IAM policy's etag does not match the current one.")
	}
	return errorf(http.StatusConflict, "aborted", "ABORTED",
		"There were concurrent policy changes. Please retry the whole read-modify-write with exponential backoff.")
}

func publicAccessPrevented(bucket map[string]any) bool {
	cfg, _ := bucket["iamConfiguration"].(map[string]any)
	return str(cfg["publicAccessPrevention"]) == "enforced"
}

func namesThePublic(policy map[string]any) bool {
	bindings, _ := policy["bindings"].([]any)
	for _, raw := range bindings {
		b, _ := raw.(map[string]any)
		for _, m := range stringList(b["members"]) {
			if isPublicMember(m) {
				return true
			}
		}
	}
	return false
}

func isPublicMember(m string) bool { return m == "allUsers" || m == "allAuthenticatedUsers" }

// checkPolicy refuses a policy that cannot be right.
func checkPolicy(place policyPlace, policy map[string]any) *apiError {
	raw, present := policy["bindings"]
	bindings, ok := raw.([]any)
	if present && raw != nil && !ok {
		return badRequest("Invalid value at 'policy.bindings': it is not a list")
	}
	for i, item := range bindings {
		b, ok := item.(map[string]any)
		if !ok {
			return badRequest("Invalid value at 'policy.bindings[%d]': it is not an object", i)
		}
		role := str(b["role"])
		if why := roleCannotExist(role); why != "" {
			return badRequest("Role %s is not supported for this resource: %s", role, why)
		}
		for _, m := range stringList(b["members"]) {
			if why := memberCannotExist(m); why != "" {
				return badRequest("Invalid IAM member %q in the binding for %s: %s", m, role, why)
			}
			if place.kind == "project" && isPublicMember(m) {
				return badRequest("The member %s is not supported in a project's policy; "+
					"grant it on the one resource that is to be public", m)
			}
		}
		if aerr := checkCondition(b); aerr != nil {
			return aerr
		}
	}
	return nil
}

var (
	predefinedRole = regexp.MustCompile(`^roles/[a-z][A-Za-z0-9]*(\.[A-Za-z0-9]+)+$`)
	basicRoles     = map[string]bool{"owner": true, "editor": true, "viewer": true,
		"browser": true, "admin": true, "writer": true, "reader": true}
)

// roleCannotExist says why no Google Cloud project has this role. A predefined
// role Nimbus does not bundle passes: the policy is right, and the refusal it
// causes later names the role (compileBinding).
func roleCannotExist(role string) string {
	switch {
	case role == "":
		return "a binding names a role"
	case strings.HasPrefix(role, "roles/"):
		if basicRoles[strings.TrimPrefix(role, "roles/")] || predefinedRole.MatchString(role) {
			return ""
		}
		return "a predefined role is named roles/{service}.{role}"
	case strings.HasPrefix(role, "projects/") || strings.HasPrefix(role, "organizations/"):
		return "it is a custom role, and Nimbus has none"
	}
	return "a role is named roles/{service}.{role}"
}

// memberCannotExist says why a string is not a principal identifier
// (docs.cloud.google.com/iam/docs/principal-identifiers, read 2026-12-24).
func memberCannotExist(m string) string {
	if isPublicMember(m) {
		return ""
	}
	kind, name, ok := strings.Cut(strings.TrimPrefix(m, "deleted:"), ":")
	if !ok || name == "" {
		return "a member is {type}:{identifier}, allUsers or allAuthenticatedUsers"
	}
	switch kind {
	case "user", "group", "serviceAccount":
		if strings.Contains(name, "@") || kind == "serviceAccount" && strings.HasSuffix(name, "]") {
			return ""
		}
		return "it is not an email address"
	case "domain", "projectOwner", "projectEditor", "projectViewer":
		return ""
	case "principal", "principalSet":
		project, _, pool := strings.Cut(strings.TrimPrefix(name, "//iam.googleapis.com/projects/"), "/locations/global/workloadIdentityPools/")
		if _, err := strconv.ParseUint(project, 10, 64); pool && err != nil {
			return "a workload identity is named with its project's number, and not its ID"
		}
		if strings.HasPrefix(name, "//") {
			return ""
		}
		return "it is not a principal:// identifier"
	}
	return kind + " is not a type of principal"
}

// checkCondition refuses a condition that could not be evaluated, and one
// where Google takes none.
func checkCondition(binding map[string]any) *apiError {
	raw, present := binding["condition"]
	if !present || raw == nil {
		return nil
	}
	c, ok := raw.(map[string]any)
	role := str(binding["role"])
	if !ok || str(c["title"]) == "" || str(c["expression"]) == "" {
		return badRequest("The condition of the binding for %s needs a title and an expression", role)
	}
	if role == "roles/owner" || role == "roles/editor" || role == "roles/viewer" {
		return badRequest("The basic role %s cannot be granted with a condition", role)
	}
	for _, m := range stringList(binding["members"]) {
		if isPublicMember(m) {
			return badRequest("%s cannot be granted a role with a condition", m)
		}
	}
	return checkExpression(role, str(c["expression"]))
}

// serveIAMVerb answers getIamPolicy, setIamPolicy and testIamPermissions for
// a resource that takes them as colon verbs. ok is false for another verb.
func (s *Server) serveIAMVerb(w http.ResponseWriter, r *http.Request, place policyPlace, name, verb string) (aerr *apiError, ok bool) {
	switch verb {
	case "getIamPolicy":
		writeJSON(w, http.StatusOK, s.policyFor(r, place))
		return nil, true
	case "setIamPolicy":
		policy, aerr := policyFromRequest(r)
		if aerr != nil {
			return aerr, true
		}
		out, aerr := s.writePolicy(place, policy)
		if aerr != nil {
			return aerr, true
		}
		writeJSON(w, http.StatusOK, out)
		return nil, true
	case "testIamPermissions":
		var req struct {
			Permissions []string `json:"permissions"`
		}
		_ = readJSON(r, &req)
		writeJSON(w, http.StatusOK, map[string]any{"permissions": s.heldPermissions(r, name, req.Permissions)})
		return nil, true
	}
	return nil, false
}

// memberMatches reports whether a policy's member covers the caller. An empty
// caller is somebody who sent no credential at all.
func (s *Server) memberMatches(m, caller string) bool {
	switch m {
	case "allUsers":
		return true
	case "allAuthenticatedUsers":
		return caller != ""
	}
	if strings.HasPrefix(caller, "principal:") {
		// What a federated identity is called has a case. Its caller is
		// every name it has; see federatedCaller.
		return contains(strings.Split(caller, "\n"), m)
	}
	if eqFold(m, caller) {
		return true
	}
	kind, name, _ := strings.Cut(m, ":")
	switch kind {
	case "domain":
		// A domain is its Google accounts, not its service accounts.
		who, email, _ := strings.Cut(caller, ":")
		return who == "user" && strings.HasSuffix(strings.ToLower(email), "@"+strings.ToLower(name))
	case "projectOwner", "projectEditor", "projectViewer":
		// A convenience value: whoever holds that basic role on the project.
		if name != s.cfg.ProjectID && name != DefaultProjectNumber {
			return false
		}
		role := "roles/" + strings.ToLower(strings.TrimPrefix(kind, "project"))
		bindings, _ := s.readPolicy(s.projectPolicyPlace())["bindings"].([]any)
		for _, raw := range bindings {
			b, _ := raw.(map[string]any)
			if str(b["role"]) != role || b["condition"] != nil {
				continue
			}
			for _, holder := range stringList(b["members"]) {
				if eqFold(holder, caller) {
					return true
				}
			}
		}
	}
	return false
}

func (s *Server) bindingNames(b map[string]any, caller string, noPublic bool) bool {
	for _, m := range stringList(b["members"]) {
		if noPublic && isPublicMember(m) {
			continue
		}
		if s.memberMatches(m, caller) {
			return true
		}
	}
	return false
}

// policyScope keeps a binding on a resource to that resource's own
// permissions: a topic and a subscription may have one name, and a role on
// the topic says nothing about the subscription.
var policyScope = map[string][]string{
	TypeTopic:          {"pubsub.topics."},
	TypeSubscription:   {"pubsub.subscriptions."},
	TypeSnapshot:       {"pubsub.snapshots."},
	TypeBucket:         {"storage."},
	TypeRunService:     {"run."},
	TypeFunction:       {"cloudfunctions."},
	TypeKeyRing:        {"cloudkms."},
	TypeCryptoKey:      {"cloudkms."},
	TypeServiceAccount: {"iam.serviceaccounts.", "iam.serviceaccountkeys."},
}

func withinScope(scope []string, permission string) bool {
	if len(scope) == 0 {
		return true
	}
	for _, p := range scope {
		if strings.HasPrefix(strings.ToLower(permission), p) {
			return true
		}
	}
	return false
}

// dropPrivate takes Nimbus's own fields out of a document a client sent, or
// one about to be sent: a policy written through a PATCH of the bucket would
// need only storage.buckets.update.
func dropPrivate(doc map[string]any) map[string]any {
	for k := range doc {
		if strings.HasPrefix(k, "nimbus") || strings.HasPrefix(k, "x-nimbus") {
			delete(doc, k)
		}
	}
	return doc
}

// --- who may open a URL -----------------------------------------------------

// mayInvoke decides a request to a running service's own URL, as Cloud Run
// does: run.routes.invoke on the service, held by whoever the ID token names,
// or by allUsers. No credential here is nobody, and not the unrestricted
// default an API call without one gets: gcloud and Terraform, which send none
// to Nimbus's API, never open these URLs.
func (s *Server) mayInvoke(r *http.Request, res *core.Resource, path string) (*apiError, string) {
	if !s.cfg.EnforceIAM {
		return nil, ""
	}
	var body map[string]any
	_ = json.Unmarshal(res.Body, &body)
	if body["invokerIamDisabled"] == true {
		return nil, ""
	}
	token := strings.TrimPrefix(r.Header.Get("X-Serverless-Authorization"), "Bearer ")
	if token == "" {
		token = bearerToken(r)
	}
	caller := ""
	switch {
	case token == "":
	case isMember(token):
		caller = token
	default:
		email, why := s.verifyIDToken(token, func(aud string) bool {
			return s.isOurURL(aud, r, path) || contains(stringList(body["customAudiences"]), aud)
		})
		if why != "" {
			return errorf(http.StatusUnauthorized, "unauthorized", "UNAUTHENTICATED",
				"The request was not authorized to invoke this service: %s", why), "denied: " + why
		}
		caller = "serviceAccount:" + email
	}
	if denial, note := s.decide(caller, "run.routes.invoke", res.Name, urlAttributes(r, path)); denial != nil {
		return denial, note
	}
	return nil, ""
}

// isOurURL reports whether an audience is the URL that was asked.
func (s *Server) isOurURL(aud string, r *http.Request, path string) bool {
	u, err := url.Parse(aud)
	if err != nil || strings.TrimSuffix(u.Path, "/") != strings.TrimSuffix(path, "/") {
		return false
	}
	own, _ := url.Parse(s.base())
	return u.Host != "" && (u.Host == r.Host || own != nil && u.Host == own.Host)
}

func atoi64(v any) int64 {
	n, _ := strconv.ParseInt(str(v), 10, 64)
	return n
}
