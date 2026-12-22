package storage

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

// Blob snapshots.
//
// A snapshot is a READ-ONLY copy of a blob at an instant, addressed by the
// base blob's own URL plus `?snapshot=<timestamp>`. Measured against az
// 2.90.0 and azure-storage-blob 12.31.1, these are the calls that use them:
//
//	PUT    /c/b?comp=snapshot                  Snapshot Blob -> 201 + x-ms-snapshot
//	GET    /c/b?snapshot=T                     read the snapshot
//	GET    /c?restype=container&comp=list&include=snapshots
//	DELETE /c/b?snapshot=T                     delete ONE snapshot
//	DELETE /c/b + x-ms-delete-snapshots: include|only
//	PUT    /c/b + x-ms-copy-source: .../c/b?snapshot=T   restore (copy.go)
//
// Before this existed, three of those were SILENTLY WRONG rather than
// refused: a snapshot read returned the base's current bytes, a snapshot
// delete deleted the base, and `x-ms-delete-snapshots: only` deleted the
// base too. That is the shape that makes an unimplemented feature dangerous
// -- an ignored query parameter is not a refusal.
//
// A snapshot here is a FULL COPY of the bytes and properties, not a
// reference to the base's. Real Azure stores only the differing pages, which
// is a billing detail no client can observe; what a client CAN observe is
// that the snapshot never changes, and a page write copies into the blob's
// slice in place, so a shared slice would carry later writes into the
// snapshot. The cost is the bytes twice, in memory and on disk.

// snapshotLayout is the wire form of x-ms-snapshot: UTC, SEVEN fractional
// digits (100 ns), as Microsoft's own example shows
// (`2011-03-09T01:42:34.9360000Z`). Clients treat it as opaque and send it
// back verbatim, so the shape is the contract.
const snapshotLayout = "2006-01-02T15:04:05.0000000Z"

// snapshotTick is the resolution of a snapshot time. Two snapshots of one
// blob in the same tick would share an address, so the second is moved one
// tick later.
const snapshotTick = 100 * time.Nanosecond

// parseSnapshotTime reads a `snapshot` query value. It is compared by
// INSTANT rather than as text, so `...00.0000000Z` and `...00Z` name the
// same snapshot -- az accepts a timestamp a person typed.
func parseSnapshotTime(v string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

// cloneBlob copies a blob deeply enough that writing to either afterwards
// cannot reach the other. The lease and the uncommitted blocks are NOT
// carried: a snapshot cannot be leased, and staged blocks are part of an
// upload in progress rather than of the blob.
func cloneBlob(b *Blob) *Blob {
	c := *b
	c.Content = append([]byte(nil), b.Content...)
	c.Metadata = make(map[string]string, len(b.Metadata))
	for k, v := range b.Metadata {
		c.Metadata[k] = v
	}
	c.Written = append([]pageRange(nil), b.Written...)
	c.staged, c.accessed = nil, nil
	// Microsoft, Snapshot Blob: "Any tags associated with the base blob
	// are copied to the snapshot."
	//
	// The deep copy is DEFENSIVE rather than load-bearing today, and an
	// injection proved it: removing it broke no test, because a struct
	// copy already carries the map reference and every write replaces
	// the map rather than mutating it. It is kept for consistency with
	// Metadata next door, which is defensive for exactly the same reason
	// -- and because the day a write does mutate a tag in place, a
	// shared map would carry it into a snapshot that cannot change.
	if b.Tags != nil {
		c.Tags = make(map[string]string, len(b.Tags))
		for k, v := range b.Tags {
			c.Tags[k] = v
		}
	}
	c.Lease = nil
	c.blocks = nil
	return &c
}

// TakeSnapshot snapshots a blob. meta, when non-nil, REPLACES the base's
// metadata on the snapshot (Microsoft: "the snapshot is created with the
// specified metadata, and metadata isn't copied from the base blob"), and
// gives the snapshot its own ETag; without it the snapshot carries the
// base's ETag and Last-Modified, as Azure reports them.
func (c *Container) TakeSnapshot(name string, meta map[string]string) (*Blob, bool) {
	s, _, _ := c.takeSnapshot(name, meta, time.Now(), false)
	return s, s != nil
}

// takeSnapshot is TakeSnapshot at a given time, under the premium rules when
// the account has them. They are decided under the lock that adds the
// snapshot, or two at once would both find room for the last one. It returns
// nil and an error code for a refusal, and nil alone when there is no blob.
func (c *Container) takeSnapshot(name string, meta map[string]string, now time.Time, premium bool) (s *Blob, code, msg string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	base := c.blobs[name]
	if base == nil || base.uncommitted {
		return nil, "", ""
	}
	at := now.UTC().Truncate(snapshotTick)
	existing := c.liveSnapshots(name)
	if premium && base.BlobType == "PageBlob" {
		if code, msg := premiumSnapshotRefusal(existing, at); code != "" {
			return nil, code, msg
		}
	}
	at = c.nextSnapshotTime(name, at)
	s = cloneBlob(base)
	s.snapAt = at
	s.Snapshot = at.Format(snapshotLayout)
	if meta != nil {
		s.Metadata = meta
		s.ETag = newETag()
		s.Modified = time.Now().UTC()
	}
	s.Version, s.verAt = "", time.Time{}
	c.setSnaps(name, append(c.snaps[name], s))
	if c.keep().versioning {
		// "creating a snapshot of a blob also generates a new version and
		// saves the previous version of the base blob".
		c.renew(base)
	}
	return s, "", ""
}

// nextSnapshotTime is now, or one tick after the newest snapshot of the name
// when the clock has not passed it. The caller has the lock.
func (c *Container) nextSnapshotTime(name string, now time.Time) time.Time {
	at := now.UTC().Truncate(snapshotTick)
	if list := c.snaps[name]; len(list) > 0 && !at.After(list[len(list)-1].snapAt) {
		at = list[len(list)-1].snapAt.Add(snapshotTick)
	}
	return at
}

// liveSnapshots leaves out the soft-deleted ones. The caller has the lock.
func (c *Container) liveSnapshots(name string) []*Blob {
	var out []*Blob
	for _, s := range c.snaps[name] {
		if s.Deleted == nil {
			out = append(out, s)
		}
	}
	return out
}

// addSnapshot puts a loaded snapshot back in time order.
func (c *Container) addSnapshot(s *Blob) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snaps == nil {
		c.snaps = map[string][]*Blob{}
	}
	list := append(c.snaps[s.Name], s)
	sort.SliceStable(list, func(i, j int) bool { return list[i].snapAt.Before(list[j].snapAt) })
	c.snaps[s.Name] = list
}

