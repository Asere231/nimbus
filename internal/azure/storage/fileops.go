package storage

import (
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Directories and files: what is made, read, written and removed at a path.

func (c *fileCall) notFound() func() {
	WriteError(c.w, http.StatusNotFound, "ResourceNotFound", "The specified resource does not exist.")
	return nil
}

func (c *fileCall) wrongType(is string) func() {
	WriteError(c.w, http.StatusConflict, "ResourceTypeMismatch", "The specified resource type does not match: "+
		strconv.Quote(c.path)+" is a "+is+".")
	return nil
}

// target finds what the path names and checks it is the kind the request is
// about. A read of the wrong kind finds nothing, so that asking whether a file
// is there has an answer; a change says which kind it is.
func (c *fileCall) target() (parent, n *node, ok bool) {
	parent, n = c.s.find(c.path)
	if n == nil || (c.get && n.dir() != c.dir) {
		c.notFound()
		return nil, nil, false
	}
	if n.dir() != c.dir {
		c.wrongType(map[bool]string{true: "directory", false: "file"}[n.dir()])
		return nil, nil, false
	}
	return parent, n, true
}

// file is target for a change of a file, with its lease checked.
func (c *fileCall) file() (parent, n *node, ok bool) {
	parent, n, ok = c.target()
	if ok {
		ok = checkLease(c.w, c.leaseID(), n.held(), !c.get)
	}
	return parent, n, ok
}

// answered is the reply to a change, sent once it is saved.
func (c *fileCall) answered(status int, parent, n *node) func() {
	setNodeHeaders(c.w, parent, n)
	c.w.Header().Set("x-ms-request-server-encrypted", "true")
	return func() {
		c.h.store.SaveShares(c.a)
		setCommonHeaders(c.w)
		c.w.WriteHeader(status)
	}
}

// room refuses a change that takes the share past its quota.
func (c *fileCall) room(grow int64) bool {
	if c.s.fits(grow) {
		return true
	}
	WriteError(c.w, http.StatusForbidden, "ShareSizeLimitReached",
		"The specified share is full: its quota is "+strconv.FormatInt(c.s.Quota, 10)+" GiB.")
	return false
}

// ---- directories ----

func (c *fileCall) createDirectory() func() {
	times, ok := requestTimes(c.w, c.r)
	if !ok {
		return nil
	}
	parent, n := c.s.find(c.path)
	if n != nil { // the root too, which is always there
		WriteError(c.w, http.StatusConflict, "ResourceAlreadyExists", "The specified resource already exists.")
		return nil
	}
	if parent == nil {
		return c.noParent()
	}
	n = c.s.add(parent, leafOf(c.path), true)
	n.Metadata = metadataFrom(c.r.Header)
	n.setTimes(times)
	return c.answered(201, parent, n)
}

func (c *fileCall) noParent() func() {
	WriteError(c.w, http.StatusNotFound, "ParentNotFound", "The specified parent path does not exist.")
	return nil
}

func (c *fileCall) deleteDirectory() func() {
	parent, n, ok := c.target()
	if !ok {
		return nil
	}
	if parent == nil {
		WriteError(c.w, http.StatusConflict, "CannotDeleteFileOrDirectory", "The root of a share cannot be deleted. Delete the share.")
		return nil
	}
	if len(n.children) > 0 {
		WriteError(c.w, http.StatusConflict, "DirectoryNotEmpty", "The specified directory is not empty.")
		return nil
	}
	delete(parent.children, strings.ToLower(n.Name))
	return c.deleted("")
}

func (c *fileCall) setDirectoryProperties() func() {
	times, ok := requestTimes(c.w, c.r)
	if !ok {
		return nil
	}
	parent, n, ok := c.target()
	if !ok {
		return nil
	}
	n.touch()
	n.setTimes(times)
	return c.answered(200, parent, n)
}

// setNodeMetadata replaces the metadata of a directory or a file.
func (c *fileCall) setNodeMetadata() func() {
	parent, n, ok := c.target()
	if !ok || (!c.dir && !checkLease(c.w, c.leaseID(), n.held(), true)) {
		return nil
	}
	n.Metadata = metadataFrom(c.r.Header)
	n.touch()
	return c.answered(200, parent, n)
}

func (c *fileCall) nodeProperties() func() {
	parent, n, ok := c.target()
	if !ok {
		return nil
	}
	setNodeHeaders(c.w, parent, n)
	setMetadata(c.w, n.Metadata)
	c.w.Header().Set("x-ms-server-encrypted", "true")
	setCommonHeaders(c.w)
	c.w.WriteHeader(200)
	return nil
}

// ---- listing ----

type entryPropsXML struct {
	Length     *int64 `xml:"Content-Length,omitempty"`
	Created    string `xml:"CreationTime,omitempty"`
	LastAccess string `xml:"LastAccessTime,omitempty"`
	LastWrite  string `xml:"LastWriteTime,omitempty"`
	Changed    string `xml:"ChangeTime,omitempty"`
	Modified   string `xml:"Last-Modified,omitempty"`
	ETag       string `xml:"Etag,omitempty"`
}

type entryXML struct {
	XMLName    xml.Name
	ID         string        `xml:"FileId"`
	Name       encodedName   `xml:"Name"`
	Props      entryPropsXML `xml:"Properties"`
	Attributes string        `xml:"Attributes,omitempty"`
}

// encodedName is a name XML cannot carry as it is: percent-encoded, and marked.
type encodedName struct {
	Encoded string `xml:"Encoded,attr,omitempty"`
	Text    string `xml:",chardata"`
}

func xmlName(s string) encodedName {
	if strings.ContainsAny(s, "\uFFFE\uFFFF") {
		return encodedName{"true", url.PathEscape(s)}
	}
	return encodedName{Text: s}
}

func (c *fileCall) listEntries() func() {
	q := c.r.URL.Query()
	max, ok := listMax(c.w, q.Get("maxresults"))
	if !ok {
		return nil
	}
	_, n, ok := c.target()
	if !ok {
		return nil
	}
	include := strings.Split(strings.ToLower(q.Get("include")), ",")
	doc := struct {
		XMLName  xml.Name `xml:"EnumerationResults"`
		Endpoint string   `xml:"ServiceEndpoint,attr"`
		Share    string   `xml:"ShareName,attr"`
		Snapshot string   `xml:"ShareSnapshot,attr,omitempty"`
		Dir      string   `xml:"DirectoryPath,attr"`
		Marker   string   `xml:"Marker,omitempty"`
		Prefix   string   `xml:"Prefix,omitempty"`
		Max      string   `xml:"MaxResults,omitempty"`
		ID       string   `xml:"DirectoryId"`
		Entries  struct {
			All []entryXML
		} `xml:"Entries"`
		Next string `xml:"NextMarker"`
	}{Endpoint: endpointOf(c.r), Share: c.s.Name, Snapshot: c.s.Snapshot, Dir: c.path, Marker: q.Get("marker"),
		Prefix: q.Get("prefix"), Max: q.Get("maxresults"), ID: n.fileID()}
	from := decodeToken(doc.Marker)
	if from == "" && doc.Marker != "" {
		WriteError(c.w, 400, "InvalidContinuationToken", "The specified continuation token is invalid.")
		return nil
	}
	for _, e := range n.list() {
		k := strings.ToLower(e.Name)
		if !strings.HasPrefix(k, strings.ToLower(doc.Prefix)) || k < from {
			continue
		}
		if len(doc.Entries.All) == max {
			doc.Next = encodeToken(k)
			break
		}
		x := entryXML{XMLName: xml.Name{Local: "File"}, ID: e.fileID(), Name: xmlName(e.Name)}
		if e.dir() {
			x.XMLName.Local = "Directory"
		} else {
			size := e.Size
			x.Props.Length = &size
		}
		if includes(include, "timestamps") {
			x.Props.Created, x.Props.LastWrite, x.Props.Changed = fileTime(e.Created), fileTime(e.LastWrite), fileTime(e.Changed)
			// Nothing here reads a file but REST, which does not move it.
			x.Props.LastAccess, x.Props.Modified = fileTime(e.Created), httpTime(e.Modified)
		}
		if includes(include, "etag") {
			x.Props.ETag = e.ETag
		}
		if includes(include, "attributes") {
			x.Attributes = attributesOf(e)
		}
		doc.Entries.All = append(doc.Entries.All, x)
	}
	writeXML(c.w, 200, doc)
	return nil
}

// ---- handles ----

// listHandles answers with no handles, because there are none: only an SMB
// client opens a file and keeps it open. The list is called Entries, as the
// clients read it (azure-storage-file-share 12.27.1 crashes without one);
// Microsoft's page calls it HandleList.
func (c *fileCall) listHandles() func() {
	if _, ok := listMax(c.w, c.r.URL.Query().Get("maxresults")); !ok || !c.recursiveOK() {
		return nil
	}
	if _, _, ok := c.target(); !ok {
		return nil
	}
	writeXML(c.w, 200, struct {
		XMLName xml.Name `xml:"EnumerationResults"`
		List    string   `xml:"Entries"`
		Next    string   `xml:"NextMarker"`
	}{})
	return nil
}

func (c *fileCall) closeHandles() func() {
	if c.r.Header.Get("x-ms-handle-id") == "" {
		WriteError(c.w, 400, "MissingRequiredHeader", "Force Close Handles needs x-ms-handle-id.")
		return nil
	}
	if !c.recursiveOK() {
		return nil
	}
	if _, _, ok := c.target(); !ok {
		return nil
	}
	c.w.Header().Set("x-ms-number-of-handles-closed", "0")
	c.w.Header().Set("x-ms-number-of-handles-failed", "0")
	setCommonHeaders(c.w)
	c.w.WriteHeader(200)
	return nil
}

func (c *fileCall) recursiveOK() bool {
	if c.r.Header.Get("x-ms-recursive") != "" && !c.dir {
		WriteError(c.w, 400, "InvalidHeaderValue", "x-ms-recursive is valid only for directories.")
		return false
	}
	return true
}

// ---- files ----

const (
	putRangeMax = 4 * mib
	// createBodyFrom is the version from which Create File takes the content
	// along, up to one range of it.
	createBodyFrom = "2026-02-06"
)

func fileLength(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.Header.Get("x-ms-content-length")
	if raw == "" {
		WriteError(w, 400, "MissingRequiredHeader", "x-ms-content-length is required: it is the size of the file.")
		return 0, false
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 || n > maxFileSize {
		WriteError(w, 400, "InvalidHeaderValue", "x-ms-content-length must be 0 to 4 TiB; got "+strconv.Quote(raw)+".")
		return 0, false
	}
	return n, true
}

func (c *fileCall) prepareCreate() (func() func(), bool) {
	size, ok := fileLength(c.w, c.r)
	if !ok {
		return nil, false
	}
	times, ok := requestTimes(c.w, c.r)
	if !ok {
		return nil, false
	}
	body, ok := readBody(c.w, c.r, putRangeMax)
	if !ok || !checkBodyMD5(c.w, c.r, body) {
		return nil, false
	}
	if len(body) > 0 && c.r.Header.Get("x-ms-version") < createBodyFrom {
		WriteError(c.w, 400, "InvalidHeaderValue", "Create File takes no content before version "+createBodyFrom+
			": Content-Length must be 0. Write the content with Put Range.")
		return nil, false
	}
	if int64(len(body)) > size {
		WriteError(c.w, 400, "InvalidHeaderValue", "The content is larger than x-ms-content-length.")
		return nil, false
	}
	return func() func() {
		parent, old := c.s.find(c.path)
		if !c.replaceable(parent, old, size) {
			return nil
		}
		n := c.s.add(parent, leafOf(c.path), false)
		c.keepLease(old, n)
		n.Size, n.Metadata = size, metadataFrom(c.r.Header)
		n.setHTTPHeaders(c.r.Header, true)
		n.setTimes(times)
		n.put(0, body)
		if len(body) > 0 {
			sum := md5.Sum(body)
			c.w.Header().Set("Content-MD5", base64.StdEncoding.EncodeToString(sum[:]))
		}
		return c.answered(201, parent, n)
	}, true
}

// replaceable checks that a file of this size may be put at the path: its
// directory is there, what it would replace is a file whose lease allows it,
// and the share has room.
func (c *fileCall) replaceable(parent, old *node, size int64) bool {
	switch {
	case parent == nil:
		c.noParent()
		return false
	case old != nil && old.dir():
		c.wrongType("directory")
		return false
	}
	grow := size
	if old != nil {
		grow -= old.Size
		if !checkLease(c.w, c.leaseID(), old.held(), true) {
			return false
		}
	} else if c.leaseID() != "" && !checkLease(c.w, c.leaseID(), (&node{}).held(), true) {
		return false
	}
	return c.room(grow)
}

// keepLease carries a lease over to what replaced the leased file, so its
// holder does not let go of the lock by using it.
func (c *fileCall) keepLease(old, n *node) {
	if old != nil {
		n.Lease = old.Lease
	}
}

// setHTTPHeaders sets the properties a browser would read. plain also takes
// the unprefixed spellings, which Create File documents and Set File
// Properties does not.
func (n *node) setHTTPHeaders(h http.Header, plain bool) {
	get := func(name string) string {
		if v := h.Get("x-ms-" + name); v != "" || !plain {
			return v
		}
		return h.Get(name)
	}
	n.ContentType, n.Encoding, n.Language = get("content-type"), get("content-encoding"), get("content-language")
	n.Cache, n.Disposition, n.ContentMD5 = get("cache-control"), h.Get("x-ms-content-disposition"), h.Get("x-ms-content-md5")
}

// checkBodyMD5 compares a body with the Content-MD5 sent for it.
func checkBodyMD5(w http.ResponseWriter, r *http.Request, body []byte) bool {
	want := r.Header.Get("Content-MD5")
	if want == "" {
		return true
	}
	sum := md5.Sum(body)
	if got := base64.StdEncoding.EncodeToString(sum[:]); got != want {
		WriteError(w, 400, "Md5Mismatch", "The MD5 value specified in the request did not match with the MD5 value calculated by the server.")
		return false
	}
	return true
}

func (c *fileCall) setFileProperties() func() {
	times, ok := requestTimes(c.w, c.r)
	if !ok {
		return nil
	}
	size := int64(-1)
	if c.r.Header.Get("x-ms-content-length") != "" {
		if size, ok = fileLength(c.w, c.r); !ok {
			return nil
		}
	}
	parent, n, ok := c.file()
	if !ok {
		return nil
	}
	if size >= 0 && !c.room(size-n.Size) {
		return nil
	}
	// Setting one of these sets them all: those left out are cleared. A
	// request that only resizes the file leaves them.
	for _, h := range []string{"content-type", "cache-control", "content-encoding", "content-language", "content-md5", "content-disposition"} {
		if c.r.Header.Get("x-ms-"+h) != "" {
			n.setHTTPHeaders(c.r.Header, false)
			break
		}
	}
	if size >= 0 && size != n.Size {
		n.resize(size)
	}
	n.touch()
	n.setTimes(times)
	return c.answered(200, parent, n)
}

func (c *fileCall) deleteFile() func() {
	parent, n, ok := c.file()
	if !ok {
		return nil
	}
	delete(parent.children, strings.ToLower(n.Name))
	return c.deleted("")
}

func (c *fileCall) leaseFile() func() {
	_, n, ok := c.target()
	if !ok || !leaseAction(c.w, c.r, n.held()) {
		return nil
	}
	return c.saved()
}

// readFile is Get File, Get File Properties and Get File Metadata.
func (c *fileCall) readFile() func() {
	parent, n, ok := c.file()
	if !ok {
		return nil
	}
	h := c.w.Header()
	if c.comp == "metadata" {
		setMetadata(c.w, n.Metadata)
		c.wrote(200, n.ETag, n.Modified)
		return nil
	}
	start, end, status := int64(0), n.Size, 200
	raw := c.r.Header.Get("x-ms-range")
	if raw == "" {
		raw = c.r.Header.Get("Range")
	}
	if raw != "" && c.r.Method == http.MethodGet {
		first, last, ok := parseRange(raw, n.Size)
		if !ok {
			h.Set("Content-Range", "bytes */"+strconv.FormatInt(n.Size, 10))
			WriteError(c.w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange",
				"The range specified is invalid for the current size of the resource.")
			return nil
		}
		start, end, status = first, last+1, 206
		h.Set("Content-Range", "bytes "+strconv.FormatInt(first, 10)+"-"+strconv.FormatInt(last, 10)+"/"+strconv.FormatInt(n.Size, 10))
	}
	if strings.EqualFold(c.r.Header.Get("x-ms-range-get-content-md5"), "true") {
		if status != 206 || end-start > putRangeMax {
			WriteError(c.w, 400, "OutOfRangeInput", "x-ms-range-get-content-md5 needs a range of 4 MiB or less.")
			return nil
		}
		var part bytes.Buffer
		_ = n.data.read(&part, start, end)
		sum := md5.Sum(part.Bytes())
		h.Set("Content-MD5", base64.StdEncoding.EncodeToString(sum[:]))
	}
	setNodeHeaders(c.w, parent, n)
	h.Set("x-ms-type", "File")
	h.Set("x-ms-server-encrypted", "true")
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Length", strconv.FormatInt(end-start, 10))
	h.Set("Content-Type", "application/octet-stream")
	for name, v := range map[string]string{"Content-Type": n.ContentType, "Content-Encoding": n.Encoding,
		"Content-Language": n.Language, "Cache-Control": n.Cache, "Content-Disposition": n.Disposition} {
		if v != "" {
			h.Set(name, v)
		}
	}
	if n.ContentMD5 != "" {
		if status == 200 {
			h.Set("Content-MD5", n.ContentMD5)
		} else {
			h.Set("x-ms-content-md5", n.ContentMD5)
		}
	}
	setMetadata(c.w, n.Metadata)
	setLeaseHeaders(c.w, n.Lease, time.Now().UTC())
	if n.CopyID != "" {
		size := strconv.FormatInt(n.Size, 10)
		h.Set("x-ms-copy-id", n.CopyID)
		h.Set("x-ms-copy-status", "success")
		h.Set("x-ms-copy-source", n.CopySource)
		h.Set("x-ms-copy-progress", size+"/"+size)
		h.Set("x-ms-copy-completion-time", httpTime(n.CopyCompleted))
	}
	setCommonHeaders(c.w)
	data := n.data // what is stored is never changed, so it is sent unlocked
	return func() {
		c.w.WriteHeader(status)
		if c.r.Method != http.MethodHead {
			_ = data.read(c.w, start, end)
		}
	}
}

// ---- content ----

// put writes bytes into the file and notes that they are not on disk yet.
func (n *node) put(at int64, b []byte) {
	if len(b) == 0 {
		return
	}
	n.data = n.data.write(at, b)
	if !n.whole {
		n.pending = append(n.pending, pageRange{at, at + int64(len(b)) - 1})
	}
}

func (n *node) resize(size int64) {
	if size < n.Size {
		n.data = n.data.cut(size, n.Size)
	}
	n.Size = size
	n.forgetCopy()
}

// forgetCopy drops the record of the copy that made the file: Microsoft's
// headers are gone once the file has changed since.
func (n *node) forgetCopy() { n.CopyID, n.CopySource, n.CopyCompleted = "", "", time.Time{} }
