package azure

import (
	"encoding/json"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

func putLock(t *testing.T, srv *httptest.Server, scope, name, level string) string {
	t.Helper()
	id := scope + "/providers/Microsoft.Authorization/locks/" + name
	if code, b := do(t, srv, "PUT", id, map[string]any{"properties": map[string]any{"level": level}}); code != 201 {
		t.Fatalf("lock %s = %d %v", id, code, b)
	}
	return id
}

// lockWorld is a group with a network, a subnet and a storage account, and
// a second group whose name begins with the first one's.
func lockWorld(t *testing.T) (srv *httptest.Server, rg, vnet, acct string) {
	t.Helper()
	srv, _ = newTestServer(t)
	rg = sub + "/resourceGroups/rg"
	vnet = rg + "/providers/Microsoft.Network/virtualNetworks/v"
	acct = rg + "/providers/Microsoft.Storage/storageAccounts/stlock"
	loc := map[string]any{"location": "eastus"}
	for _, p := range []struct {
		id   string
		body any
	}{{rg, loc}, {rg + "-two", loc}, {vnet, netBody}, {acct, loc},
		{vnet + "/subnets/s", map[string]any{"properties": map[string]any{"addressPrefix": "10.0.1.0/24"}}}} {
		if code, b := do(t, srv, "PUT", p.id, p.body); code >= 300 {
			t.Fatalf("setup %s = %d %v", p.id, code, b)
		}
	}
	return srv, rg, vnet, acct
}

var netBody = map[string]any{"location": "eastus",
	"properties": map[string]any{"addressSpace": map[string]any{"addressPrefixes": []any{"10.0.0.0/16"}}}}

func TestLocksDecide(t *testing.T) {
	ra := "/providers/Microsoft.Insights/diagnosticSettings/d"
	for _, c := range []struct {
		name, level  string
		at           func(rg, vnet, acct string) string
		method       string
		on           func(rg, vnet, acct string) string
		wantsRefusal bool
	}{
		{"delete", "CanNotDelete", pickV, "DELETE", pickV, true},
		{"update under CanNotDelete", "CanNotDelete", pickV, "PUT", pickV, false},
		{"action under CanNotDelete", "CanNotDelete", pickA, "POST", suffix(pickA, "/listKeys"), false},
		{"child", "CanNotDelete", pickV, "DELETE", suffix(pickV, "/subnets/s"), true},
		{"extension resource", "CanNotDelete", pickV, "DELETE", suffix(pickV, ra), true},
		{"from the group", "CanNotDelete", pickG, "DELETE", pickV, true},
		{"from the subscription", "CanNotDelete", pickS, "DELETE", pickV, true},
		{"whole group, one locked inside", "CanNotDelete", suffix(pickV, "/subnets/s"), "DELETE", pickG, true},
		{"parent, child locked", "CanNotDelete", suffix(pickV, "/subnets/s"), "DELETE", pickV, true},
		{"neighbour", "CanNotDelete", pickV, "DELETE", pickA, false},
		{"group named alike", "ReadOnly", pickG, "PUT", suffix(pickG, "-two"), false},
		{"read under ReadOnly", "ReadOnly", pickG, "GET", pickV, false},
		{"update under ReadOnly", "ReadOnly", pickG, "PUT", pickV, true},
		{"patch under ReadOnly", "ReadOnly", pickG, "PATCH", pickV, true},
		{"create under ReadOnly", "ReadOnly", pickG, "PUT", suffix(pickV, "/subnets/new"), true},
		{"delete under ReadOnly", "ReadOnly", pickG, "DELETE", pickV, true},
		{"listKeys under ReadOnly", "ReadOnly", pickA, "POST", suffix(pickA, "/listKeys"), true},
		{"parent written, child ReadOnly", "ReadOnly", suffix(pickV, "/subnets/s"), "PUT", pickG, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, rg, vnet, acct := lockWorld(t)
			at := c.at(rg, vnet, acct)
			putLock(t, srv, at, "L1", c.level)
			on := c.on(rg, vnet, acct)
			var body any
			if c.method == "PUT" || c.method == "PATCH" {
				body = netBody
				if strings.Contains(on, "/subnets/") {
					body = map[string]any{"properties": map[string]any{"addressPrefix": "10.0.2.0/24"}}
				}
			}
			code, b := do(t, srv, c.method, on, body)
			if !c.wantsRefusal {
				if code >= 300 {
					t.Fatalf("= %d %v, want it allowed", code, b)
				}
				return
			}
			if code != 409 || errCode(b) != "ScopeLocked" {
				t.Fatalf("= %d %v, want 409 ScopeLocked", code, b)
			}
			e, _ := b["error"].(map[string]any)
			if msg := str(e["message"]); !strings.Contains(msg, "'"+at+"'") || !strings.Contains(msg, "L1") {
				t.Errorf("the refusal does not name the lock and its scope: %s", msg)
			}
			if c.method == "DELETE" { // nothing half deleted
				for _, id := range []string{rg, vnet, acct, vnet + "/subnets/s"} {
					if code, _ := do(t, srv, "GET", id, nil); code != 200 {
						t.Errorf("%s is gone after a refused delete", id)
					}
				}
			}
		})
	}
}

func pickS(_, _, _ string) string  { return sub }
func pickG(rg, _, _ string) string { return rg }
func pickV(_, v, _ string) string  { return v }
func pickA(_, _, a string) string  { return a }
func suffix(f func(_, _, _ string) string, s string) func(_, _, _ string) string {
	return func(a, b, c string) string { return f(a, b, c) + s }
}

