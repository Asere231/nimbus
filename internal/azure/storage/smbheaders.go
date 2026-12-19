package storage

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// What a file has only for a client that MOUNTS the share.
//
// Every SMB file has attributes, a security descriptor and an owner, and the
// REST API can set them. Nothing here can mount a share, so nothing would ever
// act on one: a read-only attribute would not stop a write, and a descriptor
// would keep nobody out. Setting one is therefore refused by name.
//
// The DEFAULTS pass, because clients spell them out. azurerm 4.81.0 sends
// permission "inherit", attributes "None" and both times "now" on every
// create, and azure-storage-file-share 12.27.1 sends permission "preserve" on
// every resize. Those are the documented defaults, so saying them asks for
// nothing.

// smbDefaults are the values that ask for nothing, header by header.
var smbDefaults = map[string][]string{
	"x-ms-file-permission":           {"inherit", "preserve"},
	"x-ms-file-attributes":           {"none", "preserve"},
	"x-ms-file-permission-key":       nil,
	"x-ms-file-permission-format":    {"sddl"},
	"x-ms-file-property-semantics":   {"new"},
	"x-ms-file-permission-copy-mode": {"source"},
	"x-ms-file-copy-set-archive":     {"false"},
	"x-ms-file-file-type":            {"regular"},
	"x-ms-mode":                      nil,
	"x-ms-owner":                     nil,
	"x-ms-group":                     nil,
	"x-ms-file-mode-copy-mode":       nil,
	"x-ms-file-owner-copy-mode":      nil,
	"x-ms-structured-body":           nil,
	"x-ms-enabled-protocols":         {"smb"},
	"x-ms-root-squash":               nil,
	"x-ms-enable-smb-directory-lease": {
		"false"},
	"x-ms-enable-snapshot-virtual-directory-access": nil,
	"x-ms-share-provisioned-iops":                   nil,
	"x-ms-share-provisioned-bandwidth-mibps":        nil,
	"x-ms-share-paid-bursting-enabled":              {"false"},
	"x-ms-share-paid-bursting-max-iops":             nil,
	"x-ms-share-paid-bursting-max-bandwidth-mibps":  nil,
}

// refuseSMB answers a request that sets something only a mounted share, an NFS
// share or provisioned hardware would have.
func refuseSMB(w http.ResponseWriter, r *http.Request, dir bool) bool {
	for name, vals := range r.Header {
		name = strings.ToLower(name)
		allowed, known := smbDefaults[name]
		if !known || len(vals) == 0 {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(vals[0]))
		ok := v == "" || (dir && name == "x-ms-file-attributes" && v == "directory")
		for _, a := range allowed {
			ok = ok || v == a
		}
		if !ok {
			WriteError(w, 400, "UnsupportedHeader", name+": "+vals[0]+" is not implemented. Nimbus serves Azure "+
				"Files over REST only, with no SMB or NFS server and no provisioned hardware, so nothing would act on "+
				"it and it is refused rather than stored.")
			return true
		}
	}
	return false
}

// fileTimes is the three times a request may set.
type fileTimes struct{ created, lastWrite, changed time.Time }

// requestTimes reads them. A zero time is one the request leaves to the
// operation: the header is absent, or says now or preserve.
func requestTimes(w http.ResponseWriter, r *http.Request) (t fileTimes, ok bool) {
	for _, f := range []struct {
		header string
		dst    *time.Time
	}{
		{"x-ms-file-creation-time", &t.created},
		{"x-ms-file-last-write-time", &t.lastWrite},
		{"x-ms-file-change-time", &t.changed},
	} {
		v := r.Header.Get(f.header)
		if v == "" || strings.EqualFold(v, "now") || strings.EqualFold(v, "preserve") {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			// azurerm's client writes RFC 1123, where the page says ISO 8601.
			at, err = time.Parse(http.TimeFormat, strings.Replace(v, "UTC", "GMT", 1))
		}
		if err != nil {
			WriteError(w, 400, "InvalidHeaderValue", f.header+" must be a time; got "+strconv.Quote(v)+".")
			return t, false
		}
		*f.dst = at.UTC()
	}
	return t, true
}

func (n *node) setTimes(t fileTimes) {
	for _, f := range []struct{ from, to *time.Time }{
		{&t.created, &n.Created}, {&t.lastWrite, &n.LastWrite}, {&t.changed, &n.Changed},
	} {
		if !f.from.IsZero() {
			*f.to = *f.from
		}
	}
}

// setNodeHeaders writes what every answer about a file or directory carries.
// The permission key is left out: there is no descriptor for it to name.
func setNodeHeaders(w http.ResponseWriter, parent, n *node) {
	h := w.Header()
	h.Set("ETag", n.ETag)
	h.Set("Last-Modified", httpTime(n.Modified))
	h.Set("x-ms-file-attributes", attributesOf(n))
	h.Set("x-ms-file-creation-time", fileTime(n.Created))
	h.Set("x-ms-file-last-write-time", fileTime(n.LastWrite))
	h.Set("x-ms-file-change-time", fileTime(n.Changed))
	h.Set("x-ms-file-id", n.fileID())
	if parent != nil {
		h.Set("x-ms-file-parent-id", parent.fileID())
	}
}

func attributesOf(n *node) string {
	if n.dir() {
		return "Directory"
	}
	return "None"
}

func fileTime(t time.Time) string { return t.UTC().Format(snapshotLayout) }
