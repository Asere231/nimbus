package storage

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// fileCall is one request to the File service, with what its address names.
type fileCall struct {
	h *Handler
	w http.ResponseWriter
	r *http.Request
	a *Account
	s *Share // the share, or the snapshot of it that the request names

	base *Share // the share itself, which holds the lock
	path string // "" for the share's root
	comp string
	dir  bool // restype=directory
	get  bool
}

// serveFile routes a File service request.
//
//	/                      the account: list shares, service properties
//	/{share}?restype=share the share itself
//	/{share}/{path}?restype=directory
//	/{share}/{path}        a file
func (h *Handler) serveFile(w http.ResponseWriter, r *http.Request, a *Account) string {
	q := r.URL.Query()
	restype, comp := strings.ToLower(q.Get("restype")), strings.ToLower(q.Get("comp"))
	name, rest := splitBlobPath(r.URL.Path)
	get := r.Method == http.MethodGet || r.Method == http.MethodHead

	if refuseSMB(w, r, restype == "directory") {
		return "file: refused " + queryNote(r)
	}
	switch {
	case name == "" && restype == "service" && comp == "userdelegationkey":
		return h.userDelegationKey(w, r, a, ServiceFile)
	case name == "" && restype == "service":
		return h.serviceProperties(w, r, a, ServiceFile, comp)
	case name == "" && comp == "list" && get:
		return h.listShares(w, r, a)
	case name == "":
		return fileUnsupported(w, r)
	}
	c := &fileCall{h: h, w: w, r: r, a: a, comp: comp, dir: restype == "directory", get: get,
		path: filePath(rest, r.Header.Get("x-ms-allow-trailing-dot"))}

	if restype == "share" && c.path == "" && comp == "undelete" && r.Method == http.MethodPut {
		status, code, msg := h.RestoreShare(a, name, r.Header.Get("x-ms-deleted-share-name"), r.Header.Get("x-ms-deleted-share-version"))
		if code != "" {
			WriteError(w, status, code, msg)
			return "file: restore share"
		}
		setCommonHeaders(w)
		w.WriteHeader(status)
		return ""
	}
	if restype == "share" && c.path == "" && r.Method == http.MethodPut && comp == "" {
		return c.createShare(name)
	}
	if c.base = a.Share(name); c.base == nil {
		WriteError(w, http.StatusNotFound, "ShareNotFound", "The specified share does not exist.")
		return "file: no share " + name
	}
	if c.dir || restype == "" {
		if !goodFilePath(w, c.path) {
			return "file: bad path"
		}
	}

	// The body and a copy's source are read before the lock is taken: one can
	// be slow and the other needs a lock of its own, perhaps this one.
	run, ok := c.prepare(restype)
	if !ok {
		return "file: refused"
	}
	if run == nil {
		return fileUnsupported(w, r)
	}

	c.base.mu.Lock()
	c.s = c.base
	if raw := q.Get("sharesnapshot"); raw != "" && !c.snapshot(raw, restype) {
		c.base.mu.Unlock()
		return "file: snapshot refused"
	}
	after := run()
	c.base.mu.Unlock()
	if after != nil {
		after()
	}
	return ""
}

func fileUnsupported(w http.ResponseWriter, r *http.Request) string {
	WriteError(w, 400, "UnsupportedQueryParameter", "Azure Files has no operation "+r.Method+" "+r.URL.Path+queryNote(r)+".")
	return "file: " + r.Method + queryNote(r)
}

// snapshot points the call at a share snapshot. A snapshot never changes, so
// what would change one is refused, except deleting it and leasing it.
func (c *fileCall) snapshot(raw, restype string) bool {
	if !c.get && !(restype == "share" && (c.comp == "lease" || (c.comp == "" && c.r.Method == http.MethodDelete))) {
		WriteError(c.w, 400, "InvalidQueryParameterValue",
			"sharesnapshot names a share snapshot, which is read-only, and this operation would change it.")
		return false
	}
	if restype == "share" && c.comp == "stats" {
		WriteError(c.w, 400, "InvalidQueryParameterValue", "Get Share Stats is not supported on a share snapshot.")
		return false
	}
	at, ok := parseSnapshotTime(raw)
	if !ok {
		WriteError(c.w, 400, "InvalidQueryParameterValue", "sharesnapshot "+strconv.Quote(raw)+" is not a time.")
		return false
	}
	if c.s = c.base.at(at); c.s == nil {
		WriteError(c.w, http.StatusNotFound, "ShareSnapshotNotFound", "The specified share snapshot wasn't found.")
		return false
	}
	return true
}