// SnapshotOf returns one snapshot of a blob, or nil.
func (c *Container) SnapshotOf(name string, at time.Time) *Blob {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, s := range c.snaps[name] {
		if s.snapAt.Equal(at) && s.Deleted == nil {
			return s
		}
	}
	return nil
}

// Snapshots returns a blob's snapshots, oldest first -- the order List Blobs
// reports them in ("Snapshots are listed from oldest to newest").
func (c *Container) Snapshots(name string) []*Blob {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.liveSnapshots(name)
}

// --- handlers --------------------------------------------------------------

// snapshotBlob answers `PUT ?comp=snapshot`.
//
// A lease on the base does NOT block it: Microsoft says that without an
// x-ms-lease-id "the exclusive-write lease is ignored", because a snapshot
// does not modify the blob. A lease id that IS sent must be the active one,
// or the request fails 412 -- the id is a precondition, not a requirement.
// That is why Snapshot Blob is exempt from the generic write check in
// blobOp.
func (h *Handler) snapshotBlob(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	base := c.Blob(name)
	if base == nil {
		notFoundBlob(w)
		return ""
	}
	if id := r.Header.Get("x-ms-lease-id"); id != "" {
		now := time.Now().UTC()
		if !base.Lease.held(now) {
			WriteError(w, http.StatusPreconditionFailed, "LeaseNotPresentWithBlobOperation",
				"There is currently no lease on the blob.")
			return "snapshot: lease id but no lease"
		}
		if id != base.Lease.ID {
			WriteError(w, http.StatusPreconditionFailed, "LeaseIdMismatchWithBlobOperation",
				"The lease ID specified did not match the lease ID for the blob.")
			return "snapshot: wrong lease id"
		}
	}
	var meta map[string]string
	if m := metadataFrom(r.Header); len(m) > 0 {
		meta = m
	}
	s, code, msg := c.takeSnapshot(name, meta, h.clock(), h.settings(a).Premium)
	if code != "" {
		WriteError(w, http.StatusConflict, code, msg)
		return "snapshot: refused: " + code
	}
	if s == nil {
		notFoundBlob(w)
		return ""
	}
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	h.recordChange(blobEventOf("BlobSnapshotCreated", "SnapshotBlob", a, c, s), time.Now())
	w.Header().Set("x-ms-snapshot", s.Snapshot)
	if b := c.Blob(name); b != nil && b.Version != "" {
		w.Header().Set(versionHeader, b.Version)
	}
	writeBlobWriteResponse(w, s, 201)
	return ""
}

