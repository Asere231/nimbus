package storage

import (
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// List Blobs and List Containers.
//
// Both are read in pages: at most maxresults entries, and a NextMarker that
// the next request sends back. Until 2026-12-19 neither sent one. List Blobs
// stopped at maxresults and called the list complete, so a client asking for
// two at a time was told that a container of five holds two
// (azure-storage-blob 12.31.1); List Containers ignored maxresults. The
// values of `include` other than snapshots and permissions were ignored too.
//
// A marker names the entry the next page STARTS with, so it stays right when
// what it names is deleted in between: the walk goes on from the next one.

type blobList struct {
	XMLName    xml.Name  `xml:"EnumerationResults"`
	Endpoint   string    `xml:"ServiceEndpoint,attr"`
	Container  string    `xml:"ContainerName,attr"`
	Prefix     string    `xml:"Prefix,omitempty"`
	Marker     string    `xml:"Marker,omitempty"`
	MaxResults int       `xml:"MaxResults,omitempty"`
	Delimiter  string    `xml:"Delimiter,omitempty"`
	Blobs      blobsNode `xml:"Blobs"`
	NextMarker string    `xml:"NextMarker"`
}

type blobsNode struct {
	Blob       []blobItem   `xml:"Blob"`
	BlobPrefix []prefixItem `xml:"BlobPrefix"`
}

type prefixItem struct {
	Name string `xml:"Name"`
	// Properties are the directory's, on a hierarchical namespace.
	Properties *blobProps `xml:"Properties,omitempty"`
}

type blobItem struct {
	Name string `xml:"Name"`
	// Snapshot is set only on a SNAPSHOT entry, which include=snapshots
	// adds; a base blob has none.
	Snapshot   string       `xml:"Snapshot,omitempty"`
	Version    string       `xml:"VersionId,omitempty"`
	Current    string       `xml:"IsCurrentVersion,omitempty"`
	Deleted    string       `xml:"Deleted,omitempty"`
	DeletionID string       `xml:"DeletionId,omitempty"`
	OnlyVers   string       `xml:"HasVersionsOnly,omitempty"`
	Properties blobProps    `xml:"Properties"`
	Metadata   *metadataXML `xml:"Metadata,omitempty"`
	Tags       *tagsDoc     `xml:"Tags,omitempty"`
}

type blobProps struct {
	Created      string `xml:"Creation-Time"`
	Accessed     string `xml:"LastAccessTime,omitempty"`
	LastModified string `xml:"Last-Modified"`
	ETag         string `xml:"Etag"`
	Length       int    `xml:"Content-Length"`
	ContentType  string `xml:"Content-Type"`
	Encoding     string `xml:"Content-Encoding,omitempty"`
	Language     string `xml:"Content-Language,omitempty"`
	ContentMD5   string `xml:"Content-MD5,omitempty"`
	Disposition  string `xml:"Content-Disposition,omitempty"`
	CacheControl string `xml:"Cache-Control,omitempty"`
	Sequence     *int64 `xml:"x-ms-blob-sequence-number,omitempty"`
	BlobType     string `xml:"BlobType"`
	LeaseStatus  string `xml:"LeaseStatus,omitempty"`
	LeaseState   string `xml:"LeaseState,omitempty"`
	LeaseDur     string `xml:"LeaseDuration,omitempty"`
	CopyID       string `xml:"CopyId,omitempty"`
	CopyStatus   string `xml:"CopyStatus,omitempty"`
	CopySource   string `xml:"CopySource,omitempty"`
	CopyProgress string `xml:"CopyProgress,omitempty"`
	CopyTime     string `xml:"CopyCompletionTime,omitempty"`
	CopyWhy      string `xml:"CopyStatusDescription,omitempty"`
	AccessTier   string `xml:"AccessTier,omitempty"`
	ServerEncr   bool   `xml:"ServerEncrypted"`
	DeletedTime  string `xml:"DeletedTime,omitempty"`
	DaysLeft     int    `xml:"RemainingRetentionDays,omitempty"`
	TagCount     int    `xml:"TagCount,omitempty"`
	ResourceType string `xml:"ResourceType,omitempty"`
	Owner        string `xml:"Owner,omitempty"`
	Group        string `xml:"Group,omitempty"`
	Permissions  string `xml:"Permissions,omitempty"`
	ACL          string `xml:"Acl,omitempty"`
}

// listKey is where an entry is in the order of a listing: its name, and what
// tells apart the several a name may have.
type listKey struct{ name, sub string }

func (k listKey) marker() string {
	return base64.RawURLEncoding.EncodeToString([]byte(k.name)) + "." + base64.RawURLEncoding.EncodeToString([]byte(k.sub))
}

func readMarker(v string) (k listKey, ok bool) {
	a, b, found := strings.Cut(v, ".")
	name, err1 := base64.RawURLEncoding.DecodeString(a)
	sub, err2 := base64.RawURLEncoding.DecodeString(b)
	return listKey{string(name), string(sub)}, found && err1 == nil && err2 == nil
}

// listBlobs implements the prefix/delimiter walk. With a delimiter, names that
// share a prefix up to the next delimiter collapse into a single BlobPrefix --
// that is what makes `az storage blob list` look like it has directories.
func (h *Handler) listBlobs(w http.ResponseWriter, r *http.Request, a *Account, c *Container) string {
	q := r.URL.Query()
	prefix, delim, hns := q.Get("prefix"), q.Get("delimiter"), c.hns.Load()
	if v := q.Get("showonly"); v != "" && !(hns && v == "deleted") {
		// Ignored, "deleted" listed what is there as though it were gone.
		// It is what the datalake SDK's list_deleted_paths sends, on an
		// account with a hierarchical namespace, and is served there.
		WriteError(w, 400, "UnsupportedQueryParameter", "Nimbus does not implement showonly="+v+".")
		return "blob: showonly"
	}
	if hns && delim != "" && delim != "/" {
		WriteError(w, 400, "InvalidQueryParameterValue",
			"On an account with a hierarchical namespace the only delimiter is /; got "+delim+".")
		return "blob: bad delimiter"
	}
	size, ok := listMax(w, q.Get("maxresults"))
	if !ok {
		return "blob: bad maxresults"
	}
	order := func(name string) string { return name }
	if hns {
		order = slashFirst
	}
	before := func(a, b listKey) bool {
		if x, y := order(a.name), order(b.name); x != y {
			return x < y
		}
		return a.sub < b.sub
	}
	start := listKey{name: q.Get("startFrom")}
	if m := q.Get("marker"); m != "" {
		if start, ok = readMarker(m); !ok {
			WriteError(w, 400, "InvalidQueryParameterValue", "The marker is not one a listing here returned.")
			return "blob: bad marker"
		}
	}

	out := blobList{
		Endpoint:  "https://" + a.Name + ".blob/",
		Container: c.Name, Prefix: prefix, Delimiter: delim, Marker: q.Get("marker"),
	}
	if q.Get("maxresults") != "" {
		out.MaxResults = size
	}
	want := listWants(q["include"])
	if q.Get("showonly") == "deleted" {
		want.deleted, want.onlyDeleted = true, true
	}
	now := h.clock()
	seen, listed := map[string]bool{}, 0
	// add puts one entry in, or ends the page with a marker at it.
	add := func(k listKey, put func()) (more bool) {
		if before(k, start) {
			return true
		}
		if listed == size {
			out.NextMarker = k.marker()
			return false
		}
		listed++
		put()
		return true
	}
	names := c.names(prefix)
	sort.Slice(names, func(i, j int) bool { return order(names[i]) < order(names[j]) })
walk:
	for _, name := range names {
		entries := c.entries(name, want)
		if len(entries) == 0 {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		p, dir := "", (*blobProps)(nil)
		if i := strings.Index(rest, delim); delim != "" && i >= 0 {
			p = prefix + rest[:i+len(delim)]
		} else if b := entries[len(entries)-1].blob; delim != "" && b.dir {
			// A directory at this level is a prefix whether or not anything
			// is in it.
			props := h.listedProps(c, b, want, now)
			p, dir = name+delim, &props
		}
		if p != "" {
			if !seen[p] {
				seen[p] = true
				if !add(listKey{name: p}, func() {
					out.Blobs.BlobPrefix = append(out.Blobs.BlobPrefix, prefixItem{Name: p, Properties: dir})
				}) {
					break walk
				}
			}
			continue
		}
		for _, e := range entries {
			if !add(listKey{name, e.sub}, func() { out.Blobs.Blob = append(out.Blobs.Blob, h.listed(c, e, want, now)) }) {
				break walk
			}
		}
	}
	writeXML(w, 200, out)
	return ""
}

// listWant is what a listing's `include` asked for.
type listWant struct {
	snapshots, metadata, uncommitted, copies, tags, permissions, deleted, versions, onlyVersions bool
	// onlyDeleted is showonly=deleted, and inside what a deleted directory
	// took, which only persistence asks for.
	onlyDeleted, inside bool
}

func listWants(include []string) listWant {
	return listWant{
		snapshots: includes(include, "snapshots"), metadata: includes(include, "metadata"),
		uncommitted: includes(include, "uncommittedblobs"), copies: includes(include, "copy"),
		tags: includes(include, "tags"), permissions: includes(include, "permissions"),
		deleted: includes(include, "deleted"), versions: includes(include, "versions"),
		onlyVersions: includes(include, "deletedwithversions"),
	}
}

// listEntry is one of the things a name has in a listing. sub orders them.
type listEntry struct {
	blob *Blob
	sub  string
	// only is set for a name that has versions and no current one.
	only bool
}

// names is every name the listing may have an entry for.
func (c *Container) names(prefix string) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	all := map[string]bool{}
	for n := range c.blobs {
		all[n] = true
	}
	for n := range c.gone {
		all[n] = true
	}
	for n := range c.snaps {
		all[n] = true
	}
	for n := range c.versions {
		all[n] = true
	}
	out := []string{}
	for n := range all {
		if strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	}
	return out
}

// entries is what a name has, in the order it is listed. A blob's snapshots
// come before it, oldest to newest -- Microsoft: "Snapshots are listed from
// oldest to newest". Where they sit relative to the base is not stated; before
// it is Nimbus's choice.
func (c *Container) entries(name string, want listWant) []listEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []listEntry
	if want.snapshots {
		for _, s := range c.snaps[name] {
			// "Deleted snapshots are included in list response if
			// include=deleted,snapshot was specified".
			if (s.Deleted == nil && !want.onlyDeleted) || (s.Deleted != nil && want.deleted) {
				out = append(out, listEntry{blob: s, sub: "s" + s.Snapshot})
			}
		}
	}
	if want.versions {
		for _, v := range c.versions[name] {
			if (v.Deleted == nil && !want.onlyDeleted) || (v.Deleted != nil && want.deleted) {
				out = append(out, listEntry{blob: v, sub: "v" + v.Version})
			}
		}
	}
	if b := c.blobs[name]; b != nil && (want.uncommitted || !b.uncommitted) && !want.onlyDeleted {
		out = append(out, listEntry{blob: b, sub: "z"})
	}
	// A path inside a deleted directory is reached only through it.
	if b := c.gone[name]; b != nil && want.deleted && (b.Deleted.With == "" || want.inside) {
		out = append(out, listEntry{blob: b, sub: "z"})
	}
	if list := c.versions[name]; len(list) > 0 && want.onlyVersions && c.blobs[name] == nil {
		// Microsoft does not say what such an entry's properties are. The
		// newest version's are Nimbus's choice.
		out = append(out, listEntry{blob: list[len(list)-1], sub: "zz", only: true})
	}
	return out
}

