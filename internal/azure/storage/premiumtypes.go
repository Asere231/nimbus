package storage

import "net/http"

// Microsoft, "REST operations against page blobs with Azure premium storage",
// read 2026-12-20: "Premium GPv2 accounts do not support block blobs, or the
// File, Table, and Queue services. However, premium BlockBlobStorage accounts
// do support block and append blobs." Until 2026-12-20 a premium GPv2
// account took a block blob. The page gives no code; InvalidBlobType, 409,
// is the SDK's StorageErrorCode for a blob type an operation cannot take,
// and choosing it here is Nimbus's.
//
// An account of no known kind is read as StorageV2, which is what ARM
// creates when none is sent. A premium page blob's other rules are in
// premium.go and snapshot.go.

// premiumTakes says whether the account can hold a blob of this type.
func premiumTakes(set AccountSettings, blobType string) bool {
	if !set.Premium {
		return true
	}
	if set.Kind == "BlockBlobStorage" {
		return blobType == "BlockBlob" || blobType == "AppendBlob"
	}
	return blobType == "PageBlob"
}

// premiumRefuses answers the refusal, and says whether it did.
func (h *Handler) premiumRefuses(w http.ResponseWriter, a *Account, blobType string) bool {
	set := h.settings(a)
	if premiumTakes(set, blobType) {
		return false
	}
	kind := set.Kind
	if kind == "" {
		kind = "StorageV2"
	}
	takes := "page blobs only"
	if kind == "BlockBlobStorage" {
		takes = "block blobs and append blobs only"
	}
	WriteError(w, http.StatusConflict, "InvalidBlobType",
		"This is a premium "+kind+" account, which holds "+takes+"; a "+blobType+" cannot be written to it.")
	return true
}
