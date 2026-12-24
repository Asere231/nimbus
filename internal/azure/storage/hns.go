package storage

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

// A hierarchical namespace: directories that are there, rather than prefixes
// that happen to repeat.
//
// A directory is a Blob whose dir is set, in the same map as the files, which
// is what makes the two endpoints one filesystem: the blob endpoint lists it,
// leases it and deletes it when empty, because it is simply there. Every path
// under it exists only while it does, so a write makes the directories above
// it (hold) and nothing but a delete takes one away.
//
// What the blob endpoint may not do is from "Known issues with Azure Data Lake
// Storage" (read 2026-12-19): no page blobs, "/" as the only delimiter, Delete
// Blob on an empty directory only, and no Put Block or Put Block List onto a
// file the dfs endpoint made. That page gives no status or code, so both are
// Nimbus's choice, the codes from the SDK's own list.

// enableHNS marks the container of an account whose isHnsEnabled is true, and
// gives what was already there its directories.
func (c *Container) enableHNS() {
	if c.hns.Load() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hns.Swap(true) {
		return
	}
	var all []*Blob
	for _, b := range c.blobs {
		all = append(all, b)
	}
	for _, b := range all {
		c.hold(b)
	}
}

// hold gives a path about to be stored the directories above it and an owner.
// What it replaces keeps its ACL: writing a file does not change who may read
// it. The caller has the lock.
func (c *Container) hold(b *Blob) {
	if !c.hns.Load() {
		return
	}
	parent := c.rootOf()
	for _, dir := range parents(b.Name) {
		d := c.blobs[dir]
		if d == nil {
			d = &Blob{Name: dir, dir: true, BlobType: "BlockBlob", Metadata: map[string]string{},
				ETag: newETag(), Modified: time.Now().UTC(), posix: childPosix(parent, true, 0o777, defaultUmask)}
			c.blobs[dir] = d
		}
		if d.posix == nil {
			d.posix = childPosix(parent, d.dir, defaultMode(d.dir), defaultUmask)
		}
		parent = d.posix
	}
	if old := c.blobs[b.Name]; b.posix == nil && old != nil {
		b.posix = old.posix
	}
	if b.posix == nil {
		b.posix = childPosix(parent, b.dir, defaultMode(b.dir), defaultUmask)
	}
}

func (c *Container) rootOf() *posix {
	if c.root == nil {
		return rootPosix()
	}
	return c.root
}

// rootPath is the filesystem's root directory, which is not stored as a path.
func (c *Container) rootPath() *Blob {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return &Blob{dir: true, BlobType: "BlockBlob", ETag: c.ETag, Modified: c.Modified, posix: c.rootOf()}
}

// parents lists the directories above a path, outermost first.
func parents(name string) []string {
	var out []string
	for i, r := range name {
		if r == '/' {
			out = append(out, name[:i])
		}
	}
	return out
}

func parentOf(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[:i]
	}
	return ""
}

// setPosix replaces a path's ownership and ACL; "" is the root directory.
func (c *Container) setPosix(name string, p *posix) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if name == "" {
		c.root = p
	} else if b := c.blobs[name]; b != nil {
		b.posix = p
	}
}

// under lists a directory's descendants, "" being the whole filesystem. "/"
// sorts lowest, as Microsoft documents for these accounts.
func (c *Container) under(dir string) []*Blob {
	if dir != "" {
		dir += "/"
	}
	out := c.Blobs(dir)
	sort.Slice(out, func(i, j int) bool { return slashFirst(out[i].Name) < slashFirst(out[j].Name) })
	return out
}

func slashFirst(name string) string { return strings.ReplaceAll(name, "/", "\x00") }

// blockedBy names the element of a path that stops it being made: a file where
// a directory has to be.
func (c *Container) blockedBy(name string) string {
	for _, dir := range parents(name) {
		if b := c.Blob(dir); b != nil && !b.dir {
			return dir
		}
	}
	return ""
}

// goodPath refuses the names a directory tree has no place for.
func goodPath(name string) bool {
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// hnsRefuses is what the blob endpoint may not do to a hierarchical namespace.
func (c *Container) hnsRefuses(w http.ResponseWriter, r *http.Request, name, comp string) bool {
	if !c.hns.Load() {
		return false
	}
	refuse := func(status int, code, msg string) bool {
		WriteError(w, status, code, msg)
		return true
	}
	if comp == "page" || comp == "pagelist" || comp == "incrementalcopy" ||
		(r.Method == http.MethodPut && r.Header.Get("x-ms-blob-type") == "PageBlob") {
		return refuse(http.StatusConflict, "InvalidOperation",
			"Page blobs are not supported on an account with a hierarchical namespace.")
	}
	b := c.Blob(name)
	if r.Method == http.MethodDelete && b != nil && b.dir && len(c.under(name)) > 0 {
		return refuse(http.StatusConflict, "DirectoryNotEmpty",
			"Delete Blob deletes a directory only when it is empty. Delete it through the dfs endpoint with recursive=true.")
	}
	if r.Method != http.MethodPut {
		return false
	}
	switch comp {
	case "", "block", "blocklist", "appendblock":
		if !goodPath(name) {
			return refuse(http.StatusBadRequest, "InvalidResourceName",
				"A path in a hierarchical namespace has no empty, . or .. element.")
		}
		if at := c.blockedBy(name); at != "" {
			return refuse(http.StatusConflict, "ResourceTypeMismatch", at+" is a file, so nothing can be under it.")
		}
		if comp != "" && comp != "appendblock" && b != nil && b.dfs {
			return refuse(http.StatusConflict, "InvalidOperation",
				"This file was made through the dfs endpoint, so Put Block and Put Block List cannot write it. Put Blob can replace it.")
		}
	case "lease", "metadata":
		return false
	}
	if b != nil && b.dir {
		return refuse(http.StatusConflict, "ResourceTypeMismatch", name+" is a directory.")
	}
	return false
}

// setPathHeaders are what both endpoints say about a path in a hierarchical
// namespace.
func setPathHeaders(w http.ResponseWriter, b *Blob) {
	if b.posix == nil {
		return
	}
	w.Header().Set("x-ms-resource-type", resourceType(b))
	w.Header().Set("x-ms-owner", b.posix.Owner)
	w.Header().Set("x-ms-group", b.posix.Group)
	w.Header().Set("x-ms-permissions", b.posix.permissions())
}

func resourceType(b *Blob) string {
	if b.dir {
		return "directory"
	}
	return "file"
}

// made lists what a write would create, so that the caller who made it can be
// given it afterwards.
func (c *Container) missing(name string) []string {
	var out []string
	for _, p := range append(parents(name), name) {
		if p != "" && c.Blob(p) == nil {
			out = append(out, p)
		}
	}
	return out
}

// giveTo makes a principal the owner of what its request created. A Shared Key
// request, and one with a SAS signed by a key, leaves $superuser there.
func (c *Container) giveTo(oid string, names []string) (any bool) {
	for _, n := range names {
		if b := c.Blob(n); b != nil && b.posix != nil && b.posix.Owner == superuser {
			c.setPosix(n, b.posix.chown(oid, ""))
			any = true
		}
	}
	return any
}
