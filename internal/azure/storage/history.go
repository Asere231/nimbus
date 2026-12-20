package storage

import (
	"net/http"
	"net/url"
)

// Soft delete and versioning are NOT built, and this file is where they are
// refused. Snapshots (snapshot.go) are the only history Nimbus keeps.
//
// The refusals matter more than most, because ignoring these requests is not
// harmless. Measured 2026-12-19 with azure-storage-blob 12.31.1, `DELETE
// /c/b?versionid=T` -- "delete that old version" -- deleted the LIVE blob and
// answered 202, and a GET answered the current bytes as though they were the
// old ones. Turning either feature on answered 200 and kept nothing.
//
// Only turning a feature ON is refused. Off is the truth, and it is what
// azurerm sends for an ordinary blob_properties block. The ARM side is
// registerBlobServiceHooks in ../storage.go.
//
// UnsupportedQueryParameter and UnsupportedXmlNode are Azure Storage's own
// codes (both 400, both in the SDK's StorageErrorCode list); answering them
// here is Nimbus's choice, since real Azure supports these requests.

// refuseHistory answers a request that needs a history Nimbus does not keep.
// It runs in front of every blob and container operation, because the
// parameter changes what the request is ABOUT.
func refuseHistory(w http.ResponseWriter, r *http.Request, q url.Values, blob string) bool {
	switch {
	case q.Has("versionid"):
		WriteError(w, 400, "UnsupportedQueryParameter",
			"Nimbus does not implement blob versioning, so there is no version for versionid to name. "+
				"The request was refused rather than applied to the current blob.")
		return true
	case r.Method == http.MethodPut && q.Get("comp") == "undelete" && blob == "":
		WriteError(w, 400, "UnsupportedQueryParameter",
			"Nimbus does not implement container soft delete, so comp=undelete has nothing to restore: a deleted container is gone.")
		return true
	}
	return false
}
