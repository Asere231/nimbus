package storage

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Copy Blob and Copy Blob From URL. Where the source may be and who may read
// it is in fromurl.go, with the operations that take bytes from a URL.
//
// Copy Blob was first built because restoring a snapshot IS Copy Blob --
// Microsoft: "Call the Copy Blob operation and specify the snapshot URI as
// the copy source" -- and because its absence was destructive rather than
// merely missing. A PUT carrying x-ms-copy-source fell through to Put Blob
// with an empty body: 201, and the destination replaced by zero bytes.
// Measured with az 2.90.0 (`az storage blob copy start` naming a source that
// did not exist: exit 0, destination length 2 -> 0) and with
// azure-storage-blob 12.31.1's start_copy_from_url, which then failed to
// parse the 201. So x-ms-copy-source on an operation that does not take it is
// refused, never ignored.
//
// The response is 202, with x-ms-copy-status success or pending. Microsoft
// documents both and does not say when each applies. Here a copy inside one
// account is finished when it is answered, and one from another account is
// pending and goes on in the background (copypending.go).

const copySourceHeader = "x-ms-copy-source"

// copyOp routes a PUT carrying x-ms-copy-source.
func (h *Handler) copyOp(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name, comp string) string {
	switch {
	case comp == "block" || comp == "page" || comp == "appendblock":
		return h.writeFromURL(w, r, a, c, name, comp)
	case comp != "":
		// UnsupportedHeader is in the SDK's StorageErrorCode list; using it
		// for this is Nimbus's choice.
		WriteError(w, 400, "UnsupportedHeader", "x-ms-copy-source means nothing on comp="+comp+", so this is not a copy.")
		return "blob: x-ms-copy-source on comp=" + comp
	case r.Header.Get("x-ms-blob-type") != "":
		return h.putBlobFromURL(w, r, a, c, name)
	}
	return h.copyBlob(w, r, a, c, name, strings.EqualFold(r.Header.Get("x-ms-requires-sync"), "true"))
}

