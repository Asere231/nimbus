package aws

import (
	"net/http"
	"strings"
	"sync"
	"testing"
)

// Lambda concurrency. Paths and bodies from aws-cli 1.40.33 and the aws
// provider 5.100.0; the path versions are 2017-10-31 for reserved and
// 2019-09-30 for provisioned, where a function is 2015-03-31.

const reservedPath = "/2017-10-31/functions/writer/concurrency"

// writerWith creates the usual `writer` function with extra fields in
// the create body, so a test can exercise what rides along with a create
// rather than only the endpoint. `createWriter` in lambda_test.go is the
// plain form and is left alone.
func writerWith(t *testing.T, s *Server, extra string) {
	t.Helper()
	body := `{"FunctionName":"writer","Runtime":"python3.12",` +
		`"Role":"arn:aws:iam::000000000000:role/r","Handler":"app.handler"` + extra +
		`,"Code":{"ZipFile":"` + pyZip(t) + `"}}`
	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions", body)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	waitSettled(t, s, "writer")
}

// Zero is a real setting meaning "allow nothing", so unset and zero must
// never be the same value. Reporting zero for "no limit" would be the
// most dangerous confusion available: a client reading it back would
// believe the function was switched off.
func TestUnsetReservedConcurrencyIsNotZero(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, "")

	rec, doc := lambdaCall(t, s, http.MethodGet, reservedPath, "")
	if rec.Code != 200 {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	if _, present := doc["ReservedConcurrentExecutions"]; present {
		t.Errorf("an unset limit reported a value: %v", doc)
	}
	// And GetFunction omits the block entirely, rather than reporting an
	// empty one the provider would flatten.
	rec, _ = lambdaCall(t, s, http.MethodGet, "/2015-03-31/functions/writer", "")
	if strings.Contains(rec.Body.String(), "Concurrency") {
		t.Errorf("GetFunction reports a Concurrency block when nothing is set:\n%s", rec.Body)
	}

	// Now SET it to zero, which must be reported.
	rec, _ = lambdaCall(t, s, http.MethodPut, reservedPath,
		`{"ReservedConcurrentExecutions":0}`)
	if rec.Code != 200 {
		t.Fatalf("put zero: %d %s", rec.Code, rec.Body)
	}
	_, doc = lambdaCall(t, s, http.MethodGet, reservedPath, "")
	if doc["ReservedConcurrentExecutions"] != 0.0 {
		t.Errorf("a limit of zero reads back as %v", doc["ReservedConcurrentExecutions"])
	}
	rec, _ = lambdaCall(t, s, http.MethodGet, "/2015-03-31/functions/writer", "")
	if !strings.Contains(rec.Body.String(), `"ReservedConcurrentExecutions":0`) {
		t.Errorf("GetFunction does not report the zero limit:\n%s", rec.Body)
	}
}

// A negative is REFUSED rather than becoming "no limit": ignoring a value
// you cannot use turns a typo into a function with no ceiling, which is
// the FilterExpression trap on a number.
func TestANegativeReservedConcurrencyIsRefused(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, "")
	rec, _ := lambdaCall(t, s, http.MethodPut, reservedPath,
		`{"ReservedConcurrentExecutions":-1}`)
	if rec.Code != 400 {
		t.Fatalf("a negative limit gave %d, want 400: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "cannot be negative") {
		t.Errorf("the refusal does not say why:\n%s", rec.Body)
	}
}

// The flag rides in the CREATE body as well as having an endpoint, the
// same shape `Publish` has.
func TestReservedConcurrencyArrivesOnTheCreate(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, `,"ReservedConcurrentExecutions":5`)
	_, doc := lambdaCall(t, s, http.MethodGet, reservedPath, "")
	if doc["ReservedConcurrentExecutions"] != 5.0 {
		t.Errorf("the create's limit was dropped: %v", doc)
	}
}

func TestDeletingTheReservedConcurrencyRemovesTheCeiling(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, `,"ReservedConcurrentExecutions":0`)

	rec, _ := lambdaCall(t, s, http.MethodDelete, reservedPath, "")
	if rec.Code != 204 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	_, doc := lambdaCall(t, s, http.MethodGet, reservedPath, "")
	if _, present := doc["ReservedConcurrentExecutions"]; present {
		t.Errorf("the ceiling survived its delete: %v", doc)
	}
	// Idempotent, like every other destroy here.
	rec, _ = lambdaCall(t, s, http.MethodDelete, reservedPath, "")
	if rec.Code != 204 {
		t.Errorf("a second delete gave %d, want 204", rec.Code)
	}
}

