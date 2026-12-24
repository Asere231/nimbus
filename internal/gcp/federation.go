package gcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/cel"
	"github.com/Asere231/nimbus/internal/core"
)

// Workload identity federation: pools of identities somebody else vouches for,
// and the providers that say who
// (docs.cloud.google.com/iam/docs/reference/rest/v1/projects.locations.workloadIdentityPools,
// read 2026-12-24). sts.go exchanges their tokens.

const (
	TypePool     = "iam.googleapis.com/WorkloadIdentityPool"
	TypeProvider = "iam.googleapis.com/WorkloadIdentityPoolProvider"

	// poolParent is where every pool is. Google names them with the project's
	// number, in answers and in a policy's members.
	poolParent = "projects/" + DefaultProjectNumber + "/locations/global/workloadIdentityPools/"
	poolRoot   = "//iam.googleapis.com/" + poolParent

	poolKept = 30 * day // how long a deleted one can be brought back
)

// poolPath is a request's path taken apart.
type poolPath struct {
	location, pool, provider, operation, verb string
	providers                                 bool // it is about providers and not the pool
}

func poolPathOf(parts []string) (p poolPath, ok bool) {
	names := append([]string{}, parts...)
	last := len(names) - 1
	names[last], p.verb = trimVerb(names[last])
	p.location, p.pool, p.provider = partAt(names, 4), partAt(names, 6), partAt(names, 8)
	p.providers = partAt(names, 7) == "providers"
	switch n := len(names); {
	case partAt(names, 5) != "workloadIdentityPools" || n > 11:
		return p, false
	case n >= 10:
		p.operation = partAt(names, 10)
		return p, p.providers && names[9] == "operations" && n == 11
	case n >= 8 && names[7] == "operations":
		p.operation, p.provider = p.provider, ""
		return p, n == 9
	case n >= 8:
		return p, p.providers
	}
	return p, true
}

func (p poolPath) name() string {
	if p.provider != "" {
		return poolParent + p.pool + "/providers/" + p.provider
	}
	return poolParent + p.pool
}

func (p poolPath) kind() string {
	if p.providers {
		return TypeProvider
	}
	return TypePool
}

func poolPermission(r *http.Request, parts []string) (permission, resource string) {
	p, ok := poolPathOf(parts)
	if !ok {
		return "", ""
	}
	id := p.pool
	collection := "workloadIdentityPools"
	if p.providers {
		collection, id = "workloadIdentityPoolProviders", p.provider
	}
	verb := map[string]string{http.MethodGet: "get", http.MethodPost: "create", http.MethodPatch: "update", http.MethodDelete: "delete"}[r.Method]
	switch {
	case p.verb != "":
		verb = p.verb
	case id == "" && verb == "get":
		verb = "list"
	}
	if id == "" {
		id = orDefaultString(p.pool, "the project")
	}
	return "iam.googleapis.com/" + collection + "." + verb, id
}

func (s *Server) servePools(w http.ResponseWriter, r *http.Request, parts []string) *apiError {
	p, ok := poolPathOf(parts)
	if !ok {
		return notFound("Nimbus does not serve %s %s", r.Method, r.URL.Path)
	}
	if project := parts[2]; project != s.cfg.ProjectID && project != DefaultProjectNumber {
		return notFound("Project %s was not found", project)
	}
	if p.location != "global" {
		return badRequest("Workload identity pools are in the location global, and not in %s", p.location)
	}
	if p.operation != "" {
		s.getLRO(w, p.name()+"/operations/"+p.operation)
		return nil
	}
	named := p.pool != "" && (!p.providers || p.provider != "")
	switch {
	case !named && p.verb == "" && r.Method == http.MethodGet:
		return s.listPools(w, r, p)
	case !named && p.verb == "" && r.Method == http.MethodPost:
		return s.createPool(w, r, p)
	case named && p.verb == "" && r.Method == http.MethodGet:
		body, aerr := s.loadPool(p.name())
		if aerr == nil {
			writeJSON(w, http.StatusOK, body)
		}
		return aerr
	case named && p.verb == "" && r.Method == http.MethodPatch:
		return s.patchIdentityPool(w, r, p)
	case named && (p.verb == "" && r.Method == http.MethodDelete || p.verb == "undelete" && r.Method == http.MethodPost):
		return s.setPoolDeleted(w, p, p.verb == "")
	}
	return notFound("Nimbus does not serve %s %s", r.Method, r.URL.Path)
}

