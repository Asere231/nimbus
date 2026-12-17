package storage

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Leasing through a SAS, and the five container operations only an account
// SAS may perform.
//
// Two findings from the account-SAS sweep of 2026-12-16, both measured live
// before anything changed:
//
//   - A blob LEASE was unclassifiable, so `PUT /{container}/{blob}?comp=lease`
//     was refused to every token -- measured under an az-minted container SAS
//     carrying `rwdlc`, "Nimbus cannot classify this operation for a SAS". It
//     failed closed, which is the right direction, and a token should be able
//     to lease.
//   - A blob SERVICE SAS could create and delete a container and read and
//     write its metadata: measured 201, 202, 200, 200, 200 for the five.
//
// The letters are per LEASE ACTION, which is the part neither earlier reading
// got right. Three sources agree once read carefully:
//
//	lease-blob, Service SAS section: "Calling the `Lease Blob` operation
//	using a SAS token delegated to a container or blob resource requires
//	the **Write (w)** permission as part of the service SAS token."
//	lease-blob, its own account-SAS table: "Lease Blob | Blob (b) |
//	Object (o) | Write (w)".
//	create-account-sas: "Lease Blob | Blob (b) | Object (o) | Write (w) or
//	Delete (d)^1^", with "^1^ The `Delete` permission allows breaking a
//	lease on a blob or container with version 2017-07-29 and later."
//	create-service-sas, the Delete row: "For version 2017-07-29 and later,
//	the Delete permission also allows breaking a lease on a blob."
//
// So `w` permits every lease action and `d` additionally permits BREAK. A
// flat "wd" would let a delete-only token ACQUIRE a lease, which no page
// grants -- and that is exactly what `lease container` carried from
// 2026-12-16 until this change, an over-grant introduced by the job that
// first classified it.
func TestALeaseNeedsWriteAndOnlyABreakAcceptsDelete(t *testing.T) {
	for _, tc := range []struct {
		action, perms string
		want          int
	}{
		// Write permits all five.
		{"acquire", "w", 201},
		{"renew", "w", 200},
		{"change", "w", 200},
		{"release", "w", 200},
		{"break", "w", 202},

		// Delete permits ONLY break.
		{"acquire", "d", 403},
		{"renew", "d", 403},
		{"change", "d", 403},
		{"release", "d", 403},
		{"break", "d", 202},

		// A letter neither row names permits nothing.
		{"acquire", "r", 403},
		{"break", "r", 403},
	} {
		t.Run(tc.action+" with sp="+tc.perms, func(t *testing.T) {
			h, a := leaseSASFixture(t)
			tok := &sasToken{perms: tc.perms, expiry: sasFar, resource: "c"}
			q := sasQuery(t, a, tok, sasService, "docs", "")
			// Acquire needs a blob with NO lease; renew, change,
			// release and break need one already held, which is why
			// the fixture leases hello.txt and leaves unleased.txt
			// alone. A test that acquired first would be asserting
			// about acquire as well as about the action under test.
			path := "/docs/hello.txt"
			if tc.action == "acquire" {
				path = "/docs/unleased.txt"
			}
			rec := leaseRequest(t, h, path, q, tc.action, leaseFixtureID)
			if rec.Code != tc.want {
				t.Fatalf("%s with sp=%q = %d, want %d: %s",
					tc.action, tc.perms, rec.Code, tc.want, rec.Body)
			}
			if tc.want == 403 && !strings.Contains(rec.Body.String(), "AuthorizationPermissionMismatch") {
				t.Errorf("the refusal is not a permission mismatch: %s", rec.Body)
			}
		})
	}
}

