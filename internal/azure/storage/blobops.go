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

	// A MALFORMED x-ms-if-tags is 400 before anything else, on every
	// method and every comp, and before any 404: a request whose
	// condition cannot be read is a bad request whatever it addresses.
	// Whether the predicate HOLDS is decided further down, against the
	// blob it is about -- which for a `?snapshot=` request is the
	// snapshot, so that path parses here and evaluates in snapshotOp.
	if _, ok := parseIfTags(w, r, ifTagsHeader); !ok {
		return "blob: bad " + ifTagsHeader
	}
	if _, ok := parseIfTags(w, r, srcIfTagsHeader); !ok {
		return "blob: bad " + srcIfTagsHeader
	}

	if r.Method == http.MethodDelete && r.URL.Query().Has("deletetype") {
		return h.permanentDelete(w, r, a, c, blobName)
	}

	if q := r.URL.Query(); q.Has("versionid") && q.Has("snapshot") {
		WriteError(w, 400, "MutuallyExclusiveQueryParameters", "A request names a snapshot or a versionid, not both.")
		return "blob: snapshot and versionid"
	}

	// `?snapshot=` changes what the request is ABOUT, so it is decided
	// before anything else: without this, the base answered instead.
	if q := r.URL.Query(); q.Has("snapshot") {
		return h.snapshotOp(w, r, a, c, blobName, comp, q.Get("snapshot"))
	}

	if q := r.URL.Query(); q.Has("versionid") {
		return h.versionOp(w, r, a, c, blobName, comp, q.Get("versionid"))
	}

	// x-ms-if-tags against the BASE blob. Microsoft lists it for twenty
	// operations and Nimbus serves them all through this one function, so
	// one call covers every one of them -- pinned by
	// TestEveryOperationThatTakesIfTagsIsDecidedByIt, which was written
	// against the refusal that used to stand here so that replacing it
	// could not quietly drop an operation.
	//
	// An absent blob is judged only for the operations that may CREATE
	// one, which is the same rule and the same list the other conditional
	// headers use below; for the rest its own 404 is the better answer
	// than a precondition failure about a blob that is not there.
	if b := c.Blob(blobName); b != nil || comp == "" || comp == "blocklist" {
		if !checkIfTags(w, r, b) {
			return "blob: tag condition not met"
		}
	}

	if comp == "copy" && r.Method == http.MethodPut {
		return h.abortCopyBlob(w, r, a, c, blobName)
	}
	if (r.Method == http.MethodPut || r.Method == http.MethodDelete) && copyPending(w, c, blobName, false) {
		return "blob: a copy is pending"
	}
	if comp == "undelete" && r.Method == http.MethodPut && c.hns.Load() {
		return h.undeletePath(w, r, a, c, blobName)
	}
	if comp == "undelete" && r.Method == http.MethodPut {
		return h.undeleteBlob(w, a, c, blobName)
	}
	if comp == "expiry" || comp == "undelete" {
		return refuseExpiry(w, comp)
	}
	if c.hnsRefuses(w, r, blobName, comp) {
		return "blob: refused on a hierarchical namespace"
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
		// snapshotBlob). It is exempt from the LEASE check only -- its
		// four conditional headers are decided below, as Microsoft's
		// Snapshot Blob page requires.
		// `comp=tier` is exempt because Microsoft's Set Blob Tier page
		// lists NO x-ms-lease-id at all (read 2026-12-15), unlike Set
		// Blob Tags, which requires it "if the blob has an active lease"
		// and answers 403 without it. So refusing a tier change on a
		// leased blob would refuse something real Azure allows.
		if comp != "lease" && comp != "snapshot" && comp != "tier" {
			if b := c.Blob(blobName); b != nil && !checkLeaseForWrite(w, r, blobLease{c: c, b: b}) {
				return "blob: write without the lease"
			}
		}
		// The conditional headers (conditions.go). Which comps take them
		// is from Microsoft's conditional-headers page, read 2026-12-15:
		// Snapshot Blob lists all four, while Set Blob Tier lists only
		// x-ms-if-tags and Set Blob Tags lists the four only under the
		// x-ms-blob-if-* names and only for version 2025-11-05 and later
		// -- so neither of those two is judged here.
		// Put Blob, Copy Blob and
		// Put Block List may CREATE, so they are judged against an absent
		// blob too; the others need the blob, and an absent one is their
		// own 404 rather than a precondition failure. Lease, snapshot and
		// Put Block are out of scope (Put Block takes no conditions).
		switch comp {
		case "", "blocklist", "metadata", "properties", "page", "appendblock", "snapshot":
			b := c.Blob(blobName)
			if (b != nil || comp == "" || comp == "blocklist") && !conditionsHold(w, r, b) {
				return "blob: condition not met"
			}
		}
		if r.Header.Get(copySourceHeader) != "" {
			return h.copyOp(w, r, a, c, blobName, comp)
		}
		switch comp {
		case "snapshot":
			return h.snapshotBlob(w, r, a, c, blobName)
		case "block":
			if h.premiumRefuses(w, a, "BlockBlob") {
				return "blob: a block in a premium account"
			}
			return h.putBlock(w, r, c, blobName)
		case "page":
			return h.putPage(w, r, a, c, blobName)
		case "appendblock":
			return h.appendBlock(w, r, a, c, blobName)
		case "blocklist":
			if h.premiumRefuses(w, a, "BlockBlob") {
				return "blob: a block list in a premium account"
			}
			return h.putBlockList(w, r, a, c, blobName)
		case "metadata":
			b := c.Blob(blobName)
			if b == nil {
				notFoundBlob(w)
				return ""
			}
			b = c.setMetadata(b, metadataFrom(r.Header))
			h.persist(a)
			h.blobUpdated("SetBlobMetadata", a, c, b, feedProperties(b))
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
			// Set Sequence Number rides on this same call, which is why
			// it is here rather than in a comp of its own.
			if !setSequenceNumber(w, r, b) {
				return "blob: bad sequence number"
			}
			before := feedProperties(b)
			applyBlobHeaders(b, r.Header)
			c.PutBlob(b)
			h.persist(a)
			h.blobUpdated("SetBlobProperties", a, c, b, before)
			// Microsoft, Set Blob Properties: "If the blob is a page
			// blob, the blob's current sequence number is returned with
			// this header." Set here rather than in
			// writeBlobWriteResponse, which Put Blob shares: Put Blob's
			// own response headers do not list it, so sending it there
			// would be a claim that page does not make.
			if b.BlobType == "PageBlob" {
				w.Header().Set("x-ms-blob-sequence-number", strconv.FormatInt(b.SequenceNumber, 10))
			}
			writeBlobWriteResponse(w, b, 200)
			return ""
		case "tier":
			b := c.Blob(blobName)
			if b == nil {
				notFoundBlob(w)
				return ""
			}
			return h.setBlobTier(w, r, a, c, b)
		case "tags":
			b := c.Blob(blobName)
			if b == nil {
				notFoundBlob(w)
				return ""
			}
			return h.setBlobTags(w, r, a, c, b)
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
		if comp == "tags" {
			return h.getBlobTags(w, b)
		}
		return h.getBlob(w, r, a, c, b)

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
	t := r.Header.Get("x-ms-blob-type")
	if t == "" || t == "BlockBlob" || t == "PageBlob" || t == "AppendBlob" {
		typ := t
		if typ == "" {
			typ = "BlockBlob"
		}
		if h.premiumRefuses(w, a, typ) {
			return "blob: " + t + " in a premium account"
		}
	}
	switch t {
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
	// Tags are read BEFORE the body, so a set Set Blob Tags would refuse
	// costs nothing and, more to the point, stores nothing: putBlob builds
	// a fresh Blob and would otherwise have replaced the blob already.
	tags, ok := requestTags(w, r)
	if !ok {
		return "blob: bad x-ms-tags"
	}
	content, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, 400, "InvalidInput", "The request body could not be read.")
		return ""
	}
	if !typeHolds(w, c, name, "BlockBlob") {
		return "blob: blob type"
	}
	b := &Blob{Name: name, Content: content, BlobType: "BlockBlob", Metadata: metadataFrom(r.Header), Tags: tags}
	applyBlobHeaders(b, r.Header)
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	h.blobEvent("BlobCreated", "PutBlob", a, c, b)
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

// versionHeader is the id of the version a write made or a read answered.
const versionHeader = "x-ms-version-id"

func writeBlobWriteResponse(w http.ResponseWriter, b *Blob, status int) {
	if b.Version != "" {
		w.Header().Set(versionHeader, b.Version)
	}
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
func (h *Handler) getBlob(w http.ResponseWriter, r *http.Request, a *Account, c *Container, b *Blob) string {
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
	w.Header().Set("x-ms-creation-time", httpTime(b.Created))
	if r.Method == http.MethodGet && r.URL.Query().Get("comp") == "" && c.read(b) {
		h.persist(a)
	}
	if at := c.lastAccess(b); at != "" {
		w.Header().Set("x-ms-last-access-time", at)
	}
	w.Header().Set("x-ms-blob-type", b.BlobType)
	if b.Version != "" {
		w.Header().Set(versionHeader, b.Version)
		if !b.prior {
			w.Header().Set("x-ms-is-current-version", "true")
		}
	}
	// A page blob's sequence number, which until 2026-12-15 was reported
	// on exactly one response -- Put Page's, which no read ever sees -- so
	// get_blob_properties().page_blob_sequence_number was None for every
	// page blob. Only a page blob has one, so only a page blob reports it:
	// a zero on a block blob would claim a counter that does not exist.
	if b.BlobType == "PageBlob" {
		w.Header().Set("x-ms-blob-sequence-number", strconv.FormatInt(b.SequenceNumber, 10))
	}
	// The tier, when somebody set one. An ABSENT header rather than an
	// invented "Hot": real Azure reports a tier for a blob in an account
	// that has tiers, and Nimbus does not model the account-level default,
	// so claiming Hot would assert a tier nobody chose -- which is exactly
	// what the listing used to do.
	if b.AccessTier != "" {
		w.Header().Set("x-ms-access-tier", b.AccessTier)
	}
	// Microsoft: x-ms-tag-count is returned "if the blob has any tags".
	// Absent is how a client tells "none" from "this build does not report
	// them", so a blob with no tags sends no header rather than a zero.
	if n := len(b.Tags); n > 0 {
		w.Header().Set(tagCountHeader, strconv.Itoa(n))
	}
	setPathHeaders(w, b)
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
	if b.Encoding != "" {
		w.Header().Set("Content-Encoding", b.Encoding)
	}
	if b.Language != "" {
		w.Header().Set("Content-Language", b.Language)
	}
	if b.posix != nil {
		w.Header().Set("x-ms-acl", b.posix.ACL)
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
	// Before the commit, for the reason the helper gives: CommitBlocks
	// mutates the blob in place, so a refusal after it would report 400
	// over bytes the client is now serving.
	tags, ok := requestTags(w, r)
	if !ok {
		return "blocklist: bad x-ms-tags"
	}
	// Order matters and is taken from the document; Latest is the common case.
	if !typeHolds(w, c, name, "BlockBlob") {
		return "blocklist: blob type"
	}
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
	if tags != nil {
		c.setTags(b, tags)
	}
	// Saved like every other write: without it a blob committed from
	// blocks -- every large upload an SDK makes -- was gone after a
	// --persist restart (measured: 201 on both calls, 404 after).
	h.persist(a)
	h.blobEvent("BlobCreated", "PutBlockList", a, c, b)
	writeBlobWriteResponse(w, b, 201)
	return ""
}
