package storage

import (
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// dfsRename is Path - Create with x-ms-rename-source: one step that moves a
// file, or a directory with everything in it, inside a filesystem or to another
// of the same account.
//
// "By default, the destination is overwritten and if the destination already
// exists and has a lease the lease is broken." A directory that is not empty
// is the exception, and Nimbus's choice: overwriting it would delete files the
// request does not name.
func (h *Handler) dfsRename(w http.ResponseWriter, r *http.Request, a *Account, dst *Container, name, raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host != "" || !strings.HasPrefix(u.Path, "/") {
		WriteError(w, 400, "InvalidSourceUri", "x-ms-rename-source must be /{filesystem}/{path}; got "+raw+".")
		return "dfs: bad rename source"
	}
	fs, from := splitBlobPath(u.Path)
	from = strings.Trim(from, "/")
	if !emptyDFSBody(w, r) {
		return "dfs: a body on rename"
	}
	// Who may move it is settled before anything says whether it is there.
	if ref := h.mayRename(r, a, fs, from, u.RawQuery); ref != nil {
		WriteError(w, ref.status(), ref.Code, "The rename source: "+ref.Msg)
		return "dfs: rename source refused"
	}
	src := a.Container(fs)
	if src != nil {
		src.enableHNS()
	}
	var b *Blob
	if src != nil && from != "" {
		b = src.Blob(from)
	}
	if b == nil {
		WriteError(w, 404, "SourcePathNotFound", "The source path for a rename operation does not exist.")
		return ""
	}
	if copyPending(w, src, from, true) {
		return "dfs: a copy is pending in what is renamed"
	}
	if !goodPath(name) {
		WriteError(w, 400, "InvalidResourceName", "A path has no empty, . or .. element.")
		return "dfs: bad name"
	}
	if src == dst && (name == from || strings.HasPrefix(name, from+"/")) {
		WriteError(w, 409, "InvalidRenameSourcePath",
			"The source directory cannot be the same as the destination directory, nor can the destination be a subdirectory of the source directory.")
		return "dfs: rename into itself"
	}
	if p := parentOf(name); p != "" {
		if d := dst.Blob(p); d == nil {
			WriteError(w, 404, "RenameDestinationParentPathNotFound", "The parent directory of the destination path does not exist.")
			return "dfs: no destination parent"
		} else if !d.dir {
			pathConflict(w)
			return "dfs: path conflict"
		}
	}
	old := dst.Blob(name)
	if old != nil {
		if strings.TrimSpace(r.Header.Get("If-None-Match")) == "*" {
			WriteError(w, 409, "PathAlreadyExists", "The specified path already exists.")
			return "dfs: path exists"
		}
		if old.dir != b.dir {
			WriteError(w, 409, "InvalidSourceOrDestinationResourceType", "The source and destination resource type must be identical.")
			return "dfs: rename types"
		}
		if old.dir && len(dst.under(name)) > 0 {
			WriteError(w, 409, "PathAlreadyExists", "The destination directory exists and is not empty.")
			return "dfs: destination not empty"
		}
		if r.Header.Get("x-ms-lease-id") != "" && !checkLeaseForWrite(w, r, pathLease{blobLease{c: dst, b: old}}) {
			return "dfs: destination lease"
		}
	}
	if !conditionsHold(w, r, old) || !sourceConditionsHold(w, r, b) {
		return "dfs: condition not met"
	}
	if l := b.Lease; l.held(time.Now().UTC()) && r.Header.Get("x-ms-source-lease-id") != l.ID {
		WriteError(w, 412, "LeaseIdMissing", "There is currently a lease on the source and x-ms-source-lease-id does not name it.")
		return "dfs: source lease"
	}
	meta, ok := properties(w, r)
	if !ok {
		return "dfs: bad x-ms-properties"
	}
	moved := move(src, dst, from, name)
	if r.Header.Get("x-ms-properties") != "" {
		dst.mu.Lock()
		moved.Metadata = meta
		dst.mu.Unlock()
	}
	h.changed(a.Name, src.Name, "update")
	if dst != src {
		h.changed(a.Name, dst.Name, "update")
	}
	h.persist(a)
	writePathResponse(w, moved, 201)
	return ""
}

// move takes a path and what is under it out of one container and puts it in
// another, or in the same one, under both locks: a reader finds it in one place
// or the other. Ownership, ACLs and properties move with it, and its lease.
func move(src, dst *Container, from, to string) *Blob {
	locks := []*Container{src}
	if src != dst {
		locks = append(locks, dst)
		sort.Slice(locks, func(i, j int) bool { return locks[i].Name < locks[j].Name })
	}
	for _, c := range locks {
		c.mu.Lock()
		defer c.mu.Unlock()
	}
	var top *Blob
	var names []string
	for n := range src.blobs {
		if n == from || strings.HasPrefix(n, from+"/") {
			names = append(names, n)
		}
	}
	sort.Strings(names) // the directory before what is in it
	for _, n := range names {
		b := *src.blobs[n]
		b.Name = to + strings.TrimPrefix(n, from)
		delete(src.blobs, n)
		if s := src.snaps[n]; len(s) > 0 {
			delete(src.snaps, n)
			for _, one := range s {
				one.Name = b.Name
			}
			if dst.snaps == nil {
				dst.snaps = map[string][]*Blob{}
			}
			dst.snaps[b.Name] = s
		}
		if n == from {
			b.ETag = newETag()
			top = &b
		}
		// "The existing destination blob or empty directory is
		// soft-deleted and the source replaces it."
		if old := dst.blobs[b.Name]; old != nil && dst.hns.Load() {
			if k := dst.keep(); k.days > 0 && !old.uncommitted {
				if dst.gone == nil {
					dst.gone = map[string]*Blob{}
				}
				dst.gone[b.Name] = marked(old, deletedFor(k.days, k.now()))
			}
		}
		dst.blobs[b.Name] = &b
	}
	return top
}
