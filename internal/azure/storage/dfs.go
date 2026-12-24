package storage

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The Data Lake Storage endpoint, {account}.dfs.{suffix}.
//
// It is a second door into the same containers: a filesystem is a container
// and a path is a blob, so what one endpoint writes the other reads. What it
// adds is what a filesystem has and a key-value store has not -- directories,
// appends that are flushed, renames, and owners and ACLs -- and all but the
// second of those need the account's hierarchical namespace.
//
// The requests are the ones azure-storage-file-datalake 12.26.1, az 2.90.0 and
// azurerm 4.81.0 send, measured 2026-12-19, and the status codes and error
// codes are from the pages under
// learn.microsoft.com/rest/api/storageservices/datalakestoragegen2, read the
// same day, except where a comment says the choice is Nimbus's.

const renameSourceHeader = "x-ms-rename-source"

// serveDFS routes one request. dfsOperation (dfsauth.go) mirrors it.
func (h *Handler) serveDFS(w http.ResponseWriter, r *http.Request, a *Account, hns bool) string {
	q := r.URL.Query()
	fs, path := splitBlobPath(r.URL.Path)
	path = strings.Trim(path, "/")
	if fs == "" {
		if r.Method == http.MethodGet && q.Get("resource") == "account" {
			return h.dfsListFilesystems(w, q.Get("prefix"), q.Get("continuation"), q.Get("maxResults"), a)
		}
		return dfsUnsupported(w, r)
	}
	if comp := q.Get("comp"); comp == "expiry" || comp == "undelete" && !hns {
		return refuseExpiry(w, comp)
	}
	if changeFeedRefuses(w, r, fs) {
		return "dfs: the change feed is read-only"
	}
	if path == "" && q.Get("resource") == "filesystem" {
		return h.dfsFilesystem(w, r, a, fs, hns)
	}
	// The account's keep rules, and letting go of what has been kept long
	// enough, as every blob request does (softdelete.go).
	h.ready(a, fs)
	c := a.Container(fs)
	if c == nil {
		filesystemNotFound(w)
		return ""
	}
	switch r.Method {
	case http.MethodPut, http.MethodPatch, http.MethodDelete:
		if copyPending(w, c, path, r.Method == http.MethodDelete) {
			return "dfs: a copy is pending"
		}
	}
	action := q.Get("action")
	if !hns {
		// Microsoft says of each of these "Hierarchical Namespace must be
		// enabled for the account" and names no code.
		if why := needsHNS(r, action); why != "" {
			WriteError(w, 400, "HierarchicalNamespaceNotEnabled",
				why+" needs an account with a hierarchical namespace (isHnsEnabled).")
			return "dfs: no hierarchical namespace"
		}
	}
	if r.Method == http.MethodPut && q.Get("comp") == "undelete" {
		return h.undeletePath(w, r, a, c, path)
	}
	if r.Method == http.MethodPut {
		if src := r.Header.Get(renameSourceHeader); src != "" {
			return h.dfsRename(w, r, a, c, path, src)
		}
		return h.dfsCreate(w, r, a, c, path)
	}

	var b *Blob
	if path == "" {
		if hns {
			b = c.rootPath()
		}
	} else {
		b = c.Blob(path)
	}
	if b == nil {
		pathNotFound(w)
		return ""
	}
	if !conditionsHold(w, r, b) {
		return "dfs: condition not met"
	}
	switch r.Method {
	case http.MethodGet:
		if b.dir {
			WriteError(w, http.StatusConflict, "ResourceTypeMismatch", "A directory has no content to read.")
			return "dfs: read of a directory"
		}
		return h.dfsRead(w, r, a, c, b, true)
	case http.MethodHead:
		if action == "getAccessControl" {
			w.Header().Set("x-ms-acl", b.posix.ACL)
		}
		return h.dfsRead(w, r, a, c, b, action == "")
	case http.MethodPost:
		if path == "" {
			break
		}
		return h.leaseOp(w, r, a, pathLease{blobLease{c: c, b: b}})
	case http.MethodDelete:
		if path == "" {
			break
		}
		return h.dfsDelete(w, r, a, c, b)
	case http.MethodPatch:
		switch action {
		case "append", "flush", "setProperties":
			if path == "" {
				return dfsUnsupported(w, r)
			}
			if !checkLeaseForWrite(w, r, pathLease{blobLease{c: c, b: b}}) {
				return "dfs: write without the lease"
			}
			if v := r.Header.Get("x-ms-lease-action"); v != "" {
				WriteError(w, 400, "UnsupportedHeader", "Nimbus does not take x-ms-lease-action on "+action+". Lease the path with Path - Lease.")
				return "dfs: lease action on " + action
			}
			if action == "setProperties" {
				return h.dfsSetProperties(w, r, a, c, b)
			}
			return h.dfsWrite(w, r, a, c, b, action)
		case "setAccessControl":
			if path != "" && !checkLeaseForWrite(w, r, pathLease{blobLease{c: c, b: b}}) {
				return "dfs: write without the lease"
			}
			return h.dfsSetACL(w, r, a, c, path, b)
		case "setAccessControlRecursive":
			return h.dfsSetACLRecursive(w, r, a, c, path, b)
		}
	}
	return dfsUnsupported(w, r)
}

