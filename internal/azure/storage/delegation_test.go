package storage

import (
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A user delegation SAS is signed with a KEY the service hands out to an
// authenticated principal, not with the account key. That key is what ties
// the SAS to somebody: it carries the principal's oid and tenant, it is
// derived from them, and the SAS's signature can only be reproduced with it.
// So a token claiming a different skoid fails its signature -- the tie is
// cryptographic, not a field nobody checks.

// Four tokens from real clients, signed offline with a key whose Value the
// test chose. They are the spec for the layout, as the service SAS fixtures
// are: the signature is a checkable answer.
//
//	azure-storage-blob 12.31.1 (sv=2026-10-06) and 12.29.0b1, the copy inside
//	az 2.90.0 (sv=2026-04-06): generate_blob_sas(..., user_delegation_key=k,
//	permission=r, start=2026-12-01, expiry=2026-12-07) and
//	generate_container_sas(..., permission=rl, expiry=2026-12-07), for
//	account stnimbus, container docs, blob hello.txt.
const (
	udFixtureValue = "c2VjcmV0LWtleS12YWx1ZS1mb3ItbmltYnVzLXRlc3RzLTMyYg=="
	udKeyFields    = "skoid=11111111-2222-3333-4444-555555555555&sktid=00000000-0000-0000-0000-000000000001" +
		"&skt=2026-12-01T00%3A00%3A00Z&ske=2026-12-08T00%3A00%3A00Z&sks=b&skv=2025-11-05"

	udFixtureBlobNew = "st=2026-12-01T00%3A00%3A00Z&se=2026-12-07T00%3A00%3A00Z&sp=r&sv=2026-10-06&sr=b&" +
		udKeyFields + "&sig=7d9xslV0LtRoX4cjU76zJ1bqzIAETE6rK5SsUAzR8MA%3D"
	udFixtureContainerNew = "se=2026-12-07T00%3A00%3A00Z&sp=rl&sv=2026-10-06&sr=c&" +
		udKeyFields + "&sig=EM3YHqc2SLryPEOdIsdDgE4RYcQgFwpXphrkUwnjOsQ%3D"
	udFixtureBlobAz = "st=2026-12-01T00%3A00%3A00Z&se=2026-12-07T00%3A00%3A00Z&sp=r&sv=2026-04-06&sr=b&" +
		udKeyFields + "&sig=o52Cij9if61aWlEwyjPH0aRKuSrZhzzcqxv7VBRfOps%3D"
	udFixtureContainerAz = "se=2026-12-07T00%3A00%3A00Z&sp=rl&sv=2026-04-06&sr=c&" +
		udKeyFields + "&sig=xNdcj0dysbEUq1oxo330TldNcoDZ0oTOfMUzqGnBN28%3D"
	// Bound to a user of another tenant: 12.31.1's
	// generate_blob_sas(..., user_delegation_oid=...) with a key carrying
	// signed_delegated_user_tid.
	udFixtureBlobBound = "se=2026-12-07T00%3A00%3A00Z&sp=r&sv=2026-10-06&sduoid=aaaaaaaa-1111-2222-3333-444444444444&sr=b&" +
		udKeyFields + "&skdutid=99999999-0000-0000-0000-000000000009&sig=1BzahKC%2B9tBKEAIsFXenDw24uzW5OinYo1qrH3nCBdM%3D"
)

func TestARealClientsUserDelegationSASVerifies(t *testing.T) {
	for name, raw := range map[string]string{
		"sdk blob": udFixtureBlobNew, "sdk container": udFixtureContainerNew,
		"az blob": udFixtureBlobAz, "az container": udFixtureContainerAz, "sdk user-bound": udFixtureBlobBound,
	} {
		t.Run(name, func(t *testing.T) {
			q, err := url.ParseQuery(raw)
			if err != nil {
				t.Fatal(err)
			}
			tok, kind, ref := parseSAS(q, ServiceBlob)
			if ref != nil {
				t.Fatalf("a real client's user delegation SAS was refused: %s", ref)
			}
			if kind != sasUserDelegation {
				t.Fatalf("parsed as kind %v, want user delegation", kind)
			}
			if ref := tok.verifyWithKey(udFixtureValue, "stnimbus", "docs", "hello.txt"); ref != nil {
				t.Errorf("signature did not verify: %s", ref)
			}
			// And the same token against any other key value must not.
			other := base64.StdEncoding.EncodeToString([]byte("a-different-key-value-32-bytes!!"))
			if tok.verifyWithKey(other, "stnimbus", "docs", "hello.txt") == nil {
				t.Error("the signature verified against the wrong key value")
			}
		})
	}
}

// The layout is 28 fields with no trailing newline. A dropped field shifts
// everything after it and fails with a mismatch that names nothing.
func TestTheUserDelegationLayoutHas28Fields(t *testing.T) {
	q, _ := url.ParseQuery(udFixtureBlobAz)
	tok, kind, _ := parseSAS(q, ServiceBlob)
	sts, layout := tok.stringToSign(kind, "stnimbus", ServiceBlob, "docs", "hello.txt")
	// The COUNT is the check, and it also catches a trailing newline (that
	// would be 28). A suffix test cannot: the last five fields are empty
	// response-header overrides, so the string legitimately ends in
	// newlines -- the mistake the account-SAS trailing-newline test once
	// made.
	if n := strings.Count(sts, "\n"); n != 27 {
		t.Errorf("layout %s has %d newlines, want 27 (28 fields)", layout, n)
	}
}

// --- minting -----------------------------------------------------------

const udOID = "aaaaaaaa-1111-2222-3333-444444444444"

// bearerFor is an unsigned JWT like the ones Nimbus's token endpoint
// issues. Only its claims are read.
func bearerFor(oid, tid string) string {
	enc := base64.RawURLEncoding
	claims, _ := json.Marshal(map[string]string{"oid": oid, "tid": tid})
	return "Bearer " + enc.EncodeToString([]byte(`{"alg":"none"}`)) + "." +
		enc.EncodeToString(claims) + ".nimbus-local-unsigned"
}

type udKeyXML struct {
	OID     string `xml:"SignedOid"`
	TID     string `xml:"SignedTid"`
	Start   string `xml:"SignedStart"`
	Expiry  string `xml:"SignedExpiry"`
	Service string `xml:"SignedService"`
	Version string `xml:"SignedVersion"`
	Value   string `xml:"Value"`
}

func keyInfo(start, expiry time.Time) string {
	s := "<?xml version='1.0' encoding='utf-8'?><KeyInfo>"
	if !start.IsZero() {
		s += "<Start>" + start.UTC().Format("2006-01-02T15:04:05Z") + "</Start>"
	}
	if !expiry.IsZero() {
		s += "<Expiry>" + expiry.UTC().Format("2006-01-02T15:04:05Z") + "</Expiry>"
	}
	return s + "</KeyInfo>"
}

func mintRequest(auth, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/?restype=service&comp=userdelegationkey", strings.NewReader(body))
	req.Header.Set("x-ms-version", "2026-04-06")
	req.Header.Set("Content-Type", "application/xml")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	return req
}

func serve(h *Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	return rec
}

func mintKey(t *testing.T, h *Handler, oid string, start, expiry time.Time) udKeyXML {
	t.Helper()
	rec := serve(h, mintRequest(bearerFor(oid, "00000000-0000-0000-0000-000000000001"), keyInfo(start, expiry)))
	if rec.Code != 200 {
		t.Fatalf("get user delegation key: %d %s", rec.Code, rec.Body)
	}
	var k udKeyXML
	if err := xml.Unmarshal(rec.Body.Bytes(), &k); err != nil {
		t.Fatalf("key does not parse: %v\n%s", err, rec.Body)
	}
	return k
}

func TestGetUserDelegationKeyMintsAKeyForTheCaller(t *testing.T) {
	h, _ := sasFixtureStore(t)
	start := time.Now().UTC().Truncate(time.Second)
	expiry := start.Add(24 * time.Hour)
	k := mintKey(t, h, udOID, start, expiry)

	if k.OID != udOID || k.TID != "00000000-0000-0000-0000-000000000001" {
		t.Errorf("the key belongs to %s/%s, not the caller", k.OID, k.TID)
	}
	if k.Service != "b" || k.Version != "2026-04-06" {
		t.Errorf("signed service %q, version %q", k.Service, k.Version)
	}
	if k.Start != start.Format(time.RFC3339) || k.Expiry != expiry.Format(time.RFC3339) {
		t.Errorf("window %s..%s, asked for %s..%s", k.Start, k.Expiry, start, expiry)
	}
	if raw, err := base64.StdEncoding.DecodeString(k.Value); err != nil || len(raw) != 32 {
		t.Errorf("value is not 32 base64 bytes: %q", k.Value)
	}

	// Derived, not generated: the same request gives the same key, and a
	// different principal a different one.
	if again := mintKey(t, h, udOID, start, expiry); again.Value != k.Value {
		t.Error("minting the same key twice gave two values")
	}
	if other := mintKey(t, h, "bbbbbbbb-1111-2222-3333-444444444444", start, expiry); other.Value == k.Value {
		t.Error("two principals were given the same key")
	}
}

// Only an OAuth caller can ask for one. A Shared Key or SAS caller has no
// principal to tie the key to.
func TestGetUserDelegationKeyNeedsABearerToken(t *testing.T) {
	h, a := sasFixtureStore(t)
	body := keyInfo(time.Time{}, time.Now().Add(time.Hour))

	req := mintRequest("", body)
	signSharedKey(t, h, req, "stnimbus")
	if rec := serve(h, req); rec.Code != 403 || !strings.Contains(rec.Body.String(), "needs an OAuth bearer token") {
		t.Errorf("Shared Key minted a key: %d %s", rec.Code, rec.Body)
	}

	sas := sasQuery(t, a, &sasToken{perms: "rwdlac", expiry: sasFar, services: "b", resTypes: "sco"},
		sasAccount, "", "")
	req = httptest.NewRequest(http.MethodPost, "/?restype=service&comp=userdelegationkey&"+sas, strings.NewReader(body))
	if rec := serve(h, req); rec.Code != 403 || !strings.Contains(rec.Body.String(), "needs an OAuth bearer token") {
		t.Errorf("an account SAS minted a key: %d %s", rec.Code, rec.Body)
	}

	// A token with no oid cannot say whose key it is.
	if rec := serve(h, mintRequest(bearerFor("", "t"), body)); rec.Code != 403 {
		t.Errorf("a token with no oid minted a key: %d %s", rec.Code, rec.Body)
	}
}

func TestGetUserDelegationKeyEnforcesItsWindow(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name          string
		start, expiry time.Time
		named         string
	}{
		{"no expiry", time.Time{}, time.Time{}, "Expiry"},
		{"more than seven days out", time.Time{}, now.Add(8 * 24 * time.Hour), "seven days"},
		{"a start more than seven days out", now.Add(8 * 24 * time.Hour), now.Add(8*24*time.Hour + time.Hour), "seven days"},
		{"already expired", now.Add(-2 * time.Hour), now.Add(-time.Hour), "past"},
		{"ends before it starts", now.Add(2 * time.Hour), now.Add(time.Hour), "before"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, _ := sasFixtureStore(t)
			rec := serve(h, mintRequest(bearerFor(udOID, "t"), keyInfo(c.start, c.expiry)))
			if rec.Code != 400 {
				t.Fatalf("got %d, want 400: %s", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), c.named) {
				t.Errorf("refusal does not name %q: %s", c.named, rec.Body)
			}
		})
	}
}

