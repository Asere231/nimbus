package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Asynchronous invocation: InvocationType=Event.
//
// The caller gets 202 before anything has run, so everything that can go wrong
// afterwards is this file's: the event waits in a queue Lambda keeps, is run
// again after a failure, and when it is given up it goes to the function's
// dead-letter queue and its on-failure destination, or nowhere.
//
// The queue is a messageStore of its own, one queue per function, version or
// alias invoked. With --persist it is on disk, so an accepted event is not lost
// to a restart. As in AWS an event may be delivered twice: one that was running
// when Nimbus was killed runs again.

const (
	asyncTick        = 200 * time.Millisecond
	asyncMaxAge      = 6 * time.Hour
	asyncMaxRetries  = 2
	asyncMaxPayload  = 1 << 20
	syncMaxPayload   = 6 << 20
	asyncHeldFor     = time.Hour // longer than any function may run
	asyncPerFunction = 10
)

// asyncRetryWaits are the waits after a handler's first and second failure.
var asyncRetryWaits = [...]time.Duration{time.Minute, 2 * time.Minute}

// enqueueEvent accepts an event for a function ARN, qualified or not.
func (s *Server) enqueueEvent(ref, requestID string, payload []byte) *apiError {
	target, aerr := s.mappedFunction(ref)
	if aerr != nil {
		return aerr
	}
	msg := newSQSMessage(string(payload), nil, nil)
	msg.ID = requestID
	s.events.send(target, msg, 0)
	// On disk before the caller is told 202: an accepted event is a promise.
	s.events.flush()
	s.startAsync()
	return nil
}

// startAsync runs the queue until Nimbus stops, from the first event on.
func (s *Server) startAsync() {
	s.asyncOnce.Do(func() {
		s.asyncWork.Add(1) // so that it starts nothing after a wait has ended
		go func() {
			defer s.asyncWork.Done()
			s.asyncLoop()
		}()
	})
}

func (s *Server) asyncLoop() {
	tick := time.NewTicker(asyncTick)
	defer tick.Stop()
	for {
		arrived := s.events.waitFor()
		s.runEvents()
		select {
		case <-s.life.Done():
			return
		case <-arrived:
		case <-tick.C:
		}
	}
}

// runEvents starts what is due. A function's events run one after another,
// since it has one container; different functions' run side by side.
func (s *Server) runEvents() {
	for _, target := range s.events.names() {
		if _, busy := s.asyncBusy.LoadOrStore(target, true); busy {
			continue
		}
		due := s.events.receive(target, taking{max: asyncPerFunction, visibility: asyncHeldFor})
		if len(due) == 0 {
			s.asyncBusy.Delete(target)
			continue
		}
		s.asyncWork.Add(1)
		go func() {
			defer s.asyncWork.Done()
			defer s.asyncBusy.Delete(target)
			for _, msg := range due {
				if s.life.Err() != nil {
					return
				}
				s.runEvent(target, msg)
			}
		}()
	}
}

func (s *Server) runEvent(target string, msg sqsMessage) {
	fn, aerr := s.loadFunction(lambdaName(target))
	if aerr != nil {
		s.events.remove(target, msg.Receipt) // deleted since
		return
	}
	cfg := fn.invokeConfig(lambdaQualifier(target, nil))
	retries, maxAge := asyncMaxRetries, asyncMaxAge
	if cfg.MaximumRetryAttempts != nil {
		retries = *cfg.MaximumRetryAttempts
	}
	if cfg.MaximumEventAgeInSeconds != nil {
		maxAge = time.Duration(*cfg.MaximumEventAgeInSeconds) * time.Second
	}
	over := func(condition string, outcome asyncOutcome) {
		s.finishEvent(fn, cfg, target, msg, condition, outcome)
		s.events.remove(target, msg.Receipt)
	}
	again := func(wait time.Duration, change func(*sqsMessage)) {
		s.events.withReceipt(target, msg.Receipt, func(stored *sqsMessage, now time.Time) bool {
			change(stored)
			stored.Receipt, stored.Visible = "", now.Add(wait)
			return false
		})
	}

	if s.events.clock().Sub(msg.Sent) > maxAge {
		over("EventAgeExceeded", asyncOutcome{status: 200, message: "the event was older than its maximum age"})
		return
	}
	if reservedLimitFor(fn) == 0 {
		// Switched off: AWS sends every new event straight on, untried.
		over("ZeroReservedConcurrency", asyncOutcome{status: 429, message: "Rate Exceeded."})
		return
	}
	version, result, aerr := s.runLambda(s.life, target, msg.ID, []byte(msg.Body))
	switch {
	case s.life.Err() != nil:
		// Nimbus is stopping. The event is left as it is, and load makes it
		// due again.
	case aerr != nil:
		// Throttled, still starting, or a broken container: the event waits,
		// a second at first and up to five minutes, until it is too old.
		again(min(time.Second<<min(msg.Refusals, 10), 5*time.Minute),
			func(m *sqsMessage) { m.Refusals++ })
	case result.FunctionError == "":
		over("Success", asyncOutcome{status: 200, version: version.Version, payload: result.Payload})
	case msg.Failures >= retries:
		msg.Failures++
		over("RetriesExhausted", asyncOutcome{status: 200, version: version.Version,
			functionError: result.FunctionError, payload: result.Payload, message: errorMessageOf(result.Payload)})
	default:
		again(asyncRetryWaits[min(msg.Failures, len(asyncRetryWaits)-1)],
			func(m *sqsMessage) { m.Failures++ })
	}
}

