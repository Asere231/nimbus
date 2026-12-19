package azure

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A deployment reports ARM's own states, and a restart cannot strand one.
//
// Measured with az 2.90.0 on a scratch server before either was fixed, with
// a template holding one AKS cluster:
//
//   - `az deployment group show` read provisioningState "Creating" for the
//     ~6 s the deployment ran. ARM's deployment states are Accepted,
//     Running, Succeeded, Failed and Canceled; Creating is the generic
//     long-running state every Provision type shares, and it is not one of
//     them.
//   - A deployment caught mid-run by a --persist restart read "Creating"
//     before the SIGTERM, in state.json after it, and for every read over
//     the following minutes. The run is a goroutine and nothing resumes it,
//     so nothing would ever move it on.

// A running deployment reports Running, in its PUT response and on every
// read while it runs, and Succeeded once it is done. What it creates keeps
// its own states: the VM it waits for is still Creating.
func TestARunningDeploymentReportsRunning(t *testing.T) {
	s, f := waitServer(t, "")
	block := make(chan struct{})
	f.BlockRun = block

	id := startDeployment(t, s, "dep-running", vmTemplate)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if s.store.Exists(vmWID()) {
			if state, _ := stateOf(t, s, vmWID()); state == "Creating" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the deployment never reached the VM")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if state, _ := stateOf(t, s, id); state != "Running" {
		t.Errorf("a deployment that is still running reports %q, want Running", state)
	}

	close(block)
	if state, props := awaitTerminal(t, s, id); state != "Succeeded" {
		t.Fatalf("the deployment ended %s: %v", state, props["error"])
	}
}

// The PUT's own answer is the first thing a client reads, so it must not
// say Creating either.
func TestADeploymentsPutAnswersRunning(t *testing.T) {
	s, f := waitServer(t, "")
	block := make(chan struct{})
	defer close(block)
	f.BlockRun = block

	putResource(t, s, waitRGID(), `{"location":"eastus"}`)
	raw, _ := json.Marshal(map[string]any{"properties": map[string]any{
		"mode": "Incremental", "template": json.RawMessage(vmTemplate),
	}})
	req := httptest.NewRequest(http.MethodPut, deploymentID(waitRG, "dep-put")+"?api-version=2021-04-01",
		strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 && rec.Code != 201 {
		t.Fatalf("PUT deployment: %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	props, _ := got["properties"].(map[string]any)
	if state := toStr(props["provisioningState"]); state != "Running" {
		t.Errorf("the deployment's PUT answered provisioningState %q, want Running", state)
	}
}

// putDeploymentState stores a deployment as a previous Nimbus would have
// left it in state.json, with the given provisioningState.
func putDeploymentState(t *testing.T, store *core.Store, name, state string, extra map[string]any) string {
	t.Helper()
	id := deploymentID(waitRG, name)
	props := map[string]any{"provisioningState": state, "mode": "Incremental"}
	for k, v := range extra {
		props[k] = v
	}
	body, _ := json.Marshal(map[string]any{"id": id, "name": name, "type": typeDeployment, "properties": props})
	store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeDeployment, Name: name,
		ParentID: waitRGID(), Body: body})
	return id
}

// After a restart, a deployment that was still running is Failed, with a
// reason that says so, in the same read -- and it stays Failed. One that had
// already finished is untouched, and so is any other type's Creating.
func TestADeploymentCaughtMidRunByARestartFails(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	store.Put(&core.Resource{Cloud: "azure", ID: waitRGID(), Type: "Microsoft.Resources/resourceGroups",
		Name: waitRG, Body: []byte(`{"location":"eastus","properties":{"provisioningState":"Succeeded"}}`)})
	running := putDeploymentState(t, store, "dep-was-running", "Running", nil)
	// A store written before this fix holds the old word.
	legacy := putDeploymentState(t, store, "dep-was-creating", "Creating", nil)
	done := putDeploymentState(t, store, "dep-done", "Succeeded",
		map[string]any{"outputs": map[string]any{"x": map[string]any{"type": "String", "value": "kept"}}})
	failed := putDeploymentState(t, store, "dep-failed", "Failed",
		map[string]any{"error": map[string]any{"code": "DeploymentFailed", "message": "its own reason"}})
	// Another type's Creating, with no restart rule of its own. This was a
	// VM until 2026-12-06, when a VM a restart interrupted became Failed
	// by its own rule (restart_interrupted.go); the point here is only
	// that the DEPLOYMENT rule reaches nothing but deployments.
	otherID := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + waitRG +
		"/providers/Microsoft.Storage/storageAccounts/stwait"
	store.Put(&core.Resource{Cloud: "azure", ID: otherID, Type: "Microsoft.Storage/storageAccounts",
		Name: "stwait", ParentID: waitRGID(), Body: []byte(`{"properties":{"provisioningState":"Creating"}}`)})
	before := map[string][]byte{}
	for _, id := range []string{done, failed, otherID} {
		r, _ := store.Get(id)
		before[id] = r.Body
	}

	s := New(Config{PublicURL: "https://localhost:4701"}, store, bus)
	s.useDocker(docker.NewFakeFor(t))
	s.reattach(context.Background())

	for _, id := range []string{running, legacy} {
		state, props := stateOf(t, s, id)
		if state != "Failed" {
			t.Errorf("%s was mid-run at the restart and now reads %q, want Failed", id, state)
			continue
		}
		e, _ := props["error"].(map[string]any)
		msg := toStr(e["message"])
		for _, want := range []string{"restart", "again"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s's error does not say %q: %q", id, want, msg)
			}
		}
		if toStr(e["code"]) == "" {
			t.Errorf("%s's error carries no code: %v", id, e)
		}
	}
	for id, was := range before {
		r, _ := store.Get(id)
		if string(r.Body) != string(was) {
			t.Errorf("%s was changed by the restart:\n was %s\n now %s", id, was, r.Body)
		}
	}

	// Still Failed later: nothing is left behind to move it.
	time.Sleep(50 * time.Millisecond)
	if state, _ := stateOf(t, s, running); state != "Failed" {
		t.Errorf("the interrupted deployment later reads %q", state)
	}
}
