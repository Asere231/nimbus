package gcp

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Cloud Run: a container image served over HTTP, for real.
//
// The container is the shared run engine (internal/engines/run): Nimbus
// pulls the image, starts it with PORT set and proxies every request
// through to it, so the response a client gets is the one the image really
// produced. Nothing of the application is emulated.
//
// Three measured facts shape this file.
//
//   - **Create is a POST with the name in a QUERY PARAMETER**:
//     `POST /v2/projects/{p}/locations/{l}/services?serviceId=hello`, and
//     the body carries no name at all. Compute posts the name in the body;
//     Pub/Sub PUTs to the name's own URL. Three conventions, one cloud.
//
//   - **The provider polls the OPERATION, not the service.** This is the
//     exact opposite of GKE, measured the same way: a create whose
//     operation said `done: true` was accepted at once and the service's
//     own `reconciling: true` was never read; an operation without `done`
//     was polled four times, ten seconds apart, until it finished. So the
//     operation must stay unfinished until the container is actually
//     listening -- otherwise Terraform reports a service as ready while
//     nothing answers it.
//
//   - **`uri` is what everything else uses to reach the service**, and it
//     has to be stable. A container's host port changes every time it
//     starts, so `uri` points at Nimbus, which proxies; see run_proxy.go.
//     This is the same reasoning as the AKS kubeconfig and the stable
//     etag: anything a client stores and re-reads must not move.

const (
	TypeRunService  = "run.googleapis.com/Service"
	TypeRunRevision = "run.googleapis.com/Revision"
)

const (
	serviceTypeURL  = "type.googleapis.com/google.cloud.run.v2.Service"
	metadataTypeURL = "type.googleapis.com/google.cloud.run.v2.Service"
)

func (s *Server) serviceName(location, name string) string {
	return "projects/" + s.cfg.ProjectID + "/locations/" + location + "/services/" + name
}

func (s *Server) revisionName(location, service, revision string) string {
	return s.serviceName(location, service) + "/revisions/" + revision
}

// serveRun routes the Admin v2 API:
// /v2/projects/{p}/locations/{l}/{services|operations}/...
func (s *Server) serveRun(w http.ResponseWriter, r *http.Request, parts []string) string {
	if len(parts) < 5 {
		writeError(w, notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path))
		return "run: unrecognised path"
	}
	location := parts[4]
	rest := parts[5:]
	if len(rest) == 0 {
		writeError(w, notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path))
		return "run: unrecognised path"
	}

	var e *apiError
	switch {
	case rest[0] == "operations" && len(rest) == 2 && r.Method == http.MethodGet:
		return s.getLRO(w, "projects/"+s.cfg.ProjectID+"/locations/"+location+"/operations/"+rest[1])

	case rest[0] == "jobs":
		e = s.serveJobs(w, r, location, rest[1:])

	case rest[0] != "services":
		e = notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)

	case len(rest) == 1 && r.Method == http.MethodPost:
		e = s.createService(w, r, location)
	case len(rest) == 1 && r.Method == http.MethodGet:
		e = s.listServices(w, location)

	default:
		name, verb := trimVerb(rest[1])
		switch {
		case verb != "":
			e = s.serviceVerb(w, r, location, name, verb)
		case len(rest) == 2 && r.Method == http.MethodGet:
			e = s.getService(w, location, name)
		case len(rest) == 2 && r.Method == http.MethodPatch:
			e = s.patchService(w, r, location, name)
		case len(rest) == 2 && r.Method == http.MethodDelete:
			e = s.deleteService(w, location, name)
		case len(rest) == 3 && rest[2] == "revisions" && r.Method == http.MethodGet:
			e = s.listRevisions(w, location, name)
		case len(rest) == 4 && rest[2] == "revisions" && r.Method == http.MethodGet:
			e = s.getRevision(w, location, name, rest[3])
		case len(rest) == 4 && rest[2] == "revisions" && r.Method == http.MethodDelete:
			e = s.deleteRevision(w, location, name, rest[3])
		default:
			e = notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
		}
	}
	if e != nil {
		writeError(w, e)
		return "run " + r.Method + ": " + e.Code
	}
	return ""
}

func (s *Server) loadService(location, name string) (map[string]any, *apiError) {
	res, err := s.store.Get(s.serviceName(location, name))
	if err != nil || res.Type != TypeRunService {
		return nil, notFound("Resource 'projects/%s/locations/%s/services/%s' was not found",
			s.cfg.ProjectID, location, name)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		return nil, internalError(err)
	}
	return body, nil
}

