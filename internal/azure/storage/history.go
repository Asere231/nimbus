package storage

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"strings"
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
func refuseHistory(w http.ResponseWriter, r *http.Request, q url.Values) bool {
	switch {
	case q.Has("versionid"):
		WriteError(w, 400, "UnsupportedQueryParameter",
			"Nimbus does not implement blob versioning, so there is no version for versionid to name. "+
				"The request was refused rather than applied to the current blob.")
		return true
	case r.Method == http.MethodDelete && q.Has("deletetype"):
		// Microsoft's Delete Blob page: 409 when the feature is not enabled,
		// when neither versionid nor snapshot is given, or when what is named
		// is not soft-deleted. Here all three always hold. The page gives the
		// status and no code; InvalidOperation is Nimbus's choice.
		WriteError(w, http.StatusConflict, "InvalidOperation",
			"deletetype=permanent removes something already soft-deleted, and Nimbus does not implement soft delete. "+
				"Send the delete without it.")
		return true
	case r.Method == http.MethodPut && q.Get("comp") == "undelete":
		WriteError(w, 400, "UnsupportedQueryParameter",
			"Nimbus does not implement soft delete, so comp=undelete has nothing to restore: a deleted blob or container is gone.")
		return true
	}
	return false
}

// refuseRetention judges a Set Blob Service Properties document: the data
// plane's own switch for soft delete. A document that cannot be read cannot be
// judged, so it is refused too.
func refuseRetention(w http.ResponseWriter, raw []byte) bool {
	var doc struct {
		Retention struct {
			Enabled string `xml:"Enabled"`
		} `xml:"DeleteRetentionPolicy"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		WriteError(w, 400, "InvalidXmlDocument", "The service properties document is not valid XML: "+err.Error())
		return true
	}
	if strings.EqualFold(strings.TrimSpace(doc.Retention.Enabled), "true") {
		WriteError(w, 400, "UnsupportedXmlNode",
			"DeleteRetentionPolicy turns on soft delete, which Nimbus does not implement: "+
				"a deleted blob would be gone while the setting said it was kept.")
		return true
	}
	return false
}
