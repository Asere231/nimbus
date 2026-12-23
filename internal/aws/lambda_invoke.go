package aws

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/engines/funcs"
)

// Invoking a function, and where its output goes.
//
// The response's BODY is whatever the handler returned, byte for byte --
// not wrapped in anything. Whether it threw is a HEADER,
// X-Amz-Function-Error, which is how a client tells a raised exception from
// a returned value that happens to look like one. `aws lambda invoke`
// prints "FunctionError": "Unhandled" from that header alone.
//
// Everything the handler printed is captured from the container and written
// to /aws/lambda/<name>, with the REPORT line Lambda itself adds, so
// `aws logs filter-log-events` afterwards shows what really happened.

func (s *Server) invokeFunction(w http.ResponseWriter, r *http.Request, name string) *apiError {
	// A Qualifier picks a published version or follows an alias, and what
	// runs is THAT snapshot's code -- which is the whole point of
	// publishing. See lambda_versions.go.
	qualifier := lambdaQualifier(name, r)
	fn, aerr := s.resolveQualified(name, qualifier)
	if aerr != nil {
		return aerr
	}
	kind := orDefault(r.Header.Get("X-Amz-Invocation-Type"), r.URL.Query().Get("InvocationType"))
	limit := syncMaxPayload
	if kind == "Event" {
		limit = asyncMaxPayload
	}
	payload, err := io.ReadAll(io.LimitReader(r.Body, int64(limit)+1))
	if err != nil {
		return &apiError{Status: 400, Code: "InvalidRequestContentException", Message: err.Error()}
	}
	if len(payload) > limit {
		return &apiError{Status: 413, Code: "RequestTooLargeException",
			Message: fmt.Sprintf("%d bytes is more than the %d this invocation type takes.", len(payload), limit)}
	}
	if len(payload) > 0 && !json.Valid(payload) {
		return &apiError{Status: 400, Code: "InvalidRequestContentException",
			Message: "Could not parse request body into json"}
	}
	requestID := uuidLike()
	switch kind {
	case "", "RequestResponse":
	case "Event":
		// 202 with no body, whatever happens afterwards: see lambda_async.go.
		if aerr := s.enqueueEvent(s.invokedARN(name, qualifier), requestID, payload); aerr != nil {
			return aerr
		}
		w.Header().Set("X-Amzn-RequestId", requestID)
		w.WriteHeader(202)
		return nil
	case "DryRun":
		// "Validate parameter values and verify that the user or role has
		// permission to invoke the function." Both have happened by here, and
		// the handler must not run.
		w.Header().Set("X-Amzn-RequestId", requestID)
		w.WriteHeader(204)
		return nil
	default:
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: fmt.Sprintf("InvocationType is %q; it must be Event, RequestResponse or DryRun.", kind)}
	}

	result, aerr := s.runResolved(r.Context(), fn, requestID, payload)
	if aerr != nil {
		return aerr
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Amzn-RequestId", requestID)
	// The version that really ran, which for an alias is what it points
	// at rather than the alias's own name -- that is how a client checks
	// which side of a weighted alias answered.
	w.Header().Set("X-Amz-Executed-Version", fn.Version)
	if result.FunctionError != "" {
		w.Header().Set("X-Amz-Function-Error", result.FunctionError)
	}
	// LogType=Tail returns the last 4 KB of the log, base64 in a header.
	// The same lines that went to the log group, so the two agree.
	if r.Header.Get("X-Amz-Log-Type") == "Tail" || r.URL.Query().Get("LogType") == "Tail" {
		tail := strings.Join(handlerLines(result.Logs), "\n")
		if len(tail) > 4096 {
			tail = tail[len(tail)-4096:]
		}
		w.Header().Set("X-Amz-Log-Result", base64.StdEncoding.EncodeToString([]byte(tail)))
	}
	w.WriteHeader(200)
	_, _ = w.Write(result.Payload)
	return nil
}

// invokedARN is a function's ARN with the qualifier the caller used.
func (s *Server) invokedARN(name, qualifier string) string {
	name, _, _ = strings.Cut(lambdaName(name), ":")
	if qualifier == "" {
		return s.lambdaARN(name)
	}
	return s.lambdaARN(name) + ":" + qualifier
}

// recordInvocation writes the handler's output to its log group and bumps
// the counter the visualizer shows.
func (s *Server) recordInvocation(fn *lambdaFunction, requestID string, result *funcs.Result) {
	group := fn.NimbusLogGroup
	if group == "" {
		group = "/aws/lambda/" + fn.FunctionName
	}
	s.ensureLogGroup(group)
	// Lambda's stream name is a date, a version and a hash. The shape
	// matters more than the hash: tooling parses the date out of it.
	stream := fmt.Sprintf("%s/[%s]%s", time.Now().UTC().Format("2006/01/02"),
		qualifierOrLatest(fn.Version), stableID(fn.FunctionArn, 32))
	s.logs.ensureStream(group, stream)

	now := time.Now().UnixMilli()
	var events []logEvent
	before, after := fn.platformLines(requestID, result.Duration, result.FunctionError)
	for _, lines := range [][]string{before, handlerLines(result.Logs), after} {
		for _, line := range lines {
			events = append(events, logEvent{Timestamp: now, IngestionTime: now, Message: line})
		}
	}
	s.logs.append(group, stream, events)

	_ = s.store.Update(fn.FunctionArn, func(body map[string]any) error {
		count, _ := body["nimbusInvocations"].(float64)
		body["nimbusInvocations"] = count + 1
		return nil
	})
}

// handlerLines is what the handler itself printed: the container's output
// with the emulator's own bookkeeping removed.
func handlerLines(raw string) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if strings.TrimSpace(line) == "" || isEmulatorNoise(line) {
			continue
		}
		out = append(out, line)
	}
	return out
}

// isEmulatorNoise spots the lines the Runtime Interface Emulator writes
// itself rather than the ones the handler did.
//
// Measured: RIE prints its own START/END/REPORT trio, and its REPORT claims
// "Memory Size: 3008 MB" whatever the function was configured with, because
// the emulator does not implement memory limits. It also logs its internal
// state with a "(rapid)" tag, which real Lambda never shows. Passing all of
// that through meant every invocation appeared twice in the log group, once
// truthfully and once with the wrong memory size -- so the emulator's
// bookkeeping is dropped and Nimbus's own lines, which carry the request id
// the client was given and the memory the function really has, are kept.
func isEmulatorNoise(line string) bool {
	if strings.Contains(line, "(rapid)") {
		return true
	}
	for _, prefix := range []string{"START RequestId:", "END RequestId:", "REPORT RequestId:"} {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			return true
		}
	}
	return false
}

// sha256Base64 is how Lambda states a package's digest: the SHA-256, base64
// rather than hex. Derived from the code, so two reads agree.
func sha256Base64(data []byte) string {
	sum := sha256.Sum256(data)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func jsonBytes(v any) []byte {
	body, _ := json.Marshal(v)
	return body
}

func jsonInto(body []byte, into any) error {
	return json.Unmarshal(body, into)
}
