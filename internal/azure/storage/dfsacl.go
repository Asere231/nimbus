package storage

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// POSIX ownership and access control lists, on an account with a
// hierarchical namespace.
//
// They are KEPT: stored, inherited, returned and persisted, exactly as a
// client wrote them. They do not DECIDE. In Azure an ACL is consulted only for
// a Microsoft Entra caller whose roles did not already allow the request, and
// Nimbus stops at the roles -- so an ACL never grants anything here, which is
// the direction that cannot let somebody in by mistake.
//
// The grammar and the defaults are from Path - Create and Path - Update
// (learn.microsoft.com/rest/api/storageservices/datalakestoragegen2/path) and
// "Access control lists in Azure Data Lake Storage", read 2026-12-19.

// superuser owns whatever a Shared Key or SAS request makes.
const superuser = "$superuser"

// maxACL is the documented limit: 32 entries in each of the two lists.
const maxACL = 32

// posix is one path's owner, group and ACL. Never changed in place, so a
// snapshot and a reader may share it.
type posix struct {
	Owner  string `json:"owner"`
	Group  string `json:"group"`
	ACL    string `json:"acl"`
	Sticky bool   `json:"sticky,omitempty"`
}

// aclEntry is "[default:]kind:id:perm".
type aclEntry struct {
	def            bool
	kind, id, perm string
}

var permPattern = regexp.MustCompile(`^[r-][w-][x-]$`)

// parseACL reads an x-ms-acl value. withPerms is false for the "remove" mode
// of a recursive change, whose entries name no permissions.
func parseACL(s string, withPerms bool) ([]aclEntry, error) {
	var out []aclEntry
	seen, count := map[string]bool{}, map[bool]int{}
	for _, raw := range strings.Split(s, ",") {
		raw = strings.TrimSpace(raw)
		f := strings.Split(raw, ":")
		e := aclEntry{}
		if f[0] == "default" {
			e.def, f = true, f[1:]
		}
		if len(f) == 2 && !withPerms {
			f = append(f, "")
		}
		if len(f) != 3 {
			return nil, fmt.Errorf("%q is not [scope:]type:id:permissions", raw)
		}
		e.kind, e.id, e.perm = f[0], f[1], f[2]
		switch {
		case e.kind != "user" && e.kind != "group" && e.kind != "mask" && e.kind != "other":
			return nil, fmt.Errorf("%q names type %q, which is not user, group, mask or other", raw, e.kind)
		case (e.kind == "mask" || e.kind == "other") && e.id != "":
			return nil, fmt.Errorf("%q: a %s entry names nobody", raw, e.kind)
		case withPerms && !permPattern.MatchString(e.perm):
			return nil, fmt.Errorf("%q: permissions are three characters, r w x or -", raw)
		case !withPerms && e.perm != "":
			return nil, fmt.Errorf("%q: an entry to remove carries no permissions", raw)
		case seen[e.key()]:
			return nil, fmt.Errorf("%q appears twice", e.key())
		}
		seen[e.key()] = true
		if count[e.def]++; count[e.def] > maxACL {
			return nil, fmt.Errorf("an ACL has at most %d entries", maxACL)
		}
		out = append(out, e)
	}
	return out, nil
}

func (e aclEntry) key() string {
	k := e.kind + ":" + e.id
	if e.def {
		return "default:" + k
	}
	return k
}

// formatACL writes the entries in POSIX order, the access list first.
func formatACL(es []aclEntry) string {
	rank := func(e aclEntry) int {
		n := map[string]int{"user": 0, "group": 2, "mask": 4, "other": 5}[e.kind]
		if e.id != "" {
			n++
		}
		if e.def {
			n += 10
		}
		return n
	}
	es = append([]aclEntry(nil), es...)
	sort.SliceStable(es, func(i, j int) bool {
		if a, b := rank(es[i]), rank(es[j]); a != b {
			return a < b
		}
		return es[i].id < es[j].id
	})
	parts := make([]string, len(es))
	for i, e := range es {
		parts[i] = e.key() + ":" + e.perm
	}
	return strings.Join(parts, ",")
}

func (p *posix) entries() []aclEntry {
	es, _ := parseACL(p.ACL, true)
	return es
}

func (p *posix) with(es []aclEntry) *posix {
	q := *p
	q.ACL = formatACL(es)
	return &q
}

func aceFor(es []aclEntry, def bool, kind, id string) *aclEntry {
	for i := range es {
		if es[i].def == def && es[i].kind == kind && es[i].id == id {
			return &es[i]
		}
	}
	return nil
}

