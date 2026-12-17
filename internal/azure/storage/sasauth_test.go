package storage

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// These tests drive a SAS through Serve, which is the one place every storage
// request passes, so they assert the DECISION rather than the layout.
//
// They sign with the account's own key through stringToSign, which means they
// cannot catch a layout error -- deliberately. TestARealClientsSASVerifies is
// what pins the layout, against signatures az computed; these are about what
// happens once a signature is good, and building the token any other way would
// make every one of them a signature test as well.

const sasFar = "2099-01-01T00:00:00Z"

// sasQuery builds a signed SAS query string the way a client would.
func sasQuery(t *testing.T, a *Account, tok *sasToken, kind sasKind, container, blob string) string {
	t.Helper()
	if tok.version == "" {
		tok.version = "2026-04-06"
	}
	sts, _ := tok.stringToSign(kind, a.Name, ServiceBlob, container, blob)
	sig, err := Sign(a.Keys[0], sts)
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"sv": {tok.version}, "sig": {sig}}
	for k, v := range map[string]string{
		"sp": tok.perms, "se": tok.expiry, "st": tok.start, "sip": tok.ip, "spr": tok.protocol,
		"sr": tok.resource, "ss": tok.services, "srt": tok.resTypes,
		"si": tok.identifier,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return q.Encode()
}

// sasFixture is an account with one container holding one blob.
func sasFixtureStore(t *testing.T) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	c, ok := a.CreateContainer("docs", nil, "")
	if !ok {
		t.Fatal("could not create the container")
	}
	if _, ok := a.CreateContainer("other", nil, ""); !ok {
		t.Fatal("could not create the second container")
	}
	c.PutBlob(&Blob{Name: "hello.txt", Content: []byte("HELLO")})
	return NewHandler(store), a
}

func sasDo(h *Handler, method, path, query string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path+"?"+query, strings.NewReader(body))
	if method == http.MethodPut {
		req.Header.Set("x-ms-blob-type", "BlockBlob")
	}
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	return rec
}

// A read-only SAS reads and cannot write, and the refusal names the letter.
//
// This is the milestone's stated purpose: a SAS that grants exactly what it
// says, so it can be used to TEST that permissions are wired correctly.
func TestAReadOnlySASCannotWrite(t *testing.T) {
	h, a := sasFixtureStore(t)
	tok := &sasToken{perms: "r", expiry: sasFar, resource: "c"}
	q := sasQuery(t, a, tok, sasService, "docs", "")

	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 200 {
		t.Errorf("read with sp=r answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	rec := sasDo(h, http.MethodPut, "/docs/new.txt", q, "NOPE")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("write with sp=r answered %d, want 403: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// The body is XML, so a quoted value arrives escaped -- assert the
	// substance rather than the quoting.
	for _, want := range []string{"AuthorizationPermissionMismatch", "put blob", "sp=", "w (write)", "c (create)"} {
		if !strings.Contains(body, want) {
			t.Errorf("refusal does not mention %q: %s", want, body)
		}
	}
	// And nothing was written.
	if b := a.Container("docs").Blob("new.txt"); b != nil {
		t.Error("the refused PUT created the blob anyway")
	}
}

// An expired SAS is refused and the message says WHEN it expired.
//
// "403" on its own sends people to look at their permissions, which is the one
// thing that is not wrong.
func TestAnExpiredSASIsRefusedWithItsExpiry(t *testing.T) {
	h, a := sasFixtureStore(t)
	past := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	tok := &sasToken{perms: "r", expiry: past, resource: "c"}
	q := sasQuery(t, a, tok, sasService, "docs", "")

	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expired SAS answered %d, want 403", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "expired at") || !strings.Contains(body, past[:13]) {
		t.Errorf("refusal does not quote the expiry (%s): %s", past, body)
	}
}

// A SAS whose start time has not arrived is refused too.
func TestASASIsRefusedBeforeItsStartTime(t *testing.T) {
	h, a := sasFixtureStore(t)
	future := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	tok := &sasToken{perms: "r", expiry: sasFar, start: future, resource: "c"}
	q := sasQuery(t, a, tok, sasService, "docs", "")

	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "not valid until") {
		t.Errorf("a SAS used before st answered %d: %s", rec.Code, rec.Body.String())
	}
}