// pathLease is a blob's lease with the dfs endpoint's error code.
type pathLease struct{ blobLease }

func (pathLease) mismatchCode() string { return "LeaseIdMismatch" }

func dfsUnsupported(w http.ResponseWriter, r *http.Request) string {
	WriteError(w, 400, "InvalidUri", "Nimbus does not serve this Data Lake Storage operation: "+r.Method+" "+r.URL.RequestURI())
	return "dfs: unsupported " + r.Method + queryNote(r)
}

func refuseExpiry(w http.ResponseWriter, comp string) string {
	what := map[string]string{"expiry": "File expiry", "undelete": "Undeleting a path"}[comp]
	WriteError(w, 400, "UnsupportedQueryParameter", what+" (comp="+comp+") is not implemented by Nimbus.")
	return "refused: " + comp
}

// needsHNS names what a request asks for that plain blobs do not have.
func needsHNS(r *http.Request, action string) string {
	q := r.URL.Query()
	switch {
	case r.Header.Get(renameSourceHeader) != "":
		return "Renaming a path"
	case r.Method == http.MethodPut && q.Get("resource") == "directory":
		return "A directory"
	case strings.Contains(strings.ToLower(action), "accesscontrol"):
		return "Access control"
	}
	if r.Method == http.MethodPut {
		for _, hdr := range []string{"x-ms-acl", "x-ms-permissions", "x-ms-umask", "x-ms-owner", "x-ms-group"} {
			if r.Header.Get(hdr) != "" {
				return hdr
			}
		}
	}
	return ""
}

func filesystemNotFound(w http.ResponseWriter) {
	WriteError(w, 404, "FilesystemNotFound", "The specified filesystem does not exist.")
}

func pathNotFound(w http.ResponseWriter) {
	WriteError(w, 404, "PathNotFound", "The specified path does not exist.")
}

// --- filesystems -----------------------------------------------------------

func (h *Handler) dfsListFilesystems(w http.ResponseWriter, prefix, after, max string, a *Account) string {
	type item struct {
		Name     string `json:"name"`
		Modified string `json:"lastModified"`
		ETag     string `json:"eTag"`
	}
	out := []item{}
	n, ok := pathPage(w, max)
	if !ok {
		return "dfs: bad maxResults"
	}
	for _, c := range a.Containers() {
		if c.Name == ChangeFeedContainer || !strings.HasPrefix(c.Name, prefix) || c.Name <= decodeToken(after) {
			continue
		}
		if len(out) == n {
			w.Header().Set("x-ms-continuation", encodeToken(out[n-1].Name))
			break
		}
		out = append(out, item{c.Name, httpTime(c.Modified), c.ETag})
	}
	writeDFSJSON(w, map[string]any{"filesystems": out})
	return ""
}

