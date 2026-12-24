package storage

import (
	"net/http"
	"strconv"
	"strings"
)

// What POSIX access control lists allow.
//
// On an account with a hierarchical namespace a Microsoft Entra principal has
// a second way in. "Azure determines whether a role assignment exists ... If
// access has not been explicitly granted after evaluating the role assignments
// and conditions, the ACLs are evaluated." So an ACL is asked only after the
// roles have said no, and can never take away what a role gives. An account
// key, and a SAS made with one, never meets an ACL.
//
// Which path needs which permission is the table in "Access control model in
// Azure Data Lake Storage" and "Access control lists (ACLs)", read 2026-12-24.
// The table has five acts: read, append, delete, create or update, and list.
// Every other one here is Nimbus's reading of the same rules, and each says so.
//
// Nimbus has no Microsoft Entra groups. An entry for a group, and the owning
// group's, therefore match nobody, which can refuse what Azure would allow and
// never the reverse.

// effective is what a path's ACL gives a principal, by Microsoft's "access
// check algorithm": the owner's entry with no mask, else the principal's own
// entry under the mask, else everybody else's. The page's text says the mask is
// not for "other" and its algorithm applies it; the algorithm is followed.
func (p *posix) effective(oid string) string {
	es := p.entries()
	perm := func(kind, id string) string {
		for _, e := range es {
			if !e.def && e.kind == kind && strings.EqualFold(e.id, id) {
				return e.perm
			}
		}
		return ""
	}
	if strings.EqualFold(p.Owner, oid) {
		return perm("user", "")
	}
	got := perm("user", oid)
	if got == "" {
		got = perm("other", "")
	}
	if mask := perm("mask", ""); mask != "" {
		both := []byte("---")
		for i := range both {
			if i < len(got) && got[i] == mask[i] {
				both[i] = got[i]
			}
		}
		got = string(both)
	}
	return got
}

// aclCheck is one principal's question about one filesystem.
type aclCheck struct {
	c   *Container
	oid string
}

func (q aclCheck) at(path string) *Blob {
	if path == "" {
		return q.c.rootPath()
	}
	return q.c.Blob(path)
}

// lacks says what is missing of the wanted permissions on a path, or "".
func (q aclCheck) lacks(b *Blob, want string) string {
	p := b.posix
	if p == nil { // written before the account's ACLs were kept
		p = childPosix(rootPosix(), b.dir, defaultMode(b.dir), defaultUmask)
	}
	got := p.effective(q.oid)
	for _, w := range want {
		if !strings.ContainsRune(got, w) {
			return "the ACL of /" + b.Name + " gives it " + strconv.Quote(got) + ", and this needs " + want
		}
	}
	return ""
}

// through asks for execute on every directory above a path, from the root
// down, and returns the last one that is there.
func (q aclCheck) through(path string) (last *Blob, why string) {
	last = q.at("")
	if path == "" {
		return last, ""
	}
	why = q.lacks(last, "x")
	for _, dir := range parents(path) {
		d := q.at(dir)
		if why != "" || d == nil {
			break
		}
		last, why = d, q.lacks(d, "x")
	}
	return last, why
}

// on asks for permissions on a path that is there, and execute above it. One
// that is not there is the handler's own 404, once the way to it is open.
func (q aclCheck) on(path, want string) string {
	_, why := q.through(path)
	if b := q.at(path); why == "" && b != nil {
		why = q.lacks(b, want)
	}
	return why
}

// into asks to make, replace or take away an entry of a directory: write and
// execute on the parent, or on the nearest directory above that is there.
func (q aclCheck) into(path string) string {
	parent, why := q.through(path)
	if why == "" {
		why = q.lacks(parent, "wx")
	}
	return why
}