func TestALockCanAlwaysBeTakenOff(t *testing.T) {
	srv, rg, vnet, _ := lockWorld(t)
	onGroup := putLock(t, srv, rg, "G", "ReadOnly")
	onNet := putLock(t, srv, vnet, "N", "CanNotDelete") // under a ReadOnly group
	for _, id := range []string{onNet, onGroup} {
		if code, _ := do(t, srv, "DELETE", id, nil); code != 200 {
			t.Errorf("delete %s = %d, want 200: az and azurerm refuse a 202", id, code)
		}
	}
	if code, _ := do(t, srv, "DELETE", onNet, nil); code != 204 {
		t.Errorf("delete of an absent lock = %d, want 204", code)
	}
	if code, b := do(t, srv, "DELETE", vnet, nil); code >= 300 {
		t.Errorf("delete after the lock went = %d %v", code, b)
	}
}

// The strictest lock wins, in either order of names.
func TestTheStrictestLockWins(t *testing.T) {
	for _, names := range [][2]string{{"a", "b"}, {"b", "a"}} {
		srv, rg, vnet, _ := lockWorld(t)
		putLock(t, srv, vnet, names[0], "CanNotDelete")
		putLock(t, srv, rg, names[1], "ReadOnly")
		if code, _ := do(t, srv, "PUT", vnet, netBody); code != 409 {
			t.Errorf("%v: update = %d, want 409", names, code)
		}
	}
}

func TestListingLocksIncludesLowerScopes(t *testing.T) {
	srv, rg, vnet, _ := lockWorld(t)
	putLock(t, srv, sub, "S", "CanNotDelete")
	putLock(t, srv, rg, "G", "CanNotDelete")
	putLock(t, srv, vnet, "N", "CanNotDelete")
	putLock(t, srv, rg+"-two", "T", "CanNotDelete")
	for scope, want := range map[string]string{sub: "G N S T", rg: "G N", vnet: "N", rg + "?$filter=atScope()": "G"} {
		path, q, _ := strings.Cut(scope, "?")
		resp, err := srv.Client().Get(srv.URL + path + "/providers/Microsoft.Authorization/locks?api-version=2016-09-01&" + q)
		if err != nil {
			t.Fatal(err)
		}
		var out struct{ Value []struct{ Name string } }
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		var names []string
		for _, l := range out.Value {
			names = append(names, l.Name)
		}
		sort.Strings(names)
		if got := strings.Join(names, " "); got != want {
			t.Errorf("locks at %s = %q, want %q", scope, got, want)
		}
	}
}

func TestALockThatWouldLockNothingIsRefused(t *testing.T) {
	srv, rg, _, _ := lockWorld(t)
	mg := "/providers/Microsoft.Management/managementGroups/mg"
	do(t, srv, "PUT", mg, map[string]any{})
	l := "/providers/Microsoft.Authorization/locks/x"
	for _, c := range []struct {
		path string
		body map[string]any
	}{
		{rg + l, map[string]any{"properties": map[string]any{"level": "NotSpecified"}}},
		{rg + l, map[string]any{}},
		{mg + l, map[string]any{"properties": map[string]any{"level": "ReadOnly"}}},
	} {
		if code, b := do(t, srv, "PUT", c.path, c.body); code != 400 {
			t.Errorf("%s %v = %d %v, want 400", c.path, c.body, code, b)
		}
	}
}

// Nothing in a template is created when one of its resources is locked.
func TestATemplateCannotWriteALockedResource(t *testing.T) {
	s, name := newTestServerWithGroup(t)
	rg := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + name
	srv := httptest.NewServer(s)
	defer srv.Close()
	vnet := func(n string) string { return rg + "/providers/Microsoft.Network/virtualNetworks/" + n }
	do(t, srv, "PUT", vnet("locked"), netBody)
	putLock(t, srv, vnet("locked"), "L", "ReadOnly")
	res := func(n string) map[string]any {
		return map[string]any{"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-09-01", "name": n,
			"location": "eastus", "properties": netBody["properties"]}
	}
	body := map[string]any{"properties": map[string]any{"mode": "Incremental", "template": map[string]any{
		"$schema":        "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
		"contentVersion": "1.0.0.0", "resources": []any{res("fresh"), res("locked")}}}}
	code, b := do(t, srv, "PUT", rg+"/providers/Microsoft.Resources/deployments/d", body)
	if code != 409 || errCode(b) != "ScopeLocked" {
		t.Fatalf("deployment = %d %v, want 409 ScopeLocked", code, b)
	}
	if code, _ := do(t, srv, "GET", vnet("fresh"), nil); code != 404 {
		t.Errorf("a refused template created a resource: %d", code)
	}
}

// Data plane requests pass: a blob container made there, under a ReadOnly
// lock, is Microsoft's own example.
func TestALockDoesNotReachTheDataPlane(t *testing.T) {
	srv, az, acct := storageAccessServer(t, "")
	putLock(t, srv, acct, "L", "ReadOnly")
	if res := signedBlobRequest(t, srv, az, "PUT", "/c1?restype=container", nil); res.StatusCode != 201 {
		t.Errorf("container on the data plane = %d, want 201", res.StatusCode)
	}
	if code, _ := do(t, srv, "PUT", acct+"/blobServices/default/containers/c2", map[string]any{}); code != 409 {
		t.Errorf("container through ARM = %d, want 409", code)
	}
}
