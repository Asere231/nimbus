package aws

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/funcs"
)

// Reading a function back, and changing it.
//
// Everything here is read on every `terraform plan`, so every field has to
// come back the same way twice: CodeSha256 is the digest of the code rather
// than a fresh value, and a configuration change only restarts the
// container when the container is what carries it -- a timeout is read per
// invocation, an environment variable is baked in at start.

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

	fn.CodeSize = int64(len(code))
	fn.CodeSha256 = sha256Base64(code)
	if fn.isImage() {
		fn.CodeSha256 = sha256Base64([]byte(image))
		fn.NimbusImage = image
	}
	fn.LastModified = lambdaTime()
	fn.RevisionId = uuidLike()
	fn.State = "Pending"
	fn.LastUpdateStatus = "InProgress"
	if aerr := s.saveFunction(fn); aerr != nil {
		return aerr
	}

	// The container is replaced rather than reloaded: its bind mount points
	// at the code, and a runtime that has already imported the old module
	// would keep serving it.
	go func(name, image string, code []byte) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if running := s.lambda.Get(s.lambdaARN(name)); running != nil {
			s.lambda.Stop(ctx, running)
		}
		s.startFunction(name, image, code)
	}(fn.FunctionName, image, code)

	writeJSON(w, 200, fn)
	return nil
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
	restart := false
	if v, ok := req["Timeout"].(float64); ok {
		fn.Timeout = int(v)
	}
	if v, ok := req["MemorySize"].(float64); ok {
		fn.MemorySize = int(v)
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
	if v, ok := req["Role"].(string); ok {
		fn.Role = v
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
	// invocation, not baked into the container -- the same distinction a
	// timeout has against an environment variable.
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
	if aerr := s.saveFunction(fn); aerr != nil {
		return aerr
	}
	if restart {
		// Only a change the CONTAINER carries needs one: a timeout is read
		// per invocation, an environment variable is not.
		go s.restartFunction(fn.FunctionName)
	}
	writeJSON(w, 200, fn)
	return nil
}

// restartFunction brings a function's container back with the configuration
// it has now, reusing the code already on disk.
func (s *Server) restartFunction(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return
	}
	image := fn.NimbusImage
	if image == "" {
		image, aerr = lambdaImage(fn.Runtime, "")
		if aerr != nil {
			return
		}
	}
	if running := s.lambda.Get(fn.FunctionArn); running != nil {
		s.lambda.Stop(ctx, running)
	}
	entrypoint, command, workdir := fn.containerShape()
	// The layer tree is rebuilt, not reused: the configuration may name a
	// different set now, and the mount is start-time.
	layerDir, aerr := s.unpackLayers(fn)
	if aerr != nil {
		_ = s.store.Update(fn.FunctionArn, func(body map[string]any) error {
			body["State"] = "Failed"
			body["StateReason"] = aerr.Message
			return nil
		})
		return
	}
	running := &funcs.Function{
		ResourceID: fn.FunctionArn, Name: fn.FunctionName, Image: image,
		Command: command, Entrypoint: entrypoint, WorkDir: workdir, Dir: s.codeDirFor(fn),
		LayerDir: layerDir, Env: s.lambdaEnv(fn),
	}
	if err := s.lambda.Start(ctx, running); err != nil {
		_ = s.store.Update(fn.FunctionArn, func(body map[string]any) error {
			body["State"] = "Failed"
			body["StateReason"] = err.Error()
			return nil
		})
	}
}

// stopLambdaContainer removes a function's (or a version's) container for
// a delete: the registered one through Stop, and one a failed start left
// behind, which the engine never registered, through RemoveFor.
func (s *Server) stopLambdaContainer(ctx context.Context, arn string) {
	if running := s.lambda.Get(arn); running != nil {
		s.lambda.Stop(ctx, running)
	}
	s.lambda.RemoveFor(ctx, arn)
}

func (s *Server) deleteFunction(w http.ResponseWriter, r *http.Request, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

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
		s.stopLambdaContainer(ctx, version.FunctionArn)
		s.lambda.RemoveCode(version.FunctionArn)
		_, _ = s.store.Delete(version.FunctionArn)
		w.WriteHeader(204)
		return nil
	}
	if lambdaQualifier(name, r) == latestQualifier {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "$LATEST cannot be deleted on its own; delete the function instead"}
	}

	s.stopLambdaContainer(ctx, fn.FunctionArn)
	s.lambda.RemoveCode(fn.FunctionArn)
	// A version's container and code directory are not store resources,
	// so the cascade that removes their records cannot reach them. They
	// have to go here, by the thing that made them.
	s.stopLambdaQualifiers(ctx, fn.FunctionName)
	_, _ = s.store.Delete(fn.FunctionArn)
	// 204 with no body, which is what the SDK expects for this one.
	w.WriteHeader(204)
	return nil
}