func (h *Handler) dfsFilesystem(w http.ResponseWriter, r *http.Request, a *Account, name string, hns bool) string {
	c := a.Container(name)
	if c == nil && r.Method != http.MethodPut {
		filesystemNotFound(w)
		return ""
	}
	done := func(status int) string {
		w.Header().Set("ETag", c.ETag)
		w.Header().Set("Last-Modified", httpTime(c.Modified))
		setCommonHeaders(w)
		w.WriteHeader(status)
		return ""
	}
	if c != nil && (r.Method == http.MethodPatch || r.Method == http.MethodDelete || r.Method == http.MethodHead) &&
		!conditionsHold(w, r, &Blob{ETag: c.ETag, Modified: c.Modified}) {
		return "dfs: condition not met"
	}
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		meta, ok := properties(w, r)
		if !ok {
			return "dfs: bad x-ms-properties"
		}
		w.Header().Set("x-ms-namespace-enabled", strconv.FormatBool(hns))
		if r.Method == http.MethodPut {
			var made bool
			if c, made = a.CreateContainer(name, meta, ""); !made {
				WriteError(w, 409, "FilesystemAlreadyExists", "The specified filesystem already exists.")
				return ""
			}
			h.changed(a.Name, name, "create")
			h.persist(a)
			return done(201)
		}
		c.mu.Lock()
		c.Metadata, c.ETag, c.Modified = meta, newETag(), time.Now().UTC()
		c.mu.Unlock()
		h.persist(a)
		return done(200)
	case http.MethodDelete:
		if !checkLeaseForWrite(w, r, containerLeased{c: c}) {
			return "dfs: delete without the lease"
		}
		h.RemoveContainer(a, name)
		h.changed(a.Name, name, "delete")
		setCommonHeaders(w)
		w.WriteHeader(202)
		return ""
	case http.MethodHead:
		w.Header().Set("x-ms-namespace-enabled", strconv.FormatBool(hns))
		w.Header().Set("x-ms-properties", propertiesHeader(c.Metadata))
		return done(200)
	case http.MethodGet:
		return h.dfsListPaths(w, r, c, hns)
	}
	return dfsUnsupported(w, r)
}

// listedPath is one entry of List Paths. Azure sends every value as a string,
// the size and the flag included; the SDKs read either.
type listedPath struct {
	Name        string `json:"name"`
	IsDirectory string `json:"isDirectory,omitempty"`
	Length      string `json:"contentLength"`
	ETag        string `json:"etag"`
	Modified    string `json:"lastModified"`
	Owner       string `json:"owner,omitempty"`
	Group       string `json:"group,omitempty"`
	Permissions string `json:"permissions,omitempty"`
}

func (h *Handler) dfsListPaths(w http.ResponseWriter, r *http.Request, c *Container, hns bool) string {
	q := r.URL.Query()
	recursive, err := strconv.ParseBool(q.Get("recursive"))
	if err != nil {
		WriteError(w, 400, "MissingRequiredQueryParameter", "List Paths needs recursive=true or recursive=false.")
		return "dfs: no recursive"
	}
	n, ok := pathPage(w, q.Get("maxResults"))
	if !ok {
		return "dfs: bad maxResults"
	}
	dir := strings.Trim(q.Get("directory"), "/")
	blobs := c.under(dir)
	if dir != "" {
		// A plain account's directory is only a prefix, so it is there when
		// something is under it.
		if b := c.Blob(dir); hns && (b == nil || !b.dir) || !hns && len(blobs) == 0 {
			pathNotFound(w)
			return ""
		}
		dir += "/"
	}
	from := q.Get("beginFrom")
	if from != "" && !recursive && strings.Contains(strings.Trim(from, "/"), "/") {
		WriteError(w, 400, "InvalidQueryParameterValue", "beginFrom may name only one level when recursive is false.")
		return "dfs: bad beginFrom"
	}
	after := decodeToken(q.Get("continuation"))
	out := []listedPath{}
	seen := map[string]bool{}
	for _, b := range blobs {
		b, rest := b, strings.TrimPrefix(b.Name, dir)
		if !recursive {
			if i := strings.Index(rest, "/"); i >= 0 {
				if hns {
					continue // its directory is listed in its own right
				}
				b = &Blob{Name: dir + rest[:i], dir: true, ETag: b.ETag, Modified: b.Modified}
			}
		}
		if seen[b.Name] || slashFirst(b.Name) <= slashFirst(after) && after != "" ||
			from != "" && slashFirst(b.Name) < slashFirst(dir+strings.Trim(from, "/")) {
			continue
		}
		seen[b.Name] = true
		if len(out) == n {
			w.Header().Set("x-ms-continuation", encodeToken(out[n-1].Name))
			break
		}
		p := listedPath{Name: b.Name, Length: strconv.Itoa(len(b.Content)),
			ETag: strings.Trim(b.ETag, `"`), Modified: httpTime(b.Modified)}
		if b.dir {
			p.IsDirectory = "true"
		}
		if b.posix != nil {
			p.Owner, p.Group, p.Permissions = b.posix.Owner, b.posix.Group, b.posix.permissions()
		}
		out = append(out, p)
	}
	w.Header().Set("ETag", c.ETag)
	w.Header().Set("Last-Modified", httpTime(c.Modified))
	writeDFSJSON(w, map[string]any{"paths": out})
	return ""
}

