package gcp

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// `gcloud run` does not speak the Cloud Run Admin API.
//
// This was measured, not expected. The Terraform provider uses
// `/v2/projects/{p}/locations/{l}/services`; gcloud asks for
//
//	GET /apis/serving.knative.dev/v1/namespaces/{project}/services
//
// which is the KNATIVE API -- Kubernetes-shaped, with apiVersion, kind,
// metadata, spec and status, and the project standing in for a namespace.
//
// A second surprise came with it: **gcloud prefixes the REGION onto the
// HOST**, because real Cloud Run's endpoint is
// `https://us-central1-run.googleapis.com`. So the override has to be a name,
//
//	api_endpoint_overrides/run = http://run.nimbus.localhost:4703/
//
// which becomes `us-central1-run.nimbus.localhost:4703`, resolves to this
// machine, and is also the only thing in such a request that says the region.
//
// The service is one thing, stored as the Admin API has it. This file turns
// the one shape into the other. In v1 whatever Kubernetes has no field for is
// an ANNOTATION, and the v2 reference says each of those "now have a
// corresponding field"; one that Nimbus has no use for is kept as it came, in
// knativeField, and given back.

const knativeField = "nimbusKnative"

const (
	runNS     = "run.googleapis.com/"
	servingNS = "serving.knative.dev/"
	scalingNS = "autoscaling.knative.dev/"
)

// knativeRegion is the region in the host, "" for a host without one.
func knativeRegion(r *http.Request) string {
	region, _, ok := strings.Cut(hostOf(r), "-run.")
	if !ok {
		return ""
	}
	return region
}

// serveKnative answers gcloud's view of Cloud Run.
func (s *Server) serveKnative(w http.ResponseWriter, r *http.Request, parts []string) string {
	// parts: apis serving.knative.dev v1 namespaces {project} {collection} [{name}]
	if len(parts) < 6 || len(parts) > 7 || parts[3] != "namespaces" {
		writeError(w, notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path))
		return "knative: unrecognised path"
	}
	collection, name := parts[5], partAt(parts, 6)
	var aerr *apiError
	switch {
	case collection == "services" && name == "" && r.Method == http.MethodPost:
		aerr = s.knativeCreate(w, r)
	case collection == "services" && name != "" && r.Method == http.MethodPut:
		aerr = s.knativeReplace(w, r, name)
	case (collection == "services" || collection == "revisions") && name != "" && r.Method == http.MethodDelete:
		aerr = s.knativeDelete(w, r, collection, name)
	case r.Method != http.MethodGet:
		aerr = errorf(http.StatusMethodNotAllowed, "methodNotAllowed", "UNIMPLEMENTED",
			"Nimbus does not serve %s on the Knative collection %s", r.Method, collection)
	case collection == "services" && name == "":
		return s.knativeList(w, r, TypeRunService, "Service")
	case collection == "services":
		return s.knativeGet(w, r, TypeRunService, "Service", name)
	case collection == "revisions" && name == "":
		return s.knativeList(w, r, TypeRunRevision, "Revision")
	case collection == "revisions":
		return s.knativeGet(w, r, TypeRunRevision, "Revision", name)
	case collection == "configurations" || collection == "routes":
		// Collections gcloud may ask for that Nimbus does not model.
		// An empty list rather than a 404: an unimplemented sub-resource
		// that fails is read by a client as something else entirely --
		// the lesson Cloud Storage's anywhereCaches taught in Milestone 9.
		writeJSON(w, http.StatusOK, map[string]any{
			"apiVersion": "serving.knative.dev/v1", "kind": "List", "items": []any{}})
	default:
		aerr = notFound("Nimbus does not emulate the Knative %s collection yet", collection)
	}
	if aerr != nil {
		writeError(w, aerr)
		return "knative " + r.Method + ": " + aerr.Code
	}
	return ""
}