// prepare picks the operation. What comes back runs under the share's lock and
// returns what is left to do after it, such as saving and sending a file.
func (c *fileCall) prepare(restype string) (run func() func(), ok bool) {
	put, del := c.r.Method == http.MethodPut, c.r.Method == http.MethodDelete
	if put && c.comp == "rename" {
		u, err := url.Parse(c.r.Header.Get("x-ms-file-rename-source"))
		if ref := (*accessRefusal)(nil); err == nil {
			if ref = c.h.mayRenameFrom(c.r, c.a, u); ref != nil {
				WriteError(c.w, ref.status(), ref.Code, "Renaming "+strconv.Quote(u.Path)+": "+ref.Msg)
				return nil, false
			}
		}
	}
	switch {
	case restype == "share" && c.path == "":
		return c.prepareShare(put, del)

	case c.dir:
		switch {
		case put && c.comp == "":
			return c.createDirectory, true
		case put && c.comp == "metadata":
			return c.setNodeMetadata, true
		case put && c.comp == "properties":
			return c.setDirectoryProperties, true
		case put && c.comp == "rename":
			return c.rename, true
		case put && c.comp == "forceclosehandles":
			return c.closeHandles, true
		case del && c.comp == "":
			return c.deleteDirectory, true
		case c.get && c.comp == "list":
			return c.listEntries, true
		case c.get && c.comp == "listhandles":
			return c.listHandles, true
		case c.get && (c.comp == "" || c.comp == "metadata"):
			return c.nodeProperties, true
		}

	case restype == "" && c.path != "":
		switch {
		case put && c.comp == "" && c.r.Header.Get(copySourceHeader) != "":
			return c.prepareCopy()
		case put && c.comp == "" && strings.EqualFold(c.r.Header.Get("x-ms-type"), "file"):
			return c.prepareCreate()
		case put && c.comp == "":
			WriteError(c.w, 400, "MissingRequiredHeader", "Create File needs x-ms-type: file.")
			return nil, false
		case put && c.comp == "range":
			return c.prepareRange()
		case put && c.comp == "metadata":
			return c.setNodeMetadata, true
		case put && c.comp == "properties":
			return c.setFileProperties, true
		case put && c.comp == "rename":
			return c.rename, true
		case put && c.comp == "lease":
			return c.leaseFile, true
		case put && c.comp == "copy":
			return c.abortCopy, true
		case put && c.comp == "forceclosehandles":
			return c.closeHandles, true
		case del && c.comp == "":
			return c.deleteFile, true
		case c.get && c.comp == "rangelist":
			return c.listRanges, true
		case c.get && c.comp == "listhandles":
			return c.listHandles, true
		case c.get && (c.comp == "" || c.comp == "metadata"):
			return c.readFile, true
		}
	}
	return nil, true
}

func (c *fileCall) prepareShare(put, del bool) (func() func(), bool) {
	switch {
	case c.comp == "filepermission" && (put || c.get):
		WriteError(c.w, 400, "UnsupportedQueryParameter", "Create Permission and Get Permission are not implemented: "+
			"they keep security descriptors for SMB clients, and Nimbus has no SMB server.")
		return nil, false
	case put && c.comp == "acl":
		pols, why := readPolicies(c.w, c.r, "share")
		if why != "" {
			return nil, false
		}
		return c.changeShare(func() { c.s.policies = pols }), true
	case put && c.comp == "metadata":
		return c.changeShare(func() { c.s.Metadata = metadataFrom(c.r.Header) }), true
	case put && c.comp == "properties":
		set, ok := c.shareSettings()
		return c.changeShare(func() { c.s.apply(set) }), ok
	case put && c.comp == "snapshot":
		return c.snapshotShare, true
	case put && c.comp == "lease":
		return c.leaseShare, true
	case del && c.comp == "":
		return c.deleteShare, true
	case c.get && c.comp == "stats":
		return c.shareStats, true
	case c.get && c.comp == "acl":
		return c.shareACL, true
	case c.get && (c.comp == "" || c.comp == "metadata"):
		return c.shareProperties, true
	}
	return nil, true
}

// saved is what a change does after the lock is let go.
func (c *fileCall) saved() func() { return func() { c.h.store.SaveShares(c.a) } }