// With an Authorize hook (the Azure server's RBAC under --enforce-iam), the
// caller needs generateUserDelegationKey/action at the account.
func TestGetUserDelegationKeyAsksRBAC(t *testing.T) {
	h, _ := sasFixtureStore(t)
	var asked []RBACRequest
	h.Authorize = func(req RBACRequest) (bool, string) {
		asked = append(asked, req)
		return false, "no role assignment grants it"
	}
	rec := serve(h, mintRequest(bearerFor(udOID, "t"), keyInfo(time.Time{}, time.Now().Add(time.Hour))))
	if rec.Code != 403 || rec.Header().Get("x-ms-error-code") != "AuthorizationPermissionMismatch" {
		t.Fatalf("a refused principal minted a key: %d %s", rec.Code, rec.Body)
	}
	if len(asked) != 1 || asked[0].ObjectID != udOID || asked[0].Account != "stnimbus" ||
		asked[0].Action != ActionGenerateUserDelegationKey || asked[0].Data {
		t.Errorf("RBAC was asked %+v", asked)
	}
	if !strings.Contains(rec.Body.String(), "generateUserDelegationKey") {
		t.Errorf("the refusal does not name the action: %s", rec.Body)
	}
}

// --- using ---------------------------------------------------------------

// udSAS signs a user delegation SAS with a minted key, as a client does.
func udSAS(t *testing.T, k udKeyXML, mutate func(*sasToken), container, blob string) string {
	t.Helper()
	tok := &sasToken{
		version: "2026-04-06", perms: "r", expiry: time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		resource: "c", keyObjectID: k.OID, keyTenantID: k.TID, keyStart: k.Start, keyExpiry: k.Expiry,
		keyService: k.Service, keyVersion: k.Version,
	}
	if mutate != nil {
		mutate(tok)
	}
	sts, _ := tok.stringToSign(sasUserDelegation, "stnimbus", ServiceBlob, container, blob)
	sig, err := Sign(k.Value, sts)
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"sig": {sig}}
	for name, v := range map[string]string{
		"sv": tok.version, "sp": tok.perms, "st": tok.start, "se": tok.expiry, "sr": tok.resource,
		"skoid": tok.keyObjectID, "sktid": tok.keyTenantID, "skt": tok.keyStart, "ske": tok.keyExpiry,
		"sks": tok.keyService, "skv": tok.keyVersion, "sip": tok.ip, "spr": tok.protocol,
		"saoid": tok.authorizedOID, "suoid": tok.unauthorizedOID, "scid": tok.correlationID,
		"skdutid": tok.delegatedTenant, "sduoid": tok.delegatedOID,
		"si": tok.identifier, "srh": tok.requestHeaders, "srq": tok.requestQuery,
	} {
		if v != "" {
			q.Set(name, v)
		}
	}
	return q.Encode()
}