// knativeFind is the resource a request means: by name, and by the region of
// its host.
func (s *Server) knativeFind(r *http.Request, resourceType, name string) *core.Resource {
	region := knativeRegion(r)
	for _, res := range s.store.List(func(o *core.Resource) bool {
		return o.Type == resourceType && (name == "" || o.Name == name) && (region == "" || o.Location == region)
	}) {
		return res
	}
	return nil
}

func (s *Server) knativeList(w http.ResponseWriter, r *http.Request, resourceType, kind string) string {
	region := knativeRegion(r)
	items := []any{}
	for _, res := range s.store.List(func(o *core.Resource) bool {
		return o.Type == resourceType && (region == "" || o.Location == region)
	}) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) != nil {
			continue
		}
		item := s.toKnative(body, kind, res)
		if labelsMatch(stringMap(mapOf(item["metadata"])["labels"]), r.URL.Query().Get("labelSelector")) {
			items = append(items, item)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apiVersion": "serving.knative.dev/v1",
		"kind":       kind + "List",
		"metadata":   map[string]any{},
		"items":      items,
	})
	return ""
}

// labelsMatch reads a Kubernetes selector: a=b, a!=b, a in (b,c),
// a notin (b,c), a and !a, all of them.
func labelsMatch(labels map[string]string, selector string) bool {
	depth := 0
	terms := strings.FieldsFunc(selector, func(c rune) bool {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		}
		return c == ',' && depth == 0
	})
	for _, term := range terms {
		if key, set, ok := strings.Cut(strings.TrimSuffix(strings.TrimSpace(term), ")"), "("); ok {
			words := strings.Fields(key)
			if len(words) != 2 {
				return false
			}
			have, there := labels[words[0]]
			in := there && slices.ContainsFunc(strings.Split(set, ","), func(v string) bool { return strings.TrimSpace(v) == have })
			if in != (words[1] == "in") {
				return false
			}
			continue
		}
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		if k, v, ok := strings.Cut(term, "!="); ok {
			if labels[strings.TrimSpace(k)] == strings.TrimSpace(v) {
				return false
			}
			continue
		}
		if k, v, ok := strings.Cut(term, "="); ok {
			if labels[strings.TrimSpace(k)] != strings.TrimSpace(strings.TrimPrefix(v, "=")) {
				return false
			}
			continue
		}
		absent := strings.HasPrefix(term, "!")
		if _, has := labels[strings.TrimPrefix(term, "!")]; has == absent {
			return false
		}
	}
	return true
}

func (s *Server) knativeGet(w http.ResponseWriter, r *http.Request, resourceType, kind, name string) string {
	var body map[string]any
	res := s.knativeFind(r, resourceType, name)
	if res == nil || json.Unmarshal(res.Body, &body) != nil {
		writeError(w, notFound("%s %q not found", kind, name))
		return "knative: no such " + kind
	}
	writeJSON(w, http.StatusOK, s.toKnative(body, kind, res))
	return ""
}

func (s *Server) knativeDelete(w http.ResponseWriter, r *http.Request, collection, name string) *apiError {
	kind, resourceType := "Service", TypeRunService
	if collection == "revisions" {
		kind, resourceType = "Revision", TypeRunRevision
	}
	res := s.knativeFind(r, resourceType, name)
	if res == nil {
		return notFound("%s %q not found", kind, name)
	}
	if kind == "Service" {
		s.deleteRunning(res.ID)
	} else if aerr := s.removeRevision(res.Location, lastSegment(res.ParentID), name); aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, map[string]any{"apiVersion": "v1", "kind": "Status", "status": "Success",
		"details": map[string]any{"name": name, "kind": strings.ToLower(kind) + "s"}})
	return nil
}

func (s *Server) knativeCreate(w http.ResponseWriter, r *http.Request) *apiError {
	doc, name, body, aerr := s.readKnative(r)
	if aerr != nil {
		return aerr
	}
	_ = doc
	region := orDefaultString(knativeRegion(r), s.cfg.Region)
	made, _, aerr := s.newService(r, region, name, body, isDryRun(r))
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.toKnative(asRead(made), "Service", &core.Resource{Name: name, Location: region}))
	return nil
}