// A SAS for one container cannot read another.
//
// The container is part of the signed resource, so this is enforced by the
// signature rather than by a separate comparison -- which is the stronger
// guarantee, because no amount of permission juggling can widen it.
func TestASASForOneContainerCannotReadAnother(t *testing.T) {
	h, a := sasFixtureStore(t)
	other := a.Container("other")
	other.PutBlob(&Blob{Name: "secret.txt", Content: []byte("SECRET")})

	tok := &sasToken{perms: "rl", expiry: sasFar, resource: "c"}
	q := sasQuery(t, a, tok, sasService, "docs", "")

	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 200 {
		t.Fatalf("the SAS does not work on its own container: %d %s", rec.Code, rec.Body.String())
	}
	rec := sasDo(h, http.MethodGet, "/other/secret.txt", q, "")
	if rec.Code != http.StatusForbidden {
		t.Errorf("a SAS for container docs read container other: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "SECRET") {
		t.Error("the refused read returned the blob's content")
	}
}

// A blob-scoped SAS cannot do container-level things, and says so as a SCOPE
// error rather than a signature one.
func TestABlobScopedSASCannotListTheContainer(t *testing.T) {
	h, a := sasFixtureStore(t)
	tok := &sasToken{perms: "rl", expiry: sasFar, resource: "b"}
	q := sasQuery(t, a, tok, sasService, "docs", "hello.txt")

	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 200 {
		t.Fatalf("sr=b could not read its own blob: %d %s", rec.Code, rec.Body.String())
	}
	rec := sasDo(h, http.MethodGet, "/docs", q+"&restype=container&comp=list", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("sr=b listed the container: %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "AuthorizationResourceTypeMismatch") || !strings.Contains(body, "single blob") {
		t.Errorf("refusal blames the wrong thing; a scope error must not read as a signature error: %s", body)
	}
}

// An account SAS is checked against ss and srt.
func TestAnAccountSASIsCheckedAgainstItsServicesAndResourceTypes(t *testing.T) {
	h, a := sasFixtureStore(t)

	// ss=q covers the queue service, not blob.
	tok := &sasToken{perms: "rl", expiry: sasFar, services: "q", resTypes: "sco"}
	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", sasQuery(t, a, tok, sasAccount, "", ""), "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "AuthorizationServiceMismatch") {
		t.Errorf("an account SAS for ss=q read a blob: %d %s", rec.Code, rec.Body.String())
	}

	// srt=o is object level only, so a container listing is out of scope.
	tok = &sasToken{perms: "rl", expiry: sasFar, services: "b", resTypes: "o"}
	q := sasQuery(t, a, tok, sasAccount, "", "")
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", q, ""); rec.Code != 200 {
		t.Errorf("srt=o could not read a blob: %d %s", rec.Code, rec.Body.String())
	}
	rec = sasDo(h, http.MethodGet, "/docs", q+"&restype=container&comp=list", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "AuthorizationResourceTypeMismatch") {
		t.Errorf("srt=o listed a container: %d %s", rec.Code, rec.Body.String())
	}

	// srt=sco with the right permissions does work, so the refusals above are
	// about scope and not about something else being broken.
	tok = &sasToken{perms: "rl", expiry: sasFar, services: "b", resTypes: "sco"}
	q = sasQuery(t, a, tok, sasAccount, "", "")
	if rec := sasDo(h, http.MethodGet, "/docs", q+"&restype=container&comp=list", ""); rec.Code != 200 {
		t.Errorf("a full account SAS could not list a container: %d %s", rec.Code, rec.Body.String())
	}
}

