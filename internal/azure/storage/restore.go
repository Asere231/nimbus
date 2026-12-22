package storage

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Point-in-time restore: the block blobs of an account, or of ranges of it,
// as they were at an earlier moment. The rules are Microsoft's "Point-in-time
// restore for block blobs", read 2026-12-22.
//
// What a blob was is found in its previous versions, which the policy makes
// the account keep. Each says when it began (its version id) and when it
// ended. The end is needed because a delete, like an overwrite, leaves a
// previous version: a blob deleted before the restore point has versions from
// before it, and was not there. A version with no end is from before ends
// were kept, so it ended before the policy was turned on, and no restore point
// is that old.
//
// A tier changes a version in place, so its moves are kept beside it. Index
// tags and Set Blob Properties do too and are NOT put back: the page says
// nothing of either.

// tierMove is one change of a blob's tier.
type tierMove struct {
	At   time.Time `json:"at"`
	From string    `json:"from"`
}

func (b *Blob) tierAt(at time.Time) string {
	for _, m := range b.tierMoves {
		if m.At.After(at) {
			return m.From
		}
	}
	return b.AccessTier
}

// blobAt is the state that was current at an instant, or nil. The caller has
// the lock.
func (c *Container) blobAt(name string, at time.Time) *Blob {
	if b := c.blobs[name]; b != nil && !b.uncommitted {
		since := b.verAt
		if b.Version == "" {
			since = b.Created // from before versioning, as archive reads it
		}
		if !since.After(at) {
			return b
		}
	}
	list := c.versions[name]
	for i := len(list) - 1; i >= 0; i-- {
		if v := list[i]; !v.verAt.After(at) {
			if v.ended.After(at) {
				return v
			}
			return nil
		}
	}
	return nil
}

// RestoreRange is from Start, inclusive, to End, exclusive, over
// "container/blob". Empty is the account's own start or end.
type RestoreRange struct {
	Start string `json:"startRange"`
	End   string `json:"endRange"`
}

func inRanges(ranges []RestoreRange, name string) bool {
	for _, r := range ranges {
		if name >= r.Start && (r.End == "" || name < r.End) {
			return true
		}
	}
	return false
}

// RestoreBlobs puts the block blobs in the ranges back to what they were. It
// "either succeeds completely in restoring all changes, or it fails": every
// blob is judged before one is touched, and nothing else reaches the
// containers meanwhile. It returns why it failed, or "".
func (h *Handler) RestoreBlobs(account string, at time.Time, ranges []RestoreRange) string {
	a := h.store.Account(account)
	if a == nil {
		return "the account has no blob service"
	}
	h.restoreMu.Lock() // "only one restore operation on a storage account at a time"
	defer h.restoreMu.Unlock()

	var held []*Container
	for _, c := range a.Containers() {
		if c.Name != ChangeFeedContainer {
			h.ready(a, c.Name)
			held = append(held, c)
		}
	}
	changes, why := restoreBlobs(a.goneSince(at), held, at, h.clock(), ranges)
	if why != "" {
		return why
	}
	for _, ch := range changes {
		// Both are changes to a blob, so the feed has them. The api is
		// Nimbus's: Microsoft's page names none for a restore.
		h.recordChange(blobEventOf(ch.event, "RestoreBlobRanges", a, ch.c, ch.b), h.clock())
	}
	for _, c := range held {
		h.changed(a.Name, c.Name, "update")
	}
	h.persist(a)
	return ""
}

type restored struct {
	c     *Container
	b     *Blob
	event string
}