// isDryRun is Kubernetes' ?dryRun=all.
func isDryRun(r *http.Request) bool { return r.URL.Query().Get("dryRun") == "all" }

// asRead is a document as it would be read back, its numbers included.
func asRead(body map[string]any) map[string]any {
	raw, _ := json.Marshal(body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func (s *Server) knativeReplace(w http.ResponseWriter, r *http.Request, name string) *apiError {
	doc, named, body, aerr := s.readKnative(r)
	if aerr != nil {
		return aerr
	}
	if named != name {
		return badRequest("metadata.name is %q and the URL says %q", named, name)
	}
	res := s.knativeFind(r, TypeRunService, name)
	if res == nil {
		return notFound("Service %q not found", name)
	}
	version := str(mapOf(doc["metadata"])["resourceVersion"])
	now, _, aerr := s.changeService(r, res.Location, name, version, mapOf(body["template"]), isDryRun(r), func(stored map[string]any) {
		// All that a client writes is in the document, or is not wanted.
		for _, k := range []string{"template", "traffic", "scaling", "ingress", "labels", "annotations", "description", "customAudiences",
			"invokerIamDisabled", "defaultUriDisabled", "launchStage", "client", "clientVersion", "binaryAuthorization", "iapEnabled", knativeField} {
			delete(stored, k)
		}
		for k, v := range body {
			stored[k] = v
		}
	})
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.toKnative(asRead(now), "Service", res))
	return nil
}

// --- from Knative ----------------------------------------------------------------

var ingressNames = map[string]string{
	"all": ingressAll, "internal": ingressInternal, "internal-and-cloud-load-balancing": ingressBalancer, "none": "INGRESS_TRAFFIC_NONE",
}

var environments = map[string]string{"gen1": "EXECUTION_ENVIRONMENT_GEN1", "gen2": "EXECUTION_ENVIRONMENT_GEN2"}

// readKnative reads a Service document as the body the Admin API would have.
func (s *Server) readKnative(r *http.Request) (doc map[string]any, name string, body map[string]any, aerr *apiError) {
	if err := readJSON(r, &doc); err != nil {
		return nil, "", nil, badRequest("%v", err)
	}
	if str(doc["kind"]) != "Service" || str(doc["apiVersion"]) != "serving.knative.dev/v1" {
		return nil, "", nil, badRequest("it takes a Service of serving.knative.dev/v1")
	}
	meta, spec := mapOf(doc["metadata"]), mapOf(doc["spec"])
	if ns := str(meta["namespace"]); ns != "" && ns != s.cfg.ProjectID && ns != DefaultProjectNumber {
		return nil, "", nil, badRequest("metadata.namespace is %q, and the project is %s", ns, s.cfg.ProjectID)
	}
	body = map[string]any{}
	kept := map[string]any{}
	scaling := map[string]any{}
	notes := map[string]any{} // what no field takes
	own := map[string]any{}
	for k, v := range mapOf(meta["annotations"]) {
		value := str(v)
		switch k {
		case runNS + "ingress":
			if body["ingress"] = ingressNames[value]; body["ingress"] == "" {
				return nil, "", nil, badRequest("Invalid value %q for %s", value, k)
			}
		case runNS + "minScale":
			aerr = numberInto(scaling, "minInstanceCount", k, value)
		case runNS + "maxScale":
			aerr = numberInto(scaling, "maxInstanceCount", k, value)
		case runNS + "manualInstanceCount":
			aerr = numberInto(scaling, "manualInstanceCount", k, value)
		case runNS + "scalingMode":
			scaling["scalingMode"] = strings.ToUpper(value)
		case runNS + "description":
			body["description"] = value
		case runNS + "custom-audiences":
			var list []any
			if json.Unmarshal([]byte(value), &list) != nil {
				return nil, "", nil, badRequest("Invalid value for %s: it is a JSON list", k)
			}
			body["customAudiences"] = list
		case runNS + "default-url-disabled":
			body["defaultUriDisabled"] = value == "true"
		case runNS + "invoker-iam-disabled":
			body["invokerIamDisabled"] = value == "true"
		case runNS + "iap-enabled":
			body["iapEnabled"] = value == "true"
		case runNS + "binary-authorization":
			body["binaryAuthorization"] = map[string]any{"policy": value}
		case runNS + "launch-stage":
			body["launchStage"] = value
		case runNS + "client-name":
			body["client"] = value
		case runNS + "client-version":
			body["clientVersion"] = value
		case runNS + "ingress-status", runNS + "urls", runNS + "operation-id", servingNS + "creator", servingNS + "lastModifier", runNS + "lastUpdatedTime":
			// the server's own
		default:
			if ns, _, _ := strings.Cut(k, "/"); ns+"/" == runNS || ns+"/" == servingNS || ns+"/" == scalingNS {
				notes[k] = v
			} else {
				own[k] = v
			}
		}
		if aerr != nil {
			return nil, "", nil, aerr
		}
	}
	if len(own) > 0 {
		body["annotations"] = own
	}
	if len(scaling) > 0 {
		body["scaling"] = scaling
	}
	labels, reserved := splitLabels(meta["labels"])
	if len(labels) > 0 {
		body["labels"] = labels
	}
	kept["annotations"], kept["labels"] = notes, reserved
	tmpl, noted, aerr := templateFromKnative(mapOf(spec["template"]))
	if aerr != nil {
		return nil, "", nil, aerr
	}
	kept["template"] = noted
	body["template"], body[knativeField] = tmpl, kept
	if list, _ := spec["traffic"].([]any); len(list) > 0 {
		traffic := []any{}
		for _, item := range list {
			t := mapOf(item)
			target := map[string]any{"type": "TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION", "revision": str(t["revisionName"]), "percent": orDefault(t["percent"], 0.0)}
			if t["latestRevision"] == true || str(t["revisionName"]) == "" {
				target["type"] = "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST"
				delete(target, "revision")
			}
			if tag := str(t["tag"]); tag != "" {
				target["tag"] = tag
			}
			traffic = append(traffic, target)
		}
		body["traffic"] = traffic
	}
	return doc, str(meta["name"]), body, nil
}

// numberInto reads an annotation's number into a field; "default" clears it.
func numberInto(into map[string]any, field, key, value string) *apiError {
	n := atoiOr(value, -1)
	if n < 0 {
		return badRequest("Invalid value %q for %s: it is a whole number, 0 or more", value, key)
	}
	into[field] = float64(n)
	return nil
}

// splitLabels keeps a client's labels apart from Google's, which the Admin API
// refuses.
func splitLabels(v any) (own, reserved map[string]any) {
	own, reserved = map[string]any{}, map[string]any{}
	for k, v := range mapOf(v) {
		switch ns, _, _ := strings.Cut(k, "/"); {
		case k == "cloud.googleapis.com/location": // the server's own
		case slices.Contains([]string{"run.googleapis.com", "cloud.googleapis.com", "serving.knative.dev", "autoscaling.knative.dev", "client.knative.dev"}, ns):
			reserved[k] = v
		default:
			own[k] = v
		}
	}
	return own, reserved
}

func templateFromKnative(doc map[string]any) (tmpl, kept map[string]any, aerr *apiError) {
	meta, spec := mapOf(doc["metadata"]), mapOf(doc["spec"])
	tmpl = map[string]any{}
	if name := str(meta["name"]); name != "" {
		tmpl["revision"] = name
	}
	labels, reserved := splitLabels(meta["labels"])
	if len(labels) > 0 {
		tmpl["labels"] = labels
	}
	containers, _ := spec["containers"].([]any)
	list := []any{}
	for _, item := range containers {
		c := cloneMap(mapOf(item))
		env, _ := c["env"].([]any)
		for i, e := range env {
			if from := mapOf(e)["valueFrom"]; from != nil {
				env[i] = map[string]any{"name": mapOf(e)["name"], "valueSource": from}
			}
		}
		resources := cloneMap(mapOf(c["resources"]))
		if resources == nil {
			resources = map[string]any{}
		}
		delete(resources, "requests")
		resources["cpuIdle"] = true
		c["resources"] = resources
		delete(c, "imagePullPolicy")
		list = append(list, c)
	}
	tmpl["containers"] = list
	at := ingressContainer(containersOf(tmpl))
	scaling, vpc, notes, own := map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}
	for k, v := range mapOf(meta["annotations"]) {
		value := str(v)
		switch k {
		case scalingNS + "minScale":
			aerr = numberInto(scaling, "minInstanceCount", k, value)
		case scalingNS + "maxScale":
			aerr = numberInto(scaling, "maxInstanceCount", k, value)
		case runNS + "scaling-concurrency-target", runNS + "scaling-cpu-target":
			var n float64
			if json.Unmarshal([]byte(value), &n) != nil {
				return nil, nil, badRequest("Invalid value %q for %s", value, k)
			}
			scaling[map[bool]string{true: "cpuUtilization", false: "concurrencyUtilization"}[strings.Contains(k, "cpu")]] = n
		case runNS + "cpu-throttling", runNS + "startup-cpu-boost":
			if at < len(list) {
				field := map[bool]string{true: "cpuIdle", false: "startupCpuBoost"}[strings.HasSuffix(k, "throttling")]
				mapOf(mapOf(list[at])["resources"])[field] = value == "true"
			}
		case runNS + "sessionAffinity":
			tmpl["sessionAffinity"] = value == "true"
		case runNS + "health-check-disabled":
			tmpl["healthCheckDisabled"] = value == "true"
		case runNS + "execution-environment":
			if tmpl["executionEnvironment"] = environments[value]; tmpl["executionEnvironment"] == "" {
				return nil, nil, badRequest("Invalid value %q for %s", value, k)
			}
		case runNS + "encryption-key":
			tmpl["encryptionKey"] = value
		case runNS + "vpc-access-connector":
			vpc["connector"] = value
		case runNS + "vpc-access-egress":
			vpc["egress"] = map[bool]string{true: "PRIVATE_RANGES_ONLY", false: "ALL_TRAFFIC"}[value == "private-ranges-only"]
		case runNS + "network-interfaces":
			var nets []any
			if json.Unmarshal([]byte(value), &nets) != nil {
				return nil, nil, badRequest("Invalid value for %s: it is a JSON list", k)
			}
			vpc["networkInterfaces"] = nets
		case runNS + "container-dependencies":
			var needs map[string][]any
			if json.Unmarshal([]byte(value), &needs) != nil {
				return nil, nil, badRequest("Invalid value for %s: it is a JSON map of lists", k)
			}
			for _, c := range list {
				if deps := needs[str(mapOf(c)["name"])]; len(deps) > 0 {
					mapOf(c)["dependsOn"] = deps
				}
			}
		case runNS + "cloudsql-instances":
			return nil, nil, badRequest("%s: Nimbus does not serve Cloud SQL", k)
		case runNS + "secrets":
			return nil, nil, badRequest("%s: Nimbus does not serve Secret Manager", k)
		case runNS + "client-name":
			tmpl["client"] = value
		case runNS + "client-version":
			tmpl["clientVersion"] = value
		default:
			if ns, _, _ := strings.Cut(k, "/"); ns+"/" == runNS || ns+"/" == servingNS || ns+"/" == scalingNS {
				notes[k] = v
			} else {
				own[k] = v
			}
		}
		if aerr != nil {
			return nil, nil, aerr
		}
	}
	for field, m := range map[string]map[string]any{"scaling": scaling, "vpcAccess": vpc, "annotations": own} {
		if len(m) > 0 {
			tmpl[field] = m
		}
	}
	if n, ok := spec["containerConcurrency"].(float64); ok {
		tmpl["maxInstanceRequestConcurrency"] = n
	}
	if n, ok := spec["timeoutSeconds"].(float64); ok {
		tmpl["timeout"] = asDecimal(n) + "s"
	}
	if email := str(spec["serviceAccountName"]); email != "" {
		tmpl["serviceAccount"] = email
	}
	if isSet(spec["nodeSelector"]) {
		tmpl["nodeSelector"] = spec["nodeSelector"]
	}
	if volumes, _ := spec["volumes"].([]any); len(volumes) > 0 {
		out := []any{}
		for _, item := range volumes {
			v := cloneMap(mapOf(item))
			if dir := mapOf(v["emptyDir"]); v["emptyDir"] != nil {
				dir = cloneMap(dir)
				if dir == nil {
					dir = map[string]any{}
				}
				if medium := str(dir["medium"]); medium != "" {
					dir["medium"] = strings.ToUpper(medium)
				}
				v["emptyDir"] = dir
			}
			if csi := mapOf(v["csi"]); csi != nil {
				delete(v, "csi")
				v["gcs"] = csi
			}
			out = append(out, v)
		}
		tmpl["volumes"] = out
	}
	return tmpl, map[string]any{"annotations": notes, "labels": reserved}, nil
}

