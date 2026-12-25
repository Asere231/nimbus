package gcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/funcs"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// Cloud Functions, which completes the set: all three clouds run code now.
//
// The three answers to one problem are completely different, and that
// contrast is most of what this is for:
//
//	Lambda            the base image ships the Runtime Interface Emulator,
//	                  so the code is MOUNTED into somebody else's runtime
//	Azure Functions   a .NET host negotiates with a language worker over
//	                  gRPC, and only finds the code if it is BAKED IN
//	Cloud Functions   the Functions Framework is a LIBRARY the user's code
//	                  brings, served by an ordinary HTTP server reading PORT
//
// The third needs the least from Nimbus, which is why `internal/engines/run`
// fits unchanged: a function is a container that answers HTTP on $PORT, and
// that is the whole of the run engine's contract.
//
// Gen 2 only. Gen 1 is a different API (`cloud_functions_custom_endpoint`,
// v1) with a different resource, and nothing here pretends to serve it.

const (
	TypeFunction = "cloudfunctions.googleapis.com/Function"

	functionTypeURL         = "type.googleapis.com/google.cloud.functions.v2.Function"
	functionMetadataTypeURL = "type.googleapis.com/google.cloud.functions.v2.OperationMetadata"

	// FunctionProxyPrefix is where functions answer. Its own prefix rather
	// than Cloud Run's, so a function and a service may share a name.
	FunctionProxyPrefix = "/_nimbus/functions/"

	// functionPort is what the Functions Framework listens on inside the
	// container. The engine sets PORT to the same value, which is how the
	// framework learns it -- no cloud-specific plumbing required.
	functionPort = 8080
)

func (s *Server) functionName(location, name string) string {
	return fmt.Sprintf("%sv2/projects/%s/locations/%s/functions/%s",
		s.base()+"/", s.cfg.ProjectID, location, name)
}

// functionURI is a function's stable address. Stable is the point: the
// provider stores it, so it must not change when the container restarts on
// a different host port.
func (s *Server) functionURI(name string) string {
	return s.base() + FunctionProxyPrefix + name
}

func (s *Server) serveFunctions(w http.ResponseWriter, r *http.Request, parts []string) string {
	// The bare locations list, which `gcloud functions list` reads first --
	// it enumerates regions and then lists functions in each. A v1 path even
	// for a gen2 listing, which is why it arrives here rather than under /v2.
	if len(parts) == 4 && parts[3] == "locations" {
		if r.Method != http.MethodGet {
			writeError(w, notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path))
			return "functions: unrecognised locations path"
		}
		s.listFunctionLocations(w)
		return ""
	}
	// The GEN 1 collection, under /v1 rather than /v2.
	//
	// `gcloud functions list` reads the v1 and v2 lists and merges them, so
	// without this it printed a 404 ERROR beside a listing that had worked
	// perfectly -- and an error next to a success is how people learn to
	// ignore errors, which is the argument Key Vault's certificate contacts
	// and S3's dozen bucket sub-resources already made.
	//
	// An EMPTY list is the truthful answer rather than a convenience: Nimbus
	// serves no Gen 1 functions, so there are none to report. It is not a
	// pretence that Gen 1 works -- a gen 1 DEPLOY is still refused by name
	// below, because that is a different API with a different resource.
	if gen1, _ := trimVerb(partAt(parts, 5)); len(parts) >= 6 && parts[0] == "v1" && gen1 == "functions" {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"functions": []any{}})
			return ""
		}
		writeError(w, notFound(
			"Nimbus emulates Cloud Functions GEN 2 only (the v2 API). Gen 1 is a different "+
				"API with a different resource; use --gen2, or the google provider's "+
				"google_cloudfunctions2_function."))
		return "functions: gen 1 not emulated"
	}
	if len(parts) < 6 {
		writeError(w, notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path))
		return "functions: unrecognised path"
	}
	location := parts[4]
	rest := parts[5:]

	var e *apiError
	switch {
	// The runtime catalogue, which `gcloud functions deploy` reads BEFORE it
	// deploys: without it gcloud stops with a 404 and never sends a create.
	// Measured -- it was the only thing gcloud needed that the provider does
	// not, and the provider never asks for it.
	case rest[0] == "runtimes" && r.Method == http.MethodGet:
		e = s.listRuntimes(w, location)
	case rest[0] == "runtimes":
		e = notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
	case len(rest) == 1 && r.Method == http.MethodPost:
		// A colon verb on the COLLECTION, which is how gcloud asks for
		// somewhere to put the source.
		if _, verb := trimVerb(rest[0]); verb != "" {
			if strings.EqualFold(verb, "generateUploadUrl") {
				e = s.generateUploadURL(w, location)
			} else {
				e = notFound("Nimbus does not emulate the %q verb on the functions collection yet", verb)
			}
			break
		}
		e = s.createFunction(w, r, location)
	case len(rest) == 1 && r.Method == http.MethodGet:
		e = s.listFunctions(w, location)
	case len(rest) == 2:
		name, verb := trimVerb(rest[1])
		switch {
		case verb != "":
			e = s.functionVerb(w, r, location, name, verb)
		case r.Method == http.MethodGet:
			e = s.getFunction(w, location, name)
		case r.Method == http.MethodPatch:
			e = s.patchFunction(w, r, location, name)
		case r.Method == http.MethodDelete:
			e = s.deleteFunction(w, location, name)
		default:
			e = notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
		}
	default:
		e = notFound("Nimbus does not emulate %s %s yet", r.Method, r.URL.Path)
	}
	if e != nil {
		writeError(w, e)
		return "functions " + r.Method + ": " + e.Code
	}
	return ""
}