// spr and sip are enforced, because both are answerable from the request.
func TestSASProtocolAndSourceIPAreEnforced(t *testing.T) {
	h, a := sasFixtureStore(t)

	// httptest requests are not TLS, so a token demanding https is refused --
	// truthfully, which is the point. The AWS aws:SecureTransport note says
	// the same thing: answer it honestly even when the answer is awkward.
	tok := &sasToken{perms: "r", expiry: sasFar, resource: "c", protocol: "https"}
	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", sasQuery(t, a, tok, sasService, "docs", ""), "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "AuthorizationProtocolMismatch") {
		t.Errorf("spr=https was not enforced over plain HTTP: %d %s", rec.Code, rec.Body.String())
	}

	// A token allowing both protocols works.
	tok = &sasToken{perms: "r", expiry: sasFar, resource: "c", protocol: "https,http"}
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", sasQuery(t, a, tok, sasService, "docs", ""), ""); rec.Code != 200 {
		t.Errorf("spr=https,http was refused over http: %d %s", rec.Code, rec.Body.String())
	}

	// httptest's RemoteAddr is 192.0.2.1, so a token bound elsewhere fails.
	tok = &sasToken{perms: "r", expiry: sasFar, resource: "c", ip: "203.0.113.7"}
	rec = sasDo(h, http.MethodGet, "/docs/hello.txt", sasQuery(t, a, tok, sasService, "docs", ""), "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "AuthorizationSourceIPMismatch") {
		t.Errorf("sip was not enforced: %d %s", rec.Code, rec.Body.String())
	}

	// And a range that contains the caller is allowed.
	tok = &sasToken{perms: "r", expiry: sasFar, resource: "c", ip: "192.0.2.0-192.0.2.255"}
	if rec := sasDo(h, http.MethodGet, "/docs/hello.txt", sasQuery(t, a, tok, sasService, "docs", ""), ""); rec.Code != 200 {
		t.Errorf("a sip range containing the caller was refused: %d %s", rec.Code, rec.Body.String())
	}
}

// Shared Key is untouched: it is the control that proves a SAS regression is a
// SAS regression.
func TestSharedKeyStillWorksAlongsideSASEnforcement(t *testing.T) {
	h, a := sasFixtureStore(t)
	req := httptest.NewRequest(http.MethodGet, "/docs/hello.txt", nil)
	req.Header.Set("x-ms-date", time.Now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", "2025-05-05")
	req.Header.Set("Date", req.Header.Get("x-ms-date"))
	sig, err := Sign(a.Keys[0], StringToSign(req, a.Name, ServiceBlob, false))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "SharedKey "+a.Name+":"+sig)
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	if rec.Code != 200 || rec.Body.String() != "HELLO" {
		t.Errorf("Shared Key read answered %d %q", rec.Code, rec.Body.String())
	}
}

// Every case the blob routers handle must be classifiable for a SAS.
//
// The classifier MIRRORS serveBlob, containerOp and blobOp, and a classifier
// that disagrees with its router authorizes one thing and serves another. This
// walks the operations those switches accept and fails if any of them is
// unknown here -- so adding a case to the router without adding one here is a
// test failure rather than a refused apply.
func TestEveryBlobOperationIsClassifiableForASAS(t *testing.T) {
	cases := []struct {
		method, path, query string
		wantPerms           string
		wantLevel           byte
	}{
		{"GET", "/", "restype=service&comp=properties", "r", 's'},
		{"PUT", "/", "restype=service&comp=properties", "w", 's'},
		{"GET", "/", "comp=list", "l", 's'},
		// "Create Container | Blob (b) | Container (c) | Create(c) or
		// Write (w)" -- `c` alone until 2026-12-16, which refused an
		// account SAS minted with --permissions w.
		{"PUT", "/docs", "restype=container", "cw", 'c'},
		// Classified 2026-12-16. Microsoft's service-SAS list says
		// "Containers can't be leased"; the account-SAS page gives
		// "Lease Container | Blob (b) | Container (c) | Write (w) or
		// Delete (d)". Unclassified before, so it was refused to both.
		// A lease's letters are per ACTION -- see leasePerms. With no
		// x-ms-lease-action header this row gets the strict "w".
		{"PUT", "/docs", "restype=container&comp=lease", "w", 'c'},
		{"PUT", "/docs", "restype=container&comp=metadata", "w", 'c'},
		{"PUT", "/docs", "restype=container&comp=acl", "w", 'c'},
		{"DELETE", "/docs", "restype=container", "d", 'c'},
		{"GET", "/docs", "restype=container&comp=list", "l", 'c'},
		{"GET", "/docs", "restype=container", "r", 'c'},
		{"GET", "/docs", "restype=container&comp=metadata", "r", 'c'},
		{"GET", "/docs", "restype=container&comp=acl", "r", 'c'},
		{"PUT", "/docs/x.txt", "", "wc", 'o'},
		// "Put Block (create new block blob) | Create (c) or Write (w)"
		// and "(overwrite existing block blob) | Write (w)" on their own
		// pages, Put Block List the same. `a` was carried here on the
		// strength of a claim no page makes; see the classifier.
		{"PUT", "/docs/x.txt", "comp=block&blockid=AA", "wc", 'o'},
		{"PUT", "/docs/x.txt", "comp=blocklist", "wc", 'o'},
		{"PUT", "/docs/x.txt", "comp=lease", "w", 'o'},
		{"PUT", "/docs/x.txt", "comp=metadata", "w", 'o'},
		{"PUT", "/docs/x.txt", "comp=properties", "w", 'o'},
		{"GET", "/docs/x.txt", "", "r", 'o'},
		{"HEAD", "/docs/x.txt", "", "r", 'o'},
		{"GET", "/docs/x.txt", "comp=blocklist", "r", 'o'},
		{"DELETE", "/docs/x.txt", "", "d", 'o'},
		// Added 2026-12-15 with the operations themselves. Until they
		// were classified a SAS could not reach them at ALL -- the
		// classifier fails closed, so each answered "Nimbus cannot
		// classify this operation for a SAS", which is the right
		// direction and still a refusal of something a token should be
		// able to do. The same shape as armAction refusing a new ARM
		// target kind to everybody.
		{"PUT", "/docs/x.txt", "comp=tier", "w", 'o'},
		{"PUT", "/docs/x.txt", "comp=tags", "t", 'o'},
		{"GET", "/docs/x.txt", "comp=tags", "t", 'o'},
		// Find Blobs by Tags, both routes. The container-level one is not
		// in Microsoft's REST page; both real clients send it.
		{"GET", "/", "comp=blobs&where=x", "f", 's'},
		{"GET", "/docs", "restype=container&comp=blobs&where=x", "f", 'c'},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, c.path+"?"+c.query, nil)
		container, blob := splitBlobPath(req.URL.Path)
		op, ok := blobSASOperation(req, container, blob)
		if !ok {
			t.Errorf("%s %s?%s is served by the router and cannot be classified for a SAS",
				c.method, c.path, c.query)
			continue
		}
		if op.perms != c.wantPerms {
			t.Errorf("%s %s?%s needs %q, classifier says %q", c.method, c.path, c.query, c.wantPerms, op.perms)
		}
		if op.level != c.wantLevel {
			t.Errorf("%s %s?%s is %c-level, classifier says %c", c.method, c.path, c.query, c.wantLevel, op.level)
		}
	}
}

