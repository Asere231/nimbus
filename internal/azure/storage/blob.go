package storage

import (
	"encoding/xml"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The blob service. Paths are "/", "/{container}" or "/{container}/{blob}",
// and the operation is decided by the method plus the restype and comp query
// parameters -- there are no verbs in the path.
//
//	GET  /?comp=properties&restype=service   service settings (azurerm polls this)
//	GET  /?comp=list                         list containers
//	PUT  /{c}?restype=container              create container
//	GET  /{c}?restype=container&comp=list    list blobs
//	PUT  /{c}/{b}                            put blob
//	GET  /{c}/{b}                            get blob
func (h *Handler) serveBlob(w http.ResponseWriter, r *http.Request, a *Account) string {
	q := r.URL.Query()
	restype, comp := q.Get("restype"), q.Get("comp")
	container, blob := splitBlobPath(r.URL.Path)

	// A name that will become a path is judged here, once, in front of every
	// blob operation. One enforcement point rather than a check inside each
	// handler, for the reason the AWS authorization work wrote down: a check
	// each operation performs for itself is a silent grant the moment one
	// forgets to ask. Both segments are checked, because a CONTAINER named
	// ".." escapes just as surely as a blob named "../..".
	if (container != "" && !blobNameIsSafe(container)) || (blob != "" && !blobNameIsSafe(blob)) {
		WriteError(w, 400, "InvalidResourceName",
			"The specified resource name contains invalid characters.")
		return "blob: unsafe resource name"
	}
	if container != "" && refuseHistory(w, r, q) {
		return "blob: needs soft delete or versioning, which Nimbus does not implement"
	}

	switch {
	case container == "" && restype == "service" && comp == "userdelegationkey":
		return h.userDelegationKey(w, r, a, ServiceBlob)
	case container == "" && restype == "service":
		return h.serviceProperties(w, r, a, ServiceBlob, comp)
	case container == "" && comp == "list":
		return h.listContainers(w, a, q)
	case container == "" && comp == "blobs":
		// Find Blobs by Tags, account level -- the one URI Microsoft's
		// page documents (tagfilter.go).
		return h.findBlobsByTags(w, r, a, "")
	case container == "":
		WriteError(w, 400, "InvalidUri", "The request URI is not valid.")
		return "blob: unrecognised account-level request"

	case blob == "" && restype == "container" && comp == "blobs":
		// Find Blobs by Tags, CONTAINER level. Microsoft's REST page does
		// not document this URI at all; both real clients send it (see
		// tagfilter.go).
		return h.findBlobsByTags(w, r, a, container)
	case blob == "" && restype == "container":
		return h.containerOp(w, r, a, container, comp)
	case blob == "":
		WriteError(w, 400, "InvalidUri", "Missing restype=container.")
		return "blob: container request without restype"

	default:
		return h.blobOp(w, r, a, container, blob, comp)
	}
}

// splitBlobPath turns "/container/some/blob.txt" into ("container",
// "some/blob.txt"). Blob names routinely contain slashes -- that is how the
// portal fakes directories -- so only the first segment is the container.
func splitBlobPath(p string) (container, blob string) {
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "", ""
	}
	if i := strings.Index(p, "/"); i >= 0 {
		return p[:i], p[i+1:]
	}
	return p, ""
}

// --- service level ---------------------------------------------------------

// serviceProperties stores and returns the service settings document verbatim.
//
// azurerm polls GET here right after creating an account to decide the data
// plane is available, and fails the apply if it does not answer. The document
// also carries the static-website settings, which azurerm reads back, so
// echoing exactly what was written keeps the plan clean.
func (h *Handler) serviceProperties(w http.ResponseWriter, r *http.Request, a *Account, svc Service, comp string) string {
	if comp == "stats" {
		writeXML(w, 200, struct {
			XMLName xml.Name `xml:"StorageServiceStats"`
			Geo     struct {
				Status       string `xml:"Status"`
				LastSyncTime string `xml:"LastSyncTime"`
			} `xml:"GeoReplication"`
		}{})
		return ""
	}
	switch r.Method {
	case http.MethodGet:
		if raw, ok := a.ServiceProps[svc]; ok && len(raw) > 0 {
			w.Header().Set("Content-Type", "application/xml")
			setCommonHeaders(w)
			w.WriteHeader(200)
			_, _ = w.Write(raw)
			return ""
		}
		writeXML(w, 200, defaultServiceProperties(svc))
		return ""
	case http.MethodPut:
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			WriteError(w, 400, "InvalidXmlDocument", "The XML document could not be read.")
			return ""
		}
		if svc == ServiceBlob && refuseRetention(w, raw) {
			return "blob: refused service properties"
		}
		if a.ServiceProps == nil {
			a.ServiceProps = map[Service][]byte{}
		}
		a.ServiceProps[svc] = raw
		// Without this the settings lived only in memory, and a --persist
		// restart put the service's logging and metrics back to their
		// defaults. See Store.SaveServiceProps.
		h.store.SaveServiceProps(a)
		setCommonHeaders(w)
		w.WriteHeader(202)
		return ""
	}
	WriteError(w, 405, "UnsupportedHttpVerb", "The resource does not support "+r.Method+".")
	return ""
}

