package storage

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Copy File, and renaming a file or a directory.

// copyOfFile finds a file to copy from, in a share or in a snapshot of one.
// What comes back is a copy, so nothing has to stay locked to read it.
func (a *Account) copyOfFile(share, path string, q url.Values) *node {
	s := a.Share(share)
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s
	if raw := q.Get("sharesnapshot"); raw != "" {
		t, ok := parseSnapshotTime(raw)
		if at = s.at(t); !ok || at == nil {
			return nil
		}
	}
	if _, n := at.find(path); n != nil && !n.dir() {
		return n.clone()
	}
	return nil
}

// nodeOfBlob and blobOfNode let a file be copied from a blob, and a blob from a
// file. They keep the properties both have.
func nodeOfBlob(b *Blob) *node {
	n := &node{Name: b.Name, Size: int64(len(b.Content)), Metadata: copyMeta(b.Metadata),
		ContentType: contentTypeOf(b), ContentMD5: b.ContentMD5, Encoding: b.Encoding, Language: b.Language,
		Cache: b.CacheControl, Disposition: b.Disposition, whole: true}
	// The blob's own bytes may be changed in place by a page write.
	n.data = n.data.write(0, append([]byte(nil), b.Content...))
	return n
}

func blobOfNode(n *node) *Blob {
	content := &bytesWriter{make([]byte, 0, n.Size)}
	_ = n.data.read(content, 0, n.Size)
	return &Blob{Name: n.Name, BlobType: "BlockBlob", Content: content.b, Metadata: copyMeta(n.Metadata),
		ContentType: n.ContentType, ContentMD5: n.ContentMD5, Encoding: n.Encoding, Language: n.Language,
		CacheControl: n.Cache, Disposition: n.Disposition, ETag: n.ETag, Modified: n.Modified}
}

type bytesWriter struct{ b []byte }

func (w *bytesWriter) Write(p []byte) (int, error) { w.b = append(w.b, p...); return len(p), nil }

// prepareCopy is Copy File. Every source is in this Nimbus, so the copy is done
// when it is answered, and its status is success from the start.
func (c *fileCall) prepareCopy() (func() func(), bool) {
	if !emptyBody(c.w, c.r) {
		return nil, false
	}
	times, ok := requestTimes(c.w, c.r)
	if !ok {
		return nil, false
	}
	blob, src, ok := c.h.openCopySource(c.w, c.r, c.a, true)
	if !ok {
		return nil, false
	}
	if blob != nil {
		src = nodeOfBlob(blob)
	}
	return func() func() {
		parent, n := c.s.find(c.path)
		if !c.replaceable(parent, n, src.Size) {
			return nil
		}
		if n == nil {
			n = c.s.add(parent, leafOf(c.path), false)
		} else { // the same file, with other content
			n.Copies++
			n.touch()
			n.LastWrite = n.Modified
		}
		n.Size, n.data, n.pending, n.whole, n.file = src.Size, src.data, nil, true, ""
		n.ContentType, n.ContentMD5, n.Encoding, n.Language, n.Cache, n.Disposition =
			src.ContentType, src.ContentMD5, src.Encoding, src.Language, src.Cache, src.Disposition
		n.Metadata = src.Metadata
		if m := metadataFrom(c.r.Header); len(m) > 0 {
			n.Metadata = m
		}
		n.setTimes(times)
		n.CopyID, n.CopySource, n.CopyCompleted = newRequestID(), c.r.Header.Get(copySourceHeader), time.Now().UTC()
		id, etag, modified := n.CopyID, n.ETag, n.Modified
		return func() {
			c.h.store.SaveShares(c.a)
			c.w.Header().Set("x-ms-copy-id", id)
			c.w.Header().Set("x-ms-copy-status", "success")
			c.wrote(http.StatusAccepted, etag, modified)
		}
	}, true
}

