package storage

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A stored access policy moves a SAS's permissions and window off the token
// and onto the CONTAINER, so they can be changed -- or revoked -- after the
// token has been handed out. The token names the policy with si and leaves
// out whatever the policy supplies.
//
// The signature does not change shape: si has been one of the service
// layout's fields since 2015-04-05, and the fields the policy supplies are
// simply empty in what the client signed. What changes is where the DECISION
// reads sp, st and se from.

// Four tokens from real clients, signed with sasFixtureKey for container c1
// and naming the policy "readers" and nothing else:
//
//	azure-storage-blob 12.31.1   generate_container_sas / generate_blob_sas(policy_id="readers")
//	azure-storage-blob 12.29.0b1 (the copy inside az 2.90.0), the same two calls
//	az storage container generate-sas --name c1 --policy-name readers
//	  -> byte-identical to the 12.29.0b1 container token
const (
	siFixtureContainerNew = "sv=2026-10-06&si=readers&sr=c&sig=Fo8zsARQLkt6I2mo9pMNwzCSKUJbMdUUa8haO9P0ufc%3D"
	siFixtureBlobNew      = "sv=2026-10-06&si=readers&sr=b&sig=zFMkD1R%2Bt%2Bkhyaci5He1cD40d/Mg9Ltk7MvlDg%2BkiaY%3D"
	siFixtureContainerAz  = "sv=2026-04-06&si=readers&sr=c&sig=oNHN5arJc0g9lL2k6L1nwMRo/dwFH4hSBmQI%2BuHf8WE%3D"
	siFixtureBlobAz       = "sv=2026-04-06&si=readers&sr=b&sig=%2BoL0CMY2HV3XfCXjVLLWyxRXLi99gQdY/%2BgytQTrIHk%3D"
)

func TestARealClientsStoredPolicySASVerifies(t *testing.T) {
	a := sasFixtureAccount()
	for name, raw := range map[string]string{
		"sdk container": siFixtureContainerNew, "sdk blob": siFixtureBlobNew,
		"az container": siFixtureContainerAz, "az blob": siFixtureBlobAz,
	} {
		t.Run(name, func(t *testing.T) {
			q, err := url.ParseQuery(raw)
			if err != nil {
				t.Fatal(err)
			}
			tok, kind, ref := parseSAS(q, ServiceBlob)
			if ref != nil {
				t.Fatalf("a real client's stored-policy SAS was refused: %s", ref)
			}
			if kind != sasService || tok.identifier != "readers" {
				t.Fatalf("parsed as kind %v naming %q", kind, tok.identifier)
			}
			if ref := tok.verifySignature(a, kind, ServiceBlob, "c1", "hello.txt"); ref != nil {
				t.Errorf("signature did not verify: %s", ref)
			}
		})
	}
}

// policySAS is a container SAS naming a stored policy, carrying only the
// fields the test gives it.
func policySAS(t *testing.T, a *Account, container, id, perms, expiry string) string {
	t.Helper()
	tok := &sasToken{identifier: id, perms: perms, expiry: expiry, resource: "c"}
	return sasQuery(t, a, tok, sasService, container, "")
}

func setPolicy(a *Account, container string, pols ...AccessPolicy) {
	a.Container(container).SetAccess(a.Container(container).PublicAccess, pols)
}

// The policy supplies the permission and the expiry, and they DECIDE.
func TestAStoredPolicySuppliesPermissionAndExpiry(t *testing.T) {
	h, a := sasFixtureStore(t)
	setPolicy(a, "docs", AccessPolicy{ID: "readers", Expiry: sasFar, Permission: "r"})
	q := policySAS(t, a, "docs", "readers", "", "")

	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 200 {
		t.Fatalf("read through the policy: %d %s", rec.Code, rec.Body)
	}
	rec := sasDo(h, http.MethodPut, "/docs/new.txt", q, "x")
	if rec.Code != 403 || rec.Header().Get("x-ms-error-code") != "AuthorizationPermissionMismatch" {
		t.Fatalf("a write through a read-only policy: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "readers") {
		t.Errorf("the refusal does not say the permission came from policy readers: %s", rec.Body)
	}
}

// Revocation is the whole reason a stored policy exists. Three ways, all
// documented: move the expiry into the past, delete the policy, or change
// what it permits. Each must take effect on a token already handed out.
func TestChangingAStoredPolicyRevokesTokensAlreadyIssued(t *testing.T) {
	h, a := sasFixtureStore(t)
	setPolicy(a, "docs", AccessPolicy{ID: "readers", Expiry: sasFar, Permission: "r"})
	q := policySAS(t, a, "docs", "readers", "", "")
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 200 {
		t.Fatalf("precondition: %d %s", rec.Code, rec.Body)
	}

	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	setPolicy(a, "docs", AccessPolicy{ID: "readers", Expiry: past, Permission: "r"})
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 403 ||
		!strings.Contains(rec.Body.String(), "expired") {
		t.Errorf("an expired policy still admitted its token: %d %s", rec.Code, rec.Body)
	}

	setPolicy(a, "docs", AccessPolicy{ID: "readers", Expiry: sasFar, Permission: "l"})
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 403 {
		t.Errorf("narrowing the policy did not narrow the token: %d %s", rec.Code, rec.Body)
	}

	setPolicy(a, "docs")
	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, "")
	if rec.Code != 403 || rec.Header().Get("x-ms-error-code") != "AuthenticationFailed" {
		t.Errorf("a deleted policy still admitted its token: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "readers") {
		t.Errorf("the refusal does not name the missing policy: %s", rec.Body)
	}
}

// A policy's start is honoured as a token's st would be.
func TestAStoredPolicysStartIsHonoured(t *testing.T) {
	h, a := sasFixtureStore(t)
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	setPolicy(a, "docs", AccessPolicy{ID: "later", Start: future, Expiry: sasFar, Permission: "r"})
	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", policySAS(t, a, "docs", "later", "", ""), "")
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "not valid until") {
		t.Errorf("a policy that has not started admitted its token: %d %s", rec.Code, rec.Body)
	}
}

