package aws

import (
	"encoding/json"
	"net/http"

	"github.com/Asere231/nimbus/internal/core"
)

// Reading a function back, and changing it.
//
// Everything here is read on every `terraform plan`, so every field has to
// come back the same way twice: CodeSha256 is the digest of the code rather
// than a fresh value, and a configuration change only restarts the
// container when the container is what carries it: an environment variable is
// baked in at start, a description is not.

func (s *Server) getFunction(w http.ResponseWriter, r *http.Request, name string) *apiError {
	fn, aerr := s.resolveQualified(name, lambdaQualifier(name, r))
	if aerr != nil {
		return aerr
	}
	out := map[string]any{
		"Configuration": fn,
		"Code": map[string]any{
			"RepositoryType": "S3",
			// There is no download URL: nothing Nimbus serves hands the zip
			// back, and an empty string is more honest than a URL that 404s.
			"Location": "",
		},
		"Tags": fn.NimbusTags,
	}
	// An Image function's code is the image it runs. Reported as S3 with
	// no ImageUri, `terraform plan` after a clean apply wanted image_uri
	// back on every run (measured 2026-12-11). botocore's
	// FunctionCodeLocation carries ImageUri and ResolvedImageUri; real
	// Lambda resolves the latter to a digest, which a locally built image
	// does not have, so the reference is reported as given.
	if fn.isImage() && fn.NimbusImage != "" {
		out["Code"] = map[string]any{
			"RepositoryType":   "ECR",
			"ImageUri":         fn.NimbusImage,
			"ResolvedImageUri": fn.NimbusImage,
		}
	}
	// Reported under its own top-level key rather than on the
	// configuration, which is where AWS puts it -- and omitted entirely
	// when nothing is set, so the provider does not flatten an empty
	// block its configuration never had.
	if c := concurrencyBlock(fn); c != nil {
		out["Concurrency"] = c
	}
	writeJSON(w, 200, out)
	return nil
}

func (s *Server) getFunctionConfiguration(w http.ResponseWriter, r *http.Request, name string) *apiError {
	fn, aerr := s.resolveQualified(name, lambdaQualifier(name, r))
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, fn)
	return nil
}

func (s *Server) listFunctions(w http.ResponseWriter) *apiError {
	out := []*lambdaFunction{}
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == typeLambdaFunction }) {
		var fn lambdaFunction
		if err := json.Unmarshal(res.Body, &fn); err == nil {
			out = append(out, &fn)
		}
	}
	writeJSON(w, 200, map[string]any{"Functions": out})
	return nil
}

func (s *Server) updateFunctionCode(w http.ResponseWriter, r *http.Request, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	var req struct {
		ZipFile  string `json:"ZipFile"`
		S3Bucket string `json:"S3Bucket"`
		S3Key    string `json:"S3Key"`
		ImageUri string `json:"ImageUri"`
		// DryRun checks the request and changes nothing; Publish makes a
		// version of the new code; RevisionId is the revision it is for.
		DryRun     bool   `json:"DryRun"`
		Publish    bool   `json:"Publish"`
		RevisionId string `json:"RevisionId"`
	}
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	var code []byte
	if fn.isImage() {
		if req.ImageUri == "" {
			return &apiError{Status: 400, Code: "InvalidParameterValueException",
				Message: "A function with PackageType Image needs ImageUri"}
		}
	} else {
		code, aerr = s.lambdaCode(req.ZipFile, req.S3Bucket, req.S3Key)
		if aerr != nil {
			return aerr
		}
	}
	image, aerr := lambdaImage(fn.Runtime, req.ImageUri)
	if aerr != nil {
		return aerr
	}
	if aerr := fn.atRevision(req.RevisionId); aerr != nil {
		return aerr
	}
	if req.DryRun {
		writeJSON(w, 200, fn)
		return nil
	}

	fn.CodeSize = int64(len(code))
	fn.CodeSha256 = sha256Base64(code)
	if fn.isImage() {
		fn.CodeSha256 = sha256Base64([]byte(image))
		fn.NimbusImage = image
	}
	fn.LastModified = lambdaTime()
	fn.RevisionId = uuidLike()
	fn.State = statePendingLambda
	fn.LastUpdateStatus = updateInProgress
	if !fn.isImage() {
		if err := s.lambda.Stage(fn.FunctionArn, code); err != nil {
			return &apiError{Status: 500, Code: "ServiceException", Message: "storing the code: " + err.Error()}
		}
	}
	if aerr := s.saveFunction(fn); aerr != nil {
		return aerr
	}
	answer := fn
	if req.Publish {
		if number := s.publishOnCreate(fn, code); number != "" {
			published := *fn
			published.Version = number
			published.FunctionArn = s.lambdaVersionARN(fn.FunctionName, number)
			answer = &published
		}
	}
	s.background(func() { s.startFunction(fn.FunctionName) })

	writeJSON(w, 200, answer)
	return nil
}

