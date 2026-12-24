package storage

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// What an ACL allows a principal no role allows: Microsoft's table for the tree
// /Oregon/Portland/Data.txt, read 2026-12-24. Until that day ACLs were kept
// and allowed nothing.

// aclLake is that tree, owned by the account, with an entry for bob where the
// test puts one and nothing for anybody else.
func aclLake(t *testing.T) lakeT {
	l := newLake(t, true)
	l.put("Oregon/Portland/Data.txt", "data")
	l.h.Authorize = func(RBACRequest) (bool, string) { return false, "nothing grants it" }
	l.give("", "---")
	l.give("Oregon", "---")
	l.give("Oregon/Portland", "---")
	l.give("Oregon/Portland/Data.txt", "---")
	return l
}

func (l lakeT) give(path, perm string) {
	l.t.Helper()
	l.setACL(path, "user::rwx,group::rwx,other::---,mask::rwx,user:bob:"+perm)
}

func (l lakeT) setACL(path, acl string) {
	l.t.Helper()
	if rec := l.dfs("PATCH", path+"?action=setAccessControl", "", "x-ms-acl", acl); rec.Code != 200 {
		l.t.Fatalf("setAccessControl /%s = %d %s", path, rec.Code, rec.Body)
	}
}

func (l lakeT) blobAs(oid, method, path string, kv ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/fs"+path, strings.NewReader(""))
	req.Host = "stlake.blob." + l.h.Suffix
	req.Header.Set("Authorization", "Bearer "+jwtFor(oid))
	for i := 0; i+1 < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	rec := httptest.NewRecorder()
	l.h.Serve(rec, req, Target{Account: "stlake", Service: ServiceBlob})
	return rec
}

// Every row is tried with exactly the permissions the table gives, and then
// with each one of them taken away in turn, which must refuse.
func TestAnACLGrantsWhatMicrosoftsTableSays(t *testing.T) {
	const data = "/Oregon/Portland/Data.txt"
	paths := []string{"", "Oregon", "Oregon/Portland", "Oregon/Portland/Data.txt"}
	for _, row := range []struct {
		name  string
		perms [4]string
		do    func(l lakeT) *httptest.ResponseRecorder
	}{
		{"read", [4]string{"--x", "--x", "--x", "r--"}, func(l lakeT) *httptest.ResponseRecorder { return l.as("bob", "GET", data) }},
		{"read, blob endpoint", [4]string{"--x", "--x", "--x", "r--"}, func(l lakeT) *httptest.ResponseRecorder { return l.blobAs("bob", "GET", data) }},
		{"append", [4]string{"--x", "--x", "--x", "rw-"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "PATCH", data+"?action=flush&position=4")
		}},
		{"delete", [4]string{"--x", "--x", "-wx", "---"}, func(l lakeT) *httptest.ResponseRecorder { return l.as("bob", "DELETE", data) }},
		{"delete, blob endpoint", [4]string{"--x", "--x", "-wx", "---"}, func(l lakeT) *httptest.ResponseRecorder { return l.blobAs("bob", "DELETE", data) }},
		{"delete Oregon", [4]string{"-wx", "rwx", "rwx", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "DELETE", "/Oregon?recursive=true")
		}},
		{"delete Portland", [4]string{"--x", "-wx", "rwx", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "DELETE", "/Oregon/Portland?recursive=true")
		}},
		{"update", [4]string{"--x", "--x", "-wx", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "PUT", data+"?resource=file")
		}},
		{"create", [4]string{"--x", "--x", "-wx", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "PUT", "/Oregon/Portland/new?resource=file")
		}},
		{"create, blob endpoint", [4]string{"--x", "--x", "-wx", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.blobAs("bob", "PUT", "/Oregon/Portland/new", "x-ms-blob-type", "BlockBlob")
		}},
		{"list the root", [4]string{"r-x", "---", "---", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "GET", "?resource=filesystem&recursive=false")
		}},
		{"list Oregon", [4]string{"--x", "r-x", "---", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "GET", "?resource=filesystem&recursive=false&directory=/Oregon/")
		}},
		{"list Portland", [4]string{"--x", "--x", "r-x", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "GET", "?resource=filesystem&recursive=true&directory=Oregon/Portland")
		}},
		// Nimbus's reading from here on.
		{"list Oregon and below", [4]string{"--x", "r-x", "r-x", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "GET", "?resource=filesystem&recursive=true&directory=Oregon")
		}},
		{"list blobs", [4]string{"--x", "r-x", "r-x", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.blobAs("bob", "GET", "?restype=container&comp=list&prefix=Oregon/P&include=metadata,copy")
		}},
		{"list blobs one level down", [4]string{"--x", "r-x", "---", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.blobAs("bob", "GET", "?restype=container&comp=list&prefix=Oregon/&delimiter=/")
		}},
		{"status", [4]string{"--x", "--x", "--x", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "HEAD", data+"?action=getStatus")
		}},
		{"metadata", [4]string{"--x", "--x", "--x", "-w-"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.blobAs("bob", "PUT", data+"?comp=metadata", "x-ms-meta-a", "b")
		}},
		{"rename", [4]string{"-wx", "--x", "-wx", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "PUT", "/moved?mode=legacy", "x-ms-rename-source", "/fs"+data)
		}},
		{"a file in new directories", [4]string{"--x", "-wx", "---", "---"}, func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "PUT", "/Oregon/a/b/c?resource=file")
		}},
	} {
		try := func(perms [4]string) int {
			l := aclLake(t)
			for i, p := range paths {
				l.give(p, perms[i])
			}
			return row.do(l).Code
		}
		if code := try(row.perms); code >= 300 {
			t.Errorf("%s with %v = %d", row.name, row.perms, code)
		}
		for i := range row.perms {
			for j := 0; j < 3; j++ {
				if row.perms[i][j] == '-' {
					continue
				}
				less := row.perms
				less[i] = less[i][:j] + "-" + less[i][j+1:]
				if code := try(less); code != 403 {
					t.Errorf("%s with %v = %d, want 403", row.name, less, code)
				}
			}
		}
	}
}