// pathPage reads maxResults: "If omitted or greater than 5,000, the response
// will include up to 5,000 items."
func pathPage(w http.ResponseWriter, v string) (int, bool) {
	if v == "" {
		return 5000, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		WriteError(w, 400, "OutOfRangeQueryParameterValue", "maxResults must be 1 or more; got "+strconv.Quote(v)+".")
		return 0, false
	}
	if n > 5000 {
		n = 5000
	}
	return n, true
}

// A continuation token is the last name answered.
func encodeToken(name string) string { return base64.URLEncoding.EncodeToString([]byte(name)) }
func decodeToken(v string) string {
	b, _ := base64.URLEncoding.DecodeString(v)
	return string(b)
}

// --- create ----------------------------------------------------------------

func (h *Handler) dfsCreate(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	dir := false
	switch v := r.URL.Query().Get("resource"); v {
	case "directory":
		dir = true
	case "file":
	case "":
		WriteError(w, 400, "MissingRequiredQueryParameter", "Path - Create needs resource=file, resource=directory or x-ms-rename-source.")
		return "dfs: no resource"
	default:
		WriteError(w, 400, "InvalidQueryParameterValue", "resource must be file or directory; got "+strconv.Quote(v)+".")
		return "dfs: bad resource"
	}
	if !emptyDFSBody(w, r) {
		return "dfs: a body on create"
	}
	for _, hdr := range []string{"x-ms-expiry-option", "x-ms-expiry-time"} {
		if r.Header.Get(hdr) != "" {
			WriteError(w, 400, "UnsupportedHeader", "File expiry ("+hdr+") is not implemented by Nimbus.")
			return "dfs: expiry"
		}
	}
	if !goodPath(name) {
		WriteError(w, 400, "InvalidResourceName", "A path has no empty, . or .. element; got "+strconv.Quote(name)+".")
		return "dfs: bad name"
	}
	old := c.Blob(name)
	if old != nil && old.dir != dir || c.blockedBy(name) != "" {
		pathConflict(w)
		return "dfs: path conflict"
	}
	if old != nil && strings.TrimSpace(r.Header.Get("If-None-Match")) == "*" {
		// "To fail if the destination already exists, use a conditional
		// request with If-None-Match: "*"" -- and the page's code for a path
		// that exists is this one, 409, where the blob endpoint says 412.
		WriteError(w, 409, "PathAlreadyExists", "The specified path already exists.")
		return "dfs: path exists"
	}
	if !conditionsHold(w, r, old) {
		return "dfs: condition not met"
	}
	if old != nil && !checkLeaseForWrite(w, r, pathLease{blobLease{c: c, b: old}}) {
		return "dfs: create without the lease"
	}
	meta, ok := properties(w, r)
	if !ok {
		return "dfs: bad x-ms-properties"
	}
	lease, ok := createLease(w, r)
	if !ok {
		return "dfs: bad lease"
	}
	b := &Blob{Name: name, BlobType: "BlockBlob", Metadata: meta, dir: dir, dfs: true, Lease: lease}
	if c.hns.Load() {
		if b.posix, ok = requestPosix(w, r, c.parentPosix(name), dir); !ok {
			return "dfs: bad access control header"
		}
	}
	applyPathHeaders(b, r.Header, false)
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	if !dir {
		h.blobEvent("BlobCreated", "CreateFile", a, c, b)
	}
	writePathResponse(w, b, 201)
	return ""
}