// atRevision refuses a change meant for another revision of the function.
func (fn *lambdaFunction) atRevision(revision string) *apiError {
	if revision == "" || revision == fn.RevisionId {
		return nil
	}
	return &apiError{Status: 412, Code: "PreconditionFailedException",
		Message: "The Revision Id provided does not match the latest Revision Id. " +
			"Call the GetFunction/GetAlias API to retrieve the latest Revision Id"}
}

func (s *Server) updateFunctionConfiguration(w http.ResponseWriter, r *http.Request, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	var req map[string]any
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	if aerr := fn.atRevision(str(req["RevisionId"])); aerr != nil {
		return aerr
	}
	restart, aerr := s.applySettings(fn, req)
	if aerr != nil {
		return aerr
	}
	if restart {
		s.ensureLogGroup(fn.NimbusLogGroup)
	}
	// Both are in the container's environment, where the emulator reads them.
	if v, ok := req["Timeout"].(float64); ok && int(v) != fn.Timeout {
		fn.Timeout = int(v)
		restart = true
	}
	if v, ok := req["MemorySize"].(float64); ok && int(v) != fn.MemorySize {
		fn.MemorySize = int(v)
		restart = true
	}
	// An Image function's ImageConfig is replaced whole, as a PUT of the
	// configuration replaces it, and the container restarts because the
	// entrypoint, command and working directory are start-time.
	if raw, ok := req["ImageConfig"]; ok && fn.isImage() {
		var ic lambdaImageConfig
		b, _ := json.Marshal(raw)
		if err := json.Unmarshal(b, &ic); err != nil {
			return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: "ImageConfig: " + err.Error()}
		}
		fn.ImageConfigResponse = &imageConfigResponse{ImageConfig: &ic}
		restart = true
	}
	if v, ok := req["Handler"].(string); ok && v != fn.Handler {
		fn.Handler = v
		restart = true
	}
	if v, ok := req["Role"].(string); ok && v != fn.Role {
		fn.Role = v
		restart = true // its credentials are in the environment
	}
	if v, ok := req["Description"].(string); ok {
		fn.Description = v
	}
	if v, ok := req["Runtime"].(string); ok && v != fn.Runtime {
		fn.Runtime = v
		restart = true
	}
	if env, ok := req["Environment"].(map[string]any); ok {
		fn.Environment = env
		restart = true
	}
	// A change of layers is a restart, because /opt is a bind mount and a
	// mount is decided when the container starts. `Layers` arriving at
	// all replaces the list -- including as an EMPTY array, which is how
	// the provider says "no layers any more", so it must not be treated
	// as absent.
	// A concurrency change needs NO restart: the ceiling is consulted per
	// invocation, not baked into the container.
	if raw, present := req["ReservedConcurrentExecutions"]; present {
		if raw == nil {
			fn.NimbusReserved = nil
		} else if v, ok := raw.(float64); ok {
			if v < 0 {
				return &apiError{Status: 400, Code: "InvalidParameterValueException",
					Message: "ReservedConcurrentExecutions cannot be negative"}
			}
			n := int(v)
			fn.NimbusReserved = &n
		}
	}
	if raw, ok := req["Layers"]; ok {
		refs := []string{}
		if list, ok := raw.([]any); ok {
			for _, v := range list {
				if a, ok := v.(string); ok {
					refs = append(refs, a)
				}
			}
		}
		layers, aerr := s.layerConfig(refs)
		if aerr != nil {
			return aerr
		}
		fn.Layers = layers
		restart = true
	}
	fn.LastModified = lambdaTime()
	fn.RevisionId = uuidLike()
	if restart {
		// As real Lambda reports it, and what a restart finishes from. It
		// said Successful throughout until 2026-12-12, so a change cut short
		// left a function Active with no container.
		fn.LastUpdateStatus = updateInProgress
	}
	if aerr := s.saveFunction(fn); aerr != nil {
		return aerr
	}
	if restart {
		// Only a change the CONTAINER carries needs one: a
		// description is read back, an environment variable is baked in.
		s.background(func() { s.startFunction(fn.FunctionName) })
	}
	writeJSON(w, 200, fn)
	return nil
}

func (s *Server) deleteFunction(w http.ResponseWriter, r *http.Request, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}

	// A delete naming a QUALIFIER takes only that version, which is how a
	// client prunes a history without destroying the function. Real
	// Lambda refuses $LATEST here, because deleting it would mean
	// deleting the function by another name.
	if q := lambdaQualifier(name, r); q != "" && q != latestQualifier {
		version, aerr := s.resolveQualified(fn.FunctionName, q)
		if aerr != nil {
			// Already gone: a destroy has to be idempotent.
			w.WriteHeader(204)
			return nil
		}
		s.deleteLambda(version.FunctionArn)
		s.dropQualifier(fn.FunctionName, version.Version)
		w.WriteHeader(204)
		return nil
	}
	if lambdaQualifier(name, r) == latestQualifier {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "$LATEST cannot be deleted on its own; delete the function instead"}
	}

	s.deleteLambda(fn.FunctionArn)
	s.dropEvents(fn.FunctionArn)
	// 204 with no body, which is what the SDK expects for this one.
	w.WriteHeader(204)
	return nil
}