// Microsoft's order of identities, and which of them the mask limits.
func TestWhichEntryOfAnACLDecides(t *testing.T) {
	for _, c := range []struct{ oid, owner, acl, want string }{
		{"bob", "bob", "user::r--,group::---,mask::---,other::---,user:bob:rwx", "r--"}, // the owner, and no mask
		{"bob", "x", "user::rwx,group::---,mask::r-x,other::rwx,user:bob:rw-", "r--"},
		{"BOB", "x", "user::rwx,group::---,mask::rwx,other::---,user:bob:rw-", "rw-"},
		{"bob", "x", "user::rwx,group::---,mask::rwx,other::rwx,user:bob:---", "---"}, // named with nothing is not "other"
		{"bob", "x", "user::rwx,group::rwx,other::r-x", "r-x"},
		{"bob", "x", "user::rwx,group::rwx,mask::--x,other::r-x", "--x"},
		{"bob", "x", "user::rwx,group::rwx,group:bob:rwx,mask::rwx,other::---", "---"}, // Nimbus has no groups
		{"bob", "x", "user::rwx,group::rwx,other::---,default:user:bob:rwx,default:user::rwx,default:group::---,default:other::---,default:mask::rwx", "---"},
	} {
		if got := (&posix{Owner: c.owner, Group: "bob", ACL: c.acl}).effective(c.oid); got != c.want {
			t.Errorf("%s in %s owned by %s = %s, want %s", c.oid, c.acl, c.owner, got, c.want)
		}
	}
}