// parentPosix is the nearest directory above that is there; hold makes the
// ones between, each inheriting from the one above it, so the answer is the
// same default ACL either way.
func (c *Container) parentPosix(name string) *posix {
	for p := parentOf(name); p != ""; p = parentOf(p) {
		if b := c.Blob(p); b != nil && b.posix != nil {
			return b.posix
		}
	}
	return c.rootPath().posix
}

// createLease is the lease a create may take: x-ms-proposed-lease-id and
// x-ms-lease-duration.
func createLease(w http.ResponseWriter, r *http.Request) (*Lease, bool) {
	id, v := r.Header.Get("x-ms-proposed-lease-id"), r.Header.Get("x-ms-lease-duration")
	if id == "" && v == "" {
		return nil, true
	}
	n, err := strconv.Atoi(v)
	if id == "" || err != nil || n != -1 && (n < 15 || n > 60) {
		WriteError(w, 400, "InvalidHeaderValue", "A lease on create needs x-ms-proposed-lease-id and an x-ms-lease-duration of 15 to 60 seconds, or -1.")
		return nil, false
	}
	return &Lease{ID: id, Duration: n, Acquired: time.Now().UTC()}, true
}

func pathConflict(w http.ResponseWriter) {
	WriteError(w, 409, "PathConflict",
		"The specified path, or an element of the path, exists and its resource type is invalid for this operation.")
}

func emptyDFSBody(w http.ResponseWriter, r *http.Request) bool {
	if n, _ := io.CopyN(io.Discard, r.Body, 1); n > 0 {
		WriteError(w, 400, "ContentLengthMustBeZero", "The Content-Length request header must be zero.")
		return false
	}
	return true
}

// applyPathHeaders stores the content settings. x-ms-content-md5 is the one
// whose absence means something on a flush or a set properties: "If this
// property is not specified on the request, then the property will be cleared".
func applyPathHeaders(b *Blob, h http.Header, update bool) {
	for hdr, field := range map[string]*string{
		"x-ms-content-type": &b.ContentType, "x-ms-cache-control": &b.CacheControl,
		"x-ms-content-encoding": &b.Encoding, "x-ms-content-language": &b.Language,
		"x-ms-content-disposition": &b.Disposition, "x-ms-content-md5": &b.ContentMD5,
	} {
		if v := h.Get(hdr); v != "" || update && field == &b.ContentMD5 {
			*field = v
		}
	}
}

func writePathResponse(w http.ResponseWriter, b *Blob, status int) {
	w.Header().Set("ETag", b.ETag)
	w.Header().Set("Last-Modified", httpTime(b.Modified))
	w.Header().Set("Content-Length", "0")
	w.Header().Set("x-ms-request-server-encrypted", "true")
	setCommonHeaders(w)
	w.WriteHeader(status)
}

// --- read ------------------------------------------------------------------

func (h *Handler) dfsRead(w http.ResponseWriter, r *http.Request, a *Account, c *Container, b *Blob, user bool) string {
	if user {
		w.Header().Set("x-ms-properties", propertiesHeader(b.Metadata))
	}
	w.Header().Set("x-ms-resource-type", resourceType(b))
	v := *b
	v.Metadata, v.CopyID = nil, "" // the blob endpoint's way of saying it
	return h.getBlob(w, r, a, c, &v)
}