// asyncOutcome is how the last attempt ended.
type asyncOutcome struct {
	status        int
	version       string
	functionError string
	payload       []byte
	message       string
}

func errorMessageOf(payload []byte) string {
	var doc struct {
		Message string `json:"errorMessage"`
	}
	_ = json.Unmarshal(payload, &doc)
	return doc.Message
}

// finishEvent tells whoever is configured to hear that an event is done with.
func (s *Server) finishEvent(fn *lambdaFunction, cfg invokeConfig, target string, msg sqsMessage, condition string, out asyncOutcome) {
	destination := cfg.DestinationConfig.failure()
	if condition == "Success" {
		destination = cfg.DestinationConfig.success()
	} else if fn.DeadLetterConfig != nil {
		// The dead-letter queue gets the event itself, with why in
		// attributes. A destination gets a record about it.
		text := func(v string) map[string]any { return map[string]any{"DataType": "String", "StringValue": v} }
		attributes := map[string]any{
			"RequestID": text(msg.ID),
			"ErrorCode": map[string]any{"DataType": "Number", "StringValue": strconv.Itoa(out.status)},
		}
		if out.message != "" {
			attributes["ErrorMessage"] = text(strings.ToValidUTF8(out.message[:min(len(out.message), 1024)], ""))
		}
		s.deliver(fn, fn.DeadLetterConfig.TargetArn, "", []byte(msg.Body), attributes)
	}
	if destination == "" {
		return
	}
	arn := target
	if lambdaQualifier(target, nil) == "" {
		arn += ":" + latestQualifier
	}
	count := msg.Failures
	if condition == "Success" {
		count++
	}
	now := s.events.clock().UTC()
	record := map[string]any{
		"version":   "1.0",
		"timestamp": lambdaRecordTime(now),
		"requestContext": map[string]any{"requestId": msg.ID, "functionArn": arn,
			"condition": condition, "approximateInvokeCount": count},
		"requestPayload": jsonOrText([]byte(msg.Body)),
	}
	if out.version != "" {
		response := map[string]any{"statusCode": out.status, "executedVersion": out.version}
		if out.functionError != "" {
			response["functionError"] = out.functionError
		}
		record["responseContext"] = response
		record["responsePayload"] = jsonOrText(out.payload)
	}
	doc, _ := json.Marshal(record)
	s.deliver(fn, destination, "aws/lambda/async/"+fn.FunctionName+"/"+recordName(now), doc, nil)
}