// --- to Knative --------------------------------------------------------------------

func knativeStatus(state string) string {
	switch state {
	case "CONDITION_SUCCEEDED", "":
		return "True"
	case "CONDITION_FAILED":
		return "False"
	}
	return "Unknown"
}

// note writes an annotation, whose values are all text.
func note(into map[string]any, key string, v any) {
	switch v := v.(type) {
	case nil:
		return
	case bool:
		into[key] = map[bool]string{true: "true", false: "false"}[v]
	case string:
		if v != "" {
			into[key] = v
		}
	case float64, int:
		into[key] = asDecimal(v)
	default:
		raw, _ := json.Marshal(v)
		into[key] = string(raw)
	}
}

func merged(maps ...any) map[string]any {
	out := map[string]any{}
	for _, m := range maps {
		for k, v := range mapOf(m) {
			out[k] = v
		}
	}
	return out
}

func nameFor(m map[string]string, value string) any {
	for k, v := range m {
		if v == value {
			return k
		}
	}
	return nil
}

// toKnative is a stored resource in the shape gcloud expects.
func (s *Server) toKnative(body map[string]any, kind string, res *core.Resource) map[string]any {
	if kind == "Revision" {
		return s.revisionToKnative(body, res)
	}
	kept := mapOf(body[knativeField])
	notes := merged(body["annotations"], kept["annotations"])
	scaling := mapOf(body["scaling"])
	ingress := nameFor(ingressNames, str(body["ingress"]))
	for k, v := range map[string]any{
		runNS + "ingress": ingress, runNS + "ingress-status": ingress,
		runNS + "minScale": scaling["minInstanceCount"], runNS + "maxScale": scaling["maxInstanceCount"],
		runNS + "manualInstanceCount": scaling["manualInstanceCount"], runNS + "scalingMode": strings.ToLower(str(scaling["scalingMode"])),
		runNS + "description": body["description"], runNS + "custom-audiences": body["customAudiences"],
		runNS + "default-url-disabled": body["defaultUriDisabled"], runNS + "invoker-iam-disabled": body["invokerIamDisabled"],
		runNS + "client-name": body["client"], runNS + "client-version": body["clientVersion"],
		runNS + "urls": body["urls"], servingNS + "creator": body["creator"], servingNS + "lastModifier": body["lastModifier"],
	} {
		note(notes, k, v)
	}
	if stage := str(body["launchStage"]); stage != "GA" {
		note(notes, runNS+"launch-stage", stage)
	}
	generation := atoiOr(str(body["generation"]), 1)
	observed := generation
	if body["reconciling"] == true {
		observed = atoiOr(str(body["observedGeneration"]), 0)
	}
	cond := mapOf(body["terminalCondition"])
	conditions := []any{}
	for _, kind := range []string{"Ready", "ConfigurationsReady", "RoutesReady"} {
		c := map[string]any{"type": kind, "status": knativeStatus(str(cond["state"])), "lastTransitionTime": str(cond["lastTransitionTime"])}
		if m := str(cond["message"]); m != "" {
			c["message"], c["reason"] = m, "HealthCheckContainerError"
		}
		conditions = append(conditions, c)
	}
	status := map[string]any{
		"latestCreatedRevisionName": lastSegment(str(body["latestCreatedRevision"])),
		"observedGeneration":        observed,
		"conditions":                conditions,
		"traffic":                   trafficToKnative(body["trafficStatuses"], true),
	}
	if ready := lastSegment(str(body["latestReadyRevision"])); ready != "" {
		status["latestReadyRevisionName"] = ready
	}
	if uri := str(body["uri"]); uri != "" {
		status["url"], status["address"] = uri, map[string]any{"url": uri}
	}
	return map[string]any{
		"apiVersion": "serving.knative.dev/v1",
		"kind":       "Service",
		"metadata": map[string]any{
			"name":              res.Name,
			"namespace":         s.cfg.ProjectID,
			"selfLink":          "/apis/serving.knative.dev/v1/namespaces/" + s.cfg.ProjectID + "/services/" + res.Name,
			"uid":               str(body["uid"]),
			"resourceVersion":   str(body["etag"]),
			"generation":        generation,
			"creationTimestamp": str(body["createTime"]),
			"labels":            merged(body["labels"], kept["labels"], map[string]any{"cloud.googleapis.com/location": res.Location}),
			"annotations":       notes,
		},
		"spec": map[string]any{
			"template": templateToKnative(mapOf(body["template"]), mapOf(kept["template"])),
			"traffic":  trafficToKnative(body["traffic"], false),
		},
		"status": status,
	}
}