// properties reads x-ms-properties: "n1=v1, n2=v2, ...", each value base64. They
// are the blob endpoint's metadata, unencoded there.
func properties(w http.ResponseWriter, r *http.Request) (map[string]string, bool) {
	out := map[string]string{}
	raw := r.Header.Get("x-ms-properties")
	if strings.TrimSpace(raw) == "" {
		return out, true
	}
	for _, part := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if k == "" {
			WriteError(w, 400, "InvalidPropertyName", "A property name cannot be empty.")
			return nil, false
		}
		val, err := base64.StdEncoding.DecodeString(v)
		if !ok || err != nil {
			WriteError(w, 400, "InvalidHeaderValue", "x-ms-properties: the value of "+strconv.Quote(k)+" is not base64.")
			return nil, false
		}
		out[k] = string(val)
	}
	return out, true
}

func propertiesHeader(meta map[string]string) string {
	var parts []string
	for k, v := range meta {
		parts = append(parts, k+"="+base64.StdEncoding.EncodeToString([]byte(v)))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// --- append and flush ------------------------------------------------------

// dfsWrite is the two halves of a write. An append is kept aside and reads see
// nothing of it; a flush at the position the data reaches makes it the file.
func (h *Handler) dfsWrite(w http.ResponseWriter, r *http.Request, a *Account, c *Container, b *Blob, action string) string {
	if b.dir {
		pathConflict(w)
		return "dfs: write to a directory"
	}
	if !b.dfs {
		WriteError(w, 409, "InvalidFlushOperation",
			"The resource was created or modified by the Blob Service API and cannot be written to by the Data Lake Storage Service API.")
		return "dfs: a blob endpoint's file"
	}
	q := r.URL.Query()
	raw := q.Get("position")
	pos, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || pos < 0 {
		WriteError(w, 400, "InvalidQueryParameterValue", action+" needs a position, zero or more; got "+strconv.Quote(raw)+".")
		return "dfs: bad position"
	}
	if r.Header.Get("x-ms-structured-body") != "" {
		WriteError(w, 400, "UnsupportedHeader", "Nimbus does not read structured bodies (x-ms-structured-body).")
		return "dfs: structured body"
	}
	if action == "append" {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			WriteError(w, 400, "InvalidInput", "The request body could not be read.")
			return ""
		}
		if !checkBodyHash(w, r, data) {
			return "dfs: hash"
		}
		if pos < int64(len(b.Content)) {
			WriteError(w, 400, "InvalidQueryParameterValue", "position "+raw+" is inside what the file already holds ("+
				strconv.Itoa(len(b.Content))+" bytes): an append only extends it.")
			return "dfs: append inside the file"
		}
		c.stage(b, pos, data)
		if !strings.EqualFold(q.Get("flush"), "true") {
			setCommonHeaders(w)
			w.Header().Set("Content-Length", "0")
			w.Header().Set("x-ms-request-server-encrypted", "true")
			w.WriteHeader(202)
			return ""
		}
		pos += int64(len(data))
	} else if !emptyDFSBody(w, r) {
		return "dfs: a body on flush"
	}
	if !c.flush(b, pos, strings.EqualFold(q.Get("retainUncommittedData"), "true")) {
		WriteError(w, 400, "InvalidFlushPosition",
			"The uploaded data is not contiguous or the position query parameter value is not equal to the length of the file after appending the uploaded data.")
		return "dfs: bad flush position"
	}
	status := 202
	if action == "flush" {
		status = 200
		c.mu.Lock()
		applyPathHeaders(b, r.Header, true)
		c.mu.Unlock()
	}
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	if strings.EqualFold(q.Get("close"), "true") {
		h.blobEvent("BlobCreated", "FlushWithClose", a, c, b)
	}
	writePathResponse(w, b, status)
	return ""
}

func (c *Container) stage(b *Blob, pos int64, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b.staged == nil {
		b.staged = map[int64][]byte{}
	}
	b.staged[pos] = data
}

// flush makes the appended data up to pos the file, and reports whether it
// reaches exactly there.
func (c *Container) flush(b *Blob, pos int64, retain bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	content := append([]byte{}, b.Content...)
	for int64(len(content)) < pos {
		next, ok := b.staged[int64(len(content))]
		if !ok || len(next) == 0 {
			return false
		}
		content = append(content, next...)
	}
	if int64(len(content)) != pos {
		return false
	}
	if retain {
		for at := range b.staged {
			if at < pos {
				delete(b.staged, at)
			}
		}
	} else {
		b.staged = nil
	}
	b.Content, b.ETag, b.Modified = content, newETag(), time.Now().UTC()
	return true
}

func (h *Handler) dfsSetProperties(w http.ResponseWriter, r *http.Request, a *Account, c *Container, b *Blob) string {
	meta, ok := properties(w, r)
	if !ok {
		return "dfs: bad x-ms-properties"
	}
	c.mu.Lock()
	b.Metadata = meta
	applyPathHeaders(b, r.Header, true)
	b.ETag, b.Modified = newETag(), time.Now().UTC()
	c.mu.Unlock()
	h.persist(a)
	writePathResponse(w, b, 200)
	return ""
}

// --- access control --------------------------------------------------------

func (h *Handler) dfsSetACL(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string, b *Blob) string {
	p := b.posix
	pv, av := r.Header.Get("x-ms-permissions"), r.Header.Get("x-ms-acl")
	bad := func(hdr, why string) string {
		WriteError(w, 400, "InvalidHeaderValue", hdr+": "+why)
		return "dfs: bad " + hdr
	}
	switch {
	case pv != "" && av != "":
		return bad("x-ms-acl", "it cannot be sent with x-ms-permissions.")
	case pv != "":
		m, ok := parseMode(strings.TrimSuffix(pv, "+"))
		if !ok {
			return bad("x-ms-permissions", strconv.Quote(pv)+" is neither rwxr-x--- nor four octal digits.")
		}
		p = p.chmod(m)
	case av != "":
		es, err := parseACL(av, true)
		if err == nil {
			p, err = replaceACL(p, es, b.dir, true)
		}
		if err != nil {
			return bad("x-ms-acl", err.Error()+".")
		}
	case !changesOwner(r):
		WriteError(w, 400, "MissingRequiredHeader", "setAccessControl needs x-ms-owner, x-ms-group, x-ms-permissions or x-ms-acl.")
		return "dfs: nothing to set"
	}
	c.setPosix(name, p.chown(r.Header.Get("x-ms-owner"), r.Header.Get("x-ms-group")))
	h.persist(a)
	writePathResponse(w, b, 200)
	return ""
}

// dfsSetACLRecursive changes a path and everything under it, a page at a time:
// "up to 2,000 items", the continuation being the last path changed.
func (h *Handler) dfsSetACLRecursive(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string, b *Blob) string {
	q := r.URL.Query()
	how := q.Get("mode")
	if how != "set" && how != "modify" && how != "remove" {
		WriteError(w, 400, "InvalidQueryParameterValue", "mode must be set, modify or remove; got "+strconv.Quote(how)+".")
		return "dfs: bad mode"
	}
	es, err := parseACL(r.Header.Get("x-ms-acl"), how != "remove")
	if err != nil {
		WriteError(w, 400, "InvalidHeaderValue", "x-ms-acl: "+err.Error()+".")
		return "dfs: bad acl"
	}
	max := 2000
	if v := q.Get("maxRecords"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			WriteError(w, 400, "OutOfRangeQueryParameterValue", "maxRecords must be 1 or more; got "+strconv.Quote(v)+".")
			return "dfs: bad maxRecords"
		}
		if n < max {
			max = n
		}
	}
	all := append([]*Blob{b}, c.under(name)...)
	token := q.Get("continuation")
	dirs, files, last := 0, 0, ""
	for _, p := range all {
		if token != "" && slashFirst(p.Name) <= slashFirst(decodeToken(token)) {
			continue
		}
		if dirs+files == max {
			w.Header().Set("x-ms-continuation", encodeToken(last))
			break
		}
		next, err := changeACL(p.posix, how, es, p.dir)
		if err != nil {
			// The entries themselves are at fault, so the first path says so
			// and nothing has changed.
			WriteError(w, 400, "InvalidHeaderValue", "x-ms-acl: "+err.Error()+".")
			return "dfs: bad acl"
		}
		c.setPosix(p.Name, next)
		last = p.Name
		if p.dir {
			dirs++
		} else {
			files++
		}
	}
	h.persist(a)
	writeDFSJSON(w, map[string]any{"directoriesSuccessful": dirs, "filesSuccessful": files,
		"failureCount": 0, "failedEntries": []any{}})
	return ""
}

