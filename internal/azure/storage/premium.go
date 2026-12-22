package storage

import (
	"fmt"
	"net/http"
	"time"
)

// AccountSettings is what the data plane needs to know about an account and
// only ARM holds.
type AccountSettings struct {
	// Premium is a Premium_* SKU, and Kind the account's kind: a premium
	// StorageV2 account holds page blobs only, a premium BlockBlobStorage
	// one block and append blobs only (premiumtypes.go).
	Premium bool
	Kind    string
	// CrossTenantDelegation is properties.allowCrossTenantDelegationSas.
	CrossTenantDelegation bool
	// NoSharedKey is properties.allowSharedKeyAccess set to false, and
	// NoPublicAccess is properties.allowBlobPublicAccess not being true.
	// Both are the refusing half, so an account ARM does not know -- one a
	// test made by hand -- refuses nothing.
	NoSharedKey    bool
	NoPublicAccess bool
	// BlobRetention is how many days deleteRetentionPolicy keeps a deleted
	// blob, 0 when it is off, and PermanentDelete its allowPermanentDelete.
	BlobRetention   int
	PermanentDelete bool
	// Versioning is isVersioningEnabled.
	Versioning bool
	// LastAccess is lastAccessTimeTrackingPolicy.enable.
	LastAccess bool
	// ContainerRetention and ShareRetention are the same for a container and
	// for a file share.
	ContainerRetention, ShareRetention int
	// HNS is properties.isHnsEnabled: directories, ACLs and renames.
	HNS bool
	// ChangeFeed is changeFeed.enabled, and ChangeFeedRetention its
	// retentionInDays, 0 when it keeps the feed for ever. See changefeed.go.
	ChangeFeed          bool
	ChangeFeedRetention int
}

// keyRefused is the answer to a request signed with an account key when the
// account disallows them. Microsoft, "Prevent authorization with Shared Key"
// (read 2026-12-19): such a request "fails with error code 403 (Forbidden).
// Azure Storage returns an error indicating that key-based authorization
// isn't permitted on the storage account", and a service SAS or account SAS
// is signed with the same key and so is refused with it. A user delegation
// SAS is not. The page does not print the code.
func (h *Handler) keyRefused(a *Account, what string) *accessRefusal {
	if !h.settings(a).NoSharedKey {
		return nil
	}
	return refuse("KeyBasedAuthenticationNotPermitted", "Key based authentication is not permitted on this storage account: "+
		what+", and "+a.Name+" has allowSharedKeyAccess set to false. Use a bearer token or a user delegation SAS.")
}

// publicAccessRefused is the answer when an account disallows anonymous
// access, both to an anonymous request and to making a container public.
// Microsoft, "Prevent anonymous read access to containers and blobs" (read
// 2026-12-19): an anonymous request is then 409 (Conflict), or 401 for a
// service version that supports the bearer challenge; and "you can't set a
// container's anonymous access level". Nimbus answers 409 whatever the
// version, because it names the setting. The code is not printed there.
func (h *Handler) publicAccessRefused(a *Account) *accessRefusal {
	if !h.settings(a).NoPublicAccess {
		return nil
	}
	return &accessRefusal{Status: http.StatusConflict, Code: "PublicAccessNotPermitted",
		Msg: "Public access is not permitted on this storage account: " + a.Name + " does not have allowBlobPublicAccess set to true."}
}

func (h *Handler) settings(a *Account) AccountSettings {
	if h.AccountSettings == nil {
		return AccountSettings{}
	}
	return h.AccountSettings(a.Name)
}

func (h *Handler) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// Microsoft's Snapshot Blob page, read 2026-12-19, on a page blob in a Premium
// Storage account. The page gives each status and a phrase; the codes are the
// SDK's StorageErrorCode spellings of those phrases.
const (
	premiumSnapshotCap      = 100
	premiumSnapshotInterval = 10 * time.Minute
)

// premiumSnapshotRefusal decides whether one more snapshot may be taken,
// given those there are, oldest first. The interval runs from the newest one
// still there, so deleting it also clears the wait; the page does not say
// which way the service counts.
func premiumSnapshotRefusal(existing []*Blob, at time.Time) (code, msg string) {
	if len(existing) >= premiumSnapshotCap {
		return "SnapshotCountExceeded", fmt.Sprintf(
			"A page blob in a Premium account can have %d snapshots, and this one has %d. Delete one first.",
			premiumSnapshotCap, len(existing))
	}
	if n := len(existing); n > 0 {
		if next := existing[n-1].snapAt.Add(premiumSnapshotInterval); at.Before(next) {
			return "SnapshotOperationRateExceeded",
				"A page blob in a Premium account can be snapshotted once every ten minutes. The next is possible at " +
					next.Format(time.RFC3339) + "."
		}
	}
	return "", ""
}