func (s *Server) functionVerb(w http.ResponseWriter, r *http.Request, location, name, verb string) *apiError {
	if _, aerr := s.loadFunction(location, name); aerr != nil {
		return aerr
	}
	if aerr, ok := s.serveIAMVerb(w, r, resourcePolicyPlace(s.functionName(location, name)), name, verb); ok {
		return aerr
	}
	return notFound("Nimbus does not emulate the %q verb on a function yet", verb)
}

func (s *Server) loadFunction(location, name string) (map[string]any, *apiError) {
	res, err := s.store.Get(s.functionName(location, name))
	if err != nil || res.Type != TypeFunction {
		return nil, notFound("Resource 'projects/%s/locations/%s/functions/%s' was not found",
			s.cfg.ProjectID, location, name)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		return nil, internalError(err)
	}
	return body, nil
}

func (s *Server) saveFunction(location string, body map[string]any) *apiError {
	name := lastSegment(str(body["name"]))
	raw, err := json.Marshal(body)
	if err != nil {
		return internalError(err)
	}
	s.store.Put(&core.Resource{
		Cloud: "gcp", ID: s.functionName(location, name), Type: TypeFunction,
		Name: name, ParentID: s.projectSelfLink(), Location: location,
		Backing: "real", Body: raw,
	})
	return nil
}

// createFunction is POST .../functions?functionId={name}.
//
// Measured against google 6.50.0, the body is
//
//	{"buildConfig":{"automaticUpdatePolicy":null,"entryPoint":"hello",
//	  "onDeployUpdatePolicy":null,"runtime":"python311",
//	  "source":{"storageSource":{"bucket":"...","object":"...zip"}}},
//	 "labels":{...},"name":"projects/.../functions/nimbus-hello",
//	 "serviceConfig":{"allTrafficOnLatestRevision":true,"availableMemory":"256M",
//	  "ingressSettings":"ALLOW_ALL","maxInstanceCount":1,"timeoutSeconds":60}}
//
// Two things worth noting. The name arrives TWICE -- as the functionId query
// parameter and in the body -- which is Cloud Run's `?serviceId=` convention
// again. And the two update policies arrive as explicit JSON nulls, so
// anything reading them has to survive present-and-null as well as absent;
// the Pub/Sub lesson, in a second service.
func (s *Server) createFunction(w http.ResponseWriter, r *http.Request, location string) *apiError {
	name := r.URL.Query().Get("functionId")
	if name == "" {
		return badRequest("the functionId query parameter is required")
	}
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		return badRequest("%v", err)
	}
	if body == nil {
		body = map[string]any{}
	}
	if s.store.Exists(s.functionName(location, name)) {
		return alreadyExists("function "+name, s.cfg.ProjectID)
	}

	build := mapOf(body["buildConfig"])
	entry := str(build["entryPoint"])
	if entry == "" {
		return badRequest("buildConfig.entryPoint is required: it names the function to call")
	}
	runtime := str(build["runtime"])
	if _, err := runtimeImage(runtime); err != nil {
		// Refused BY NAME. A runtime quietly served by a different
		// interpreter would run the code and could not be trusted to mean
		// anything about the runtime the configuration asked for.
		return badRequest("%v", err)
	}
	bucket, object := sourceOf(build)
	if bucket == "" || object == "" {
		return badRequest("buildConfig.source.storageSource must name a bucket and an object: " +
			"Nimbus builds a function from its source archive, as `gcloud functions deploy --source` does")
	}
	if _, _, ok := s.objects.get(bucket, object); !ok {
		return badRequest("the source archive gs://%s/%s does not exist", bucket, object)
	}

	if aerr := checkServiceConfig(mapOf(body["serviceConfig"])); aerr != nil {
		return aerr
	}
	s.fillFunction(body, location, name)
	if aerr := s.saveFunction(location, body); aerr != nil {
		return aerr
	}

	// Unfinished on purpose. Cloud Run -- and Cloud Functions, which is
	// Cloud Run underneath -- polls the OPERATION rather than the resource,
	// the opposite of GKE. Marking it done before the container answers
	// would report a function as deployed while nothing is listening.
	op := s.newLRO(location, functionMetadataTypeURL, false)
	s.background(func() { s.provisionFunction(location, name, op.Name) })

	writeJSON(w, http.StatusOK, op)
	return nil
}

