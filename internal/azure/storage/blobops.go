package storage

import (
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// blobOp handles everything addressed at "/{container}/{blob}".
func (h *Handler) blobOp(w http.ResponseWriter, r *http.Request, a *Account, containerName, blobName, comp string) string {
	c := a.Container(containerName)
	if c == nil {
		WriteError(w, 404, "ContainerNotFound", "The specified container does not exist.")
		return ""
	}

	// `?snapshot=` changes what the request is ABOUT, so it is decided
	// before anything else: without this, the base answered instead.
	if q := r.URL.Query(); q.Has("snapshot") {
		return h.snapshotOp(w, r, a, c, blobName, comp, q.Get("snapshot"))
	}

	switch r.Method {
	case http.MethodPut:
		// A lease is only a lock if a write without it is refused, so the
		// check is here, in front of every write comp, rather than in each
		// of them -- the same argument that put the credential check in
		// Serve. `comp=lease` is exempt because its own id handling is
		// stricter: a renew or release with the wrong id is a conflict
		// rather than a precondition failure, and a break needs no id at
		// all. An absent blob falls through to each comp's own 404, which
		// is a better answer than one about a lease.
		// `comp=snapshot` is exempt too: a snapshot does not modify the
		// blob, and Azure ignores the lease unless an id is sent (see
		// snapshotBlob).
		if comp != "lease" && comp != "snapshot" {
			if b := c.Blob(blobName); b != nil && !checkLeaseForWrite(w, r, blobLease{c: c, b: b}) {
				return "blob: write without the lease"
			}
		}
		// Every request carrying x-ms-copy-source that is not Copy Blob
		// is refused by name: before copy.go, each of them truncated or
		// staged nothing while answering success.
		if refuseCopyCousin(w, r, comp) {
			return "blob: unimplemented copy-from-URL"
		}
		// The conditional headers (conditions.go). Put Blob, Copy Blob and
		// Put Block List may CREATE, so they are judged against an absent
		// blob too; the others need the blob, and an absent one is their
		// own 404 rather than a precondition failure. Lease, snapshot and
		// Put Block are out of scope (Put Block takes no conditions).
		switch comp {
		case "", "blocklist", "metadata", "properties", "page", "appendblock":
			b := c.Blob(blobName)
			if (b != nil || comp == "" || comp == "blocklist") && !conditionsHold(w, r, b) {
				return "blob: condition not met"
			}
		}
		switch comp {
		case "snapshot":
			return h.snapshotBlob(w, r, a, c, blobName)
		case "block":
			return h.putBlock(w, r, c, blobName)
		case "page":
			return h.putPage(w, r, a, c, blobName)
		case "appendblock":
			return h.appendBlock(w, r, a, c, blobName)
		case "blocklist":
			return h.putBlockList(w, r, a, c, blobName)
		case "metadata":
			b := c.Blob(blobName)
			if b == nil {
				notFoundBlob(w)
				return ""
			}
			b.Metadata = metadataFrom(r.Header)
			c.PutBlob(b)
			h.persist(a)
			writeBlobWriteResponse(w, b, 200)
			return ""
		case "properties":
			b := c.Blob(blobName)
			if b == nil {
				notFoundBlob(w)
				return ""
			}
			// A page blob GROWS or SHRINKS here, which is the only way
			// its size changes -- a page write past the end is refused
			// rather than extending it.
			if !resizePageBlob(w, r, b) {
				return "blob: bad resize"
			}
			applyBlobHeaders(b, r.Header)
			c.PutBlob(b)
			h.persist(a)
			writeBlobWriteResponse(w, b, 200)
			return ""
		case "lease":
			// Routed before the content operations because a lease is
			// about the blob rather than its bytes: the blob must exist,
			// but nothing is written.
			b := c.Blob(blobName)
			if b == nil {
				notFoundBlob(w)
				return ""
			}
			return h.leaseOp(w, r, a, blobLease{c: c, b: b})
		case "":
			if r.Header.Get(copySourceHeader) != "" {
				return h.copyBlob(w, r, a, c, blobName)
			}
			return h.putBlob(w, r, a, c, blobName)
		}

	case http.MethodGet, http.MethodHead:
		b := c.Blob(blobName)
		if b == nil {
			notFoundBlob(w)
			return ""
		}
		// Get Block List takes only x-ms-if-tags, so it is not judged.
		if comp == "blocklist" {
			return h.blockList(w)
		}
		if !conditionsHold(w, r, b) {
			return "blob: condition not met"
		}
		if comp == "pagelist" {
			return h.getPageRanges(w, r, c, b)
		}
		return h.getBlob(w, r, b)

	case http.MethodDelete:
		if b := c.Blob(blobName); b != nil && !conditionsHold(w, r, b) {
			return "blob: condition not met"
		}
		return h.deleteBaseBlob(w, r, a, c, blobName)
	}

	WriteError(w, 400, "InvalidUri", "Unsupported blob operation.")
	return "blob: unsupported blob op " + r.Method + " comp=" + comp
}

// blockList answers Get Block List. Nimbus does not track committed block
// ids after a commit, so the list is empty, as it always was.
func (h *Handler) blockList(w http.ResponseWriter) string {
	writeXML(w, 200, struct {
		XMLName   xml.Name `xml:"BlockList"`
		Committed struct{} `xml:"CommittedBlocks"`
	}{})
	return ""
}

func notFoundBlob(w http.ResponseWriter) {
	WriteError(w, 404, "BlobNotFound", "The specified blob does not exist.")
}

func (h *Handler) putBlob(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	// The blob TYPE decides what a PUT means, and the three meanings are
	// genuinely different operations: a block blob's PUT carries the
	// bytes, while the other two create an empty blob and are written
	// afterwards by range or by append. See blobtypes.go.
	switch t := r.Header.Get("x-ms-blob-type"); t {
	case "", "BlockBlob":
	case "PageBlob":
		return h.putPageBlob(w, r, a, c, name)
	case "AppendBlob":
		return h.putAppendBlob(w, r, a, c, name)
	default:
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-blob-type must be BlockBlob, PageBlob or AppendBlob; got "+t+".")
		return "blob: unknown blob type " + t
	}
	content, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, 400, "InvalidInput", "The request body could not be read.")
		return ""
	}
	b := &Blob{Name: name, Content: content, BlobType: "BlockBlob", Metadata: metadataFrom(r.Header)}
	applyBlobHeaders(b, r.Header)
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	writeBlobWriteResponse(w, b, 201)
	return ""
}

