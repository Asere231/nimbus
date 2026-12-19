package storage

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Copy Blob, narrowly: the source must be a blob or a snapshot in the SAME
// account, and the copy finishes before the response is sent.
//
// It exists because restoring a snapshot IS Copy Blob -- Microsoft: "Call
// the Copy Blob operation and specify the snapshot URI as the copy source"
// -- and because its absence was destructive rather than merely missing. A
// PUT carrying x-ms-copy-source fell through to Put Blob with an empty body:
// 201, and the destination replaced by zero bytes. Measured with az 2.90.0
// (`az storage blob copy start` naming a source that did not exist: exit 0,
// destination length 2 -> 0) and with azure-storage-blob 12.31.1's
// start_copy_from_url, which then failed to parse the 201.
//
// What is NOT built, and refused by name rather than ignored:
//   - a source in another account or outside Nimbus (CopyAcrossAccountsNotSupported);
//   - Copy Blob From URL (x-ms-requires-sync) and Put Blob From URL
//     (x-ms-copy-source with x-ms-blob-type), which carry the same header and
//     would otherwise have hit the same truncation;
//   - the "from URL" forms of Put Block, Put Page and Append Block;
//   - asynchronous copies, so there is never a pending copy to abort.
//
// The response is 202 with x-ms-copy-status: success. Microsoft documents
// both "202, success" and "202, pending" for this call and does not say when
// each applies; a copy here is a memory copy, so it is always finished.

// copyOp names the request: a refusal that does not say it is about the
// copy sends somebody to look at the destination.
const copySourceHeader = "x-ms-copy-source"

// refuseCopyCousin refuses the operations that carry x-ms-copy-source and
// are not Copy Blob. Returns true when it wrote a response.
func refuseCopyCousin(w http.ResponseWriter, r *http.Request, comp string) bool {
	if r.Header.Get(copySourceHeader) == "" {
		return false
	}
	what := ""
	switch {
	case comp == "block":
		what = "Put Block From URL"
	case comp == "page":
		what = "Put Page From URL"
	case comp == "appendblock":
		what = "Append Block From URL"
	case comp != "":
		what = "x-ms-copy-source on comp=" + comp
	case strings.EqualFold(r.Header.Get("x-ms-requires-sync"), "true"):
		what = "Copy Blob From URL (x-ms-requires-sync)"
	case r.Header.Get("x-ms-blob-type") != "":
		what = "Put Blob From URL (x-ms-copy-source with x-ms-blob-type)"
	default:
		return false
	}
	// UnsupportedHeader is in the SDK's StorageErrorCode list; using it for
	// this is Nimbus's choice.
	WriteError(w, 400, "UnsupportedHeader",
		what+" is not implemented by Nimbus. Copy Blob (a PUT with x-ms-copy-source and no x-ms-blob-type) is, "+
			"for a source in the same account.")
	return true
}

