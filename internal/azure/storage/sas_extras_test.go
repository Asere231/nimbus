package storage

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Signed request headers (srh) and a signed request query (srq).
//
// Both were parsed, carried into the string to sign and REFUSED by name,
// and the refusal was hiding a layout that could never have verified: the
// query parameter carries only the header NAMES, comma-separated, while
// the signature covers "name:value" lines read off the request. Nimbus put
// the comma-joined name list into the string to sign instead, so a real
// token would have failed whatever the request looked like.
//
// Settled by an ORACLE, as the three SAS layouts were: tokens signed
// OFFLINE by azure-storage-blob 12.31.1 with a UserDelegationKey whose
// Value this test chose, with the SDK's own string_to_sign captured
// (azure/storage/blob/_shared_access_signature.py, add_resource_signature,
// and _shared/shared_access_signature.py, add_request_headers). Read
// 2026-12-08.
//
// Three things only the oracle could settle. The srh slot is the "k:v"
// lines followed by a BLANK line, so a token carrying one header has 29
// fields where an empty one has 28; the srq slot is the other way round --
// a blank line and THEN its lines; and the value is taken VERBATIM, with
// no trimming and no whitespace collapsing. That last is the opposite of
// GOOG4, where a signer canonicalises before hashing, so copying the
// Cloud Storage rule here would be wrong.

// oracleSTS is what the SDK really hashed, per case.
var oracleSTS = map[string]string{
	"none": "r\n\n2026-12-09T00:00:00Z\n/blob/acct/cont/b.txt\n11111111-1111-1111-1111-111111111111\n22222222-2222-2222-2222-222222222222\n2026-12-08T00:00:00Z\n2026-12-09T00:00:00Z\nb\n2026-04-06\n\n\n\n\n\n\n\n2026-10-06\nb\n\n\n\n\n\n\n\n\n",
	"srh":  "r\n\n2026-12-09T00:00:00Z\n/blob/acct/cont/b.txt\n11111111-1111-1111-1111-111111111111\n22222222-2222-2222-2222-222222222222\n2026-12-08T00:00:00Z\n2026-12-09T00:00:00Z\nb\n2026-04-06\n\n\n\n\n\n\n\n2026-10-06\nb\n\n\nx-ms-blob-content-type:text/plain\n\n\n\n\n\n\n",
	"srq":  "r\n\n2026-12-09T00:00:00Z\n/blob/acct/cont/b.txt\n11111111-1111-1111-1111-111111111111\n22222222-2222-2222-2222-222222222222\n2026-12-08T00:00:00Z\n2026-12-09T00:00:00Z\nb\n2026-04-06\n\n\n\n\n\n\n\n2026-10-06\nb\n\n\n\n\ncomp:metadata\n\n\n\n\n",
	"both": "r\n\n2026-12-09T00:00:00Z\n/blob/acct/cont/b.txt\n11111111-1111-1111-1111-111111111111\n22222222-2222-2222-2222-222222222222\n2026-12-08T00:00:00Z\n2026-12-09T00:00:00Z\nb\n2026-04-06\n\n\n\n\n\n\n\n2026-10-06\nb\n\n\nx-ms-blob-content-type:text/plain\nx-ms-meta-a:one\n\n\ncomp:metadata\nsnapshot:x\n\n\n\n\n",
}

// oracleToken is the token those strings were signed for.
func oracleToken() *sasToken {
	return &sasToken{
		version: "2026-10-06", perms: "r",
		expiry:      "2026-12-09T00:00:00Z",
		resource:    "b",
		keyObjectID: "11111111-1111-1111-1111-111111111111",
		keyTenantID: "22222222-2222-2222-2222-222222222222",
		keyStart:    "2026-12-08T00:00:00Z",
		keyExpiry:   "2026-12-09T00:00:00Z",
		keyService:  "b", keyVersion: "2026-04-06",
	}
}

