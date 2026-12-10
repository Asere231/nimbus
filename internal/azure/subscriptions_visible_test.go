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

// Reading ONE subscription follows the same rule as listing them.
//
// The exemption above names the LISTING only -- `t.Kind` is
// "subscriptions" for `GET /subscriptions` and "subscription" for
// `GET /subscriptions/{id}` -- so the single read stayed judged by
// Microsoft.Resources/subscriptions/read at the subscription's own scope,
// and a principal whose only assignment is BELOW it was refused the very
// subscription the listing had just shown it.
//
// Measured 2026-12-10 with az 2.90.0, authenticated, against a scratch
// server started with --enforce-iam --principal, for a service principal
// holding Reader at one resource group:
//
//	az rest GET /subscriptions              -> lists 00000000-...
//	az rest GET /subscriptions/00000000-... -> ERROR: Forbidden
//	  (AuthorizationFailed) ... 'Microsoft.Resources/subscriptions/read'
//	  over scope '/subscriptions/00000000-...'
//	GET the resource group itself           -> 200 (the control)
//
// What settles it is that the LISTING already returns the whole
// subscription object -- id, displayName, state, tenantId,
// subscriptionPolicies and authorizationSource, measured in that same
// run. Every byte the single read would give. So refusing the read
// protects nothing; it only makes two calls disagree about one
// subscription. One function decides both now.
//
// A caller with no assignment anywhere is still refused, which is the
// case the rule has to keep: an empty listing and a refused read agree.

func TestARoleBelowTheSubscriptionAlsoReadsIt(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	if code, body := do(t, srv, http.MethodPut, rgPath("team"),
		map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("creating the group: %d %v", code, body)
	}
	assign(t, srv, rgPath("team"), roleReader, appPrincipal)

	// The listing shows it...
	code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, "/subscriptions", nil)
	if code != http.StatusOK || !listsDefaultSubscription(body) {
		t.Fatalf("the listing = %d %v, want the subscription in it", code, subscriptionIDs(body))
	}
	// ...so the read of that same subscription must not be refused.
	code, body = asPrincipal(t, srv, appPrincipal, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID, nil)
	if code != http.StatusOK {
		t.Errorf("reading the subscription the listing just showed = %d %s: %s",
			code, errorCode(body), errorMessage(body))
	}
	if !eq(str(body["subscriptionId"]), DefaultSubscriptionID) {
		t.Errorf("the body is %v, want the subscription", body)
	}
}

func TestReaderAtTheSubscriptionReadsIt(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	assign(t, srv, "/subscriptions/"+DefaultSubscriptionID, roleReader, appPrincipal)
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusOK {
		t.Errorf("a subscription Reader reading it = %d %s", code, errorCode(body))
	}
}

// The case the rule must keep refusing, or it would be no rule at all.
func TestNoRoleAnywhereCannotReadTheSubscription(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	if code, body := do(t, srv, http.MethodPut, rgPath("elsewhere"),
		map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("creating the group: %d %v", code, body)
	}
	// The assignment belongs to SOMEBODY ELSE, so the caller under test
	// holds nothing anywhere.
	assign(t, srv, rgPath("elsewhere"), roleReader, "99999999-9999-9999-9999-999999999999")

	code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, "/subscriptions", nil)
	if code != http.StatusOK || listsDefaultSubscription(body) {
		t.Fatalf("the listing = %d %v, want it empty", code, subscriptionIDs(body))
	}
	code, body = asPrincipal(t, srv, appPrincipal, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID, nil)
	if code != http.StatusForbidden {
		t.Errorf("a caller with no assignment reading the subscription = %d, want 403", code)
	}
	if got := errorCode(body); got != "AuthorizationFailed" {
		t.Errorf("error code = %q, want AuthorizationFailed", got)
	}
}

// An assignment in ANOTHER subscription reads neither.
func TestAnAssignmentInAnotherSubscriptionCannotReadThisOne(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	assign(t, srv, "/subscriptions/55555555-5555-5555-5555-555555555555", roleReader, appPrincipal)
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusForbidden {
		t.Errorf("reading a subscription the caller holds nothing in = %d, want 403", code)
	}
}

// Writing is NOT what visibility decides. Nothing in Nimbus writes a
// subscription, so this is about the rule staying a read rule.
func TestVisibilityDoesNotGrantWritingASubscription(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	if code, body := do(t, srv, http.MethodPut, rgPath("team"),
		map[string]any{"location": "eastus"}); code >= 300 {
		t.Fatalf("creating the group: %d %v", code, body)
	}
	assign(t, srv, rgPath("team"), roleReader, appPrincipal)
	code, _ := asPrincipal(t, srv, appPrincipal, http.MethodDelete,
		"/subscriptions/"+DefaultSubscriptionID, nil)
	if code != http.StatusForbidden {
		t.Errorf("deleting the subscription = %d, want 403", code)
	}
}

func TestTheUnrestrictedCallerStillReadsTheSubscription(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	if code, _ := do(t, srv, http.MethodGet, "/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusOK {
		t.Errorf("the unrestricted caller reading the subscription = %d, want 200", code)
	}
	plain, _ := newTestServer(t)
	if code, _ := asPrincipal(t, plain, appPrincipal, http.MethodGet,
		"/subscriptions/"+DefaultSubscriptionID, nil); code != http.StatusOK {
		t.Errorf("with enforcement off = %d, want 200", code)
	}
}
