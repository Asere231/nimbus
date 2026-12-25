package core

import (
	"context"
	"net/http"
)

// A request that Nimbus passes on to running code -- a function, a container
// app, a service -- names it by hostname or in the URL's middle, which the
// recorded path does not show. So the handler that passes it on says which
// resource it reached, and the record of the request carries it.

type reachedKey struct{}

// TrackReached prepares a request for Reached. The second result is what was
// reached, once the request has been answered.
func TrackReached(r *http.Request) (*http.Request, *string) {
	id := new(string)
	return r.WithContext(context.WithValue(r.Context(), reachedKey{}, id)), id
}

// Reached records that a request was passed on to a resource's own code. It is
// said just before that, and never for a request Nimbus refused itself.
func Reached(r *http.Request, id string) {
	if p, ok := r.Context().Value(reachedKey{}).(*string); ok {
		*p = id
	}
}