// sticky is the sticky bit's rule: in such a directory "only the child item's
// owning user, the directory's owner, or the superuser can delete or rename a
// child item".
func (q aclCheck) sticky(path string) string {
	b, parent := q.at(path), q.at(parentOf(path))
	if b == nil || parent == nil || parent.posix == nil || !parent.posix.Sticky ||
		strings.EqualFold(parent.posix.Owner, q.oid) || (b.posix != nil && strings.EqualFold(b.posix.Owner, q.oid)) {
		return ""
	}
	return "/" + parent.Name + " has the sticky bit, and it owns neither that directory nor /" + path
}

// remove is a delete. "To delete a directory and all of its contents, the
// parent directory must have Write + Execute permissions. The directory to be
// deleted, and every directory within it, requires Read + Write + Execute."
func (q aclCheck) remove(path string) string {
	why := q.into(path)
	if why == "" {
		why = q.sticky(path)
	}
	b := q.at(path)
	if why != "" || b == nil || !b.dir {
		return why
	}
	if why = q.lacks(b, "rwx"); why != "" {
		return why
	}
	for _, d := range q.c.under(path) {
		if d.dir {
			why = q.lacks(d, "rwx")
		}
		if why == "" {
			why = q.sticky(d.Name)
		}
		if why != "" {
			return why
		}
	}
	return ""
}

// list is read and execute on the directory listed, and on every one below it
// when the listing goes into them, which the table does not speak of.
func (q aclCheck) list(dir string, deep bool) string {
	why := q.on(dir, "rx")
	if why == "" && deep {
		for _, d := range q.c.under(dir) {
			if d.dir {
				if why = q.lacks(d, "rx"); why != "" {
					break
				}
			}
		}
	}
	return why
}

// aclRefuses says why the ACLs do not let a principal do an operation, or ""
// when they do. What it does not know, an ACL does not grant. reads answers
// whether a role already lets the principal read, which appending also needs.
func (h *Handler) aclRefuses(r *http.Request, a *Account, svc Service, op sasOp, container, path, oid string, reads func() bool) string {
	c := a.Container(container)
	if (svc != ServiceBlob && svc != ServiceDFS) || c == nil || !h.settings(a).HNS {
		return "no ACL applies to it"
	}
	if oid == "" || oid == superuser {
		return "it is no principal's object id"
	}
	c.enableHNS()
	q, p := aclCheck{c, oid}, r.URL.Query()
	no := "an ACL does not grant " + op.name
	if q := r.Header; q.Get(ifTagsHeader) != "" || q.Get(srcIfTagsHeader) != "" || writesTags(r) {
		return "an ACL does not grant the use of index tags"
	}
	if p.Has("snapshot") || p.Has("versionid") || p.Has("showonly") || svc == ServiceDFS && p.Has("comp") {
		return no + " on what is not the current path"
	}
	switch op.name {
	case "list paths":
		return q.list(strings.Trim(p.Get("directory"), "/"), !strings.EqualFold(p.Get("recursive"), "false"))
	case "list blobs":
		for _, v := range p["include"] {
			for _, item := range strings.Split(v, ",") {
				switch strings.ToLower(strings.TrimSpace(item)) {
				case "", "metadata", "copy", "permissions":
				default:
					return no + " with include=" + item
				}
			}
		}
		return q.list(parentOf(p.Get("prefix")), p.Get("delimiter") != "/")
	case "read path", "read blob":
		return q.on(path, "r")
	case "get path status", "get access control":
		// The way there and nothing on the path, as POSIX has it for a file's
		// status and its ACL.
		_, why := q.through(path)
		return why
	case "append data", "flush data", "append block":
		if reads() {
			return q.on(path, "w")
		}
		return q.on(path, "rw")
	case "create path", "put blob", "copy blob", "put block", "put blocklist":
		b := q.at(path)
		if changesOwner(r) {
			return "only a superuser gives a path to somebody"
		}
		if b != nil && (r.Header.Get("x-ms-acl") != "" || r.Header.Get("x-ms-permissions") != "") && !c.ownedBy(oid, path, false) {
			return "only its owner changes the permissions of /" + path
		}
		why := q.into(path)
		if why == "" && r.Header.Get(renameSourceHeader) != "" {
			why = q.sticky(path) // what is there is replaced
		}
		return why
	case "rename source":
		why := q.into(path)
		if why == "" {
			why = q.sticky(path)
		}
		return why
	case "delete path", "delete blob":
		if path == "" {
			return "the root directory is never deleted"
		}
		return q.remove(path)
	case "set access control":
		// "An owning user can: Change the permissions of a file that they own."
		if changesOwner(r) || !c.ownedBy(oid, path, p.Get("action") == "setAccessControlRecursive") {
			return "it does not own /" + path + ", or would give it to somebody"
		}
		_, why := q.through(path)
		return why
	case "set path properties", "set blob metadata", "set blob properties", "set blob tier",
		"lease path", "lease blob", "abort copy blob":
		return q.on(path, "w")
	}
	return no
}