// An operation the classifier cannot place is REFUSED, not waved through.
//
// The tempting failure is to treat an unclassified request as permitted, which
// turns every gap in the classifier into a permission nobody granted -- the
// FilterExpression rule, which this project has paid for in four subsystems.
func TestAnUnclassifiableOperationIsRefused(t *testing.T) {
	h, a := sasFixtureStore(t)
	tok := &sasToken{perms: "rwdlac", expiry: sasFar, resource: "c"}
	q := sasQuery(t, a, tok, sasService, "docs", "")

	// A verb no blob router handles, with a SAS granting every letter there is.
	rec := sasDo(h, http.MethodPatch, "/docs/hello.txt", q, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an unclassifiable operation answered %d with an all-permissions SAS, want 403", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "cannot classify") || !strings.Contains(body, "PATCH") {
		t.Errorf("the refusal does not name the request it could not classify: %s", body)
	}
}

// A SAS is refused for the FILE service, and the reason is that there is
// nothing to authorize: Nimbus serves the file service's properties
// document and answers 501 for every other file operation, so a classifier
// would be deciding about operations that do not exist. Measured on
// 2026-12-15 and recorded rather than guessed at.
//
// Queue and table were in this test until the same day, under the heading
// "services whose layout has never been measured". Both layouts are
// measured now -- byte for byte against two independent clients each --
// and both are served, so a test asserting they are refused would be a
// test asserting that a working feature does not work.
func TestASASIsRefusedForTheFileService(t *testing.T) {
	h, a := sasFixtureStore(t)
	tok := &sasToken{perms: "r", expiry: sasFar, services: "bqtf", resTypes: "sco"}
	q := sasQuery(t, a, tok, sasAccount, "", "")
	req := httptest.NewRequest(http.MethodGet, "/share1/file.txt?"+q, nil)
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceFile})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a SAS was accepted for the file service, which Nimbus does not serve: %d %s",
			rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "does not serve") {
		t.Errorf("the refusal does not say the service is unserved: %s", body)
	}
	if !strings.Contains(body, "queue and table") {
		t.Errorf("the refusal does not say which services ARE enforced: %s", body)
	}
}

