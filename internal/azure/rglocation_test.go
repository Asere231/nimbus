package azure

import (
	"net/http"
	"strings"
	"testing"
)

// A resource group's location is fixed once it exists.
//
// Real ARM refuses the write. Nimbus used to ACCEPT it -- `docs/ROADMAP.md`
// said it "silently keeps the old one", which was wrong in the other
// direction: the group really moved. Measured against a live server before
// this test was written, so the entry described behaviour that did not
// exist either way.
//
// Refusing costs Terraform nothing, which is why it is safe to do.
// `azurerm_resource_group.location` is ForceNew -- measured with azurerm
// 4.x, which plans `must be replaced` / `# forces replacement` rather than
// an update -- so the provider never sends a location-changing PUT at all.
// The paths that can reach it are `az group create` on an existing group
// and an ARM template redeploy, both of which real Azure refuses.

const fixedLocRG = sub + "/resourceGroups/rg-fixed-location"

func TestAResourceGroupsLocationCannotChange(t *testing.T) {
	srv, _ := newTestServer(t)

	code, body := do(t, srv, http.MethodPut, fixedLocRG, map[string]any{"location": "westeurope"})
	if code != 200 && code != 201 {
		t.Fatalf("create: %d %v", code, body)
	}
	if body["location"] != "westeurope" {
		t.Fatalf("created at %v", body["location"])
	}

	// The refusal.
	code, body = do(t, srv, http.MethodPut, fixedLocRG, map[string]any{"location": "northeurope"})
	if code == 200 || code == 201 {
		t.Fatalf("the group was moved to %v; real ARM refuses this", body["location"])
	}
	if code != 409 {
		t.Errorf("status %d, want 409 -- the request conflicts with what exists", code)
	}
	// The message has to name BOTH locations: which one was asked for and
	// which one the group is in. Naming only one leaves the reader
	// guessing which end to change.
	msg := errMessage(body)
	for _, want := range []string{"northeurope", "westeurope"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal does not name %q: %q", want, msg)
		}
	}

	// And the group is untouched -- a refused write must not half-apply.
	code, body = do(t, srv, http.MethodGet, fixedLocRG, nil)
	if code != 200 {
		t.Fatalf("get: %d", code)
	}
	if body["location"] != "westeurope" {
		t.Errorf("after the refusal the group is at %v, want westeurope", body["location"])
	}
}

// The ordinary idempotent re-deploy must still work, in every spelling a
// client uses. ARM accepts a display name ("West Europe") for a location
// and normalises it, so a re-deploy sending that form is NOT a change --
// comparing raw strings would refuse an apply that asks for nothing.
func TestAResourceGroupReDeploysAtTheSameLocation(t *testing.T) {
	srv, _ := newTestServer(t)
	if code, body := do(t, srv, http.MethodPut, fixedLocRG,
		map[string]any{"location": "westeurope"}); code != 200 && code != 201 {
		t.Fatalf("create: %d %v", code, body)
	}

	for _, same := range []string{"westeurope", "West Europe", "WestEurope"} {
		code, body := do(t, srv, http.MethodPut, fixedLocRG, map[string]any{"location": same})
		if code != 200 && code != 201 {
			t.Errorf("re-deploying with %q was refused: %d %v", same, code, body)
		}
	}
	// A write that names no location at all is not a move either: a PATCH
	// of tags alone is an ordinary thing to send.
	if code, body := do(t, srv, http.MethodPut, fixedLocRG,
		map[string]any{"tags": map[string]any{"env": "dev"}}); code != 200 && code != 201 {
		t.Errorf("a write with no location was refused: %d %v", code, body)
	}
	if code, body := do(t, srv, http.MethodGet, fixedLocRG, nil); code != 200 ||
		body["location"] != "westeurope" {
		t.Errorf("the location did not survive those writes: %d %v", code, body["location"])
	}
}

// errMessage digs the message out of ARM's error envelope.
func errMessage(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	if e == nil {
		return ""
	}
	msg, _ := e["message"].(string)
	return msg
}
