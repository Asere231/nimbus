package storage

import "time"

// BlobEvent is one change Event Grid reports about a blob. The storage
// package knows when a blob is created, deleted or re-tiered; who hears
// about it -- which subscriptions, which queues -- is the Azure server's
// business, so the handler hands the fact over and stops there, the way
// OnChange hands over container changes for the visualizer.
//
// Microsoft (event-schema-blob-storage.md, read 2026-12-18): BlobCreated
// fires "when clients use the PutBlob, PutBlockList, or CopyBlob
// operations ... and when the Block Blob is completely committed";
// BlobDeleted on DeleteBlob; BlobTierChanged on Set Blob Tier "after the
// tier change completes". So a staged block, a page or append write, a
// metadata or property write, a snapshot and a lease raise nothing.
type BlobEvent struct {
	Type          string // BlobCreated, BlobDeleted or BlobTierChanged
	API           string // PutBlob, PutBlockList, CopyBlob, DeleteBlob, SetBlobTier
	Account       string
	Container     string
	Blob          string
	ContentType   string
	ContentLength int
	BlobType      string
	ETag          string
	AccessTier    string
	PreviousTier  string
	// The rest only the change feed records (changefeed.go). Updated is
	// what a property was and is.
	Version, Snapshot string
	Updated           map[string][2]string
}

// blobEvent reports a change, if anybody is listening. Called after the
// write is stored, so a consumer reading the blob finds what the event
// describes.
func (h *Handler) blobEvent(typ, api string, a *Account, c *Container, b *Blob) {
	if b == nil {
		return
	}
	ev := blobEventOf(typ, api, a, c, b)
	// The change feed hears it whether or not Event Grid is wired up: they are
	// two consumers of one change, one delivering and one keeping, so an early
	// return on OnBlobEvent would make the feed depend on a subscription
	// nobody has to have. See changefeed.go.
	h.recordChange(ev, time.Now())
	if h.OnBlobEvent != nil {
		h.OnBlobEvent(ev)
	}
}

// blobEventOf is the event one change produces, which both consumers read.
func blobEventOf(typ, api string, a *Account, c *Container, b *Blob) BlobEvent {
	return BlobEvent{
		Type: typ, API: api, Account: a.Name, Container: c.Name, Blob: b.Name,
		ContentType: b.ContentType, ContentLength: len(b.Content), BlobType: b.BlobType,
		ETag: b.ETag, AccessTier: b.AccessTier, Version: b.Version, Snapshot: b.Snapshot,
	}
}

// blobEventTier is BlobTierChanged, which also carries the tier it left.
func (h *Handler) blobEventTier(a *Account, c *Container, b *Blob, previous string) {
	ev := BlobEvent{
		Type: "BlobTierChanged", API: "SetBlobTier", Account: a.Name, Container: c.Name,
		Blob: b.Name, ContentType: b.ContentType, ContentLength: len(b.Content),
		BlobType: b.BlobType, ETag: b.ETag, AccessTier: b.AccessTier, PreviousTier: previous,
	}
	h.recordChange(ev, time.Now())
	if h.OnBlobEvent != nil {
		h.OnBlobEvent(ev)
	}
}
