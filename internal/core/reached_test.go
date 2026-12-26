package core

import (
	"net/http/httptest"
	"testing"
)

func TestReachedIsKeptForTheRequestItIsSaidOf(t *testing.T) {
	r, reached := TrackReached(httptest.NewRequest("GET", "/x", nil))
	other, none := TrackReached(httptest.NewRequest("GET", "/y", nil))
	Reached(r, "app")
	if reached.Resource != "app" || *none != (Trace{}) {
		t.Fatalf("reached %q and %q", reached.Resource, *none)
	}
	Reached(r, "") // it did not answer after all
	if reached.Resource != "" {
		t.Fatalf("still %q", reached.Resource)
	}
	CalledBy(r, "fn")
	if *reached != (Trace{Caller: "fn"}) || *none != (Trace{}) {
		t.Fatalf("a caller: %+v and %+v", *reached, *none)
	}
	Reached(other, "b")
	CalledBy(httptest.NewRequest("GET", "/z", nil), "nobody asked") // no panic
	Reached(httptest.NewRequest("GET", "/z", nil), "nobody asked")  // no panic
}