// rolesOrACLs is the whole of what a principal may do: its roles, and then the
// ACLs. It answers why not, or "".
func (h *Handler) rolesOrACLs(r *http.Request, a *Account, svc Service, op sasOp, container, path, oid string, n need) (string, bool) {
	facts := h.facts(r, a, svc, op.name)
	ok, why := h.grants(oid, a.Name, container, n, facts)
	if ok {
		return "", true
	}
	acl := h.aclRefuses(r, a, svc, op, container, path, oid, func() bool {
		ok, _ := h.grants(oid, a.Name, container, one(actBlobs+"read"), facts)
		return ok
	})
	if acl == "" {
		return "", true
	}
	if h.settings(a).HNS {
		why += ". Its access control lists do not allow it either: " + acl
	}
	return why, false
}

// checkSignedUser is what saoid and suoid add to a user delegation SAS: the
// end user the token is for. "In the following ways" an operation on ownership
// is held to that user (create-user-delegation-sas, read 2026-12-24), and for
// suoid the ACLs decide every operation, whatever the roles say of anybody.
func (h *Handler) checkSignedUser(r *http.Request, a *Account, svc Service, op sasOp, container, path string, tok *sasToken) *accessRefusal {
	oid := tok.signedUser()
	if oid == "" {
		return nil
	}
	no := func(why string) *accessRefusal {
		return refuse("AuthorizationPermissionMismatch", "This SAS is for user "+oid+", and "+why+".")
	}
	hns := h.settings(a).HNS
	if tok.unauthorizedOID != "" {
		if !hns {
			return no("suoid has that user's ACLs checked, which only an account with a hierarchical namespace has")
		}
		if why := h.aclRefuses(r, a, svc, op, container, path, oid, func() bool { return false }); why != "" {
			return no(why)
		}
	}
	c := a.Container(container)
	if !hns || c == nil {
		return nil
	}
	c.enableHNS()
	if owner := r.Header.Get("x-ms-owner"); owner != "" && !strings.EqualFold(owner, oid) {
		return no("x-ms-owner names somebody else, " + owner)
	}
	if group := r.Header.Get("x-ms-group"); group != "" && !strings.EqualFold(group, oid) {
		return no("must be a member of x-ms-group " + group + ". Nimbus has no Microsoft Entra groups, so nobody is")
	}
	switch op.name {
	case "delete path", "delete blob", "rename source":
		if why := (aclCheck{c, oid}).sticky(path); why != "" {
			return no(why)
		}
	case "set access control":
		if !c.ownedBy(oid, path, r.URL.Query().Get("action") == "setAccessControlRecursive") &&
			!(strings.Contains(tok.perms, "o") && strings.Contains(tok.perms, "p")) {
			return no("it does not own /" + path + ", so sp must have both o and p")
		}
	}
	return nil
}

// signedUser is the end user a user delegation SAS names, if it names one.
func (t *sasToken) signedUser() string {
	if t.unauthorizedOID != "" {
		return t.unauthorizedOID
	}
	return t.authorizedOID
}
