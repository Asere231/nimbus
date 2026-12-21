package storage

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Blob soft delete.
//
// With properties.deleteRetentionPolicy on, what a delete or an overwrite
// would lose is kept for a number of days and can be had back with Undelete
// Blob. The rules are Microsoft's "Soft delete for blobs", read 2026-12-19,
// for an account with a flat namespace:
//
//	Delete Blob            the blob, and the snapshots it is asked to take
//	                       with it, are marked deleted
//	Delete of a snapshot   the snapshot is marked deleted
//	Put Blob, Put Block    the state before it becomes a SNAPSHOT that is
//	List, Copy Blob        already deleted
//	a write to a deleted   the deleted blob becomes such a snapshot, unless
//	blob                   the new one is of another type, which removes
//	                       everything deleted under the name for good
//	metadata, properties,  nothing is kept
//	tags, tier, pages,
//	appends
//
// How long is decided when a thing is deleted and does not change after:
// neither a new number of days nor turning the setting off reaches what is
// already deleted. The page says as much of turning it off; for a changed
// number of days it is Nimbus's reading.
//
// A deleted blob has no lease, and every request but Undelete Blob and a
// listing that asks for deleted ones answers 404 for it.

// keepRules is what the account keeps, asked for on every request.
type keepRules struct {
	// days is how long a deleted blob is kept; 0 is soft delete off.
	days int
	// permanent is allowPermanentDelete.
	permanent bool
	// versioning is isVersioningEnabled.
	versioning bool
	// tracking is lastAccessTimeTrackingPolicy.
	tracking bool
	now      func() time.Time
}

// deletion is set on whatever is soft-deleted.
type deletion struct {
	At    time.Time `json:"at"`
	Until time.Time `json:"until"`
	// With is, on an account with a hierarchical namespace, the deleted
	// directory whose delete took this path: "You can only access the
	// soft-deleted directory", and undeleting it brings this back.
	With string `json:"with,omitempty"`
}

// id is the deletion id a hierarchical namespace lists and Undelete Path
// names: the deletion's own instant, so one name deleted twice has two.
func (d *deletion) id() string { return strconv.FormatInt(d.At.UnixNano(), 10) }

// daysLeft counts a part of a day as one, so it is never 0 while the thing is
// still there.
func (d *deletion) daysLeft(now time.Time) int {
	const day = 24 * time.Hour
	return int((d.Until.Sub(now) + day - 1) / day)
}

func deletedFor(days int, now time.Time) *deletion {
	return &deletion{At: now.UTC(), Until: now.UTC().Add(time.Duration(days) * 24 * time.Hour)}
}

// ready gives a container the account's rules and lets go of what has been
// kept long enough. Every request addressed at it comes through here.
func (h *Handler) ready(a *Account, name string) {
	h.expireRemoved(a)
	c := a.Container(name)
	if c == nil {
		return
	}
	set := h.settings(a)
	c.rules.Store(&keepRules{days: set.BlobRetention, permanent: set.PermanentDelete, versioning: set.Versioning, tracking: set.LastAccess, now: h.clock})
	if c.expire(h.clock()) {
		h.persist(a)
	}
}

func (c *Container) keep() keepRules {
	if r := c.rules.Load(); r != nil {
		return *r
	}
	return keepRules{now: time.Now}
}

// Sweep lets go of everything whose retention has ended, in every account.
func (s *Store) Sweep(now time.Time) {
	for _, a := range s.Accounts() {
		gone := a.expireRemoved(now)
		for _, c := range a.Containers() {
			gone = c.expire(now) || gone
		}
		if gone {
			s.SaveBlobs(a)
		}
	}
}

// expire removes what has been kept long enough.
func (c *Container) expire(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dropDeleted(func(b *Blob) bool { return !now.Before(b.Deleted.Until) }, "")
}

// dropDeleted removes for good the soft-deleted things that match, under one
// name or all of them. The caller has the lock.
func (c *Container) dropDeleted(match func(*Blob) bool, only string) (any bool) {
	for name, b := range c.gone {
		if (only == "" || name == only) && match(b) {
			delete(c.gone, name)
			any = true
		}
	}
	drop := func(all map[string][]*Blob, set func(string, []*Blob)) {
		for name, list := range all {
			if only != "" && name != only {
				continue
			}
			var kept []*Blob
			for _, s := range list {
				if s.Deleted == nil || !match(s) {
					kept = append(kept, s)
				}
			}
			if len(kept) != len(list) {
				set(name, kept)
				any = true
			}
		}
	}
	drop(c.snaps, c.setSnaps)
	drop(c.versions, c.setVersions)
	return any
}

func (c *Container) setSnaps(name string, list []*Blob) {
	if len(list) == 0 {
		delete(c.snaps, name)
		return
	}
	if c.snaps == nil {
		c.snaps = map[string][]*Blob{}
	}
	c.snaps[name] = list
}

