package core

import (
	"strings"
	"testing"
)

func TestMarkDeletingCoversTheCascadeAndSurvivesAWriteAndARestart(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(NewBus(10), dir)
	if err != nil {
		t.Fatal(err)
	}
	put := func(id, parent string) { s.Put(&Resource{Cloud: "gcp", ID: id, ParentID: parent, Body: []byte(`{}`)}) }
	put("/svc", "")
	put("/svc/rev", "/svc")
	put("child", "/svc")
	put("/svc2", "")
	s.MarkDeleting("/SVC")
	put("/svc", "") // a write that overlaps the delete
	_ = s.Update("/svc", func(b map[string]any) error { b["x"] = 1; return nil })

	again, err := NewStore(NewBus(10), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []*Store{s, again} {
		for id, want := range map[string]bool{"/svc": false, "/svc/rev": false, "child": false, "/svc2": true, "/absent": false} {
			if got := st.Wanted(id); got != want {
				t.Errorf("Wanted(%s) = %v, want %v", id, got, want)
			}
		}
	}
	r, _ := again.Get("/svc")
	if strings.Contains(string(r.Body), "eleting") {
		t.Errorf("a client would see the mark: %s", r.Body)
	}
	// Deleted and made again, it is wanted.
	if _, err := s.Delete("/svc"); err != nil {
		t.Fatal(err)
	}
	put("/svc", "")
	if !s.Wanted("/svc") {
		t.Error("a new resource of the same id is still marked")
	}
}
