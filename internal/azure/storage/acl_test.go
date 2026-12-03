package storage

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Set Container ACL carries TWO things, and real Azure replaces both on
// every call: the stored access policies in the body, and the public access
// level in the x-ms-blob-public-access header. Leaving the header out makes
// the container PRIVATE -- that is how azurerm turns public access off, by
// sending the call with no header and no body.
//
// Nimbus used to answer 200 and keep neither. Measured with
// azure-storage-blob 12.31.1: set_container_access_policy with one policy and
// public_access="blob" returned 200, get_container_access_policy straight
// after returned {'public_access': None, 'signed_identifiers': []}, and an
// anonymous read of a blob in the "public" container was a 404. These tests
// are what that call should have done.

const aclTwoPolicies = `<?xml version="1.0" encoding="utf-8"?>
<SignedIdentifiers>
  <SignedIdentifier>
    <Id>readers</Id>
    <AccessPolicy>
      <Start>2026-01-01T00:00:00.0000000Z</Start>
      <Expiry>2099-01-01T00:00:00.0000000Z</Expiry>
      <Permission>rl</Permission>
    </AccessPolicy>
  </SignedIdentifier>
  <SignedIdentifier>
    <Id>writers</Id>
    <AccessPolicy>
      <Expiry>2099-01-01T00:00:00Z</Expiry>
      <Permission>rw</Permission>
    </AccessPolicy>
  </SignedIdentifier>
</SignedIdentifiers>`

// aclCall drives a Shared Key request through Serve, the path a real
// client takes.
func aclCall(t *testing.T, h *Handler, method, query, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/docs?"+query, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	}
	signSharedKey(t, h, req, "stnimbus")
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	return rec
}

type aclDoc struct {
	Identifiers []struct {
		ID     string `xml:"Id"`
		Policy struct {
			Start      string `xml:"Start"`
			Expiry     string `xml:"Expiry"`
			Permission string `xml:"Permission"`
		} `xml:"AccessPolicy"`
	} `xml:"SignedIdentifier"`
}

func getACL(t *testing.T, h *Handler) (aclDoc, string) {
	t.Helper()
	rec := aclCall(t, h, http.MethodGet, "restype=container&comp=acl", "", nil)
	if rec.Code != 200 {
		t.Fatalf("get acl: %d %s", rec.Code, rec.Body)
	}
	var d aclDoc
	if err := xml.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatalf("get acl body does not parse: %v\n%s", err, rec.Body)
	}
	return d, rec.Header().Get("x-ms-blob-public-access")
}

// Both halves are stored, and both come back exactly as written.
func TestSetContainerACLStoresPoliciesAndPublicAccess(t *testing.T) {
	h, _ := sasFixtureStore(t)
	rec := aclCall(t, h, http.MethodPut, "restype=container&comp=acl", aclTwoPolicies,
		map[string]string{"x-ms-blob-public-access": "blob"})
	if rec.Code != 200 {
		t.Fatalf("set acl: %d %s", rec.Code, rec.Body)
	}

	d, access := getACL(t, h)
	if access != "blob" {
		t.Errorf("public access is %q after setting blob", access)
	}
	if len(d.Identifiers) != 2 {
		t.Fatalf("got %d identifiers back, want 2:\n%+v", len(d.Identifiers), d)
	}
	first := d.Identifiers[0]
	if first.ID != "readers" || first.Policy.Permission != "rl" ||
		first.Policy.Start != "2026-01-01T00:00:00.0000000Z" ||
		first.Policy.Expiry != "2099-01-01T00:00:00.0000000Z" {
		t.Errorf("the first policy did not come back verbatim: %+v", first)
	}
	if second := d.Identifiers[1]; second.ID != "writers" || second.Policy.Start != "" {
		t.Errorf("the second policy (no start) did not come back verbatim: %+v", second)
	}

	// The level DECIDES, not only round-trips: an anonymous read now works.
	if got := anonDo(h, http.MethodGet, "/docs/hello.txt", ""); got.Code != 200 {
		t.Errorf("anonymous read after setting blob access: %d %s", got.Code, got.Body)
	}
}

