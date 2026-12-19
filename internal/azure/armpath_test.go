package azure

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// What az 2.90.0 sends for `az resource ... -n X --resource-type NS/type`:
// {parentResourcePath} in its SDK's URL template is empty, so the namespace
// is followed by two slashes. Every verb is the resource's own.
func TestAzsEmptyParentSegmentIsTheResource(t *testing.T) {
	srv, store := newTestServer(t)
	rg := sub + "/resourceGroups/rg"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	ns := rg + "/providers/Microsoft.EventGrid"
	clean, slashed := ns+"/topics/t1", ns+"//topics/t1"

	if code, b := do(t, srv, "PUT", slashed, map[string]any{"location": "eastus"}); code != 201 || str(b["id"]) != clean {
		t.Fatalf("create = %d %v, want 201 for %s", code, b, clean)
	}
	if code, b := do(t, srv, "GET", slashed, nil); code != 200 || str(b["id"]) != clean {
		t.Errorf("show = %d %v", code, b)
	}
	if code, b := do(t, srv, "PATCH", slashed, map[string]any{"tags": map[string]any{"a": "b"}}); code >= 300 {
		t.Errorf("update = %d %v", code, b)
	}
	_, b := do(t, srv, "GET", clean, nil)
	if tags, _ := b["tags"].(map[string]any); str(tags["a"]) != "b" {
		t.Errorf("the update did not reach the resource: %v", b)
	}
	if code, b := do(t, srv, "POST", slashed+"/listKeys", nil); code != 200 || str(b["key1"]) == "" {
		t.Errorf("listKeys = %d %v", code, b)
	}
	// An extension resource under it, as `az lock create --resource-name`
	// addresses one: the empty segment is inside the scope.
	lock := "/providers/Microsoft.Authorization/locks/L1"
	if code, b := do(t, srv, "PUT", slashed+lock, map[string]any{"properties": map[string]any{"level": "CanNotDelete"}}); code >= 300 || str(b["id"]) != clean+lock {
		t.Errorf("lock = %d %v, want id %s", code, b, clean+lock)
	}
	if code, _ := do(t, srv, "DELETE", slashed+lock, nil); code != 200 {
		t.Errorf("delete lock = %d, want 200", code)
	}
	if code, _ := do(t, srv, "DELETE", slashed, nil); code >= 300 {
		t.Errorf("delete = %d", code)
	}
	if store.Exists(clean) {
		t.Error("delete answered success and the resource is still there")
	}
}

// The same action at the same scope, so neither spelling is a way round a
// role, nor a way to be refused by one.
func TestTheEmptyParentSegmentIsAuthorizedAsTheResource(t *testing.T) {
	const ns = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Network"
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		a, okA := parseTarget(ns + "/virtualNetworks/v")
		b, okB := parseTarget(ns + "//virtualNetworks/v")
		actA, scopeA := armAction(a, m)
		actB, scopeB := armAction(b, m)
		if !okA || !okB || actA != actB || scopeA != scopeB {
			t.Errorf("%s: %s at %s, want %s at %s", m, actB, scopeB, actA, scopeA)
		}
	}
	// At each providers/{ns}, the one inside a scope and the last.
	ext, ok := parseTarget(ns + "//virtualNetworks/v/providers/Microsoft.Insights//diagnosticSettings/d")
	if want := ns + "/virtualNetworks/v/providers/Microsoft.Insights/diagnosticSettings/d"; !ok || ext.ID != want {
		t.Errorf("extension id %q, want %q", ext.ID, want)
	}
	srv, _ := newEnforcingTestServer(t, "")
	do(t, srv, "PUT", rgPath("rg"), map[string]any{"location": "eastus"})
	assign(t, srv, rgPath("rg"), roleReader, appPrincipal)
	top := rgPath("rg") + "/providers/Microsoft.EventGrid//topics/t"
	if code, b := asPrincipal(t, srv, appPrincipal, "PUT", top, map[string]any{"location": "eastus"}); code != 403 ||
		!strings.Contains(errorMessage(b), "Microsoft.EventGrid/topics/write") {
		t.Errorf("a Reader's write = %d %v", code, b)
	}
}

