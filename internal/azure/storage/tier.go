package storage

import (
	"net/http"
	"strings"
	"time"
)

// Set Blob Tier.
//
// Measured on 2026-12-15 with azure-storage-blob 12.31.1:
// set_standard_blob_tier("Cool") answered 400 INVALID_URI "Unsupported
// blob operation" -- a code naming a URI problem rather than a tier --
// get_blob_properties().blob_tier was None, and list_blobs reported
// "Hot" for every blob because the listing hard-coded it. So two reads of
// one blob disagreed, and the one that answered asserted a tier nobody
// had set.
//
// Microsoft's Set Blob Tier page, read 2026-12-15: PUT
// .../blob?comp=tier, "A successful operation returns status code 200
// (OK) if the new tier takes effect immediately, or status code 202
// (Accepted) if the transition to the new tier is pending", the required
// header is x-ms-access-tier, and "The operation is allowed on a page
// blob in a premium storage account and on a block blob in a blob storage
// or general purpose v2 account."
//
// WHAT A TIER DOES HERE is bookkeeping and nothing else: it is stored and
// reported. There is no archive, no rehydration, no latency and no cost
// offline, so the 202 and the 409s real Azure answers for a transition
// out of Archive never arise -- every successful tier change is immediate
// and answers 200. Stated rather than hidden, because a client that
// expects a rehydration to take hours will find it took none.

// blockBlobTiers are the values Microsoft lists for a block blob in a blob
// storage or general purpose v2 account, which is the only kind of account
// Nimbus has. The premium page tiers (P4..P60) are deliberately NOT here:
// they are for a page blob in a PREMIUM account, and accepting one would
// let a client set a tier that account could never have.
var blockBlobTiers = []string{"Hot", "Cool", "Cold", "Smart", "Archive"}

// canonicalTier returns the documented spelling of a tier, or "".
// Compared without regard to case, as every other header value here is.
func canonicalTier(v string) string {
	for _, t := range blockBlobTiers {
		if strings.EqualFold(v, t) {
			return t
		}
	}
	return ""
}

// setBlobTier answers PUT .../blob?comp=tier.
//
// It deliberately does not touch the ETag or Modified. Real Azure's
// response carries neither, a tier is not a change to the content, and a
// client comparing either between reads would otherwise see the blob
// change when only its tier did.
func (h *Handler) setBlobTier(w http.ResponseWriter, r *http.Request, a *Account, c *Container, b *Blob) string {
	raw := r.Header.Get("x-ms-access-tier")
	if raw == "" {
		WriteError(w, 400, "MissingRequiredHeader",
			"x-ms-access-tier is required on Set Blob Tier. Nimbus accepts "+
				strings.Join(blockBlobTiers, ", ")+".")
		return "set blob tier: no tier"
	}
	tier := canonicalTier(raw)
	if tier == "" {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-access-tier "+raw+" is not a tier Nimbus accepts. Microsoft lists "+
				strings.Join(blockBlobTiers, ", ")+" for a block blob in a blob storage or "+
				"general purpose v2 account, which is the only kind of account Nimbus has; the "+
				"premium page tiers P4 to P60 need a premium account.")
		return "set blob tier: " + raw
	}
	// A snapshot carries its own tier, which is why this is one call for
	// both: Container.Blob and Container.SnapshotOf each hand out the
	// stored pointer, so a base blob and a snapshot are stored the same
	// way. Microsoft: "You can set a blob tier on a snapshot, beginning
	// with REST version 2019-12-12."
	//
	// NOT through PutBlob, which stamps a fresh ETag and Last-Modified on
	// every write. Set Blob Tier's response carries neither, a tier is not
	// a change to the content, and a client comparing either between reads
	// would otherwise see the blob change when only its tier did.
	previous := b.AccessTier
	c.setTier(b, tier)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	// Only a change is a BlobTierChanged, and only on the base blob:
	// Microsoft's event names a blob, and its subject has no place for a
	// snapshot's time, so re-tiering a snapshot raises nothing (Nimbus's
	// reading -- the page does not say).
	if previous != tier && b.Snapshot == "" {
		h.blobEventTier(a, c, b, previous)
	}
	setCommonHeaders(w)
	w.WriteHeader(200)
	return ""
}

// setTier stores a tier under the container's lock and touches nothing
// else. The caller already holds the stored *Blob, so this is the lock
// rather than the assignment: a listing walking the blobs concurrently
// must not read the field as it is written.
func (c *Container) setTier(b *Blob, tier string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b.moveTier(tier, c.keep().now())
}

func (b *Blob) moveTier(tier string, now time.Time) {
	if tier != b.AccessTier {
		b.tierMoves = append(b.tierMoves[:len(b.tierMoves):len(b.tierMoves)], tierMove{now.UTC(), b.AccessTier})
		b.AccessTier = tier
	}
}