func TestAUserDelegationSASReadsWhatItGrants(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	q := udSAS(t, k, nil, "docs", "")

	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, "")
	if rec.Code != 200 || rec.Body.String() != "HELLO" {
		t.Fatalf("read with a user delegation SAS: %d %s", rec.Code, rec.Body)
	}
	rec = sasDo(h, http.MethodPut, "/docs/new.txt", q, "x")
	if rec.Code != 403 || rec.Header().Get("x-ms-error-code") != "AuthorizationPermissionMismatch" {
		t.Errorf("a read-only user delegation SAS wrote: %d %s", rec.Code, rec.Body)
	}
}

func TestAUserDelegationSASThatDoesNotVerifyIsRefused(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	good := udSAS(t, k, nil, "docs", "")

	// The first two are the real attack, and are RE-SIGNED: somebody who
	// holds a genuine key value signs a token claiming key fields that were
	// never issued together. Only the derivation can refuse that -- editing
	// a field of an already-signed token would fail its signature whatever
	// the key was derived from, so it proves nothing about the derivation.
	forged := k
	forged.OID = "bbbbbbbb-1111-2222-3333-444444444444"
	widened := k
	widened.Expiry = time.Now().UTC().Add(5 * 24 * time.Hour).Truncate(time.Second).Format(time.RFC3339)
	cases := map[string]string{
		// The key's principal is part of what derives the key, so a key
		// issued to one principal cannot sign for another.
		"another principal's oid, re-signed": udSAS(t, forged, nil, "docs", ""),
		// Nor can it sign for a longer window than it was issued for.
		"a widened key expiry, re-signed": udSAS(t, widened, nil, "docs", ""),
		// And an edited token fails as any tampered token does.
		"an edited skoid": strings.Replace(good, "skoid="+udOID, "skoid=bbbbbbbb-1111-2222-3333-444444444444", 1),
		"a signature from another key": udSAS(t, udKeyXML{OID: k.OID, TID: k.TID, Start: k.Start, Expiry: k.Expiry,
			Service: k.Service, Version: k.Version,
			Value: base64.StdEncoding.EncodeToString([]byte("a-different-key-value-32-bytes!!"))}, nil, "docs", ""),
	}
	for name, q := range cases {
		t.Run(name, func(t *testing.T) {
			if q == good {
				t.Fatal("the tampering did not change the token")
			}
			rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, "")
			if rec.Code != 403 || rec.Header().Get("x-ms-error-code") != "AuthenticationFailed" ||
				!strings.Contains(rec.Body.String(), "did not match") {
				t.Errorf("got %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestAnExpiredUserDelegationSASIsRefused(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	q := udSAS(t, k, func(tok *sasToken) {
		tok.expiry = time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	}, "docs", "")
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 403 ||
		!strings.Contains(rec.Body.String(), "expired") {
		t.Errorf("an expired SAS was honoured: %d %s", rec.Code, rec.Body)
	}
}

// The KEY has a window of its own, and a SAS signed with a key that has
// expired (or not started) is refused however long the SAS itself runs.
// Such a key cannot be minted, so the test derives one directly -- which
// is exactly what a stale key a client kept would look like.
func TestAUserDelegationKeyOutsideItsWindowIsRefused(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for name, w := range map[string][2]time.Time{
		"expired":     {now.Add(-48 * time.Hour), now.Add(-time.Hour)},
		"not started": {now.Add(time.Hour), now.Add(48 * time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			h, a := sasFixtureStore(t)
			k := udKeyXML{OID: udOID, TID: "t", Start: w[0].Format(time.RFC3339), Expiry: w[1].Format(time.RFC3339),
				Service: "b", Version: "2026-04-06"}
			k.Value = a.delegationKeyValue(k.OID, k.TID, w[0], w[1], k.Service, k.Version, "")
			q := udSAS(t, k, func(tok *sasToken) { tok.expiry = now.Add(72 * time.Hour).Format(time.RFC3339) }, "docs", "")
			rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, "")
			if rec.Code != 403 || !strings.Contains(rec.Body.String(), "user delegation key") {
				t.Errorf("a key that is %s was honoured: %d %s", name, rec.Code, rec.Body)
			}
		})
	}
}

// What a user delegation SAS may do is the intersection of sp and the
// principal's own RBAC. The principal is the one the KEY names.
func TestRBACDecidesAUserDelegationSAS(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	var asked []RBACRequest
	h.Authorize = func(req RBACRequest) (bool, string) {
		asked = append(asked, req)
		return req.Action == ActionGenerateUserDelegationKey, "no role assignment grants it"
	}
	q := udSAS(t, k, func(tok *sasToken) { tok.perms = "rw" }, "docs", "")

	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, "")
	if rec.Code != 403 || rec.Header().Get("x-ms-error-code") != "AuthorizationPermissionMismatch" {
		t.Fatalf("a principal without blob read read through its SAS: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), udOID) || !strings.Contains(rec.Body.String(), "blobs/read") {
		t.Errorf("the refusal does not name the principal and the data action: %s", rec.Body)
	}
	last := asked[len(asked)-1]
	if last.ObjectID != udOID || last.Container != "docs" || !last.Data ||
		last.Action != "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read" {
		t.Errorf("RBAC was asked %+v", last)
	}

	// Granted, the same token reads.
	h.Authorize = func(RBACRequest) (bool, string) { return true, "" }
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 200 {
		t.Errorf("a granted principal could not read: %d %s", rec.Code, rec.Body)
	}
}

// What Nimbus does not implement is refused by name, not attempted.
func TestUnsupportedUserDelegationFormsAreRefusedByName(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	cases := []struct {
		name   string
		mutate func(*sasToken)
		named  string
	}{
		{"a stored policy", func(tok *sasToken) { tok.identifier = "readers" }, "si"},
		{"an unauthorized oid on a plain account", func(tok *sasToken) { tok.unauthorizedOID = "x" }, "suoid"},
		// srh and srq were here until 2026-12-08 and are IMPLEMENTED now.
		// A refusal list is the one kind of test that rots as the code
		// improves, so they moved to sas_extras_test.go rather than being
		// deleted -- leaving them would assert that a working feature is
		// refused.
		{"an older service version", func(tok *sasToken) { tok.version = "2025-11-05" }, "2025-11-05"},
		{"a key for another service", func(tok *sasToken) { tok.keyService = "q" }, "sks"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := sasDo(h, http.MethodGet, "/docs/hello.txt", udSAS(t, k, c.mutate, "docs", ""), "")
			if rec.Code != 403 {
				t.Fatalf("got %d: %s", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), c.named) {
				t.Errorf("refusal does not name %q: %s", c.named, rec.Body)
			}
		})
	}
	// A correlation id is signed and carries no authority, so it is fine.
	q := udSAS(t, k, func(tok *sasToken) { tok.correlationID = "trace-123" }, "docs", "")
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 200 {
		t.Errorf("a correlation id (scid) was refused: %d %s", rec.Code, rec.Body)
	}
}