// --- the ceiling actually deciding --------------------------------------

// A limit of zero switches the function OFF, which is what that value is
// for in AWS and the most visible thing about the setting.
func TestAZeroCeilingThrottlesEveryInvocation(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, `,"ReservedConcurrentExecutions":0`)

	rec, doc := lambdaCall(t, s, http.MethodPost,
		"/2015-03-31/functions/writer/invocations", `{}`)
	if rec.Code != 429 {
		t.Fatalf("a zero-ceiling invoke gave %d, want 429: %s", rec.Code, rec.Body)
	}
	if doc["__type"] != "TooManyRequestsException" {
		t.Errorf("__type = %v", doc["__type"])
	}
	// The REASON says which limit was hit. A client distinguishes a
	// reserved-concurrency refusal from an account-level one, and only
	// the first is something the caller can fix.
	if doc["Reason"] != "ReservedFunctionConcurrentInvocationLimitExceeded" {
		t.Errorf("Reason = %v", doc["Reason"])
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After on a throttle")
	}
}

// With no limit set, nothing is counted and nothing is refused -- which
// is what keeps every existing function unchanged.
func TestNoCeilingMeansNoThrottle(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, "")
	rec, _ := lambdaCall(t, s, http.MethodPost,
		"/2015-03-31/functions/writer/invocations", `{}`)
	if rec.Code == 429 {
		t.Errorf("a function with no ceiling was throttled: %s", rec.Body)
	}
}

// A slot must be released on EVERY path out, including the error ones. A
// leaked slot throttles the function for ever after one failure, which
// looks exactly like the limit working -- the worst possible disguise.
func TestASlotIsReleasedWhenAnInvocationFails(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, `,"ReservedConcurrentExecutions":1`)
	arn := s.lambdaARN("writer")

	// Every one of these fails: there is no container, because the Fake
	// cannot start one. What matters is that the counter comes back to
	// zero each time rather than climbing.
	for i := 0; i < 3; i++ {
		lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions/writer/invocations", `{}`)
		if got := s.inflight.running(arn); got != 0 {
			t.Fatalf("after %d failed invocations the counter is %d, want 0", i+1, got)
		}
	}
	// And the function is still invocable rather than permanently
	// throttled: the refusal must not be a 429.
	rec, _ := lambdaCall(t, s, http.MethodPost,
		"/2015-03-31/functions/writer/invocations", `{}`)
	if rec.Code == 429 {
		t.Errorf("the function throttled itself after failed invocations: %s", rec.Body)
	}
}

// The check and the increment are ONE step. Two invocations that both see
// room for one is the lost update this project has a rule about, on a
// counter rather than a body -- and only a concurrent test can catch it.
// The ceiling admits exactly as many as it says, deterministically.
//
// This is the assertion that actually has teeth: it catches a ceiling
// that is not enforced, enforced off by one, or enforced against the
// wrong key, and it does not depend on the scheduler for any of it.
func TestTheCeilingAdmitsExactlyItsLimit(t *testing.T) {
	f := newInFlight()
	admitted := 0
	for i := 0; i < 20; i++ {
		if f.enter("arn", 4) {
			admitted++
		}
	}
	if admitted != 4 {
		t.Errorf("%d of 20 were admitted against a ceiling of 4", admitted)
	}
	if got := f.running("arn"); got != 4 {
		t.Errorf("the counter reads %d, want 4", got)
	}
	// Leaving frees exactly one slot, so the ceiling is a ceiling on what
	// is RUNNING rather than on what has ever run.
	f.leave("arn")
	if !f.enter("arn", 4) {
		t.Error("a freed slot was not reusable")
	}
	// A different function has its own count.
	if !f.enter("other", 4) {
		t.Error("one function's invocations counted against another's ceiling")
	}
}

