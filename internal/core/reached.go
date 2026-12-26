package core

import (
	"context"
	"net/http"
)

// A request to running code -- a function, a container app, a service -- or to
// the data of a storage account, a vault or a topic names it by hostname or in
// the URL's middle, which the recorded path does not show. So the handler that
// knows says which resource was reached, and the record carries it.
//
// Who made the call is known less often. A caller sends a credential, and most
// name an identity that many may hold: a role, a service account, an account
// key. Only a credential that Nimbus itself gave to ONE resource says that this
// resource is calling. Those are a function's session token, an instance's or a
// VM's from its metadata server, and a Cloud Run container's. For every other
// call the record has no caller, and nothing may guess one.

type traceKey struct{}

// Trace is what the handlers found out about one request.
type Trace struct{ Resource, Caller string }

// TrackReached prepares a request for Reached and CalledBy. The second result
// holds what they said, once the request has been answered.
func TrackReached(r *http.Request) (*http.Request, *Trace) {
	t := new(Trace)
	return r.WithContext(context.WithValue(r.Context(), traceKey{}, t)), t
}

// Reached records which resource a request was for. For running code it is said
// just before the request is passed on, and never for one that Nimbus refused
// itself: nothing ran. A data plane that refuses a call was reached.
func Reached(r *http.Request, id string) {
	if t, ok := r.Context().Value(traceKey{}).(*Trace); ok {
		t.Resource = id
	}
}

// CalledBy records which resource made a request.
func CalledBy(r *http.Request, id string) {
	if t, ok := r.Context().Value(traceKey{}).(*Trace); ok {
		t.Caller = id
	}
}
