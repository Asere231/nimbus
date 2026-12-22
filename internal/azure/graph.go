package azure

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// The slice of Microsoft Graph that `az keyvault create
// --enable-rbac-authorization false` needs, and nothing more.
//
// A vault whose permission model is access policies rather than RBAC needs a
// default policy for whoever is creating it, so az looks the caller's own
// object id up in Graph. Nimbus advertises a Graph endpoint in the metadata
// document (microsoftGraphResourceId, identity.go) and served nothing there,
// so the command failed -- and the previous handoff recorded the cause as
// the missing endpoint. Measured with az 2.90.0 on 2026-12-22, that was only
// half of it: the request never reached a 404, because Nimbus's own audience
// gate refused the token first with 401
// InvalidAuthenticationTokenAudience. Serving the paths without widening
// that gate would have changed nothing a client could see.
//
// az makes TWO calls, in this order (azure/cli/command_modules/role/util.py,
// get_current_identity_object_id):
//
//  1. GET /v1.0/me, which real Graph REFUSES for a service principal -- az's
//     own comment says so, "Calling this API with a service principal raises
//     GraphError: /me request is only valid with delegated authentication
//     flow". az catches that GraphError.
//  2. GET /v1.0/servicePrincipals?$filter=servicePrincipalNames/any(c:c eq
//     '{spn}'), whose value[0]['id'] is the answer. (A subscription whose
//     user type is `user` would go to /v1.0/users instead; Nimbus's az login
//     is a servicePrincipal, measured, so that branch is never taken and is
//     refused by name rather than guessed at.)
//
// So refusing /me is what makes the command work. Answering it would claim a
// delegated user flow Nimbus does not have, and would diverge from the
// service for no gain, since the fallback is what az ships.
//
// The ERROR SHAPE is contract, not decoration: _graph_client._send builds its
// GraphError from ex.response.json()['error']['message'], so a refusal
// without that object raises a KeyError inside az and the fallback is never
// reached. Both the status and the code are Nimbus's choices -- Microsoft's
// /me reference documents the service-principal refusal in prose and gives no
// code -- and 403 with `Authorization_RequestDenied` is chosen because that
// is Graph's own code for a caller whose flow does not permit the call.

// GraphPrefix is where the metadata document's microsoftGraphResourceId
// points. It keeps its trailing slash: az joins it with "/.default" to make
// the scope, so the scope really does carry a double slash and the audience
// really does end in one.
const GraphPrefix = "/graph/"

func isGraphPath(p string) bool { return strings.HasPrefix(p, GraphPrefix) }

// graphAudiences is what a Graph token may be for: Nimbus's own Graph
// resource, which is what the metadata document advertises and what az and
// the SDKs therefore ask for, and Azure's own spelling, which an SDK left at
// its default asks for.
func (s *Server) graphAudiences() []string {
	return []string{s.cfg.PublicURL + GraphPrefix, "https://graph.microsoft.com"}
}

func (s *Server) checkGraphAudience(header string) *tokenRefusal {
	claims := bearerClaims(header)
	got := audiencesOf(claims)
	if claims == nil || len(got) == 0 || audienceIn(got, s.graphAudiences()...) {
		return nil
	}
	var allowed []string
	for _, a := range s.graphAudiences() {
		allowed = append(allowed, "'"+strings.TrimSuffix(a, "/")+"/'", "'"+strings.TrimSuffix(a, "/")+"'")
	}
	return &tokenRefusal{
		Status: http.StatusUnauthorized,
		Code:   "InvalidAuthenticationTokenAudience",
		Message: fmt.Sprintf("The access token has been obtained for wrong audience or resource '%s'. "+
			"It should exactly match with one of the allowed audiences %s.", strings.Join(got, ","), strings.Join(allowed, ",")),
		Note: "token for another resource: " + strings.Join(got, ","),
	}
}

// graphError answers in Graph's own envelope, which is what az parses.
func graphError(w http.ResponseWriter, status int, code, format string, args ...any) {
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"code":    code,
		"message": fmt.Sprintf(format, args...),
	}})
}