func (s *Server) saveService(location string, body map[string]any) *apiError {
	name := lastSegment(str(body["name"]))
	raw, err := json.Marshal(body)
	if err != nil {
		return internalError(err)
	}
	s.store.Put(&core.Resource{
		Cloud: "gcp", ID: s.serviceName(location, name), Type: TypeRunService,
		Name: name, ParentID: s.projectSelfLink(), Location: location,
		Backing: "real", Body: raw,
	})
	return nil
}

func (s *Server) createService(w http.ResponseWriter, r *http.Request, location string) *apiError {
	name := r.URL.Query().Get("serviceId")
	if name == "" {
		return badRequest("the serviceId query parameter is required")
	}
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	_, op, aerr := s.newService(r, location, name, body, r.URL.Query().Get("validateOnly") == "true")
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, op)
	return nil
}

// newService makes a service and begins its first deploy. With dry it only
// says whether it could.
func (s *Server) newService(r *http.Request, location, name string, body map[string]any, dry bool) (map[string]any, *lro, *apiError) {
	if body == nil {
		body = map[string]any{}
	}
	s.runWrites.Lock()
	defer s.runWrites.Unlock()
	if s.store.Exists(s.serviceName(location, name)) {
		return nil, nil, alreadyExists("service "+name, s.cfg.ProjectID)
	}
	if aerr := s.mayDeployTemplate(r, mapOf(body["template"]), location); aerr != nil {
		return nil, nil, aerr
	}
	for _, k := range servingFields {
		delete(body, k)
	}
	for _, k := range []string{"createTime", "latestCreatedRevision"} {
		delete(body, k)
	}
	if _, aerr := s.settleService(body, "", nil, location, name, 1); aerr != nil {
		return nil, nil, aerr
	}
	if dry {
		op := s.newLRO(location, metadataTypeURL, true)
		return body, op, nil
	}
	if aerr := s.saveService(location, body); aerr != nil {
		return nil, nil, aerr
	}
	if aerr := s.putRevision(location, name, body); aerr != nil {
		return nil, nil, aerr
	}
	// Unfinished on purpose: the provider polls this, and marking it done
	// before the container answers would report a service as ready while
	// nothing is listening.
	op := s.newLRO(location, metadataTypeURL, false)
	s.background(func() { s.provisionService(location, name, op.Name) })
	return body, op, nil
}

// mayDeployTemplate is what a template needs besides the permission to write
// the service: to act as its service account, and Cloud Run to use its key.
func (s *Server) mayDeployTemplate(r *http.Request, tmpl map[string]any, location string) *apiError {
	if email := str(tmpl["serviceAccount"]); email != "" {
		if aerr := s.mayAlso(r, "iam.serviceAccounts.actAs", email); aerr != nil {
			return aerr
		}
	}
	if key := str(tmpl["encryptionKey"]); key != "" {
		if _, aerr := s.sealingVersion(key, location, runAgent()); aerr != nil {
			return aerr
		}
	}
	return nil
}

// runAgent is the account Cloud Run itself uses.
func runAgent() string {
	return "service-" + DefaultProjectNumber + "@serverless-robot-prod.iam.gserviceaccount.com"
}

// templateKey is a service's template, to compare. A name given to the
// revision is not part of what the revision is.
func templateKey(body map[string]any) string {
	tmpl := cloneMap(mapOf(body["template"]))
	delete(tmpl, "revision")
	raw, _ := json.Marshal([]any{tmpl, mapOf(body[knativeField])["template"]})
	return string(raw)
}

// settleService checks a service as it is about to be stored and fills in the
// rest. before is templateKey of what is stored now, "" for nothing, and
// revisions is templateKey of each revision there is, by name. It reports
// whether there is a new revision: only a change to the template makes one.
func (s *Server) settleService(body map[string]any, before string, revisions map[string]string, location, name string, generation int) (bool, *apiError) {
	if aerr := s.checkService(body, name); aerr != nil {
		return false, aerr
	}
	tmpl := mapOf(body["template"])
	if tmpl == nil {
		tmpl = map[string]any{}
	}
	if aerr := s.settleTemplate(tmpl); aerr != nil {
		return false, aerr
	}
	latest, asked, key := lastSegment(str(body["latestCreatedRevision"])), str(tmpl["revision"]), templateKey(body)
	isNew := latest == "" || key != before || asked != "" && asked != latest
	if isNew {
		latest = asked
		if latest == "" {
			latest = revisionID(name, generation)
		} else if !strings.HasPrefix(latest, name+"-") || !revisionNamed.MatchString(latest) {
			return false, badRequest("Invalid revision name %q: it is lowercase, begins with %q and has at most 63 characters", latest, name+"-")
		}
		if other, taken := revisions[latest]; taken {
			if other != key {
				return false, errorf(http.StatusConflict, "alreadyExists", "ALREADY_EXISTS",
					"Revision named '%s' with different configuration already exists.", latest)
			}
			isNew = false
		}
	}
	// At SUBMIT time, before anything is stored: found out while deploying, a
	// bad split would be accepted with a 200.
	if aerr := s.checkTraffic(body, latest); aerr != nil {
		return false, aerr
	}
	s.fillService(body, location, name, generation, latest)
	return isNew, nil
}

