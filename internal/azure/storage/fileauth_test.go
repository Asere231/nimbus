package storage

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Who may use a file share: every kind of SAS, and a bearer token.

// Tokens azure-storage-file-share 12.27.1 signed on 2026-12-19 with keys this
// test knows, so each layout is checked against the client and not against
// itself.
func TestARealClientsFileSASVerifies(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 64)))
	delegated := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("v", 32)))
	for _, c := range []struct {
		name, key, path, token string
		kind                   sasKind
		fields                 int
	}{
		{"file", key, "d/My File.txt", "se=2099-01-01T00%3A00%3A00Z&sp=r&sv=2026-10-06&sr=f&sig=2GHbMQyfKZhyZlCWDfu8YEGSqRjt2Uo6a0TqEKwYQ%2Bo%3D", sasService, 13},
		{"file, every field", key, "f.txt", "st=2026-01-01T00%3A00%3A00Z&se=2099-01-01T00%3A00%3A00Z&sp=rw&sip=127.0.0.1&spr=https&sv=2026-10-06&sr=f&rscc=no-cache&rsct=text/plain&sig=g1ugU7y98EHWjRWCHnI88s0AcaldqjV3fTt8yXazlzc%3D", sasService, 13},
		{"share, for a file in it", key, "f.txt", "se=2099-01-01T00%3A00%3A00Z&sp=rcwdl&sv=2026-10-06&sr=s&sig=MAbGt8ZKDaahx/IfSKeuIIoJ5WY5QGBTVMfVceDrX%2B0%3D", sasService, 13},
		{"share, stored policy", key, "", "sv=2026-10-06&si=p1&sr=s&sig=/pevXmblml8%2Bymz96otpT/KZlHVKByQ1L6tR3BrMkvE%3D", sasService, 13},
		{"delegated file", delegated, "d/f.txt", "se=2099-01-01T00%3A00%3A00Z&sp=r&sv=2026-10-06&sr=f&skoid=oid&sktid=tid&skt=2026-01-01T00%3A00%3A00Z&ske=2099-01-02T00%3A00%3A00Z&sks=f&skv=2026-10-06&sig=OxXxSpzHa0yaWJ0tC5Hf1q%2BLdgXEQR5efG1sIvwcLI0%3D", sasUserDelegation, 20},
		{"delegated share, one user", delegated, "f.txt", "se=2099-01-01T00%3A00%3A00Z&sp=rl&sv=2026-10-06&sduoid=du&sr=s&skoid=oid&sktid=tid&skt=2026-01-01T00%3A00%3A00Z&ske=2099-01-02T00%3A00%3A00Z&sks=f&skv=2026-10-06&sig=9Z1/NtG2JUttcE9OGvgHyuqpuYAzPXFW/O41AsN4v9k%3D", sasUserDelegation, 20},
	} {
		q, _ := url.ParseQuery(c.token)
		tok, kind, ref := parseSAS(q, ServiceFile)
		if ref != nil || kind != c.kind {
			t.Errorf("%s: kind %v, %v", c.name, kind, ref)
			continue
		}
		sts, _ := tok.stringToSign(kind, "acct", ServiceFile, "sh", c.path)
		if want, _ := Sign(c.key, sts); !hmac.Equal([]byte(want), []byte(tok.sig)) {
			t.Errorf("%s: no match for %q", c.name, sts)
		}
		if n := strings.Count(sts, "\n") + 1; n != c.fields {
			t.Errorf("%s has %d fields, want %d", c.name, n, c.fields)
		}
	}
}

// sasDo sends a request with a SAS signed for the path its sr covers.
func (f filesT) sasDo(tok sasToken, method, target string, kv ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.sasFor(tok, target, method, target, kv...)
}