// applyBlobHeaders copies the x-ms-blob-* content headers a client can set.
func applyBlobHeaders(b *Blob, h http.Header) {
	if v := h.Get("x-ms-blob-content-type"); v != "" {
		b.ContentType = v
	} else if v := h.Get("Content-Type"); v != "" && b.ContentType == "" {
		b.ContentType = v
	}
	if v := h.Get("x-ms-blob-cache-control"); v != "" {
		b.CacheControl = v
	}
	if v := h.Get("x-ms-blob-content-encoding"); v != "" {
		b.Encoding = v
	}
	if v := h.Get("x-ms-blob-content-language"); v != "" {
		b.Language = v
	}
	if v := h.Get("x-ms-blob-content-disposition"); v != "" {
		b.Disposition = v
	}
	// Only the explicit content setting; a request's own Content-MD5 is an
	// integrity check on that upload, not a property of the blob.
	if v := h.Get("x-ms-blob-content-md5"); v != "" {
		b.ContentMD5 = v
	}
}

func writeBlobWriteResponse(w http.ResponseWriter, b *Blob, status int) {
	w.Header().Set("ETag", b.ETag)
	w.Header().Set("Last-Modified", httpTime(b.Modified))
	if md5 := b.MD5(); md5 != "" {
		w.Header().Set("Content-MD5", md5)
	}
	w.Header().Set("x-ms-request-server-encrypted", "true")
	setCommonHeaders(w)
	w.WriteHeader(status)
}