// fillFunction adds everything a client reads back, all of it derived.
//
// url and serviceConfig.uri are filled HERE, at create, not when the
// container becomes ready. The provider writes state from a read taken while
// the function is still deploying and never looks again, so a late address is
// empty in state for ever -- the GKE endpoint lesson, which this is the
// second instance of.
func (s *Server) fillFunction(body map[string]any, location, name string) {
	resourceName := fmt.Sprintf("projects/%s/locations/%s/functions/%s", s.cfg.ProjectID, location, name)
	body["name"] = resourceName
	body["state"] = "ACTIVE"
	body["updateTime"] = timestamp()
	body["environment"] = orDefault(body["environment"], "GEN_2")
	body["url"] = s.functionURI(name)

	svc := mapOf(body["serviceConfig"])
	if svc == nil {
		svc = map[string]any{}
	}
	svc["uri"] = s.functionURI(name)
	// The Cloud Run service a Gen 2 function really runs on. Reported as a
	// NAME rather than created as a separate resource: the provider stores
	// it and nothing here reads it back, so inventing a second resource
	// would put a Cloud Run service in the graph that no configuration
	// asked for.
	svc["service"] = fmt.Sprintf("projects/%s/locations/%s/services/%s", s.cfg.ProjectID, location, name)
	svc["revision"] = name + "-00001-nim"
	svc["availableMemory"] = orDefault(svc["availableMemory"], "256M")
	svc["availableCpu"] = orDefault(svc["availableCpu"], "1")
	svc["timeoutSeconds"] = orDefault(svc["timeoutSeconds"], 60)
	svc["maxInstanceCount"] = orDefault(svc["maxInstanceCount"], 100)
	svc["ingressSettings"] = orDefault(svc["ingressSettings"], "ALLOW_ALL")
	svc["allTrafficOnLatestRevision"] = orDefault(svc["allTrafficOnLatestRevision"], true)
	svc["serviceAccountEmail"] = orDefault(svc["serviceAccountEmail"], defaultRunAccount)
	body["serviceConfig"] = svc

	build := mapOf(body["buildConfig"])
	if build == nil {
		build = map[string]any{}
	}
	// A build id and a Cloud Build name, derived from the resource so they
	// are the same on every read. Generated values would be a permanent
	// plan diff, which is the rule every cloud in this project has paid for.
	build["build"] = fmt.Sprintf("projects/%s/locations/%s/builds/%s",
		s.cfg.ProjectID, location, slugOf(resourceName))
	build["dockerRepository"] = orDefault(build["dockerRepository"],
		fmt.Sprintf("projects/%s/locations/%s/repositories/gcf-artifacts", s.cfg.ProjectID, location))
	body["buildConfig"] = build
}

func (s *Server) getFunction(w http.ResponseWriter, location, name string) *apiError {
	body, aerr := s.loadFunction(location, name)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, dropPrivate(body))
	return nil
}

