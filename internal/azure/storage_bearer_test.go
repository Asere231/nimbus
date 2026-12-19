package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// A bearer token on the storage data plane. Until 2026-12-19 nothing judged
// one: any text after "Bearer " read, wrote and deleted, enforced or not.

const (
	roleBlobContrib  = "ba92f5b4-2d11-453d-a403-e96b0029c9fe"
	roleBlobOwner    = "b7e6dc6d-f1e8-4753-8033-0f276bb0955b"
	roleQueueContrib = "974c5e8b-45b9-4653-ba55-5f855dd0fb88"
	roleTableContrib = "0a9a7e1f-b9d0-4cc4-a60d-0319b160aaa3"
)

func storageToken(oid string, over map[string]any) string {
	c := map[string]any{"oid": oid, "tid": DefaultTenantID, "aud": storageAudience,
		"nbf": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(time.Hour).Unix()}
	for k, v := range over {
		if v == nil {
			delete(c, k)
			continue
		}
		c[k] = v
	}
	return "Bearer " + fakeJWT(c)
}

// storageCall sends one data-plane request with headers.
func storageCall(t *testing.T, srv *httptest.Server, host, method, path string, hdr map[string]string, body string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Host = host
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := res.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return res.StatusCode, b.String(), res.Header
}

// Who is calling is settled whether or not roles are enforced.
func TestAStorageTokenThatIsNotOneForStorageIs401(t *testing.T) {
	srv, _ := newTestServer(t)
	_, host := makeAccount(t, srv, "stbearer")
	now := time.Now()
	for name, c := range map[string]struct{ auth, want string }{
		"junk":            {"Bearer junk", "not a JWT"},
		"expired":         {storageToken(appPrincipal, map[string]any{"exp": now.Add(-time.Hour).Unix()}), "Lifetime validation failed"},
		"not yet valid":   {storageToken(appPrincipal, map[string]any{"nbf": now.Add(time.Hour).Unix()}), "Lifetime validation failed"},
		"for ARM":         {storageToken(appPrincipal, map[string]any{"aud": "https://management.core.windows.net/"}), "Audience validation failed"},
		"no audience":     {storageToken(appPrincipal, map[string]any{"aud": nil}), "Audience validation failed"},
		"another account": {storageToken(appPrincipal, map[string]any{"aud": "https://other.blob.core.windows.net"}), "Audience validation failed"},
		"another tenant":  {storageToken(appPrincipal, map[string]any{"tid": "99999999-0000-0000-0000-000000000000"}), "Issuer validation failed"},
		"no oid":          {storageToken("", nil), "no oid"},
	} {
		code, raw, h := storageCall(t, srv, host, "GET", "/docs/hello.txt", map[string]string{"Authorization": c.auth}, "")
		if code != 401 || !strings.Contains(raw, "InvalidAuthenticationInfo") || !strings.Contains(raw, c.want) {
			t.Errorf("%s: %d %s, want 401 naming %q", name, code, raw, c.want)
		}
		if ch := h.Get("WWW-Authenticate"); !strings.Contains(ch, "Bearer authorization_uri="+srv.URL) ||
			!strings.Contains(ch, "resource_id=https://storage.azure.com") {
			t.Errorf("%s: challenge %q", name, ch)
		}
	}
	for name, aud := range map[string]string{
		"the service": "https://storage.azure.com/", "its own endpoint": "https://stbearer.blob.core.windows.net",
		"its own endpoint here": "https://" + host,
	} {
		auth := storageToken(appPrincipal, map[string]any{"aud": aud})
		if code, raw, _ := storageCall(t, srv, host, "GET", "/docs/hello.txt", map[string]string{"Authorization": auth}, ""); code != 200 || raw != "HELLO" {
			t.Errorf("a token for %s: %d %s", name, code, raw)
		}
	}
}

