package azure

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The Microsoft Graph reads `az keyvault create --enable-rbac-authorization
// false` needs, measured from what az 2.90.0 sends (2026-12-22).
//
// The failure it used to produce was NOT "Nimbus serves no Graph", which is
// what the previous handoff recorded: it was Nimbus's OWN audience gate.
// az asks for a token whose scope is the metadata document's
// microsoftGraphResourceId plus "/.default" -- and that value ends in a
// slash, so the scope carries a double one
// (https://localhost:4701/graph//.default) and the audience is
// https://localhost:4701/graph/. checkARMAudience refused it with 401
// InvalidAuthenticationTokenAudience before any path was looked at, so
// serving /graph without widening the gate would have changed nothing.

func graphGet(t *testing.T, srv *httptest.Server, path, aud string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	claims := map[string]any{"oid": DefaultObjectID, "tid": DefaultTenantID}
	if aud != "" {
		claims["aud"] = aud
	}
	req.Header.Set("Authorization", "Bearer "+fakeJWT(claims))
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var doc map[string]any
	_ = json.NewDecoder(res.Body).Decode(&doc)
	return res.StatusCode, doc
}

// The filter az sends, verbatim from the measured request line (the value is
// percent-encoded by _filter_to_query with safe=”, which net/http decodes).
func spnFilter(spn string) string {
	return "?$filter=" + strings.NewReplacer(
		"/", "%2F", "(", "%28", ")", "%29", ":", "%3A", " ", "%20", "'", "%27",
	).Replace("servicePrincipalNames/any(c:c eq '"+spn+"')")
}

func TestGraphTakesItsOwnAudienceAndNotARMs(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	path := GraphPrefix + "v1.0/servicePrincipals" + spnFilter(az.cfg.ClientID)

	// The audience az really asks for keeps its trailing slash, because the
	// scope was the resource plus "/.default" and the resource ends in one.
	for aud, want := range map[string]int{
		az.cfg.PublicURL + "/graph/":    200,
		az.cfg.PublicURL + "/graph":     200,
		"https://graph.microsoft.com":   200, // an SDK left at its default
		"":                              200, // no aud claim at all
		az.cfg.PublicURL:                401, // an ARM token
		"https://management.azure.com/": 401,
		"https://vault.azure.net":       401,
	} {
		code, doc := graphGet(t, srv, path, aud)
		if code != want {
			t.Errorf("aud %q on Graph = %d, want %d: %v", aud, code, want, doc)
		}
	}
}

// Real Graph refuses /me to a service principal -- az's own comment says so
// ("Calling this API with a service principal raises GraphError: /me request
// is only valid with delegated authentication flow", role/util.py). az CATCHES
// that GraphError and falls back to the servicePrincipals lookup, so refusing
// is what makes the command work; answering it would claim a delegated user
// flow Nimbus does not have.
//
// The refusal must be in GRAPH's error shape, because _graph_client._send
// reads ex.response.json()['error']['message'] to build the GraphError -- a
// body without that shape raises a KeyError instead, and az never reaches
// the fallback.
func TestTheSignedInUserIsRefusedInGraphsOwnErrorShape(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	code, doc := graphGet(t, srv, GraphPrefix+"v1.0/me", az.cfg.PublicURL+"/graph/")
	if code != http.StatusForbidden {
		t.Fatalf("/me = %d, want 403: %v", code, doc)
	}
	e, _ := doc["error"].(map[string]any)
	if e == nil {
		t.Fatalf("/me answered no error object, so az's _send raises KeyError rather than GraphError: %v", doc)
	}
	if s, _ := e["message"].(string); s == "" {
		t.Errorf("error.message is empty; az reads exactly that field: %v", e)
	}
	if s, _ := e["code"].(string); s == "" {
		t.Errorf("error.code is empty: %v", e)
	}
}

// The object id Graph answers must be the one the ARM token carries, or the
// access policy az then writes would name a principal nothing resolves.
func TestServicePrincipalsAnswersTheDerivedObjectID(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	want := principalFromClientID(az.cfg.ClientID)

	code, doc := graphGet(t, srv, GraphPrefix+"v1.0/servicePrincipals"+spnFilter(az.cfg.ClientID), az.cfg.PublicURL+"/graph/")
	if code != 200 {
		t.Fatalf("servicePrincipals = %d: %v", code, doc)
	}
	// az's _send collects dic['value'] as the list, so a single object would
	// be read as one result rather than a list and accounts[0] would fail.
	vals, _ := doc["value"].([]any)
	if len(vals) != 1 {
		t.Fatalf("want exactly one service principal in value, got %v", doc)
	}
	sp, _ := vals[0].(map[string]any)
	if got, _ := sp["id"].(string); !eq(got, want) {
		t.Errorf("id = %q, want the derived principal %q", got, want)
	}
	// The spn asked for comes back, so a client can tell which one matched.
	names, _ := sp["servicePrincipalNames"].([]any)
	if len(names) == 0 || !eq(str(names[0]), az.cfg.ClientID) {
		t.Errorf("servicePrincipalNames does not name the spn asked for: %v", sp)
	}
}

