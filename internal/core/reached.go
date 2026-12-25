package core

import (
	"context"
	"net/http"
)

// A request to running code -- a function, a container app, a service -- or to
// the data of a storage account, a vault or a topic names it by hostname or in
// the URL's middle, which the recorded path does not show. So the handler that
// knows says which resource was reached, and the record carries it.

type reachedKey struct{}

// TrackReached prepares a request for Reached. The second result is what was
// reached, once the request has been answered.
func TrackReached(r *http.Request) (*http.Request, *string) {
	id := new(string)
	return r.WithContext(context.WithValue(r.Context(), reachedKey{}, id)), id
}

// Reached records which resource a request was for. For running code it is said
// just before the request is passed on, and never for one that Nimbus refused
// itself: nothing ran. A data plane that refuses a call was reached.
func Reached(r *http.Request, id string) {
	if p, ok := r.Context().Value(reachedKey{}).(*string); ok {
		*p = id
	}
}