func (h *Handler) listed(c *Container, e listEntry, want listWant, now time.Time) blobItem {
	b := e.blob
	item := blobItem{Name: b.Name, Snapshot: b.Snapshot, Properties: h.listedProps(c, b, want, now)}
	if b.Version != "" && !e.only {
		item.Version = b.Version
		if !b.prior {
			item.Current = "true"
		}
	}
	if e.only {
		item.OnlyVers = "true"
	}
	if b.Deleted != nil && !e.only {
		item.Deleted = "true"
		if c.hns.Load() && b.Snapshot == "" {
			item.DeletionID = b.Deleted.id()
		}
	}
	if want.metadata && len(b.Metadata) > 0 {
		item.Metadata = &metadataXML{b.Metadata}
	}
	if want.tags && len(b.Tags) > 0 {
		doc := tagsDocOf(b.Tags)
		item.Tags = &doc
	}
	return item
}

// listedProps is a blob's Properties. The tier and the lease were CONSTANTS
// until 2026-12-15, and both were lies a client could read: a leased blob came
// back "unlocked"/"available" here while Get Blob Properties on the same blob
// said "locked"/"leased", and every blob claimed AccessTier "Hot" whether or
// not anybody had set a tier. An omitted tier is the honest answer for a blob
// nobody has tiered.
func (h *Handler) listedProps(c *Container, b *Blob, want listWant, now time.Time) blobProps {
	p := blobProps{
		Created:      httpTime(b.Created),
		Accessed:     c.lastAccess(b),
		LastModified: httpTime(b.Modified), ETag: b.ETag,
		Length: len(b.Content), ContentType: contentTypeOf(b),
		Encoding: b.Encoding, Language: b.Language, Disposition: b.Disposition, CacheControl: b.CacheControl,
		ContentMD5: b.MD5(), BlobType: b.BlobType,
		LeaseStatus: leaseStatus(b.Lease, now), LeaseState: leaseState(b.Lease, now),
		LeaseDur:   leaseDuration(b.Lease, now),
		AccessTier: b.AccessTier, ServerEncr: true, TagCount: len(b.Tags),
	}
	if d := b.Deleted; d != nil {
		// "Deleted blobs listed in the response don't include the Lease
		// elements, because deleted blobs can't have active leases."
		p.LeaseStatus, p.LeaseState, p.LeaseDur = "", "", ""
		p.DeletedTime, p.DaysLeft = httpTime(d.At), d.daysLeft(now)
	}
	if b.BlobType == "PageBlob" {
		n := b.SequenceNumber
		p.Sequence = &n
	}
	if want.copies && b.CopyID != "" {
		p.CopyID, p.CopyStatus, p.CopySource, p.CopyProgress, p.CopyWhy =
			b.CopyID, b.CopyStatus, b.CopySource, b.CopyProgress, b.CopyWhy
		if !b.copying() {
			p.CopyTime = httpTime(b.CopyCompleted)
		}
	}
	if b.posix != nil {
		p.ResourceType = resourceType(b)
		if want.permissions {
			p.Owner, p.Group, p.Permissions, p.ACL = b.posix.Owner, b.posix.Group, b.posix.permissions(), b.posix.ACL
		}
	}
	return p
}