func (s *Server) listFunctions(w http.ResponseWriter, location string) *apiError {
	items := []any{}
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Type == TypeFunction && (location == "-" || r.Location == location)
	}) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) == nil {
			items = append(items, dropPrivate(body))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"functions": items})
	return nil
}

func (s *Server) patchFunction(w http.ResponseWriter, r *http.Request, location, name string) *apiError {
	existing, aerr := s.loadFunction(location, name)
	if aerr != nil {
		return aerr
	}
	var patch map[string]any
	if err := readJSON(r, &patch); err != nil {
		return badRequest("%v", err)
	}
	// updateMask is a WHITELIST, and for this API it is in the query string
	// as it is for Compute -- IAM puts it in the body instead. Applying the
	// whole patch regardless would silently clear every field the client
	// left out.
	mask := maskFields(r.URL.Query().Get("updateMask"))
	for field, value := range patch {
		if !mask.allows(field) {
			continue
		}
		switch field {
		// Never patchable: they are the function's identity.
		case "name", "state", "updateTime", "url", "environment":
			continue
		}
		existing[field] = value
	}
	if aerr := checkServiceConfig(mapOf(existing["serviceConfig"])); aerr != nil {
		return aerr
	}
	s.fillFunction(existing, location, name)
	delete(existing, functionDeployedField) // until this deploy finishes
	if aerr := s.saveFunction(location, existing); aerr != nil {
		return aerr
	}
	op := s.newLRO(location, functionMetadataTypeURL, false)
	s.background(func() { s.provisionFunction(location, name, op.Name) })
	writeJSON(w, http.StatusOK, op)
	return nil
}

func (s *Server) deleteFunction(w http.ResponseWriter, location, name string) *apiError {
	id := s.functionName(location, name)
	if !s.deleteRunning(id) {
		return notFound("Resource 'projects/%s/locations/%s/functions/%s' was not found",
			s.cfg.ProjectID, location, name)
	}
	op := s.newLRO(location, functionMetadataTypeURL, true)
	writeJSON(w, http.StatusOK, op)
	return nil
}

// provisionFunction builds the image and starts the container.
func (s *Server) provisionFunction(location, name, opName string) {
	ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
	defer cancel()
	id := s.functionName(location, name)

	body, aerr := s.loadFunction(location, name)
	if aerr != nil {
		s.lros.fail(opName, "the function was deleted while it was deploying")
		return
	}
	build := mapOf(body["buildConfig"])
	bucket, object := sourceOf(build)
	archive, meta, ok := s.objects.get(bucket, object)
	if !ok {
		s.failFunction(id, opName, fmt.Sprintf("the source archive gs://%s/%s is gone", bucket, object))
		return
	}
	if aerr := s.unseal(nil, "", meta); aerr != nil {
		s.failFunction(id, opName, fmt.Sprintf("the source archive gs://%s/%s cannot be read: %s", bucket, object, aerr.Message))
		return
	}
	base, err := runtimeImage(str(build["runtime"]))
	if err != nil {
		s.failFunction(id, opName, err.Error())
		return
	}

	dir, err := s.functionCodeDir(id)
	if err != nil {
		s.failFunction(id, opName, err.Error())
		return
	}
	// Unpacked with the Lambda engine's own unpacker rather than a second
	// copy of it. The alternative was duplicating a traversal guard -- a zip
	// ENTRY is a name and not a path, and `../../etc/passwd` is a legal one
	// -- and two copies of that check is one too many: the day they diverge,
	// the wrong one is the one nobody tested.
	if err := funcs.Unpack(archive, dir); err != nil {
		s.failFunction(id, opName, err.Error())
		return
	}
	// Written AFTER the unpack, because the unpack empties the directory --
	// which is the right behaviour for the code, so the Dockerfile has to be
	// replaced each time rather than written once at create. It also settles
	// a question: a source archive carrying its own Dockerfile cannot
	// hijack the build.
	if err := writeFunctionDockerfile(dir, base, str(mapOf(body["buildConfig"])["entryPoint"])); err != nil {
		s.failFunction(id, opName, err.Error())
		return
	}

	svc := s.functionSpec(id, name, body)
	svc.BuildDir, svc.BuildBase = dir, base
	if err := s.functions.Start(ctx, svc); err != nil {
		s.functions.Forget(id)
		if !s.store.Wanted(id) {
			s.removeFunctionCode(id) // unpacked behind the delete
		}
		s.failFunction(id, opName, err.Error())
		return
	}
	// The deploy really finished, so RECORD it on the resource. A Cloud
	// Function's state is ACTIVE from the create onwards and the operation
	// lives in memory, so without this there is nothing a restart can read
	// to tell a finished deploy from an interrupted one -- see
	// restart_interrupted.go, which is the only reader.
	_ = s.store.Update(id, func(b map[string]any) error {
		b[functionDeployedField] = true
		delete(b, "stateMessages") // of a deploy before this one
		return nil
	})
	if low := functionSettings(body).min; low > 1 {
		s.scaleTo(&instances{engine: s.functions, id: id, spec: func() *run.Service { return s.functionSpec(id, name, body) }}, low)
	}
	if finished, aerr := s.loadFunction(location, name); aerr == nil {
		s.lros.finish(opName, functionTypeURL, finished)
	} else {
		s.lros.finish(opName, functionTypeURL, nil)
	}
}

