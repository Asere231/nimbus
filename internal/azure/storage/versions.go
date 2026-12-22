package storage

import (
	"net/http"
	"sort"
	"time"
)

// Blob versioning.
//
// With isVersioningEnabled on, every write of a whole blob and every Set Blob
// Metadata gives the blob a new version, named by the time it was made, and
// what was there becomes a PREVIOUS version: read-only, addressed with
// ?versionid=, kept until somebody deletes it. Microsoft's "Blob versioning",
// read 2026-12-19:
//
//	Put Blob, Put Block List, Copy    a new version
//	Blob, Set Blob Metadata
//	Snapshot Blob                     a new version with the same content
//	Put Page, Append Block, Set       the version that is there changes
//	Blob Properties, tags, tier
//	Delete Blob                       the current version becomes a previous
//	                                  one, and there is no current version
//	Delete Blob with versionid        that version is deleted, and is
//	                                  soft-deleted where soft delete is on
//	versioning turned off             the next write makes a blob with no
//	                                  version; those there stay
//
// A blob from before versioning has no version id. When it is written over,
// what it was becomes a previous version whose id is its creation time.
//
// A version is a full copy here, as a snapshot is (snapshot.go).

// archive files a state of a blob as a previous version. The caller has the
// lock, and hands over a blob nothing writes to any more.
func (c *Container) archive(b *Blob) {
	v := *b
	v.Lease, v.blocks, v.accessed, v.prior = nil, nil, nil, true
	v.ended = c.keep().now().UTC()
	if v.Version == "" {
		v.verAt = v.Created.UTC().Truncate(snapshotTick)
		for c.versionAt(v.Name, v.verAt) != nil {
			v.verAt = v.verAt.Add(snapshotTick)
		}
		v.Version = v.verAt.Format(snapshotLayout)
	}
	c.addVersion(&v)
}

func (c *Container) addVersion(v *Blob) {
	list := append(append([]*Blob(nil), c.versions[v.Name]...), v)
	sort.SliceStable(list, func(i, j int) bool { return list[i].verAt.Before(list[j].verAt) })
	c.setVersions(v.Name, list)
}

func (c *Container) setVersions(name string, list []*Blob) {
	if len(list) == 0 {
		delete(c.versions, name)
		return
	}
	if c.versions == nil {
		c.versions = map[string][]*Blob{}
	}
	c.versions[name] = list
}

// versionAt is a previous version, deleted or not.
func (c *Container) versionAt(name string, at time.Time) *Blob {
	for _, v := range c.versions[name] {
		if v.verAt.Equal(at) {
			return v
		}
	}
	return nil
}

// stamp gives a blob that is about to be the current one its version, or none
// with versioning off. Call it once what it replaces has been archived.
func (c *Container) stamp(b *Blob) {
	b.Version, b.verAt, b.prior = "", time.Time{}, false
	k := c.keep()
	if !k.versioning {
		return
	}
	at := k.now().UTC().Truncate(snapshotTick)
	if list := c.versions[b.Name]; len(list) > 0 && !at.After(list[len(list)-1].verAt) {
		at = list[len(list)-1].verAt.Add(snapshotTick)
	}
	b.verAt, b.Version = at, at.Format(snapshotLayout)
	// What it replaces ended when it began. After a delete there is nothing
	// to replace, and the last version keeps the time of the delete.
	if old := c.blobs[b.Name]; old != nil && !old.uncommitted {
		if list := c.versions[b.Name]; len(list) > 0 {
			last := *list[len(list)-1]
			last.ended = at
			c.setVersions(b.Name, append(append([]*Blob(nil), list[:len(list)-1]...), &last))
		}
	}
}

// versioned says whether replacing b keeps it as a previous version. One that
// has a version is kept even after versioning was turned off: "All existing
// versions persist as previous versions."
func (c *Container) versioned(b *Blob) bool { return b.Version != "" || c.keep().versioning }