func trafficToKnative(v any, observed bool) []any {
	list, _ := v.([]any)
	out := []any{}
	for _, item := range list {
		t := mapOf(item)
		target := map[string]any{"percent": atoiOr(asDecimal(t["percent"]), 0)}
		if rev := lastSegment(str(t["revision"])); rev != "" {
			target["revisionName"] = rev
		}
		if str(t["type"]) != "TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION" {
			target["latestRevision"] = true
			if !observed {
				delete(target, "revisionName")
			}
		}
		if tag := str(t["tag"]); tag != "" {
			target["tag"] = tag
			if observed {
				target["url"] = str(t["uri"])
			}
		}
		out = append(out, target)
	}
	return out
}

func templateToKnative(tmpl, kept map[string]any) map[string]any {
	notes := merged(tmpl["annotations"], kept["annotations"])
	scaling, vpc := mapOf(tmpl["scaling"]), mapOf(tmpl["vpcAccess"])
	needs := map[string]any{}
	containers := []any{}
	at := ingressContainer(containersOf(tmpl))
	for i, stored := range containersOf(tmpl) {
		c := cloneMap(stored)
		resources := mapOf(c["resources"])
		c["resources"] = map[string]any{"limits": resources["limits"]}
		if i == at {
			note(notes, runNS+"cpu-throttling", resources["cpuIdle"])
			note(notes, runNS+"startup-cpu-boost", resources["startupCpuBoost"])
		}
		if deps := stringList(c["dependsOn"]); len(deps) > 0 {
			needs[str(c["name"])] = deps
		}
		delete(c, "dependsOn")
		containers = append(containers, c)
	}
	for k, v := range map[string]any{
		scalingNS + "minScale": scaling["minInstanceCount"], scalingNS + "maxScale": scaling["maxInstanceCount"],
		runNS + "sessionAffinity": tmpl["sessionAffinity"], runNS + "health-check-disabled": tmpl["healthCheckDisabled"],
		runNS + "execution-environment": nameFor(environments, str(tmpl["executionEnvironment"])),
		runNS + "encryption-key":        tmpl["encryptionKey"], runNS + "vpc-access-connector": vpc["connector"],
		runNS + "network-interfaces": vpc["networkInterfaces"],
		runNS + "client-name":        tmpl["client"], runNS + "client-version": tmpl["clientVersion"],
	} {
		note(notes, k, v)
	}
	for k, field := range map[string]string{"scaling-concurrency-target": "concurrencyUtilization", "scaling-cpu-target": "cpuUtilization"} {
		if n, ok := scaling[field].(float64); ok {
			raw, _ := json.Marshal(n)
			notes[runNS+k] = string(raw)
		}
	}
	switch str(vpc["egress"]) {
	case "PRIVATE_RANGES_ONLY":
		notes[runNS+"vpc-access-egress"] = "private-ranges-only"
	case "ALL_TRAFFIC":
		notes[runNS+"vpc-access-egress"] = "all-traffic"
	}
	if len(needs) > 0 {
		note(notes, runNS+"container-dependencies", needs)
	}
	spec := map[string]any{"containers": containers}
	if n := atoiOr(asDecimal(tmpl["maxInstanceRequestConcurrency"]), 0); n > 0 {
		spec["containerConcurrency"] = n
	}
	if d, ok := secondsOf(tmpl["timeout"]); ok {
		spec["timeoutSeconds"] = int(d.Seconds())
	}
	if email := str(tmpl["serviceAccount"]); email != "" {
		spec["serviceAccountName"] = email
	}
	if list, _ := tmpl["volumes"].([]any); len(list) > 0 {
		volumes := []any{}
		for _, item := range list {
			v := cloneMap(mapOf(item))
			dir := cloneMap(mapOf(v["emptyDir"]))
			if str(dir["medium"]) == "MEMORY" {
				dir["medium"] = "Memory"
				v["emptyDir"] = dir
			}
			volumes = append(volumes, v)
		}
		spec["volumes"] = volumes
	}
	meta := map[string]any{"labels": merged(tmpl["labels"], kept["labels"]), "annotations": notes}
	if name := str(tmpl["revision"]); name != "" {
		meta["name"] = name
	}
	return map[string]any{"metadata": meta, "spec": spec}
}

