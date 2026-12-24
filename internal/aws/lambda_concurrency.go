package aws

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
)

// Lambda concurrency: how many copies of a handler may run at once.
//
// Two separate settings with two separate path versions, and only one of
// them can mean anything here:
//
//   - **Reserved** concurrency (`/2017-10-31/functions/{name}/concurrency`)
//     is a CEILING. It is ENFORCED: an invocation that would exceed it is
//     refused with the same 429 real Lambda sends, so
//     `reserved_concurrent_executions = 0` really does switch a function
//     off -- which is what that value is for in AWS, and the most useful
//     thing about the setting to be able to watch happen.
//   - **Provisioned** concurrency
//     (`/2019-09-30/functions/{name}/provisioned-concurrency`) asks for
//     environments kept WARM. Nimbus has one container per function and
//     no cold start to avoid, so there is nothing to pre-warm; it
//     round-trips and is reported `READY`, and `docs/ROADMAP.md` says
//     plainly that it reserves nothing. Stated rather than hidden: the
//     alternative is a client reading `Status: IN_PROGRESS` for ever.
//
// Enforcing reserved concurrency means COUNTING what is in flight, which
// nothing here did before -- an invocation was a request that returned.
// The counter lives beside the store rather than in it, because it is
// about this instant rather than about state: it must not persist, and a
// restart genuinely has nothing running. That is the opposite of the
// CloudWatch log-group index, which had to be reattached precisely
// because it described persisted state.

// concurrencyPath versions, kept apart because they are different APIs.
const (
	reservedConcurrencyVersion    = "2017-10-31"
	provisionedConcurrencyVersion = "2019-09-30"
)

// inFlight counts the invocations currently running, per function ARN.
//
// A plain map under a mutex rather than a semaphore per function: the
// check and the increment have to be ONE step, or two invocations both
// see room for one -- the lost update this project has a rule about, on a
// counter. A semaphore would also have to be created, resized when the
// limit changes, and destroyed when the function goes.
type inFlight struct {
	mu    sync.Mutex
	count map[string]int
}

func newInFlight() *inFlight { return &inFlight{count: map[string]int{}} }

// enter takes a slot if one is free. limit < 0 means no limit.
//
// Reports whether the invocation may proceed. The caller MUST call leave
// when it got a slot, including on every error path, or a function
// throttles itself for ever after one failure.
func (f *inFlight) enter(arn string, limit int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if limit >= 0 && f.count[arn] >= limit {
		return false
	}
	f.count[arn]++
	return true
}

func (f *inFlight) leave(arn string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.count[arn] <= 1 {
		// Deleted rather than left at zero, so the map does not grow one
		// entry per function that has ever been called.
		delete(f.count, arn)
		return
	}
	f.count[arn]--
}

// running is what is in flight now, for assertions.
func (f *inFlight) running(arn string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count[arn]
}

// reservedLimitFor is the ceiling for one function, or -1 for none.
//
// Read from the stored function rather than from a cache, so a change
// through PutFunctionConcurrency takes effect on the next invocation with
// nothing to invalidate.
func reservedLimitFor(fn *lambdaFunction) int {
	if fn.NimbusReserved == nil {
		return -1
	}
	return *fn.NimbusReserved
}

// throttled is the refusal real Lambda sends, which is what the SDKs and
// the CLI are written to report.
//
// 429 with `TooManyRequestsException`, and the REASON matters: a client
// distinguishes a reserved-concurrency refusal from an account-level one,
// and only the first is something the caller can fix.
func throttled(fn *lambdaFunction, limit int) *apiError {
	return &apiError{Status: 429, Code: "TooManyRequestsException",
		Message: fmt.Sprintf("Rate Exceeded. The function %s is at its reserved concurrency "+
			"limit of %d.", fn.FunctionName, limit),
		Headers: map[string]string{
			// Real Lambda sends both, and the retry hint is seconds.
			"X-Amzn-ErrorType": "TooManyRequestsException",
			"Retry-After":      "1",
		},
		Fields: map[string]any{"Reason": "ReservedFunctionConcurrentInvocationLimitExceeded"},
	}
}

// --- the reserved-concurrency endpoints ---------------------------------

func (s *Server) putFunctionConcurrency(w http.ResponseWriter, r *http.Request, name string) *apiError {
	var req struct {
		ReservedConcurrentExecutions *int `json:"ReservedConcurrentExecutions"`
	}
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	if req.ReservedConcurrentExecutions == nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "ReservedConcurrentExecutions is required"}
	}
	// NEGATIVE is refused, where zero is legal and meaningful: zero means
	// "allow nothing", which is how a function is switched off, and a
	// negative would silently become "no limit" -- the FilterExpression
	// trap on a number.
	if *req.ReservedConcurrentExecutions < 0 {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: fmt.Sprintf("ReservedConcurrentExecutions is %d; it cannot be negative. "+
				"Zero means the function is throttled entirely.", *req.ReservedConcurrentExecutions)}
	}
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	limit := *req.ReservedConcurrentExecutions
	if err := updateTyped(s, fn.FunctionArn, func(f *lambdaFunction) { f.NimbusReserved = &limit }); err != nil {
		return notFoundJSON("function", name)
	}
	writeJSON(w, 200, map[string]any{"ReservedConcurrentExecutions": limit})
	return nil
}