// badTime: Microsoft documents no error for a snapshot or versionid value that
// cannot be read. The code is Nimbus's choice, from the SDK's StorageErrorCode list.
func badTime(w http.ResponseWriter, param, raw string) string {
	WriteError(w, 400, "InvalidQueryParameterValue",
		"The "+param+" query parameter must be a timestamp such as 2026-12-03T14:05:06.1234567Z; got "+raw+".")
	return param + ": unreadable time"
}

// snapshotOp handles every request that carries `?snapshot=`. It is decided
// BEFORE anything else in blobOp, because the parameter changes what the
// request is about: without this, the base blob answered instead.
func (h *Handler) snapshotOp(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name, comp, raw string) string {
	at, ok := parseSnapshotTime(raw)
	if !ok {
		return badTime(w, "snapshot", raw)
	}
	// x-ms-if-tags against the SNAPSHOT's tags, not the base's. A snapshot
	// carries its own tags -- they are copied at the moment it is taken
	// and the base's may have moved on since -- so judging the base here
	// would answer a question about a different object. The MALFORMED
	// case is already 400 in blobOp, before the snapshot is even looked
	// up; what is decided here is whether the predicate holds.
	if sn := c.SnapshotOf(name, at); sn != nil && !checkIfTags(w, r, sn) {
		return "snapshot: tag condition not met"
	}
	switch r.Method {
	case http.MethodPut:
		// The ONE exception to "a snapshot is read-only": Microsoft's Set
		// Blob Tier page (read 2026-12-15) takes a `snapshot` parameter --
		// "specifies the blob snapshot to set a tier on" -- and says
		// "Setting a tier on a snapshot is allowed as of REST version
		// 2019-12-12". A snapshot carries its own tier, so tiering one
		// must not tier the base. Refusing it was Nimbus diverging from
		// the page while quoting it.
		if comp == "tier" {
			s := c.SnapshotOf(name, at)
			if s == nil {
				notFoundBlob(w)
				return ""
			}
			return h.setBlobTier(w, r, a, c, s)
		}
		if comp == "tags" { // so does Set Blob Tags
			s := c.SnapshotOf(name, at)
			if s == nil {
				notFoundBlob(w)
				return ""
			}
			return h.setBlobTags(w, r, a, c, s)
		}
		// "After you create a snapshot, you can read, copy, or delete it,
		// but you can't modify it." Microsoft documents no error code for
		// this, and the SDK's StorageErrorCode list (azure-storage-blob
		// 12.31.1) has none specific to it -- so the CODE is Nimbus's
		// choice; the refusal is not.
		WriteError(w, 400, "InvalidQueryParameterValue",
			"A snapshot is read-only: it can be read, copied or deleted, but not written to. "+
				"Address the base blob without ?snapshot= to change it.")
		return "snapshot: write refused (comp=" + comp + ")"

	case http.MethodGet, http.MethodHead:
		s := c.SnapshotOf(name, at)
		if s == nil {
			notFoundBlob(w)
			return ""
		}
		switch comp {
		case "pagelist":
			return h.getPageRanges(w, r, c, s)
		case "blocklist":
			return h.blockList(w)
		case "tags":
			// Get Blob Tags takes a `snapshot` parameter, and the tags a
			// snapshot carries are the base's as they were when it was
			// taken -- which is the only way to read them back.
			return h.getBlobTags(w, s)
		case "":
			if r.Method == http.MethodGet && s.BlobType == "PageBlob" && h.settings(a).Premium {
				WriteError(w, 400, "InvalidOperation",
					"A snapshot of a page blob in a Premium account cannot be read with Get Blob. "+
						"Copy it to another page blob and read that.")
				return "snapshot: Get Blob on a premium page blob's snapshot"
			}
		}
		return h.getBlob(w, r, a, c, s)

	case http.MethodDelete:
		// Microsoft: "Specify this header only for a request against the
		// base blob resource", and 400 otherwise. The CODE is Nimbus's
		// choice, from the SDK's StorageErrorCode list.
		if r.Header.Get("x-ms-delete-snapshots") != "" {
			WriteError(w, 400, "InvalidHeaderValue",
				"x-ms-delete-snapshots applies to the base blob, not to one of its snapshots.")
			return "snapshot: delete-snapshots on a snapshot"
		}
		// No lease check: a snapshot cannot be leased, so the base's lease
		// does not guard it.
		found, permanent := c.removeSnapshots(name, func(s *Blob) bool { return s.snapAt.Equal(at) })
		if !found {
			notFoundBlob(w)
			return ""
		}
		h.changed(a.Name, c.Name, "update")
		h.persist(a)
		deleted(w, permanent)
		return ""
	}
	WriteError(w, 400, "InvalidUri", "Unsupported blob operation.")
	return "blob: unsupported snapshot op " + r.Method
}