var revisionNamed = regexp.MustCompile(`^[a-z][-a-z0-9]{0,61}[a-z0-9]$`)

// fillService adds everything a client reads back.
func (s *Server) fillService(body map[string]any, location, name string, generation int, revision string) {
	resourceName := s.serviceName(location, name)
	body["name"] = resourceName
	body["uid"] = orDefault(body["uid"], hexID(32))
	// Numbers travel as decimal STRINGS in these APIs; a JSON number
	// lands in a client's string field as the zero value, silently.
	body["generation"] = numberOf(generation)
	body["uri"], body["urls"] = s.serviceURI(name), []any{s.serviceURI(name)}
	if body["defaultUriDisabled"] == true {
		body["uri"], body["urls"] = "", []any{}
	}
	body["createTime"] = orDefault(body["createTime"], timestamp())
	body["updateTime"] = timestamp()
	body["creator"] = "nimbus@nimbus.localhost"
	body["lastModifier"] = "nimbus@nimbus.localhost"
	body["launchStage"] = orDefault(body["launchStage"], "GA")
	body["ingress"] = orDefault(body["ingress"], ingressAll)
	body["etag"] = etagOf(resourceName + "@" + numberOf(generation))
	body["latestCreatedRevision"] = s.revisionName(location, name, revision)
	if traffic, _ := body["traffic"].([]any); len(traffic) == 0 {
		body["traffic"] = []any{map[string]any{
			"type": "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST", "percent": 100,
		}}
	}
	// What is serving -- trafficStatuses, latestReadyRevision and
	// observedGeneration -- is not written here: a write asks, and
	// provisionService says when it is so. Until then the service is
	// RECONCILING, on a redeploy as well as a create. See run_takeover.go.
	body["terminalCondition"] = map[string]any{
		"type": "Ready", "state": "CONDITION_RECONCILING",
		"lastTransitionTime": timestamp(),
	}
	body["reconciling"] = true
	body["conditions"] = []any{}
}

// revisionID is Cloud Run's own naming: {service}-{generation}-{suffix}.
// Derived from the service and the generation so it is the same on every
// read, rather than random -- the rule that keeps a plan clean.
func revisionID(service string, generation int) string {
	return service + "-" + pad5(generation) + "-" + hexID(3)
}

func pad5(n int) string {
	s := numberOf(n)
	for len(s) < 5 {
		s = "0" + s
	}
	return s
}

func (s *Server) getService(w http.ResponseWriter, location, name string) *apiError {
	body, aerr := s.loadService(location, name)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, dropPrivate(body))
	return nil
}

func (s *Server) listServices(w http.ResponseWriter, location string) *apiError {
	out := []any{}
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Type == TypeRunService && (location == "-" || r.Location == location)
	}) {
		var body map[string]any
		if err := json.Unmarshal(res.Body, &body); err == nil {
			out = append(out, dropPrivate(body))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": out})
	return nil
}

// patchService redeploys.
func (s *Server) patchService(w http.ResponseWriter, r *http.Request, location, name string) *apiError {
	var patch map[string]any
	if err := readJSON(r, &patch); err != nil {
		return badRequest("%v", err)
	}
	q := r.URL.Query()
	dry := q.Get("validateOnly") == "true"
	if q.Get("allowMissing") == "true" && !s.store.Exists(s.serviceName(location, name)) {
		_, op, aerr := s.newService(r, location, name, patch, dry)
		if aerr == nil {
			writeJSON(w, http.StatusOK, op)
		}
		return aerr
	}
	mask := maskFields(q.Get("updateMask"))
	var tmpl map[string]any
	if mask.allows("template") {
		tmpl = mapOf(patch["template"])
	}
	_, op, aerr := s.changeService(r, location, name, str(patch["etag"]), tmpl, dry, func(body map[string]any) {
		for k, v := range patch {
			if k != "name" && k != "uid" && k != "createTime" && k != "latestCreatedRevision" && mask.allows(k) && !servingField(k) {
				body[k] = v
			}
		}
	})
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, op)
	return nil
}

