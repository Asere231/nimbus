package storage

import (
	"net/http"
	"net/url"
	"strings"
)

// Who may do what at the dfs endpoint.
//
// The credentials are the blob endpoint's -- the same Shared Key string, the
// same SAS over /blob/{account}/..., the same tokens -- and only the
// operations are spelt differently, so this is one more classifier in front of
// the same rules.
//
// The SAS letters are Microsoft's (create-service-sas, "Permissions for a
// directory, container, or blob", read 2026-12-19) with the datalake SDK's own
// descriptions where that table speaks of blobs: add is "Append data to the
// file", move "Move any file in the directory to a new location", execute "Get
// the status (system defined properties) and ACL". No Microsoft page read
// gives the role action per dfs operation, so dfsNeed is the blob table's
// answer for the same act, and for the three acts blobs do not have, the
// action named after it.

// moveMethod is the method of the request a rename's SOURCE is judged as. No
// client sends it and nothing serves it.
const moveMethod = "MOVE"

// dfsOperation classifies a dfs request, beside serveDFS which it mirrors.
func dfsOperation(r *http.Request, fs, path string) (sasOp, bool) {
	q := r.URL.Query()
	action := q.Get("action")
	switch {
	case fs == "":
		if r.Method == http.MethodGet && q.Get("resource") == "account" {
			return sasOp{name: "list filesystems", perms: "l", level: 's', serviceCannot: true}, true
		}
		return sasOp{}, false
	case path == "" && q.Get("resource") == "filesystem":
		switch r.Method {
		case http.MethodPut:
			return sasOp{name: "create filesystem", perms: "cw", level: 'c', serviceCannot: true}, true
		case http.MethodPatch:
			return sasOp{name: "set filesystem properties", perms: "w", level: 'c', serviceCannot: true}, true
		case http.MethodDelete:
			return sasOp{name: "delete filesystem", perms: "d", level: 'c', serviceCannot: true}, true
		case http.MethodHead:
			return sasOp{name: "read filesystem properties", perms: "r", level: 'c', serviceCannot: true}, true
		case http.MethodGet:
			return sasOp{name: "list paths", perms: "l", level: 'c'}, true
		}
		return sasOp{}, false
	}
	switch r.Method {
	case moveMethod:
		return sasOp{name: "rename source", perms: "md", level: 'o'}, true
	case http.MethodPut:
		op := sasOp{name: "create path", perms: "cw", level: 'o'}
		if changesOwner(r) {
			// Giving a new path to somebody is what o is for, whichever
			// request does it. Nimbus's choice: no page speaks of it.
			op.also = 'o'
		}
		return op, true
	case http.MethodPatch:
		switch action {
		case "append", "flush":
			return sasOp{name: action + " data", perms: "wa", level: 'o'}, true
		case "setProperties":
			return sasOp{name: "set path properties", perms: "w", level: 'o'}, true
		case "setAccessControl", "setAccessControlRecursive":
			op := sasOp{name: "set access control", perms: "p", level: 'o'}
			if changesOwner(r) {
				op.perms = "o"
				if r.Header.Get("x-ms-acl") != "" || r.Header.Get("x-ms-permissions") != "" {
					op.also = 'p'
				}
			}
			return op, true
		}
	case http.MethodPost:
		return sasOp{name: "lease path", perms: leasePerms(r), level: 'o'}, true
	case http.MethodDelete:
		return sasOp{name: "delete path", perms: "d", level: 'o'}, true
	case http.MethodGet:
		return sasOp{name: "read path", perms: "r", level: 'o'}, true
	case http.MethodHead:
		switch action {
		case "getAccessControl":
			return sasOp{name: "get access control", perms: "e", level: 'o'}, true
		case "getStatus":
			return sasOp{name: "get path status", perms: "re", level: 'o'}, true
		}
		return sasOp{name: "read path", perms: "r", level: 'o'}, true
	}
	return sasOp{}, false
}

func changesOwner(r *http.Request) bool {
	return r.Header.Get("x-ms-owner") != "" || r.Header.Get("x-ms-group") != ""
}

