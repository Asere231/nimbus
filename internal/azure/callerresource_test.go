package azure

import (
	"net/http"
	"testing"
	"time"
)

const rgVM = "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rg-vm"

// A machine's own token names it in the record. One of an identity that many
// machines may use, or of a person, names nobody.
func TestTheRecordNamesTheMachineThatCalled(t *testing.T) {
	srv, _ := newTestServer(t)
	az := testServers[srv]
	id, body := putIdentityVM(t, srv, map[string]any{"type": "SystemAssigned"})
	_, out := imdsToken(t, az, id, true, tokenQuery())
	oid := str(mapAt(body, "identity")["principalId"])
	ask := func(token string) string {
		req, _ := http.NewRequest("GET", srv.URL+sub+"/resourceGroups/rg-vm?api-version=2022-09-01", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		list := az.bus.RecentEvents(50)
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].Kind == "request" && list[i].Action == "call" {
				return list[i].CallerID
			}
		}
		return "no record"
	}
	if got := ask(str(out["access_token"])); !eq(got, id) {
		t.Errorf("the caller is %q, want %s", got, id)
	}
	// The token of an identity that a machine shares has no proof, though its key
	// in the body be written as another machine's ID.
	shared := rgVM + "/providers/Microsoft.Compute/virtualMachines/vm-other"
	do(t, srv, "PUT", id, map[string]any{"location": "eastus", "properties": body["properties"], "identity": map[string]any{"type": "UserAssigned", "userAssignedIdentities": map[string]any{shared: map[string]any{}}}})
	if code, doc := imdsToken(t, az, id, true, tokenQuery()); code == 200 && bearerClaims("Bearer " + str(doc["access_token"]))[callerClaim] != nil {
		t.Errorf("a proof for %s was given to %s", shared, id)
	}
	if got := ask(str(out["access_token"])); got != "" {
		t.Errorf("a machine that has given up its identity is still the caller: %q", got)
	}
	do(t, srv, "PUT", id, map[string]any{"location": "eastus", "properties": body["properties"], "identity": map[string]any{"type": "SystemAssigned"}})
	soon := time.Now().Unix() + 3000
	altered := func(claim string, v any) string {
		claims := bearerClaims("Bearer " + str(out["access_token"]))
		claims[claim] = v
		return fakeJWT(claims)
	}
	do(t, srv, "PUT", uaiOne, map[string]any{"location": "eastus"})
	for what, token := range map[string]string{
		"nobody":                         "",
		"a person":                       fakeJWT(map[string]any{"oid": oid}),
		"an identity of its own":         fakeJWT(map[string]any{"oid": oid, "xms_mirid": uaiOne}),
		"one that somebody wrote":        fakeJWT(map[string]any{"oid": oid, "xms_mirid": id, "exp": time.Now().Unix() + 3000}),
		"its own proof, moved to later":  altered("exp", time.Now().Unix()+90000),
		"its own proof, another's":       altered("oid", "somebody-else"),
		"its own proof, another machine": altered("xms_mirid", id+"2"),
		"its own, run out":               fakeJWT(map[string]any{"oid": oid, "xms_mirid": id, "exp": int64(1000), callerClaim: az.callerProof(id, oid, 1000)}),
		"an identity of its own, proven": fakeJWT(map[string]any{"oid": oid, "xms_mirid": uaiOne, "exp": soon, callerClaim: az.callerProof(uaiOne, oid, soon)}),
	} {
		if got := ask(token); got != "" {
			t.Errorf("%s has the caller %q", what, got)
		}
	}
}

func mapAt(m map[string]any, k string) map[string]any { v, _ := m[k].(map[string]any); return v }