// StorageServiceProperties is the settings document. Only the fields clients
// actually read are modelled; the rest round-trip as raw XML because PUT
// stores the body verbatim.
type StorageServiceProperties struct {
	XMLName       xml.Name `xml:"StorageServiceProperties"`
	DefaultVer    string   `xml:"DefaultServiceVersion,omitempty"`
	Logging       *logging `xml:"Logging,omitempty"`
	HourMetrics   *metrics `xml:"HourMetrics,omitempty"`
	MinuteMetrics *metrics `xml:"MinuteMetrics,omitempty"`
	Cors          struct{} `xml:"Cors"`
	StaticWebsite *struct {
		Enabled bool `xml:"Enabled"`
	} `xml:"StaticWebsite,omitempty"`
}

type logging struct {
	Version         string `xml:"Version"`
	Delete          bool   `xml:"Delete"`
	Read            bool   `xml:"Read"`
	Write           bool   `xml:"Write"`
	RetentionPolicy struct {
		Enabled bool `xml:"Enabled"`
	} `xml:"RetentionPolicy"`
}

type metrics struct {
	Version         string `xml:"Version"`
	Enabled         bool   `xml:"Enabled"`
	IncludeAPIs     *bool  `xml:"IncludeAPIs,omitempty"`
	RetentionPolicy struct {
		Enabled bool `xml:"Enabled"`
	} `xml:"RetentionPolicy"`
}

func defaultServiceProperties(svc Service) StorageServiceProperties {
	p := StorageServiceProperties{
		Logging:       &logging{Version: "1.0"},
		HourMetrics:   &metrics{Version: "1.0", Enabled: false},
		MinuteMetrics: &metrics{Version: "1.0", Enabled: false},
	}
	if svc == ServiceBlob {
		p.StaticWebsite = &struct {
			Enabled bool `xml:"Enabled"`
		}{Enabled: false}
	}
	return p
}

// EnumerationResults is the container listing document.
type containerList struct {
	XMLName    xml.Name        `xml:"EnumerationResults"`
	Endpoint   string          `xml:"ServiceEndpoint,attr"`
	Prefix     string          `xml:"Prefix,omitempty"`
	Containers []containerItem `xml:"Containers>Container"`
	NextMarker string          `xml:"NextMarker"`
}

type containerItem struct {
	Name       string            `xml:"Name"`
	Properties containerProps    `xml:"Properties"`
	Metadata   map[string]string `xml:"-"`
}

type containerProps struct {
	LastModified string `xml:"Last-Modified"`
	ETag         string `xml:"Etag"`
	LeaseStatus  string `xml:"LeaseStatus"`
	LeaseState   string `xml:"LeaseState"`
	LeaseDur     string `xml:"LeaseDuration,omitempty"`
	PublicAccess string `xml:"PublicAccess,omitempty"`
	HasImmutabil bool   `xml:"HasImmutabilityPolicy"`
	HasLegalHold bool   `xml:"HasLegalHold"`
}

func (h *Handler) listContainers(w http.ResponseWriter, a *Account, q map[string][]string) string {
	prefix := first(q, "prefix")
	// The lease is read from each container rather than asserted: this
	// listing said "unlocked"/"available" for a container that was
	// plainly leased, which is the same fault Get Container Properties
	// had with the same two constants.
	now := time.Now().UTC()
	out := containerList{Endpoint: "https://" + a.Name + ".blob/"}
	out.Prefix = prefix
	for _, c := range a.Containers() {
		if !strings.HasPrefix(c.Name, prefix) {
			continue
		}
		out.Containers = append(out.Containers, containerItem{
			Name: c.Name,
			Properties: containerProps{
				LastModified: httpTime(c.Modified), ETag: c.ETag,
				LeaseStatus: leaseStatus(c.Lease, now), LeaseState: leaseState(c.Lease, now),
				LeaseDur:     leaseDuration(c.Lease, now),
				PublicAccess: c.PublicAccess,
			},
		})
	}
	writeXML(w, 200, out)
	return ""
}