func TestAnACLNeverGrantsWhatItDoesNotKnow(t *testing.T) {
	l := aclLake(t)
	for _, p := range []string{"", "Oregon", "Oregon/Portland", "Oregon/Portland/Data.txt"} {
		l.give(p, "rwx")
	}
	const data = "/Oregon/Portland/Data.txt"
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"make a filesystem":       l.as("bob", "PUT", "x?resource=filesystem"),
		"delete the filesystem":   l.as("bob", "DELETE", "?resource=filesystem"),
		"delete the root":         l.as("bob", "DELETE", "/?recursive=true"),
		"container properties":    l.blobAs("bob", "GET", "?restype=container"),
		"list with tags":          l.blobAs("bob", "GET", "?restype=container&comp=list&include=metadata&include=copy,tags"),
		"list what is deleted":    l.as("bob", "GET", "?resource=filesystem&recursive=true&showonly=deleted"),
		"tags":                    l.blobAs("bob", "GET", data+"?comp=tags"),
		"a tag condition":         l.blobAs("bob", "GET", data, "x-ms-if-tags", "a='b'"),
		"a write with tags":       l.blobAs("bob", "PUT", data, "x-ms-blob-type", "BlockBlob", "x-ms-tags", "a=b"),
		"a snapshot":              l.blobAs("bob", "PUT", data+"?comp=snapshot"),
		"reading a snapshot":      l.blobAs("bob", "GET", data+"?snapshot=2026-01-01T00:00:00.0000000Z"),
		"reading a version":       l.blobAs("bob", "GET", data+"?versionid=2026-01-01T00:00:00.0000000Z"),
		"undelete":                l.as("bob", "PUT", data+"?comp=undelete"),
		"chmod of another's":      l.as("bob", "PATCH", data+"?action=setAccessControl", "x-ms-permissions", "0777"),
		"chown":                   l.as("bob", "PATCH", data+"?action=setAccessControl", "x-ms-owner", "bob"),
		"a new file for carol":    l.as("bob", "PUT", "/Oregon/n?resource=file", "x-ms-owner", "carol"),
		"new rights by replacing": l.as("bob", "PUT", data+"?resource=file", "x-ms-permissions", "0777", "x-ms-umask", "0000"),
		"the account's own name":  l.as(superuser, "GET", data),
	} {
		if rec.Code != 403 {
			t.Errorf("%s = %d %s, want 403", name, rec.Code, rec.Body)
		}
	}
	// And a plain account has none.
	plain := newLake(t, false)
	plain.blob("PUT", "f", "x", "x-ms-blob-type", "BlockBlob")
	plain.h.Authorize = l.h.Authorize
	if rec := plain.blobAs("bob", "GET", "/f"); rec.Code != 403 || strings.Contains(rec.Body.String(), "access control list") {
		t.Errorf("a plain account = %d %s", rec.Code, rec.Body)
	}
}

func TestAnOwnerHasWhatTheirACLsGive(t *testing.T) {
	l := aclLake(t)
	l.give("", "-wx")
	if rec := l.as("bob", "PUT", "/mine/f?resource=file"); rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, c := range []struct {
		name, method, path string
		want               int
		kv                 []string
	}{
		{"read", "GET", "/mine/f", 200, nil},
		{"chmod", "PATCH", "/mine/f?action=setAccessControl", 200, []string{"x-ms-permissions", "0070"}},
		{"read what they closed to themselves", "GET", "/mine/f", 403, nil},
		{"open it again", "PATCH", "/mine?action=setAccessControlRecursive&mode=set", 200, []string{"x-ms-acl", "user::rwx,group::---,other::---"}},
		{"read again", "GET", "/mine/f", 200, nil},
		{"give it away", "PATCH", "/mine/f?action=setAccessControl", 403, []string{"x-ms-owner", "carol"}},
	} {
		if rec := l.as("bob", c.method, c.path, c.kv...); rec.Code != c.want {
			t.Errorf("%s = %d %s, want %d", c.name, rec.Code, rec.Body, c.want)
		}
	}
	// No way to it, no change of it.
	l.give("", "---")
	if rec := l.as("bob", "PATCH", "/mine/f?action=setAccessControl", "x-ms-permissions", "0777"); rec.Code != 403 {
		t.Errorf("chmod with no way in = %d", rec.Code)
	}
	if rec := l.as("bob", "GET", "/mine/f"); rec.Code != 403 || !strings.Contains(rec.Body.String(), "nothing grants it") ||
		!strings.Contains(rec.Body.String(), `the ACL of / gives it \"---\", and this needs x`) {
		t.Errorf("the refusal names both: %s", rec.Body)
	}
}

func TestADeepListingNeedsEveryDirectoryInIt(t *testing.T) {
	l := aclLake(t)
	l.put("Oregon/Salem/f", "x")
	l.give("", "r-x")
	l.give("Oregon", "r-x")
	l.give("Oregon/Portland", "--x")
	l.give("Oregon/Salem", "r-x")
	list := func() int { return l.as("bob", "GET", "?resource=filesystem&recursive=true").Code }
	if got := list(); got != 403 {
		t.Errorf("with one directory closed = %d, want 403", got)
	}
	l.give("Oregon/Portland", "r-x")
	if got := list(); got != 200 {
		t.Errorf("with all open = %d", got)
	}
	// The root directory is reached through nothing.
	l.give("", "---")
	if rec := l.as("bob", "HEAD", "/?action=getAccessControl"); rec.Code != 200 {
		t.Errorf("the root's own ACL = %d", rec.Code)
	}
}