func (c *fileCall) wrote(status int, etag string, modified time.Time) {
	c.w.Header().Set("ETag", etag)
	c.w.Header().Set("Last-Modified", httpTime(modified))
	setCommonHeaders(c.w)
	c.w.WriteHeader(status)
}

func (c *fileCall) leaseID() string { return c.r.Header.Get("x-ms-lease-id") }

// ---- shares ----

// shareSettings reads a share's quota and tier from the request.
func (c *fileCall) shareSettings() (set ShareSettings, ok bool) {
	if raw := c.r.Header.Get("x-ms-share-quota"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 || n > MaxShareQuota {
			WriteError(c.w, 400, "InvalidHeaderValue", "x-ms-share-quota must be 1 to "+
				strconv.Itoa(MaxShareQuota)+" GiB; got "+strconv.Quote(raw)+".")
			return set, false
		}
		set.Quota = n
	}
	if raw := c.r.Header.Get("x-ms-access-tier"); raw != "" {
		tier, ok := ShareTier(raw, c.h.settings(c.a).Premium)
		if !ok {
			WriteError(c.w, 400, "InvalidHeaderValue", "x-ms-access-tier "+strconv.Quote(raw)+
				" is not a tier this share can have: TransactionOptimized, Hot or Cool, and only Premium on a premium account.")
			return set, false
		}
		set.Tier = tier
	}
	return set, true
}

// ShareTier gives a tier its own spelling. A premium account has one tier.
func ShareTier(raw string, premium bool) (string, bool) {
	tiers := []string{"TransactionOptimized", "Hot", "Cool"}
	if premium {
		tiers = []string{"Premium"}
	}
	for _, t := range tiers {
		if strings.EqualFold(t, raw) {
			return t, true
		}
	}
	return "", false
}

func (h *Handler) defaultShareTier(a *Account) string {
	if h.settings(a).Premium {
		return "Premium"
	}
	return "TransactionOptimized"
}

func (c *fileCall) createShare(name string) string {
	if !GoodShareName(name) {
		WriteError(c.w, 400, "InvalidResourceName", "The share name "+strconv.Quote(name)+" is not valid: 3 to 63 "+
			"lower-case letters, digits and single hyphens, starting and ending with a letter or digit.")
		return "file: share name"
	}
	set, ok := c.shareSettings()
	if !ok {
		return "file: share settings"
	}
	set.Metadata = metadataFrom(c.r.Header)
	s := newShare(name)
	s.apply(set)
	if !c.a.addShare(s) {
		WriteError(c.w, http.StatusConflict, "ShareAlreadyExists", "The specified share already exists.")
		return ""
	}
	etag, modified := s.ETag, s.Modified
	c.h.store.SaveShares(c.a)
	c.h.shareChanged(c.a, name, "create")
	c.wrote(201, etag, modified)
	return ""
}

// changeShare is every operation that sets something about the share.
func (c *fileCall) changeShare(set func()) func() func() {
	return func() func() {
		if !checkLease(c.w, c.leaseID(), c.s.held(), true) {
			return nil
		}
		set()
		c.s.touch()
		etag, modified := c.s.ETag, c.s.Modified
		return func() {
			c.h.store.SaveShares(c.a)
			c.h.shareChanged(c.a, c.base.Name, "update")
			c.wrote(200, etag, modified)
		}
	}
}

func (h *Handler) shareChanged(a *Account, share, action string) {
	if h.OnShareChange != nil {
		h.OnShareChange(a.Name, share, action)
	}
}

func (c *fileCall) shareProperties() func() {
	if !checkLease(c.w, c.leaseID(), c.s.held(), false) {
		return nil
	}
	h := c.w.Header()
	if c.comp == "" {
		h.Set("x-ms-share-quota", strconv.FormatInt(c.s.Quota, 10))
		h.Set("x-ms-access-tier", c.s.Tier)
		if c.s.Tier == "" {
			h.Set("x-ms-access-tier", c.h.defaultShareTier(c.a))
		}
		if !c.s.TierSet.IsZero() {
			h.Set("x-ms-access-tier-change-time", httpTime(c.s.TierSet))
		}
		h.Set("x-ms-enabled-protocols", "SMB")
		setLeaseHeaders(c.w, c.s.Lease, time.Now().UTC())
	}
	setMetadata(c.w, c.s.Metadata)
	c.wrote(200, c.s.ETag, c.s.Modified)
	return nil
}