// sasFor signs for one address and sends to another.
func (f filesT) sasFor(tok sasToken, signed, method, target string, kv ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	if tok.version == "" {
		tok.version = "2026-10-06"
	}
	if tok.expiry == "" && tok.identifier == "" {
		tok.expiry = sasFar
	}
	kind := sasService
	if tok.services != "" {
		kind = sasAccount
	}
	key := f.a.Keys[0]
	if tok.sig != "" { // a user delegation key's value
		kind, key = sasUserDelegation, tok.sig
	}
	u, _ := url.Parse(signed)
	share, path := splitBlobPath(u.Path)
	sts, _ := tok.stringToSign(kind, f.a.Name, ServiceFile, share, path)
	sig, err := Sign(key, sts)
	if err != nil {
		f.t.Fatal(err)
	}
	q := url.Values{"sig": {sig}}
	for k, v := range map[string]string{"sv": tok.version, "sp": tok.perms, "se": tok.expiry, "st": tok.start, "sr": tok.resource,
		"ss": tok.services, "srt": tok.resTypes, "si": tok.identifier, "skoid": tok.keyObjectID, "sktid": tok.keyTenantID,
		"skt": tok.keyStart, "ske": tok.keyExpiry, "sks": tok.keyService, "skv": tok.keyVersion, "sduoid": tok.delegatedOID,
		"saoid": tok.authorizedOID,
		"rscc":  tok.rscc, "rscd": tok.rscd, "rsce": tok.rsce, "rscl": tok.rscl, "rsct": tok.rsct} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return f.raw(method, withQuery(target, q.Encode()), kv...)
}

func withQuery(target, q string) string {
	if strings.Contains(target, "?") {
		return target + "&" + q
	}
	return target + "?" + q
}

// raw sends a request that carries only the credentials given.
func (f filesT) raw(method, target string, kv ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(""))
	req.Host = f.a.Name + ".file." + f.h.Suffix
	for i := 0; i+1 < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	rec := httptest.NewRecorder()
	f.h.Serve(rec, req, Target{Account: f.a.Name, Service: ServiceFile})
	return rec
}

const mismatch = "AuthorizationPermissionMismatch"

var (
	newFile = []string{"x-ms-type", "file", "x-ms-content-length", "4"}
	clearIt = []string{"x-ms-write", "clear", "x-ms-range", "bytes=0-0"}
)

func TestEachLetterOfAShareSAS(t *testing.T) {
	src := "https://stfiles.file.storage.nimbus.localhost:4701/data/f"
	for _, c := range []struct {
		what, method, target string
		kv                   []string
		letters              string // any one of these permits it
	}{
		{"read", "GET", "/data/f", nil, "r"},
		{"properties", "HEAD", "/data/f", nil, "r"},
		{"ranges", "GET", "/data/f?comp=rangelist", nil, "r"},
		{"handles", "GET", "/data/f?comp=listhandles", nil, "r"},
		{"directory properties", "GET", "/data/d" + dirQ, nil, "r"},
		{"list", "GET", "/data" + dirQ + "&comp=list", nil, "l"},
		{"new file", "PUT", "/data/new", newFile, "cw"},
		{"replace a file", "PUT", "/data/f", newFile, "w"},
		{"new directory", "PUT", "/data/e" + dirQ, nil, "cw"},
		{"write", "PUT", "/data/f?comp=range", clearIt, "w"},
		{"metadata", "PUT", "/data/f?comp=metadata", nil, "w"},
		{"resize", "PUT", "/data/f?comp=properties", []string{"x-ms-content-length", "1"}, "w"},
		{"directory metadata", "PUT", "/data/d" + dirQ + "&comp=metadata", nil, "w"},
		{"lease", "PUT", "/data/f?comp=lease", []string{"x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1"}, "w"},
		{"close handles", "PUT", "/data/f?comp=forceclosehandles", []string{"x-ms-handle-id", "*"}, "w"},
		{"delete", "DELETE", "/data/f", nil, "d"},
		{"delete a directory", "DELETE", "/data/d" + dirQ, nil, "d"},
		{"rename", "PUT", "/data/g?comp=rename", []string{"x-ms-file-rename-source", src}, "dw"},
	} {
		for _, letter := range "rcwdl" {
			f := newFiles(t)
			f.put("/data/f", "data")
			f.ok(201, "PUT", "/data/d"+dirQ, "")
			rec := f.sasDo(sasToken{resource: "s", perms: string(letter)}, c.method, c.target, c.kv...)
			if strings.ContainsRune(c.letters, letter) {
				if rec.Code >= 300 {
					t.Errorf("%s with %c = %d %s", c.what, letter, rec.Code, rec.Body)
				}
			} else if rec.Code != 403 || rec.Header().Get("x-ms-error-code") != mismatch {
				t.Errorf("%s with %c = %d %s, want it refused", c.what, letter, rec.Code, rec.Body)
			}
		}
	}
}

