package aws

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Lambda function URLs: an HTTPS endpoint straight onto a handler, with no
// API Gateway in front of it.
//
// Two halves, and the second is where the protocol actually lives.
//
// # The configuration
//
// Four endpoints under `/{version}/functions/{name}/url`, plus a listing.
// Note the version: Lambda's paths are versioned PER OPERATION, and these
// are `2021-10-31` where an invoke is `2015-03-31` and tags are
// `2017-03-31`. The router matches on the collection rather than the
// version, so nothing here depends on which it is.
//
// # The URL itself, and why it is not AWS's shape
//
// Real AWS gives `https://{id}.lambda-url.{region}.on.aws/`. Nimbus
// cannot: AWS is served over plain HTTP here on purpose -- path-style S3
// needs no certificate and no DNS -- and a per-function hostname would
// need both. So a function URL is a path on Nimbus's own AWS port, the
// same bargain `gcloud run`'s proxy makes in `internal/gcp`. The ID in it
// is DERIVED from the function's ARN rather than random, because the
// provider stores `function_url` and reads it back on every refresh: a
// value that moved between reads is a permanent diff, which is the
// Content-MD5 rule.
//
// # A function URL is NOT a proxy
//
// This is the part worth knowing. The request is converted into a
// **payload format 2.0** event -- `rawPath`, `requestContext.http.method`,
// headers lower-cased and joined -- and the handler's return value is
// interpreted, not forwarded:
//
//   - a `{statusCode, headers, body, isBase64Encoded}` object becomes that
//     HTTP response;
//   - anything else becomes `200 application/json` carrying it verbatim,
//     which is what real Lambda does for a handler that just returns a
//     value.
//
// So a handler written for a function URL sees exactly what it would in
// real AWS, and one written for `Invoke` keeps working through it.

// lambdaURLPrefix is where function URLs answer. Its own prefix, matched
// before anything looks at a credential scope, because a function URL is
// called by anything holding the URL -- a browser, curl, another service
// -- and `AuthType: NONE` means it carries no credentials at all.
const lambdaURLPrefix = "/_nimbus/lambda-url/"

// functionURLConfig is the configuration as a client reads it.
type functionURLConfig struct {
	FunctionURL      string          `json:"FunctionUrl"`
	FunctionArn      string          `json:"FunctionArn"`
	AuthType         string          `json:"AuthType"`
	InvokeMode       string          `json:"InvokeMode"`
	Cors             json.RawMessage `json:"Cors,omitempty"`
	CreationTime     string          `json:"CreationTime"`
	LastModifiedTime string          `json:"LastModifiedTime"`
}

// urlIDFor is the opaque id in a function URL. Derived from the ARN, so
// two reads agree -- see the note at the top of this file.
func urlIDFor(arn string) string {
	return strings.ToLower(stableID("lambda-url/"+arn, 32))
}

func (s *Server) functionURL(arn string) string {
	return s.cfg.PublicURL + lambdaURLPrefix + urlIDFor(arn)
}

// putFunctionURL is POST, which makes a function's one URL, and PUT, which
// changes what it names and keeps the rest.
func (s *Server) putFunctionURL(w http.ResponseWriter, r *http.Request, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	var req struct{ AuthType, InvokeMode, Cors json.RawMessage }
	if err := readJSON(r, &req); err != nil {
		return errorf(400, "InvalidParameterValueException", "Could not parse request body into json: %v", err)
	}
	now, making := lambdaTime(), r.Method == http.MethodPost
	var made functionURLConfig
	err := updateTyped(s, fn.FunctionArn, func(fn *lambdaFunction) {
		switch had := fn.NimbusURLConfig; {
		case making && had != nil:
			aerr = errorf(409, "ResourceConflictException", "Failed to create function url config for [functionArn = %s]. Error message:  FunctionUrlConfig exists for this Lambda function", fn.FunctionArn)
			return
		case making:
			// AWS_IAM is recorded; see serveFunctionURL for what it does.
			made = functionURLConfig{FunctionURL: s.functionURL(fn.FunctionArn) + "/", FunctionArn: fn.FunctionArn,
				AuthType: "NONE", InvokeMode: "BUFFERED", CreationTime: now}
		case had == nil:
			aerr = errorf(404, "ResourceNotFoundException", "The resource you requested does not exist.")
			return
		default:
			made = *had
		}
		made.LastModifiedTime = now
		if aerr = made.apply(req.AuthType, req.InvokeMode, req.Cors); aerr == nil {
			fn.NimbusURLConfig = &made
		}
	})
	if err != nil {
		return notFoundJSON("function", name)
	}
	if aerr != nil {
		return aerr
	}
	status := http.StatusOK
	if making {
		status = http.StatusCreated
	}
	writeJSON(w, status, made)
	return nil
}