func (c *fileCall) shareStats() func() {
	if !checkLease(c.w, c.leaseID(), c.s.held(), false) {
		return nil
	}
	c.w.Header().Set("ETag", c.s.ETag)
	c.w.Header().Set("Last-Modified", httpTime(c.s.Modified))
	writeXML(c.w, 200, struct {
		XMLName xml.Name `xml:"ShareStats"`
		Bytes   int64    `xml:"ShareUsageBytes"`
	}{Bytes: c.s.root.usage()})
	return nil
}

func (c *fileCall) shareACL() func() {
	if !checkLease(c.w, c.leaseID(), c.s.held(), false) {
		return nil
	}
	c.w.Header().Set("ETag", c.s.ETag)
	c.w.Header().Set("Last-Modified", httpTime(c.s.Modified))
	writeXML(c.w, 200, policiesXML(c.s.policies))
	return nil
}

func (c *fileCall) snapshotShare() func() {
	if len(c.s.snaps) >= maxShareSnapshots {
		WriteError(c.w, http.StatusConflict, "ShareSnapshotCountExceeded",
			"The total number of snapshots for the share is over the limit, which is "+strconv.Itoa(maxShareSnapshots)+".")
		return nil
	}
	sn := c.s.snapshot(metadataFrom(c.r.Header), c.h.clock())
	return func() {
		c.h.store.SaveShares(c.a)
		c.w.Header().Set("x-ms-snapshot", sn.Snapshot)
		c.wrote(201, sn.ETag, sn.Modified)
	}
}

func (c *fileCall) leaseShare() func() {
	if !leaseAction(c.w, c.r, c.s.held()) {
		return nil
	}
	return c.saved()
}

func (c *fileCall) deleteShare() func() {
	mode := strings.ToLower(c.r.Header.Get("x-ms-delete-snapshots"))
	if c.s != c.base {
		if mode != "" {
			WriteError(c.w, 400, "InvalidQueryParameterValue",
				"x-ms-delete-snapshots belongs to deleting the share, and this request deletes one snapshot.")
			return nil
		}
		if !checkLease(c.w, c.leaseID(), c.s.held(), true) {
			return nil
		}
		c.base.drop(c.s)
		return c.deleted("")
	}
	if !checkLease(c.w, c.leaseID(), c.s.held(), true) {
		return nil
	}
	switch mode {
	case "", "include", "include-leased":
	default:
		WriteError(c.w, 400, "InvalidHeaderValue", "x-ms-delete-snapshots must be include or include-leased; got "+mode+".")
		return nil
	}
	if len(c.s.snaps) > 0 && mode == "" {
		WriteError(c.w, http.StatusConflict, "ShareHasSnapshots",
			"The share has snapshots and the operation requires no snapshots.")
		return nil
	}
	for _, sn := range c.s.snaps {
		if mode == "include" && sn.Lease.held(time.Now().UTC()) {
			WriteError(c.w, http.StatusConflict, "DeleteShareWhenSnapshotLeased",
				"Unable to delete share because one or more share snapshots have active leases.")
			return nil
		}
	}
	c.h.RemoveShare(c.a, c.base.Name)
	return c.deleted(c.base.Name)
}

// deleted answers a delete. share is named when the share itself went.
func (c *fileCall) deleted(share string) func() {
	return func() {
		c.h.store.SaveShares(c.a)
		if share != "" {
			c.h.shareChanged(c.a, share, "delete")
		}
		setCommonHeaders(c.w)
		c.w.WriteHeader(202)
	}
}

type sharePropsXML struct {
	Modified   string `xml:"Last-Modified"`
	ETag       string `xml:"Etag"`
	Quota      int64  `xml:"Quota"`
	Tier       string `xml:"AccessTier"`
	TierChange string `xml:"AccessTierChangeTime,omitempty"`
	Protocols  string `xml:"EnabledProtocols"`
	Status     string `xml:"LeaseStatus"`
	State      string `xml:"LeaseState"`
	Duration   string `xml:"LeaseDuration,omitempty"`
	DeletedAt  string `xml:"DeletedTime,omitempty"`
	DaysLeft   int    `xml:"RemainingRetentionDays,omitempty"`
}

type shareXML struct {
	Name     string        `xml:"Name"`
	Snapshot string        `xml:"Snapshot,omitempty"`
	Version  string        `xml:"Version,omitempty"`
	Deleted  string        `xml:"Deleted,omitempty"`
	Props    sharePropsXML `xml:"Properties"`
	Metadata *metadataXML  `xml:"Metadata,omitempty"`
}

