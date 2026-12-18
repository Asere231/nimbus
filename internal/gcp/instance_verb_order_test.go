package gcp

import "testing"

// A stop, start or reset answers with a pending operation and does the slow
// part in the background, and two asked back to back may run in either order.
// Measured 2026-12-18 with eight parallel copies: 516 of 800 instances ended
// in the state of the verb that came FIRST, where unloaded it was 1 of 100,
// with every operation reading DONE. The newest verb decides now; these tests
// hold the background work and run it newest first.

func holdVerbs(s *Server) *[]func() {
	held := &[]func(){}
	s.instanceWork = func(f func()) { *held = append(*held, f) }
	return held
}

func runNewestFirst(held *[]func()) {
	for i := len(*held) - 1; i >= 0; i-- {
		(*held)[i]()
	}
	*held = nil
}

// operationDone asserts the operation an instance verb answered with reads
// DONE with no error: the verb was carried out, by the newer one it led to.
func operationDone(t *testing.T, s *Server, op map[string]any) {
	t.Helper()
	_, doc := call(t, s, "GET", zonePath+"/operations/"+str(op["name"]), "")
	if str(doc["status"]) != "DONE" || doc["error"] != nil {
		t.Errorf("the %s operation reads %v, error %v", str(op["operationType"]), doc["status"], doc["error"])
	}
}

func TestAGCEStartAfterAStopEndsRunningInEitherOrder(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	waitForInstanceStatus(t, s, "web", "RUNNING")
	held := holdVerbs(s)
	stop := must(t, s, "POST", zonePath+"/instances/web/stop", "")
	start := must(t, s, "POST", zonePath+"/instances/web/start", "")
	runNewestFirst(held)
	if _, doc := call(t, s, "GET", zonePath+"/instances/web", ""); str(doc["status"]) != "RUNNING" {
		t.Errorf("a stop then a start ended %q, want RUNNING", str(doc["status"]))
	}
	operationDone(t, s, stop)
	operationDone(t, s, start)
}

func TestAGCEStopAfterAStartEndsTerminatedInEitherOrder(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	waitForInstanceStatus(t, s, "web", "RUNNING")
	must(t, s, "POST", zonePath+"/instances/web/stop", "")
	s.waitForStarts()
	held := holdVerbs(s)
	start := must(t, s, "POST", zonePath+"/instances/web/start", "")
	stop := must(t, s, "POST", zonePath+"/instances/web/stop", "")
	runNewestFirst(held)
	if _, doc := call(t, s, "GET", zonePath+"/instances/web", ""); str(doc["status"]) != "TERMINATED" {
		t.Errorf("a start then a stop ended %q, want TERMINATED", str(doc["status"]))
	}
	operationDone(t, s, start)
	operationDone(t, s, stop)
}

func TestAGCEStopAfterAResetEndsTerminatedInEitherOrder(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	waitForInstanceStatus(t, s, "web", "RUNNING")
	held := holdVerbs(s)
	must(t, s, "POST", zonePath+"/instances/web/reset", "")
	must(t, s, "POST", zonePath+"/instances/web/stop", "")
	runNewestFirst(held)
	if _, doc := call(t, s, "GET", zonePath+"/instances/web", ""); str(doc["status"]) != "TERMINATED" {
		t.Errorf("a reset then a stop ended %q, want TERMINATED", str(doc["status"]))
	}
}

func TestAGCEStartAfterAStopEndsRunningInOrderToo(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	waitForInstanceStatus(t, s, "web", "RUNNING")
	held := holdVerbs(s)
	must(t, s, "POST", zonePath+"/instances/web/stop", "")
	must(t, s, "POST", zonePath+"/instances/web/start", "")
	for _, f := range *held {
		f()
	}
	if _, doc := call(t, s, "GET", zonePath+"/instances/web", ""); str(doc["status"]) != "RUNNING" {
		t.Errorf("a stop then a start ended %q, want RUNNING", str(doc["status"]))
	}
}