// getBlob serves content, honouring a single Range header. Clients use ranges
// for large downloads, and the SDK asks for one even on small blobs when it is
// resuming.
func (h *Handler) getBlob(w http.ResponseWriter, r *http.Request, b *Blob) string {
	content := b.Content
	status := 200

	if rng := r.Header.Get("x-ms-range"); rng != "" {
		r.Header.Set("Range", rng)
	}
	if rng := r.Header.Get("Range"); rng != "" {
		start, end, ok := parseRange(rng, int64(len(b.Content)))
		if !ok {
			w.Header().Set("Content-Range", "bytes */"+strconv.Itoa(len(b.Content)))
			WriteError(w, 416, "InvalidRange", "The range specified is invalid for the current size of the resource.")
			return ""
		}
		content = b.Content[start : end+1]
		w.Header().Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10)+"/"+strconv.Itoa(len(b.Content)))
		status = 206
	}

	w.Header().Set("Content-Type", contentTypeOf(b))
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.Header().Set("ETag", b.ETag)
	w.Header().Set("Last-Modified", httpTime(b.Modified))
	w.Header().Set("x-ms-blob-type", b.BlobType)
	setLeaseHeaders(w, b.Lease, time.Now().UTC())
	w.Header().Set("x-ms-server-encrypted", "true")
	w.Header().Set("Accept-Ranges", "bytes")
	if md5 := b.MD5(); status == 200 && md5 != "" {
		// Content-MD5 on a partial response would describe the whole blob, so
		// it is only sent for a full one.
		w.Header().Set("Content-MD5", md5)
	}
	if b.CacheControl != "" {
		w.Header().Set("Cache-Control", b.CacheControl)
	}
	if b.Disposition != "" {
		w.Header().Set("Content-Disposition", b.Disposition)
	}
	setMetadata(w, b.Metadata)
	setCopyHeaders(w, b)
	setCommonHeaders(w)
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(content)
	}
	return ""
}

// parseRange handles "bytes=start-end", "bytes=start-" and "bytes=-suffix".
func parseRange(h string, size int64) (start, end int64, ok bool) {
	if !strings.HasPrefix(h, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(h, "bytes=")
	if i := strings.Index(spec, ","); i >= 0 {
		spec = spec[:i] // only the first range is honoured
	}
	dash := strings.Index(spec, "-")
	if dash < 0 {
		return 0, 0, false
	}
	lo, hi := spec[:dash], spec[dash+1:]

	switch {
	case lo == "" && hi == "":
		return 0, 0, false
	case lo == "": // suffix: the last N bytes
		n, err := strconv.ParseInt(hi, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		if n > size {
			n = size
		}
		return size - n, size - 1, size > 0
	default:
		start, err := strconv.ParseInt(lo, 10, 64)
		if err != nil || start < 0 || start >= size {
			return 0, 0, false
		}
		end = size - 1
		if hi != "" {
			if e, err := strconv.ParseInt(hi, 10, 64); err == nil && e < end {
				end = e
			}
		}
		return start, end, end >= start
	}
}

// --- block upload ----------------------------------------------------------

// putBlock stages one block. Large uploads arrive as many of these, then a
// Put Block List assembles them.
func (h *Handler) putBlock(w http.ResponseWriter, r *http.Request, c *Container, name string) string {
	id := r.URL.Query().Get("blockid")
	if id == "" {
		WriteError(w, 400, "InvalidQueryParameterValue", "blockid is required.")
		return ""
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, 400, "InvalidInput", "The request body could not be read.")
		return ""
	}
	c.StageBlock(name, id, data)
	setCommonHeaders(w)
	w.WriteHeader(201)
	return ""
}

type blockListRequest struct {
	XMLName     xml.Name `xml:"BlockList"`
	Committed   []string `xml:"Committed"`
	Uncommitted []string `xml:"Uncommitted"`
	Latest      []string `xml:"Latest"`
}

func (h *Handler) putBlockList(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	var req blockListRequest
	if err := xml.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&req); err != nil {
		WriteError(w, 400, "InvalidXmlDocument", "The block list could not be parsed.")
		return ""
	}
	// Order matters and is taken from the document; Latest is the common case.
	ids := append(append(append([]string{}, req.Committed...), req.Uncommitted...), req.Latest...)
	b, ok := c.CommitBlocks(name, ids)
	if !ok {
		WriteError(w, 400, "InvalidBlockList", "The specified block list is invalid.")
		return ""
	}
	applyBlobHeaders(b, r.Header)
	if m := metadataFrom(r.Header); len(m) > 0 {
		b.Metadata = m
	}
	// Saved like every other write: without it a blob committed from
	// blocks -- every large upload an SDK makes -- was gone after a
	// --persist restart (measured: 201 on both calls, 404 after).
	h.persist(a)
	writeBlobWriteResponse(w, b, 201)
	return ""
}
