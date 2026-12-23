package aws

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/funcs"
)

// Lambda: handlers that really run.
//
// REST-JSON again, like EKS, but the paths are versioned per operation
// rather than per service -- /2015-03-31/functions for most of it,
// /2017-03-31/tags/{arn} for tags and /2020-06-30/... for the newer calls.
// Captured from aws-cli 1.40.33; the version in the path is part of the
// route, not a parameter.
//
// The code arrives as a base64 zip in the create call (or a reference to an
// S3 object, which Nimbus can resolve against its own S3). It is unpacked
// into a directory bind-mounted at /var/task in the matching
// public.ecr.aws/lambda/<runtime> image, and invoked through the Runtime
// Interface Emulator that image already contains -- so the handler is
// executed by the same runtime client that runs it in production. See
// internal/engines/funcs.

const typeLambdaFunction = "AWS::Lambda::Function"

// runtimeImages maps a Lambda runtime to the image that runs it. AWS's own
// base images, which is why no handler protocol has to be implemented here.
//
// This table is the AWS-specific half of running a function, which is why
// it lives in the plugin and not in the engine.
var runtimeImages = map[string]string{
	"python3.9":       "public.ecr.aws/lambda/python:3.9",
	"python3.10":      "public.ecr.aws/lambda/python:3.10",
	"python3.11":      "public.ecr.aws/lambda/python:3.11",
	"python3.12":      "public.ecr.aws/lambda/python:3.12",
	"python3.13":      "public.ecr.aws/lambda/python:3.13",
	"nodejs18.x":      "public.ecr.aws/lambda/nodejs:18",
	"nodejs20.x":      "public.ecr.aws/lambda/nodejs:20",
	"nodejs22.x":      "public.ecr.aws/lambda/nodejs:22",
	"java17":          "public.ecr.aws/lambda/java:17",
	"java21":          "public.ecr.aws/lambda/java:21",
	"ruby3.2":         "public.ecr.aws/lambda/ruby:3.2",
	"ruby3.3":         "public.ecr.aws/lambda/ruby:3.3",
	"dotnet8":         "public.ecr.aws/lambda/dotnet:8",
	"provided.al2":    "public.ecr.aws/lambda/provided:al2",
	"provided.al2023": "public.ecr.aws/lambda/provided:al2023",
}