// --- container level -------------------------------------------------------

func (h *Handler) containerOp(w http.ResponseWriter, r *http.Request, a *Account, name, comp string) string {
	// A lease is only a lock if a write without it is refused, so the check
	// is here, in front of every container write, rather than inside each
	// of them -- the same argument that put the blob version in front of
	// blobOp's write comps. The three writes are the three Azure documents
	// as honouring a container lease: Delete Container, Set Container
	// Metadata and Set Container ACL.
	//
	// `comp=lease` is exempt because its own id handling is stricter: a
	// renew or release with the wrong id is a conflict rather than a
	// precondition failure, and a break needs no id at all. A CREATE is
	// exempt because a container that does not exist cannot be leased, and
	// one that does answers 409 before anything else. READS are exempt
	// because a lease blocks writers and says nothing about readers -- for
	// a container that includes List Blobs, which is what a client is most
	// likely to be doing while somebody holds the lock.
	if comp != "lease" && !(r.Method == http.MethodPut && comp == "") {
		isWrite := r.Method == http.MethodDelete ||
			(r.Method == http.MethodPut && (comp == "metadata" || comp == "acl"))
		if isWrite {
			if c := a.Container(name); c != nil && !checkLeaseForWrite(w, r, containerLeased{c: c}) {
				return "container: write without the lease"
			}
		}
	}

	switch {
	case comp == "lease":
		// Routed first because a lease is about the container rather
		// than its contents: the container must exist, but nothing in
		// it is written. PUT is the only method Azure defines for it.
		if r.Method != http.MethodPut {
			break
		}
		c := a.Container(name)
		if c == nil {
			WriteError(w, 404, "ContainerNotFound", "The specified container does not exist.")
			return ""
		}
		return h.leaseOp(w, r, a, containerLeased{c: c})

	case r.Method == http.MethodPut && comp == "":
		meta := metadataFrom(r.Header)
		access := r.Header.Get("x-ms-blob-public-access")
		if access != "" {
			if ref := h.publicAccessRefused(a); ref != nil {
				WriteError(w, ref.status(), ref.Code, ref.Msg)
				return "blob: public container refused"
			}
		}
		c, created := a.CreateContainer(name, meta, access)
		if !created {
			WriteError(w, 409, "ContainerAlreadyExists", "The specified container already exists.")
			return ""
		}
		h.changed(a.Name, name, "create")
		h.persist(a)
		w.Header().Set("ETag", c.ETag)
		w.Header().Set("Last-Modified", httpTime(c.Modified))
		setCommonHeaders(w)
		w.WriteHeader(201)
		return ""

	case r.Method == http.MethodDelete:
		if !a.DeleteContainer(name) {
			WriteError(w, 404, "ContainerNotFound", "The specified container does not exist.")
			return ""
		}
		h.changed(a.Name, name, "delete")
		h.persist(a)
		setCommonHeaders(w)
		w.WriteHeader(202)
		return ""

	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		c := a.Container(name)
		if c == nil {
			WriteError(w, 404, "ContainerNotFound", "The specified container does not exist.")
			return ""
		}
		switch comp {
		case "list":
			return h.listBlobs(w, r, a, c)
		case "acl":
			return getContainerACL(w, c)
		case "metadata", "":
			setMetadata(w, c.Metadata)
			if c.PublicAccess != "" {
				w.Header().Set("x-ms-blob-public-access", c.PublicAccess)
			}
			w.Header().Set("ETag", c.ETag)
			w.Header().Set("Last-Modified", httpTime(c.Modified))
			// DERIVED now. These two were hard-coded to unlocked and
			// available, which was true for as long as a container
			// could not be leased: a container reporting itself
			// unlocked while holding a lease would make a second host
			// instance try to take it.
			setLeaseHeaders(w, c.Lease, time.Now().UTC())
			w.Header().Set("x-ms-has-immutability-policy", "false")
			w.Header().Set("x-ms-has-legal-hold", "false")
			setCommonHeaders(w)
			w.WriteHeader(200)
			return ""
		}

	case r.Method == http.MethodPut && comp == "acl":
		c := a.Container(name)
		if c == nil {
			WriteError(w, 404, "ContainerNotFound", "The specified container does not exist.")
			return ""
		}
		note := h.setContainerACL(w, r, a, c)
		if note == "" {
			h.persist(a)
			// The level is also ARM's properties.publicAccess, so the ARM
			// side is told (mirrorDataPlaneContainer).
			h.changed(a.Name, c.Name, "access")
		}
		return note

	case r.Method == http.MethodPut && comp == "metadata":
		c := a.Container(name)
		if c == nil {
			WriteError(w, 404, "ContainerNotFound", "The specified container does not exist.")
			return ""
		}
		c.Metadata = metadataFrom(r.Header)
		c.ETag, c.Modified = newETag(), time.Now().UTC()
		// Without this the change lived only in memory, and a --persist
		// restart brought back whatever the previous saved write had left.
		h.persist(a)
		w.Header().Set("ETag", c.ETag)
		w.Header().Set("Last-Modified", httpTime(c.Modified))
		setCommonHeaders(w)
		w.WriteHeader(200)
		return ""
	}
	WriteError(w, 400, "InvalidUri", "Unsupported container operation.")
	return "blob: unsupported container op " + r.Method + " comp=" + comp
}