func jsonOrText(b []byte) any {
	if json.Valid(b) {
		return json.RawMessage(b)
	}
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

// dropEvents forgets what is waiting for a function, version or alias.
func (s *Server) dropEvents(arn string) {
	for _, target := range s.events.names() {
		if target == arn || strings.HasPrefix(target, arn+":") {
			s.events.drop(target)
		}
	}
}

// dropQualifier forgets what belongs to a version or alias being deleted.
func (s *Server) dropQualifier(name, qualifier string) {
	s.dropEvents(s.lambdaARN(name) + ":" + qualifier)
	if fn, aerr := s.loadFunction(name); aerr == nil && fn.NimbusInvokeConfigs[qualifier] != nil {
		_ = updateTyped(s, fn.FunctionArn, func(f *lambdaFunction) { delete(f.NimbusInvokeConfigs, qualifier) })
	}
}

// --- the configuration ------------------------------------------------------

// invokeConfig is a FunctionEventInvokeConfig: one for the function, and one
// for each version or alias that has its own.
type invokeConfig struct {
	MaximumRetryAttempts     *int               `json:"MaximumRetryAttempts,omitempty"`
	MaximumEventAgeInSeconds *int               `json:"MaximumEventAgeInSeconds,omitempty"`
	DestinationConfig        *destinationConfig `json:"DestinationConfig,omitempty"`
	LastModified             float64            `json:"LastModified"`
}

func qualifierOrLatest(q string) string { return orDefault(q, latestQualifier) }

func (fn *lambdaFunction) invokeConfig(qualifier string) invokeConfig {
	if c := fn.NimbusInvokeConfigs[qualifierOrLatest(qualifier)]; c != nil {
		return *c
	}
	return invokeConfig{}
}

func (c *invokeConfig) wire(functionARN, qualifier string) map[string]any {
	out := map[string]any{"LastModified": c.LastModified, "FunctionArn": functionARN + ":" + qualifier}
	if c.MaximumRetryAttempts != nil {
		out["MaximumRetryAttempts"] = *c.MaximumRetryAttempts
	}
	if c.MaximumEventAgeInSeconds != nil {
		out["MaximumEventAgeInSeconds"] = *c.MaximumEventAgeInSeconds
	}
	side := func(d string) map[string]any {
		if d == "" {
			return map[string]any{}
		}
		return map[string]any{"Destination": d}
	}
	out["DestinationConfig"] = map[string]any{
		"OnSuccess": side(c.DestinationConfig.success()), "OnFailure": side(c.DestinationConfig.failure())}
	return out
}

// serveInvokeConfig is /functions/{name}/event-invoke-config. PUT replaces the
// whole configuration, POST changes what it names.
func (s *Server) serveInvokeConfig(w http.ResponseWriter, r *http.Request, ref string, list bool) *apiError {
	fn, aerr := s.loadFunction(ref)
	if aerr != nil {
		return aerr
	}
	if list {
		names := sortedKeys(fn.NimbusInvokeConfigs)
		out := []any{}
		for _, q := range names {
			out = append(out, fn.NimbusInvokeConfigs[q].wire(fn.FunctionArn, q))
		}
		writeJSON(w, 200, map[string]any{"FunctionEventInvokeConfigs": out})
		return nil
	}
	qualifier := qualifierOrLatest(lambdaQualifier(ref, r))
	if _, aerr := s.resolveQualified(fn.FunctionName, qualifier); aerr != nil {
		return aerr
	}
	current := fn.NimbusInvokeConfigs[qualifier]
	if current == nil && (r.Method == http.MethodGet || r.Method == http.MethodDelete || r.Method == http.MethodPost) {
		return &apiError{Status: 404, Code: "ResourceNotFoundException", Message: fmt.Sprintf(
			"The function %s:%s doesn't have an EventInvokeConfig", fn.FunctionArn, qualifier)}
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, current.wire(fn.FunctionArn, qualifier))
		return nil
	case http.MethodDelete:
		_ = updateTyped(s, fn.FunctionArn, func(f *lambdaFunction) { delete(f.NimbusInvokeConfigs, qualifier) })
		w.WriteHeader(204)
		return nil
	}
	next := invokeConfig{}
	if r.Method == http.MethodPost {
		next = *current
	}
	var req invokeConfig
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	if req.MaximumRetryAttempts != nil {
		next.MaximumRetryAttempts = req.MaximumRetryAttempts
	}
	if req.MaximumEventAgeInSeconds != nil {
		next.MaximumEventAgeInSeconds = req.MaximumEventAgeInSeconds
	}
	if req.DestinationConfig != nil {
		next.DestinationConfig = req.DestinationConfig
	}
	if n := next.MaximumRetryAttempts; n != nil && (*n < 0 || *n > asyncMaxRetries) {
		return lambdaRange("MaximumRetryAttempts", *n, 0, asyncMaxRetries)
	}
	if n := next.MaximumEventAgeInSeconds; n != nil && (*n < 60 || *n > 21600) {
		return lambdaRange("MaximumEventAgeInSeconds", *n, 60, 21600)
	}
	if aerr := s.checkDestination(next.DestinationConfig.success(), "sqs", "lambda"); aerr != nil {
		return aerr
	}
	if aerr := s.checkDestination(next.DestinationConfig.failure(), "sqs", "lambda", "s3"); aerr != nil {
		return aerr
	}
	next.LastModified = esmNow()
	if err := updateTyped(s, fn.FunctionArn, func(f *lambdaFunction) {
		if f.NimbusInvokeConfigs == nil {
			f.NimbusInvokeConfigs = map[string]*invokeConfig{}
		}
		f.NimbusInvokeConfigs[qualifier] = &next
	}); err != nil {
		return &apiError{Status: 404, Code: "ResourceNotFoundException", Message: "Function not found: " + fn.FunctionArn}
	}
	writeJSON(w, 200, next.wire(fn.FunctionArn, qualifier))
	return nil
}

func lambdaRange(name string, v, least, most int) *apiError {
	return &apiError{Status: 400, Code: "InvalidParameterValueException",
		Message: fmt.Sprintf("%s is %d; it must be between %d and %d.", name, v, least, most)}
}

func (m *messageStore) names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for name, messages := range m.queues {
		if len(messages) > 0 {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func (m *messageStore) clock() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now()
}

// release makes messages a stopped process had in hand due again.
func (m *messageStore) release() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, messages := range m.queues {
		for _, msg := range messages {
			if msg.Receipt != "" {
				msg.Receipt, msg.Visible = "", m.now()
				m.dirty[name] = true
			}
		}
	}
}

// waitAsync waits for the events being run, and the mappings' pollers, to be
// left or finished. Not for long: a first call to a version may be waiting for
// its container, and the engines still have to stop in the same time.
func (s *Server) waitAsync(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { s.asyncWork.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