// failFunction records the failure on the resource AND on the operation.
//
// Both, because they are read by different things: the operation's error is
// what reaches the terraform output, and the resource's state is what a later
// read or `gcloud functions describe` shows.
func (s *Server) failFunction(id, opName, msg string) {
	_ = s.store.Update(id, func(b map[string]any) error {
		b["state"] = "FAILED"
		b["stateMessages"] = []any{map[string]any{
			"severity": "ERROR", "type": "DEPLOYMENT_FAILED", "message": msg,
		}}
		return nil
	})
	s.lros.fail(opName, msg)
}

// functionSpec is a function whose image has been built, as the engine runs it.
func (s *Server) functionSpec(id, name string, body map[string]any) *run.Service {
	cfg := mapOf(body["serviceConfig"])
	cpu, _ := quantity(orDefault(cfg["availableCpu"], "1"))
	memory, _ := quantity(orDefault(cfg["availableMemory"], "256M"))
	meta, alias := s.metadataEnv(str(cfg["serviceAccountEmail"]), regionOf(id), id)
	return &run.Service{
		ResourceID: id, Name: name, Image: functionImageTag(name, id), ContainerPort: functionPort, HostAliases: []string{alias},
		Env: withMetadata(functionEnv(body, name), meta), CPUs: cpu, Memory: int64(memory),
	}
}

// functionSettings is how a function's instances are used. A function answers
// one request at a time unless it says otherwise.
func functionSettings(body map[string]any) instanceSettings {
	cfg := mapOf(body["serviceConfig"])
	number := func(field string, fallback int) int {
		if n, _ := wholeNumber(cfg[field]); n > 0 {
			return n
		}
		return fallback
	}
	out := instanceSettings{concurrency: number("maxInstanceRequestConcurrency", 1), target: 0.6,
		min: number("minInstanceCount", 0), max: min(number("maxInstanceCount", 100), run.MaxReplicas),
		timeout: time.Duration(number("timeoutSeconds", 60)) * time.Second}
	out.min = min(out.min, out.max)
	return out
}

func (s *Server) functionInstances(r *core.Resource, body map[string]any) *instances {
	return &instances{engine: s.functions, id: r.ID, instanceSettings: functionSettings(body), spec: func() *run.Service {
		if !s.store.Wanted(r.ID) {
			return nil
		}
		return s.functionSpec(r.ID, r.Name, body)
	}}
}