// displace puts away what a write of a whole new blob is about to replace.
// The caller has the lock.
func (c *Container) displace(name, newType string) {
	k := c.keep()
	// All versions are of one type, so deleted ones of another, which an
	// undelete would bring back beside the new blob, go for good.
	c.dropDeleted(func(b *Blob) bool { return b.prior && b.BlobType != newType }, name)
	if old := c.gone[name]; old != nil && c.hns.Load() {
		// "soft delete protects against deletes only. Overwrites aren't
		// captured." A name written again lets the deleted one go, and what
		// its delete took with it: Nimbus keeps one deletion per name, where
		// Azure keeps each under its own deletion id.
		for n, g := range c.gone {
			if n == name || g.Deleted.With == name && g.Deleted.At.Equal(old.Deleted.At) {
				delete(c.gone, n)
			}
		}
		return
	}
	if c.hns.Load() {
		return
	}
	if old := c.gone[name]; old != nil {
		delete(c.gone, name)
		if old.BlobType != newType {
			c.dropDeleted(func(*Blob) bool { return true }, name)
			return
		}
		c.keepAsSnapshot(old, old.Deleted)
		return
	}
	switch old := c.blobs[name]; {
	case old == nil || old.uncommitted:
	case c.versioned(old):
		c.archive(old)
	case k.days > 0:
		c.keepAsSnapshot(old, deletedFor(k.days, k.now()))
	}
}

// keepAsSnapshot files a state of a blob as a snapshot that is already
// deleted. The struct is copied and its bytes are not: whoever replaces the
// blob writes new ones.
func (c *Container) keepAsSnapshot(b *Blob, d *deletion) {
	s := *b
	s.Lease, s.blocks, s.accessed, s.Deleted = nil, nil, nil, d
	s.Version, s.verAt = "", time.Time{}
	s.snapAt = c.nextSnapshotTime(b.Name, c.keep().now())
	s.Snapshot = s.snapAt.Format(snapshotLayout)
	c.setSnaps(b.Name, append(c.snaps[b.Name], &s))
}

// marked is b, soft-deleted. A copy, because a reader may hold b.
func marked(b *Blob, d *deletion) *Blob {
	m := *b
	m.Lease, m.blocks, m.Deleted = nil, nil, d
	return &m
}

// removeBlob is Delete Blob for the base blob. It reports whether the blob is
// gone for good.
func (c *Container) removeBlob(name string) (permanent bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.blobs[name]
	if b == nil {
		return true
	}
	delete(c.blobs, name)
	if !b.uncommitted && c.versioned(b) {
		// "The soft delete retention period doesn't apply to the deleted blob."
		c.archive(b)
		return false
	}
	k := c.keep()
	if k.days == 0 || b.uncommitted {
		return true
	}
	if c.gone == nil {
		c.gone = map[string]*Blob{}
	}
	c.gone[name] = marked(b, deletedFor(k.days, k.now()))
	return false
}

// removeSnapshots is the same for the snapshots that match, live ones only.
func (c *Container) removeSnapshots(name string, match func(*Blob) bool) (found, permanent bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := c.keep()
	var kept []*Blob
	for _, s := range c.snaps[name] {
		switch {
		case s.Deleted != nil || !match(s):
			kept = append(kept, s)
		case k.days > 0:
			found = true
			kept = append(kept, marked(s, deletedFor(k.days, k.now())))
		default:
			found = true
		}
	}
	c.setSnaps(name, kept)
	return found, k.days == 0
}

// undelete brings back the blob and every snapshot deleted under its name. It
// is false when there is nothing of that name at all.
func (c *Container) undelete(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	restored := func(b *Blob) *Blob {
		r := *b
		r.Deleted = nil
		return &r
	}
	b := c.gone[name]
	if b != nil {
		delete(c.gone, name)
		c.blobs[name] = restored(b)
	}
	all := func(list []*Blob) []*Blob {
		list = append([]*Blob(nil), list...)
		for i, s := range list {
			if s.Deleted != nil {
				list[i] = restored(s)
			}
		}
		return list
	}
	c.setSnaps(name, all(c.snaps[name]))
	c.setVersions(name, all(c.versions[name])) // none of them becomes current
	live := c.blobs[name]
	return live != nil && !live.uncommitted || len(c.snaps[name])+len(c.versions[name]) > 0
}

// --- handlers --------------------------------------------------------------

func (h *Handler) undeleteBlob(w http.ResponseWriter, a *Account, c *Container, name string) string {
	if !c.undelete(name) {
		notFoundBlob(w)
		return ""
	}
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	setCommonHeaders(w)
	w.WriteHeader(200)
	return ""
}

