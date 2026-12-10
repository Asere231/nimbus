package azure

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Which subscriptions belong to a management group, and what an
// assignment at one therefore reaches.
//
// Management groups existed from Milestone 25 -- deployments run at all
// four ARM scopes, and `az account management-group create/list/show`
// work -- but nothing recorded their MEMBERSHIP, so the scope above a
// subscription governed only the group object itself.
//
// Measured 2026-12-10 with az 2.90.0 against a scratch server. The
// membership call is exactly:
//
//	az account management-group subscription add -n platform -s {sub}
//	  -> PUT /providers/Microsoft.Management/managementGroups/platform
//	        /subscriptions/{sub}?api-version=2021-04-01      -> 404
//	  remove -> DELETE, the same path
//
// and the group's read answered `properties` of displayName,
// provisioningState and tenantId -- no `children`, no `details`. As a
// principal holding Reader AT the management group:
//
//	subscriptions listed:  []
//	GET the subscription:  403
//	GET a group inside it: 403
//	GET the mg itself:     200
//
// So an assignment at a management group reached nothing below it.
// Membership is what gives the scope its meaning; without it the scope
// is a container holding nothing.
//
// Groups stay FLAT -- one level, each holding subscriptions, no nesting.
// That was the existing stated choice and it is unchanged: a nesting
// nothing consults would be a claim the emulator cannot honour, and
// membership deciding authorization does not need one.

func mgPath(name string) string {
	return "/providers/Microsoft.Management/managementGroups/" + name
}

func makeMG(t *testing.T, srv *httptest.Server, name string) {
	t.Helper()
	if code, body := do(t, srv, http.MethodPut, mgPath(name),
		map[string]any{"properties": map[string]any{"displayName": name}}); code >= 300 {
		t.Fatalf("creating the management group %s: %d %v", name, code, body)
	}
}

func addMember(t *testing.T, srv *httptest.Server, group, sub string) (int, map[string]any) {
	t.Helper()
	return do(t, srv, http.MethodPut, mgPath(group)+"/subscriptions/"+sub, nil)
}

// getExpanded is `do` for a read that carries $expand, which `do` cannot
// express: it appends ?api-version itself, so anything with a query of
// its own has to build the request.
func getExpanded(t *testing.T, srv *httptest.Server, path, expand string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet,
		srv.URL+path+"?api-version=2021-04-01&$expand="+expand, nil)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return res.StatusCode, out
}

// mgChildren reads the children of a group's $expand=children read.
func mgChildren(t *testing.T, srv *httptest.Server, group string) []string {
	t.Helper()
	code, body := getExpanded(t, srv, mgPath(group), "children")
	if code != http.StatusOK {
		t.Fatalf("reading %s: %d %v", group, code, body)
	}
	props, _ := body["properties"].(map[string]any)
	kids, _ := props["children"].([]any)
	var out []string
	for _, k := range kids {
		m, _ := k.(map[string]any)
		out = append(out, str(m["name"]))
	}
	return out
}

func TestASubscriptionJoinsAndLeavesAManagementGroup(t *testing.T) {
	srv, _ := newTestServer(t)
	makeMG(t, srv, "platform")

	if code, body := addMember(t, srv, "platform", DefaultSubscriptionID); code != http.StatusOK {
		t.Fatalf("adding the subscription = %d %v, want 200", code, body)
	}
	if got := mgChildren(t, srv, "platform"); len(got) != 1 || got[0] != DefaultSubscriptionID {
		t.Errorf("children = %v, want the subscription", got)
	}

	if code, body := do(t, srv, http.MethodDelete,
		mgPath("platform")+"/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusOK {
		t.Fatalf("removing the subscription = %d %v, want 200", code, body)
	}
	if got := mgChildren(t, srv, "platform"); len(got) != 0 {
		t.Errorf("children after the remove = %v, want none", got)
	}
}

// `children` appears only on $expand=children. A field that is always
// there is the "an empty object echoed back is not the same as absent"
// trap, and real ARM gates it on the expand.
func TestChildrenAppearOnlyWithExpand(t *testing.T) {
	srv, _ := newTestServer(t)
	makeMG(t, srv, "platform")
	addMember(t, srv, "platform", DefaultSubscriptionID)

	code, body := do(t, srv, http.MethodGet, mgPath("platform"), nil)
	if code != http.StatusOK {
		t.Fatalf("plain read: %d %v", code, body)
	}
	props, _ := body["properties"].(map[string]any)
	if _, ok := props["children"]; ok {
		t.Errorf("a plain read carries children: %v", props["children"])
	}
	if got := mgChildren(t, srv, "platform"); len(got) != 1 {
		t.Errorf("the expanded read = %v, want one child", got)
	}
}

// A subscription has ONE parent, so adding it to a second group takes it
// out of the first. Without that a subscription would be reachable from
// two groups at once, and every assignment at either would govern it.
func TestAddingASubscriptionToASecondGroupMovesIt(t *testing.T) {
	srv, _ := newTestServer(t)
	makeMG(t, srv, "platform")
	makeMG(t, srv, "sandbox")
	addMember(t, srv, "platform", DefaultSubscriptionID)
	addMember(t, srv, "sandbox", DefaultSubscriptionID)

	if got := mgChildren(t, srv, "platform"); len(got) != 0 {
		t.Errorf("the first group still holds %v", got)
	}
	if got := mgChildren(t, srv, "sandbox"); len(got) != 1 {
		t.Errorf("the second group holds %v, want the subscription", got)
	}
}

