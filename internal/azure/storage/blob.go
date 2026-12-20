package storage

import (
	"encoding/xml"
	"io"
	"net/http"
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
		return "blob: needs versioning, which Nimbus does not implement"
	}
	h.ready(a, container)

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
		doc := h.servicePropsDoc(a, svc)
		w.Header().Set("Content-Type", "application/xml")
		setCommonHeaders(w)
		w.WriteHeader(200)
		_, _ = w.Write(doc.xml())
		return ""
	case http.MethodPut:
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			WriteError(w, 400, "InvalidXmlDocument", "The XML document could not be read.")
			return ""
		}
		sent, err := parseProps(raw)
		if err != nil {
			WriteError(w, 400, "InvalidXmlDocument", "The service properties document is not valid XML: "+err.Error())
			return "storage: bad service properties"
		}
		if svc == ServiceBlob && !h.takeRetention(w, a, sent) {
			return "blob: refused service properties"
		}
		doc := h.servicePropsDoc(a, svc)
		doc.merge(sent)
		if a.ServiceProps == nil {
			a.ServiceProps = map[Service][]byte{}
		}
		a.ServiceProps[svc] = doc.xml()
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

	case r.Method == http.MethodPut && comp == "undelete":
		return h.restoreContainer(w, r, a, name)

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
		if !h.RemoveContainer(a, name) {
			WriteError(w, 404, "ContainerNotFound", "The specified container does not exist.")
			return ""
		}
		h.changed(a.Name, name, "delete")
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

func contentTypeOf(b *Blob) string {
	if b.ContentType != "" {
		return b.ContentType
	}
	return "application/octet-stream"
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
