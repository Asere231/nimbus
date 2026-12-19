package storage

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A user delegation SAS can be bound to one USER: sduoid names them, and the
// caller has to send their bearer token beside the SAS (Microsoft's
// create-user-delegation-sas, read 2026-12-19).
//
// Measured that day, before any of this: a bearer token of ANY kind made
// Nimbus ignore the SAS in the URL altogether. The right user got in, and so
// did the wrong user, and so did a token whose signature had been altered.

const (
	endUser   = "cccccccc-1111-2222-3333-444444444444"
	otherUser = "dddddddd-1111-2222-3333-444444444444"
	homeTID   = "00000000-0000-0000-0000-000000000001" // mintKey's tenant
	awayTID   = "99999999-0000-0000-0000-000000000009"
)

func readWith(h *Handler, q, auth string) *httptest.ResponseRecorder {
	hdrs := map[string]string{}
	if auth != "" {
		hdrs["Authorization"] = auth
	}
	return sasDoHeaders(h, http.MethodGet, "/docs/hello.txt", q, "", hdrs)
}

func TestABearerTokenDoesNotReplaceTheSASBesideIt(t *testing.T) {
	h, _ := sasFixtureStore(t)
	bearer := bearerFor(otherUser, homeTID)
	good := udSAS(t, mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour)), nil, "docs", "")
	if rec := readWith(h, good, bearer); rec.Code != 200 {
		t.Errorf("a valid SAS beside a bearer token = %d %s", rec.Code, rec.Body)
	}
	if rec := readWith(h, strings.Replace(good, "sig=", "sig=AAAA", 1), bearer); rec.Code != 403 {
		t.Errorf("an altered SAS beside a bearer token = %d, want 403", rec.Code)
	}
	if rec := sasDoHeaders(h, http.MethodPut, "/docs/new.txt", good, "x", map[string]string{"Authorization": bearer}); rec.Code != 403 {
		t.Errorf("a read-only SAS beside a bearer token wrote: %d", rec.Code)
	}
	// A bearer token with no SAS is what it was.
	if rec := readWith(h, "", bearer); rec.Code != 200 {
		t.Errorf("a bearer token alone = %d", rec.Code)
	}
}

func TestAUserBoundSASIsOnlyThatUsers(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	bound := udSAS(t, k, func(tok *sasToken) { tok.delegatedOID = endUser }, "docs", "")
	for _, c := range []struct {
		name, auth, says string
		code             int
	}{
		{"the user", bearerFor(endUser, homeTID), "", 200},
		{"the user, oid in capitals", bearerFor(strings.ToUpper(endUser), homeTID), "", 200},
		{"nobody", "", "carries none", 403},
		{"another user", bearerFor(otherUser, homeTID), "sduoid", 403},
		{"the key's own principal", bearerFor(udOID, homeTID), "sduoid", 403},
		{"the user from another tenant", bearerFor(endUser, awayTID), "tenant", 403},
		{"a token with no claims", "Bearer junk", "sduoid", 403},
	} {
		if rec := readWith(h, bound, c.auth); rec.Code != c.code || !strings.Contains(rec.Body.String(), c.says) {
			t.Errorf("%s: %d %s, want %d naming %q", c.name, rec.Code, rec.Body, c.code, c.says)
		}
	}
	// Dropping the binding from the URL does not drop it: it is signed.
	if rec := readWith(h, strings.Replace(bound, "sduoid="+endUser, "", 1), ""); rec.Code != 403 {
		t.Errorf("sduoid removed from the URL = %d, want 403", rec.Code)
	}
	h.Expired = func(r *http.Request) bool { return r.Header.Get("Authorization") != "" }
	if rec := readWith(h, bound, bearerFor(endUser, homeTID)); rec.Code != 403 || !strings.Contains(rec.Body.String(), "expired") {
		t.Errorf("the user's expired token = %d %s, want 403", rec.Code, rec.Body)
	}
}