// permanentDelete is Delete Blob with deletetype=permanent, which takes a
// soft-deleted snapshot or version away before its time. Microsoft's page: 409 when the
// account does not allow it, when nothing but the blob itself is named, and
// when what is named is not soft-deleted. The page prints no code;
// InvalidOperation is Nimbus's choice.
func (h *Handler) permanentDelete(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	refuse := func(why string) string {
		WriteError(w, http.StatusConflict, "InvalidOperation", "deletetype=permanent "+why)
		return "blob: permanent delete refused"
	}
	if v := r.URL.Query().Get("deletetype"); v != "permanent" {
		WriteError(w, 400, "InvalidQueryParameterValue", "deletetype can only be permanent; got "+v+".")
		return "blob: bad deletetype"
	}
	if !c.keep().permanent {
		return refuse("needs allowPermanentDelete in the account's deleteRetentionPolicy, and " + a.Name + " does not have it.")
	}
	q := r.URL.Query()
	what, v := "snapshot", q.Get("snapshot")
	if v == "" {
		what, v = "versionid", q.Get("versionid")
	}
	if v == "" {
		return refuse("removes a soft-deleted snapshot or version, and the request names none: a deleted blob itself is kept until its retention ends.")
	}
	at, ok := parseSnapshotTime(v)
	if !ok {
		return badTime(w, what, v)
	}
	c.mu.Lock()
	gone := c.dropDeleted(func(b *Blob) bool {
		if what == "versionid" {
			return b.prior && b.verAt.Equal(at)
		}
		return b.Snapshot != "" && b.snapAt.Equal(at)
	}, name)
	c.mu.Unlock()
	if !gone {
		return refuse("removes only what is already soft-deleted, and that " + what + " is not.")
	}
	h.persist(a)
	deleted(w, true)
	return ""
}

// deleted is the answer to every Delete Blob that deleted something.
func deleted(w http.ResponseWriter, permanent bool) {
	setCommonHeaders(w)
	w.Header().Set("x-ms-delete-type-permanent", map[bool]string{true: "true", false: "false"}[permanent])
	w.WriteHeader(202)
}

// removeTree is a delete on an account with a hierarchical namespace: the path,
// and for a directory everything under it. With soft delete on, all of it is
// kept, the contents marked as taken by the directory's delete. It reports
// whether it went for good.
func (c *Container) removeTree(top string, inside []string) (permanent bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := c.keep()
	d := deletedFor(k.days, k.now())
	for _, name := range append([]string{top}, inside...) {
		b := c.blobs[name]
		if b == nil {
			continue
		}
		delete(c.blobs, name)
		if k.days == 0 || b.uncommitted {
			continue
		}
		mine := *d
		if name != top {
			mine.With = top
		}
		if c.gone == nil {
			c.gone = map[string]*Blob{}
		}
		c.gone[name] = marked(b, &mine)
	}
	return k.days == 0
}

// undeleteTree is Undelete Blob on an account with a hierarchical namespace:
// the path and, for a directory, everything its delete took. id, when given,
// must be the deletion's. It returns the restored path, or nil.
func (c *Container) undeleteTree(name, id string) *Blob {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.gone[name]
	if b == nil || b.Deleted.With != "" || (id != "" && b.Deleted.id() != id) {
		return nil
	}
	back := func(g *Blob) *Blob {
		r := *g
		r.Deleted = nil
		return &r
	}
	for n, g := range c.gone {
		if n == name || g.Deleted.With == name && g.Deleted.At.Equal(b.Deleted.At) {
			delete(c.gone, n)
			c.blobs[n] = back(g)
		}
	}
	return c.blobs[name]
}

// undeletePath is Undelete Blob, or the dfs endpoint's Undelete Path, on an
// account with a hierarchical namespace. The datalake SDK sends it to the blob
// endpoint with x-ms-undelete-source "{path}?deletionid={id}", and reads
// x-ms-resource-type off the answer to know what came back. A path inside a
// deleted directory is not found by itself: the directory is undeleted.
func (h *Handler) undeletePath(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	id := ""
	if src := r.Header.Get("x-ms-undelete-source"); src != "" {
		path, query, _ := strings.Cut(src, "?")
		if p, err := url.PathUnescape(path); err == nil {
			path = p
		}
		if strings.Trim(path, "/") != name {
			WriteError(w, 400, "InvalidHeaderValue", "x-ms-undelete-source names "+path+", and this request is for "+name+".")
			return "dfs: undelete source mismatch"
		}
		v, _ := url.ParseQuery(query)
		id = v.Get("deletionid")
	}
	b := c.undeleteTree(name, id)
	if b == nil {
		notFoundBlob(w)
		return ""
	}
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	w.Header().Set("x-ms-resource-type", resourceType(b))
	setCommonHeaders(w)
	w.WriteHeader(200)
	return ""
}