// copyBlob answers Copy Blob.
func (h *Handler) copyBlob(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	raw := r.Header.Get(copySourceHeader)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-copy-source must be the URL of a blob, such as https://{account}.blob.{suffix}/{container}/{blob}; got "+raw+".")
		return "copy: unreadable source"
	}
	labels := strings.Split(u.Hostname(), ".")
	if len(labels) < 2 || !strings.EqualFold(labels[1], "blob") {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-copy-source must name a blob endpoint ({account}.blob.{suffix}); got host "+u.Host+".")
		return "copy: source is not a blob endpoint"
	}
	if !strings.EqualFold(labels[0], a.Name) {
		// The code is the SDK's; refusing every other account, including
		// one Nimbus also holds, is Nimbus's narrowing.
		WriteError(w, 400, "CopyAcrossAccountsNotSupported",
			"Nimbus copies only within one account: the copy source is in account "+labels[0]+
				" and the destination in "+a.Name+".")
		return "copy: across accounts"
	}
	srcContainer, srcBlob := splitBlobPath(u.Path)
	if srcContainer == "" || srcBlob == "" || !blobNameIsSafe(srcContainer) || !blobNameIsSafe(srcBlob) {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-copy-source must name a container and a blob; got path "+u.Path+".")
		return "copy: source names no blob"
	}

	if u.Query().Has("versionid") {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-copy-source names a blob version (versionid), and Nimbus does not implement blob versioning.")
		return "copy: source is a version"
	}

	// Authorize READING the source BEFORE looking it up, so a caller who may
	// not read it cannot learn whether it exists.
	if msg, ok := h.copySourceAuthorized(r, a, u); !ok {
		WriteError(w, http.StatusForbidden, "CannotVerifyCopySource",
			"This request is not authorized to read the copy source. "+msg)
		return "copy: source not authorized"
	}

	src := h.copySource(a, srcContainer, srcBlob, u.Query())
	if src == nil {
		// The status is Nimbus's choice; the code is the
		// SDK's StorageErrorCode for an unreachable copy source. The
		// destination is untouched: nothing has been written yet.
		WriteError(w, http.StatusNotFound, "CannotVerifyCopySource",
			"The copy source "+raw+" does not exist.")
		return "copy: source not found"
	}

	// The source conditions, which were ignored until 2026-12-15: a copy
	// asking for the bytes only if the source was unchanged took them
	// regardless (conditions.go). Judged after the source is found and
	// before anything is written, so a refused copy leaves the
	// destination alone. The DESTINATION's own If-* headers were already
	// decided in blobOp, against the destination -- which is the whole
	// reason there are two sets.
	// x-ms-source-if-tags is a SECOND predicate against a SECOND blob, so
	// a copy may be refused by either and the refusal has to say which.
	if !checkSourceIfTags(w, r, src) {
		return "copy: source tag condition not met"
	}
	if !sourceConditionsHold(w, r, src) {
		return "copy: source condition not met"
	}

	b := cloneBlob(src)
	b.Name = name
	b.Snapshot, b.snapAt = "", time.Time{}
	if m := metadataFrom(r.Header); len(m) > 0 {
		b.Metadata = m
	}
	// Microsoft's Copy Blob page, read 2026-12-15, is explicit about both
	// of these, and cloneBlob would otherwise carry the source's values
	// over.
	//
	// Tags: "Tags are not copied from the copy source", and "If the
	// x-ms-tags header doesn't provide tags, then tags aren't copied from
	// the source blob". So a copy starts with none, and x-ms-tags -- a
	// query-string-encoded set, not the XML the Set Blob Tags body uses --
	// is the only way to give the destination any.
	b.Tags = nil
	tags, ok := requestTags(w, r)
	if !ok {
		return "copy: bad x-ms-tags"
	}
	if tags != nil {
		b.Tags = tags
	}
	// Tier: "For block blobs, overwriting the destination blob will
	// inherit the tier from the destination if x-ms-access-tier is not
	// provided." So the destination's own tier survives a copy over it,
	// and a copy to a name nobody has used carries no tier at all --
	// never the source's.
	b.AccessTier = ""
	if dst := c.Blob(name); dst != nil {
		b.AccessTier = dst.AccessTier
	}
	if raw := r.Header.Get("x-ms-access-tier"); raw != "" {
		tier := canonicalTier(raw)
		if tier == "" {
			WriteError(w, 400, "InvalidHeaderValue",
				"x-ms-access-tier "+raw+" is not a tier Nimbus accepts.")
			return "copy: bad tier"
		}
		b.AccessTier = tier
	}
	now := time.Now().UTC()
	b.CopyID = newRequestID()
	b.CopyStatus = "success"
	b.CopySource = raw
	b.CopyProgress = strconv.Itoa(len(b.Content)) + "/" + strconv.Itoa(len(b.Content))
	b.CopyCompleted = now
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	h.blobEvent("BlobCreated", "CopyBlob", a, c, b)
	w.Header().Set("x-ms-copy-id", b.CopyID)
	w.Header().Set("x-ms-copy-status", b.CopyStatus)
	writeBlobWriteResponse(w, b, http.StatusAccepted)
	return ""
}

// copySource finds the source blob or snapshot, or nil.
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
func (h *Handler) copySourceAuthorized(r *http.Request, a *Account, u *url.URL) (string, bool) {
	switch res, _ := Authenticate(r, a, ServiceBlob); res {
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
		if c, _ := splitBlobPath(u.Path); a.Container(c) == nil || a.Container(c).Access() == "" {
			return ref.Msg, false
		}
	}
	syn, err := http.NewRequest(http.MethodGet, u.RequestURI(), nil)
	if err != nil {
		return "The copy source URL could not be read.", false
	}
	// The caller's bearer token is NOT passed on: beside a source with no SAS
	// it would authorize the source by itself.
	syn.Host, syn.RemoteAddr, syn.TLS = r.Host, r.RemoteAddr, r.TLS
	switch res, msg := Authenticate(syn, a, ServiceBlob); res {
	case AuthSAS:
		if _, ref := h.authorizeSAS(syn, a, ServiceBlob); ref != nil {
			return "The SAS on the source refused it: " + ref.Msg, false
		}
		return "", true
	case AuthAnonymous:
		if ref := h.authorizeAnonymous(syn, a, ServiceBlob); ref != nil {
			return "The source is not public, and its URL carries no SAS that grants r (read).", false
		}
		return "", true
	default:
		return msg, false
	}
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
	w.Header().Set("x-ms-copy-completion-time", httpTime(b.CopyCompleted))
}

// hasSourceCredential says whether a copy source's URL carries a SAS.
func hasSourceCredential(u *url.URL) bool { return hasSAS(&http.Request{URL: u}) }