// --- containers ---------------------------------------------------------------

type containerList struct {
	XMLName    xml.Name        `xml:"EnumerationResults"`
	Endpoint   string          `xml:"ServiceEndpoint,attr"`
	Prefix     string          `xml:"Prefix,omitempty"`
	Marker     string          `xml:"Marker,omitempty"`
	MaxResults int             `xml:"MaxResults,omitempty"`
	Containers []containerItem `xml:"Containers>Container"`
	NextMarker string          `xml:"NextMarker"`
}

type containerItem struct {
	Name       string         `xml:"Name"`
	Version    string         `xml:"Version,omitempty"`
	Deleted    string         `xml:"Deleted,omitempty"`
	Properties containerProps `xml:"Properties"`
	Metadata   *metadataXML   `xml:"Metadata,omitempty"`
}

type containerProps struct {
	LastModified string `xml:"Last-Modified"`
	ETag         string `xml:"Etag"`
	LeaseStatus  string `xml:"LeaseStatus,omitempty"`
	LeaseState   string `xml:"LeaseState,omitempty"`
	LeaseDur     string `xml:"LeaseDuration,omitempty"`
	PublicAccess string `xml:"PublicAccess,omitempty"`
	HasImmutabil bool   `xml:"HasImmutabilityPolicy"`
	HasLegalHold bool   `xml:"HasLegalHold"`
	DeletedTime  string `xml:"DeletedTime,omitempty"`
	DaysLeft     int    `xml:"RemainingRetentionDays,omitempty"`
}