// abortCopy always finds nothing to abort: a copy here is never pending.
func (c *fileCall) abortCopy() func() {
	if !strings.EqualFold(c.r.Header.Get("x-ms-copy-action"), "abort") {
		WriteError(c.w, 400, "MissingRequiredHeader", "Abort Copy File needs x-ms-copy-action: abort.")
		return nil
	}
	if _, _, ok := c.file(); !ok {
		return nil
	}
	WriteError(c.w, http.StatusConflict, "NoPendingCopyOperation", "There is currently no pending copy operation.")
	return nil
}

// renameSource reads x-ms-file-rename-source: a URL in this share.
func (c *fileCall) renameSource() (string, bool) {
	raw := c.r.Header.Get("x-ms-file-rename-source")
	u, err := url.Parse(raw)
	if raw == "" || err != nil || u.Host == "" {
		WriteError(c.w, 400, "InvalidHeaderValue", "x-ms-file-rename-source must be the full URL of what is renamed; got "+strconv.Quote(raw)+".")
		return "", false
	}
	account, svc, ok := c.h.sourceHost(u.Host)
	share, path := splitBlobPath(u.Path)
	if !ok || svc != ServiceFile || !strings.EqualFold(account, c.a.Name) || !strings.EqualFold(share, c.base.Name) {
		WriteError(c.w, 400, "RenameAcrossAccountsAndSharesNotSupported",
			"REST Rename doesn't support renaming a file between different accounts or shares.")
		return "", false
	}
	return filePath(path, c.r.Header.Get("x-ms-source-allow-trailing-dot")), true
}

func isTrue(v string) bool { return strings.EqualFold(v, "true") }

func (c *fileCall) rename() func() {
	from, ok := c.renameSource()
	if !ok {
		return nil
	}
	times, ok := requestTimes(c.w, c.r)
	if !ok {
		return nil
	}
	replace := isTrue(c.r.Header.Get("x-ms-file-rename-replace-if-exists"))
	if isTrue(c.r.Header.Get("x-ms-file-rename-ignore-readonly")) && !replace {
		WriteError(c.w, 400, "InvalidHeaderValue",
			"x-ms-file-rename-ignore-readonly needs x-ms-file-rename-replace-if-exists: true.")
		return nil
	}
	was, n := c.s.find(from)
	switch {
	case n == nil || was == nil:
		return c.notFound()
	case n.dir() != c.dir:
		return c.wrongType(map[bool]string{true: "directory", false: "file"}[n.dir()])
	case !c.dir && !checkLease(c.w, c.r.Header.Get("x-ms-source-lease-id"), n.held(), true):
		return nil
	}
	parent, old := c.s.find(c.path)
	if c.dir && strings.HasPrefix(strings.ToLower(c.path)+"/", strings.ToLower(from)+"/") && old != n {
		WriteError(c.w, http.StatusConflict, "RenameCycle", "Attempt to move directory to its subdirectory isn't supported.")
		return nil
	}
	if parent == nil {
		if c.path == "" {
			return c.wrongType("directory")
		}
		return c.noParent()
	}
	if old != nil && old != n { // changing only the case of a name is a rename too
		switch {
		case old.dir() && replace:
			WriteError(c.w, 400, "RenameDirectoryOperationNotSupported", "REST Rename doesn't support overwriting a directory.")
			return nil
		case !replace || c.dir:
			WriteError(c.w, http.StatusConflict, "ResourceAlreadyExists", "The specified resource already exists.")
			return nil
		case !checkLease(c.w, c.r.Header.Get("x-ms-destination-lease-id"), old.held(), true):
			return nil
		}
	}
	delete(was.children, strings.ToLower(n.Name))
	n.Name = leafOf(c.path)
	parent.children[strings.ToLower(n.Name)] = n
	if m := metadataFrom(c.r.Header); len(m) > 0 {
		n.Metadata = m
	}
	if v := c.r.Header.Get("x-ms-content-type"); v != "" && !c.dir {
		n.ContentType = v
	}
	n.touch()
	n.setTimes(times)
	return c.answered(200, parent, n)
}