// azurerm turns public access OFF by sending the call with no header and no
// body. That must make the container private and clear its policies.
func TestSetContainerACLWithNoHeaderMakesTheContainerPrivate(t *testing.T) {
	h, a := sasFixtureStore(t)
	a.Container("docs").PublicAccess = "container"
	if got := anonDo(h, http.MethodGet, "/docs/hello.txt", ""); got.Code != 200 {
		t.Fatalf("precondition: a public container should be readable, got %d", got.Code)
	}
	if rec := aclCall(t, h, http.MethodPut, "restype=container&comp=acl", aclTwoPolicies, nil); rec.Code != 200 {
		t.Fatalf("set acl: %d %s", rec.Code, rec.Body)
	}
	if rec := aclCall(t, h, http.MethodPut, "restype=container&comp=acl", "", nil); rec.Code != 200 {
		t.Fatalf("set acl with no body (the azurerm shape): %d %s", rec.Code, rec.Body)
	}

	d, access := getACL(t, h)
	if access != "" {
		t.Errorf("public access is %q after a set with no header, want private", access)
	}
	if len(d.Identifiers) != 0 {
		t.Errorf("an empty body left %d policies behind", len(d.Identifiers))
	}
	if got := anonDo(h, http.MethodGet, "/docs/hello.txt", ""); got.Code != 404 {
		t.Errorf("anonymous read of a now-private container: %d, want 404", got.Code)
	}
	// Container properties say the same thing as the ACL does.
	props := aclCall(t, h, http.MethodGet, "restype=container", "", nil)
	if v := props.Header().Get("x-ms-blob-public-access"); v != "" {
		t.Errorf("container properties still report public access %q", v)
	}
}

// A refused ACL changes nothing -- neither the policies nor the level.
func TestAnInvalidContainerACLIsRefusedAndChangesNothing(t *testing.T) {
	sixPolicies := "<SignedIdentifiers>" + strings.Repeat(
		"<SignedIdentifier><Id>p</Id><AccessPolicy><Permission>r</Permission></AccessPolicy></SignedIdentifier>", 6) +
		"</SignedIdentifiers>"
	longID := "<SignedIdentifiers><SignedIdentifier><Id>" + strings.Repeat("x", 65) +
		"</Id><AccessPolicy><Permission>r</Permission></AccessPolicy></SignedIdentifier></SignedIdentifiers>"

	cases := []struct {
		name, body, access, wantCode, wantNamed string
	}{
		{"six policies", sixPolicies, "", "InvalidXmlDocument", "5"},
		{"an id longer than 64", longID, "", "InvalidXmlNodeValue", "64"},
		{"an unknown access level", "", "public", "InvalidHeaderValue", "public"},
		{"a body that is not XML", "<SignedIdentifiers><oops", "", "InvalidXmlDocument", "XML"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, a := sasFixtureStore(t)
			a.Container("docs").PublicAccess = "container"
			headers := map[string]string{}
			if c.access != "" {
				headers["x-ms-blob-public-access"] = c.access
			}
			rec := aclCall(t, h, http.MethodPut, "restype=container&comp=acl", c.body, headers)
			if rec.Code != 400 {
				t.Fatalf("got %d, want 400: %s", rec.Code, rec.Body)
			}
			if got := rec.Header().Get("x-ms-error-code"); got != c.wantCode {
				t.Errorf("error code %q, want %q", got, c.wantCode)
			}
			if !strings.Contains(rec.Body.String(), c.wantNamed) {
				t.Errorf("refusal does not name %q: %s", c.wantNamed, rec.Body)
			}
			if got := a.Container("docs").PublicAccess; got != "container" {
				t.Errorf("a refused set changed the access level to %q", got)
			}
		})
	}
}

// What Set Container ACL stored survives a --persist restart. Both halves.
func TestTheContainerACLSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := store.CreateAccount("stnimbus")
	a.CreateContainer("docs", nil, "")
	h := NewHandler(store)
	if rec := aclCall(t, h, http.MethodPut, "restype=container&comp=acl", aclTwoPolicies,
		map[string]string{"x-ms-blob-public-access": "container"}); rec.Code != 200 {
		t.Fatalf("set acl: %d %s", rec.Code, rec.Body)
	}

	reloaded := NewStore()
	if err := reloaded.Persist(dir); err != nil {
		t.Fatal(err)
	}
	c := reloaded.Account("stnimbus").Container("docs")
	if c.PublicAccess != "container" {
		t.Errorf("public access after a restart is %q", c.PublicAccess)
	}
	pols := c.AccessPolicies()
	if len(pols) != 2 || pols[0].ID != "readers" || pols[0].Permission != "rl" ||
		pols[1].Expiry != "2099-01-01T00:00:00Z" {
		t.Errorf("policies after a restart: %+v", pols)
	}
}
