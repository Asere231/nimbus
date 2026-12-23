package funcs

import (
	"bytes"
	"encoding/json"
	"regexp"
	"time"
)

// Deciding whether a handler threw, when the emulator will not say.
//
// # What was measured
//
// Real Lambda answers a failed invocation with an `X-Amz-Function-Error:
// Unhandled` HEADER, and `aws lambda invoke` reports `FunctionError`
// from that header alone. **The Runtime Interface Emulator in AWS's
// current base images does not send it.** Measured three ways:
//
//   - public.ecr.aws/lambda/python:3.12, handler raising ImportError
//   - the same image, handler with a plain `raise ValueError`
//   - public.ecr.aws/lambda/nodejs:20, handler with `throw new Error`
//
// Every one answered **200 with no `X-Amz-*` header of any kind**,
// carrying the documented error document in the body. So passing the
// header straight through reported every crashed handler as a SUCCESS,
// and three behaviours silently never fired: `aws lambda invoke`'s
// FunctionError, an event source mapping's "the handler threw, retry",
// and a function URL's 502. A crashed handler's records were dropped
// rather than retried, with nothing anywhere saying so.
//
// # Why this is a SHAPE MATCH and not a signal
//
// There is no signal to use. A success and a failure are both `200` with
// `Content-Type: text/plain`, and the bodies differ only in fields a
// handler is allowed to return. This function therefore recognises the
// error DOCUMENT, which is a guess about what the payload means -- the
// one thing the rest of this project refuses to do, so it is worth
// being explicit about why it is the right answer here:
//
//   - The alternative is not "no guess". Passing the header through
//     guesses that nothing ever crashes, which is wrong every single
//     time something does.
//   - The two guesses fail in opposite directions. A false positive
//     costs a retry of work that already succeeded. A false negative
//     throws work away silently. One is recoverable and visible, the
//     other is neither.
//
// # The false positive, stated rather than hidden
//
// A handler whose ENTIRE return value is an error document -- both
// `errorMessage` and `errorType`, and nothing outside the known set --
// is read as a crash. That case is genuinely undecidable: the bytes are
// identical to a real failure's, so no implementation could tell them
// apart, real Lambda included if it had only the body to go on. A
// handler returning any other field alongside them is NOT matched,
// which is what keeps an ordinary payload that happens to mention an
// error safe.
//
// # It retires itself
//
// The header WINS whenever it is present. If a future RIE starts
// sending it, the shape match stops being consulted with no change
// here, and nothing has to notice.

// errorDocumentKeys is every field AWS's error document is documented to
// carry, across runtimes. The match requires the payload's keys to be a
// SUBSET of these: an unknown key means a handler returned something of
// its own, which a failure never does.
//
// `stackTrace` is Python, Java and Ruby; `trace` is Node -- measured, and
// the reason the trace cannot simply be REQUIRED: a custom runtime on
// provided.al2 posts only a message and a type to the Runtime API, so
// insisting on a trace would miss those and go back to losing their work.
var errorDocumentKeys = map[string]bool{
	"errorMessage": true,
	"errorType":    true,
	"stackTrace":   true,
	"trace":        true,
	"requestId":    true,
	"cause":        true,
}

// functionErrorOf decides what to report for one invocation.
//
// The header is authoritative when present. Otherwise the payload is
// examined, for the reasons above.
func functionErrorOf(header string, payload []byte) string {
	if header != "" {
		return header
	}
	if looksLikeErrorDocument(payload) {
		// "Unhandled" is what real Lambda sends for a handler that
		// raised, and what every client is written to match on.
		return "Unhandled"
	}
	return ""
}

// looksLikeErrorDocument reports whether a payload is AWS's error
// document and nothing else.
func looksLikeErrorDocument(payload []byte) bool {
	// Decoded into map[string]json.RawMessage rather than map[string]any,
	// so a huge stack trace or a deeply nested `cause` is not walked and
	// rebuilt on every invocation.
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(payload, &doc); err != nil {
		// Not a JSON object at all: a handler returning a string, a
		// number, a list or nothing. None of those is a failure.
		return false
	}
	for key := range doc {
		if !errorDocumentKeys[key] {
			return false
		}
	}
	// Both are always present in a real failure, in every runtime
	// measured, and they must be STRINGS: `{"errorMessage": {...}}` is a
	// handler's own structure, not AWS's.
	return isJSONString(doc["errorMessage"]) && isJSONString(doc["errorType"])
}

// timedOutText is what the emulator answers, as plain text and with status 200,
// for a run it ended at the timeout (measured 2026-12-23).
var timedOutText = regexp.MustCompile(`^Task timed out after [0-9.]+ seconds$`)

func timedOut(payload []byte) bool { return timedOutText.Match(bytes.TrimSpace(payload)) }

// timeoutDocument is the same thing as real Lambda says it: an error document.
func timeoutDocument(text []byte) []byte {
	doc, _ := json.Marshal(map[string]string{"errorType": "Sandbox.Timedout",
		"errorMessage": time.Now().UTC().Format("2006-01-02T15:04:05.000Z ") + string(bytes.TrimSpace(text))})
	return doc
}

func isJSONString(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var s string
	return json.Unmarshal(raw, &s) == nil
}