func (s *Server) getFunctionConcurrency(w http.ResponseWriter, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	// An UNSET limit answers an empty object, not zero. Zero is a real
	// setting meaning "throttled entirely", so reporting it for "no limit"
	// would be the most dangerous possible confusion: a client reading it
	// back would believe the function was switched off.
	out := map[string]any{}
	if fn.NimbusReserved != nil {
		out["ReservedConcurrentExecutions"] = *fn.NimbusReserved
	}
	writeJSON(w, 200, out)
	return nil
}

func (s *Server) deleteFunctionConcurrency(w http.ResponseWriter, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		// Already gone: a destroy has to be idempotent.
		w.WriteHeader(204)
		return nil
	}
	_ = updateTyped(s, fn.FunctionArn, func(f *lambdaFunction) { f.NimbusReserved = nil })
	w.WriteHeader(204)
	return nil
}

// --- provisioned concurrency -------------------------------------------

// provisionedConfig is the stored shape. Field names from the wire,
// because the provider reads them back on every refresh.
type provisionedConfig struct {
	FunctionArn                              string `json:"FunctionArn"`
	RequestedProvisionedConcurrentExecutions int    `json:"RequestedProvisionedConcurrentExecutions"`
	AvailableProvisionedConcurrentExecutions int    `json:"AvailableProvisionedConcurrentExecutions"`
	AllocatedProvisionedConcurrentExecutions int    `json:"AllocatedProvisionedConcurrentExecutions"`
	Status                                   string `json:"Status"`
	LastModified                             string `json:"LastModified"`
}

// A qualifier is REQUIRED for provisioned concurrency: real Lambda
// refuses it on `$LATEST`, because the point is a fixed snapshot of code
// to keep warm and `$LATEST` moves.
func provisionedQualifier(r *http.Request) (string, *apiError) {
	q := r.URL.Query().Get("Qualifier")
	if q == "" {
		return "", &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "Qualifier is required for provisioned concurrency"}
	}
	if q == latestQualifier {
		return "", &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "Provisioned concurrency cannot be set on $LATEST; " +
				"publish a version or use an alias"}
	}
	return q, nil
}

func (s *Server) putProvisionedConcurrency(w http.ResponseWriter, r *http.Request, name string) *apiError {
	qualifier, aerr := provisionedQualifier(r)
	if aerr != nil {
		return aerr
	}
	var req struct {
		ProvisionedConcurrentExecutions *int `json:"ProvisionedConcurrentExecutions"`
	}
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	if req.ProvisionedConcurrentExecutions == nil || *req.ProvisionedConcurrentExecutions < 1 {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "ProvisionedConcurrentExecutions must be at least 1"}
	}
	// The qualifier has to RESOLVE, so a config on a version that does not
	// exist fails here rather than being stored against nothing.
	target, aerr := s.resolveQualified(name, qualifier)
	if aerr != nil {
		return aerr
	}
	n := *req.ProvisionedConcurrentExecutions
	cfg := &provisionedConfig{
		FunctionArn:                              target.FunctionArn,
		RequestedProvisionedConcurrentExecutions: n,
		// READY immediately, and allocated in full. Nimbus has one
		// container per function and no cold start, so there is nothing
		// to warm up and nothing to wait for -- and a client polling an
		// IN_PROGRESS that never completes would wait for ever.
		AvailableProvisionedConcurrentExecutions: n,
		AllocatedProvisionedConcurrentExecutions: n,
		Status:                                   "READY",
		LastModified:                             lambdaTime(),
	}
	s.setProvisioned(lambdaName(name), qualifier, cfg)
	writeJSON(w, 202, cfg)
	return nil
}

func (s *Server) getProvisionedConcurrency(w http.ResponseWriter, r *http.Request, name string) *apiError {
	qualifier := r.URL.Query().Get("Qualifier")
	if qualifier == "" {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "Qualifier is required for provisioned concurrency"}
	}
	cfg := s.provisionedFor(lambdaName(name), qualifier)
	if cfg == nil {
		// The exception the provider is written to tolerate when nothing
		// is configured -- the Key Vault certificate-contacts rule, in
		// its own service.
		return &apiError{Status: 404, Code: "ProvisionedConcurrencyConfigNotFoundException",
			Message: "No provisioned concurrency configuration for " + name + ":" + qualifier}
	}
	writeJSON(w, 200, cfg)
	return nil
}

func (s *Server) deleteProvisionedConcurrency(w http.ResponseWriter, r *http.Request, name string) *apiError {
	qualifier := r.URL.Query().Get("Qualifier")
	if qualifier == "" {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "Qualifier is required for provisioned concurrency"}
	}
	s.setProvisioned(lambdaName(name), qualifier, nil)
	w.WriteHeader(204)
	return nil
}