func TestWhatAFileSASReaches(t *testing.T) {
	f := newFiles(t)
	f.put("/data/f", "data")
	f.put("/data/g", "other")
	f.ok(201, "PUT", "/data/d"+dirQ, "")
	all := sasToken{resource: "f", perms: "rcwdl"}
	if rec := f.sasDo(all, "GET", "/data/f"); rec.Code != 200 || rec.Body.String() != "data" {
		t.Errorf("read = %d %s", rec.Code, rec.Body)
	}
	wantStatus(t, "another file", f.sasFor(all, "/data/f", "GET", "/data/g"), 403, "AuthenticationFailed")
	for _, target := range []string{"/data" + dirQ + "&comp=list", "/data/d" + dirQ, "/data/d" + dirQ + "&comp=listhandles"} {
		wantStatus(t, target, f.sasDo(all, "GET", target), 403, "AuthorizationResourceTypeMismatch")
	}
	share := sasToken{resource: "s", perms: "rcwdl"}
	wantStatus(t, "another share", f.sasFor(share, "/data", "GET", "/more/f"), 403, "AuthenticationFailed")
	wantStatus(t, "list shares", f.sasFor(share, "/data", "GET", "/?comp=list"), 403, "AuthorizationResourceTypeMismatch")

	// "You can't grant permissions to read or write share properties or
	// metadata by using a service SAS", or to delete a share.
	for _, c := range [][2]string{{"GET", ""}, {"PUT", ""}, {"DELETE", ""}, {"PUT", "&comp=metadata"}, {"PUT", "&comp=properties"},
		{"GET", "&comp=acl"}, {"PUT", "&comp=acl"}, {"GET", "&comp=stats"}, {"PUT", "&comp=snapshot"}, {"PUT", "&comp=lease"}} {
		wantStatus(t, c[0]+c[1], f.sasDo(share, c[0], "/data?restype=share"+c[1]), 403, mismatch)
	}
	for _, sr := range []string{"b", "c", "d"} {
		wantStatus(t, "sr="+sr, f.sasDo(sasToken{resource: sr, perms: "r"}, "GET", "/data/f"), 403, "AuthenticationFailed")
	}
	wantStatus(t, "expired", f.sasDo(sasToken{resource: "f", perms: "r", expiry: "2020-01-01"}, "GET", "/data/f"), 403, "AuthenticationFailed")
}

func TestAnAccountSASForFiles(t *testing.T) {
	for _, c := range []struct {
		what, method, target string
		kv                   []string
		level, letters       string
	}{
		{"list shares", "GET", "/?comp=list", nil, "s", "l"},
		{"service properties", "GET", "/?restype=service&comp=properties", nil, "s", "r"},
		{"create share", "PUT", "/more?restype=share", nil, "c", "cw"},
		{"share properties", "GET", "/data?restype=share", nil, "c", "r"},
		{"snapshot", "PUT", "/data?restype=share&comp=snapshot", nil, "c", "cw"},
		{"quota", "PUT", "/data?restype=share&comp=properties", []string{"x-ms-share-quota", "3"}, "c", "w"},
		{"delete share", "DELETE", "/data?restype=share", nil, "c", "d"},
		{"list files", "GET", "/data" + dirQ + "&comp=list", nil, "c", "l"},
		{"read", "GET", "/data/f", nil, "o", "r"},
		{"delete", "DELETE", "/data/f", nil, "o", "d"},
	} {
		for _, level := range "sco" {
			for _, letter := range "rcwdl" {
				f := newFiles(t)
				f.put("/data/f", "data")
				rec := f.sasDo(sasToken{services: "f", resTypes: string(level), perms: string(letter)}, c.method, c.target, c.kv...)
				want := strings.ContainsRune(c.level, level) && strings.ContainsRune(c.letters, letter)
				if got := rec.Code < 300; got != want {
					t.Errorf("%s with srt=%c sp=%c = %d %s", c.what, level, letter, rec.Code, rec.Body)
				}
			}
		}
	}
	f := newFiles(t)
	wantStatus(t, "ss=b", f.sasDo(sasToken{services: "bqt", resTypes: "sco", perms: "r"}, "GET", "/data?restype=share"), 403, "AuthorizationServiceMismatch")
}

