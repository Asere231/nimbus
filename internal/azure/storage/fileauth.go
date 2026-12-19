package storage

import (
	"net/http"
	"net/url"
	"strings"
)

// Who may do what to a file share.
//
// The operations are classified once, here beside the routing in files.go,
// and both credentials that carry permissions read that: a SAS its letter, a
// bearer token its role's actions.

// renameMethod stands for the source's half of a rename, which is a request of
// its own to whatever authorizes it.
const renameMethod = "RENAME"

// fileOperation classifies a File service request for a SAS. The letters and
// levels are Microsoft's (create-account-sas's File table and
// create-service-sas's permissions for a file and for a share, read
// 2026-12-19).
//
// The table leaves out leases, handles, ACLs, permissions, Set Directory or
// File Properties and Rename Directory. Those are Nimbus's reading: what reads
// needs r and what writes needs w.
//
// fresh is whether the file addressed does not exist yet: c makes one and only
// w replaces one.
func fileOperation(r *http.Request, share, path string, fresh bool) (sasOp, bool) {
	q := r.URL.Query()
	restype, comp := strings.ToLower(q.Get("restype")), strings.ToLower(q.Get("comp"))
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	put, del := r.Method == http.MethodPut, r.Method == http.MethodDelete
	make := "w"
	if fresh {
		make = "cw"
	}
	op := func(name, perms string) (sasOp, bool) { return sasOp{name: name, perms: perms, level: 'o'}, true }
	pick := func(read, write string) (sasOp, bool) {
		if get {
			return op(read, "r")
		}
		return op(write, "w")
	}

	switch {
	case share == "" && restype == "service" && get:
		return sasForbidden("get file service properties", "r", 's'), true
	case share == "" && restype == "service" && put:
		return sasForbidden("set file service properties", "w", 's'), true
	case share == "" && comp == "list" && get:
		return sasForbidden("list shares", "l", 's'), true
	case share == "":
		return sasOp{}, false

	case restype == "share" && path == "":
		// "You can't grant permissions to read or write share properties or
		// metadata by using a service SAS", nor to delete a share.
		switch {
		case comp == "filepermission":
			out, _ := pick("get permission", "create permission")
			out.level = 'c'
			return out, get || put
		case put && (comp == "" || comp == "snapshot"):
			return sasForbidden(map[string]string{"": "create share", "snapshot": "snapshot share"}[comp], "cw", 'c'), true
		case put && comp == "undelete":
			return sasForbidden("restore share", "w", 'c'), true
		case put && comp == "lease":
			return sasForbidden("lease share", "w", 'c'), true
		case put && (comp == "metadata" || comp == "properties" || comp == "acl"):
			return sasForbidden("set share "+comp, "w", 'c'), true
		case del && comp == "":
			return sasForbidden("delete share", "d", 'c'), true
		case get && (comp == "" || comp == "metadata" || comp == "acl" || comp == "stats"):
			return sasForbidden("get share properties", "r", 'c'), true
		}

	case restype == "directory":
		switch {
		case get && comp == "list":
			return sasOp{name: "list directories and files", perms: "l", level: 'c'}, true
		case put && comp == "":
			return op("create directory", "cw")
		case del && comp == "":
			return op("delete directory", "d")
		case (put && comp == "rename") || r.Method == renameMethod:
			return op("rename directory", "w")
		case comp == "listhandles", comp == "forceclosehandles":
			out, _ := pick("list handles", "force close handles")
			return out, (get && comp == "listhandles") || (put && comp == "forceclosehandles")
		case (get && comp == "") || (comp == "metadata" && (get || put)) || (put && comp == "properties"):
			return pick("get directory properties", "set directory properties")
		}

	case restype == "" && path != "":
		switch {
		case put && comp == "" && r.Header.Get(copySourceHeader) != "":
			return op("copy file", make)
		case put && comp == "":
			return op("create file", make)
		case del && comp == "":
			return op("delete file", "d")
		case (put && comp == "rename") || r.Method == renameMethod:
			return op("rename file", "dw")
		case put && comp == "range":
			return op("put range", "w")
		case put && comp == "lease":
			return op("lease file", "w")
		case put && comp == "copy":
			return op("abort copy file", "w")
		case get && comp == "rangelist":
			return op("list ranges", "r")
		case comp == "listhandles", comp == "forceclosehandles":
			out, _ := pick("list handles", "force close handles")
			return out, (get && comp == "listhandles") || (put && comp == "forceclosehandles")
		case get && comp == "":
			return op("get file", "r")
		case (comp == "metadata" && (get || put)) || (put && comp == "properties"):
			return pick("get file properties", "set file properties")
		}
	}
	return sasOp{}, false
}

// fileIsNew says whether there is no file at a path, which is when c is enough.
func (a *Account) fileIsNew(r *http.Request, share, path string) bool {
	s := a.Share(share)
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, n := s.find(filePath(path, r.Header.Get("x-ms-allow-trailing-dot")))
	return n == nil
}