func restoreBlobs(gone, held []*Container, at, now time.Time, ranges []RestoreRange) (done []restored, why string) {
	for _, c := range gone {
		c.mu.RLock()
		hit := false
		for name := range c.everyName() {
			hit = hit || inRanges(ranges, c.Name+"/"+name)
		}
		c.mu.RUnlock()
		if hit {
			return nil, "container " + c.Name + " was deleted after the restore point, and a restore does not bring a container back"
		}
	}
	for _, c := range held {
		c.mu.Lock()
		defer c.mu.Unlock()
	}

	type step struct {
		c        *Container
		cur, was *Blob
	}
	var steps []step
	for _, c := range held {
		names := c.everyName()
		sorted := make([]string, 0, len(names))
		for name := range names {
			sorted = append(sorted, name)
		}
		sort.Strings(sorted)
		for _, name := range sorted {
			full := c.Name + "/" + name
			if !inRanges(ranges, full) {
				continue
			}
			cur, was := c.blobs[name], c.blobAt(name, at)
			if cur != nil && cur.uncommitted {
				cur = nil
			}
			if cur != nil && cur.BlobType != "BlockBlob" || was != nil && was.BlobType != "BlockBlob" {
				continue // "You can't restore append blobs, page blobs"
			}
			if cur != nil && cur.AccessTier == "Archive" || was != nil && was.tierAt(at) == "Archive" {
				return nil, full + " is or was in the archive tier, which cannot be restored"
			}
			if cur == nil && was == nil {
				continue
			}
			if cur != nil && cur != was && cur.Lease.held(now) {
				return nil, full + " has an active lease and has changed since the restore point"
			}
			steps = append(steps, step{c, cur, was})
		}
	}

	for _, s := range steps {
		if s.cur == s.was {
			s.cur.moveTier(s.was.tierAt(at), now)
			continue
		}
		if s.was == nil {
			delete(s.c.blobs, s.cur.Name)
			s.c.archive(s.cur)
			done = append(done, restored{s.c, s.cur, "BlobDeleted"})
			continue
		}
		next := cloneBlob(s.was)
		next.AccessTier = s.was.tierAt(at)
		next.Lease, next.Deleted, next.ended = nil, nil, time.Time{}
		next.ETag, next.Modified = newETag(), now.UTC()
		if s.cur != nil {
			s.c.archive(s.cur)
		}
		s.c.stamp(next)
		s.c.written(next)
		s.c.blobs[next.Name] = next
		done = append(done, restored{s.c, next, "BlobCreated"})
	}
	return done, ""
}

// everyName is every name with a blob or a previous version. The caller has the
// lock.
func (c *Container) everyName() map[string]bool {
	out := make(map[string]bool, len(c.blobs))
	for name := range c.blobs {
		out[name] = true
	}
	for name := range c.versions {
		out[name] = true
	}
	return out
}

// goneSince is the soft-deleted containers deleted after an instant. One that
// was deleted for good is not known any more.
func (a *Account) goneSince(at time.Time) (out []*Container) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, c := range a.goneContainers {
		if c.removed != nil && c.removed.At.After(at) {
			out = append(out, c)
		}
	}
	return out
}

// RestoreStatus is the last restore of an account, as ARM reports it.
type RestoreStatus struct {
	Status        string          `json:"status"`
	FailureReason string          `json:"failureReason,omitempty"`
	RestoreID     string          `json:"restoreId"`
	Parameters    json.RawMessage `json:"parameters"`
}

// SetRestoreStatus keeps it, and LastRestore is it, or nil.
func (h *Handler) SetRestoreStatus(account string, st *RestoreStatus) {
	if a := h.store.Account(account); a != nil {
		a.lastRestore.Store(st)
		h.persist(a)
	}
}

func (h *Handler) LastRestore(account string) *RestoreStatus {
	if a := h.store.Account(account); a != nil {
		return a.lastRestore.Load()
	}
	return nil
}

// ParseRestoreRanges reads what a client sent: at most ten, each with a start
// before its end.
func ParseRestoreRanges(ranges []RestoreRange) ([]RestoreRange, error) {
	if len(ranges) == 0 {
		return []RestoreRange{{}}, nil // "or omit the range to restore all containers"
	}
	if len(ranges) > 10 {
		return nil, fmt.Errorf("a restore takes at most 10 ranges; got %d", len(ranges))
	}
	for _, r := range ranges {
		if r.End != "" && r.Start >= r.End {
			return nil, fmt.Errorf("the range from %q to %q is empty: the end is exclusive and must come after the start", r.Start, r.End)
		}
	}
	return ranges, nil
}