func TestAStoredPolicyOfAShare(t *testing.T) {
	f := newFiles(t)
	f.put("/data/f", "data")
	set := func(id, perms string) {
		f.ok(200, "PUT", "/data?restype=share&comp=acl", "<SignedIdentifiers><SignedIdentifier><Id>"+id+"</Id><AccessPolicy><Expiry>"+
			sasFar+"</Expiry><Permission>"+perms+"</Permission></AccessPolicy></SignedIdentifier></SignedIdentifiers>")
	}
	set("p", "r")
	tok := sasToken{resource: "s", identifier: "p"}
	get := func() *httptest.ResponseRecorder { return f.sasDo(tok, "GET", "/data/f") }
	wantStatus(t, "policy r", get(), 200, "")
	wantStatus(t, "policy r, delete", f.sasDo(tok, "DELETE", "/data/f"), 403, mismatch)
	set("p", "l")
	wantStatus(t, "policy l", get(), 403, mismatch)
	set("q", "r")
	wantStatus(t, "policy gone", get(), 403, "AuthenticationFailed")
	// A container's policy of that name is not the share's.
	c, _ := f.a.CreateContainer("data", nil, "")
	c.policies = []AccessPolicy{{ID: "p", Permission: "r", Expiry: sasFar}}
	wantStatus(t, "the container's", get(), 403, "AuthenticationFailed")
	f.ok(202, "DELETE", "/data?restype=share", "")
	wantStatus(t, "the container's, with no share", get(), 403, "AuthenticationFailed")
}

// A rename takes the source away, so a token has to reach it too.
func TestRenamingNeedsTheSourceToo(t *testing.T) {
	src := "https://stfiles.file.storage.nimbus.localhost:4701/data/"
	f := newFiles(t)
	f.put("/data/f", "data")
	one := sasToken{resource: "f", perms: "dw"} // signed for the destination only
	wantStatus(t, "one file's token", f.sasDo(one, "PUT", "/data/g?comp=rename", "x-ms-file-rename-source", src+"f"), 403, "AuthenticationFailed")
	f.ok(200, "HEAD", "/data/f", "")
	wantStatus(t, "the share's", f.sasDo(sasToken{resource: "s", perms: "w"}, "PUT", "/data/g?comp=rename", "x-ms-file-rename-source", src+"f"), 200, "")
	// The source may carry one of its own.
	sts, _ := (&sasToken{version: "2026-10-06", resource: "f", perms: "d", expiry: sasFar}).stringToSign(sasService, f.a.Name, ServiceFile, "data", "g")
	sig, _ := Sign(f.a.Keys[0], sts)
	own := "g?sv=2026-10-06&sr=f&sp=d&se=" + sasFar + "&sig=" + url.QueryEscape(sig)
	wantStatus(t, "each its own", f.sasDo(sasToken{resource: "f", perms: "w"}, "PUT", "/data/h?comp=rename", "x-ms-file-rename-source", src+own), 200, "")
}

// ---- a bearer token and a delegation key ----

const backup = "backup"