// Any other empty segment is a name or a type that was left out -- an unset
// shell variable is the usual way -- so closing it up would address
// something nobody named.
func TestAnyOtherEmptySegmentIsRefusedByName(t *testing.T) {
	srv, store := newTestServer(t)
	rg := sub + "/resourceGroups/rg"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	before := len(store.List(func(*core.Resource) bool { return true }))
	for _, p := range []string{
		"/subscriptions//resourceGroups/x",
		sub + "//resourceGroups/rg",
		sub + "/resourceGroups//providers/Microsoft.Network/virtualNetworks/v",
		rg + "//providers/Microsoft.Network/virtualNetworks/v",
		rg + "/providers//Microsoft.Network/virtualNetworks/v",
		rg + "/providers/Microsoft.Network///virtualNetworks/v",
		rg + "/providers/Microsoft.Network/virtualNetworks//v",
		rg + "/providers/Microsoft.Network/virtualNetworks//subnets/s",
		rg + "/providers/Microsoft.Network/virtualNetworks/v//subnets/s",
	} {
		for _, m := range []string{"GET", "PUT", "PATCH", "POST", "DELETE"} {
			code, b := do(t, srv, m, p, map[string]any{"location": "eastus"})
			if code != 400 || !strings.Contains(errorMessage(b), p) {
				t.Errorf("%s %s = %d %v, want 400 naming the path", m, p, code, b)
			}
		}
	}
	if after := len(store.List(func(*core.Resource) bool { return true })); after != before {
		t.Errorf("a refused path stored something: %d resources, then %d", before, after)
	}
	// The outer slashes are still trimmed.
	for _, p := range []string{"/" + rg, rg + "/", rg + "//"} {
		if code, b := do(t, srv, "GET", p, nil); code != 200 || str(b["name"]) != "rg" {
			t.Errorf("GET %s = %d %v", p, code, b)
		}
	}
}

// A write to a list answered 200 with the list and changed nothing.
func TestAWriteOnAPathThatOnlyReadsIsRefused(t *testing.T) {
	srv, store := newTestServer(t)
	rg := sub + "/resourceGroups/rg"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	topics := rg + "/providers/Microsoft.EventGrid/topics"
	do(t, srv, "PUT", topics+"/t", map[string]any{"location": "eastus"})
	for path, postToo := range map[string]bool{
		topics:              false,
		topics + "/t/child": false,
		sub + "/providers/Microsoft.EventGrid/topics": false,
		rg + "/someAction":                     false,
		"/subscriptions":                       true,
		sub:                                    true,
		sub + "/resourceGroups":                true,
		sub + "/resources":                     true,
		rg + "/resources":                      true,
		sub + "/locations":                     true,
		sub + "/providers":                     true,
		sub + "/providers/Microsoft.EventGrid": true,
		"/providers/Microsoft.Management/managementGroups": true,
	} {
		methods := []string{"PUT", "PATCH", "DELETE"}
		if postToo {
			methods = append(methods, "POST")
		}
		for _, m := range methods {
			code, b := do(t, srv, m, path, map[string]any{})
			if msg := errorMessage(b); code != http.StatusMethodNotAllowed || !strings.Contains(msg, m) || !strings.Contains(msg, path) {
				t.Errorf("%s %s = %d %v, want 405 naming both", m, path, code, b)
			}
		}
		for _, m := range []string{"GET", "HEAD"} {
			if code, _ := do(t, srv, m, path, nil); code != 200 {
				t.Errorf("%s %s = %d", m, path, code)
			}
		}
	}
	if !store.Exists(topics + "/t") {
		t.Error("a refused delete of the collection took a resource with it")
	}
	// POST still acts: on a resource, on a provider, on a group.
	for _, p := range []string{topics + "/t/listKeys", sub + "/providers/Microsoft.EventGrid/register", rg + "/exportTemplate"} {
		if code, b := do(t, srv, "POST", p, map[string]any{}); code != 200 {
			t.Errorf("POST %s = %d %v", p, code, b)
		}
	}
}