// The same rule on a container, where the operation is additionally account
// SAS only -- lease-container: "The `Lease Container` operation supports
// authorization using an account SAS only. Service SAS and user delegation
// SAS aren't supported for this operation."
func TestAContainerLeaseTakesTheSamePerActionLetters(t *testing.T) {
	for _, tc := range []struct {
		action, perms string
		want          int
	}{
		{"acquire", "w", 201},
		{"break", "w", 202},
		{"acquire", "d", 403},
		{"break", "d", 202},
	} {
		t.Run(tc.action+" with sp="+tc.perms, func(t *testing.T) {
			h, a := leaseSASFixture(t)
			tok := &sasToken{perms: tc.perms, services: "b", resTypes: "c"}
			path := "/docs"
			if tc.action == "acquire" {
				path = "/plain"
			}
			rec := leaseRequest(t, h, path, sasAccountQuery(t, a, tok, ServiceBlob),
				tc.action, containerLeaseFixtureID)
			if rec.Code != tc.want {
				t.Fatalf("%s with sp=%q = %d, want %d: %s",
					tc.action, tc.perms, rec.Code, tc.want, rec.Body)
			}
		})
	}
}

// Each of the five says "supports authorization using an account SAS only.
// Service SAS and user delegation SAS aren't supported for this operation"
// on its own page -- create-container, delete-container,
// set-container-metadata, get-container-properties and
// get-container-metadata, all fetched 2026-12-16. That is a stronger source
// than the service-SAS page's list, which names the same operations in prose
// ("Containers, queues, and tables can't be created, deleted, or listed.
// Container metadata and properties can't be read or written.") without
// saying it per operation.
func TestTheFiveContainerOperationsOnlyAnAccountSASMayDo(t *testing.T) {
	for _, tc := range []struct {
		name, method, query, body string
		perms                     string
		headers                   map[string]string
	}{
		{name: "create container", method: http.MethodPut, query: "restype=container",
			perms: "c"},
		{name: "delete container", method: http.MethodDelete, query: "restype=container",
			perms: "d"},
		{name: "set container metadata", method: http.MethodPut,
			query: "restype=container&comp=metadata", perms: "w",
			headers: map[string]string{"x-ms-meta-k": "v"}},
		{name: "read container properties", method: http.MethodGet, query: "restype=container",
			perms: "r"},
		{name: "read container metadata", method: http.MethodGet,
			query: "restype=container&comp=metadata", perms: "r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An account SAS may.
			h, a := leaseSASFixture(t)
			tok := &sasToken{perms: tc.perms, services: "b", resTypes: "c"}
			path := "/plain"
			if tc.name == "create container" {
				path = "/fresh"
			}
			rec := sasDoWithHeaders(h, tc.method, path,
				tc.query+"&"+sasAccountQuery(t, a, tok, ServiceBlob), tc.body, tc.headers)
			if rec.Code >= 300 {
				t.Fatalf("an account SAS could not %s: %d %s", tc.name, rec.Code, rec.Body)
			}

			// A service SAS may not, whatever letters it carries.
			h, a = leaseSASFixture(t)
			stok := &sasToken{perms: "racwdlt", expiry: sasFar, resource: "c"}
			scope := "plain"
			if tc.name == "create container" {
				scope = "fresh"
			}
			rec = sasDoWithHeaders(h, tc.method, path,
				tc.query+"&"+sasQuery(t, a, stok, sasService, scope, ""), tc.body, tc.headers)
			if rec.Code != 403 {
				t.Fatalf("a service SAS could %s: %d %s", tc.name, rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), "service SAS") {
				t.Errorf("the refusal does not say a service SAS cannot: %s", rec.Body)
			}
		})
	}
}

