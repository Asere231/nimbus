package aws

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/funcs"
)

// Running a function on somebody's behalf: a client's call, an event source
// mapping, the asynchronous queue, a function URL. One path, so that reserved
// concurrency and a container that is not there are answered the same way by
// all of them.

// runLambda invokes the function an ARN or name refers to, qualifier and all.
// An error is the SERVICE failing to run it; a handler that threw is in the
// result.
func (s *Server) runLambda(ctx context.Context, ref, requestID string, payload []byte) (*lambdaFunction, *funcs.Result, *apiError) {
	fn, aerr := s.resolveQualified(lambdaName(ref), lambdaQualifier(ref, nil))
	if aerr != nil {
		return nil, nil, aerr
	}
	result, aerr := s.runResolved(ctx, fn, requestID, payload)
	return fn, result, aerr
}

func (s *Server) runResolved(ctx context.Context, fn *lambdaFunction, requestID string, payload []byte) (*funcs.Result, *apiError) {
	// Reserved concurrency is a CEILING, and this is where it decides --
	// BEFORE anything looks at a container, because in real Lambda the
	// throttle is the SERVICE refusing rather than the environment being
	// busy. Measured consequence of getting it the other way round: a
	// function whose container had failed answered "could not be
	// started" instead of 429, so `reserved = 0` did not switch off the
	// one kind of function somebody is most likely to be switching off.
	// It also means a throttled request does not start a version's
	// container, which real Lambda would not do either.
	//
	// The slot is released on every path out, including the error ones:
	// a leaked slot throttles the function for ever after one failure,
	// which looks exactly like the limit working.
	//
	// Counted against the FUNCTION, not the version: reserved
	// concurrency is shared by every version and alias of one function,
	// which is the whole reason it is called reserved.
	limit := s.reservedLimit(fn)
	if !s.inflight.enter(s.lambdaARN(fn.FunctionName), limit) {
		return nil, throttled(fn, limit)
	}
	defer s.inflight.leave(s.lambdaARN(fn.FunctionName))

	running, aerr := s.lambdaContainer(fn)
	if aerr != nil {
		return nil, aerr
	}
	timeout := time.Duration(fn.Timeout) * time.Second
	result, err := s.lambda.Invoke(ctx, running, payload, timeout)
	if err != nil {
		return nil, &apiError{Status: 500, Code: "ServiceException",
			Message: "invoking " + fn.FunctionName + ": " + err.Error()}
	}
	s.recordInvocation(fn, requestID, result)
	// Every run, whoever asked for it: a client, a function URL, a queue or a
	// table that Nimbus reads, an event from a bucket. Only here are they all
	// seen, so the record says it here and not at each of those.
	s.bus.Publish(core.Event{Kind: "request", Action: core.ActionInvoke, Cloud: "aws", Method: "RUN", ResourceID: s.lambdaARN(fn.FunctionName),
		Path: fn.FunctionArn, Status: http.StatusOK, DurationMs: float64(result.Duration.Microseconds()) / 1000, Note: "ran " + fn.FunctionName})
	return result, nil
}

// reservedLimit is the ceiling of the function a version belongs to. A
// version is a snapshot, and the setting is not part of it.
func (s *Server) reservedLimit(fn *lambdaFunction) int {
	if live, aerr := s.loadFunction(fn.FunctionName); aerr == nil {
		return reservedLimitFor(live)
	}
	return reservedLimitFor(fn)
}

// lambdaContainer is the container a function runs in, or why there is none.
func (s *Server) lambdaContainer(fn *lambdaFunction) (*funcs.Function, *apiError) {
	// A published version's container is started on the FIRST invoke
	// rather than at publish time, so a `publish = true` on every apply
	// does not leave a container per version running for versions nobody
	// calls. The image is already local by then, because $LATEST pulled
	// it.
	if fn.Version != latestQualifier {
		if aerr := s.ensureVersionRunning(fn); aerr != nil {
			return nil, aerr
		}
	}
	if running := s.lambda.Get(fn.FunctionArn); running != nil {
		return running, nil
	}
	// Pending means the container is still coming up, which is a
	// different problem from a function that failed to start -- and the
	// provider waits on State, so saying which is what lets it wait.
	switch {
	case fn.State == "Failed":
		return nil, &apiError{Status: 400, Code: "ResourceConflictException",
			Message: "The function " + fn.FunctionName + " could not be started: " + fn.StateReason}
	case fn.LastUpdateStatus == updateInProgress:
		return nil, &apiError{Status: 409, Code: "ResourceNotReadyException",
			Message: "The function " + fn.FunctionName + " is still being updated."}
	case fn.State == "Active":
		// Active with nothing registered means the container is GONE, not
		// coming up: a restart found it already removed, or someone ran
		// `docker rm` behind Nimbus's back. Saying "still starting" there
		// tells you to wait for something that will never happen.
		return nil, &apiError{Status: 409, Code: "ResourceNotReadyException",
			Message: "The function " + fn.FunctionName + " has no running container. " +
				"It was removed outside Nimbus, or did not survive a restart. " +
				"Re-apply the function, or update its configuration, to start it again."}
	}
	return nil, &apiError{Status: 409, Code: "ResourceNotReadyException",
		Message: "The function " + fn.FunctionName + " is still starting. State: " + fn.State}
}