// copyBlob answers Copy Blob, and Copy Blob From URL when sync is true: the
// same copy with a limit, a block blob at both ends, and three headers the
// asynchronous one does not have.
func (h *Handler) copyBlob(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string, sync bool) string {
	if !sync {
		for _, hdr := range []string{copySourceAuthHeader, tagOptionHeader, sourceMD5Header} {
			if r.Header.Get(hdr) != "" {
				// Not in Copy Blob's table, and each would change what the
				// copy does. The refusal is Nimbus's choice.
				WriteError(w, 400, "UnsupportedHeader", hdr+" belongs to Copy Blob From URL (x-ms-requires-sync: true), not to Copy Blob.")
				return "copy: header of the synchronous form"
			}
		}
	}
	src, ok := h.readCopySource(w, r, a, true)
	if !ok {
		return "copy: source refused"
	}
	dst := c.Blob(name)
	if sync {
		// "The source and destination blob for a Copy Blob From URL operation
		// must be a block blob." The status and codes are Nimbus's choice,
		// the codes from the SDK's list.
		if src.BlobType != "BlockBlob" {
			WriteError(w, http.StatusConflict, "InvalidSourceBlobType",
				"Copy Blob From URL copies a block blob, and the copy source is a "+src.BlobType+".")
			return "copy: source blob type"
		}
		if dst != nil && dst.BlobType != "BlockBlob" {
			WriteError(w, http.StatusConflict, "InvalidBlobType",
				"Copy Blob From URL writes a block blob, and the destination is a "+dst.BlobType+".")
			return "copy: destination blob type"
		}
		if !withinCopyLimit(w, int64(len(src.Content)), copyFromURLMax) {
			return "copy: too large"
		}
	}

	if h.premiumRefuses(w, a, src.BlobType) {
		return "copy: a " + src.BlobType + " into a premium account"
	}
	if !typeHolds(w, c, name, src.BlobType) {
		return "copy: blob type"
	}
	// Checked by readCopySource.
	source, _ := url.Parse(r.Header.Get(copySourceHeader))
	later := !sync && !h.inAccount(source, a)
	whole := *src
	if later {
		whole.Content, whole.Written = nil, nil
	}
	b := cloneBlob(&whole)
	b.Name = name
	b.Snapshot, b.snapAt, b.Created = "", time.Time{}, time.Time{}
	b.dfs, b.posix = false, nil // the copy is the destination's own file
	if m := metadataFrom(r.Header); len(m) > 0 {
		b.Metadata = m
	}
	// Microsoft's Copy Blob page, read 2026-12-15, is explicit about both
	// of these, and cloneBlob would otherwise carry the source's values
	// over.
	//
	// Tags: "Tags are not copied from the copy source", and "If the
	// x-ms-tags header doesn't provide tags, then tags aren't copied from
	// the source blob".
	tags, ok := h.copyTags(w, r, a, src, true)
	if !ok {
		return "copy: tags"
	}
	b.Tags = tags
	// Tier: "For block blobs, overwriting the destination blob will
	// inherit the tier from the destination if x-ms-access-tier is not
	// provided." So the destination's own tier survives a copy over it,
	// and a copy to a name nobody has used carries no tier at all --
	// never the source's.
	tier, ok := requestTier(w, r)
	if !ok {
		return "copy: bad tier"
	}
	if tier == "" && dst != nil {
		tier = dst.AccessTier
	}
	b.AccessTier = tier
	if !sync && dst != nil && dst.Lease.held(time.Now().UTC()) && dst.Lease.Duration >= 0 {
		// "If the lease that you specify is an active finite-duration lease,
		// this call fails with a status code 412."
		WriteError(w, http.StatusPreconditionFailed, "InfiniteLeaseDurationRequired",
			"Copy Blob needs an infinite lease on a destination that is leased, and this lease has a duration.")
		return "copy: finite lease"
	}
	if sync && !checkSourceHash(w, r, src.Content) {
		return "copy: hash"
	}
	b.CopyID, b.CopyWhy, b.CopySource = newRequestID(), "", r.Header.Get(copySourceHeader)
	if later {
		return h.startCopy(w, a, c, b, src)
	}
	b.CopyStatus = "success"
	b.CopyProgress = copyProgress(len(b.Content), len(b.Content))
	b.CopyCompleted = time.Now().UTC()
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	h.blobEvent("BlobCreated", "CopyBlob", a, c, b)
	w.Header().Set("x-ms-copy-id", b.CopyID)
	w.Header().Set("x-ms-copy-status", b.CopyStatus)
	writeBlobWriteResponse(w, b, http.StatusAccepted)
	return ""
}

// copySource finds the source blob, snapshot or version, or nil.
func (h *Handler) copySource(a *Account, container, blob string, q url.Values) *Blob {
	sc := a.Container(container)
	if sc == nil {
		return nil
	}
	if q.Has("snapshot") {
		at, ok := parseSnapshotTime(q.Get("snapshot"))
		if !ok {
			return nil
		}
		return sc.SnapshotOf(blob, at)
	}
	if q.Has("versionid") {
		at, ok := parseSnapshotTime(q.Get("versionid"))
		if !ok {
			return nil
		}
		return sc.Version(blob, at)
	}
	return sc.Blob(blob)
}

