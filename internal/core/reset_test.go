package core

import "testing"

// A cloud's root -- the subscription, the account, the project -- is there from
// the start, and a reset has to leave a server as it was at the start. Without
// it `az login` finds no subscription, and the picture has no cities.
func TestAResetPutsBackWhatAFreshServerHas(t *testing.T) {
	bus := NewBus(10)
	s, err := NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	root := func() {
		if !s.Exists("root") {
			s.Put(&Resource{Cloud: "aws", ID: "root", Type: "AWS::Account", Name: "root"})
		}
	}
	root()
	s.OnReset(root)
	s.Put(&Resource{Cloud: "aws", ID: "thing", Type: "T", Name: "thing"})
	s.Reset()
	if !s.Exists("root") || s.Exists("thing") {
		t.Errorf("after a reset: root %v, thing %v", s.Exists("root"), s.Exists("thing"))
	}
	events := bus.AllEvents()
	if last := events[len(events)-1]; last.Kind != "resource" || last.Action != "create" {
		t.Errorf("the page hears of it last as %q %q, and it must come after the reset", last.Kind, last.Action)
	}
}