const (
	actFileService = actStorage + "fileServices/"
	actShares      = actFileService + "shares"
	actFiles       = actFileService + "fileShares/files/"
	actFileRead    = actFileService + "readFileBackupSemantics/action"
	actFileWrite   = actFileService + "writeFileBackupSemantics/action"
)

// fileNeed is Microsoft's file table. Every deletion is a write there. Each
// file action comes with its backup semantics, which is what the request
// declares with x-ms-file-request-intent.
func fileNeed(r *http.Request, op sasOp) need {
	switch op.name {
	case "get file service properties":
		return one(actFileService + "read")
	case "set file service properties":
		return one(actFileService + "write")
	case "list shares", "get share properties":
		return one(actShares + "/read")
	case "delete share":
		return one(actShares + "/delete")
	case "restore share":
		return one(actShares + "/restore/action")
	case "lease share":
		return one(actShares + "/lease/action")
	case "create share", "snapshot share", "set share metadata", "set share properties", "set share acl":
		return one(actShares + "/write")
	case "create permission":
		return one(actFiles + "modifypermissions/action").and(actFileWrite)
	case "get permission", "list directories and files", "get directory properties", "get file properties",
		"get file", "list ranges", "list handles":
		return one(actFiles + "read").and(actFileRead)
	}
	n := one(actFiles + "write").and(actFileWrite)
	// "and modifypermissions/action if x-ms-file-permission or
	// x-ms-file-permission-key is included", on three rows.
	switch q := strings.ToLower(r.URL.Query().Get("comp")); {
	case op.name == "copy file", q == "properties":
		if r.Header.Get("x-ms-file-permission") != "" || r.Header.Get("x-ms-file-permission-key") != "" {
			n = n.and(actFiles + "modifypermissions/action")
		}
	}
	return n
}

const intentHeader = "x-ms-file-request-intent"

// missingIntent refuses a bearer request about files that does not say it
// means to read or write past a file's own permissions, which is the only way
// a token reaches a file over REST: "Required if Authorization header
// specifies an OAuth token. Acceptable value is backup." The pages about
// shares and the service do not have the header. Its code is Nimbus's choice.
func missingIntent(r *http.Request, op sasOp) *accessRefusal {
	if op.serviceCannot || strings.EqualFold(r.Header.Get(intentHeader), "backup") {
		return nil
	}
	return &accessRefusal{Status: http.StatusBadRequest, Code: "MissingRequiredHeader", Msg: op.name +
		" with a bearer token needs the header " + intentHeader + ": backup. In the SDKs that is token_intent=\"backup\", " +
		"and in az --enable-file-backup-request-intent."}
}

// mayRenameFrom decides a rename's source, as mayRename does for a directory
// tree of blobs. The SDK leaves the token off the source, so the request's own
// is asked about it unless the source's URL has one.
func (h *Handler) mayRenameFrom(r *http.Request, a *Account, u *url.URL) *accessRefusal {
	if res, _ := Authenticate(r, a, ServiceFile); res != AuthSAS {
		return nil // a key is the account's, and a token's actions are the share's
	}
	q := r.URL.Query()
	if hasSourceCredential(u) {
		q = u.Query()
	}
	q.Set("restype", r.URL.Query().Get("restype"))
	q.Del("comp")
	syn := r.Clone(r.Context())
	syn.Method = renameMethod
	syn.URL = &url.URL{Path: u.Path, RawQuery: q.Encode()}
	_, ref := h.authorizeSAS(syn, a, ServiceFile)
	return ref
}

// fileStringToSign is the two layouts of a SAS for a file or a share. Both
// have fewer fields than a blob's: no sr, no snapshot, no encryption scope.
// Reproduced on 2026-12-19 from tokens azure-storage-file-share 12.27.1 signed
// with a known key, and they match Microsoft's two pages.
func (t *sasToken) fileStringToSign(account, share, path string) string {
	res := "/file/" + account + "/" + share
	if t.resource == "f" && path != "" {
		res += "/" + path
	}
	fields := []string{t.perms, t.start, t.expiry, res}
	if t.keyObjectID != "" {
		fields = append(fields, t.keyObjectID, t.keyTenantID, t.keyStart, t.keyExpiry, t.keyService, t.keyVersion,
			t.delegatedTenant, t.delegatedOID)
	} else {
		fields = append(fields, t.identifier)
	}
	fields = append(fields, t.ip, t.protocol, t.version, t.rscc, t.rscd, t.rsce, t.rscl, t.rsct)
	return strings.Join(fields, "\n")
}

// policy finds a stored access policy of the share.
func (s *Share) policy(id string) (AccessPolicy, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.policies {
		if p.ID == id {
			return p, true
		}
	}
	return AccessPolicy{}, false
}