// checkServiceConfig checks what a function asks of its instances.
func checkServiceConfig(cfg map[string]any) *apiError {
	if aerr := refuseIfSet(cfg, "serviceConfig.", "there is no Secret Manager", "secretEnvironmentVariables", "secretVolumes"); aerr != nil {
		return aerr
	}
	if aerr := refuseIfSet(cfg, "serviceConfig.", "nothing here attests images", "binaryAuthorizationPolicy"); aerr != nil {
		return aerr
	}
	for field, high := range map[string]int{"timeoutSeconds": 3600, "maxInstanceRequestConcurrency": 1000, "minInstanceCount": 1000, "maxInstanceCount": 1000} {
		if n, ok := wholeNumber(cfg[field]); !ok || n > high {
			return badRequest("serviceConfig.%s is a whole number, at most %d", field, high)
		}
	}
	low, _ := wholeNumber(cfg["minInstanceCount"])
	high, _ := wholeNumber(cfg["maxInstanceCount"])
	if high > 0 && low > high {
		return badRequest("serviceConfig.minInstanceCount %d is more than maxInstanceCount %d", low, high)
	}
	if aerr := runnable("serviceConfig.minInstanceCount", low); aerr != nil {
		return aerr
	}
	cpu, okC := quantity(orDefault(cfg["availableCpu"], "1"))
	memory, okM := quantity(orDefault(cfg["availableMemory"], "256M"))
	if !okC || !okM || cpu < 0.08 || cpu > 8 || memory < 100e6 || memory > 32<<30 {
		return badRequest("serviceConfig: availableCpu is 0.08 to 8 and availableMemory 128M to 32Gi")
	}
	if n, _ := wholeNumber(cfg["maxInstanceRequestConcurrency"]); n > 1 && cpu < 1 {
		return badRequest("serviceConfig.maxInstanceRequestConcurrency above 1 needs at least 1 CPU")
	}
	switch v := str(cfg["ingressSettings"]); v {
	case "", "INGRESS_SETTINGS_UNSPECIFIED", "ALLOW_ALL", "ALLOW_INTERNAL_ONLY", "ALLOW_INTERNAL_AND_GCLB":
	default:
		return badRequest("Invalid serviceConfig.ingressSettings %q", v)
	}
	return nil
}

// functionEnv is what the container is told about itself.
func functionEnv(body map[string]any, name string) map[string]string {
	env := map[string]string{}
	for k, v := range stringMap(mapOf(mapOf(body["serviceConfig"])["environmentVariables"])) {
		env[k] = v
	}
	// The framework reads FUNCTION_TARGET to decide what to call, and a
	// handler may read the other two. PORT is the engine's job.
	env["FUNCTION_TARGET"] = str(mapOf(body["buildConfig"])["entryPoint"])
	env["FUNCTION_SIGNATURE_TYPE"] = "http"
	env["K_SERVICE"] = name
	return env
}

// mapOf reads a nested object out of a decoded document.
//
// Everything that comes back from json.Unmarshal into map[string]any is
// either a map or it is not, and a missing field is simply absent -- but a
// field the provider sent as an explicit JSON null is PRESENT and nil, which
// a plain type assertion handles identically and callers must not be able to
// tell apart. Hence one helper rather than an assertion per field.
func mapOf(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// sourceOf reads the bucket and object a build's source names.
func sourceOf(build map[string]any) (bucket, object string) {
	src := mapOf(mapOf(build["source"])["storageSource"])
	return str(src["bucket"]), str(src["object"])
}

// listRuntimes is the catalogue `gcloud functions deploy` reads first.
//
// Built from the SAME table runtimeImage uses, so the list cannot disagree
// with what will actually run: a catalogue advertising a runtime the deploy
// then refuses would be worse than no catalogue at all, and keeping them in
// two places is how that happens.
func (s *Server) listRuntimes(w http.ResponseWriter, location string) *apiError {
	items := []any{}
	for _, name := range sortedRuntimes() {
		items = append(items, map[string]any{
			"name":        name,
			"displayName": runtimeDisplayName(name),
			"stage":       "GA",
			// GEN_2 only. Gen 1 is a different API with a different
			// resource, and nothing here pretends to serve it -- so
			// advertising its runtimes would invite a deploy that cannot
			// work.
			"environment":           "GEN_2",
			"supportedTriggerTypes": []any{"HTTP_TRIGGER"},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"runtimes": items})
	return nil
}

// listFunctionLocations is the region list `gcloud functions list` reads
// before it lists anything.
//
// One region, the one Nimbus serves. Offering every Google region would make
// gcloud list functions in thirty places that cannot have any, which is slow
// and says nothing -- and a region Nimbus does not serve is not a region a
// function can be deployed to.
func (s *Server) listFunctionLocations(w http.ResponseWriter) {
	region := s.cfg.Region
	if region == "" {
		region = DefaultRegion
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"locations": []any{map[string]any{
			"name":       "projects/" + s.cfg.ProjectID + "/locations/" + region,
			"locationId": region,
		}},
	})
}