// A policy belongs to ONE container. A token for another container that
// names it finds nothing.
func TestAStoredPolicyBelongsToItsContainer(t *testing.T) {
	h, a := sasFixtureStore(t)
	setPolicy(a, "docs", AccessPolicy{ID: "readers", Expiry: sasFar, Permission: "rl"})
	rec := sasDo(h, http.MethodGet, "/other", "restype=container&comp=list&"+
		policySAS(t, a, "other", "readers", "", ""), "")
	if rec.Code != 403 || rec.Header().Get("x-ms-error-code") != "AuthenticationFailed" {
		t.Errorf("a policy on docs admitted a token for other: %d %s", rec.Code, rec.Body)
	}
}

// Each of sp, st and se may come from the token OR the policy, never both
// (documented: 400), and sp and se must come from one of them.
func TestWhereEachFieldComesFrom(t *testing.T) {
	cases := []struct {
		name            string
		policy          AccessPolicy
		perms, expiry   string
		wantStatus      int
		wantCode, named string
	}{
		{"the token supplies the expiry the policy leaves out",
			AccessPolicy{ID: "p", Permission: "r"}, "", sasFar, 200, "", ""},
		{"the token supplies the permission the policy leaves out",
			AccessPolicy{ID: "p", Expiry: sasFar}, "r", "", 200, "", ""},
		{"an expiry in both",
			AccessPolicy{ID: "p", Expiry: sasFar, Permission: "r"}, "", sasFar, 400, "InvalidQueryParameterValue", "se"},
		{"a permission in both",
			AccessPolicy{ID: "p", Expiry: sasFar, Permission: "r"}, "r", "", 400, "InvalidQueryParameterValue", "sp"},
		{"an expiry in neither",
			AccessPolicy{ID: "p", Permission: "r"}, "", "", 403, "AuthenticationFailed", "expiry"},
		{"a permission in neither",
			AccessPolicy{ID: "p", Expiry: sasFar}, "", "", 403, "AuthenticationFailed", "permission"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, a := sasFixtureStore(t)
			setPolicy(a, "docs", c.policy)
			rec := sasDo(h, http.MethodGet, "/docs/hello.txt", policySAS(t, a, "docs", "p", c.perms, c.expiry), "")
			if rec.Code != c.wantStatus {
				t.Fatalf("got %d, want %d: %s", rec.Code, c.wantStatus, rec.Body)
			}
			if c.wantCode != "" {
				if got := rec.Header().Get("x-ms-error-code"); got != c.wantCode {
					t.Errorf("error code %q, want %q", got, c.wantCode)
				}
				if !strings.Contains(rec.Body.String(), c.named) {
					t.Errorf("refusal does not name %q: %s", c.named, rec.Body)
				}
			}
		})
	}
}

// A stored policy set through the real Set Container ACL call, persisted,
// and honoured by a token after a --persist restart.
func TestAStoredPolicySurvivesARestartAndStillDecides(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := store.CreateAccount("stnimbus")
	a.CreateContainer("docs", nil, "")
	a.Container("docs").PutBlob(&Blob{Name: "hello.txt", Content: []byte("HELLO")})
	store.Save(a)
	h := NewHandler(store)
	if rec := aclCall(t, h, http.MethodPut, "restype=container&comp=acl", aclTwoPolicies, nil); rec.Code != 200 {
		t.Fatalf("set acl: %d %s", rec.Code, rec.Body)
	}

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h2, a2 := NewHandler(reloaded), reloaded.Account("stnimbus")
	if rec := sasDo(h2, http.MethodGet, "/docs/hello.txt", policySAS(t, a2, "docs", "readers", "", ""), ""); rec.Code != 200 {
		t.Errorf("a stored policy did not decide after a restart: %d %s", rec.Code, rec.Body)
	}
	if rec := sasDo(h2, http.MethodPut, "/docs/x.txt", policySAS(t, a2, "docs", "readers", "", ""), "x"); rec.Code != 403 {
		t.Errorf("the restored policy lost its permission limit: %d %s", rec.Code, rec.Body)
	}
}

// si is a SERVICE SAS field. Azure supports no stored policy for an account
// SAS or a user delegation SAS, so naming one there is refused by name.
func TestAStoredPolicyIsOnlyForAServiceSAS(t *testing.T) {
	for name, raw := range map[string]string{
		"account SAS":         "sig=x&sv=2026-04-06&sp=r&se=Z&ss=b&srt=o&si=readers",
		"user delegation SAS": "sig=x&sv=2026-04-06&sp=r&se=Z&sr=b&skoid=a&sktid=b&skt=Z&ske=Z&sks=b&skv=2025-11-05&si=readers",
	} {
		t.Run(name, func(t *testing.T) {
			q, _ := url.ParseQuery(raw)
			_, _, ref := parseSAS(q, ServiceBlob)
			if ref == nil {
				t.Fatalf("an %s naming a stored policy was accepted", name)
			}
			if !strings.Contains(ref.Error(), "si") {
				t.Errorf("refusal does not name si: %s", ref)
			}
		})
	}
}