// --- anonymous access -------------------------------------------------------

// anonDo makes an unauthenticated request through Serve.
func anonDo(h *Handler, method, path, query string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path+"?"+query, nil)
	if method == http.MethodPut {
		req.Header.Set("x-ms-blob-type", "BlockBlob")
	}
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	return rec
}

// A container's public access level DECIDES, which it never did before.
//
// PublicAccess was stored, persisted, listed and echoed back as
// x-ms-blob-public-access, and read in no decision anywhere -- so every
// anonymous request to a private container was served. The Azure twin of the
// AWS bug where an unsigned request resolved to the unrestricted account root.
func TestAContainersPublicAccessLevelDecides(t *testing.T) {
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	for name, access := range map[string]string{"priv": "", "blobs": "blob", "full": "container"} {
		c, ok := a.CreateContainer(name, nil, access)
		if !ok {
			t.Fatalf("could not create container %s", name)
		}
		c.PutBlob(&Blob{Name: "x.txt", Content: []byte("CONTENT-" + name)})
	}
	h := NewHandler(store)

	cases := []struct {
		name, container, method, path, query string
		wantCode                             int
		why                                  string
	}{
		{"private container, read a blob", "priv", "GET", "/priv/x.txt", "", 404,
			"a private container must not serve an anonymous read"},
		{"private container, list", "priv", "GET", "/priv", "restype=container&comp=list", 404,
			"a private container must not be listable anonymously"},
		{"blob-level access, read a blob", "blobs", "GET", "/blobs/x.txt", "", 200,
			"public access \"blob\" is exactly this"},
		{"blob-level access, list", "blobs", "GET", "/blobs", "restype=container&comp=list", 403,
			"public access \"blob\" must NOT allow listing -- that is what \"container\" adds"},
		{"container-level access, read a blob", "full", "GET", "/full/x.txt", "", 200,
			"public access \"container\" includes reads"},
		{"container-level access, list", "full", "GET", "/full", "restype=container&comp=list", 200,
			"public access \"container\" is what allows listing"},
		{"public container, write", "full", "PUT", "/full/new.txt", "", 403,
			"anonymous is read-only whatever the access level says"},
		{"public container, delete", "full", "DELETE", "/full/x.txt", "", 403,
			"anonymous is read-only whatever the access level says"},
		{"account-level list containers", "", "GET", "/", "comp=list", 403,
			"there is no container to carry an access level, so this is never anonymous"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := anonDo(h, c.method, c.path, c.query)
			if rec.Code != c.wantCode {
				t.Errorf("answered %d, want %d -- %s\n%s", rec.Code, c.wantCode, c.why, rec.Body.String())
			}
		})
	}

	// The content really came back for the cases that should serve it, so the
	// 200s above are reads and not empty successes.
	if body := anonDo(h, "GET", "/blobs/x.txt", "").Body.String(); body != "CONTENT-blobs" {
		t.Errorf("anonymous read of a public blob returned %q", body)
	}
	// And nothing was written by the refused write.
	if b := a.Container("full").Blob("new.txt"); b != nil {
		t.Error("a refused anonymous PUT created the blob anyway")
	}
}

// A private container and an absent one answer IDENTICALLY.
//
// Azure will not tell an unauthenticated caller that a container exists but is
// private, because the difference is itself information: a distinguishable
// refusal lets anyone enumerate container names. So both are 404
// ResourceNotFound and neither names the container.
func TestAPrivateContainerIsIndistinguishableFromAnAbsentOne(t *testing.T) {
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	c, _ := a.CreateContainer("exists-but-private", nil, "")
	c.PutBlob(&Blob{Name: "x.txt", Content: []byte("SECRET")})
	h := NewHandler(store)

	private := anonDo(h, "GET", "/exists-but-private/x.txt", "")
	absent := anonDo(h, "GET", "/no-such-container/x.txt", "")

	if private.Code != 404 || absent.Code != 404 {
		t.Fatalf("private answered %d and absent answered %d; both must be 404", private.Code, absent.Code)
	}
	if private.Body.String() != absent.Body.String() {
		t.Errorf("the two refusals differ, which is enough to enumerate containers:\nprivate: %s\nabsent:  %s",
			private.Body.String(), absent.Body.String())
	}
	if strings.Contains(private.Body.String(), "exists-but-private") {
		t.Error("the refusal names the container it is hiding")
	}
	if strings.Contains(private.Body.String(), "SECRET") {
		t.Error("the refused read returned the content")
	}
}