// dfsNeed is what a dfs operation asks of a principal.
func dfsNeed(r *http.Request, op sasOp, fresh bool) need {
	switch op.name {
	case "list filesystems", "read filesystem properties":
		return one(actContainers + "/read")
	case "create filesystem", "set filesystem properties":
		return one(actContainers + "/write")
	case "delete filesystem":
		return one(actContainers + "/delete")
	case "list paths", "read path", "get path status", "get access control":
		return one(actBlobs + "read")
	case "delete path":
		return one(actBlobs + "delete")
	case "rename source":
		return need{{actBlobs + "move/action"}, {actBlobs + "read", actBlobs + "delete"}}
	case "set access control":
		n := one(actBlobs + "modifyPermissions/action")
		if op.perms == "o" {
			n = one(actBlobs + "manageOwnership/action")
			if op.also != 0 {
				n = n.and(actBlobs + "modifyPermissions/action")
			}
		}
		return n
	case "create path":
		n := one(actBlobs + "write")
		if fresh {
			n = one(actBlobs+"write", actBlobs+"add/action")
		}
		if op.also != 0 {
			n = n.and(actBlobs + "manageOwnership/action")
		}
		return n
	}
	return one(actBlobs + "write")
}

// needFor is the need of a blob or dfs request, with the one thing that
// depends on the caller: Storage Blob Data Contributor "can modify the ACL of
// items that are owned by the security principal" without the action the Owner
// role has for everybody's.
func (h *Handler) needFor(r *http.Request, a *Account, svc Service, op sasOp, fs, path, oid string) need {
	if svc == ServiceFile {
		return fileNeed(r, op)
	}
	c := a.Container(fs)
	fresh := path != "" && op.level == 'o' && (c == nil || c.Blob(path) == nil)
	if svc != ServiceDFS {
		return blobNeed(r, op, fresh)
	}
	n := dfsNeed(r, op, fresh)
	if op.name == "set access control" && !changesOwner(r) && c != nil && c.ownedBy(oid, path,
		r.URL.Query().Get("action") == "setAccessControlRecursive") {
		n = append(n, []string{actBlobs + "write"})
	}
	return n
}

func (c *Container) ownedBy(oid, path string, all bool) bool {
	b := c.Blob(path)
	if path == "" {
		b = c.rootPath()
	}
	if b == nil || b.posix == nil || !strings.EqualFold(b.posix.Owner, oid) {
		return false
	}
	if all {
		for _, d := range c.under(path) {
			if d.posix == nil || !strings.EqualFold(d.posix.Owner, oid) {
				return false
			}
		}
	}
	return true
}

// mayRename decides a rename's source. The caller's key or token speaks for
// it, being the account's or a principal's; a SAS speaks only for what it
// names, so it is asked again about the source -- the one on the source path,
// which the SDK puts there, or else the request's own.
func (h *Handler) mayRename(r *http.Request, a *Account, fs, path, rawQuery string) *accessRefusal {
	res, _ := Authenticate(r, a, ServiceDFS)
	syn := r.Clone(r.Context())
	syn.Method = moveMethod
	syn.URL = &url.URL{Path: "/" + fs + "/" + path, RawQuery: r.URL.RawQuery}
	switch res {
	case AuthSharedKey:
		return nil
	case AuthBearer:
		return h.authorizeBearer(syn, a, ServiceDFS)
	}
	if hasSourceCredential(&url.URL{RawQuery: rawQuery}) {
		syn.URL.RawQuery = rawQuery
	}
	_, ref := h.authorizeSAS(syn, a, ServiceDFS)
	return ref
}

// blobOperation classifies a request to either endpoint of the blob service.
func blobOperation(r *http.Request, svc Service, container, blob string) (sasOp, bool) {
	if svc == ServiceDFS {
		return dfsOperation(r, container, blob)
	}
	return blobSASOperation(r, container, blob)
}

// ownWhatItMade remembers what a principal's request is about to create and
// returns what gives it to them: "the owning user ... is the user who created
// the item". A rename makes nothing.
//
// For a user delegation SAS the owner is the user the token names, "If the
// object ID isn't specified ... the skoid parameter".
func (h *Handler) ownWhatItMade(r *http.Request, a *Account, fs, path, oid string) func() {
	if r.Method != http.MethodPut || r.Header.Get(renameSourceHeader) != "" {
		return func() {}
	}
	path = strings.Trim(path, "/")
	c := a.Container(fs)
	if c == nil {
		// The filesystem itself: its root directory is theirs.
		return func() {
			if c := a.Container(fs); c != nil {
				c.enableHNS()
				c.setPosix("", c.rootPath().posix.chown(oid, oid))
				h.persist(a)
			}
		}
	}
	names := c.missing(path)
	return func() {
		if c.giveTo(oid, names) {
			h.persist(a)
		}
	}
}
