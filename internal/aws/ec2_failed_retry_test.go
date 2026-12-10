package aws

import (
	"errors"
	"strings"
	"testing"
)

// Starting and stopping an instance the engine has no container for.
//
// The engine registers an instance only once its container is really
// running, so there are two ordinary ways to have a stored instance with
// nothing registered: its `docker run` failed (ec2_failed_start_test.go),
// or a restart found no container to adopt. applyInstanceChange returned
// early in that case and only Terminate had a branch there -- so the state
// the handler had already written stayed for ever.
//
// Measured 2026-12-10 with aws-cli 1.40.33 against a scratch server, an
// instance tagged `nimbus:image=hello-world` (no /bin/sh, so `docker run`
// fails). It read `stopped` with Server.InternalError, correctly. Then:
//
//	aws ec2 start-instances  -> 200, CurrentState "pending"
//	                            and `pending` 110 MINUTES later
//	aws ec2 stop-instances   -> 200, CurrentState "stopping"
//	                            and `stopping` 30s later, for ever
//	aws ec2 terminate-instances -> terminated, which was the one case handled
//
// `pending` means the machine is coming up and nothing was coming. Real
// EC2 reports a launch that failed as `terminated` and refuses to start a
// terminated instance; Nimbus keeps it `stopped`, a stated divergence --
// so a stopped instance that refused to start would be a third state
// matching neither cloud. A start boots it again (Bryan, 2026-12-10): the
// cause here is usually transient -- Docker was not running, the image was
// absent -- the stored instance is intact, and a second failure lands in
// exactly the state the first one left.

// TestStartingAFailedInstanceBootsItAgain is the transient case: the host
// problem goes away and the instance comes up on the next start.
func TestStartingAFailedInstanceBootsItAgain(t *testing.T) {
	s, f := instanceServer(t)
	// One failure, then the daemon behaves. FailRunNext rather than
	// setting a field between the two boots: the test never writes to the
	// Fake while a goroutine of the engine's might read it.
	f.FailRunNext = []error{errors.New("docker: Cannot connect to the Docker daemon")}

	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateStopped)
	if got := instanceContainers(t, s, id); len(got) != 0 {
		t.Fatalf("the failed start left %v", got)
	}

	mustEC2(t, s, "Action=StartInstances&InstanceId.1="+id)
	waitForState(t, s, id, stateRunning)

	if got := instanceContainers(t, s, id); len(got) != 1 {
		t.Errorf("after the retry the instance has containers %v, want one", got)
	}
	// And the reason the FIRST failure left is gone: an instance that is
	// running while still reporting why it once did not is the
	// stale-field trap, and a client reads stateReason on every refresh.
	if reason, _ := describeStateReason(t, s, id); reason != nil {
		t.Errorf("a running instance still reports stateReason %+v", reason)
	}
}

// A retry that fails again lands back on stopped with the reason -- the
// same clean state the first failure left, not a second lying `pending`.
func TestAFailedRetryLandsBackOnStopped(t *testing.T) {
	s, f := instanceServer(t)
	f.FailRun = errors.New("pulling nope:x: connection refused")

	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateStopped)

	mustEC2(t, s, "Action=StartInstances&InstanceId.1="+id)
	waitForState(t, s, id, stateStopped)

	reason, state := describeStateReason(t, s, id)
	if state != stateStopped {
		t.Errorf("state = %q, want %q", state, stateStopped)
	}
	if reason == nil || reason.Code != "Server.InternalError" ||
		!strings.Contains(reason.Message, "connection refused") {
		t.Errorf("stateReason = %+v, want Server.InternalError naming the failure", reason)
	}
	if got := instanceContainers(t, s, id); len(got) != 0 {
		t.Errorf("the failed retry left %v", got)
	}
}

// Stopping an instance with no container reaches stopped. It is already
// off; the point is that the transient `stopping` the handler wrote does
// not stay.
func TestStoppingAnInstanceWithNoContainerReachesStopped(t *testing.T) {
	s, f := instanceServer(t)
	f.FailRun = errors.New("pulling nope:x: connection refused")

	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateStopped)

	mustEC2(t, s, "Action=StopInstances&InstanceId.1="+id)
	waitForState(t, s, id, stateStopped)
	if _, state := describeStateReason(t, s, id); state != stateStopped {
		t.Errorf("state = %q, want %q", state, stateStopped)
	}
}