func (s *Server) loadPool(name string) (map[string]any, *apiError) {
	res, err := s.store.Get(name)
	if err != nil {
		return nil, notFound("Requested entity was not found: %s", name)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		return nil, internalError(err)
	}
	return body, nil
}

// answerPool is the operation every change answers with, already done.
func (s *Server) answerPool(w http.ResponseWriter, p poolPath, body map[string]any) *apiError {
	op := &lro{Name: p.name() + "/operations/" + hexID(24), Done: true}
	s.lros.put(op)
	s.lros.finish(op.Name, "type.googleapis.com/google.iam.v1."+lastSegment(p.kind()), body)
	s.getLRO(w, op.Name)
	return nil
}

var poolID = regexp.MustCompile(`^[a-z0-9-]{4,32}$`)

func (s *Server) createPool(w http.ResponseWriter, r *http.Request, p poolPath) *apiError {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	if body == nil {
		body = map[string]any{}
	}
	param, id := "workloadIdentityPoolId", &p.pool
	parent := s.projectSelfLink()
	if p.providers {
		param, id = "workloadIdentityPoolProviderId", &p.provider
		pool, aerr := s.loadPool(p.name())
		if aerr != nil {
			return aerr
		}
		if pool["state"] != "ACTIVE" {
			return errorf(http.StatusBadRequest, "failedPrecondition", "FAILED_PRECONDITION", "The pool %s is deleted", p.pool)
		}
		parent = p.name()
	}
	*id = r.URL.Query().Get(param)
	if !poolID.MatchString(*id) || strings.HasPrefix(*id, "gcp-") {
		return badRequest("Invalid %s %q: it is 4 to 32 of [a-z0-9-], and gcp- is reserved", param, *id)
	}
	for _, field := range []string{"state", "expireTime"} {
		delete(body, field)
	}
	if aerr := settlePool(p, body); aerr != nil {
		return aerr
	}
	body["name"], body["state"] = p.name(), "ACTIVE"
	raw, err := json.Marshal(body)
	if err != nil {
		return internalError(err)
	}
	s.poolMu.Lock()
	defer s.poolMu.Unlock()
	if s.store.Exists(p.name()) { // a deleted one keeps its name
		return errorf(http.StatusConflict, "alreadyExists", "ALREADY_EXISTS", "Requested entity already exists: %s", p.name())
	}
	s.store.Put(&core.Resource{Cloud: "gcp", ID: p.name(), Type: p.kind(), Name: *id, Location: "global", ParentID: parent, Body: raw})
	return s.answerPool(w, p, body)
}

