package gcp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// An instance's create, stop, start and reset answered a RUNNING operation
// whose stored copy said DONE, so the first poll was told it was over.
// Measured 2026-12-12 with gcloud 592.0.0: `instances stop` returned with the
// instance STOPPING and its container up, create at PROVISIONING, reset at
// STAGING, and a create whose image does not exist exited 0. Terraform wrote
// the wrong status to state and wanted to stop the instance again. Both
// clients wait for the operation, not for the state.

// operationOf is what a poll of an operation says.
func operationOf(t *testing.T, s *Server, op map[string]any) map[string]any {
	t.Helper()
	return must(t, s, http.MethodGet, strings.TrimPrefix(str(op["selfLink"]), base), "")
}

func doneOperation(t *testing.T, s *Server, op map[string]any) map[string]any {
	t.Helper()
	var got map[string]any
	if !waitFor(func() bool { got = operationOf(t, s, op); return got["status"] == "DONE" }) {
		t.Fatalf("the operation never finished: %v", got)
	}
	return got
}

func TestAnInstanceOperationIsDoneWhenTheStateIsReached(t *testing.T) {
	s, _ := instanceServer(t)
	makeInstanceNetwork(t, s)
	for _, c := range []struct{ path, body, during, after string }{
		{"/instances", insertInstanceBody, "PROVISIONING", "RUNNING"},
		{"/instances/web/stop", "", "STOPPING", "TERMINATED"},
		{"/instances/web/start", "", "STAGING", "RUNNING"},
		{"/instances/web/reset", "", "STAGING", "RUNNING"},
	} {
		// The work waits for this lock, so it has certainly not been done.
		s.vmMu.Lock()
		op := must(t, s, http.MethodPost, zonePath+c.path, c.body)
		polled := operationOf(t, s, op)
		during := str(must(t, s, http.MethodGet, zonePath+"/instances/web", "")["status"])
		s.vmMu.Unlock()
		if op["status"] != "RUNNING" || polled["status"] != "RUNNING" || polled["endTime"] != nil || during != c.during {
			t.Errorf("%s: answered %v, polled %v (ended %v), instance %s; want RUNNING, RUNNING, %s",
				c.path, op["status"], polled["status"], polled["endTime"], during, c.during)
		}
		done := doneOperation(t, s, op)
		if got := str(must(t, s, http.MethodGet, zonePath+"/instances/web", "")["status"]); got != c.after {
			t.Errorf("%s: DONE with the instance %s, want %s", c.path, got, c.after)
		}
		if done["error"] != nil || done["endTime"] == nil {
			t.Errorf("%s: finished as %v", c.path, done)
		}
	}
}

// A boot that fails says so on the operation, which is the only place a client
// waiting on it looks: gcloud exited 0 for an image that does not exist.
func TestABootThatFailsFailsItsOperation(t *testing.T) {
	s, f := instanceServer(t)
	makeInstanceNetwork(t, s)
	check := func(what string, op map[string]any) {
		t.Helper()
		done := doneOperation(t, s, op)
		e, _ := done["error"].(map[string]any)
		list, _ := e["errors"].([]any)
		if len(list) != 1 {
			t.Fatalf("%s: the operation carries no error: %v", what, done)
		}
		first := list[0].(map[string]any)
		if str(first["code"]) == "" || !strings.Contains(str(first["message"]), "injected") ||
			done["httpErrorStatusCode"] != float64(http.StatusInternalServerError) || str(done["httpErrorMessage"]) == "" {
			t.Errorf("%s: error %v in %v", what, first, done)
		}
	}
	status := func() string {
		_, doc := call(t, s, http.MethodGet, zonePath+"/instances/web", "")
		return str(doc["status"])
	}
	f.FailRun = errors.New("injected")
	check("create", must(t, s, http.MethodPost, zonePath+"/instances", insertInstanceBody))
	// The provider drops an instance whose create failed. One left behind
	// answered 409 to the next apply.
	if rec, _ := call(t, s, http.MethodGet, zonePath+"/instances/web", ""); rec.Code != http.StatusNotFound {
		t.Errorf("a failed create left an instance: %s", rec.Body)
	}

	f.FailRun = nil
	doneOperation(t, s, must(t, s, http.MethodPost, zonePath+"/instances", insertInstanceBody))
	_ = s.vms.DeleteFor(context.Background(), s.instanceLink("zones/us-central1-a", "web"), "web")
	f.FailRun = errors.New("injected")
	check("start", must(t, s, http.MethodPost, zonePath+"/instances/web/start", ""))
	if got := status(); got != "TERMINATED" {
		t.Errorf("after a failed start the instance reads %s", got)
	}
	f.FailRun = nil
	doneOperation(t, s, must(t, s, http.MethodPost, zonePath+"/instances/web/start", ""))
	// And for one that has a container to start again.
	doneOperation(t, s, must(t, s, http.MethodPost, zonePath+"/instances/web/stop", ""))
	f.Unavailable = true
	done := doneOperation(t, s, must(t, s, http.MethodPost, zonePath+"/instances/web/start", ""))
	if done["error"] == nil {
		t.Errorf("a start Docker refused succeeded: %v", done)
	}
}

// A delete ends whatever operation was waiting for the instance, or its
// client waits for ever.
func TestDeletingAnInstanceEndsTheOperationWaitingForIt(t *testing.T) {
	s, _ := instanceServer(t)
	makeInstanceNetwork(t, s)
	s.vmMu.Lock()
	op := must(t, s, http.MethodPost, zonePath+"/instances", insertInstanceBody)
	s.store.MarkDeleting(s.instanceLink("zones/us-central1-a", "web"))
	s.vmMu.Unlock()
	if done := doneOperation(t, s, op); done["error"] == nil {
		t.Errorf("the create of a deleted instance succeeded: %v", done)
	}

	// Gone altogether before the start got its turn.
	s, _ = instanceServer(t)
	runInstance(t, s)
	s.vmMu.Lock()
	op = must(t, s, http.MethodPost, zonePath+"/instances/web/start", "")
	link := s.instanceLink("zones/us-central1-a", "web")
	_, _ = s.store.Delete(link)
	s.vmMu.Unlock()
	if done := doneOperation(t, s, op); done["error"] == nil {
		t.Errorf("the start of a deleted instance succeeded: %v", done)
	}
}
