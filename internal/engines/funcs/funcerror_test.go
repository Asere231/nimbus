package funcs

import "testing"

// Every payload here is a REAL one, captured from AWS's own base images
// against a handler written to fail -- see funcerror.go for how they
// were measured and why a shape match is what decides.

// The exact body public.ecr.aws/lambda/python:3.12 returns for a
// handler that raises. Note the 200 it arrives with, and that no
// X-Amz-Function-Error header comes with it.
const pythonRaise = `{"errorMessage": "deliberate", "errorType": "ValueError", ` +
	`"requestId": "09b1b31f-249b-4901-ba32-c521450564db", ` +
	`"stackTrace": ["  File \"/var/task/app.py\", line 2, in handler\n    raise ValueError(\"deliberate\")\n"]}`

// And public.ecr.aws/lambda/nodejs:20, which spells the trace `trace`
// where Python spells it `stackTrace`.
const nodeThrow = `{"errorType":"Error","errorMessage":"deliberate",` +
	`"trace":["Error: deliberate","    at Runtime.handler (file:///var/task/index.mjs:1:44)"]}`

func TestARealFailureIsRecognisedWithoutTheHeader(t *testing.T) {
	for name, payload := range map[string]string{
		"python": pythonRaise,
		"node":   nodeThrow,
		// A custom runtime on provided.al2 posts only a message and a
		// type to the Runtime API, with no trace at all -- which is why
		// the trace cannot be required.
		"custom runtime, no trace": `{"errorMessage":"boom","errorType":"Error"}`,
	} {
		if got := functionErrorOf("", []byte(payload)); got != "Unhandled" {
			t.Errorf("%s: a crashed handler reported %q, want Unhandled", name, got)
		}
	}
}

// The payloads an ordinary handler returns. Reporting any of these as a
// failure would retry work that succeeded.
func TestAnOrdinaryPayloadIsNotAFailure(t *testing.T) {
	for name, payload := range map[string]string{
		"an object":               `{"ok": true}`,
		"a function URL envelope": `{"statusCode": 200, "body": "hi"}`,
		"an empty object":         `{}`,
		"null":                    `null`,
		"a string":                `"hello"`,
		"a number":                `12`,
		"a list":                  `[1, 2, 3]`,
		"not JSON at all":         `this is not json`,
		"nothing":                 ``,
		// The important ones: a payload that MENTIONS an error but
		// carries a field of its own. A failure never does, so the
		// extra key is what keeps this safe.
		"an error beside real data": `{"errorMessage":"nope","errorType":"E","items":[]}`,
		"a wrapped error":           `{"error":{"errorMessage":"x","errorType":"E"}}`,
		// The fields present but not STRINGS: a handler's own structure
		// under AWS's names.
		"errorMessage is an object": `{"errorMessage":{"detail":"x"},"errorType":"E"}`,
		"errorType is a number":     `{"errorMessage":"x","errorType":7}`,
		// One of the pair missing. A real failure always has both.
		"only a message":           `{"errorMessage":"x"}`,
		"only a type":              `{"errorType":"E"}`,
		"a trace and nothing else": `{"stackTrace":["a"]}`,
	} {
		if got := functionErrorOf("", []byte(payload)); got != "" {
			t.Errorf("%s: an ordinary payload reported %q, want no error\n  %s",
				name, got, payload)
		}
	}
}

// The KNOWN false positive, asserted rather than left to be discovered.
//
// A handler whose entire return value IS an error document is read as a
// crash, because the bytes are identical to a real failure's -- no
// implementation could tell them apart from the body alone, real Lambda
// included if that were all it had. Pinned so that a later change making
// the match narrower has to confront the trade-off: narrowing it means
// going back to dropping some real failures silently, which is the worse
// direction.
func TestAHandlerReturningOnlyAnErrorDocumentIsMisread(t *testing.T) {
	payload := `{"errorMessage": "I am a legitimate payload", "errorType": "NotReally"}`
	if got := functionErrorOf("", []byte(payload)); got != "Unhandled" {
		t.Errorf("the stated false positive no longer happens (%q) -- if that is "+
			"deliberate, check that no real failure became invisible", got)
	}
}

// The header WINS whenever it is there, so the shape match retires
// itself the day RIE starts sending one. Nothing has to notice.
func TestTheHeaderWinsOverTheShape(t *testing.T) {
	// A real failure's body, with a header saying something else.
	if got := functionErrorOf("Handled", []byte(pythonRaise)); got != "Handled" {
		t.Errorf("the shape overrode the header: %q", got)
	}
	// And an ordinary payload with a header: still a failure, because the
	// header is the authority.
	if got := functionErrorOf("Unhandled", []byte(`{"ok":true}`)); got != "Unhandled" {
		t.Errorf("a header-reported failure was dropped: %q", got)
	}
}
