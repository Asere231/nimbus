package storage

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A HEAD that fails must not advertise a body length it cannot send.
//
// Measured against the real Azure Functions host, which is the client that
// found this: its timer-trigger listener HEADs a blob that does not exist
// yet, and the .NET storage SDK then reads the error DETAILS out of the
// body. Go suppresses a body on HEAD, correctly, but still computes the
// Content-Length the handler's write would have produced -- so the response
// said 140 bytes and sent none, the SDK's
// `StorageRequestFailedDetailsParser` found no XML, and the whole thing came
// out as:
//
//	The listener for function 'Functions.ticker' was unable to start.
//	 ---> System.Xml.XmlException: Root element is missing.
//
// which names neither HEAD, nor storage, nor the blob. RFC 9110 says a HEAD
// response SHOULD carry the Content-Length a GET would, so Nimbus was
// arguably the more correct of the two -- and this project's rule is that
// real clients are the spec, not the RFC. Real Azure's HEAD errors are
// evidently tolerable to the SDK; ours were not.
//
// The fix is at Serve, the one place every service passes through, rather
// than in each of the seventy-odd WriteError callers.
func TestAFailedHeadAdvertisesNoBodyLength(t *testing.T) {
	// A REAL server, not a ResponseRecorder: the recorder does not suppress
	// a HEAD body, so it cannot show what a client sees. net/http drops the
	// body and keeps the Content-Length it computed, which is the whole
	// defect -- a test against the recorder would have asserted the
	// recorder's behaviour and passed either way.
	h, acct, srv := newServerWithAccount(t)
	defer srv.Close()

	for _, path := range []string{
		"/azure-webjobs-hosts/timers/host/ticker/status", // a blob
		"/azure-webjobs-hosts?restype=container",         // a container
	} {
		req, err := http.NewRequest(http.MethodHead, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = acct + ".blob.storage.nimbus.localhost:4701"
		signSharedKey(t, h, req, acct)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()

		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("HEAD %s = %d, want 404", path, res.StatusCode)
		}
		if res.ContentLength > 0 {
			t.Errorf("HEAD %s advertised Content-Length %d with no body; the .NET "+
				"storage SDK reads the error details out of that body and throws "+
				"XmlException: Root element is missing when they are not there",
				path, res.ContentLength)
		}
		if len(body) != 0 {
			t.Errorf("HEAD %s sent a %d-byte body; a HEAD response has none",
				path, len(body))
		}
		// The reason still has to be readable somewhere, or the fix trades
		// an unparseable error for a silent one. Azure puts it in a header
		// precisely because a HEAD cannot carry it in the body.
		if res.Header.Get("x-ms-error-code") == "" {
			t.Errorf("HEAD %s lost its error code; with no body, the header is "+
				"the only place the reason can be read", path)
		}
	}
}

// A GET's error still carries its XML body, which is what the SDKs parse
// everywhere else. The HEAD fix must not reach it.
func TestAFailedGetStillCarriesItsXmlBody(t *testing.T) {
	h, acct := newHandlerWithAccount(t)
	req := httptest.NewRequest(http.MethodGet, "/azure-webjobs-hosts/timers/x/status", nil)
	req.Host = acct + ".blob.storage.nimbus.localhost:4701"
	signSharedKey(t, h, req, acct)
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: acct, Service: ServiceBlob})

	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET = %d, want 404", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"<Error>", "<Code>", "<Message>"} {
		if !strings.Contains(body, want) {
			t.Errorf("a failed GET is missing %s: %q", want, body)
		}
	}
}

// newHandlerWithAccount is an account with Shared Key auth available, so
// these tests take the same path the Functions host does rather than the
// anonymous one -- which M22 refuses for its own reasons and would reach a
// different WriteError.
func newHandlerWithAccount(t *testing.T) (*Handler, string) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stfnjobs")
	return NewHandler(store), a.Name
}

// newServerWithAccount puts the handler behind a real net/http server.
func newServerWithAccount(t *testing.T) (*Handler, string, *httptest.Server) {
	t.Helper()
	h, acct := newHandlerWithAccount(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.Serve(w, r, Target{Account: acct, Service: ServiceBlob})
	}))
	return h, acct, srv
}

// signSharedKey signs a request as a real SDK does, so Serve reaches the
// handler rather than refusing at the credential.
func signSharedKey(t *testing.T, h *Handler, req *http.Request, account string) {
	t.Helper()
	a := h.store.Account(account)
	if a == nil {
		t.Fatalf("no account %q", account)
	}
	req.Header.Set("x-ms-date", time.Now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", APIVersion)
	sig, err := Sign(a.Keys[0], StringToSign(req, account, ServiceBlob, false))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "SharedKey "+account+":"+sig)
}

// A SUCCESSFUL blob HEAD is Get Blob Properties, and the SDK reads the
// blob's SIZE out of its Content-Length -- so the fix above must not reach
// it.
//
// This is the regression the first version of that fix really had: it set
// Content-Length to "0" on every HEAD, which is right for an error body
// nobody receives and wrong for a length the handler set deliberately. Get
// Blob Properties goes through the same getBlob a GET does, where the
// length describes the blob rather than the response, so zeroing it would
// have reported every blob in the account as empty -- and nothing would
// have failed, because a HEAD legitimately sends no bytes to disagree with
// it. The narrow rule is "a HEAD must not advertise a length that came from
// a discarded body", not "a HEAD has no length".
func TestASuccessfulHeadStillReportsTheBlobSize(t *testing.T) {
	h, acct, srv := newServerWithAccount(t)
	defer srv.Close()

	content := []byte("hello from a timer status blob")
	a := h.store.Account(acct)
	c, created := a.CreateContainer("azure-webjobs-hosts", nil, "")
	if !created {
		t.Fatal("the container already existed")
	}
	c.PutBlob(&Blob{Name: "timers/host/ticker/status", Content: content})

	req, err := http.NewRequest(http.MethodHead,
		srv.URL+"/azure-webjobs-hosts/timers/host/ticker/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = acct + ".blob.storage.nimbus.localhost:4701"
	signSharedKey(t, h, req, acct)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("HEAD of an existing blob = %d, want 200", res.StatusCode)
	}
	if res.ContentLength != int64(len(content)) {
		t.Errorf("Get Blob Properties reported Content-Length %d, want %d: "+
			"that header is where the SDK reads the blob's size, so a zero "+
			"reports the blob as empty", res.ContentLength, len(content))
	}
	if len(body) != 0 {
		t.Errorf("a HEAD sent a %d-byte body", len(body))
	}
}