func TestABearerTokenSaysItReadsPastPermissions(t *testing.T) {
	f := newFiles(t)
	f.put("/data/f", "data")
	tok := bearerFor("p1", homeTID)
	rec := f.raw("GET", "/data/f", "Authorization", tok)
	wantStatus(t, "no intent", rec, 400, "MissingRequiredHeader")
	if !strings.Contains(rec.Body.String(), intentHeader) {
		t.Errorf("it does not name the header: %s", rec.Body)
	}
	wantStatus(t, "another intent", f.raw("GET", "/data/f", "Authorization", tok, intentHeader, "x"), 400, "MissingRequiredHeader")
	wantStatus(t, "backup", f.raw("GET", "/data/f", "Authorization", tok, intentHeader, backup), 200, "")
	wantStatus(t, "a listing", f.raw("GET", "/data"+dirQ+"&comp=list", "Authorization", tok), 400, "MissingRequiredHeader")
	wantStatus(t, "a share", f.raw("GET", "/data?restype=share", "Authorization", tok), 200, "")
	wantStatus(t, "the shares", f.raw("GET", "/?comp=list", "Authorization", tok), 200, "")
	wantStatus(t, "a key does not need it", f.do("GET", "/data/f", ""), 200, "")
}

// Microsoft's roles, as the actions they hold.
func TestRolesDecideForABearerToken(t *testing.T) {
	reader := []string{actFiles + "read", actFileRead}
	writer := append([]string{actFiles + "write", actFileWrite}, reader...)
	for _, c := range []struct {
		name  string
		holds []string
		ok    []string
	}{
		{"nothing", nil, nil},
		{"SMB Share Reader", []string{actFiles + "read"}, nil},
		{"Privileged Reader", reader, []string{"read"}},
		{"Privileged Contributor without modifypermissions", writer, []string{"read", "write", "delete"}},
		{"Privileged Contributor", append([]string{actFiles + "modifypermissions/action"}, writer...), []string{"read", "write", "delete", "permission"}},
		{"shares/*", []string{actShares + "/read", actShares + "/write", actShares + "/delete"}, []string{"share", "quota"}},
	} {
		f := newFiles(t)
		f.put("/data/f", "data")
		f.h.Authorize = func(req RBACRequest) (bool, string) {
			if req.Container != "data" || req.Data != strings.Contains(req.Action, "ile") && strings.Contains(strings.TrimPrefix(req.Action, actFileService), "/") != strings.HasPrefix(req.Action, actShares) {
				t.Errorf("asked at %q, data %v, for %s", req.Container, req.Data, req.Action)
			}
			for _, a := range c.holds {
				if strings.EqualFold(a, req.Action) {
					return true, ""
				}
			}
			return false, "no role grants it"
		}
		for what, r := range map[string][]string{
			"read":       {"GET", "/data/f"},
			"permission": {"PUT", "/data/f?comp=properties", "x-ms-file-permission", "preserve", "x-ms-content-length", "4"},
			"write":      {"PUT", "/data/f?comp=range", "x-ms-write", "clear", "x-ms-range", "bytes=0-0"},
			"share":      {"GET", "/data?restype=share"},
			"quota":      {"PUT", "/data?restype=share&comp=properties", "x-ms-share-quota", "3"},
			"delete":     {"DELETE", "/data/never"},
		} {
			rec := f.raw(r[0], r[1], append(r[2:], "Authorization", bearerFor("p1", homeTID), intentHeader, backup)...)
			want := false
			for _, o := range c.ok {
				want = want || o == what
			}
			if got := rec.Code != 403; got != want {
				t.Errorf("%s: %s = %d %s", c.name, what, rec.Code, rec.Body)
			}
		}
	}
}

func TestCopyingAFileWithATokenNeedsToReadIt(t *testing.T) {
	f := newFiles(t)
	f.ok(201, "PUT", "/more?restype=share", "")
	f.put("/data/f", "data")
	f.h.Authorize = func(req RBACRequest) (bool, string) { return req.Container == "more", "not there" }
	src := "https://stfiles.file.storage.nimbus.localhost:4701/data/f"
	tok := []string{"Authorization", bearerFor("p1", homeTID), intentHeader, backup, "x-ms-copy-source", src}
	wantStatus(t, "source out of reach", f.raw("PUT", "/more/f", tok...), 403, "CannotVerifyCopySource")
	f.h.Authorize = func(req RBACRequest) (bool, string) {
		return req.Container == "more" || req.Action == actFiles+"read" || req.Action == actFileRead, ""
	}
	wantStatus(t, "in reach", f.raw("PUT", "/more/f", tok...), 202, "")
}