// --- delete ----------------------------------------------------------------

// dfsDelete deletes a file, or a directory with everything under it. One
// request does it all, so there is never a continuation.
func (h *Handler) dfsDelete(w http.ResponseWriter, r *http.Request, a *Account, c *Container, b *Blob) string {
	if !checkLeaseForWrite(w, r, pathLease{blobLease{c: c, b: b}}) {
		return "dfs: delete without the lease"
	}
	gone := []*Blob{b}
	if b.dir {
		inside := c.under(b.Name)
		if len(inside) > 0 && !strings.EqualFold(r.URL.Query().Get("recursive"), "true") {
			WriteError(w, 409, "DirectoryNotEmpty", "The recursive query parameter value must be true to delete a non-empty directory.")
			return "dfs: directory not empty"
		}
		gone = append(gone, inside...)
	}
	now := time.Now().UTC()
	for _, p := range gone[1:] {
		if p.Lease.held(now) {
			WriteError(w, 412, "LeaseIdMissing", "There is currently a lease on "+p.Name+", which is in this directory.")
			return "dfs: a leased path inside"
		}
	}
	for _, p := range gone {
		// Nimbus's choice, and the blob endpoint's rule: snapshots are not
		// thrown away by a request that did not mention them.
		if len(c.Snapshots(p.Name)) > 0 {
			WriteError(w, 409, "SnapshotsPresent", p.Name+" has snapshots. Delete them through the blob endpoint first.")
			return "dfs: snapshots present"
		}
	}
	var inside []string
	for _, p := range gone[1:] {
		inside = append(inside, p.Name)
	}
	c.removeTree(b.Name, inside)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	if !b.dir {
		h.blobEvent("BlobDeleted", "DeleteFile", a, c, b)
	}
	setCommonHeaders(w)
	w.WriteHeader(200)
	return ""
}

