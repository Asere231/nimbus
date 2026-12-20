package storage

import (
	"sync/atomic"
	"time"
)

// Last access time tracking.
//
// With lastAccessTimeTrackingPolicy on, a block blob remembers when it was last
// read or written. Microsoft's "Access time tracking", read 2026-12-19: Get
// Blob and Put Blob count, reading properties, metadata and tags does not;
// "only the first read of the last 24 hours updates the last access time"; and
// "If a blob is modified between reads, the last access time is the more
// recent of the two values". A blob nobody has touched since tracking was
// turned on has none, and with the policy off none is reported.
//
// Nimbus's own readings: whatever changes Last-Modified is a modification,
// being the source of a copy is not a read, and a snapshot or a previous
// version, which the page does not mention, has no last access time.

// written notes a write, and gives a blob its place to note reads in. The
// caller has the container's lock.
func (c *Container) written(b *Blob) {
	if b.accessed == nil {
		b.accessed = new(atomic.Int64)
	}
	if k := c.keep(); k.tracking && b.BlobType == "BlockBlob" {
		b.accessed.Store(k.now().UnixNano())
	}
}

// read notes a read of a blob's content, and says whether it counted.
func (c *Container) read(b *Blob) bool {
	k := c.keep()
	if !k.tracking || b.accessed == nil || b.BlobType != "BlockBlob" || b.prior || b.Snapshot != "" {
		return false
	}
	was, now := b.accessed.Load(), k.now()
	return now.Sub(time.Unix(0, was)) >= 24*time.Hour && b.accessed.CompareAndSwap(was, now.UnixNano())
}

// lastAccess is what a client is told: "" for nothing to tell.
func (c *Container) lastAccess(b *Blob) string {
	if b.accessed == nil || b.accessed.Load() == 0 || !c.keep().tracking {
		return ""
	}
	return httpTime(time.Unix(0, b.accessed.Load()))
}