// --- blob listing ----------------------------------------------------------

type blobList struct {
	XMLName    xml.Name  `xml:"EnumerationResults"`
	Endpoint   string    `xml:"ServiceEndpoint,attr"`
	Container  string    `xml:"ContainerName,attr"`
	Prefix     string    `xml:"Prefix,omitempty"`
	Delimiter  string    `xml:"Delimiter,omitempty"`
	MaxResults int       `xml:"MaxResults,omitempty"`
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
	Snapshot   string    `xml:"Snapshot,omitempty"`
	Properties blobProps `xml:"Properties"`
}

type blobProps struct {
	LastModified string `xml:"Last-Modified"`
	ETag         string `xml:"Etag"`
	Length       int    `xml:"Content-Length"`
	ContentType  string `xml:"Content-Type"`
	ContentMD5   string `xml:"Content-MD5,omitempty"`
	BlobType     string `xml:"BlobType"`
	LeaseStatus  string `xml:"LeaseStatus"`
	LeaseState   string `xml:"LeaseState"`
	LeaseDur     string `xml:"LeaseDuration,omitempty"`
	AccessTier   string `xml:"AccessTier,omitempty"`
	ServerEncr   bool   `xml:"ServerEncrypted"`
	ResourceType string `xml:"ResourceType,omitempty"`
	Owner        string `xml:"Owner,omitempty"`
	Group        string `xml:"Group,omitempty"`
	Permissions  string `xml:"Permissions,omitempty"`
	ACL          string `xml:"Acl,omitempty"`
}