func (s *Server) revisionToKnative(body map[string]any, res *core.Resource) map[string]any {
	service := lastSegment(res.ParentID)
	tmpl := templateToKnative(body, mapOf(mapOf(body[knativeField])["template"]))
	meta := mapOf(tmpl["metadata"])
	conditions := []any{}
	list, _ := body["conditions"].([]any)
	image := ""
	if containers := containersOf(body); len(containers) > 0 {
		image = str(containers[ingressContainer(containers)]["image"])
	}
	for _, item := range list {
		c := mapOf(item)
		out := map[string]any{"type": str(c["type"]), "status": knativeStatus(str(c["state"])), "lastTransitionTime": str(c["lastTransitionTime"])}
		if m := str(c["message"]); m != "" {
			out["message"] = m
		}
		conditions = append(conditions, out)
	}
	active := "False"
	all, _ := s.services.Replicas(res.ID)
	if len(all) > 0 {
		active = "True"
	}
	conditions = append(conditions, map[string]any{"type": "Active", "status": active, "severity": "Info", "lastTransitionTime": str(body["createTime"])})
	return map[string]any{
		"apiVersion": "serving.knative.dev/v1",
		"kind":       "Revision",
		"metadata": map[string]any{
			"name":              res.Name,
			"namespace":         s.cfg.ProjectID,
			"selfLink":          "/apis/serving.knative.dev/v1/namespaces/" + s.cfg.ProjectID + "/revisions/" + res.Name,
			"uid":               str(body["uid"]),
			"resourceVersion":   str(body["etag"]),
			"generation":        1,
			"creationTimestamp": str(body["createTime"]),
			"labels": merged(meta["labels"], map[string]any{"cloud.googleapis.com/location": res.Location,
				servingNS + "service": service, servingNS + "configuration": service, servingNS + "configurationGeneration": str(body["generation"])}),
			"annotations": merged(meta["annotations"], map[string]any{servingNS + "creator": "nimbus@nimbus.localhost"}),
		},
		"spec": tmpl["spec"],
		"status": map[string]any{"observedGeneration": 1, "conditions": conditions, "imageDigest": image,
			"serviceName": service},
	}
}
