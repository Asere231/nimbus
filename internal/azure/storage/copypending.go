package storage

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// A copy that takes time. Copy Blob from another account answers 202 with
// x-ms-copy-status: pending, and the bytes are copied afterwards. Until they
// are all there the destination is "a committed blob of zero length", or a
// page blob of the source's length in zeros; nothing may change it; and Abort
// Copy Blob ends it.
//
// Nothing here waits on purpose. A small copy is pending for microseconds and
// a large one for as long as its bytes take, which is what a client sees.
//
// Every step REPLACES the blob in its container and never changes it in place:
// a reader may be holding the one before.

// copyPiece is how much is copied between two looks at whether it is still
// wanted.
const copyPiece = 4 << 20

const copyFailed = `404 ResourceNotFound "Copy failed when reading the source."`

func copyProgress(done, all int) string { return strconv.Itoa(done) + "/" + strconv.Itoa(all) }

func (b *Blob) copying() bool { return b != nil && b.CopyStatus == "pending" }

// inAccount says whether a copy source's URL is in this very account's blobs.
func (h *Handler) inAccount(u *url.URL, a *Account) bool {
	account, svc, ok := h.sourceHost(u.Host)
	return ok && svc == ServiceBlob && strings.EqualFold(account, a.Name)
}

// steady is a source's bytes in a form that no later write changes. Only a
// page is written in place, so only a page blob has to be copied for it.
func steady(src *Blob) []byte {
	if src.BlobType == "PageBlob" {
		return append([]byte(nil), src.Content...)
	}
	return src.Content
}

// startCopy puts the pending destination in place and answers. b is the
// destination with everything but its content.
func (h *Handler) startCopy(w http.ResponseWriter, a *Account, c *Container, b *Blob, src *Blob) string {
	from, written := steady(src), append([]pageRange(nil), src.Written...)
	b.CopyStatus, b.CopyProgress, b.CopyCompleted, b.copyETag = "pending", copyProgress(0, len(from)), time.Time{}, src.ETag
	if b.BlobType == "PageBlob" {
		b.Content = make([]byte, len(from))
	}
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	h.copies.Add(1)
	go func() {
		defer h.copies.Done()
		h.carryOut(a, c, b, from, written)
	}()
	w.Header().Set("x-ms-copy-id", b.CopyID)
	w.Header().Set("x-ms-copy-status", "pending")
	writeBlobWriteResponse(w, b, http.StatusAccepted)
	return ""
}

// carryOut copies the bytes, and gives up as soon as the copy is not pending
// any more: aborted, or its blob gone.
func (h *Handler) carryOut(a *Account, c *Container, pending *Blob, from []byte, written []pageRange) {
	name, id := pending.Name, pending.CopyID
	content := make([]byte, 0, len(from))
	for {
		if h.copyStep != nil {
			h.copyStep()
		}
		content = append(content, from[len(content):min(len(content)+copyPiece, len(from))]...)
		if len(content) == len(from) {
			break
		}
		if c.moveCopy(name, id, func(b *Blob) { b.CopyProgress = copyProgress(len(content), len(from)) }) == nil {
			return
		}
	}
	// "If the ETag value changes before the copy operation finishes, the
	// operation fails."
	if h.sourceETag(pending.CopySource) != pending.copyETag {
		h.failCopy(a, c, name, id)
		return
	}
	done := c.moveCopy(name, id, func(b *Blob) {
		b.Content, b.Written = content, written
		b.CopyProgress = copyProgress(len(content), len(content))
		b.endCopy("success", "")
	})
	if done == nil {
		return
	}
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	h.blobEvent("BlobCreated", "CopyBlob", a, c, done)
}

func (h *Handler) failCopy(a *Account, c *Container, name, id string) {
	if c.moveCopy(name, id, func(b *Blob) { b.empty(); b.endCopy("failed", copyFailed) }) != nil {
		h.changed(a.Name, c.Name, "update")
		h.persist(a)
	}
}

func (b *Blob) empty() { b.Content, b.Written = nil, nil }

// endCopy settles a copy. The blob's ETag changes "when the operation finishes".
func (b *Blob) endCopy(status, why string) {
	b.CopyStatus, b.CopyWhy, b.copyETag = status, why, ""
	b.ETag, b.Modified = newETag(), time.Now().UTC()
	b.CopyCompleted = b.Modified
}