// The point of the whole thing: an assignment at a management group
// reaches its member subscriptions, and everything under them.
func TestAnAssignmentAtAManagementGroupReachesItsSubscriptions(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	makeMG(t, srv, "platform")
	if code, body := addMember(t, srv, "platform", DefaultSubscriptionID); code != http.StatusOK {
		t.Fatalf("adding the subscription: %d %v", code, body)
	}
	if code, body := do(t, srv, http.MethodPut, rgPath("team"),
		map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("creating the group: %d %v", code, body)
	}
	assign(t, srv, mgPath("platform"), roleReader, appPrincipal)

	// The subscription is visible...
	code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, "/subscriptions", nil)
	if code != http.StatusOK || !listsDefaultSubscription(body) {
		t.Errorf("the listing = %d %v, want the member subscription", code, subscriptionIDs(body))
	}
	// ...readable...
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusOK {
		t.Errorf("reading the member subscription = %d %s", code, errorCode(body))
	}
	// ...and so is a resource group inside it, which is what inheritance
	// means: the same shape as subscription to group to resource.
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, rgPath("team"), nil); code != http.StatusOK {
		t.Errorf("reading a group in the member subscription = %d %s", code, errorCode(body))
	}
	// The group object itself was always reachable; it still is.
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodGet, mgPath("platform"), nil); code != http.StatusOK {
		t.Errorf("reading the management group = %d, want 200", code)
	}
}

// A group the subscription does NOT belong to reaches nothing, or
// membership would decide nothing.
func TestAnAssignmentAtAnEmptyManagementGroupReachesNothing(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	makeMG(t, srv, "platform")
	makeMG(t, srv, "sandbox")
	addMember(t, srv, "platform", DefaultSubscriptionID)
	assign(t, srv, mgPath("sandbox"), roleReader, appPrincipal)

	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, "/subscriptions", nil); listsDefaultSubscription(body) {
		t.Errorf("a subscription of ANOTHER group is listed: %d %v", code, subscriptionIDs(body))
	}
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusForbidden {
		t.Errorf("reading a subscription of another group = %d, want 403", code)
	}
}

// Removing the membership revokes the reach, which is what makes the
// membership the thing that decides rather than a label.
func TestRemovingTheMembershipRevokesTheReach(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	makeMG(t, srv, "platform")
	addMember(t, srv, "platform", DefaultSubscriptionID)
	assign(t, srv, mgPath("platform"), roleReader, appPrincipal)
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusOK {
		t.Fatalf("before the remove = %d, want 200", code)
	}

	if code, body := do(t, srv, http.MethodDelete,
		mgPath("platform")+"/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusOK {
		t.Fatalf("removing: %d %v", code, body)
	}
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusForbidden {
		t.Errorf("after the remove = %d, want 403", code)
	}
}

// The role still decides WHAT may be done: a Reader at the group may not
// write in the subscription it reaches.
func TestAManagementGroupReaderStillCannotWrite(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	makeMG(t, srv, "platform")
	addMember(t, srv, "platform", DefaultSubscriptionID)
	assign(t, srv, mgPath("platform"), roleReader, appPrincipal)

	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodPut, rgPath("new"),
		map[string]any{"location": "eastus"}); code != http.StatusForbidden {
		t.Errorf("a Reader creating a group = %d, want 403", code)
	}
}

// The membership call must be AUTHORIZABLE, or adding its route would
// have refused everybody under --enforce-iam: an action Nimbus cannot
// name is refused rather than allowed, so a new target kind with no
// entry in armAction is a permission nobody can hold. Measured before
// this mapping existed: a DELETE answered 403 "Nimbus cannot yet work
// out which permission ... needs".
func TestTheMembershipCallIsAuthorizable(t *testing.T) {
	for _, c := range []struct {
		method, action, scope string
	}{
		{http.MethodPut, "Microsoft.Management/managementGroups/subscriptions/write",
			"/subscriptions/" + DefaultSubscriptionID},
		{http.MethodDelete, "Microsoft.Management/managementGroups/subscriptions/delete",
			"/subscriptions/" + DefaultSubscriptionID},
		{http.MethodGet, "Microsoft.Management/managementGroups/subscriptions/read",
			mgID("platform")},
	} {
		tgt, ok := parseTarget(mgPath("platform") + "/subscriptions/" + DefaultSubscriptionID)
		if !ok || tgt.Kind != "mgSubscription" {
			t.Fatalf("the path parsed as %q, want mgSubscription", tgt.Kind)
		}
		action, scope := armAction(tgt, c.method)
		if action != c.action {
			t.Errorf("%s action = %q, want %q", c.method, action, c.action)
		}
		if !eq(scope, c.scope) {
			t.Errorf("%s scope = %q, want %q", c.method, scope, c.scope)
		}
	}
}

// An Owner over the subscription can move it; a Reader cannot.
func TestOnlyAWriterCanChangeTheMembership(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	makeMG(t, srv, "platform")
	assign(t, srv, "/subscriptions/"+DefaultSubscriptionID, roleReader, appPrincipal)

	path := mgPath("platform") + "/subscriptions/" + DefaultSubscriptionID
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodPut, path, nil); code != http.StatusForbidden {
		t.Errorf("a Reader adding a subscription = %d %v, want 403", code, body)
	}
	assign(t, srv, "/subscriptions/"+DefaultSubscriptionID, roleContrib, "33333333-3333-3333-3333-333333333333")
	if code, body := asPrincipal(t, srv, "33333333-3333-3333-3333-333333333333",
		http.MethodPut, path, nil); code != http.StatusOK {
		t.Errorf("a Contributor adding a subscription = %d %v, want 200", code, body)
	}
}