// List Blobs is the container-level operation that is NOT on the list, and
// its own page says so: "supports three types of shared access signatures".
// Asserted because tightening the four around it must not catch it.
func TestListBlobsStaysAvailableToAServiceSAS(t *testing.T) {
	h, a := leaseSASFixture(t)
	tok := &sasToken{perms: "l", expiry: sasFar, resource: "c"}
	rec := sasDo(h, http.MethodGet, "/docs",
		"restype=container&comp=list&"+sasQuery(t, a, tok, sasService, "docs", ""), "")
	if rec.Code != 200 {
		t.Fatalf("a service SAS could not list blobs: %d %s", rec.Code, rec.Body)
	}
	// And Find Blobs by Tags at container scope, the other one that stays.
	h, a = leaseSASFixture(t)
	tok = &sasToken{perms: "f", expiry: sasFar, resource: "c"}
	rec = sasDo(h, http.MethodGet, "/docs",
		`restype=container&comp=blobs&where=%22k%22%3D%27v%27&`+sasQuery(t, a, tok, sasService, "docs", ""), "")
	if rec.Code != 200 {
		t.Fatalf("a service SAS could not find blobs by tags: %d %s", rec.Code, rec.Body)
	}
}

// Put Block and Put Block List take `c` or `w` and NOT `a`.
//
// Their own pages split the case where create-account-sas flattens it:
// "Put Block (create new block blob) | Create (c) or Write (w)" and
// "Put Block (overwrite existing block blob) | Write (w)", with Put Block
// List the same -- where create-account-sas gives Write (w) for all three
// rows. Both letters are therefore sourced. `a` is sourced NOWHERE: the Add
// row on create-service-sas reads "Add a block to an append blob", which is
// Append Block. Nimbus carried "wac" under a comment asserting real Azure
// accepts add, and measured live on 2026-12-16 an `sp=a` token uploaded a
// block with 201.
func TestPutBlockTakesCreateOrWriteAndNotAdd(t *testing.T) {
	for _, tc := range []struct {
		perms string
		want  int
	}{
		{"w", 201},
		{"c", 201},
		{"a", 403},
		{"r", 403},
	} {
		t.Run("sp="+tc.perms, func(t *testing.T) {
			h, a := leaseSASFixture(t)
			tok := &sasToken{perms: tc.perms, expiry: sasFar, resource: "c"}
			sas := sasQuery(t, a, tok, sasService, "docs", "")

			// Put Block first, then commit it with Put Block List: an
			// empty block list is refused by the HANDLER with 400, which
			// says nothing about the SAS gate this test is for. Both
			// requests go through the same token, which is the point --
			// whatever letter reaches one reaches the other.
			rec := sasDo(h, http.MethodPut, "/docs/blk.txt",
				"comp=block&blockid=YmxrMQ%3D%3D&"+sas, "xx")
			if tc.want == 403 && rec.Code != 403 {
				t.Fatalf("sp=%q reached put block: %d %s", tc.perms, rec.Code, rec.Body)
			}
			if tc.want != 403 && rec.Code >= 300 {
				t.Fatalf("sp=%q could not put block: %d %s", tc.perms, rec.Code, rec.Body)
			}

			rec = sasDo(h, http.MethodPut, "/docs/blk.txt", "comp=blocklist&"+sas,
				`<?xml version="1.0" encoding="utf-8"?><BlockList><Latest>YmxrMQ==</Latest></BlockList>`)
			if tc.want == 403 && rec.Code != 403 {
				t.Errorf("sp=%q reached put blocklist: %d %s", tc.perms, rec.Code, rec.Body)
			}
			if tc.want != 403 && rec.Code >= 300 {
				t.Errorf("sp=%q could not put blocklist: %d %s", tc.perms, rec.Code, rec.Body)
			}
		})
	}
}