// --- where a failed event goes ----------------------------------------------

type lambdaDestination struct {
	Destination string `json:"Destination,omitempty"`
}

type destinationConfig struct {
	OnSuccess *lambdaDestination `json:"OnSuccess,omitempty"`
	OnFailure *lambdaDestination `json:"OnFailure,omitempty"`
}

func (d *destinationConfig) failure() string {
	if d == nil || d.OnFailure == nil {
		return ""
	}
	return d.OnFailure.Destination
}

func (d *destinationConfig) success() string {
	if d == nil || d.OnSuccess == nil {
		return ""
	}
	return d.OnSuccess.Destination
}

// checkDestination refuses a target Nimbus could not deliver to. services are
// the ones allowed in that place.
func (s *Server) checkDestination(target string, services ...string) *apiError {
	if target == "" {
		return nil
	}
	bad := func(why string) *apiError {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: why}
	}
	parts := strings.SplitN(target, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" {
		return bad(fmt.Sprintf("The destination %q is not an ARN.", target))
	}
	service := parts[2]
	if service == "sns" || service == "events" || service == "kafka" {
		return bad("Nimbus does not emulate " + map[string]string{"sns": "SNS",
			"events": "EventBridge", "kafka": "Kafka"}[service] + ", so it cannot deliver to " + target + ".")
	}
	allowed := false
	for _, one := range services {
		allowed = allowed || one == service
	}
	if !allowed {
		return bad(fmt.Sprintf("The destination %s is not supported here; use %s.", target, strings.Join(services, ", ")))
	}
	exists := false
	switch service {
	case "sqs":
		_, aerr := s.loadQueue(parts[5])
		exists = aerr == nil && target == s.queueARN(parts[5])
	case "lambda":
		_, aerr := s.resolveQualified(lambdaName(target), lambdaQualifier(target, nil))
		exists = aerr == nil
	case "s3":
		_, aerr := s.loadBucket(parts[5])
		exists = aerr == nil
	}
	if !exists {
		return bad("The destination ARN " + target + " does not exist.")
	}
	return nil
}

// deliver sends a document to a destination, as the function's role.
//
// key names the object when the destination is a bucket. A failure is
// reported in the activity feed and otherwise lost, which is what Lambda does:
// it counts one in a metric.
func (s *Server) deliver(fn *lambdaFunction, target, key string, document []byte, attributes map[string]any) {
	parts := strings.SplitN(target, ":", 6)
	if len(parts) != 6 {
		return
	}
	note := func(status int, why string) {
		s.bus.Publish(core.Event{Kind: "request", Action: "destination", Cloud: "aws", Method: "POST",
			Path: target, Status: status, Note: "lambda " + fn.FunctionName + " to " + target + why})
	}
	may := func(action, resource string) bool {
		if d := s.roleMay(fn.Role, action, resource); !d.Allowed {
			note(403, ": the function's role may not "+action+": "+d.Reason)
			return false
		}
		return true
	}
	switch parts[2] {
	case "sqs":
		q, aerr := s.loadQueue(parts[5])
		if aerr != nil {
			note(404, ": "+aerr.Message)
			return
		}
		if !may("sqs:SendMessage", target) {
			return
		}
		if len(document) > queueLimit(q) {
			note(400, ": larger than the queue takes")
			return
		}
		s.queues.send(q.QueueName, newSQSMessage(string(document), attributes, nil), q.seconds("DelaySeconds"))
	case "lambda":
		if !may("lambda:InvokeFunction", target) {
			return
		}
		if aerr := s.enqueueEvent(target, uuidLike(), document); aerr != nil {
			note(aerr.Status, ": "+aerr.Message)
			return
		}
	case "s3":
		b, aerr := s.loadBucket(parts[5])
		if aerr != nil {
			note(404, ": "+aerr.Message)
			return
		}
		if !may("s3:PutObject", target+"/"+key) {
			return
		}
		if _, aerr := s.writeObject(b, key, document, objectInfo{ContentType: "application/json"}, nil, s.s3InternalCause("ObjectCreated:Put", "lambda.amazonaws.com")); aerr != nil {
			note(aerr.Status, ": "+aerr.Message)
			return
		}
	}
	note(200, "")
}

// recordName is the end of an invocation record's name in a bucket.
func recordName(at time.Time) string {
	return at.Format("2006/01/02/2006-01-02T15.04.05-") + uuidLike()
}

func lambdaRecordTime(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05.000Z") }