// setMetadata is Set Blob Metadata, which makes a version where Put Blob
// would.
func (c *Container) setMetadata(b *Blob, meta map[string]string) *Blob {
	if c.hns.Load() || !c.versioned(b) {
		b.Metadata = meta
		return c.PutBlob(b)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.renew(b)
	next.Metadata, next.ETag, next.Modified = meta, newETag(), time.Now().UTC()
	return next
}

// renew makes the current blob a new version of itself. The caller has the
// lock.
func (c *Container) renew(b *Blob) *Blob {
	c.archive(cloneBlob(b)) // a page write changes the live bytes in place
	next := *b
	c.stamp(&next)
	c.written(&next)
	c.blobs[b.Name] = &next
	return &next
}

// Version is one version of a blob, the current one or a previous one that is
// not deleted.
func (c *Container) Version(name string, at time.Time) *Blob {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if b := c.blobs[name]; b != nil && b.Version != "" && b.verAt.Equal(at) {
		return b
	}
	if v := c.versionAt(name, at); v != nil && v.Deleted == nil {
		return v
	}
	return nil
}

// removeVersion deletes one previous version.
func (c *Container) removeVersion(name string, at time.Time) (found, permanent bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := c.keep()
	var kept []*Blob
	for _, v := range c.versions[name] {
		switch {
		case v.Deleted != nil || !v.verAt.Equal(at):
			kept = append(kept, v)
		case k.days > 0:
			found = true
			kept = append(kept, marked(v, deletedFor(k.days, k.now())))
		default:
			found = true
		}
	}
	c.setVersions(name, kept)
	return found, k.days == 0
}

// otherType is the type a name is held to: "All versions of a blob must be the
// same blob type. If a blob has previous versions, you can't overwrite a blob
// of one type with another type unless you first delete the blob and all of
// its versions." It is "" when newType may be written.
func (c *Container) otherType(name, newType string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, v := range c.versions[name] {
		if v.Deleted == nil && v.BlobType != newType {
			return v.BlobType
		}
	}
	if b := c.blobs[name]; b != nil && !b.uncommitted && b.BlobType != newType && c.versioned(b) {
		return b.BlobType // it would become such a version
	}
	return ""
}

// typeHolds answers the refusal. The page names no code: InvalidBlobType, 409,
// is Microsoft's for a type that does not suit the operation.
func typeHolds(w http.ResponseWriter, c *Container, name, newType string) bool {
	other := c.otherType(name, newType)
	if other == "" {
		return true
	}
	WriteError(w, http.StatusConflict, "InvalidBlobType", "All versions of a blob must be the same blob type, and "+name+
		" has a "+other+". Delete the blob and all of its versions before writing a "+newType+".")
	return false
}

// --- handlers --------------------------------------------------------------

// versionOp handles every request that carries ?versionid=. Like a snapshot's,
// it is decided before anything else: until 2026-12-19 the parameter was
// refused, and before that it was ignored, so deleting an old version deleted
// the live blob.
func (h *Handler) versionOp(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name, comp, raw string) string {
	at, ok := parseSnapshotTime(raw)
	if !ok {
		return badTime(w, "versionid", raw)
	}
	v := c.Version(name, at)
	if v == nil {
		notFoundBlob(w)
		return ""
	}
	if !checkIfTags(w, r, v) {
		return "version: tag condition not met"
	}
	switch r.Method {
	case http.MethodPut:
		switch comp {
		case "tier":
			return h.setBlobTier(w, r, a, c, v)
		case "tags":
			if !checkLeaseForWrite(w, r, blobLease{c: c, b: v}) {
				return "version: write without the lease"
			}
			return h.setBlobTags(w, r, a, c, v)
		}
		WriteError(w, 400, "InvalidQueryParameterValue",
			"A version is read-only: it can be read, copied, tiered, tagged or deleted. Address the blob without ?versionid= to change it.")
		return "version: write refused (comp=" + comp + ")"
	case http.MethodGet, http.MethodHead:
		if comp == "blocklist" {
			return h.blockList(w)
		}
		if !conditionsHold(w, r, v) {
			return "version: condition not met"
		}
		switch comp {
		case "pagelist":
			return h.getPageRanges(w, r, c, v)
		case "tags":
			return h.getBlobTags(w, v)
		}
		return h.getBlob(w, r, a, c, v)
	case http.MethodDelete:
		if !conditionsHold(w, r, v) {
			return "version: condition not met"
		}
		if !v.prior {
			// Reported of Azure, and on no page of Microsoft's that was read.
			WriteError(w, http.StatusForbidden, "OperationNotAllowedOnRootBlob",
				"The current version cannot be deleted by its versionid. Delete the blob without one: it becomes a previous version, "+
					"which can be.")
			return "version: delete of the current version"
		}
		found, permanent := c.removeVersion(name, at)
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
	return "blob: unsupported version op " + r.Method
}

// checkVersionShape is what a SAS for one version (sr=bv) must come with. The
// time it signs is the version's and is not in the token: azure-storage-blob
// 12.31.1 leaves it to the request's versionid, from where parseSAS has taken
// it, so a token used on another version fails its signature.
func (t *sasToken) checkVersionShape() *accessRefusal {
	if t.snapshot == "" {
		return refuse("AuthorizationResourceTypeMismatch",
			"This SAS is for one version of a blob (sr=bv), and the request names none with versionid.")
	}
	return nil
}