func (s *Server) serveGraph(w http.ResponseWriter, r *http.Request) string {
	// The version segment is part of the path az builds
	// (f'{endpoint}/{api_version}{url}'), so it is read rather than ignored:
	// Nimbus serves v1.0 only, and a beta call is a different API.
	rest := strings.TrimPrefix(r.URL.Path, GraphPrefix)
	version, call, _ := strings.Cut(rest, "/")
	if version != "v1.0" {
		graphError(w, http.StatusNotFound, "ResourceNotFound",
			"Nimbus serves the %s Microsoft Graph only; %s is not served (Nimbus's wording).", "v1.0", rest)
		return "graph refused: " + rest
	}

	switch {
	case eq(call, "me"):
		// Refused so that az falls back, as it does against real Graph.
		graphError(w, http.StatusForbidden, "Authorization_RequestDenied",
			"/me request is only valid with delegated authentication flow. This caller is a service principal, "+
				"so look its object id up with /v1.0/servicePrincipals (Nimbus's wording).")
		return "graph /me refused (service principal)"

	case eq(call, "servicePrincipals"):
		return s.graphServicePrincipals(w, r)
	}

	graphError(w, http.StatusNotFound, "ResourceNotFound",
		"Nimbus serves only /v1.0/me and /v1.0/servicePrincipals of the Microsoft Graph, which is what "+
			"az needs to find a caller's object id; %s is not served (Nimbus's wording).", rest)
	return "graph refused: " + rest
}

// graphServicePrincipals answers the one question az asks of it: which object
// id belongs to this service principal name. The id is DERIVED by the same
// function the token endpoint uses, so Graph and the `oid` in a token cannot
// disagree -- an access policy written from a different id would name a
// principal that no role assignment and no `nimbus can` would resolve.
func (s *Server) graphServicePrincipals(w http.ResponseWriter, r *http.Request) string {
	filter := r.URL.Query().Get("$filter")
	if filter == "" {
		graphError(w, http.StatusBadRequest, "Request_BadRequest",
			"Nimbus answers /v1.0/servicePrincipals only for a $filter naming one servicePrincipalNames "+
				"entry, which is what az sends; listing every service principal is not served (Nimbus's wording).")
		return "graph servicePrincipals refused: no filter"
	}
	spn := spnInFilter(filter)
	if spn == "" {
		graphError(w, http.StatusBadRequest, "Request_BadRequest",
			"Nimbus reads only the filter az sends, servicePrincipalNames/any(c:c eq '<id>'); "+
				"%q is not one it can read (Nimbus's wording).", filter)
		return "graph servicePrincipals refused: unreadable filter"
	}

	// ANY service principal name is answered, with its object id DERIVED by
	// the same function the token endpoint uses -- not only the one the
	// server's own --client-id names.
	//
	// The first version answered an empty list for anything but
	// s.cfg.ClientID, and a live run refused the very command this exists
	// for: the az session on the measuring machine was logged in as
	// 00000000-0000-0000-0000-000000000001 while DefaultClientID is
	// ...0002, so the filter named a principal the server did not consider
	// its own. That is not a misconfiguration to guard against -- the RBAC
	// examples log in as whichever principal they are demonstrating, so the
	// caller is routinely not the default. Nimbus keeps no directory of
	// service principals, and principalFromClientID is a pure function, so
	// "does this one exist" has no answer here beyond "its id is this";
	// answering it is what makes the id agree with the `oid` the same
	// caller's tokens carry, which is the whole point of the lookup.
	// Nothing is disclosed by it: the derivation is public and one-way.
	//
	// The slice is built as a LITERAL rather than appended to a nil one,
	// because a nil slice marshals to JSON `null` and az does
	// list_result.extend(dic['value']) with no check -- measured, that is
	// `TypeError: 'NoneType' object is not iterable` from inside
	// _graph_client._send, with the request and the status both correct.
	// The same rule as the registry token's `access` claim, which must be
	// an empty array and never null.
	value := []any{map[string]any{
		"id":                    principalFromClientID(spn),
		"appId":                 spn,
		"displayName":           "nimbus-" + spn,
		"servicePrincipalNames": []any{spn},
		"servicePrincipalType":  "Application",
	}}
	writeJSON(w, http.StatusOK, map[string]any{
		"@odata.context": s.cfg.PublicURL + GraphPrefix + "v1.0/$metadata#servicePrincipals",
		"value":          value,
	})
	return fmt.Sprintf("graph servicePrincipals for %s: %d", spn, len(value))
}

// spnInFilter reads the one filter shape az sends. Anything else is refused
// by name rather than part-matched: a filter this cannot read would
// otherwise answer about the wrong principal, and an answer about the wrong
// principal is worse than a refusal naming the filter.
func spnInFilter(filter string) string {
	if dec, err := url.QueryUnescape(filter); err == nil {
		filter = dec
	}
	const want = "servicePrincipalNames/any("
	i := strings.Index(filter, want)
	if i < 0 {
		return ""
	}
	// c:c eq 'VALUE'
	rest := filter[i+len(want):]
	open := strings.Index(rest, "'")
	if open < 0 {
		return ""
	}
	rest = rest[open+1:]
	close := strings.Index(rest, "'")
	if close < 0 {
		return ""
	}
	return rest[:close]
}
