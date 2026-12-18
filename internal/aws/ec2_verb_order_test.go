package aws

import (
	"encoding/json"
	"testing"
)

// Stop, start, reboot and terminate each answer at once and do the slow part
// in the background, and two of those started back to back may run in either
// order. Measured 2026-12-18 with eight parallel copies of a stop followed by
// a start: 337 of 800 instances ended in the state of the request that came
// FIRST -- running after a stop that came last, stopped after a start that
// came last -- where unloaded it was 0 of 100. The newest request decides now,
// and these tests hold the background work and run it newest first, the
// order the scheduler chose for those 337.

// holdVerbs collects instance verbs' background work instead of running it.
func holdVerbs(s *Server) *[]func() {
	held := &[]func(){}
	s.instanceWork = func(f func()) { *held = append(*held, f) }
	return held
}

// runNewestFirst runs what holdVerbs collected, in reverse.
func runNewestFirst(held *[]func()) {
	for i := len(*held) - 1; i >= 0; i-- {
		(*held)[i]()
	}
	*held = nil
}

func TestAStartAfterAStopEndsRunningInEitherOrder(t *testing.T) {
	s, _ := instanceServer(t)
	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateRunning)
	held := holdVerbs(s)
	mustEC2(t, s, "Action=StopInstances&InstanceId.1="+id)
	mustEC2(t, s, "Action=StartInstances&InstanceId.1="+id)
	runNewestFirst(held)
	if got := describeOneInstance(t, s, id).State.Name; got != stateRunning {
		t.Errorf("a stop then a start ended %q, want running", got)
	}
}

func TestAStopAfterAStartEndsStoppedInEitherOrder(t *testing.T) {
	s, _ := instanceServer(t)
	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateRunning)
	mustEC2(t, s, "Action=StopInstances&InstanceId.1="+id)
	s.waitForStarts()
	held := holdVerbs(s)
	mustEC2(t, s, "Action=StartInstances&InstanceId.1="+id)
	mustEC2(t, s, "Action=StopInstances&InstanceId.1="+id)
	runNewestFirst(held)
	if got := describeOneInstance(t, s, id).State.Name; got != stateStopped {
		t.Errorf("a start then a stop ended %q, want stopped", got)
	}
}

// A reboot a stop overtook never runs, so nothing would clear the mark that
// says one is under way, and a restart of Nimbus would then reboot a stopped
// instance. The stop clears it.
func TestAStopAfterARebootLeavesNoRebootPending(t *testing.T) {
	s, _ := instanceServer(t)
	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateRunning)
	held := holdVerbs(s)
	mustEC2(t, s, "Action=RebootInstances&InstanceId.1="+id)
	mustEC2(t, s, "Action=StopInstances&InstanceId.1="+id)
	runNewestFirst(held)
	if got := describeOneInstance(t, s, id).State.Name; got != stateStopped {
		t.Errorf("a reboot then a stop ended %q, want stopped", got)
	}
	res, err := s.store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.Unmarshal(res.Body, &body)
	if body[rebootingField] != nil {
		t.Errorf("a reboot still reads as under way: %v", body[rebootingField])
	}
}

// In the order they were asked, as an unloaded machine runs them, the result
// is the same.
func TestAStartAfterAStopEndsRunningInOrderToo(t *testing.T) {
	s, _ := instanceServer(t)
	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateRunning)
	held := holdVerbs(s)
	mustEC2(t, s, "Action=StopInstances&InstanceId.1="+id)
	mustEC2(t, s, "Action=StartInstances&InstanceId.1="+id)
	for _, f := range *held {
		f()
	}
	if got := describeOneInstance(t, s, id).State.Name; got != stateRunning {
		t.Errorf("a stop then a start ended %q, want running", got)
	}
}