func (s *Server) listPools(w http.ResponseWriter, r *http.Request, p poolPath) *apiError {
	field, parent := "workloadIdentityPools", poolParent
	if p.providers {
		if _, aerr := s.loadPool(p.name()); aerr != nil {
			return aerr
		}
		field, parent = "workloadIdentityPoolProviders", p.name()+"/providers/"
	}
	q := r.URL.Query()
	var entries []listEntry
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == p.kind() && strings.HasPrefix(r.ID, parent) }) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) == nil && (body["state"] == "ACTIVE" || q.Get("showDeleted") == "true") {
			entries = append(entries, listEntry{key: res.ID, meta: body})
		}
	}
	page, next, aerr := objectPage(entries, q.Get("pageSize"), q.Get("pageToken"))
	if aerr != nil {
		return aerr
	}
	items := []any{}
	for _, e := range page {
		items = append(items, e.meta)
	}
	out := map[string]any{field: items}
	if next != "" {
		out["nextPageToken"] = next
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) patchIdentityPool(w http.ResponseWriter, r *http.Request, p poolPath) *apiError {
	var patch map[string]any
	if err := readJSON(r, &patch); err != nil {
		return badRequest("%v", err)
	}
	mask := strings.Split(r.URL.Query().Get("updateMask"), ",")
	allowed := []string{"displayName", "description", "disabled"}
	if p.providers {
		allowed = append(allowed, "attributeMapping", "attributeCondition", "oidc", "oidc.issuerUri", "oidc.allowedAudiences", "oidc.jwksJson")
	}
	var refused *apiError
	var changed map[string]any
	err := s.store.Update(p.name(), func(body map[string]any) error {
		next := cloneMap(body)
		for _, field := range mask {
			if !contains(allowed, field) {
				refused = badRequest("Invalid updateMask %q: a field to update is one of %s", strings.Join(mask, ","), strings.Join(allowed, ", "))
				return errRefused
			}
			from, to := patch, next
			if top, inner, nested := strings.Cut(field, "."); nested {
				from, field = mapOf(patch[top]), inner
				to = cloneMap(mapOf(next[top]))
				next[top] = to
			}
			delete(to, field)
			if from[field] != nil {
				to[field] = from[field]
			}
		}
		if refused = settlePool(p, next); refused != nil {
			return errRefused
		}
		for k := range body {
			delete(body, k)
		}
		for k, v := range next {
			body[k] = v
		}
		changed = next
		return nil
	})
	if refused != nil {
		return refused
	}
	if errors.Is(err, core.ErrNotFound) {
		return notFound("Requested entity was not found: %s", p.name())
	}
	if err != nil {
		return internalError(err)
	}
	return s.answerPool(w, p, changed)
}

// errRefused leaves the store as it was.
var errRefused = errors.New("refused")

// setPoolDeleted deletes or brings back. A deleted one is kept for thirty days
// and keeps its name.
func (s *Server) setPoolDeleted(w http.ResponseWriter, p poolPath, deleted bool) *apiError {
	was, state := "DELETED", "ACTIVE"
	if deleted {
		was, state = state, was
	}
	wrong := false
	var changed map[string]any
	err := s.store.Update(p.name(), func(body map[string]any) error {
		if wrong = body["state"] != was; wrong {
			return nil
		}
		body["state"] = state
		delete(body, "expireTime")
		if deleted {
			body["expireTime"] = time.Now().Add(poolKept).UTC().Format(time.RFC3339)
		}
		changed = cloneMap(body)
		return nil
	})
	switch {
	case errors.Is(err, core.ErrNotFound):
		return notFound("Requested entity was not found: %s", p.name())
	case err != nil:
		return internalError(err)
	case wrong:
		return errorf(http.StatusBadRequest, "failedPrecondition", "FAILED_PRECONDITION", "%s is %s already", p.name(), state)
	}
	return s.answerPool(w, p, changed)
}

func (s *Server) sweepPools(now time.Time) {
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == TypePool || r.Type == TypeProvider }) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) != nil {
			continue
		}
		if at, ok := parsedTime(body["expireTime"]); ok && !now.Before(at) {
			_, _ = s.store.Delete(res.ID)
		}
	}
}

var attributeKey = regexp.MustCompile(`^(google\.subject|google\.groups|attribute\.[a-z0-9_]{1,90})$`)