// Anonymous access does not exist for queue, table or file.
func TestAnonymousIsRefusedForNonBlobServices(t *testing.T) {
	store := NewStore()
	store.CreateAccount("stnimbus")
	h := NewHandler(store)
	for _, svc := range []Service{ServiceQueue, ServiceTable, ServiceFile} {
		req := httptest.NewRequest(http.MethodGet, "/q1/messages", nil)
		rec := httptest.NewRecorder()
		h.Serve(rec, req, Target{Account: "stnimbus", Service: svc})
		if rec.Code == 200 {
			t.Errorf("%s served an anonymous request", serviceLabel(svc))
		}
	}
}

// A SAS whose signature cannot be DECODED is refused as a broken SAS, not
// demoted to anonymous.
//
// url.Values comes from URL.Query(), which discards its parse error and
// returns only the pairs it could decode -- so a sig containing a malformed
// percent-escape vanishes, and a request that plainly meant to present a
// credential presents as having none. Found by probing a real token: changing
// the last character of "...sig=abc%3D" makes "%3X", and a private blob then
// answered 404 "the specified resource does not exist", which explains nothing
// and points nowhere near the truth.
//
// So presence is read from the RAW query. Demoting a broken credential to no
// credential is the quiet kind of wrong, and here it even changed the status.
func TestABrokenSASSignatureIsNotTreatedAsAnonymous(t *testing.T) {
	h, a := sasFixtureStore(t)
	tok := &sasToken{perms: "r", expiry: sasFar, resource: "c"}
	good := sasQuery(t, a, tok, sasService, "docs", "")

	// url.Values.Encode() escapes the signature's "=" as %3D; truncating that
	// escape is what a careless edit or re-quote does.
	broken := strings.Replace(good, "%3D", "%3X", 1)
	if broken == good {
		t.Fatalf("the signature carried no percent-escape to break: %s", good)
	}

	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", broken, "")
	if rec.Code == 404 {
		t.Errorf("a broken SAS was judged as anonymous and answered 404; " +
			"a request that meant to present a credential must be judged as one")
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a broken SAS answered %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "could not be read") {
		t.Errorf("the refusal does not say the signature was unreadable: %s", body)
	}
}

// A signature that decodes but is wrong is refused as a bad signature, quoting
// the string-to-sign -- which is the ordinary tampering case, and must not be
// confused with the undecodable one above.
func TestATamperedButDecodableSASQuotesTheStringToSign(t *testing.T) {
	h, a := sasFixtureStore(t)
	tok := &sasToken{perms: "r", expiry: sasFar, resource: "c"}
	good := sasQuery(t, a, tok, sasService, "docs", "")

	// Flip a character inside the base64 body, leaving every escape intact.
	i := strings.Index(good, "sig=") + 10
	flipped := "A"
	if good[i] == 'A' {
		flipped = "B"
	}
	broken := good[:i] + flipped + good[i+1:]

	rec := sasDo(h, http.MethodGet, "/docs/hello.txt", broken, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a tampered SAS answered %d, want 403: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "string-to-sign") || !strings.Contains(body, "/blob/stnimbus/docs") {
		t.Errorf("the refusal does not quote the string-to-sign it used: %s", body)
	}
}