// The key is derived from a per-account delegation secret, not from the
// account keys, so rotating the account keys -- the usual response to a
// leaked one -- does not break delegation keys already issued. Azure
// behaves the same way: revoking delegation keys is its own operation.
func TestRegeneratingTheAccountKeysLeavesDelegationKeysWorking(t *testing.T) {
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	a.CreateContainer("docs", nil, "")
	a.Container("docs").PutBlob(&Blob{Name: "hello.txt", Content: []byte("HELLO")})
	h := NewHandler(store)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	store.RegenerateKey("stnimbus", 0)
	store.RegenerateKey("stnimbus", 1)
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", udSAS(t, k, nil, "docs", ""), ""); rec.Code != 200 {
		t.Errorf("regenerating the account keys broke a delegation key: %d %s", rec.Code, rec.Body)
	}
}

// A key minted before a --persist restart still verifies after it: the
// secret it was derived from is persisted, and nothing else is needed.
func TestADelegationKeySurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := store.CreateAccount("stnimbus")
	a.CreateContainer("docs", nil, "")
	a.Container("docs").PutBlob(&Blob{Name: "hello.txt", Content: []byte("HELLO")})
	store.Save(a)
	k := mintKey(t, NewHandler(store), udOID, time.Time{}, time.Now().Add(2*time.Hour))

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	h2 := NewHandler(reloaded)
	if rec := sasDo(h2, http.MethodGet, "/docs/hello.txt", udSAS(t, k, nil, "docs", ""), ""); rec.Code != 200 {
		t.Errorf("a delegation key did not survive a restart: %d %s", rec.Code, rec.Body)
	}
	if again := mintKey(t, h2, udOID, mustTime(t, k.Start), mustTime(t, k.Expiry)); again.Value != k.Value {
		t.Error("the same key minted after a restart has a different value")
	}
}

// An account written before delegation keys existed has no secret. It gets
// one on load, and keeps it -- or the first restart after the upgrade would
// change every key issued since.
func TestAnAccountWithoutASecretGetsOneThatLasts(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	store.CreateAccount("stnimbus")
	// Strip the secret from the file itself, which is what a directory
	// written before delegation keys looks like. (Setting the field to nil
	// and saving would not: save gives a nil secret a fresh one.)
	manifest := filepath.Join(dir, "stnimbus", "account.json")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "delegationSecret")
	raw, _ = json.Marshal(doc)
	if err := os.WriteFile(manifest, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	first := NewStore()
	if err := first.Persist(dir); err != nil {
		t.Fatal(err)
	}
	secret := first.Account("stnimbus").delegationSecret
	if len(secret) == 0 {
		t.Fatal("a loaded account has no delegation secret")
	}
	second := NewStore()
	if err := second.Persist(dir); err != nil {
		t.Fatal(err)
	}
	if string(second.Account("stnimbus").delegationSecret) != string(secret) {
		t.Error("the secret given on load was not kept: a second restart changed it")
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}