// oracleRequest is a request carrying the headers and query the SDK signed.
func oracleRequest(t *testing.T, hdrs, query map[string]string) *http.Request {
	t.Helper()
	q := url.Values{}
	for k, v := range query {
		q.Set(k, v)
	}
	r := httptest.NewRequest(http.MethodGet, "/cont/b.txt?"+q.Encode(), nil)
	for k, v := range hdrs {
		r.Header.Set(k, v)
	}
	return r
}

// The layout, against the SDK's own string. This is the load-bearing
// assertion: everything else is behaviour on top of it.
func TestTheSignedExtrasLayoutMatchesTheSDK(t *testing.T) {
	cases := []struct {
		label string
		srh   string
		srq   string
		hdrs  map[string]string
		query map[string]string
	}{
		{"none", "", "", nil, nil},
		{"srh", "x-ms-blob-content-type", "",
			map[string]string{"x-ms-blob-content-type": "text/plain"}, nil},
		{"srq", "", "comp", nil, map[string]string{"comp": "metadata"}},
		{"both", "x-ms-blob-content-type,x-ms-meta-a", "comp,snapshot",
			map[string]string{"x-ms-blob-content-type": "text/plain", "x-ms-meta-a": "one"},
			map[string]string{"comp": "metadata", "snapshot": "x"}},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			tok := oracleToken()
			tok.requestHeaders, tok.requestQuery = c.srh, c.srq
			r := oracleRequest(t, c.hdrs, c.query)
			if aerr := tok.resolveSignedExtras(r); aerr != nil {
				t.Fatalf("resolving the signed extras: %v", aerr)
			}
			got, _ := tok.stringToSign(sasUserDelegation, "acct", ServiceBlob, "cont", "b.txt")
			want := oracleSTS[c.label]
			if got != want {
				t.Errorf("string to sign differs from the SDK's\n got %d fields: %q\nwant %d fields: %q",
					strings.Count(got, "\n")+1, got, strings.Count(want, "\n")+1, want)
			}
		})
	}
}

// A value is taken VERBATIM. GOOG4 trims and collapses; this does not, so
// a padded header must NOT be reduced.
func TestASignedHeaderValueIsNotCanonicalised(t *testing.T) {
	tok := oracleToken()
	tok.requestHeaders = "x-ms-meta-a"
	r := oracleRequest(t, map[string]string{"x-ms-meta-a": "  two  spaces  "}, nil)
	if aerr := tok.resolveSignedExtras(r); aerr != nil {
		t.Fatal(aerr)
	}
	sts, _ := tok.stringToSign(sasUserDelegation, "acct", ServiceBlob, "cont", "b.txt")
	if !strings.Contains(sts, "x-ms-meta-a:  two  spaces  ") {
		t.Errorf("the value was canonicalised; Azure signs it verbatim:\n%q", sts)
	}
}

// A signed header the request does not carry is refused BY NAME. The
// signature would fail anyway, but "the request does not carry x" is the
// diagnosis where a signature mismatch sends somebody to check their key.
func TestAMissingSignedExtraIsRefusedByName(t *testing.T) {
	for _, c := range []struct{ field, value, named string }{
		{"srh", "x-ms-blob-content-type", "x-ms-blob-content-type"},
		{"srq", "comp", "comp"},
	} {
		tok := oracleToken()
		if c.field == "srh" {
			tok.requestHeaders = c.value
		} else {
			tok.requestQuery = c.value
		}
		aerr := tok.resolveSignedExtras(oracleRequest(t, nil, nil))
		if aerr == nil {
			t.Fatalf("%s=%q with nothing on the request was accepted", c.field, c.value)
		}
		if !strings.Contains(aerr.Msg, c.named) {
			t.Errorf("the refusal does not name %q: %s", c.named, aerr.Msg)
		}
	}
}