func (c *functionURLConfig) apply(auth, mode, cors json.RawMessage) *apiError {
	for _, f := range []struct {
		name string
		sent json.RawMessage
		into *string
		may  []string
	}{{"AuthType", auth, &c.AuthType, []string{"NONE", "AWS_IAM"}}, {"InvokeMode", mode, &c.InvokeMode, []string{"BUFFERED", "RESPONSE_STREAM"}}} {
		if !isSentJSON(f.sent) {
			continue
		}
		if json.Unmarshal(f.sent, f.into) != nil || !slices.Contains(f.may, *f.into) {
			return errorf(400, "ValidationException", "%s is %s; it must be one of %s", f.name, f.sent, strings.Join(f.may, ", "))
		}
	}
	if isSentJSON(cors) {
		rule, aerr := urlCORS(cors)
		if aerr != nil {
			return aerr
		}
		if c.Cors = cors; rule == nil {
			c.Cors = nil // {} takes it away
		}
	}
	return nil
}

func isSentJSON(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

func (s *Server) getFunctionURL(w http.ResponseWriter, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	if fn.NimbusURLConfig == nil {
		// The code the provider is written to tolerate when there is no
		// URL configured -- the same shape GetPolicy needs, and Key
		// Vault's certificate contacts before it.
		return &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: "The resource you requested does not exist."}
	}
	writeJSON(w, 200, fn.NimbusURLConfig)
	return nil
}

func (s *Server) deleteFunctionURL(w http.ResponseWriter, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	_ = updateTyped(s, fn.FunctionArn, func(fn *lambdaFunction) { fn.NimbusURLConfig = nil })
	w.WriteHeader(204)
	return nil
}

func (s *Server) listFunctionURLs(w http.ResponseWriter, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	out := []any{}
	if fn.NimbusURLConfig != nil {
		out = append(out, fn.NimbusURLConfig)
	}
	writeJSON(w, 200, map[string]any{"FunctionUrlConfigs": out})
	return nil
}

// urlCORS reads a function URL's Cors, nil when there is none.
func urlCORS(raw json.RawMessage) (*corsRule, *apiError) {
	var c *struct {
		AllowOrigins, AllowMethods, AllowHeaders, ExposeHeaders []string
		AllowCredentials                                        bool
		MaxAge                                                  *int
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, errorf(400, "InvalidParameterValueException", "Cors: %v", err)
	}
	if c == nil || len(c.AllowOrigins) == 0 && len(c.AllowMethods) == 0 && len(c.AllowHeaders) == 0 &&
		len(c.ExposeHeaders) == 0 && !c.AllowCredentials && c.MaxAge == nil {
		return nil, nil
	}
	if c.MaxAge != nil && (*c.MaxAge < 0 || *c.MaxAge > 86400) {
		return nil, errorf(400, "InvalidParameterValueException", "Cors.MaxAge must be between 0 and 86400")
	}
	return &corsRule{AllowedOrigins: c.AllowOrigins, AllowedMethods: c.AllowMethods, AllowedHeaders: c.AllowHeaders,
		ExposeHeaders: c.ExposeHeaders, MaxAge: c.MaxAge, Credentials: c.AllowCredentials}, nil
}

// --- the endpoint itself ---------------------------------------------------

// urlEvent is payload format 2.0, the shape a function URL delivers.
type urlEvent struct {
	Version               string            `json:"version"`
	RawPath               string            `json:"rawPath"`
	RawQueryString        string            `json:"rawQueryString"`
	Headers               map[string]string `json:"headers"`
	QueryStringParameters map[string]string `json:"queryStringParameters,omitempty"`
	RequestContext        urlRequestContext `json:"requestContext"`
	Body                  string            `json:"body,omitempty"`
	IsBase64Encoded       bool              `json:"isBase64Encoded"`
}