// lambdaFunction is the stored shape. The field names are the wire's,
// because most of them are echoed straight back into
// GetFunctionConfiguration -- which the provider reads on every refresh.
type lambdaFunction struct {
	FunctionName     string         `json:"FunctionName"`
	FunctionArn      string         `json:"FunctionArn"`
	Runtime          string         `json:"Runtime"`
	Role             string         `json:"Role"`
	Handler          string         `json:"Handler"`
	CodeSize         int64          `json:"CodeSize"`
	Description      string         `json:"Description"`
	Timeout          int            `json:"Timeout"`
	MemorySize       int            `json:"MemorySize"`
	LastModified     string         `json:"LastModified"`
	CodeSha256       string         `json:"CodeSha256"`
	Version          string         `json:"Version"`
	Environment      map[string]any `json:"Environment,omitempty"`
	TracingConfig    map[string]any `json:"TracingConfig,omitempty"`
	RevisionId       string         `json:"RevisionId"`
	PackageType      string         `json:"PackageType"`
	Architectures    []string       `json:"Architectures"`
	EphemeralStorage map[string]any `json:"EphemeralStorage,omitempty"`
	LoggingConfig    map[string]any `json:"LoggingConfig,omitempty"`
	// ImageConfigResponse is an Image function's ImageConfig as
	// GetFunctionConfiguration reports it, wrapped one level as botocore's
	// model has it. The provider reads it back, so dropping it was a plan
	// diff as well as a container that ignored it.
	ImageConfigResponse *imageConfigResponse `json:"ImageConfigResponse,omitempty"`
	// Layers is what GetFunctionConfiguration reports: an object per
	// layer with its ARN and code size, NOT the bare ARN list the create
	// accepted. Two shapes for one field, in and out, which is a thing
	// the provider depends on -- it flattens this into `layers` and
	// compares against the ARNs its configuration holds.
	Layers []map[string]any `json:"Layers,omitempty"`

	DeadLetterConfig *deadLetterConfig `json:"DeadLetterConfig,omitempty"`
	VpcConfig        *lambdaVPC        `json:"VpcConfig,omitempty"`

	// State is what the provider waits on before it will invoke anything.
	State            string `json:"State"`
	StateReason      string `json:"StateReason,omitempty"`
	StateReasonCode  string `json:"StateReasonCode,omitempty"`
	LastUpdateStatus string `json:"LastUpdateStatus"`

	// Nimbus's own bookkeeping, outside the API's shape.
	NimbusTags        map[string]string `json:"nimbusTags,omitempty"`
	NimbusPolicy      map[string]any    `json:"nimbusPolicy,omitempty"`
	NimbusInvocations int               `json:"nimbusInvocations"`
	NimbusLogGroup    string            `json:"nimbusLogGroup"`
	// NimbusURLConfig is the function URL's configuration, when one has
	// been created. A field on the function rather than a resource of its
	// own, because that is what it is in AWS: a sub-resource addressed
	// under the function and deleted with it. See lambda_url.go.
	NimbusURLConfig *functionURLConfig `json:"nimbusUrlConfig,omitempty"`
	// NimbusImage is recorded on a PUBLISHED VERSION so its container can
	// be started later. It is re-derivable from Runtime for a Zip
	// function and not at all for a PackageType: Image one, so it is
	// stored rather than guessed. On the live function it is set only for
	// an Image function, whose image a restart or an update must find
	// again; a Zip function's live image follows from its runtime.
	NimbusImage string `json:"nimbusImage,omitempty"`
	// NimbusReserved is the reserved-concurrency ceiling, or nil for
	// none. A POINTER because zero is a real and meaningful setting --
	// "allow nothing", which is how a function is switched off -- so
	// "unset" and "zero" must not be the same value. See
	// lambda_concurrency.go.
	NimbusReserved *int `json:"nimbusReserved,omitempty"`
	// NimbusProvisioned holds the provisioned-concurrency configurations
	// by qualifier. On the function because that is what they are in
	// AWS: sub-resources addressed under it and deleted with it.
	NimbusProvisioned map[string]*provisionedConfig `json:"nimbusProvisioned,omitempty"`
	// NimbusInvokeConfigs holds the asynchronous settings by qualifier.
	NimbusInvokeConfigs map[string]*invokeConfig `json:"nimbusInvokeConfigs,omitempty"`
}

func (s *Server) lambdaARN(name string) string {
	return arn("lambda", s.cfg.Region, s.cfg.AccountID, "function:"+name)
}