// listBlobs implements the prefix/delimiter walk. With a delimiter, names that
// share a prefix up to the next delimiter collapse into a single BlobPrefix --
// that is what makes `az storage blob list` look like it has directories.
func (h *Handler) listBlobs(w http.ResponseWriter, r *http.Request, a *Account, c *Container) string {
	q := r.URL.Query()
	prefix, delim := q.Get("prefix"), q.Get("delimiter")
	max, _ := strconv.Atoi(q.Get("maxresults"))
	withSnaps := includes(q["include"], "snapshots")
	withACL := includes(q["include"], "permissions")
	hns := c.hns.Load()
	if v := q.Get("showonly"); v != "" {
		// Ignored, "deleted" listed what is there as though it were gone.
		WriteError(w, 400, "UnsupportedQueryParameter", "Nimbus does not implement showonly="+v+".")
		return "blob: showonly"
	}
	if hns && delim != "" && delim != "/" {
		WriteError(w, 400, "InvalidQueryParameterValue",
			"On an account with a hierarchical namespace the only delimiter is /; got "+delim+".")
		return "blob: bad delimiter"
	}

	out := blobList{
		Endpoint:  "https://" + a.Name + ".blob/",
		Container: c.Name, Prefix: prefix, Delimiter: delim,
	}
	// Both of these were CONSTANTS until 2026-12-15, and both were lies a
	// client could read: a leased blob came back "unlocked"/"available"
	// here while Get Blob Properties on the same blob said
	// "locked"/"leased", and every blob claimed AccessTier "Hot" whether
	// or not anybody had set a tier. An omitted tier is the honest answer
	// for a blob nobody has tiered -- the field is `omitempty`.
	now := time.Now().UTC()
	seen := map[string]bool{}
	blobs := c.Blobs(prefix)
	if hns {
		sort.Slice(blobs, func(i, j int) bool { return slashFirst(blobs[i].Name) < slashFirst(blobs[j].Name) })
	}
	props := func(e *Blob) blobProps {
		p := blobProps{
			LastModified: httpTime(e.Modified), ETag: e.ETag,
			Length: len(e.Content), ContentType: contentTypeOf(e),
			ContentMD5: e.MD5(), BlobType: e.BlobType,
			LeaseStatus: leaseStatus(e.Lease, now), LeaseState: leaseState(e.Lease, now),
			LeaseDur:   leaseDuration(e.Lease, now),
			AccessTier: e.AccessTier, ServerEncr: true,
		}
		if e.posix != nil {
			p.ResourceType = resourceType(e)
			if withACL {
				p.Owner, p.Group, p.Permissions, p.ACL = e.posix.Owner, e.posix.Group, e.posix.permissions(), e.posix.ACL
			}
		}
		return p
	}
	for _, b := range blobs {
		if b.dir && delim != "" && !strings.Contains(strings.TrimPrefix(b.Name, prefix), delim) {
			// A directory at this level is a prefix whether or not anything
			// is in it.
			p, dirProps := b.Name+delim, props(b)
			seen[p] = true
			out.Blobs.BlobPrefix = append(out.Blobs.BlobPrefix, prefixItem{Name: p, Properties: &dirProps})
			continue
		}
		if delim != "" {
			rest := strings.TrimPrefix(b.Name, prefix)
			if i := strings.Index(rest, delim); i >= 0 {
				p := prefix + rest[:i+len(delim)]
				if !seen[p] {
					seen[p] = true
					out.Blobs.BlobPrefix = append(out.Blobs.BlobPrefix, prefixItem{Name: p})
				}
				continue
			}
		}
		// A blob's snapshots come before it, oldest to newest -- Microsoft:
		// "Snapshots are listed from oldest to newest". Where they sit
		// relative to the base is not stated; before it is Nimbus's choice.
		entries := []*Blob{b}
		if withSnaps {
			entries = append(c.Snapshots(b.Name), b)
		}
		full := false
		for _, e := range entries {
			out.Blobs.Blob = append(out.Blobs.Blob, blobItem{
				Name: e.Name, Snapshot: e.Snapshot,
				Properties: props(e),
			})
			if max > 0 && len(out.Blobs.Blob) >= max {
				full = true
				break
			}
		}
		if full {
			break
		}
	}
	writeXML(w, 200, out)
	return ""
}

func contentTypeOf(b *Blob) string {
	if b.ContentType != "" {
		return b.ContentType
	}
	return "application/octet-stream"
}

func first(q map[string][]string, k string) string {
	if v := q[k]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// metadataFrom collects x-ms-meta-* headers, lower-casing the name after the
// prefix.
//
// Clients compare metadata names literally -- the Python SDK strips
// "x-ms-meta-" off whatever it receives and uses the rest as a dictionary key,
// so "Owner" and "owner" are different entries to it. We cannot echo the case
// the client sent, because Go's server canonicalises inbound header names
// while parsing the request ("x-ms-meta-owner" is already "X-Ms-Meta-Owner" by
// the time a handler sees it) and the original is unrecoverable. Lower-case is
// what clients send and what they expect back, so that is what is stored.
func metadataFrom(h http.Header) map[string]string {
	out := map[string]string{}
	for name, vals := range h {
		if len(vals) == 0 {
			continue
		}
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-ms-meta-") && len(lower) > len("x-ms-meta-") {
			out[lower[len("x-ms-meta-"):]] = vals[0]
		}
	}
	return out
}

// setMetadata writes x-ms-meta-* headers with their names exactly as stored.
// Assigning into the map directly skips the canonicalisation Header.Set
// applies, which would turn "x-ms-meta-owner" into "X-Ms-Meta-Owner" and make
// the client read the name back as "Owner".
func setMetadata(w http.ResponseWriter, meta map[string]string) {
	for k, v := range meta {
		w.Header()["x-ms-meta-"+k] = []string{v}
	}
}

func httpTime(t time.Time) string { return t.UTC().Format(http.TimeFormat) }

func writeXML(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/xml")
	setCommonHeaders(w)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(v)
}