// Under contention it must still hold. Worth having, but worth being
// honest about what it can and cannot catch.
//
// It DOES catch the lock being missing altogether, which `go test -race`
// then reports as a data race on the map. It does NOT catch the check
// and the increment being split into two separate critical sections --
// measured, not assumed: 200 goroutines released at once over 200
// rounds, plainly, under `-race`, and with `-cpu 1`, all pass with the
// split version, because the window between the two locks is a few
// nanoseconds and the scheduler has to land inside it.
//
// That is the same conclusion CLAUDE.md already records about the three
// clouds' operation registries -- "a timing test would only catch that
// when the scheduler cooperated, so the invariant is now asserted
// directly". Here the direct assertion is the one above, and the
// atomicity of `enter` is guaranteed by reading it rather than by
// running it. Said plainly, because a test named after an invariant it
// cannot check is exactly the drift this repo keeps finding.
func TestTheCeilingHoldsUnderConcurrentInvocations(t *testing.T) {
	const (
		limit  = 4
		racers = 200
	)
	f := newInFlight()
	var mu sync.Mutex
	admitted := 0
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Released all at once, so they really contend rather than
			// arriving one at a time as they are spawned.
			<-start
			if f.enter("arn", limit) {
				mu.Lock()
				admitted++
				mu.Unlock()
				// Deliberately NOT released: the ceiling is then the only
				// thing limiting the count.
			}
		}()
	}
	close(start)
	wg.Wait()
	if admitted != limit {
		t.Errorf("%d invocations were admitted against a ceiling of %d", admitted, limit)
	}
}

// --- provisioned concurrency -------------------------------------------

const provisionedPath = "/2019-09-30/functions/writer/provisioned-concurrency"

// It cannot be set on $LATEST, because the point is a fixed snapshot of
// code to keep warm and $LATEST moves. Real Lambda refuses it too.
func TestProvisionedConcurrencyRefusesLatest(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, "")

	rec, _ := lambdaCall(t, s, http.MethodPut, provisionedPath+"?Qualifier=$LATEST",
		`{"ProvisionedConcurrentExecutions":2}`)
	if rec.Code != 400 {
		t.Errorf("$LATEST gave %d, want 400: %s", rec.Code, rec.Body)
	}
	// And a missing qualifier is refused rather than defaulted.
	rec, _ = lambdaCall(t, s, http.MethodPut, provisionedPath,
		`{"ProvisionedConcurrentExecutions":2}`)
	if rec.Code != 400 {
		t.Errorf("a missing Qualifier gave %d, want 400: %s", rec.Code, rec.Body)
	}
}

// READY immediately and allocated in full: Nimbus has one container per
// function and no cold start, so there is nothing to warm up -- and a
// client polling an IN_PROGRESS that never completes would wait for ever.
func TestProvisionedConcurrencyIsReadyAtOnce(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, `,"Publish":true`)

	rec, doc := lambdaCall(t, s, http.MethodPut, provisionedPath+"?Qualifier=1",
		`{"ProvisionedConcurrentExecutions":3}`)
	if rec.Code != 202 {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	if doc["Status"] != "READY" {
		t.Errorf("Status = %v", doc["Status"])
	}
	if doc["AllocatedProvisionedConcurrentExecutions"] != 3.0 {
		t.Errorf("Allocated = %v", doc["AllocatedProvisionedConcurrentExecutions"])
	}

	_, doc = lambdaCall(t, s, http.MethodGet, provisionedPath+"?Qualifier=1", "")
	if doc["RequestedProvisionedConcurrentExecutions"] != 3.0 {
		t.Errorf("the configuration did not round-trip: %v", doc)
	}

	_, list := lambdaCall(t, s, http.MethodGet,
		"/2019-09-30/functions/writer/provisioned-concurrency-configs", "")
	if configs, _ := list["ProvisionedConcurrencyConfigs"].([]any); len(configs) != 1 {
		t.Errorf("the listing holds %v", list)
	}
}

// Nothing configured must be the exception the provider tolerates, not a
// generic failure -- the Key Vault certificate-contacts rule, in its own
// service.
func TestNoProvisionedConcurrencyIsItsOwnException(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, "")
	rec, doc := lambdaCall(t, s, http.MethodGet, provisionedPath+"?Qualifier=1", "")
	if rec.Code != 404 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if doc["__type"] != "ProvisionedConcurrencyConfigNotFoundException" {
		t.Errorf("__type = %v", doc["__type"])
	}
}

// Provisioned concurrency reserves NOTHING here, so it must not throttle.
// Stated by a test, because the opposite would be a silent divergence:
// real Lambda's provisioned concurrency does not cap invocations either.
func TestProvisionedConcurrencyDoesNotThrottle(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	writerWith(t, s, `,"Publish":true`)
	lambdaCall(t, s, http.MethodPut, provisionedPath+"?Qualifier=1",
		`{"ProvisionedConcurrentExecutions":1}`)

	rec, _ := lambdaCall(t, s, http.MethodPost,
		"/2015-03-31/functions/writer/invocations", `{}`)
	if rec.Code == 429 {
		t.Errorf("provisioned concurrency throttled an invocation: %s", rec.Body)
	}
}