func (h *Handler) listShares(w http.ResponseWriter, r *http.Request, a *Account) string {
	q := r.URL.Query()
	max, ok := listMax(w, q.Get("maxresults"))
	if !ok {
		return "file: maxresults"
	}
	include := strings.Split(strings.ToLower(q.Get("include")), ",")
	doc := struct {
		XMLName  xml.Name   `xml:"EnumerationResults"`
		Endpoint string     `xml:"ServiceEndpoint,attr"`
		Prefix   string     `xml:"Prefix,omitempty"`
		Marker   string     `xml:"Marker,omitempty"`
		Max      string     `xml:"MaxResults,omitempty"`
		Shares   []shareXML `xml:"Shares>Share"`
		Next     string     `xml:"NextMarker"`
	}{Endpoint: endpointOf(r), Prefix: q.Get("prefix"), Marker: q.Get("marker"), Max: q.Get("maxresults")}

	now, after := time.Now().UTC(), decodeToken(doc.Marker)
	if after == "" && doc.Marker != "" {
		WriteError(w, 400, "OutOfRangeInput", "The marker is not one a listing answered with.")
		return "file: marker"
	}
	shares := a.Shares()
	if includes(include, "deleted") {
		h.expireRemoved(a)
		shares = a.withRemovedShares(shares)
	}
	for _, s := range shares {
		if !strings.HasPrefix(s.Name, doc.Prefix) {
			continue
		}
		s.mu.Lock()
		all := []*Share{s}
		if includes(include, "snapshots") { // oldest first, then the share
			all = append(append([]*Share{}, s.snaps...), s)
		}
		for _, one := range all {
			// "~" sorts after every snapshot time, as the share does.
			at := one.Name + "\x00" + one.Snapshot
			gone := s.removed.Load()
			if gone != nil { // before a share that is there, oldest first
				at = one.Name + "\x00!" + gone.Version + one.Snapshot
			}
			if one.Snapshot == "" {
				at += "~"
			}
			if at < after || doc.Next != "" {
				continue
			}
			if len(doc.Shares) == max {
				doc.Next = encodeToken(at)
				continue
			}
			x := shareXML{Name: one.Name, Snapshot: one.Snapshot, Props: sharePropsXML{
				Modified: httpTime(one.Modified), ETag: one.ETag, Quota: one.Quota, Tier: one.Tier, Protocols: "SMB",
				Status: leaseStatus(one.Lease, now), State: leaseState(one.Lease, now), Duration: leaseDuration(one.Lease, now),
			}}
			if gone != nil {
				x.Version, x.Deleted = gone.Version, "true"
				x.Props.DeletedAt, x.Props.DaysLeft = httpTime(gone.At), gone.daysLeft(h.clock())
			}
			if x.Props.Tier == "" {
				x.Props.Tier = h.defaultShareTier(a)
			}
			if !one.TierSet.IsZero() {
				x.Props.TierChange = httpTime(one.TierSet)
			}
			if includes(include, "metadata") {
				x.Metadata = &metadataXML{one.Metadata}
			}
			doc.Shares = append(doc.Shares, x)
		}
		s.mu.Unlock()
	}
	writeXML(w, 200, doc)
	return ""
}

// metadataXML writes metadata as elements named after each entry.
type metadataXML struct{ m map[string]string }

func (m metadataXML) MarshalXML(e *xml.Encoder, start xml.StartElement) error {
	if err := e.EncodeToken(start); err != nil {
		return err
	}
	for k, v := range m.m {
		if err := e.EncodeElement(v, xml.StartElement{Name: xml.Name{Local: k}}); err != nil {
			return err
		}
	}
	return e.EncodeToken(start.End())
}

func listMax(w http.ResponseWriter, raw string) (int, bool) {
	if raw == "" {
		return 5000, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		WriteError(w, 400, "OutOfRangeQueryParameterValue", "maxresults must be greater than zero; got "+strconv.Quote(raw)+".")
		return 0, false
	}
	if n > 5000 {
		n = 5000
	}
	return n, true
}

func endpointOf(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/"
}

// readBody reads a request's body up to a limit, and refuses a longer one.
func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		WriteError(w, 400, "InvalidInput", "The request body could not be read: "+err.Error())
		return nil, false
	}
	if int64(len(b)) > limit {
		WriteError(w, http.StatusRequestEntityTooLarge, "RequestBodyTooLarge",
			"The request body is larger than "+strconv.FormatInt(limit, 10)+" bytes, the most this operation takes.")
		return nil, false
	}
	return b, true
}
