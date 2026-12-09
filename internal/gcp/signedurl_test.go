package gcp

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"
)

// GOOG4 signed URLs.
//
// The canonical request and string-to-sign here are not written from the
// documentation: they were reproduced byte for byte against a URL
// `gcloud storage sign-url` produced with a Nimbus-ISSUED service-account
// key, before any of this existed. `signGOOG4` below is that measurement,
// so a change to the server that broke a real client's URL breaks these
// too.

// signGOOG4 signs a URL the way gcloud does. The parameter names are
// LOWER-CASED, as gcloud emits them -- the documentation capitalises
// them, and matching on the documented spelling would reject every real
// URL.
func signGOOG4(t *testing.T, kf keyFile, bucket, object, method string,
	issued time.Time, expires int, extra url.Values) url.Values {
	t.Helper()
	return signGOOG4WithHeaders(t, kf, bucket, object, method, issued, expires, extra,
		[]string{"host:" + bucket + ".storage.googleapis.com"})
}

// signGOOG4WithHeaders is signGOOG4 over an arbitrary signed-header set.
// `hdrs` is the canonical header BLOCK, one "name:value" per line in the
// order the signer sorted them, and the signed-header LIST is derived
// from it -- which is what a real signer does, and what makes a URL
// signed over more than `host` expressible here at all.
func signGOOG4WithHeaders(t *testing.T, kf keyFile, bucket, object, method string,
	issued time.Time, expires int, extra url.Values, hdrs []string) url.Values {
	t.Helper()

	names := make([]string, 0, len(hdrs))
	for _, line := range hdrs {
		names = append(names, line[:strings.Index(line, ":")])
	}
	signedHeaders := strings.Join(names, ";")

	q := url.Values{}
	q.Set("x-goog-algorithm", goog4Algorithm)
	scope := issued.UTC().Format("20060102") + "/us/storage/goog4_request"
	q.Set("x-goog-credential", kf.ClientEmail+"/"+scope)
	q.Set("x-goog-date", issued.UTC().Format("20060102T150405Z"))
	q.Set("x-goog-expires", fmt.Sprint(expires))
	q.Set("x-goog-signedheaders", signedHeaders)
	for name, values := range extra {
		q[name] = values
	}

	qnames := make([]string, 0, len(q))
	for name := range q {
		qnames = append(qnames, name)
	}
	sort.Strings(qnames)
	pairs := make([]string, 0, len(qnames))
	for _, name := range qnames {
		pairs = append(pairs, goog4Escape(name)+"="+goog4Escape(q.Get(name)))
	}
	canonical := strings.Join([]string{
		method,
		"/" + object,
		strings.Join(pairs, "&"),
		strings.Join(hdrs, "\n"),
		"",
		signedHeaders,
		"UNSIGNED-PAYLOAD",
	}, "\n")
	sts := strings.Join([]string{
		goog4Algorithm,
		q.Get("x-goog-date"),
		scope,
		fmt.Sprintf("%x", sha256.Sum256([]byte(canonical))),
	}, "\n")

	block, _ := pem.Decode([]byte(kf.PrivateKey))
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(sts))
	sig, err := rsa.SignPKCS1v15(rand.Reader, parsed.(*rsa.PrivateKey), crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	// HEX, where an Azure SAS's signature is base64.
	q.Set("x-goog-signature", hex.EncodeToString(sig))
	return q
}

// signedServer gives a bucket, an object and a service-account key.
func signedServer(t *testing.T) (*Server, keyFile) {
	t.Helper()
	s := newTestServer(t)
	kf := makeKey(t, s, "signer")
	must(t, s, http.MethodPost, "/storage/v1/b?project=nimbus-local", `{"name":"demo"}`)
	must(t, s, http.MethodPost,
		"/upload/storage/v1/b/demo/o?uploadType=media&name=hello.txt", "signed bytes")
	return s, kf
}