// An IPv4 `sip` does not match an IPv6 caller, and that is correct.
//
// `sip` is IPv4-only at the CLIENT: `az --ip ::1` is rejected by az itself
// ("Please use the following format to specify ip range: '{ip1}-{ip2}'"), so
// no client will ever produce an IPv6 sip and there is no IPv6 semantics to
// implement. The consequence is a trap worth pinning, because it looks like a
// bug: Nimbus's data-plane names are nested *.localhost, curl resolves them to
// ::1 first, and a token scoped to 127.0.0.1 -- the obviously correct thing to
// write when testing locally -- is then refused. Measured: with `curl --ipv4`
// the same token answers 200.
//
// The refusal names the caller, so it is self-diagnosing. What must NOT happen
// is someone "fixing" this into a loopback equivalence: that would let a token
// pass under a rule real Azure cannot express, since it has no IPv6 sip at
// all. Hence this test.
func TestAnIPv4SourceIPDoesNotMatchAnIPv6Caller(t *testing.T) {
	h, a := sasFixtureStore(t)
	tok := &sasToken{perms: "r", expiry: sasFar, resource: "c", ip: "127.0.0.1"}
	q := sasQuery(t, a, tok, sasService, "docs", "")

	req := httptest.NewRequest(http.MethodGet, "/docs/hello.txt?"+q, nil)
	req.RemoteAddr = "[::1]:54321"
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an IPv6 caller matched an IPv4 sip and got %d; ::1 is not 127.0.0.1", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "::1") {
		t.Errorf("the refusal does not name the caller, which is the only thing that makes it diagnosable: %s", body)
	}

	// A loopback RANGE must not match either: the range is IPv4 and the
	// caller is not, so there is nothing to compare.
	tok = &sasToken{perms: "r", expiry: sasFar, resource: "c", ip: "127.0.0.0-127.255.255.255"}
	req = httptest.NewRequest(http.MethodGet, "/docs/hello.txt?"+sasQuery(t, a, tok, sasService, "docs", ""), nil)
	req.RemoteAddr = "[::1]:54321"
	rec = httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	if rec.Code != http.StatusForbidden {
		t.Errorf("an IPv6 caller fell inside an IPv4 loopback range and got %d", rec.Code)
	}

	// And the same token from the IPv4 loopback it names DOES work, so the
	// refusals above are about the address family and not about the parser.
	req = httptest.NewRequest(http.MethodGet, "/docs/hello.txt?"+sasQuery(t, a, tok, sasService, "docs", ""), nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	if rec.Code != 200 {
		t.Errorf("an IPv4 caller inside the range was refused %d: %s", rec.Code, rec.Body.String())
	}
}

// The TAGS permission is one letter for BOTH directions, and it is not a
// weaker read or write.
//
// Microsoft's service-SAS table, read 2026-12-15: "Tags | t | Blob |
// 2019-12-12 and later | Read or write the tags on a blob." So a token
// holding only `t` can read and write a blob's tags and nothing else, and
// a token holding `rw` cannot touch them -- the asymmetry that makes the
// letter worth having, exactly as the ADD permission's does for Append
// Block.
//
// Set Blob Tier needs `w`, which is NIMBUS'S CHOICE: the same table says
// `w` is "Create or write content, properties, metadata, or block list.
// Snapshot or lease the blob. Resize the blob (page blob only)", and a
// tier is none of those, so Microsoft states no letter for it. `w` is the
// stricter of the two readings -- a read-only token must not be able to
// move a blob to Archive.
//
// Until these three were classified on 2026-12-15 a SAS could not reach
// them at all: the classifier fails closed, so each answered "Nimbus
// cannot classify this operation for a SAS". The right direction, and
// still a refusal of something a token should be able to do -- the same
// shape as armAction refusing a new ARM target kind to everybody.
func TestTheTagsPermissionIsItsOwnLetter(t *testing.T) {
	for _, tc := range []struct {
		name, method, query, perms string
		want                       int
	}{
		{"t reads tags", "GET", "comp=tags", "t", 200},
		{"t writes tags", "PUT", "comp=tags", "t", 204},
		{"rw cannot read tags", "GET", "comp=tags", "rw", 403},
		{"rw cannot write tags", "PUT", "comp=tags", "rw", 403},
		{"t cannot read the blob", "GET", "", "t", 403},
		{"w sets a tier", "PUT", "comp=tier", "w", 200},
		{"r cannot set a tier", "PUT", "comp=tier", "r", 403},
		{"t cannot set a tier", "PUT", "comp=tier", "t", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := sasFixtureStore(t)
			tok := &sasToken{perms: tc.perms, expiry: sasFar, resource: "b"}
			q := sasQuery(t, a, tok, sasService, "docs", "hello.txt")
			if tc.query != "" {
				q = tc.query + "&" + q
			}
			body := ""
			if tc.method == http.MethodPut && tc.query == "comp=tags" {
				body = `<Tags><TagSet></TagSet></Tags>`
			}
			req := httptest.NewRequest(tc.method, "/docs/hello.txt?"+q, strings.NewReader(body))
			if tc.query == "comp=tier" {
				req.Header.Set("x-ms-access-tier", "Cool")
			}
			rec := httptest.NewRecorder()
			h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
			if rec.Code != tc.want {
				t.Fatalf("sp=%q %s %s = %d, want %d: %s",
					tc.perms, tc.method, tc.query, rec.Code, tc.want, rec.Body)
			}
			if tc.want == 403 && !strings.Contains(rec.Body.String(), "AuthorizationPermissionMismatch") {
				t.Errorf("the refusal is not a permission mismatch: %s", rec.Body)
			}
		})
	}
}