// Roles decide under enforcement, on each service, at the scope they are
// assigned; and the control-plane role that owns the account holds no data.
func TestRolesDecideWhatAStorageTokenDoes(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, blobHost := makeAccount(t, srv, "stroles")
	az := serverOf(t, srv)
	a := az.storage.Store().Account("stroles")
	a.CreateContainer("other", nil, "")
	a.Container("other").PutBlob(&storage.Blob{Name: "x", Content: []byte("X")})
	queueHost, tableHost := strings.Replace(blobHost, ".blob.", ".queue.", 1), strings.Replace(blobHost, ".blob.", ".table.", 1)
	root := map[string]string{"Authorization": storageToken(DefaultObjectID, nil)}
	// The ARM resources the two narrow assignments are scoped to.
	for _, child := range []string{"/queueServices/default/queues/jobs", "/tableServices/default/tables/rows"} {
		if code, body := do(t, srv, http.MethodPut, id+child, map[string]any{"properties": map[string]any{}}); code >= 300 {
			t.Fatalf("creating %s: %d %v", child, code, body)
		}
	}
	for _, mk := range [][3]string{{queueHost, "PUT", "/jobs"}, {tableHost, "POST", "/Tables"}} {
		h := map[string]string{"Authorization": root["Authorization"], "Content-Type": "application/json"}
		if code, raw, _ := storageCall(t, srv, mk[0], mk[1], mk[2], h, `{"TableName":"rows"}`); code >= 300 {
			t.Fatalf("the unrestricted caller was refused: %d %s", code, raw)
		}
	}

	const reader, contrib, owner, acctOwner, queuer, tabler = "10000000-0000-0000-0000-000000000001",
		"20000000-0000-0000-0000-000000000002", "30000000-0000-0000-0000-000000000003",
		"40000000-0000-0000-0000-000000000004", "50000000-0000-0000-0000-000000000005", "60000000-0000-0000-0000-000000000006"
	assign(t, srv, id+"/blobServices/default/containers/docs", roleBlobReader, reader)
	assign(t, srv, id, roleBlobContrib, contrib)
	assign(t, srv, id, roleBlobOwner, owner)
	assign(t, srv, id, roleOwner, acctOwner)
	assign(t, srv, id+"/queueServices/default/queues/jobs", roleQueueContrib, queuer)
	assign(t, srv, id+"/tableServices/default/tables/rows", roleTableContrib, tabler)

	block := map[string]string{"x-ms-blob-type": "BlockBlob"}
	copyFrom := func(src string) map[string]string {
		return map[string]string{"x-ms-copy-source": "https://" + blobHost + src}
	}
	entity := "/rows(PartitionKey='a',RowKey='b')"
	msg := "<QueueMessage><MessageText>aGk=</MessageText></QueueMessage>"
	for _, c := range []struct {
		what, oid, host, method, path string
		hdr                           map[string]string
		body                          string
		refused                       string // the action named, or "" for allowed
	}{
		{"nobody reads", appPrincipal, blobHost, "GET", "/docs/hello.txt", nil, "", "blobs/read"},
		{"nobody lists containers", appPrincipal, blobHost, "GET", "/?comp=list", nil, "", "containers/read"},
		{"nobody writes", appPrincipal, blobHost, "PUT", "/docs/n", block, "x", "blobs/write"},
		{"nobody deletes", appPrincipal, blobHost, "DELETE", "/docs/hello.txt", nil, "", "blobs/delete"},
		{"nobody sends", appPrincipal, queueHost, "POST", "/jobs/messages", nil, msg, "messages/add/action"},
		{"nobody queries", appPrincipal, tableHost, "GET", "/rows()", nil, "", "entities/read"},
		{"nobody runs an operation nothing maps", appPrincipal, blobHost, "PUT", "/docs/hello.txt?comp=nosuch", nil, "", "cannot work out"},
		{"the account's Owner reads no blob", acctOwner, blobHost, "GET", "/docs/hello.txt", nil, "", "blobs/read"},
		{"the account's Owner lists containers", acctOwner, blobHost, "GET", "/?comp=list", nil, "", ""},

		{"a reader reads its container", reader, blobHost, "GET", "/docs/hello.txt", nil, "", ""},
		{"a reader reads no other", reader, blobHost, "GET", "/other/x", nil, "", "blobs/read"},
		{"a reader does not write", reader, blobHost, "PUT", "/docs/n", block, "x", "blobs/write"},
		{"a reader does not read by tag", reader, blobHost, "GET", "/docs/hello.txt", map[string]string{"x-ms-if-tags": "\"a\"='b'"}, "", "tags/read"},

		{"a contributor writes", contrib, blobHost, "PUT", "/docs/n", block, "x", ""},
		{"a contributor does not tag", contrib, blobHost, "PUT", "/docs/n", map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-tags": "a=b"}, "x", "tags/write"},
		{"a contributor does not set the ACL", contrib, blobHost, "PUT", "/docs?restype=container&comp=acl", nil, "", "setAcl/action"},
		{"a contributor copies", contrib, blobHost, "PUT", "/docs/c", copyFrom("/other/x"), "", ""},
		{"an owner tags", owner, blobHost, "PUT", "/docs/n", map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-tags": "a=b"}, "x", ""},
		{"a contributor deletes", contrib, blobHost, "DELETE", "/docs/n", nil, "", ""},
		{"a blob role sends no message", contrib, queueHost, "POST", "/jobs/messages", nil, msg, "messages/"},

		{"a queue role sends", queuer, queueHost, "POST", "/jobs/messages", nil, msg, ""},
		{"a queue role receives", queuer, queueHost, "GET", "/jobs/messages", nil, "", ""},
		{"a queue role reads no blob", queuer, blobHost, "GET", "/docs/hello.txt", nil, "", "blobs/read"},
		{"a queue role is scoped to its queue", queuer, queueHost, "POST", "/else/messages", nil, msg, "messages/"},
		{"a table role upserts", tabler, tableHost, "PUT", entity, map[string]string{"Content-Type": "application/json"}, `{"PartitionKey":"a","RowKey":"b","n":1}`, ""},
		{"a table role reads", tabler, tableHost, "GET", entity, nil, "", ""},
		{"a table role makes no table elsewhere", tabler, tableHost, "POST", "/Tables", map[string]string{"Content-Type": "application/json"}, `{"TableName":"more"}`, "tables/write"},
	} {
		h := map[string]string{"Authorization": storageToken(c.oid, nil)}
		for k, v := range c.hdr {
			h[k] = v
		}
		code, raw, _ := storageCall(t, srv, c.host, c.method, c.path, h, c.body)
		if c.refused == "" {
			if code >= 300 {
				t.Errorf("%s: refused %d %s", c.what, code, raw)
			}
			continue
		}
		if code != 403 || !strings.Contains(raw, "AuthorizationPermissionMismatch") || !strings.Contains(raw, c.refused) {
			t.Errorf("%s: %d %s, want 403 naming %s", c.what, code, raw, c.refused)
		}
	}
	if b := a.Container("docs").Blob("hello.txt"); b == nil || string(b.Content) != "HELLO" {
		t.Error("a refused request changed the blob")
	}
}

// A copy reads its source, so a caller who may write one container and not
// read the other must not get the other's bytes by copying them.
func TestACopyNeedsReadOnItsSource(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host := makeAccount(t, srv, "stcopy")
	a := serverOf(t, srv).storage.Store().Account("stcopy")
	setAccountProps(t, func(m, p string, b any) (int, map[string]any) { return do(t, srv, m, p, b) }, id,
		map[string]any{"allowBlobPublicAccess": true})
	a.CreateContainer("secret", nil, "")
	a.Container("secret").PutBlob(&storage.Blob{Name: "x", Content: []byte("SECRET")})
	a.CreateContainer("open", nil, "blob")
	a.Container("open").PutBlob(&storage.Blob{Name: "x", Content: []byte("OPEN")})
	assign(t, srv, id+"/blobServices/default/containers/docs", roleBlobContrib, appPrincipal)
	for src, want := range map[string]int{"secret": 403, "docs/hello.txt": 202, "open": 202} {
		if !strings.Contains(src, "/") {
			src += "/x"
		}
		code, raw, _ := storageCall(t, srv, host, "PUT", "/docs/copied", map[string]string{
			"Authorization": storageToken(appPrincipal, nil), "x-ms-copy-source": "https://" + host + "/" + src}, "")
		if code != want {
			t.Errorf("copying from %s: %d %s, want %d", src, code, raw, want)
		}
		if want == 403 && !strings.Contains(raw, "blobs/read") {
			t.Errorf("the refusal does not say what is missing: %s", raw)
		}
	}
}

// Each operation of a transaction is judged as itself, so the envelope is not
// a way round the roles.
func TestATableTransactionIsJudgedPerOperation(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	_, host := makeAccount(t, srv, "stbatch")
	host = strings.Replace(host, ".blob.", ".table.", 1)
	a := serverOf(t, srv).storage.Store().Account("stbatch")
	a.CreateTable("rows")
	body := strings.ReplaceAll("--b\nContent-Type: multipart/mixed; boundary=c\n\n--c\nContent-Type: application/http\n"+
		"Content-Transfer-Encoding: binary\n\nPUT https://"+host+"/rows(PartitionKey='a',RowKey='b') HTTP/1.1\n"+
		"Content-Type: application/json\nAccept: application/json\n\n{\"PartitionKey\":\"a\",\"RowKey\":\"b\"}\n--c--\n--b--\n", "\n", "\r\n")
	for oid, want := range map[string]string{appPrincipal: "AuthorizationPermissionMismatch", DefaultObjectID: "204"} {
		_, raw, _ := storageCall(t, srv, host, "POST", "/$batch", map[string]string{
			"Authorization": storageToken(oid, nil), "Content-Type": "multipart/mixed; boundary=b"}, body)
		if !strings.Contains(raw, want) {
			t.Errorf("as %s: %s, want %s", oid, raw, want)
		}
	}
}

// nimbus can must say what the server does.
func TestTheExplainerPutsStorageContentsOnTheDataAxis(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, _ := makeAccount(t, srv, "stcan")
	assign(t, srv, id, roleOwner, appPrincipal)
	az := serverOf(t, srv)
	for _, action := range storage.DataActions() {
		if c := az.ExplainOne(appPrincipal, action, id); c.Allowed {
			t.Errorf("an Owner is said to hold %s", action)
		}
	}
	if c := az.ExplainOne(appPrincipal, "Microsoft.Storage/storageAccounts/blobServices/containers/getAcl/action", id); !c.Allowed {
		t.Error("an Owner is said not to hold a control-plane action")
	}
}
