package core

import (
	"net/http/httptest"
	"testing"
)

func TestReachedIsKeptForTheRequestItIsSaidOf(t *testing.T) {
	r, reached := TrackReached(httptest.NewRequest("GET", "/x", nil))
	other, none := TrackReached(httptest.NewRequest("GET", "/y", nil))
	Reached(r, "app")
	if *reached != "app" || *none != "" {
		t.Fatalf("reached %q and %q", *reached, *none)
	}
	Reached(r, "") // it did not answer after all
	if *reached != "" {
		t.Fatalf("still %q", *reached)
	}
	Reached(other, "b")
	Reached(httptest.NewRequest("GET", "/z", nil), "nobody asked") // no panic
}