// permissions is the short form, "rwxr-x---". As in POSIX the group's place
// shows the mask when there is one, and a "+" says there is more to the ACL.
func (p *posix) permissions() string {
	es := p.entries()
	out, extended := "", false
	group := "group"
	for _, e := range es {
		if !e.def && (e.id != "" || e.kind == "mask") {
			extended = true
		}
	}
	if aceFor(es, false, "mask", "") != nil {
		group = "mask"
	}
	for _, kind := range []string{"user", group, "other"} {
		if e := aceFor(es, false, kind, ""); e != nil {
			out += e.perm
		} else {
			out += "---"
		}
	}
	if p.Sticky && len(out) == 9 {
		last := "T"
		if out[8] == 'x' {
			last = "t"
		}
		out = out[:8] + last
	}
	if extended {
		out += "+"
	}
	return out
}

// mode is nine permission bits and the sticky one.
type mode uint16

// parseMode reads the two spellings x-ms-permissions and x-ms-umask take:
// four octal digits, or "rwxr-x---" with t or T for the sticky bit.
func parseMode(s string) (mode, bool) {
	if len(s) == 4 && strings.Trim(s, "01234567") == "" {
		n, err := strconv.ParseUint(s, 8, 16)
		return mode(n), err == nil && n <= 0o1777
	}
	if len(s) != 9 {
		return 0, false
	}
	var m mode
	for i, c := range s {
		bit := mode(1) << (8 - i)
		switch {
		case c == '-':
		case c == rune("rwxrwxrwx"[i]):
			m |= bit
		case i == 8 && c == 't':
			m |= bit | 0o1000
		case i == 8 && c == 'T':
			m |= 0o1000
		default:
			return 0, false
		}
	}
	return m, true
}

func (m mode) triple(shift uint) string {
	b := []byte("---")
	for i, c := range "rwx" {
		if m>>(shift+2-uint(i))&1 == 1 {
			b[i] = byte(c)
		}
	}
	return string(b)
}

// chmod replaces the three base permissions and keeps everybody else's.
func (p *posix) chmod(m mode) *posix {
	es := p.entries()
	set := func(kind string, shift uint) {
		if e := aceFor(es, false, kind, ""); e != nil {
			e.perm = m.triple(shift)
		} else {
			es = append(es, aclEntry{kind: kind, perm: m.triple(shift)})
		}
	}
	set("user", 6)
	if aceFor(es, false, "mask", "") != nil {
		set("mask", 3)
	} else {
		set("group", 3)
	}
	set("other", 0)
	q := p.with(es)
	q.Sticky = m&0o1000 != 0
	return q
}

// rootPosix is what a filesystem's root directory has until somebody changes
// it.
func rootPosix() *posix {
	return (&posix{Owner: superuser, Group: superuser}).chmod(0o750)
}

// childPosix is what a new path gets from the directory it is made in.
//
// With a default ACL on the parent: "A child directory's default ACL and
// access ACL. A child file's access ACL (files don't have a default ACL)."
// Without one, the permissions less the umask: "p & ^u ... The default
// permission is 0777 for a directory and 0666 for a file. The default umask is
// 0027." The owning group is the parent directory's.
func childPosix(parent *posix, dir bool, perm, umask mode) *posix {
	p := &posix{Owner: superuser, Group: parent.Group}
	var es []aclEntry
	for _, e := range parent.entries() {
		if !e.def {
			continue
		}
		if dir {
			es = append(es, e)
		}
		e.def = false
		es = append(es, e)
	}
	if len(es) > 0 {
		return p.with(es)
	}
	return p.chmod(perm &^ umask)
}

func defaultMode(dir bool) mode {
	if dir {
		return 0o777
	}
	return 0o666
}

const defaultUmask mode = 0o027

// replaceACL is setAccessControl's x-ms-acl and the recursive "set" mode:
// the scopes named are replaced, and a scope that is named needs its owner,
// group and other -- which the default scope takes from the access one when
// only named entries were given, as setfacl does.
func replaceACL(p *posix, es []aclEntry, dir, whole bool) (*posix, error) {
	var access, def []aclEntry
	for _, e := range es {
		if e.def {
			def = append(def, e)
		} else {
			access = append(access, e)
		}
	}
	if len(def) > 0 && !dir {
		if whole {
			return nil, fmt.Errorf("a file has no default ACL")
		}
		def = nil // a recursive change gives its default entries to directories only
	}
	if whole || len(access) > 0 {
		for _, kind := range []string{"user", "group", "other"} {
			if aceFor(access, false, kind, "") == nil {
				return nil, fmt.Errorf("the ACL must have an entry for the owning user, the owning group and other; %s:: is missing", kind)
			}
		}
	}
	for _, e := range p.entries() {
		switch {
		case !e.def && len(access) == 0, e.def && len(def) == 0 && !whole && dir:
			es = append(es, e)
		}
	}
	if !dir {
		es = dropDefault(es)
	}
	return p.with(complete(es)), nil
}