// A TAG CONDITION needs the tags permission ON TOP of the operation's own
// letter, which is the first AND in this file: every other check is "any
// one of these letters".
//
// Microsoft, on the conditional-headers page (read 2026-12-15): "The
// caller must have permission to read the tags on a blob to use the
// `x-ms-if-tags` or `x-ms-source-if-tags` conditional headers." So a token
// holding `r` may read a blob and may not read it only-if its tags match
// -- and that is not a technicality, because the condition's OUTCOME
// discloses the tags: a caller who may not read them can otherwise learn
// them a comparison at a time by watching which predicates answer 412.
func TestATagConditionAlsoNeedsTheTagsPermission(t *testing.T) {
	for _, tc := range []struct {
		name, perms string
		pred        string
		want        int
	}{
		{"r reads a blob", "r", "", 200},
		{"r cannot read it conditionally on its tags", "r", `"Status" = 'x'`, 403},
		{"rt can", "rt", `"Status" = 'x'`, 412},
		{"t alone still cannot read the blob", "t", `"Status" = 'x'`, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := sasFixtureStore(t)
			tok := &sasToken{perms: tc.perms, expiry: sasFar, resource: "b"}
			q := sasQuery(t, a, tok, sasService, "docs", "hello.txt")
			req := httptest.NewRequest(http.MethodGet, "/docs/hello.txt?"+q, nil)
			if tc.pred != "" {
				req.Header.Set(ifTagsHeader, tc.pred)
			}
			rec := httptest.NewRecorder()
			h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
			if rec.Code != tc.want {
				t.Fatalf("sp=%q pred=%q = %d, want %d: %s",
					tc.perms, tc.pred, rec.Code, tc.want, rec.Body)
			}
			// The refusal has to say that the operation was permitted and
			// the CONDITION was not: "needs t" and "also needs t" send a
			// person to two different places.
			if tc.want == 403 && tc.perms == "r" && !strings.Contains(rec.Body.String(), "also needs") {
				t.Errorf("the refusal does not say the extra letter is an ADDITION: %s", rec.Body)
			}
		})
	}
}

// Find Blobs by Tags needs `f`, on both of its routes.
//
// Microsoft's REST page gives the account-SAS row verbatim: "Find Blobs by
// Tags | Blob (b) | Service (s) | Filter (f)", and the find-blobs guide
// adds "The blob list (`i`) permission isn't enough to allow filtering
// blobs by their index tags" -- the same asymmetry that makes `t` a letter
// of its own.
func TestFindBlobsByTagsNeedsTheFilterPermission(t *testing.T) {
	for _, tc := range []struct {
		name, perms, path string
		kind              sasKind
		container         string
		want              int
	}{
		{"f at the account level", "f", "/", sasAccount, "", 200},
		{"l is not enough", "l", "/", sasAccount, "", 403},
		{"r is not enough", "r", "/", sasAccount, "", 403},
		{"t is not enough", "t", "/", sasAccount, "", 403},
		{"f on a container", "f", "/docs", sasService, "docs", 200},
		{"l is not enough on a container", "l", "/docs", sasService, "docs", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := sasFixtureStore(t)
			tok := &sasToken{perms: tc.perms, expiry: sasFar}
			if tc.kind == sasAccount {
				tok.services, tok.resTypes = "b", "sco"
			} else {
				tok.resource = "c"
			}
			q := sasQuery(t, a, tok, tc.kind, tc.container, "")
			target := tc.path + "?comp=blobs&where=%22Status%22%3D%27x%27&" + q
			if tc.container != "" {
				target = tc.path + "?restype=container&comp=blobs&where=%22Status%22%3D%27x%27&" + q
			}
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
			if rec.Code != tc.want {
				t.Fatalf("sp=%q %s = %d, want %d: %s", tc.perms, target, rec.Code, tc.want, rec.Body)
			}
		})
	}
}
