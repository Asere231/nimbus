package storage

import (
	"fmt"
	"time"
)

// AccountSettings is what the data plane needs to know about an account and
// only ARM holds.
type AccountSettings struct {
	// Premium is a Premium_* SKU.
	Premium bool
	// CrossTenantDelegation is properties.allowCrossTenantDelegationSas.
	CrossTenantDelegation bool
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