// --- JSON ------------------------------------------------------------------

// dfsWriter marks a response as the dfs endpoint's, whose errors are JSON and
// speak of filesystems and paths.
type dfsWriter struct{ http.ResponseWriter }

var dfsCodes = map[string][2]string{
	"ContainerNotFound":                     {"FilesystemNotFound", "The specified filesystem does not exist."},
	"ContainerAlreadyExists":                {"FilesystemAlreadyExists", "The specified filesystem already exists."},
	"BlobNotFound":                          {"PathNotFound", "The specified path does not exist."},
	"LeaseIdMismatchWithContainerOperation": {"LeaseIdMismatch", ""},
}

func (d *dfsWriter) writeError(status int, code, message string) {
	if t, ok := dfsCodes[code]; ok {
		if code = t[0]; t[1] != "" {
			message = t[1]
		}
	}
	w := d.ResponseWriter
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	w.Header().Set("x-ms-error-code", code)
	setCommonHeaders(w)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func writeDFSJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	setCommonHeaders(w)
	w.WriteHeader(200)
	_ = json.NewEncoder(w).Encode(v)
}

// checkBodyHash compares the hash a client sent with the bytes that came.
func checkBodyHash(w http.ResponseWriter, r *http.Request, data []byte) bool {
	sum := md5.Sum(data)
	if want := r.Header.Get("Content-MD5"); want != "" && want != base64.StdEncoding.EncodeToString(sum[:]) {
		WriteError(w, 400, "Md5Mismatch", "The MD5 value specified in the request did not match the MD5 value calculated by the server.")
		return false
	}
	if want := r.Header.Get("x-ms-content-crc64"); want != "" && want != crc64Header(data) {
		WriteError(w, 400, "Crc64Mismatch", "The CRC64 value specified in the request did not match the CRC64 value calculated by the server.")
		return false
	}
	return true
}