func dropDefault(es []aclEntry) []aclEntry {
	var out []aclEntry
	for _, e := range es {
		if !e.def {
			out = append(out, e)
		}
	}
	return out
}

// complete fills a default scope's missing base entries from the access one
// and gives each scope with named entries the mask POSIX requires.
func complete(es []aclEntry) []aclEntry {
	hasDef := false
	for _, e := range es {
		hasDef = hasDef || e.def
	}
	if hasDef {
		for _, kind := range []string{"user", "group", "other"} {
			if a := aceFor(es, false, kind, ""); a != nil && aceFor(es, true, kind, "") == nil {
				es = append(es, aclEntry{def: true, kind: kind, perm: a.perm})
			}
		}
	}
	for _, def := range []bool{false, true} {
		named, union := false, []byte("---")
		for _, e := range es {
			if e.def != def || e.kind == "other" || e.kind == "mask" || (e.kind == "user" && e.id == "") {
				continue
			}
			named = named || e.id != ""
			for i := range union {
				if e.perm[i] != '-' {
					union[i] = e.perm[i]
				}
			}
		}
		if named && aceFor(es, def, "mask", "") == nil {
			es = append(es, aclEntry{def: def, kind: "mask", perm: string(union)})
		}
	}
	return es
}

// changeACL is one path's share of a recursive change.
func changeACL(p *posix, how string, es []aclEntry, dir bool) (*posix, error) {
	if how == "set" {
		return replaceACL(p, es, dir, false)
	}
	cur := p.entries()
	for _, e := range es {
		if e.def && !dir {
			continue
		}
		at := aceFor(cur, e.def, e.kind, e.id)
		if how == "modify" {
			if at != nil {
				at.perm = e.perm
			} else {
				cur = append(cur, e)
			}
			continue
		}
		if !e.def && e.id == "" && e.kind != "mask" {
			return nil, fmt.Errorf("%s cannot be removed: every path has one", e.key())
		}
		var kept []aclEntry
		for _, c := range cur {
			if c.key() != e.key() {
				kept = append(kept, c)
			}
		}
		cur = kept
	}
	return p.with(complete(cur)), nil
}

// requestPosix applies the ownership and permission headers a create may
// carry. Nothing has been written when it refuses.
func requestPosix(w http.ResponseWriter, r *http.Request, parent *posix, dir bool) (*posix, bool) {
	bad := func(hdr string, why string) (*posix, bool) {
		WriteError(w, 400, "InvalidHeaderValue", hdr+": "+why)
		return nil, false
	}
	perm, umask := defaultMode(dir), defaultUmask
	var ok bool
	if v := r.Header.Get("x-ms-umask"); v != "" {
		if umask, ok = parseMode(v); !ok || len(v) != 4 {
			return bad("x-ms-umask", strconv.Quote(v)+" is not four octal digits.")
		}
	}
	pv, av := r.Header.Get("x-ms-permissions"), r.Header.Get("x-ms-acl")
	if pv != "" && av != "" {
		return bad("x-ms-acl", "it cannot be sent with x-ms-permissions.")
	}
	if pv != "" {
		if perm, ok = parseMode(pv); !ok {
			return bad("x-ms-permissions", strconv.Quote(pv)+" is neither rwxr-x--- nor four octal digits.")
		}
	}
	p := childPosix(parent, dir, perm, umask)
	if pv != "" && len(dropDefault(parent.entries())) != len(parent.entries()) {
		p = p.chmod(perm) // the parent's default ACL came first, and the umask does not apply
	}
	if av != "" {
		es, err := parseACL(av, true)
		if err == nil {
			p, err = replaceACL(p, es, dir, true)
		}
		if err != nil {
			return bad("x-ms-acl", err.Error()+".")
		}
	}
	return p.chown(r.Header.Get("x-ms-owner"), r.Header.Get("x-ms-group")), true
}

func (p *posix) chown(owner, group string) *posix {
	q := *p
	if owner != "" {
		q.Owner = owner
	}
	if group != "" {
		q.Group = group
	}
	return &q
}