// "You cannot use an ACL to restrict access that has already been granted by a
// role assignment", and a reader needs only write to append.
func TestRolesComeBeforeACLs(t *testing.T) {
	l := aclLake(t)
	const data = "/Oregon/Portland/Data.txt"
	l.h.Authorize = func(r RBACRequest) (bool, string) { return r.Action == actBlobs+"read", "nothing grants it" }
	if rec := l.as("bob", "GET", data); rec.Code != 200 {
		t.Errorf("a reader an ACL gives nothing = %d", rec.Code)
	}
	for _, p := range []string{"", "Oregon", "Oregon/Portland"} {
		l.give(p, "--x")
	}
	appendTo := func() int { return l.as("bob", "PATCH", data+"?action=flush&position=4").Code }
	if got := appendTo(); got != 403 {
		t.Errorf("append with no write = %d", got)
	}
	l.give("Oregon/Portland/Data.txt", "-w-")
	if got := appendTo(); got != 200 {
		t.Errorf("a reader's append with -w- = %d, want 200", got)
	}
}

func TestTheStickyBitKeepsAnothersFile(t *testing.T) {
	sticky := func(owner, parent string) lakeT {
		l := aclLake(t)
		l.give("", "-wx")
		l.give("Oregon", "--x")
		l.give("Oregon/Portland", "rwx")
		c := l.a.Container("fs")
		p := *c.Blob("Oregon/Portland").posix
		p.Sticky, p.Owner = true, parent
		c.setPosix("Oregon/Portland", &p)
		f := *c.Blob("Oregon/Portland/Data.txt").posix
		f.Owner = owner
		c.setPosix("Oregon/Portland/Data.txt", &f)
		return l
	}
	const data = "/Oregon/Portland/Data.txt"
	do := map[string]func(l lakeT) *httptest.ResponseRecorder{
		"delete": func(l lakeT) *httptest.ResponseRecorder { return l.as("bob", "DELETE", data) },
		"rename": func(l lakeT) *httptest.ResponseRecorder {
			return l.as("bob", "PUT", "/moved?mode=legacy", "x-ms-rename-source", "/fs"+data)
		},
		"rename over it": func(l lakeT) *httptest.ResponseRecorder {
			l.as("bob", "PUT", "/mine?resource=file")
			return l.as("bob", "PUT", data+"?mode=legacy", "x-ms-rename-source", "/fs/mine")
		},
		"delete its directory": func(l lakeT) *httptest.ResponseRecorder {
			l.give("Oregon", "-wx")
			return l.as("bob", "DELETE", "/Oregon/Portland?recursive=true")
		},
	}
	for name, f := range do {
		if rec := f(sticky("carol", "carol")); rec.Code != 403 || !strings.Contains(rec.Body.String(), "sticky") {
			t.Errorf("%s of another's = %d %s, want 403", name, rec.Code, rec.Body)
		}
		if rec := f(sticky("bob", "carol")); rec.Code >= 300 {
			t.Errorf("%s of their own = %d %s", name, rec.Code, rec.Body)
		}
		if rec := f(sticky("carol", "bob")); rec.Code >= 300 {
			t.Errorf("%s in their own directory = %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestAnACLOpensACopysSource(t *testing.T) {
	l := aclLake(t)
	l.give("", "-wx")
	l.a.CreateContainer("other", nil, "")
	l.a.Container("other").PutBlob(&Blob{Name: "src", Content: []byte("src")})
	ask(t, l.h, l.a, ServiceDFS, "PATCH", "/other/?action=setAccessControl", "", "x-ms-acl", "user::rwx,group::---,other::--x")
	cp := func() *httptest.ResponseRecorder {
		return l.blobAs("bob", "PUT", "/copy", "x-ms-copy-source", "https://stlake.blob."+l.h.Suffix+"/other/src")
	}
	ask(t, l.h, l.a, ServiceDFS, "PATCH", "/other/src?action=setAccessControl", "", "x-ms-acl", "user::rwx,group::---,other::---")
	if rec := cp(); rec.Code != 403 || rec.Header().Get("x-ms-error-code") != "CannotVerifyCopySource" {
		t.Errorf("a source closed to bob = %d %s", rec.Code, rec.Body)
	}
	ask(t, l.h, l.a, ServiceDFS, "PATCH", "/other/src?action=setAccessControl", "", "x-ms-acl", "user::rwx,group::---,other::r--")
	if rec := cp(); rec.Code != 202 {
		t.Errorf("one his ACL opens = %d %s", rec.Code, rec.Body)
	}
}

// ---- suoid and saoid ----

// signedFor sends a request with a user delegation SAS of udOID's key.
func (l lakeT) signedFor(svc Service, method, path, perms string, change func(*sasToken), kv ...string) *httptest.ResponseRecorder {
	l.t.Helper()
	exp := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	start := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	tok := &sasToken{version: "2026-04-06", perms: perms, expiry: exp.Format(time.RFC3339), resource: "c",
		keyObjectID: udOID, keyTenantID: "t", keyStart: start.Format(time.RFC3339), keyExpiry: exp.Format(time.RFC3339),
		keyService: "b", keyVersion: "2026-04-06"}
	change(tok)
	sts, _ := tok.stringToSign(sasUserDelegation, "stlake", ServiceBlob, "fs", "")
	sig, err := Sign(l.a.delegationKeyValue(udOID, "t", start, exp, "b", tok.keyVersion, ""), sts)
	if err != nil {
		l.t.Fatal(err)
	}
	q := url.Values{"sig": {sig}, "sv": {tok.version}, "sp": {tok.perms}, "se": {tok.expiry}, "sr": {"c"}, "skoid": {tok.keyObjectID},
		"sktid": {"t"}, "skt": {tok.keyStart}, "ske": {tok.keyExpiry}, "sks": {"b"}, "skv": {tok.keyVersion}}
	for k, v := range map[string]string{"saoid": tok.authorizedOID, "suoid": tok.unauthorizedOID} {
		if v != "" {
			q.Set(k, v)
		}
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	req := httptest.NewRequest(method, "/fs"+path+sep+q.Encode(), strings.NewReader(""))
	req.Host = "stlake." + string(svc) + "." + l.h.Suffix
	for i := 0; i+1 < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	rec := httptest.NewRecorder()
	l.h.Serve(rec, req, Target{Account: "stlake", Service: svc})
	return rec
}

func suoid(oid string) func(*sasToken) { return func(t *sasToken) { t.unauthorizedOID = oid } }
func saoid(oid string) func(*sasToken) { return func(t *sasToken) { t.authorizedOID = oid } }

func TestAnUnauthorizedObjectIDIsHeldToItsACLs(t *testing.T) {
	l := aclLake(t)
	const data = "/Oregon/Portland/Data.txt"
	may := true
	l.h.Authorize = func(r RBACRequest) (bool, string) { return may && r.ObjectID == udOID, "no role" }
	read := func(who func(*sasToken)) *httptest.ResponseRecorder {
		return l.signedFor(ServiceDFS, "GET", data, "r", who)
	}
	if rec := read(suoid("bob")); rec.Code != 403 || !strings.Contains(rec.Body.String(), "the ACL of /") {
		t.Errorf("suoid with no ACL for bob = %d %s", rec.Code, rec.Body)
	}
	if rec := read(saoid("bob")); rec.Code != 200 {
		t.Errorf("saoid, which has no ACL checked = %d %s", rec.Code, rec.Body)
	}
	for _, p := range []string{"", "Oregon", "Oregon/Portland"} {
		l.give(p, "--x")
	}
	l.give("Oregon/Portland/Data.txt", "r--")
	if rec := read(suoid("bob")); rec.Code != 200 {
		t.Errorf("suoid with bob's ACLs = %d %s", rec.Code, rec.Body)
	}
	if rec := l.signedFor(ServiceBlob, "GET", data, "r", suoid("bob")); rec.Code != 200 {
		t.Errorf("and at the blob endpoint = %d %s", rec.Code, rec.Body)
	}
	if rec := read(suoid(superuser)); rec.Code != 403 {
		t.Errorf("suoid naming the account itself = %d", rec.Code)
	}
	if rec := l.signedFor(ServiceDFS, "PATCH", data+"?action=flush&position=4", "rw", suoid("bob")); rec.Code != 403 {
		t.Errorf("an append its ACL does not allow = %d, whatever sp says", rec.Code)
	}
	both := func(t *sasToken) { t.authorizedOID, t.unauthorizedOID = "bob", "bob" }
	if rec := read(both); rec.Code != 403 || !strings.Contains(rec.Body.String(), "both saoid and suoid") {
		t.Errorf("both = %d %s", rec.Code, rec.Body)
	}
	may = false
	if rec := read(suoid("bob")); rec.Code != 403 || !strings.Contains(rec.Body.String(), "runAsSuperUser") {
		t.Errorf("a key's owner who may vouch for nobody = %d %s", rec.Code, rec.Body)
	}
	may = true
	l.h.AccountSettings = func(string) AccountSettings { return AccountSettings{} }
	if rec := read(suoid("bob")); rec.Code != 403 || !strings.Contains(rec.Body.String(), "hierarchical namespace") {
		t.Errorf("a plain account = %d %s", rec.Code, rec.Body)
	}
}

// A user delegation SAS's key's owner has what their own ACLs give them.
func TestADelegationKeysOwnerMayRelyOnAnACL(t *testing.T) {
	l := aclLake(t)
	const data = "/Oregon/Portland/Data.txt"
	none := func(*sasToken) {}
	if rec := l.signedFor(ServiceDFS, "GET", data, "r", none); rec.Code != 403 {
		t.Errorf("no role and no ACL = %d", rec.Code)
	}
	x := "user::rwx,group::---,mask::rwx,other::---,user:" + udOID + ":"
	for _, p := range []string{"", "Oregon", "Oregon/Portland"} {
		l.setACL(p, x+"--x")
	}
	l.setACL("Oregon/Portland/Data.txt", x+"r--")
	if rec := l.signedFor(ServiceDFS, "GET", data, "r", none); rec.Code != 200 {
		t.Errorf("an ACL of their own = %d %s", rec.Code, rec.Body)
	}
}

func TestWhoOwnsWhatADelegationSASMakes(t *testing.T) {
	l := newLake(t, true)
	for name, c := range map[string]struct {
		who  func(*sasToken)
		want string
	}{
		"plain": {func(*sasToken) {}, udOID}, "vouched": {saoid("bob"), "bob"},
	} {
		if rec := l.signedFor(ServiceDFS, "PUT", "/"+name+"?resource=file", "cw", c.who); rec.Code != 201 {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
		same(t, name, l.dfs("HEAD", name, "").Header().Get("x-ms-owner"), c.want)
	}
	same(t, "a SAS signed with a key", l.sas("PUT", "/keyed?resource=file", "cw", "c", "", "").Code, 201)
	same(t, "its owner", l.dfs("HEAD", "keyed", "").Header().Get("x-ms-owner"), superuser)
}

// "By specifying the object ID in the saoid or suoid field, you also restrict
// operations that are related to directory or blob ownership."
func TestASignedUserIsHeldToOwnership(t *testing.T) {
	l := newLake(t, true)
	l.signedFor(ServiceDFS, "PUT", "/d/mine?resource=file", "cw", saoid("bob"))
	l.put("d/theirs", "x")
	c := l.a.Container("fs")
	p := *c.Blob("d").posix
	p.Sticky, p.Owner = true, "carol"
	c.setPosix("d", &p)
	chmod := []string{"x-ms-permissions", "0700"}
	if rec := l.signedFor(ServiceDFS, "PATCH", "/d/theirs?action=setAccessControl", "p", func(*sasToken) {}, chmod...); rec.Code != 200 {
		t.Errorf("a SAS that names no user = %d %s", rec.Code, rec.Body)
	}
	for _, q := range []struct {
		name, method, path, sp string
		kv                     []string
		want                   int
	}{
		{"chmod their own", "PATCH", "/d/mine?action=setAccessControl", "p", chmod, 200},
		{"chmod another's", "PATCH", "/d/theirs?action=setAccessControl", "p", chmod, 403},
		{"chmod another's with o", "PATCH", "/d/theirs?action=setAccessControl", "op", chmod, 200},
		{"own it", "PATCH", "/d/theirs?action=setAccessControl", "op", []string{"x-ms-owner", "carol"}, 403},
		{"own it themselves", "PATCH", "/d/theirs?action=setAccessControl", "op", []string{"x-ms-owner", "bob"}, 200},
		{"a group", "PATCH", "/d/mine?action=setAccessControl", "op", []string{"x-ms-group", "team"}, 403},
		{"delete their own", "DELETE", "/d/mine", "d", nil, 200},
		{"delete carol's", "DELETE", "/d/carols", "d", nil, 403},
	} {
		if q.name == "delete carol's" {
			l.put("d/carols", "x")
		}
		if rec := l.signedFor(ServiceDFS, q.method, q.path, q.sp, saoid("bob"), q.kv...); rec.Code != q.want {
			t.Errorf("%s = %d %s, want %d", q.name, rec.Code, rec.Body, q.want)
		}
	}
}