// Every blob operation the classifier places, with the letters and the
// resource type each source gives it. The sweep this job ran, kept as a
// table so a new case has to state both rather than inheriting a neighbour's.
func TestTheBlobClassifierMatchesTheSourcedLetters(t *testing.T) {
	for _, c := range []struct {
		method, path, query string
		headers             map[string]string
		wantPerms           string
		wantLevel           byte
		wantServiceCannot   bool
	}{
		// Account level. "Containers ... can't be listed" for a service
		// SAS; the flag is belt-and-braces, since level 's' is already
		// out of an sr=c or sr=b token's scope.
		{method: "GET", path: "/", query: "comp=list", wantPerms: "l", wantLevel: 's', wantServiceCannot: true},
		{method: "GET", path: "/", query: "restype=service", wantPerms: "r", wantLevel: 's'},
		{method: "GET", path: "/", query: "comp=blobs&where=x", wantPerms: "f", wantLevel: 's'},

		// Container level: the five, plus the two that stay.
		{method: "PUT", path: "/docs", query: "restype=container", wantPerms: "cw", wantLevel: 'c', wantServiceCannot: true},
		{method: "DELETE", path: "/docs", query: "restype=container", wantPerms: "d", wantLevel: 'c', wantServiceCannot: true},
		{method: "PUT", path: "/docs", query: "restype=container&comp=metadata", wantPerms: "w", wantLevel: 'c', wantServiceCannot: true},
		{method: "GET", path: "/docs", query: "restype=container", wantPerms: "r", wantLevel: 'c', wantServiceCannot: true},
		{method: "GET", path: "/docs", query: "restype=container&comp=metadata", wantPerms: "r", wantLevel: 'c', wantServiceCannot: true},
		// The ACL is in NEITHER table and has no SAS section on either of
		// its own pages, so it is read as container properties -- NIMBUS'S
		// CHOICE, from the forbidden list's "Container metadata and
		// properties can't be read or written".
		{method: "PUT", path: "/docs", query: "restype=container&comp=acl", wantPerms: "w", wantLevel: 'c', wantServiceCannot: true},
		{method: "GET", path: "/docs", query: "restype=container&comp=acl", wantPerms: "r", wantLevel: 'c', wantServiceCannot: true},
		{method: "GET", path: "/docs", query: "restype=container&comp=list", wantPerms: "l", wantLevel: 'c'},
		{method: "GET", path: "/docs", query: "restype=container&comp=blobs&where=x", wantPerms: "f", wantLevel: 'c'},
		{method: "PUT", path: "/docs", query: "restype=container&comp=lease", wantPerms: "w", wantLevel: 'c', wantServiceCannot: true,
			headers: map[string]string{"x-ms-lease-action": "acquire"}},
		{method: "PUT", path: "/docs", query: "restype=container&comp=lease", wantPerms: "wd", wantLevel: 'c', wantServiceCannot: true,
			headers: map[string]string{"x-ms-lease-action": "break"}},

		// Blob level. A lease is NOT serviceCannot -- a service SAS may
		// lease a blob, which is the whole difference from a container.
		{method: "PUT", path: "/docs/x.txt", query: "comp=lease", wantPerms: "w", wantLevel: 'o',
			headers: map[string]string{"x-ms-lease-action": "acquire"}},
		{method: "PUT", path: "/docs/x.txt", query: "comp=lease", wantPerms: "wd", wantLevel: 'o',
			headers: map[string]string{"x-ms-lease-action": "break"}},
		{method: "PUT", path: "/docs/x.txt", query: "comp=block&blockid=a", wantPerms: "wc", wantLevel: 'o'},
		{method: "PUT", path: "/docs/x.txt", query: "comp=blocklist", wantPerms: "wc", wantLevel: 'o'},
	} {
		t.Run(c.method+" "+c.path+"?"+c.query+" "+c.headers["x-ms-lease-action"], func(t *testing.T) {
			req := httptest.NewRequest(c.method, c.path+"?"+c.query, nil)
			for k, v := range c.headers {
				req.Header.Set(k, v)
			}
			container, blob := splitBlobPath(req.URL.Path)
			op, ok := blobSASOperation(req, container, blob)
			if !ok {
				t.Fatal("served by the router and not classifiable for a SAS")
			}
			if op.perms != c.wantPerms {
				t.Errorf("needs %q, classifier says %q", c.wantPerms, op.perms)
			}
			if op.level != c.wantLevel {
				t.Errorf("is %c-level, classifier says %c", c.wantLevel, op.level)
			}
			if op.serviceCannot != c.wantServiceCannot {
				t.Errorf("serviceCannot should be %v, classifier says %v",
					c.wantServiceCannot, op.serviceCannot)
			}
		})
	}
}