func (s *Server) listProvisionedConcurrency(w http.ResponseWriter, name string) *apiError {
	if _, aerr := s.loadFunction(name); aerr != nil {
		return aerr
	}
	configs := s.provisionedList(lambdaName(name))
	out := make([]any, 0, len(configs))
	for _, cfg := range configs {
		out = append(out, cfg)
	}
	writeJSON(w, 200, map[string]any{"ProvisionedConcurrencyConfigs": out})
	return nil
}

// setProvisioned stores or removes one configuration.
//
// Kept ON the function, like a function URL, because that is what it is
// in AWS: a sub-resource addressed under the function and deleted with
// it. An index beside the store is the shape that made a CloudWatch log
// group invisible after a restart.
func (s *Server) setProvisioned(name, qualifier string, cfg *provisionedConfig) {
	_ = s.store.Update(s.lambdaARN(name), func(body map[string]any) error {
		configs, _ := body["nimbusProvisioned"].(map[string]any)
		if configs == nil {
			configs = map[string]any{}
		}
		if cfg == nil {
			delete(configs, qualifier)
		} else {
			configs[qualifier] = cfg
		}
		if len(configs) == 0 {
			delete(body, "nimbusProvisioned")
			return nil
		}
		body["nimbusProvisioned"] = configs
		return nil
	})
}

func (s *Server) provisionedFor(name, qualifier string) *provisionedConfig {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return nil
	}
	return fn.NimbusProvisioned[qualifier]
}

func (s *Server) provisionedList(name string) []*provisionedConfig {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return nil
	}
	keys := make([]string, 0, len(fn.NimbusProvisioned))
	for q := range fn.NimbusProvisioned {
		keys = append(keys, q)
	}
	// Sorted, because a map's order would reshuffle the list on every
	// read and look like the data changing underneath you.
	sort.Strings(keys)
	out := make([]*provisionedConfig, 0, len(keys))
	for _, q := range keys {
		out = append(out, fn.NimbusProvisioned[q])
	}
	return out
}

// serveLambdaConcurrency routes both sets of paths. Reports whether it
// recognised the request, so an unknown one still reaches serveLambda's
// own answer.
func (s *Server) serveLambdaConcurrency(w http.ResponseWriter, r *http.Request, parts []string) (*apiError, bool) {
	if len(parts) < 4 || parts[1] != "functions" {
		return nil, false
	}
	name := parts[2]
	switch {
	case len(parts) == 4 && parts[3] == "concurrency":
		switch r.Method {
		case http.MethodPut:
			return s.putFunctionConcurrency(w, r, name), true
		case http.MethodGet:
			return s.getFunctionConcurrency(w, name), true
		case http.MethodDelete:
			return s.deleteFunctionConcurrency(w, name), true
		}
	case len(parts) == 4 && parts[3] == "provisioned-concurrency":
		switch r.Method {
		case http.MethodPut:
			return s.putProvisionedConcurrency(w, r, name), true
		case http.MethodGet:
			return s.getProvisionedConcurrency(w, r, name), true
		case http.MethodDelete:
			return s.deleteProvisionedConcurrency(w, r, name), true
		}
	case len(parts) == 4 && parts[3] == "provisioned-concurrency-configs" && r.Method == http.MethodGet:
		return s.listProvisionedConcurrency(w, name), true
	}
	return nil, false
}

// concurrencyActionFor classifies the two families for --enforce-iam.
//
// Beside the routing it mirrors, as everything here is: a classifier that
// disagrees with its router authorizes one thing and serves another.
func concurrencyActionFor(method string, parts []string) (string, bool) {
	if len(parts) != 4 || parts[1] != "functions" {
		return "", false
	}
	switch parts[3] {
	case "concurrency":
		return map[string]string{
			http.MethodPut:    "lambda:PutFunctionConcurrency",
			http.MethodGet:    "lambda:GetFunctionConcurrency",
			http.MethodDelete: "lambda:DeleteFunctionConcurrency",
		}[method], true
	case "provisioned-concurrency":
		return map[string]string{
			http.MethodPut:    "lambda:PutProvisionedConcurrencyConfig",
			http.MethodGet:    "lambda:GetProvisionedConcurrencyConfig",
			http.MethodDelete: "lambda:DeleteProvisionedConcurrencyConfig",
		}[method], true
	case "provisioned-concurrency-configs":
		if method == http.MethodGet {
			return "lambda:ListProvisionedConcurrencyConfigs", true
		}
	}
	return "", false
}

// concurrencyBlock is what GetFunction reports under `Concurrency`.
//
// Omitted entirely when nothing is set, because an empty object echoed
// back is not the same as absent and the provider would flatten it.
func concurrencyBlock(fn *lambdaFunction) map[string]any {
	if fn.NimbusReserved == nil {
		return nil
	}
	return map[string]any{"ReservedConcurrentExecutions": *fn.NimbusReserved}
}