// A user from another tenant: the key has to be asked for with that tenant,
// the SAS has to name it, and the account has to allow it.
func TestAUserOfAnotherTenantNeedsTheAccountToAllowIt(t *testing.T) {
	h, _ := sasFixtureStore(t)
	allowed := true
	h.AccountSettings = func(string) AccountSettings { return AccountSettings{CrossTenantDelegation: allowed} }
	info := strings.Replace(keyInfo(time.Time{}, time.Now().Add(time.Hour)), "</KeyInfo>", "<DelegatedUserTid>"+awayTID+"</DelegatedUserTid></KeyInfo>", 1)
	rec := serve(h, mintRequest(bearerFor(udOID, homeTID), info))
	var k struct {
		udKeyXML
		Tid string `xml:"SignedDelegatedUserTid"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &k); err != nil || rec.Code != 200 || k.Tid != awayTID {
		t.Fatalf("a key for another tenant's user = %d %s", rec.Code, rec.Body)
	}
	bind := func(tid string) func(*sasToken) {
		return func(tok *sasToken) { tok.delegatedOID, tok.delegatedTenant = endUser, tid }
	}
	q := udSAS(t, k.udKeyXML, bind(awayTID), "docs", "")
	if rec := readWith(h, q, bearerFor(endUser, awayTID)); rec.Code != 200 {
		t.Errorf("the named user from the named tenant = %d %s", rec.Code, rec.Body)
	}
	if rec := readWith(h, q, bearerFor(endUser, homeTID)); rec.Code != 403 || !strings.Contains(rec.Body.String(), "skdutid") {
		t.Errorf("the same oid from the home tenant = %d %s, want 403 naming skdutid", rec.Code, rec.Body)
	}
	allowed = false
	if rec := readWith(h, q, bearerFor(endUser, awayTID)); rec.Code != 403 || !strings.Contains(rec.Body.String(), "allowCrossTenantDelegationSas") {
		t.Errorf("with the account setting off = %d %s, want 403 naming it", rec.Code, rec.Body)
	}
	allowed = true
	// The tenant is part of what derives the key, so it can be neither dropped
	// from a key that had it nor added to one that did not.
	if rec := readWith(h, udSAS(t, k.udKeyXML, bind(""), "docs", ""), bearerFor(endUser, homeTID)); rec.Code != 403 || !strings.Contains(rec.Body.String(), "did not match") {
		t.Errorf("a tenant dropped from the token = %d %s", rec.Code, rec.Body)
	}
	plain := mintKey(t, h, udOID, time.Time{}, time.Now().Add(time.Hour))
	if rec := readWith(h, udSAS(t, plain, bind(awayTID), "docs", ""), bearerFor(endUser, awayTID)); rec.Code != 403 || !strings.Contains(rec.Body.String(), "did not match") {
		t.Errorf("a tenant added to the token = %d %s", rec.Code, rec.Body)
	}
	// skdutid says whose tenant; with no sduoid it says nothing.
	alone := udSAS(t, k.udKeyXML, func(tok *sasToken) { tok.delegatedTenant = awayTID }, "docs", "")
	if rec := readWith(h, alone, bearerFor(endUser, awayTID)); rec.Code != 403 || !strings.Contains(rec.Body.String(), "sduoid") {
		t.Errorf("skdutid without sduoid = %d %s, want 403", rec.Code, rec.Body)
	}
	// Naming the home tenant is not crossing one.
	home := strings.Replace(info, awayTID, homeTID, 1)
	_ = xml.Unmarshal(serve(h, mintRequest(bearerFor(udOID, homeTID), home)).Body.Bytes(), &k)
	allowed = false
	if rec := readWith(h, udSAS(t, k.udKeyXML, bind(homeTID), "docs", ""), bearerFor(endUser, homeTID)); rec.Code != 200 {
		t.Errorf("skdutid naming the account's own tenant = %d %s", rec.Code, rec.Body)
	}
}

// saoid says the key's owner vouches for somebody, which takes a role that
// may: "must be assigned an RBAC role that includes runAsSuperUser/action or
// manageOwnership/action". No ACL is checked.
func TestAnAuthorizedObjectIDNeedsTheOwnersRole(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	q := udSAS(t, k, func(tok *sasToken) { tok.authorizedOID = endUser }, "docs", "")
	const blobs = "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/"
	for _, c := range []struct {
		name  string
		holds []string
		code  int
	}{
		{"read alone", []string{"read"}, 403},
		{"read and runAsSuperUser", []string{"read", "runAsSuperUser/action"}, 200},
		{"read and manageOwnership", []string{"read", "manageOwnership/action"}, 200},
		{"runAsSuperUser without read", []string{"runAsSuperUser/action"}, 403},
	} {
		h.Authorize = func(req RBACRequest) (bool, string) {
			for _, a := range c.holds {
				if req.Action == blobs+a && req.Data && req.ObjectID == udOID && req.Container == "docs" {
					return true, ""
				}
			}
			return false, "no role"
		}
		rec := readWith(h, q, "")
		if rec.Code != c.code {
			t.Errorf("%s = %d %s, want %d", c.name, rec.Code, rec.Body, c.code)
		}
		if c.name == "read alone" && !strings.Contains(rec.Body.String(), "runAsSuperUser") {
			t.Errorf("the refusal does not name the action: %s", rec.Body)
		}
	}
	h.Authorize = nil
	if rec := readWith(h, q, ""); rec.Code != 200 {
		t.Errorf("with nothing enforced = %d %s", rec.Code, rec.Body)
	}
}

// A SAS on a copy's SOURCE is judged without the caller's bearer token, so one
// bound to a user cannot be honoured there.
func TestAUserBoundSASOnACopySourceIsRefused(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	bound := udSAS(t, k, func(tok *sasToken) { tok.delegatedOID = endUser }, "docs", "")
	dst := udSAS(t, k, func(tok *sasToken) { tok.perms = "cw" }, "docs", "")
	rec := sasDoWithHeaders(h, http.MethodPut, "/docs/copy.txt", dst, "", map[string]string{
		"Authorization": bearerFor(endUser, homeTID), "x-ms-copy-source": "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/hello.txt?" + bound})
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "bearer token") {
		t.Errorf("= %d %s, want 403", rec.Code, rec.Body)
	}
}