func (h *Handler) listContainers(w http.ResponseWriter, a *Account, q url.Values) string {
	size, ok := listMax(w, q.Get("maxresults"))
	if !ok {
		return "blob: bad maxresults"
	}
	prefix := q.Get("prefix")
	var start listKey
	if m := q.Get("marker"); m != "" {
		if start, ok = readMarker(m); !ok {
			WriteError(w, 400, "InvalidQueryParameterValue", "The marker is not one a listing here returned.")
			return "blob: bad marker"
		}
	}
	// The lease is read from each container rather than asserted: this
	// listing said "unlocked"/"available" for a container that was
	// plainly leased, which is the same fault Get Container Properties
	// had with the same two constants.
	now := h.clock()
	out := containerList{Endpoint: "https://" + a.Name + ".blob/", Prefix: prefix, Marker: q.Get("marker")}
	if q.Get("maxresults") != "" {
		out.MaxResults = size
	}
	withMeta := includes(q["include"], "metadata")
	for _, c := range a.containersToList(includes(q["include"], "deleted")) {
		if c.Name == ChangeFeedContainer || !strings.HasPrefix(c.Name, prefix) || c.Name < start.name || c.Name == start.name && c.order() < start.sub {
			continue
		}
		if len(out.Containers) == size {
			out.NextMarker = listKey{c.Name, c.order()}.marker()
			break
		}
		item := containerItem{
			Name: c.Name,
			Properties: containerProps{
				LastModified: httpTime(c.Modified), ETag: c.ETag,
				LeaseStatus: leaseStatus(c.Lease, now), LeaseState: leaseState(c.Lease, now),
				LeaseDur:     leaseDuration(c.Lease, now),
				PublicAccess: c.PublicAccess,
			},
		}
		if d := c.removed; d != nil {
			item.Version, item.Deleted = d.Version, "true"
			item.Properties.LeaseStatus, item.Properties.LeaseState, item.Properties.LeaseDur = "", "", ""
			item.Properties.DeletedTime, item.Properties.DaysLeft = httpTime(d.At), d.daysLeft(now)
		}
		if withMeta && len(c.Metadata) > 0 {
			item.Metadata = &metadataXML{c.Metadata}
		}
		out.Containers = append(out.Containers, item)
	}
	writeXML(w, 200, out)
	return ""
}
