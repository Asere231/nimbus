package azure

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A deployment waits for EVERY long-running resource it creates, not just
// for nested deployments.
//
// Measured before this existed, with `az deployment group create` and a
// template holding a VNet, a NIC and a VM: az exited 0 with the deployment
// Succeeded, while the template's own output -- the VM's provisioningState,
// read through reference() -- said "Creating". Polled directly, the
// deployment was Succeeded at 0.07 s and the VM at 0.24 s. A client that
// trusts the deployment's "done" was being told something false.
//
// The rule: any resource whose type has a Hook.Provision answers its PUT
// with "Creating" and finishes in the background, so the deployment waits
// for it to reach a terminal state before moving on. Everything else is
// synchronous and is not waited for.

// vmTemplate deploys a VNet, then a VM after it, then a public IP after the
// VM. Its output reads the VM's provisioningState through reference(), which
// is what tells a waiting deployment from one that moved on: it is
// evaluated once every resource has been created.
const vmTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "resources": [
    {"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-09-01", "name": "vnet-w",
     "location": "eastus",
     "properties": {"addressSpace": {"addressPrefixes": ["10.9.0.0/16"]}}},
    {"type": "Microsoft.Compute/virtualMachines", "apiVersion": "2023-09-01", "name": "vm-w",
     "location": "eastus",
     "dependsOn": ["[resourceId('Microsoft.Network/virtualNetworks', 'vnet-w')]"],
     "properties": {
       "hardwareProfile": {"vmSize": "Standard_B1s"},
       "osProfile": {"computerName": "vm-w", "adminUsername": "nimbus"},
       "storageProfile": {"imageReference": {"publisher": "Canonical",
         "offer": "ubuntu-24_04-lts", "sku": "server", "version": "latest"}}
     }},
    {"type": "Microsoft.Network/publicIPAddresses", "apiVersion": "2023-09-01", "name": "pip-after",
     "location": "eastus",
     "dependsOn": ["[resourceId('Microsoft.Compute/virtualMachines', 'vm-w')]"],
     "properties": {}}
  ],
  "outputs": {
    "vmState": {"type": "string",
      "value": "[reference(resourceId('Microsoft.Compute/virtualMachines', 'vm-w')).provisioningState]"}
  }
}`

const vnetOnlyTemplate = `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "resources": [
    {"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-09-01", "name": "vnet-fast",
     "location": "eastus",
     "properties": {"addressSpace": {"addressPrefixes": ["10.8.0.0/16"]}}}
  ]
}`

// waitServer is a Server whose Docker is a Fake that can start the VM image.
// dataDir is empty for memory-only.
func waitServer(t *testing.T, dataDir string) (*Server, *docker.Fake) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: "https://localhost:4701", DataDir: dataDir}, store, bus)
	f := docker.NewFakeFor(t)
	f.Images["ubuntu:24.04"] = true
	f.Images[DefaultVMImage] = true
	f.ExecAny = true
	s.useDocker(f)
	return s, f
}

const waitRG = "rg-wait"

func waitRGID() string {
	return "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + waitRG
}

// startDeployment PUTs a deployment and returns as soon as it is answered,
// without waiting for it: that is the client's side of the wire.
func startDeployment(t *testing.T, s *Server, name, template string) string {
	t.Helper()
	putResource(t, s, waitRGID(), `{"location":"eastus"}`)
	raw, _ := json.Marshal(map[string]any{"properties": map[string]any{
		"mode": "Incremental", "template": json.RawMessage(template),
	}})
	id := deploymentID(waitRG, name)
	req := httptest.NewRequest(http.MethodPut, id+"?api-version=2021-04-01", strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 && rec.Code != 201 {
		t.Fatalf("PUT deployment: %d %s", rec.Code, rec.Body.String())
	}
	return id
}

func stateOf(t *testing.T, s *Server, id string) (string, map[string]any) {
	t.Helper()
	got, _ := getResource(t, s, id)
	props, _ := got["properties"].(map[string]any)
	state, _ := props["provisioningState"].(string)
	return state, props
}

// awaitTerminal waits until the resource's provisioningState is Succeeded,
// Failed or Canceled, and returns it.
func awaitTerminal(t *testing.T, s *Server, id string) (string, map[string]any) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		state, props := stateOf(t, s, id)
		switch state {
		case "Succeeded", "Failed", "Canceled":
			return state, props
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not finish: provisioningState %q", id, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func vmWID() string {
	return waitRGID() + "/providers/Microsoft.Compute/virtualMachines/vm-w"
}

// The VM's container is held un-started, so "the VM is still provisioning"
// is a state the test PUT the system in rather than one it hoped to catch.
// While it is held, the deployment must not be Succeeded; once it is
// released, the deployment finishes and its output reads the VM as
// Succeeded, because the output was evaluated after the VM was done.
func TestADeploymentWaitsForASlowResource(t *testing.T) {
	s, f := waitServer(t, "")
	block := make(chan struct{})
	f.BlockRun = block

	id := startDeployment(t, s, "dep-slow", vmTemplate)

	// Wait for the VM to exist and be Creating: the deployment has reached
	// it and the container cannot start.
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
	// The resource after the VM must not have been created, and the
	// deployment must still be running, for as long as the VM is held.
	// Checked over a window, because the false "done" this guards against
	// lands within a millisecond of the VM's PUT being answered.
	pipID := waitRGID() + "/providers/Microsoft.Network/publicIPAddresses/pip-after"
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); {
		if state, _ := stateOf(t, s, id); state == "Succeeded" || state == "Failed" {
			t.Fatalf("the deployment reported %s while its VM was still Creating", state)
		}
		if s.store.Exists(pipID) {
			t.Fatal("a resource that depends on the VM was created while the VM was still Creating")
		}
		time.Sleep(10 * time.Millisecond)
	}

	close(block)
	state, props := awaitTerminal(t, s, id)
	if state != "Succeeded" {
		t.Fatalf("the deployment ended %s: %v", state, props["error"])
	}
	outputs, _ := props["outputs"].(map[string]any)
	vmState, _ := outputs["vmState"].(map[string]any)
	if got := toStr(vmState["value"]); got != "Succeeded" {
		t.Errorf("the template's own output read the VM as %q when the deployment finished; "+
			"the deployment moved on before the VM was done", got)
	}
	if !s.store.Exists(pipID) {
		t.Error("the resource after the VM was never created")
	}
}

// A template with nothing long-running behaves as before: nothing to wait
// for, so it finishes even while every container start is held. If the
// deployment waited on something it should not, it would never finish here.
func TestADeploymentWithOnlyFastResourcesDoesNotWait(t *testing.T) {
	s, f := waitServer(t, "")
	block := make(chan struct{})
	defer close(block)
	f.BlockRun = block

	id := startDeployment(t, s, "dep-fast", vnetOnlyTemplate)
	if state, props := awaitTerminal(t, s, id); state != "Succeeded" {
		t.Fatalf("a VNet-only deployment ended %s: %v", state, props["error"])
	}
	if !s.store.Exists(waitRGID() + "/providers/Microsoft.Network/virtualNetworks/vnet-fast") {
		t.Error("the VNet was not created")
	}
}

// A long-running resource that fails fails the deployment, with the
// resource's own reason. What was created before it stays, the failed
// resource stays Failed, and what comes after it is never attempted.
func TestADeploymentFailsWhenAWaitedForResourceFails(t *testing.T) {
	s, f := waitServer(t, "")
	f.FailRun = errors.New("the image could not be started (injected)")

	id := startDeployment(t, s, "dep-fail", vmTemplate)
	state, props := awaitTerminal(t, s, id)
	if state != "Failed" {
		t.Fatalf("the deployment ended %s although its VM failed", state)
	}
	e, _ := props["error"].(map[string]any)
	msg := toStr(e["message"])
	for _, want := range []string{"virtualMachines", "vm-w", "injected"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the deployment's error does not name %q: %q", want, msg)
		}
	}

	if vmState, _ := stateOf(t, s, vmWID()); vmState != "Failed" {
		t.Errorf("the VM is %q, want Failed", vmState)
	}
	if !s.store.Exists(waitRGID() + "/providers/Microsoft.Network/virtualNetworks/vnet-w") {
		t.Error("the VNet created before the VM was removed; Incremental mode leaves it")
	}
	if s.store.Exists(waitRGID() + "/providers/Microsoft.Network/publicIPAddresses/pip-after") {
		t.Error("the resource after the failed VM was created anyway")
	}
}

// With --persist, a deployment that finished waiting is still Succeeded
// after a restart, and so is the VM it waited for. A deployment caught
// mid-run by a restart is marked Failed instead; that is
// TestADeploymentCaughtMidRunByARestartFails.
func TestAWaitedDeploymentSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	s, _ := waitServer(t, dir)
	id := startDeployment(t, s, "dep-persist", vmTemplate)
	if state, props := awaitTerminal(t, s, id); state != "Succeeded" {
		t.Fatalf("the deployment ended %s: %v", state, props["error"])
	}

	// The store writes state.json after it makes a change visible, so the
	// reload is retried until the file has caught up rather than assumed.
	deadline := time.Now().Add(10 * time.Second)
	for {
		again, _ := waitServer(t, dir)
		depState, props := stateOf(t, again, id)
		vmState, _ := stateOf(t, again, vmWID())
		if depState == "Succeeded" && vmState == "Succeeded" {
			outputs, _ := props["outputs"].(map[string]any)
			vm, _ := outputs["vmState"].(map[string]any)
			if got := toStr(vm["value"]); got != "Succeeded" {
				t.Errorf("after a restart the deployment's output reads the VM as %q", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after a restart the deployment is %q and the VM %q", depState, vmState)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