// A caller is routinely NOT the server's own --client-id: the RBAC examples
// log in as whichever principal they are demonstrating, and the az session
// this was first measured against was logged in as the tenant id. So every
// spn is answered with its derived id. A live run found this: answering only
// for s.cfg.ClientID refused the very command the feature exists for.
func TestServicePrincipalsAnswersForAPrincipalThatIsNotTheDefault(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	const other = "11111111-2222-3333-4444-555555555555"
	if eq(other, az.cfg.ClientID) {
		t.Fatal("the fixture's other spn is the default one, so this asserts nothing")
	}
	code, doc := graphGet(t, srv, GraphPrefix+"v1.0/servicePrincipals"+spnFilter(other), az.cfg.PublicURL+"/graph/")
	if code != 200 {
		t.Fatalf("= %d: %v", code, doc)
	}
	vals, _ := doc["value"].([]any)
	if len(vals) != 1 {
		t.Fatalf("want one service principal for a non-default spn, got %v", doc)
	}
	sp, _ := vals[0].(map[string]any)
	if got, _ := sp["id"].(string); !eq(got, principalFromClientID(other)) {
		t.Errorf("id = %q, want %q -- the id this principal's own tokens carry", got, principalFromClientID(other))
	}
	if got, _ := sp["id"].(string); eq(got, principalFromClientID(az.cfg.ClientID)) {
		t.Errorf("answered the DEFAULT principal's id for another spn")
	}
}

// `value` must be a JSON ARRAY, never null. az does
// list_result.extend(dic['value']) with no check, so a Go nil slice there is
// `TypeError: 'NoneType' object is not iterable` from inside its own client
// -- measured live, with the request and the status both correct. The
// assertion is on the RAW body, because a decode of `null` into []any gives
// a nil slice whose len is 0, exactly as an empty array does: a test reading
// the decoded value cannot tell the two apart, which is why the first one
// here did not.
func TestTheServicePrincipalListIsAnArrayAndNeverNull(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	req, _ := http.NewRequest(http.MethodGet,
		srv.URL+GraphPrefix+"v1.0/servicePrincipals"+spnFilter(az.cfg.ClientID), nil)
	req.Header.Set("Authorization", "Bearer "+fakeJWT(map[string]any{"aud": az.cfg.PublicURL + "/graph/"}))
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw := new(strings.Builder)
	_, _ = io.Copy(raw, res.Body)
	if strings.Contains(raw.String(), `"value":null`) {
		t.Errorf("value came back as null, which az cannot iterate: %s", raw.String())
	}
	if !strings.Contains(raw.String(), `"value":[`) {
		t.Errorf("value is not a JSON array: %s", raw.String())
	}
}

// Anything else under /graph is refused BY NAME and in Graph's shape, so a
// client meeting a gap is told which call is missing rather than reading a
// 404 that says nothing about Graph.
func TestAnUnservedGraphCallIsRefusedByName(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	for _, path := range []string{"v1.0/groups", "v1.0/users", "v1.0/applications", "beta/me"} {
		code, doc := graphGet(t, srv, GraphPrefix+path, az.cfg.PublicURL+"/graph/")
		if code == 200 {
			t.Errorf("%s answered 200; Nimbus serves no such Graph call: %v", path, doc)
			continue
		}
		e, _ := doc["error"].(map[string]any)
		if e == nil {
			t.Errorf("%s refused without Graph's error object: %v", path, doc)
			continue
		}
		if m, _ := e["message"].(string); !strings.Contains(m, path) && !strings.Contains(m, "Graph") {
			t.Errorf("%s refusal names neither the call nor Graph: %q", path, m)
		}
	}
}

// "No filter at all" and "a filter I cannot read" are different faults and
// say different things, the same distinction an absent `sdd` needs against a
// too-shallow one. Both are 400 Request_BadRequest, so only the message
// separates them -- a test on the status alone cannot tell the guards apart,
// and with the first one removed the second refuses the same request with a
// message about a filter nobody sent.
func TestAFilterlessAndAnUnreadableListAreRefusedApart(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	aud := az.cfg.PublicURL + "/graph/"

	msg := func(path string) string {
		t.Helper()
		code, doc := graphGet(t, srv, path, aud)
		if code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400: %v", path, code, doc)
		}
		e, _ := doc["error"].(map[string]any)
		if e == nil {
			t.Fatalf("%s refused without Graph's error object: %v", path, doc)
		}
		s, _ := e["message"].(string)
		return s
	}

	none := msg(GraphPrefix + "v1.0/servicePrincipals")
	bad := msg(GraphPrefix + "v1.0/servicePrincipals?$filter=displayName%20eq%20%27nimbus%27")

	if none == bad {
		t.Fatalf("a missing filter and an unreadable one gave the same message, so one guard says nothing: %q", none)
	}
	if !strings.Contains(none, "listing every service principal") {
		t.Errorf("the filterless refusal does not say a listing is unserved: %q", none)
	}
	if !strings.Contains(bad, "displayName") {
		t.Errorf("the unreadable-filter refusal does not quote the filter: %q", bad)
	}
}