// End to end, through the server, with a key Nimbus itself derived.
func TestAUserDelegationSASWithSignedHeadersIsHonoured(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))

	q := udSASWith(t, k, func(tok *sasToken) { tok.requestHeaders = "x-ms-meta-tag" },
		"docs", "", map[string]string{"x-ms-meta-tag": "blue"}, nil)

	rec := sasDoHeaders(h, http.MethodGet, "/docs/hello.txt", q, "",
		map[string]string{"x-ms-meta-tag": "blue"})
	if rec.Code != 200 || rec.Body.String() != "HELLO" {
		t.Fatalf("a SAS with signed headers was refused: %d %s", rec.Code, rec.Body)
	}
	rec = sasDoHeaders(h, http.MethodGet, "/docs/hello.txt", q, "", nil)
	if rec.Code != 403 {
		t.Errorf("the header was not required: %d %s", rec.Code, rec.Body)
	} else if !strings.Contains(rec.Body.String(), "x-ms-meta-tag") {
		t.Errorf("the refusal does not name the header: %s", rec.Body)
	}
	rec = sasDoHeaders(h, http.MethodGet, "/docs/hello.txt", q, "",
		map[string]string{"x-ms-meta-tag": "red"})
	if rec.Code != 403 {
		t.Errorf("a changed signed header value was accepted: %d %s", rec.Code, rec.Body)
	}
}

func TestAUserDelegationSASWithASignedQueryIsHonoured(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))

	q := udSASWith(t, k, func(tok *sasToken) { tok.requestQuery = "timeout" },
		"docs", "", nil, map[string]string{"timeout": "30"})

	rec := sasDoHeaders(h, http.MethodGet, "/docs/hello.txt", q+"&timeout=30", "", nil)
	if rec.Code != 200 {
		t.Fatalf("a SAS with a signed query was refused: %d %s", rec.Code, rec.Body)
	}
	rec = sasDoHeaders(h, http.MethodGet, "/docs/hello.txt", q, "", nil)
	if rec.Code != 403 {
		t.Errorf("the query parameter was not required: %d %s", rec.Code, rec.Body)
	}
	rec = sasDoHeaders(h, http.MethodGet, "/docs/hello.txt", q+"&timeout=60", "", nil)
	if rec.Code != 403 {
		t.Errorf("a changed signed query value was accepted: %d %s", rec.Code, rec.Body)
	}
}

// udSASWith is udSAS for a token carrying signed extras: the signature
// covers the VALUES, so they have to be resolved against a stand-in
// request before signing -- exactly as the server resolves them against
// the real one.
func udSASWith(t *testing.T, k udKeyXML, mutate func(*sasToken), container, blob string,
	hdrs, query map[string]string) string {
	t.Helper()
	tok := &sasToken{
		version: "2026-04-06", perms: "r", expiry: time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		resource: "c", keyObjectID: k.OID, keyTenantID: k.TID, keyStart: k.Start, keyExpiry: k.Expiry,
		keyService: k.Service, keyVersion: k.Version,
	}
	if mutate != nil {
		mutate(tok)
	}
	if aerr := tok.resolveSignedExtras(oracleRequest(t, hdrs, query)); aerr != nil {
		t.Fatalf("resolving the extras to sign: %v", aerr)
	}
	sts, _ := tok.stringToSign(sasUserDelegation, "stnimbus", ServiceBlob, container, blob)
	sig, err := Sign(k.Value, sts)
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"sig": {sig}}
	for name, v := range map[string]string{
		"sv": tok.version, "sp": tok.perms, "se": tok.expiry, "sr": tok.resource,
		"skoid": tok.keyObjectID, "sktid": tok.keyTenantID, "skt": tok.keyStart,
		"ske": tok.keyExpiry, "sks": tok.keyService, "skv": tok.keyVersion,
		"srh": tok.requestHeaders, "srq": tok.requestQuery,
	} {
		if v != "" {
			q.Set(name, v)
		}
	}
	return q.Encode()
}

// sasDoHeaders is sasDo with headers on the request, which is the half a
// signed-header set needs.
func sasDoHeaders(h *Handler, method, path, query, body string,
	hdrs map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path+"?"+query, strings.NewReader(body))
	if method == http.MethodPut {
		req.Header.Set("x-ms-blob-type", "BlockBlob")
	}
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	return rec
}