func (f filesT) mint(oid string) udKeyXML {
	f.t.Helper()
	req := mintRequest(bearerFor(oid, homeTID), keyInfo(time.Now().Add(-time.Minute), time.Now().Add(time.Hour)))
	rec := httptest.NewRecorder()
	f.h.Serve(rec, req, Target{Account: f.a.Name, Service: ServiceFile})
	var k udKeyXML
	if err := xml.Unmarshal(rec.Body.Bytes(), &k); err != nil || rec.Code != 200 {
		f.t.Fatalf("mint = %d %s", rec.Code, rec.Body)
	}
	return k
}

func delegatedTok(k udKeyXML, sr, perms string) sasToken {
	return sasToken{resource: sr, perms: perms, keyObjectID: k.OID, keyTenantID: k.TID, keyStart: k.Start, keyExpiry: k.Expiry,
		keyService: k.Service, keyVersion: k.Version, sig: k.Value}
}

func TestAUserDelegationSASForFiles(t *testing.T) {
	f := newFiles(t)
	f.put("/data/f", "data")
	k := f.mint("p1")
	same(t, "SignedService", k.Service, "f")
	wantStatus(t, "file", f.sasDo(delegatedTok(k, "f", "r"), "GET", "/data/f"), 200, "")
	wantStatus(t, "share", f.sasDo(delegatedTok(k, "s", "l"), "GET", "/data"+dirQ+"&comp=list"), 200, "")
	wantStatus(t, "no letter", f.sasDo(delegatedTok(k, "f", "r"), "DELETE", "/data/f"), 403, mismatch)
	wantStatus(t, "sr=b", f.sasDo(delegatedTok(k, "b", "r"), "GET", "/data/f"), 403, "AuthenticationFailed")

	wrong := delegatedTok(k, "f", "r")
	wrong.keyObjectID = "p2" // signed again, with a key issued to p1
	wantStatus(t, "another principal", f.sasDo(wrong, "GET", "/data/f"), 403, "AuthenticationFailed")
	blobKey := delegatedTok(k, "f", "r")
	blobKey.keyService = "b"
	wantStatus(t, "a blob key", f.sasDo(blobKey, "GET", "/data/f"), 403, "AuthenticationFailed")
	// A key really issued for blobs, and a token signed the way blobs are.
	var bk udKeyXML
	rec := httptest.NewRecorder()
	f.h.Serve(rec, mintRequest(bearerFor("p1", homeTID), keyInfo(time.Now().Add(-time.Minute), time.Now().Add(time.Hour))),
		Target{Account: f.a.Name, Service: ServiceBlob})
	_ = xml.Unmarshal(rec.Body.Bytes(), &bk)
	forBlobs := delegatedTok(bk, "f", "r")
	forBlobs.version, forBlobs.expiry = "2026-10-06", sasFar
	sig, _ := Sign(bk.Value, forBlobs.userDelegationStringToSign(f.a.Name, "data", "f"))
	q := url.Values{"sig": {sig}, "sv": {"2026-10-06"}, "sp": {"r"}, "se": {sasFar}, "sr": {"f"}, "skoid": {bk.OID}, "sktid": {bk.TID},
		"skt": {bk.Start}, "ske": {bk.Expiry}, "sks": {"b"}, "skv": {bk.Version}}
	wantStatus(t, "a key for blobs", f.raw("GET", "/data/f?"+q.Encode()), 403, "AuthenticationFailed")
	old := delegatedTok(k, "f", "r")
	old.version = "2025-05-05"
	wantStatus(t, "an old version", f.sasDo(old, "GET", "/data/f"), 403, "AuthenticationFailed")
	extra := delegatedTok(k, "f", "r")
	extra.authorizedOID = "p9" // not in the layout, so nothing signed it
	wantStatus(t, "saoid", f.sasDo(extra, "GET", "/data/f"), 403, "AuthenticationFailed")

	bound := delegatedTok(k, "f", "r")
	bound.delegatedOID = "u1"
	wantStatus(t, "bound, alone", f.sasDo(bound, "GET", "/data/f"), 403, "AuthenticationFailed")
	wantStatus(t, "bound, the wrong user", f.sasDo(bound, "GET", "/data/f", "Authorization", bearerFor("u2", homeTID)), 403, mismatch)
	wantStatus(t, "bound, the user", f.sasDo(bound, "GET", "/data/f", "Authorization", bearerFor("u1", homeTID)), 200, "")

	// The principal's roles bound what it signed.
	f.h.Authorize = func(req RBACRequest) (bool, string) {
		return req.ObjectID == "p1" && req.Container == "data" && (req.Action == actFiles+"read" || req.Action == actFileRead), "no"
	}
	wantStatus(t, "roles, read", f.sasDo(delegatedTok(k, "f", "rd"), "GET", "/data/f"), 200, "")
	wantStatus(t, "roles, delete", f.sasDo(delegatedTok(k, "f", "rd"), "DELETE", "/data/f"), 403, mismatch)
	req := mintRequest(bearerFor("p1", homeTID), keyInfo(time.Now(), time.Now().Add(time.Hour)))
	rec = httptest.NewRecorder()
	f.h.Serve(rec, req, Target{Account: f.a.Name, Service: ServiceFile})
	wantStatus(t, "mint without the action", rec, 403, mismatch)
	if !strings.Contains(rec.Body.String(), actionGenerateFileDelegationKey) {
		t.Errorf("it does not name the action: %s", rec.Body)
	}
}

