package core

import "testing"

// A resource nested under what is deleted can outlive it, moved out by keep;
// what hangs below the ones that do not is deleted as ever.
func TestDeleteKeepingMovesWhatItKeeps(t *testing.T) {
	s, err := NewStore(NewBus(10), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Resource{{ID: "root"}, {ID: "topic", ParentID: "root"}, {ID: "stays", ParentID: "topic"},
		{ID: "below", ParentID: "stays"}, {ID: "goes", ParentID: "topic"}} {
		s.Put(&r)
	}
	var asked []string
	gone, err := s.DeleteKeeping("topic", func(r *Resource) bool {
		asked = append(asked, r.ID)
		if r.ID != "stays" && r.ID != "below" {
			r.Name = "changed and not kept"
			return false
		}
		if r.ID == "stays" {
			r.ParentID = "root"
		}
		return true
	})
	if err != nil || len(gone) != 2 || len(asked) != 3 {
		t.Fatalf("deleted %v, asked about %v (%v); want goes and topic, and all but topic", gone, asked, err)
	}
	for _, r := range gone {
		if r.Name != "" {
			t.Errorf("%s was changed by being asked about", r.ID)
		}
	}
	if r, err := s.Get("stays"); err != nil || r.ParentID != "root" {
		t.Errorf("stays is %+v (%v)", r, err)
	}
	if !s.Exists("below") || s.Exists("goes") || s.Exists("topic") {
		t.Error("the wrong ones went")
	}
}