// getSigned fetches the path-style address a signed URL converts to: the
// bucket moves from the hostname into the path, the way
// `s3_use_path_style` does for AWS.
func getSigned(t *testing.T, s *Server, bucket, object string, q url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/"+bucket+"/"+object+"?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestASignedURLServesTheObject(t *testing.T) {
	s, kf := signedServer(t)
	q := signGOOG4(t, kf, "demo", "hello.txt", http.MethodGet, time.Now(), 3600, nil)

	rec := getSigned(t, s, "demo", "hello.txt", q)
	if rec.Code != 200 {
		t.Fatalf("a valid signed URL was refused: %d %s", rec.Code, rec.Body)
	}
	if rec.Body.String() != "signed bytes" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

// The signature is what scopes the URL, so every way of altering what it
// covers must be refused. Nimbus can check this at all only because it
// ISSUED the key -- an S3 presigned URL is HMAC'd with a secret it does
// not hold, so only the expiry is enforceable there.
func TestASignedURLIsRefusedWhenAnythingItCoversChanges(t *testing.T) {
	s, kf := signedServer(t)
	must(t, s, http.MethodPost,
		"/upload/storage/v1/b/demo/o?uploadType=media&name=other.txt", "not this one")

	good := signGOOG4(t, kf, "demo", "hello.txt", http.MethodGet, time.Now(), 3600, nil)

	// A different object: the path is signed, so the same URL cannot be
	// pointed at a neighbour.
	if rec := getSigned(t, s, "demo", "other.txt", good); rec.Code != 403 {
		t.Errorf("a URL signed for hello.txt served other.txt: %d", rec.Code)
	}

	// One character of the signature -- CHANGED, not set to a constant.
	// The first version of this wrote a literal "0" over the first hex
	// digit, which is a no-op whenever the signature already begins with
	// one: a fresh key per run made that a 1-in-16 flake that passed
	// locally every time and failed on CI. A test that sometimes asserts
	// nothing is worse than no test, because the pass is what you see.
	tampered := url.Values{}
	for k, v := range good {
		tampered[k] = v
	}
	sig := tampered.Get("x-goog-signature")
	flipped := "0"
	if sig[0] == '0' {
		flipped = "1"
	}
	tampered.Set("x-goog-signature", flipped+sig[1:])
	if tampered.Get("x-goog-signature") == sig {
		t.Fatal("the tampered signature is identical to the original")
	}
	rec := getSigned(t, s, "demo", "hello.txt", tampered)
	if rec.Code != 403 {
		t.Errorf("a tampered signature was accepted: %d", rec.Code)
	}
	// The refusal quotes the string-to-sign, as a Shared Key failure does
	// on the Azure side: it holds the method, the resource and the
	// expiry, and never the key.
	if !strings.Contains(rec.Body.String(), goog4Algorithm) {
		t.Errorf("the refusal does not quote the string to sign:\n%s", rec.Body)
	}

	// An ADDED parameter, which is the trap: the canonical query is every
	// parameter except the signature, so appending `alt=media` -- the one
	// a JSON-API caller would reach for -- invalidates it, in real GCS
	// too.
	added := url.Values{}
	for k, v := range good {
		added[k] = v
	}
	added.Set("alt", "media")
	if rec := getSigned(t, s, "demo", "hello.txt", added); rec.Code != 403 {
		t.Errorf("adding alt=media did not invalidate the signature: %d", rec.Code)
	}
}

// An expiry is a start time and a DURATION, where an S3 SigV2 URL carries
// one absolute unix time. Two clouds, two shapes.
func TestASignedURLsExpiryIsEnforced(t *testing.T) {
	s, kf := signedServer(t)

	// Issued two hours ago with a one-hour life.
	stale := signGOOG4(t, kf, "demo", "hello.txt", http.MethodGet,
		time.Now().Add(-2*time.Hour), 3600, nil)
	rec := getSigned(t, s, "demo", "hello.txt", stale)
	if rec.Code != 403 {
		t.Fatalf("an expired signed URL was served: %d", rec.Code)
	}
	// The message says WHEN, because "403" alone sends people to look at
	// permissions.
	if !strings.Contains(rec.Body.String(), "expired at") {
		t.Errorf("the refusal does not say when it expired:\n%s", rec.Body)
	}

	// An unreadable expiry is REFUSED rather than treated as absent:
	// treating it as "no expiry" turns a typo into a URL that never dies.
	broken := signGOOG4(t, kf, "demo", "hello.txt", http.MethodGet, time.Now(), 3600,
		url.Values{"x-goog-expires": {"soon"}})
	rec = getSigned(t, s, "demo", "hello.txt", broken)
	if rec.Code != 403 {
		t.Fatalf("an unreadable expiry was waved through: %d", rec.Code)
	}
	// The STATUS alone does not pin this, and asserting only the status is
	// how the first version of this test passed with the guard deleted: an
	// unreadable `x-goog-expires` parses as zero, so the deadline lands on
	// the issuing instant and the URL reads as expired a microsecond
	// later -- refused for the right status and the wrong reason. The
	// message is what says the value could not be read.
	if !strings.Contains(rec.Body.String(), "is not a number of seconds") {
		t.Errorf("the refusal does not blame the unreadable expiry:\n%s", rec.Body)
	}

	// Google's own ceiling is seven days.
	tooLong := signGOOG4(t, kf, "demo", "hello.txt", http.MethodGet, time.Now(), 8*24*3600, nil)
	if rec := getSigned(t, s, "demo", "hello.txt", tooLong); rec.Code != 403 {
		t.Errorf("an expiry beyond seven days was accepted: %d", rec.Code)
	}
}

// Signed by a key Nimbus never issued. This is the whole reason the
// signature can be checked here, so it is the assertion that matters
// most.
func TestAURLSignedByAnotherKeyIsRefused(t *testing.T) {
	s, kf := signedServer(t)

	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(other)
	if err != nil {
		t.Fatal(err)
	}
	forged := kf // same account, same email
	forged.PrivateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	q := signGOOG4(t, forged, "demo", "hello.txt", http.MethodGet, time.Now(), 3600, nil)
	if rec := getSigned(t, s, "demo", "hello.txt", q); rec.Code != 403 {
		t.Errorf("a URL signed by a key Nimbus never issued was served: %d", rec.Code)
	}
}

// An UNSIGNED request to the same path must not be read as a signed
// download -- that bare `/{bucket}/{object}` shape is only unambiguous
// because the signature is there. A bucket called `v1` would otherwise
// shadow the IAM API.
func TestAnUnsignedRequestIsNotASignedDownload(t *testing.T) {
	s, _ := signedServer(t)

	if looksSignedDownload(httptest.NewRequest(http.MethodGet, "/demo/hello.txt", nil)) {
		t.Error("an unsigned path was taken for a signed download")
	}
	// And the API still answers normally for a bucket whose name collides
	// with a prefix.
	req := httptest.NewRequest(http.MethodGet, "/v1/projects/nimbus-local/serviceAccounts", nil)
	req.Header.Set("Authorization", "Bearer nimbus")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Errorf("an ordinary API call was swallowed by the signed-download route: %d %s",
			rec.Code, rec.Body)
	}
}

// A service account with no key cannot have signed anything, and says so
// rather than reporting a signature mismatch -- which would send somebody
// to check the wrong thing.
func TestAnAccountWithNoKeyCannotHaveSigned(t *testing.T) {
	s, kf := signedServer(t)
	must(t, s, http.MethodPost, "/v1/projects/nimbus-local/serviceAccounts",
		`{"accountId":"keyless","serviceAccount":{}}`)

	keyless := kf
	keyless.ClientEmail = s.serviceAccountEmail("keyless")
	q := signGOOG4(t, keyless, "demo", "hello.txt", http.MethodGet, time.Now(), 3600, nil)

	rec := getSigned(t, s, "demo", "hello.txt", q)
	if rec.Code != 403 {
		t.Fatalf("a URL from a keyless account was served: %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "has no key") {
		t.Errorf("the refusal blames the signature rather than the missing key:\n%s", rec.Body)
	}
}

// A signed URL carries no `kid` -- unlike the JWT-bearer assertion, whose
// key is named in its header -- so the key that signed it can only be
// found by trying them. An account whose key has been rotated holds two,
// which is an ordinary state and not an edge case.
func TestAURLSignedWithASecondKeyVerifies(t *testing.T) {
	s, first := signedServer(t)

	// A second key on the SAME account.
	doc := must(t, s, http.MethodPost,
		"/v1/projects/nimbus-local/serviceAccounts/"+first.ClientEmail+"/keys", `{}`)
	raw, err := base64.StdEncoding.DecodeString(doc["privateKeyData"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var second keyFile
	if err := json.Unmarshal(raw, &second); err != nil {
		t.Fatal(err)
	}
	if second.PrivateKey == first.PrivateKey {
		t.Fatal("the second key is the first one")
	}

	q := signGOOG4(t, second, "demo", "hello.txt", http.MethodGet, time.Now(), 3600, nil)
	if rec := getSigned(t, s, "demo", "hello.txt", q); rec.Code != 200 {
		t.Errorf("a URL signed with the account's second key was refused: %d %s",
			rec.Code, rec.Body)
	}
}