// changeService writes a service that is there, and begins its deploy. etag is
// the version the caller read, "" for any, and tmpl the template it sends, nil
// for none.
func (s *Server) changeService(r *http.Request, location, name, etag string, tmpl map[string]any, dry bool, change func(body map[string]any)) (map[string]any, *lro, *apiError) {
	if _, aerr := s.loadService(location, name); aerr != nil {
		return nil, nil, aerr
	}
	if aerr := s.mayDeployTemplate(r, tmpl, location); aerr != nil {
		return nil, nil, aerr
	}
	s.runWrites.Lock()
	defer s.runWrites.Unlock()
	revisions := map[string]string{}
	parent := s.serviceName(location, name)
	for _, rev := range s.store.List(func(r *core.Resource) bool { return r.Type == TypeRunRevision && r.ParentID == parent }) {
		var body map[string]any
		_ = json.Unmarshal(rev.Body, &body)
		revisions[rev.Name] = str(body["nimbusTemplate"])
	}
	var current map[string]any
	var refused *apiError
	isNew := false
	// Under the store's lock. A rollout still finishing writes what is
	// serving into this same body, and a write that had read it earlier would
	// put back a revision whose container has gone.
	err := s.store.Update(parent, func(body map[string]any) error {
		if etag != "" && etag != str(body["etag"]) {
			refused = errorf(http.StatusConflict, "conflict", "ABORTED",
				"Conflict for resource '%s': version '%s' was specified but current version is '%s'.", name, etag, str(body["etag"]))
			return errNoChange
		}
		before := templateKey(body)
		change(body)
		if isNew, refused = s.settleService(body, before, revisions, location, name, atoiOr(str(body["generation"]), 1)+1); refused != nil {
			return errNoChange
		}
		current = cloneMap(body)
		if dry {
			return errNoChange
		}
		return nil
	})
	switch {
	case refused != nil:
		return nil, nil, refused
	case dry && current != nil:
		return current, s.newLRO(location, metadataTypeURL, true), nil
	case err != nil:
		_, aerr := s.loadService(location, name)
		if aerr == nil {
			aerr = internalError(err)
		}
		return nil, nil, aerr
	}
	if isNew {
		if aerr := s.putRevision(location, name, current); aerr != nil {
			return nil, nil, aerr
		}
	}
	op := s.newLRO(location, metadataTypeURL, false)
	s.background(func() { s.provisionService(location, name, op.Name) })
	return current, op, nil
}

func (s *Server) deleteService(w http.ResponseWriter, location, name string) *apiError {
	id := s.serviceName(location, name)
	body, aerr := s.loadService(location, name)
	if aerr != nil {
		return aerr
	}
	s.deleteRunning(id)

	// Delete is long-running too, and finished by the time it answers --
	// the container is already gone. Done immediately is honest here,
	// where it would not have been for the create.
	op := s.newLRO(location, metadataTypeURL, true)
	s.lros.finish(op.Name, serviceTypeURL, dropPrivate(body))
	writeJSON(w, http.StatusOK, op)
	return nil
}

// serviceVerb handles the IAM calls on a service, which is how a config
// makes one publicly invocable. Recorded, never enforced: nothing here
// refuses a request for lacking a role, exactly as Azure RBAC and AWS IAM
// do not. A local apply cannot prove a deployment's permissions are right.
func (s *Server) serviceVerb(w http.ResponseWriter, r *http.Request, location, name, verb string) *apiError {
	place := resourcePolicyPlace(s.serviceName(location, name))
	if _, aerr := s.loadService(location, name); aerr != nil {
		// A function's URL is guarded by the Cloud Run service underneath it,
		// which Nimbus keeps as the function itself.
		_, missing := s.loadFunction(location, name)
		switch {
		case missing != nil && verb == "testIamPermissions":
			// gcloud run deploy asks this about a service it is about to
			// make, and gives up on a 404: what the project grants decides.
		case missing != nil:
			return aerr
		}
		place = policyPlace{id: s.functionName(location, name), field: runPolicyField}
	}
	if aerr, ok := s.serveIAMVerb(w, r, place, name, verb); ok {
		return aerr
	}
	return notFound("Nimbus does not emulate the Cloud Run %s verb yet", verb)
}

// numberOf writes an int the way these APIs do: as a decimal string.
func numberOf(n int) string {
	return strings.TrimSpace(sprintf("%d", n))
}