type urlRequestContext struct {
	RequestID string  `json:"requestId"`
	TimeEpoch int64   `json:"timeEpoch"`
	HTTP      urlHTTP `json:"http"`
}

type urlHTTP struct {
	Method    string `json:"method"`
	Path      string `json:"path"`
	Protocol  string `json:"protocol"`
	SourceIP  string `json:"sourceIp"`
	UserAgent string `json:"userAgent"`
}

// urlResponse is what a handler MAY return to shape the HTTP response.
type urlResponse struct {
	StatusCode      int               `json:"statusCode"`
	Headers         map[string]string `json:"headers"`
	Body            string            `json:"body"`
	IsBase64Encoded bool              `json:"isBase64Encoded"`
}

// serveFunctionURL answers a call to a function URL.
func (s *Server) serveFunctionURL(w http.ResponseWriter, r *http.Request) string {
	rest := strings.TrimPrefix(r.URL.Path, lambdaURLPrefix)
	id, path, _ := strings.Cut(rest, "/")
	if id == "" {
		http.Error(w, "no function url id in the path", http.StatusNotFound)
		return "function url: no id"
	}

	fn := s.functionForURLID(id)
	if fn == nil {
		// 404 rather than a Lambda error envelope: whoever called this
		// holds a URL, not an SDK, so an HTTP status is the answer they
		// can read.
		http.Error(w, "no function is configured at this url", http.StatusNotFound)
		return "function url: unknown id " + id
	}

	// With CORS configured the URL answers a preflight itself, and its headers
	// replace the function's own.
	var cors http.Header
	if origin := r.Header.Get("Origin"); origin != "" && fn.NimbusURLConfig != nil {
		if rule, _ := urlCORS(fn.NimbusURLConfig.Cors); rule != nil {
			cors = http.Header{}
			method, headers := r.Method, r.Header.Get("Access-Control-Request-Headers")
			preflight := method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""
			if preflight {
				method = r.Header.Get("Access-Control-Request-Method")
			}
			if match := corsMatch([]corsRule{*rule}, origin, method, headers); match != nil {
				match.allow(cors, origin, headers)
			}
			if preflight {
				for name, v := range cors {
					w.Header()[name] = v
				}
				w.WriteHeader(200)
				return ""
			}
		}
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 6<<20))
	if err != nil {
		http.Error(w, "reading the request body: "+err.Error(), http.StatusBadRequest)
		return "function url: unreadable body"
	}

	// Exactly one leading slash. A real function URL ends in "/", so a
	// caller appends `orders` and Nimbus sees `{id}/orders`, while one
	// that appends `/orders` sends `{id}//orders` -- and a handler
	// matching on `rawPath == "/orders"` would miss the second. Both are
	// ordinary things to type.
	event := s.buildURLEvent(r, "/"+strings.TrimLeft(path, "/"), body)
	payload, err := json.Marshal(event)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return "function url: event"
	}

	requestID := event.RequestContext.RequestID
	result, aerr := s.runResolved(r.Context(), fn, requestID, payload)
	switch {
	case aerr != nil && aerr.Status == http.StatusTooManyRequests:
		http.Error(w, aerr.Message, http.StatusTooManyRequests)
		return "function url: throttled"
	case aerr != nil && aerr.Status >= 500:
		http.Error(w, aerr.Message, http.StatusBadGateway)
		return "function url: invoke failed"
	case aerr != nil:
		// 503, because this is a working URL for a function that is not
		// up yet -- a caller should retry rather than conclude the URL is
		// wrong, which a 404 would say.
		http.Error(w, "the function is not running: "+aerr.Message, http.StatusServiceUnavailable)
		return "function url: " + fn.FunctionName + " not running"
	}

	w.Header().Set("X-Amzn-Requestid", requestID)
	// A handler that THREW is a 502 here, not a 200 carrying the error --
	// which is what real Lambda does for a function URL, where there is
	// no X-Amz-Function-Error header for a browser to read.
	if result.FunctionError != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"message":"Internal Server Error"}`))
		return "function url: handler error"
	}
	writeURLResponse(w, result.Payload, cors)
	return ""
}

// writeURLResponse interprets what the handler returned.
//
// A `{statusCode, ...}` object shapes the response; anything else becomes
// 200 application/json carrying the value verbatim, which is what real
// Lambda does for a handler that simply returns something. Told apart by
// whether statusCode is PRESENT -- not by whether the payload is an
// object, because a handler returning `{"ok": true}` is an object too and
// must not be mistaken for a response envelope.
//
// cors, when it is not nil, replaces whatever the handler said about origins.
func writeURLResponse(w http.ResponseWriter, payload []byte, cors http.Header) {
	settle := func() {
		if cors == nil {
			return
		}
		for name := range w.Header() {
			if strings.HasPrefix(name, "Access-Control-") {
				w.Header().Del(name)
			}
		}
		for name, v := range cors {
			w.Header()[name] = v
		}
	}
	var probe map[string]json.RawMessage
	if json.Unmarshal(payload, &probe) == nil {
		if _, ok := probe["statusCode"]; ok {
			var resp urlResponse
			if json.Unmarshal(payload, &resp) == nil {
				body := []byte(resp.Body)
				if resp.IsBase64Encoded {
					if decoded, err := base64.StdEncoding.DecodeString(resp.Body); err == nil {
						body = decoded
					}
				}
				for k, v := range resp.Headers {
					w.Header().Set(k, v)
				}
				if w.Header().Get("Content-Type") == "" {
					w.Header().Set("Content-Type", "application/json")
				}
				status := resp.StatusCode
				if status == 0 {
					status = 200
				}
				settle()
				w.WriteHeader(status)
				_, _ = w.Write(body)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	settle()
	w.WriteHeader(200)
	_, _ = w.Write(payload)
}

// buildURLEvent converts an HTTP request into payload format 2.0.
func (s *Server) buildURLEvent(r *http.Request, path string, body []byte) urlEvent {
	headers := map[string]string{}
	for name, values := range r.Header {
		// LOWER-CASED, and several values joined with a comma: that is
		// what format 2.0 specifies, and a handler looking up
		// `headers["content-type"]` finds nothing otherwise. The same
		// trap Azure blob metadata and S3 object metadata both have.
		headers[strings.ToLower(name)] = strings.Join(values, ",")
	}
	query := map[string]string{}
	for name, values := range r.URL.Query() {
		query[name] = strings.Join(values, ",")
	}
	event := urlEvent{
		Version:        "2.0",
		RawPath:        path,
		RawQueryString: r.URL.RawQuery,
		Headers:        headers,
		RequestContext: urlRequestContext{
			RequestID: uuidLike(),
			TimeEpoch: time.Now().UnixMilli(),
			HTTP: urlHTTP{
				Method:    r.Method,
				Path:      path,
				Protocol:  strOr(r.Proto, "HTTP/1.1"),
				SourceIP:  sourceIP(r),
				UserAgent: r.Header.Get("User-Agent"),
			},
		},
	}
	if len(query) > 0 {
		event.QueryStringParameters = query
	}
	if len(body) > 0 {
		// Text goes through as text and anything else as base64, with
		// isBase64Encoded saying which -- a handler reads that field to
		// know whether to decode.
		if utf8Printable(body) {
			event.Body = string(body)
		} else {
			event.Body = base64.StdEncoding.EncodeToString(body)
			event.IsBase64Encoded = true
		}
	}
	return event
}

// functionForURLID finds the function whose URL id this is.
//
// By walking the functions rather than keeping an index: an index beside
// the store is the shape that broke CloudWatch log groups across a
// restart, and there are never many functions.
func (s *Server) functionForURLID(id string) *lambdaFunction {
	for _, fn := range s.functionsWithURLs() {
		if fn.NimbusURLConfig == nil {
			continue
		}
		if urlIDFor(fn.FunctionArn) == id {
			return fn
		}
	}
	return nil
}

// functionsWithURLs reads every function out of the store.
func (s *Server) functionsWithURLs() []*lambdaFunction {
	var out []*lambdaFunction
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == typeLambdaFunction }) {
		var fn lambdaFunction
		if json.Unmarshal(res.Body, &fn) == nil {
			out = append(out, &fn)
		}
	}
	return out
}

func strOr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

// utf8Printable reports whether a body can travel as text. A NUL byte is
// the clearest sign it cannot; a full UTF-8 validation would reject
// legitimate latin-1 text a handler could still read.
func utf8Printable(b []byte) bool {
	for _, c := range b {
		if c == 0 {
			return false
		}
	}
	return true
}