// moveCopy changes the blob a pending copy is writing, or answers nil when that
// copy is not pending there any more.
func (c *Container) moveCopy(name, id string, change func(*Blob)) *Blob {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur := c.blobs[name]
	if !cur.copying() || cur.CopyID != id {
		return nil
	}
	b := *cur
	change(&b)
	c.blobs[name] = &b
	return &b
}

// copyPending refuses a change of a blob a copy is still writing: "Any attempt
// to modify or snapshot the destination blob during the copy operation will
// fail with status code 409 (Conflict), 'Copy Blob in Progress.'" within is
// for what takes a directory with all that is in it.
func copyPending(w http.ResponseWriter, c *Container, name string, within bool) bool {
	pending := c.Blob(name).copying()
	if within && !pending {
		for _, b := range c.under(name) {
			pending = pending || b.copying()
		}
	}
	if pending {
		WriteError(w, http.StatusConflict, "PendingCopyOperation", "There is currently a pending copy operation.")
	}
	return pending
}

// abortCopyBlob is Abort Copy Blob: PUT ?comp=copy&copyid=, with
// x-ms-copy-action: abort. It "leaves a destination blob with zero length and
// full metadata".
func (h *Handler) abortCopyBlob(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	switch action := r.Header.Get("x-ms-copy-action"); {
	case action == "":
		WriteError(w, 400, "MissingRequiredHeader", "Abort Copy Blob needs x-ms-copy-action: abort.")
		return "abort copy: no action"
	case !strings.EqualFold(action, "abort"):
		WriteError(w, 400, "InvalidHeaderValue", "x-ms-copy-action must be abort; got "+strconv.Quote(action)+".")
		return "abort copy: bad action"
	}
	b := c.Blob(name)
	if b == nil {
		notFoundBlob(w)
		return ""
	}
	if !checkLeaseForWrite(w, r, blobLease{c: c, b: b}) {
		return "abort copy: without the lease"
	}
	id := r.URL.Query().Get("copyid")
	if b.copying() && id != b.CopyID {
		WriteError(w, http.StatusConflict, "CopyIdMismatch", "The specified copy ID did not match the copy ID for the pending copy operation.")
		return "abort copy: another copy"
	}
	if c.moveCopy(name, id, func(b *Blob) { b.empty(); b.endCopy("aborted", "") }) == nil {
		WriteError(w, http.StatusConflict, "NoPendingCopyOperation", "There is currently no pending copy operation.")
		return "abort copy: none pending"
	}
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	setCommonHeaders(w)
	w.WriteHeader(http.StatusNoContent)
	return ""
}

// savedSource finds a copy's source again by the URL it was given, for nobody
// in particular: who may read it was settled when the copy began.
func (h *Handler) savedSource(raw string) (*Blob, *node) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, nil
	}
	account, _, ok := h.sourceHost(u.Host)
	a := h.store.Account(account)
	if !ok || a == nil {
		return nil, nil
	}
	return h.findCopySource(a, u, "")
}

// sourceETag is the ETag of what a copy's source URL names now, "" for nothing.
func (h *Handler) sourceETag(raw string) string {
	b, file := h.savedSource(raw)
	switch {
	case file != nil:
		return file.ETag
	case b != nil:
		return b.ETag
	}
	return ""
}

// ResumeCopies carries out again the copies a stop cut short.
func (h *Handler) ResumeCopies() {
	for _, a := range h.store.Accounts() {
		for _, l := range a.containersToList(true) {
			c := l.Container
			for _, b := range c.Blobs("") {
				if !b.copying() {
					continue
				}
				src, file := h.savedSource(b.CopySource)
				if file != nil {
					src = blobOfNode(file)
				}
				if src == nil || src.ETag != b.copyETag {
					h.failCopy(a, c, b.Name, b.CopyID)
					continue
				}
				h.copies.Add(1)
				go func() {
					defer h.copies.Done()
					h.carryOut(a, c, b, steady(src), src.Written)
				}()
			}
		}
	}
}

// WaitCopies waits for the copies under way, so that a stop does not cut them
// short.
func (h *Handler) WaitCopies(ctx context.Context) {
	done := make(chan struct{})
	go func() { h.copies.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