// An unreadable or absent lease action takes the STRICT letter. The action
// decides whether `d` is enough, so a request that does not say cannot be
// given the break's wider set -- the fail-closed direction the classifier
// uses everywhere.
func TestAnUnreadableLeaseActionTakesTheStrictLetter(t *testing.T) {
	for _, action := range []string{"", "nonsense", "BREAKING"} {
		req := httptest.NewRequest(http.MethodPut, "/docs/x.txt?comp=lease", nil)
		if action != "" {
			req.Header.Set("x-ms-lease-action", action)
		}
		op, ok := blobSASOperation(req, "docs", "x.txt")
		if !ok {
			t.Fatalf("%q: not classifiable", action)
		}
		if op.perms != "w" {
			t.Errorf("lease action %q takes %q, want the strict \"w\"", action, op.perms)
		}
	}
	// And the action is matched without regard to case, because the header
	// is a value a client chooses the spelling of.
	req := httptest.NewRequest(http.MethodPut, "/docs/x.txt?comp=lease", nil)
	req.Header.Set("x-ms-lease-action", "Break")
	op, _ := blobSASOperation(req, "docs", "x.txt")
	if op.perms != "wd" {
		t.Errorf("a Break takes %q, want \"wd\"", op.perms)
	}
}

// --- fixture -------------------------------------------------------------

// The lease ids the fixture starts with, so renew, change, release and
// break have something to act on: those four need a lease already held, and
// a test that acquired one first would be asserting about acquire as well.
const (
	leaseFixtureID          = "11111111-1111-1111-1111-111111111111"
	containerLeaseFixtureID = "22222222-2222-2222-2222-222222222222"
)

// leaseSASFixture is sasFixtureStore with a lease already held on both the
// blob and the container, and one tagged blob so the container-level Find
// Blobs by Tags has something to answer.
func leaseSASFixture(t *testing.T) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	c, ok := a.CreateContainer("docs", nil, "")
	if !ok {
		t.Fatal("could not create the container")
	}
	if _, ok := a.CreateContainer("plain", nil, ""); !ok {
		t.Fatal("could not create the unleased container")
	}
	c.PutBlob(&Blob{Name: "hello.txt", Content: []byte("HELLO"), Tags: map[string]string{"k": "v"}})
	c.PutBlob(&Blob{Name: "blk.txt", Content: []byte("BLK")})
	c.PutBlob(&Blob{Name: "x.txt", Content: []byte("X")})
	c.PutBlob(&Blob{Name: "unleased.txt", Content: []byte("U")})
	now := time.Now().UTC()
	c.SetLease("hello.txt", &Lease{ID: leaseFixtureID, Duration: 60, Acquired: now})
	c.SetOwnLease(&Lease{ID: containerLeaseFixtureID, Duration: 60, Acquired: now})
	return NewHandler(store), a
}

// leaseRequest sends one lease action, carrying whatever that action needs:
// a lease id for renew, change and release, and a proposed id for change.
func leaseRequest(t *testing.T, h *Handler, path, sas, action, id string) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{"x-ms-lease-action": action}
	switch action {
	case "acquire":
		headers["x-ms-lease-duration"] = "60"
	case "renew", "release":
		headers["x-ms-lease-id"] = id
	case "change":
		headers["x-ms-lease-id"] = id
		headers["x-ms-proposed-lease-id"] = "33333333-3333-3333-3333-333333333333"
	}
	// A container lease addresses the container, which needs
	// restype=container -- without it the path reads as a container with no
	// blob, which the classifier refuses outright.
	query := sas
	if strings.Count(strings.Trim(path, "/"), "/") == 0 {
		query = "restype=container&" + sas
	}
	return sasDoWithHeaders(h, http.MethodPut, path, "comp=lease&"+query, "", headers)
}