// serveLambda routes on the path. The leading version segment is dropped:
// which version a call uses is AWS's history, not information.
func (s *Server) serveLambda(w http.ResponseWriter, r *http.Request) string {
	parts := pathParts(r.URL.Path)
	var aerr *apiError

	switch {
	case len(parts) == 2 && parts[1] == "functions" && r.Method == http.MethodPost:
		aerr = s.createFunction(w, r)
	case len(parts) == 2 && parts[1] == "functions" && r.Method == http.MethodGet:
		aerr = s.listFunctions(w)
	case len(parts) == 3 && parts[1] == "functions" && r.Method == http.MethodGet:
		aerr = s.getFunction(w, r, parts[2])
	case len(parts) == 3 && parts[1] == "functions" && r.Method == http.MethodDelete:
		aerr = s.deleteFunction(w, r, parts[2])

	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "configuration" && r.Method == http.MethodGet:
		aerr = s.getFunctionConfiguration(w, r, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "configuration" && r.Method == http.MethodPut:
		aerr = s.updateFunctionConfiguration(w, r, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "code" && r.Method == http.MethodPut:
		aerr = s.updateFunctionCode(w, r, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "invocations":
		aerr = s.invokeFunction(w, r, parts[2])
	// Published versions and aliases: a function's history, and the
	// stable names that point into it. See lambda_versions.go.
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "versions" && r.Method == http.MethodGet:
		aerr = s.listVersionsByFunction(w, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "versions" && r.Method == http.MethodPost:
		aerr = s.publishVersion(w, r, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "aliases" && r.Method == http.MethodPost:
		aerr = s.createAlias(w, r, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "aliases" && r.Method == http.MethodGet:
		aerr = s.listAliases(w, r, parts[2])
	case len(parts) == 5 && parts[1] == "functions" && parts[3] == "aliases" && r.Method == http.MethodGet:
		aerr = s.getAlias(w, parts[2], parts[4])
	case len(parts) == 5 && parts[1] == "functions" && parts[3] == "aliases" && r.Method == http.MethodPut:
		aerr = s.updateAlias(w, r, parts[2], parts[4])
	case len(parts) == 5 && parts[1] == "functions" && parts[3] == "aliases" && r.Method == http.MethodDelete:
		aerr = s.deleteAlias(w, parts[2], parts[4])

	// A function URL: an HTTPS endpoint straight onto the handler. POST
	// creates and PUT updates, and both write the whole configuration.
	// See lambda_url.go, and note the path version is 2021-10-31 where
	// an invoke is 2015-03-31 -- Lambda versions its paths per operation.
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "url" && r.Method == http.MethodPost:
		aerr = s.createFunctionURL(w, r, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "url" && r.Method == http.MethodPut:
		aerr = s.createFunctionURL(w, r, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "url" && r.Method == http.MethodGet:
		aerr = s.getFunctionURL(w, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "url" && r.Method == http.MethodDelete:
		aerr = s.deleteFunctionURL(w, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "urls" && r.Method == http.MethodGet:
		aerr = s.listFunctionURLs(w, parts[2])

	// A resource policy. The provider reads it after a create and is
	// written to tolerate exactly ResourceNotFoundException when there is
	// none -- the Key Vault certificate-contacts lesson again.
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "policy" && r.Method == http.MethodGet:
		aerr = s.getFunctionPolicy(w, parts[2])
	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "policy" && r.Method == http.MethodPost:
		aerr = s.addFunctionPermission(w, r, parts[2])
	case len(parts) == 5 && parts[1] == "functions" && parts[3] == "policy" && r.Method == http.MethodDelete:
		aerr = s.removeFunctionPermission(w, parts[2], parts[4])

	// Event source mappings: the poller that invokes a function from a
	// stream. A top-level collection, not a sub-resource of the function,
	// because a mapping is its own resource with its own lifecycle. See
	// lambda_esm.go.
	case len(parts) == 2 && parts[1] == "event-source-mappings" && r.Method == http.MethodPost:
		aerr = s.createEventSourceMapping(w, r)
	case len(parts) == 2 && parts[1] == "event-source-mappings" && r.Method == http.MethodGet:
		aerr = s.listEventSourceMappings(w, r)
	case len(parts) == 3 && parts[1] == "event-source-mappings" && r.Method == http.MethodGet:
		aerr = s.getEventSourceMapping(w, parts[2])
	case len(parts) == 3 && parts[1] == "event-source-mappings" && r.Method == http.MethodPut:
		aerr = s.updateEventSourceMapping(w, r, parts[2])
	case len(parts) == 3 && parts[1] == "event-source-mappings" && r.Method == http.MethodDelete:
		aerr = s.deleteEventSourceMapping(w, parts[2])

	case len(parts) == 4 && parts[1] == "functions" && parts[3] == "event-invoke-config" &&
		(r.Method == http.MethodGet || r.Method == http.MethodPut || r.Method == http.MethodPost || r.Method == http.MethodDelete):
		aerr = s.serveInvokeConfig(w, r, parts[2], false)
	case len(parts) == 5 && parts[1] == "functions" && parts[3] == "event-invoke-config" && parts[4] == "list" && r.Method == http.MethodGet:
		aerr = s.serveInvokeConfig(w, r, parts[2], true)

	// Concurrency: how many copies may run at once. Two families with
	// two path versions, dispatched in lambda_concurrency.go.
	case len(parts) == 4 && parts[1] == "functions" &&
		(parts[3] == "concurrency" || parts[3] == "provisioned-concurrency" ||
			parts[3] == "provisioned-concurrency-configs"):
		var handled bool
		if aerr, handled = s.serveLambdaConcurrency(w, r, parts); !handled {
			aerr = &apiError{Status: 404, Code: "ResourceNotFoundException",
				Message: fmt.Sprintf("Nimbus does not implement %s %s for Lambda yet",
					r.Method, r.URL.Path)}
		}

	// Layers: a zip the runtime finds at /opt. Their own path version
	// (2018-10-31) and their own collection, dispatched in
	// lambda_layers.go, which reports whether it recognised the path so
	// an unknown one still reaches the default below.
	case len(parts) >= 2 && parts[1] == "layers":
		var handled bool
		if aerr, handled = s.serveLambdaLayers(w, r, parts); !handled {
			aerr = &apiError{Status: 404, Code: "ResourceNotFoundException",
				Message: fmt.Sprintf("Nimbus does not implement %s %s for Lambda layers yet",
					r.Method, r.URL.Path)}
		}

	case len(parts) == 3 && parts[1] == "tags":
		aerr = s.lambdaTags(w, r, parts[2])

	// Code signing is read on a refresh and is simply not configured.
	case len(parts) == 4 && parts[3] == "code-signing-config" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{})

	default:
		aerr = &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: fmt.Sprintf("Nimbus does not implement %s %s for Lambda yet", r.Method, r.URL.Path)}
	}

	if aerr != nil {
		writeJSONError(w, aerr)
		return "lambda " + r.Method + " " + r.URL.Path + ": " + aerr.Code
	}
	return ""
}

func (s *Server) loadFunction(name string) (*lambdaFunction, *apiError) {
	// A client may name a function by name, by ARN or by a qualified ARN.
	name = lambdaName(name)
	res, err := s.store.Get(s.lambdaARN(name))
	if err != nil || res.Type != typeLambdaFunction {
		return nil, &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: "Function not found: " + s.lambdaARN(name)}
	}
	var fn lambdaFunction
	if err := json.Unmarshal(res.Body, &fn); err != nil {
		return nil, &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
	}
	return &fn, nil
}

// lambdaName reduces whatever a client used to the bare function name.
func lambdaName(ref string) string {
	if decoded, err := url.PathUnescape(ref); err == nil {
		ref = decoded
	}
	if strings.HasPrefix(ref, "arn:") {
		parts := strings.Split(ref, ":")
		// arn:aws:lambda:region:account:function:name[:qualifier]
		if len(parts) >= 7 {
			return parts[6]
		}
	}
	return ref
}

func (s *Server) saveFunction(fn *lambdaFunction) *apiError {
	body, err := json.Marshal(fn)
	if err != nil {
		return &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
	}
	s.store.Put(&core.Resource{
		Cloud: "aws", ID: fn.FunctionArn, Type: typeLambdaFunction, Name: fn.FunctionName,
		ParentID: s.accountARN(), Location: s.cfg.Region, Backing: "real", Body: body,
	})
	return nil
}

func (s *Server) createFunction(w http.ResponseWriter, r *http.Request) *apiError {
	var req struct {
		FunctionName  string             `json:"FunctionName"`
		Runtime       string             `json:"Runtime"`
		Role          string             `json:"Role"`
		Handler       string             `json:"Handler"`
		Description   string             `json:"Description"`
		Timeout       int                `json:"Timeout"`
		MemorySize    int                `json:"MemorySize"`
		Environment   map[string]any     `json:"Environment"`
		Tags          map[string]string  `json:"Tags"`
		Architectures []string           `json:"Architectures"`
		PackageType   string             `json:"PackageType"`
		ImageConfig   *lambdaImageConfig `json:"ImageConfig"`
		// Publish is how `publish = true` really works: the flag rides in
		// the CREATE body and the provider never POSTs to .../versions.
		// Measured against aws provider 5.100.0.
		Publish bool `json:"Publish"`
		// Layers arrives as a list of version ARNs, in the order they
		// should merge into /opt.
		Layers []string `json:"Layers"`
		// ReservedConcurrentExecutions rides in the CREATE body as well
		// as having an endpoint of its own -- the same shape as
		// `Publish`, measured the same way. A pointer because zero is a
		// real setting.
		ReservedConcurrentExecutions *int `json:"ReservedConcurrentExecutions"`
		Code                         struct {
			ZipFile  string `json:"ZipFile"`
			S3Bucket string `json:"S3Bucket"`
			S3Key    string `json:"S3Key"`
			ImageUri string `json:"ImageUri"`
		} `json:"Code"`
	}
	var settings map[string]any
	if err := readJSON(r, &settings); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	if err := json.Unmarshal(jsonBytes(settings), &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	if req.FunctionName == "" {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "FunctionName is required"}
	}
	if s.store.Exists(s.lambdaARN(req.FunctionName)) {
		return &apiError{Status: 409, Code: "ResourceConflictException",
			Message: "Function already exist: " + req.FunctionName}
	}
	// A PackageType: Image function's image IS its code, so it carries no
	// zip. Measured 2026-12-11 with aws-cli 1.40.33: `create-function
	// --package-type Image --code ImageUri=...` was refused "Code must
	// contain either ZipFile or S3Bucket and S3Key".
	isImage := req.PackageType == "Image"
	if isImage && req.Code.ImageUri == "" {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "A function with PackageType Image needs Code.ImageUri"}
	}
	image, aerr := lambdaImage(req.Runtime, req.Code.ImageUri)
	if aerr != nil {
		return aerr
	}
	var code []byte
	if !isImage {
		code, aerr = s.lambdaCode(req.Code.ZipFile, req.Code.S3Bucket, req.Code.S3Key)
		if aerr != nil {
			return aerr
		}
	}
	// The layers are resolved HERE rather than in the background
	// goroutine, so a reference to a layer that does not exist fails the
	// create with a reason the client can read, instead of leaving a
	// function in Failed with the explanation only in its StateReason.
	layers, aerr := s.layerConfig(req.Layers)
	if aerr != nil {
		return aerr
	}

	fn := &lambdaFunction{
		FunctionName: req.FunctionName,
		FunctionArn:  s.lambdaARN(req.FunctionName),
		Runtime:      req.Runtime,
		Role:         req.Role,
		Handler:      req.Handler,
		Description:  req.Description,
		CodeSize:     int64(len(code)),
		Timeout:      orZero(req.Timeout, 3),
		MemorySize:   orZero(req.MemorySize, 128),
		Environment:  req.Environment,
		// Derived from the code, not generated: the provider compares it
		// between reads to decide whether the code changed, so a fresh
		// value on every read would mean a perpetual diff.
		CodeSha256: sha256Base64(code),
		Version:    "$LATEST",
		// An Image function's image is recorded because nothing else can
		// re-derive it: a restart or a version needs it again.
		NimbusImage:      liveFunctionImage(isImage, image),
		RevisionId:       uuidLike(),
		PackageType:      orDefault(req.PackageType, "Zip"),
		Architectures:    req.Architectures,
		TracingConfig:    map[string]any{"Mode": "PassThrough"},
		EphemeralStorage: map[string]any{"Size": 512},
		LoggingConfig: map[string]any{
			"LogFormat": "Text", "LogGroup": "/aws/lambda/" + req.FunctionName,
		},
		LastModified:     lambdaTime(),
		State:            "Pending",
		LastUpdateStatus: "Successful",
		NimbusTags:       req.Tags,
		NimbusLogGroup:   "/aws/lambda/" + req.FunctionName,
		Layers:           layers,
		NimbusReserved:   req.ReservedConcurrentExecutions,
	}
	if len(fn.Architectures) == 0 {
		fn.Architectures = []string{"x86_64"}
	}
	if isImage && req.ImageConfig != nil {
		fn.ImageConfigResponse = &imageConfigResponse{ImageConfig: req.ImageConfig}
	}
	if isImage {
		// Derived from the image reference, not generated: the provider
		// compares it between reads. Real Lambda reports the image's
		// digest, which Nimbus does not resolve.
		fn.CodeSha256 = sha256Base64([]byte(image))
	}
	if _, aerr := s.applySettings(fn, settings); aerr != nil {
		return aerr
	}
	if !isImage {
		if err := s.lambda.Stage(fn.FunctionArn, code); err != nil {
			return &apiError{Status: 500, Code: "ServiceException", Message: "storing the code: " + err.Error()}
		}
	}
	if aerr := s.saveFunction(fn); aerr != nil {
		return aerr
	}
	// The log group exists from the moment the function does, which is what
	// `aws logs tail` expects even before the first invocation.
	s.ensureLogGroup(fn.NimbusLogGroup)

	// Publishing happens BEFORE the response, because the provider reads
	// `version` and `qualified_arn` out of it and never looks again.
	//
	// Only the RESPONSE carries the number; the stored function stays
	// $LATEST. See publishOnCreate.
	answer := fn
	if req.Publish {
		if number := s.publishOnCreate(fn, code); number != "" {
			published := *fn
			published.Version = number
			published.FunctionArn = s.lambdaVersionARN(fn.FunctionName, number)
			answer = &published
		}
	}

	// Starting a container takes seconds and a first pull takes minutes, so
	// the create answers now with State: Pending and the provider waits for
	// Active -- the same shape as an EKS cluster.
	s.background(func() { s.startFunction(fn.FunctionName) })

	writeJSON(w, 201, answer)
	return nil
}

// lambdaImage picks the runtime image, and refuses a runtime nobody mapped
// rather than starting something that cannot work.
func lambdaImage(runtime, imageURI string) (string, *apiError) {
	if imageURI != "" {
		// A container-image function brings its own.
		return imageURI, nil
	}
	if image, ok := runtimeImages[runtime]; ok {
		return image, nil
	}
	known := make([]string, 0, len(runtimeImages))
	for name := range runtimeImages {
		known = append(known, name)
	}
	sort.Strings(known)
	return "", &apiError{Status: 400, Code: "InvalidParameterValueException",
		Message: fmt.Sprintf("Nimbus has no image for the runtime %q. It runs AWS's own base "+
			"images, so the runtimes it knows are: %s", runtime, strings.Join(known, ", "))}
}

// lambdaCode resolves the deployment package, from the request or from our
// own S3 -- which is the whole point of having built S3 first.
func (s *Server) lambdaCode(zipB64, bucket, key string) ([]byte, *apiError) {
	if zipB64 != "" {
		code, err := base64.StdEncoding.DecodeString(zipB64)
		if err != nil {
			return nil, &apiError{Status: 400, Code: "InvalidParameterValueException",
				Message: "Could not unzip uploaded file. Please check your file, then try to upload again."}
		}
		return code, nil
	}
	if bucket != "" && key != "" {
		data, _, ok := s.objects.get(bucket, key)
		if !ok {
			return nil, &apiError{Status: 400, Code: "InvalidParameterValueException",
				Message: "Error occurred while GetObject. S3 Error Code: NoSuchKey"}
		}
		return data, nil
	}
	return nil, &apiError{Status: 400, Code: "InvalidParameterValueException",
		Message: "Code must contain either ZipFile or S3Bucket and S3Key"}
}

// startFunction brings a function's container up as its saved record
// describes it, and records how that went. It is what follows a create, a
// change of code and a change of configuration, and what a restart runs again
// for one that was cut short: everything it needs is in the record, in the
// package staged beside the code, or in the code itself.
func (s *Server) startFunction(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return
	}
	if err := s.runFunction(ctx, fn); err != nil {
		if !s.store.Wanted(fn.FunctionArn) {
			s.lambda.RemoveCode(fn.FunctionArn) // unpacked behind the delete
		}
		// State and reason in one write, so no reader sees one alone.
		_ = s.store.Update(fn.FunctionArn, func(body map[string]any) error {
			body["State"] = "Failed"
			body["StateReason"] = err.Error()
			body["StateReasonCode"] = "InternalError"
			if body["LastUpdateStatus"] == updateInProgress {
				body["LastUpdateStatus"] = "Failed"
			}
			return nil
		})
		return
	}
	_ = s.store.Update(fn.FunctionArn, func(body map[string]any) error {
		body["State"] = "Active"
		body["LastUpdateStatus"] = "Successful"
		delete(body, "StateReason")
		delete(body, "StateReasonCode")
		return nil
	})
}

// updateInProgress is a function whose last accepted change is still being
// carried out; statePendingLambda is one still being created, or whose code is
// being replaced.
const (
	updateInProgress   = "InProgress"
	statePendingLambda = "Pending"
)

// runFunction starts a function's container, replacing the one it has.
func (s *Server) runFunction(ctx context.Context, fn *lambdaFunction) error {
	image := fn.NimbusImage
	if image == "" {
		var aerr *apiError
		if image, aerr = lambdaImage(fn.Runtime, ""); aerr != nil {
			return errors.New(aerr.Message)
		}
	}
	// The container is replaced rather than reloaded: its bind mount points
	// at the code, and a runtime that has already imported the old module
	// would keep serving it.
	if running := s.lambda.Get(fn.FunctionArn); running != nil {
		s.lambda.Stop(ctx, running)
	}
	// An Image function brings its code in the image, so nothing is
	// unpacked and nothing is mounted over /var/task.
	if !fn.isImage() {
		if err := s.lambda.UnpackStaged(fn.FunctionArn); err != nil {
			return err
		}
	}
	// Every layer merges into ONE tree, in the order the function listed
	// them, because /opt is a single path -- see funcs.UnpackAll. A
	// function with no layers gets no tree and nothing mounted there, so
	// the image's own /opt is left alone. The tree is rebuilt, not reused:
	// the configuration may name a different set now.
	layerDir, aerr := s.unpackLayers(fn)
	if aerr != nil {
		return errors.New(aerr.Message)
	}
	entrypoint, command, workdir := fn.containerShape()
	return s.lambda.Start(ctx, &funcs.Function{
		ResourceID: fn.FunctionArn,
		Name:       fn.FunctionName,
		Image:      image,
		Command:    command,
		Entrypoint: entrypoint,
		WorkDir:    workdir,
		Dir:        s.codeDirFor(fn),
		LayerDir:   layerDir,
		Env:        s.lambdaEnv(fn),
	})
}

// lambdaEnv is the handler's environment: what the client asked for, plus
// the variables that let a function talk to Nimbus.
//
// AWS_ENDPOINT_URL is the one that matters. Every current SDK reads it, so
// a handler written against real AWS reaches THIS server with no code
// change -- and it points at host.docker.internal, because inside the
// container localhost is the container.
func (s *Server) lambdaEnv(fn *lambdaFunction) map[string]string {
	env := map[string]string{}
	if vars, ok := fn.Environment["Variables"].(map[string]any); ok {
		for k, v := range vars {
			env[k] = str(v)
		}
	}
	endpoint := s.cfg.PublicURL
	endpoint = strings.Replace(endpoint, "localhost", "host.docker.internal", 1)
	endpoint = strings.Replace(endpoint, "127.0.0.1", "host.docker.internal", 1)

	defaults := map[string]string{
		"AWS_ENDPOINT_URL":   endpoint,
		"AWS_DEFAULT_REGION": s.cfg.Region,
		"AWS_REGION":         s.cfg.Region,
		// Path-style, because Nimbus's S3 is addressed that way: a
		// bucket.host name would need DNS and a certificate.
		"AWS_S3_FORCE_PATH_STYLE":  "true",
		"AWS_LAMBDA_FUNCTION_NAME": fn.FunctionName,
	}
	// What the emulator enforces and the handler's context reports. Without
	// them it assumes 300 seconds and 3008 MB.
	env["AWS_LAMBDA_FUNCTION_TIMEOUT"] = strconv.Itoa(fn.Timeout)
	env["AWS_LAMBDA_FUNCTION_MEMORY_SIZE"] = strconv.Itoa(fn.MemorySize)
	if fn.logsJSON() {
		// What the runtimes read to write their own lines as JSON.
		defaults["AWS_LAMBDA_LOG_FORMAT"] = "JSON"
		defaults["AWS_LAMBDA_LOG_LEVEL"] = str(fn.LoggingConfig["ApplicationLogLevel"])
	}
	for k, v := range s.executionRoleCredentials(fn) {
		defaults[k] = v
	}
	// A variable the client set wins: it may be pointing somewhere on
	// purpose, and silently overriding it would be baffling.
	for k, v := range defaults {
		if _, ok := env[k]; !ok {
			env[k] = v
		}
	}
	return env
}

// --- small helpers --------------------------------------------------------

// lambdaTime is the format Lambda stamps LastModified with: RFC3339 with
// milliseconds and a "+0000" offset rather than a "Z".
func lambdaTime() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000-0700")
}

// shutdownLambdas removes every function container this cloud started,
// including one whose start failed. A failed start is never registered, and
// its container is kept for `docker logs` until the function is deleted;
// on a stop WITHOUT --persist nothing will ever adopt or delete it, so it
// goes with the rest. Shutdown returns before this on --persist, which is
// what lets a restart adopt it instead.
func (s *Server) shutdownLambdas(ctx context.Context) {
	// The door first, then the sweep: a start still inside `docker run`
	// creates its container AFTER RemoveOwned has looked, and the docker
	// CLI child outlives this process. See funcs/shutdown.go.
	s.lambda.CloseForShutdown(ctx)
	for _, fn := range s.lambda.All() {
		s.lambda.Stop(ctx, fn)
	}
	s.lambda.RemoveOwned(ctx, s.store.OwnedBy("aws"))
}

// lambdaDir is where function code is kept: beside the rest of the state
// with --persist, in a temporary directory otherwise. A bind mount needs a
// real path either way.
func lambdaDir(dataDir string) string {
	if dataDir != "" {
		return filepath.Join(dataDir, "lambda")
	}
	return filepath.Join(os.TempDir(), "nimbus-aws", "lambda")
}

// isImage reports a PackageType: Image function, whose image carries its
// code: no zip, no /var/task mount, and the image's own CMD as its handler.
func (fn *lambdaFunction) isImage() bool { return fn.PackageType == "Image" }

// liveFunctionImage is what NimbusImage records on a live function: the image for an
// Image function, and nothing for a Zip one, whose image follows from its
// runtime.
func liveFunctionImage(isImage bool, image string) string {
	if isImage {
		return image
	}
	return ""
}

// codeDirFor is the directory mounted at /var/task, or empty for an Image
// function, which mounts nothing there.
func (s *Server) codeDirFor(fn *lambdaFunction) string {
	if fn.isImage() {
		return ""
	}
	return s.lambda.CodeDir(fn.FunctionArn)
}

// lambdaImageConfig is a container-image function's ImageConfig: botocore's
// model calls the fields "Configuration values that override the container
// image Dockerfile settings".
type lambdaImageConfig struct {
	EntryPoint       []string `json:"EntryPoint,omitempty"`
	Command          []string `json:"Command,omitempty"`
	WorkingDirectory string   `json:"WorkingDirectory,omitempty"`
}

type imageConfigResponse struct {
	ImageConfig *lambdaImageConfig `json:"ImageConfig,omitempty"`
}

// containerShape is what the function's container is started with: the
// entrypoint and working directory to override (empty keeps the image's),
// and the arguments after the image.
//
// A Zip function's arguments are its handler, which every AWS base image
// reads as its CMD. An Image function runs the image's own CMD unless its
// ImageConfig says otherwise. EntryPoint is a LIST while docker's
// --entrypoint takes one string, so its first element goes there and the
// rest lead the arguments, followed by Command. Docker's --entrypoint also
// clears the image's CMD, so an EntryPoint with no Command runs no CMD at
// all; what real Lambda does in that case is not sourced offline.
func (fn *lambdaFunction) containerShape() (entrypoint string, command []string, workdir string) {
	if !fn.isImage() {
		if fn.Handler == "" {
			return "", nil, ""
		}
		return "", []string{fn.Handler}, ""
	}
	if fn.ImageConfigResponse == nil || fn.ImageConfigResponse.ImageConfig == nil {
		return "", nil, ""
	}
	ic := fn.ImageConfigResponse.ImageConfig
	if len(ic.EntryPoint) > 0 {
		entrypoint = ic.EntryPoint[0]
		command = append(command, ic.EntryPoint[1:]...)
	}
	command = append(command, ic.Command...)
	if len(command) == 0 {
		command = nil
	}
	return entrypoint, command, ic.WorkingDirectory
}