// deleteBaseBlob deletes a base blob, honouring x-ms-delete-snapshots.
//
// Without the header, a blob that has snapshots is a 409 -- Microsoft
// documents the status; the code `SnapshotsPresent` is the one the SDK's
// StorageErrorCode list carries for it. `include` takes the blob and its
// snapshots, `only` takes the snapshots and KEEPS the blob.
func (h *Handler) deleteBaseBlob(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	mode := r.Header.Get("x-ms-delete-snapshots")
	if mode != "" && mode != "include" && mode != "only" {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-delete-snapshots must be include or only; got "+mode+".")
		return "blob: bad delete-snapshots"
	}
	b := c.Blob(name)
	if b == nil {
		// "The client can call Delete Blob to delete uncommitted blobs."
		if mode == "" && c.DeleteBlob(name) {
			deleted(w, true)
			return ""
		}
		notFoundBlob(w)
		return ""
	}
	// A leased blob cannot be deleted without its lease id either. Checked
	// before the delete rather than after, or the refusal would arrive with
	// the blob already gone.
	if !checkLeaseForWrite(w, r, blobLease{c: c, b: b}) {
		return "blob: delete without the lease"
	}
	gone, all := mode != "only", func(*Blob) bool { return true }
	var permanent bool
	switch mode {
	case "":
		if len(c.Snapshots(name)) > 0 {
			WriteError(w, http.StatusConflict, "SnapshotsPresent",
				"This operation is not permitted because the blob has snapshots. "+
					"Send x-ms-delete-snapshots: include to delete them with it, or only to delete just them.")
			return "blob: delete with snapshots present"
		}
		permanent = c.removeBlob(name)
	case "include":
		permanent = c.removeBlob(name)
		c.removeSnapshots(name, all)
	case "only":
		_, permanent = c.removeSnapshots(name, all)
	}
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	// `only` leaves the blob where it was, so nothing was deleted that an
	// Event Grid subscriber would call a blob.
	if gone {
		h.blobEvent("BlobDeleted", "DeleteBlob", a, c, b)
	}
	deleted(w, permanent)
	return ""
}

// includes reports whether a List Blobs `include` names one of its values.
// It is a comma list (`metadata,snapshots`), and may repeat.
func includes(vals []string, what string) bool {
	for _, v := range vals {
		for _, part := range strings.Split(v, ",") {
			if strings.TrimSpace(part) == what {
				return true
			}
		}
	}
	return false
}

// --- prevsnapshot page diff --------------------------------------------------

// pageDiff compares a page blob with an earlier snapshot of it, page by
// page, and reports what a backup tool needs to copy: a page written now
// whose bytes differ from the snapshot's (or that was not written then) is
// CHANGED, and a page written then and not now has been CLEARED. A page
// rewritten with identical bytes is not a change -- the bytes are compared,
// not only the written-ness, because the snapshot is a full copy and can be.
func pageDiff(prev, cur *Blob) (changed, cleared []pageRange) {
	size := len(cur.Content)
	if len(prev.Content) > size {
		size = len(prev.Content)
	}
	for off := 0; off < size; off += pageSize {
		pw, cw := spanCovers(prev.Written, off), spanCovers(cur.Written, off)
		switch {
		case cw && (!pw || !samePage(prev.Content, cur.Content, off)):
			changed = appendPage(changed, off)
		case pw && !cw:
			cleared = appendPage(cleared, off)
		}
	}
	return changed, cleared
}

func spanCovers(spans []pageRange, off int) bool {
	for _, s := range spans {
		if int64(off) >= s.Start && int64(off) <= s.End {
			return true
		}
	}
	return false
}

func samePage(a, b []byte, off int) bool {
	for i := off; i < off+pageSize; i++ {
		var x, y byte
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return false
		}
	}
	return true
}

// appendPage adds one page, merging it into the previous span when they
// touch -- the same merge the written spans themselves use, or a long run of
// changed pages would come back as one entry per page.
func appendPage(spans []pageRange, off int) []pageRange {
	start, end := int64(off), int64(off+pageSize-1)
	if n := len(spans); n > 0 && spans[n-1].End+1 == start {
		spans[n-1].End = end
		return spans
	}
	return append(spans, pageRange{Start: start, End: end})
}