func TestFilesAreNeverAnonymous(t *testing.T) {
	f := newFiles(t)
	f.put("/data/f", "data")
	for _, target := range []string{"/data/f", "/data?restype=share", "/?comp=list", "/data" + dirQ + "&comp=list"} {
		wantStatus(t, target, f.raw("GET", target), 403, "AuthenticationFailed")
	}
}

// Every request the handler serves has to be one the classifier knows, or it
// is refused to every token; and one it does not serve must not be.
func TestTheFileClassifierKnowsWhatIsServed(t *testing.T) {
	for _, method := range []string{"GET", "HEAD", "PUT", "POST", "DELETE"} {
		for _, at := range []string{"/", "/data", "/data/f", "/data/d"} {
			for _, restype := range []string{"", "service", "share", "directory"} {
				for _, comp := range []string{"", "list", "properties", "metadata", "acl", "stats", "snapshot", "lease", "undelete", "range",
					"rangelist", "copy", "rename", "listhandles", "forceclosehandles", "filepermission", "nonsense"} {
					f := newFiles(t)
					f.put("/data/f", "data")
					f.ok(201, "PUT", "/data/d"+dirQ, "")
					target := at + "?restype=" + restype + "&comp=" + comp
					r := httptest.NewRequest(method, target, nil)
					share, path := splitBlobPath(r.URL.Path)
					op, known := fileOperation(r, share, path, false)
					rec := f.do(method, target, "", "x-ms-type", "file")
					served := !strings.Contains(rec.Body.String(), "has no operation") && rec.Code != http.StatusMethodNotAllowed
					if method == "HEAD" {
						served = rec.Header().Get("x-ms-error-code") != "UnsupportedQueryParameter"
					}
					if served && !known && !(at == "/" && restype == "service") {
						t.Errorf("%s %s is served (%d) and unknown to the classifier", method, target, rec.Code)
					}
					if known && !served && !strings.Contains(op.name, "permission") {
						t.Errorf("%s %s is %q to the classifier and not served: %s", method, target, op.name, rec.Body)
					}
				}
			}
		}
	}
}