// copySourceAuthorized decides whether the caller may READ the source.
//
// Shared Key and OAuth on the destination request authorize a same-account
// source: they are account-wide credentials (under --enforce-iam an OAuth
// caller's DESTINATION write is checked; reading the source is not checked
// separately -- a stated divergence). A SAS or no credential authorizes only
// what it names, so the source must authorize ITSELF -- a SAS on the source
// URL, or a public container -- exactly as a GET of that URL would be
// decided. Otherwise a token for one container could read any other by
// copying out of it.
//
// a is the SOURCE's account. Microsoft's table has no row that lets the
// destination's key or token open a source in another one, so ownCredential is
// false there, and for the operations whose source must always authorize
// itself.
func (h *Handler) copySourceAuthorized(r *http.Request, a *Account, u *url.URL, ownCredential bool) (string, bool) {
	if auth := r.Header.Get(copySourceAuthHeader); auth != "" {
		return h.bearerReadsSource(r, a, u, auth)
	}
	svc := h.sourceService(u)
	res := AuthFailed
	if ownCredential {
		res, _ = Authenticate(r, a, ServiceBlob)
	}
	switch res {
	case AuthSharedKey:
		return "", true
	case AuthBearer:
		ref := h.mayReadSource(r, a, u)
		if ref == nil {
			return "", true
		}
		// The source may still be public or carry a SAS of its own.
		if hasSourceCredential(u) {
			break
		}
		if c, _ := splitBlobPath(u.Path); svc != ServiceBlob || a.Container(c) == nil || a.Container(c).Access() == "" {
			return ref.Msg, false
		}
	}
	// The caller's bearer token is NOT passed on: beside a source with no SAS
	// it would authorize the source by itself.
	syn, err := sourceRead(r, u)
	if err != nil {
		return "The copy source URL could not be read.", false
	}
	switch res, msg := Authenticate(syn, a, svc); res {
	case AuthSAS:
		if _, ref := h.authorizeSAS(syn, a, svc); ref != nil {
			return "The SAS on the source refused it: " + ref.Msg, false
		}
		return "", true
	case AuthAnonymous:
		if ref := h.authorizeAnonymous(syn, a, svc); ref != nil {
			return "The source is not public, and its URL carries no SAS that grants r (read).", false
		}
		return "", true
	default:
		return msg, false
	}
}

// sourceRead is the GET of the source that the copy stands for.
func sourceRead(r *http.Request, u *url.URL) (*http.Request, error) {
	syn, err := http.NewRequest(http.MethodGet, u.RequestURI(), nil)
	if err == nil {
		syn.Host, syn.RemoteAddr, syn.TLS = u.Host, r.RemoteAddr, r.TLS
		syn.Header.Set(intentHeader, r.Header.Get(intentHeader)) // for a file read with a token
	}
	return syn, err
}

// bearerReadsSource judges x-ms-copy-source-authorization, the source's own
// token. "Only the scheme bearer is supported for Microsoft Entra."
func (h *Handler) bearerReadsSource(r *http.Request, a *Account, u *url.URL, auth string) (string, bool) {
	if !strings.HasPrefix(auth, "Bearer ") {
		return copySourceAuthHeader + " must be a Bearer token.", false
	}
	syn, err := sourceRead(r, u)
	if err != nil {
		return "The copy source URL could not be read.", false
	}
	syn.Header.Set("Authorization", auth)
	if ref := h.authorizeBearer(syn, a, h.sourceService(u)); ref != nil {
		return ref.Msg, false
	}
	return "", true
}

// setCopyHeaders reports a blob's copy properties on Get Blob and Get Blob
// Properties, which is where a client looks for the outcome of a copy.
func setCopyHeaders(w http.ResponseWriter, b *Blob) {
	if b.CopyID == "" {
		return
	}
	w.Header().Set("x-ms-copy-id", b.CopyID)
	w.Header().Set("x-ms-copy-status", b.CopyStatus)
	w.Header().Set("x-ms-copy-source", b.CopySource)
	w.Header().Set("x-ms-copy-progress", b.CopyProgress)
	if b.CopyWhy != "" {
		w.Header().Set("x-ms-copy-status-description", b.CopyWhy)
	}
	if !b.copying() {
		w.Header().Set("x-ms-copy-completion-time", httpTime(b.CopyCompleted))
	}
}

// hasSourceCredential says whether a copy source's URL carries a SAS.
func hasSourceCredential(u *url.URL) bool { return hasSAS(&http.Request{URL: u}) }