// settlePool refuses a pool or a provider Google refuses, or Nimbus cannot
// serve.
func settlePool(p poolPath, body map[string]any) *apiError {
	if len(str(body["displayName"])) > 32 || len(str(body["description"])) > 256 {
		return badRequest("A displayName has at most 32 characters and a description at most 256")
	}
	if !p.providers {
		if mode := str(body["mode"]); mode != "" && mode != "FEDERATION_ONLY" {
			return badRequest("Nimbus does not serve pools in mode %s, only FEDERATION_ONLY", mode)
		}
		return refuseSettings(body, "workload identity pool", "inlineCertificateIssuanceConfig", "inlineTrustConfig")
	}
	if aerr := refuseSettings(body, "workload identity pool provider; it serves OpenID Connect ones", "aws", "saml", "x509"); aerr != nil {
		return aerr
	}
	oidc := mapOf(body["oidc"])
	issuer, err := url.Parse(str(oidc["issuerUri"]))
	if err != nil || issuer.Scheme != "https" || issuer.Host == "" || issuer.RawQuery != "" || issuer.Fragment != "" {
		return badRequest("A provider needs an oidc.issuerUri that is an https URL")
	}
	audiences := stringList(oidc["allowedAudiences"])
	if len(audiences) > 10 {
		return badRequest("A provider has at most 10 allowedAudiences")
	}
	for _, a := range audiences {
		if a == "" || len(a) > 256 {
			return badRequest("An allowed audience has 1 to 256 characters")
		}
	}
	if keys := str(oidc["jwksJson"]); keys != "" {
		if _, err := readKeySet([]byte(keys)); err != nil {
			return badRequest("Invalid oidc.jwksJson: %v", err)
		}
	}
	mapping := mapOf(body["attributeMapping"])
	if str(mapping["google.subject"]) == "" {
		return badRequest("The attribute mapping must map google.subject")
	}
	if len(mapping) > 52 {
		return badRequest("An attribute mapping has at most 50 custom attributes")
	}
	for key, raw := range mapping {
		source := str(raw)
		if !attributeKey.MatchString(key) {
			return badRequest("Invalid attribute %q: it is google.subject, google.groups or attribute.{name}, with a name of [a-z0-9_]", key)
		}
		if _, err := cel.ParseDynamic(source, "assertion"); err != nil || len(source) > 2048 {
			return badRequest("Invalid mapping of %s: %v", key, orErr(err, "it has more than 2048 characters"))
		}
	}
	if source := str(body["attributeCondition"]); source != "" {
		if _, err := cel.ParseDynamic(source, "assertion", "google", "attribute"); err != nil || len(source) > 4096 {
			return badRequest("Invalid attributeCondition: %v", orErr(err, "it has more than 4096 characters"))
		}
	}
	return nil
}

func orErr(err error, otherwise string) error {
	if err != nil {
		return err
	}
	return errors.New(otherwise)
}

// --- who a federated token speaks for ---------------------------------------

// federatedCaller is a federated identity as the policies' code passes a
// caller around: the principal, and after it, a line each, every principalSet
// it is in. They come from the token, so two tokens of one subject may differ.
func federatedCaller(pool, subject string, groups []string, attributes map[string]string) string {
	root := poolRoot + pool
	names := []string{"principal:" + root + "/subject/" + subject, "principalSet:" + root + "/*"}
	for _, g := range groups {
		names = append(names, "principalSet:"+root+"/group/"+g)
	}
	for k, v := range attributes {
		names = append(names, "principalSet:"+root+"/attribute."+k+"/"+v)
	}
	return strings.Join(names, "\n")
}

// shownCaller is a caller for a person to read: without its sets.
func shownCaller(caller string) string {
	name, _, _ := strings.Cut(caller, "\n")
	return name
}

// poolWorks reports whether the pool a caller comes from still vouches for
// it. One that is deleted or disabled stops the tokens already given out, and
// starts them again when it is back.
func (s *Server) poolWorks(caller string) bool {
	rest, federated := strings.CutPrefix(shownCaller(caller), "principal:"+poolRoot)
	if !federated {
		return true
	}
	pool, _, _ := strings.Cut(rest, "/")
	if pool == s.workloadPool() {
		return true // GKE's own (gke_identity.go)
	}
	body, aerr := s.loadPool(poolParent + pool)
	return aerr == nil && body["state"] == "ACTIVE" && body["disabled"] != true
}
