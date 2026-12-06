package azure

import (
	"net/http"
	"strings"
	"testing"
)

// `GET /subscriptions` answers with the subscriptions the caller can see,
// rather than being refused at scope `/`.
//
// Measured 2026-12-05 with az 2.90.0 against a scratch server started with
// --enforce-iam: a service principal holding Reader at
// /subscriptions/00000000-0000-0000-0000-000000000000 and nothing at `/`
// ran `az login --service-principal ...` and got
//
//	ERROR: (AuthorizationFailed) ... does not have authorization to perform
//	action 'Microsoft.Resources/subscriptions/read' over scope '/' ...
//
// exit 1 -- with `--allow-no-subscriptions` too, because a 403 is an error
// and not an empty list. The same principal logged in (exit 0) with
// --enforce-iam off. The AKS in-cluster proof got past it by granting
// Reader at `/`, which grants every subscription; that grant should not be
// needed to log in.
//
// A subscription is visible to a caller who holds an assignment AT it,
// ABOVE it (`/`) or BELOW it (a resource group, a resource): a role on one
// cluster is still a reason to work in that subscription. Which role it is
// does not matter -- visibility is not a read of the subscription itself,
// which stays governed by its own action.

func subscriptionIDs(body map[string]any) []string {
	var ids []string
	list, _ := body["value"].([]any)
	for _, v := range list {
		m, _ := v.(map[string]any)
		ids = append(ids, str(m["subscriptionId"]))
	}
	return ids
}

func listsDefaultSubscription(body map[string]any) bool {
	for _, id := range subscriptionIDs(body) {
		if eq(id, DefaultSubscriptionID) {
			return true
		}
	}
	return false
}

func TestReaderAtTheSubscriptionListsIt(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	assign(t, srv, "/subscriptions/"+DefaultSubscriptionID, roleReader, appPrincipal)

	code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, "/subscriptions", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /subscriptions as a subscription Reader = %d %v, want 200", code, body)
	}
	if !listsDefaultSubscription(body) {
		t.Errorf("the subscription the caller is Reader of is not listed: %v", subscriptionIDs(body))
	}
}

func TestARoleBelowTheSubscriptionMakesItVisible(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	if code, body := do(t, srv, http.MethodPut, rgPath("team"), map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("creating the group: %d %v", code, body)
	}
	assign(t, srv, rgPath("team"), roleReader, appPrincipal)

	code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, "/subscriptions", nil)
	if code != http.StatusOK || !listsDefaultSubscription(body) {
		t.Errorf("a Reader of one resource group: %d %v, want the subscription listed", code, subscriptionIDs(body))
	}
}

// No role anywhere is an EMPTY list, not a refusal: az then reports that
// the account has no subscriptions, and `--allow-no-subscriptions` logs
// in at tenant level -- where a 403 failed both.
func TestNoRoleAnywhereListsNoSubscription(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	// Somebody ELSE's assignment must not make it visible.
	assign(t, srv, "/subscriptions/"+DefaultSubscriptionID, roleReader, "22222222-2222-2222-2222-222222222222")

	code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, "/subscriptions", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /subscriptions with no role = %d %v, want 200 and an empty list", code, body)
	}
	if ids := subscriptionIDs(body); len(ids) != 0 {
		t.Errorf("a caller with no role sees %v, want nothing", ids)
	}
}

// An assignment in ANOTHER subscription does not make this one visible:
// the scopes have to be related, not merely both present.
func TestAnAssignmentInAnotherSubscriptionDoesNotShowThisOne(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	other := "/subscriptions/99999999-9999-9999-9999-999999999999"
	assign(t, srv, other, roleReader, appPrincipal)

	_, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, "/subscriptions", nil)
	if listsDefaultSubscription(body) {
		t.Errorf("an assignment in %s made %s visible", other, DefaultSubscriptionID)
	}
}

// What did not change: the unrestricted identity, and a server that is
// not enforcing, see every subscription; reading ONE subscription is still
// decided by its own action.
func TestTheSubscriptionListIsUnchangedForTheUnrestrictedAndWithoutEnforcement(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	if code, body := asPrincipal(t, srv, "", http.MethodGet, "/subscriptions", nil); code != 200 || !listsDefaultSubscription(body) {
		t.Errorf("the unrestricted identity: %d %v", code, subscriptionIDs(body))
	}
	off, _ := newTestServer(t)
	if code, body := asPrincipal(t, off, appPrincipal, http.MethodGet, "/subscriptions", nil); code != 200 || !listsDefaultSubscription(body) {
		t.Errorf("without enforcement: %d %v", code, subscriptionIDs(body))
	}
	code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, "/subscriptions/"+DefaultSubscriptionID, nil)
	if code != http.StatusForbidden || !strings.Contains(errorMessage(body), "Microsoft.Resources/subscriptions/read") {
		t.Errorf("reading the subscription with no role = %d %v, want the usual refusal", code, body)
	}
}
