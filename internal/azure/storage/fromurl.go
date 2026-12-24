package storage

import (
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc64"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Where a copy's bytes come from, and the five operations that take them
// from a URL: Copy Blob From URL, Put Blob From URL, and Put Block, Put Page
// and Append Block From URL. Copy Blob itself is in copy.go.
//
// The source may be in any account THIS Nimbus holds. A URL anywhere else is
// the network, which Nimbus never calls, so it is refused by name.
//
// Who may read the source is Microsoft's, from each operation's page (read
// 2026-12-19). For Copy Blob and Copy Blob From URL, "Source blob in same
// storage account" may use the request's own credential and one "in another
// storage account" only a SAS. For the other three and Put Blob From URL
// there is no such row: "the source blob must be either public or authorized
// via a shared access signature". All five also take
// x-ms-copy-source-authorization, a bearer token for the source.
const (
	copySourceAuthHeader = "x-ms-copy-source-authorization"
	tagOptionHeader      = "x-ms-copy-source-tag-option"
	sourceMD5Header      = "x-ms-source-content-md5"
	sourceCRCHeader      = "x-ms-source-content-crc64"
)

const mib = int64(1) << 20

// The documented limits. Copy Blob From URL and Put Blob From URL answer 409
// over theirs. Append Block From URL's page gives 413; Put Block From URL's
// and Put Page From URL's give a limit and no status, so 413 is Nimbus's
// choice for those two.
const (
	copyFromURLMax   = 256 * mib
	putBlobURLMax    = 5000 * mib
	putBlockURLMax   = 100 * mib
	putPageURLMax    = 4 * mib
	appendURLMax     = 100 * mib
	appendURLMaxOld  = 4 * mib
	appendURLMaxFrom = "2022-11-02"
)

// storageCRC64 is the CRC-64 Azure storage uses (the NVMe polynomial),
// checked against Microsoft's own azure-storage-extensions package:
// compute(b"123456789") = 0xae8b14860a799888. Sent as eight little-endian
// bytes in base64.
var storageCRC64 = crc64.MakeTable(0x9A6C9329AC4BC9B5)

func crc64Header(b []byte) string {
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], crc64.Checksum(b, storageCRC64))
	return base64.StdEncoding.EncodeToString(out[:])
}

// parseCopySource reads x-ms-copy-source and finds the account it names.
// It answers the refusal itself.
func (h *Handler) parseCopySource(w http.ResponseWriter, r *http.Request) (*url.URL, *Account, bool) {
	raw := r.Header.Get(copySourceHeader)
	bad := func(code, msg string) (*url.URL, *Account, bool) {
		WriteError(w, 400, code, msg)
		return nil, nil, false
	}
	if len(raw) > 2048 {
		return bad("InvalidHeaderValue", "x-ms-copy-source may be a URL of up to 2 KiB; this copy source is "+
			strconv.Itoa(len(raw))+" bytes.")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return bad("InvalidHeaderValue",
			"x-ms-copy-source must be the URL of a blob, such as https://{account}.blob.{suffix}/{container}/{blob}; got "+raw+".")
	}
	account, svc, ok := h.sourceHost(u.Host)
	switch {
	case !ok:
		return bad("CannotVerifyCopySource", "The copy source is at "+u.Host+
			", which is outside this Nimbus. Nimbus never calls the network, so it can copy only from its own storage accounts.")
	case svc != ServiceBlob && svc != ServiceFile:
		return bad("InvalidHeaderValue",
			"x-ms-copy-source must name a blob or file endpoint ({account}.blob.{suffix}); got host "+u.Host+".")
	}
	container, blob := splitBlobPath(u.Path)
	if container == "" || blob == "" || !blobNameIsSafe(container) || !blobNameIsSafe(blob) {
		return bad("InvalidHeaderValue", "x-ms-copy-source must name a container and a blob; got path "+u.Path+".")
	}
	src := h.store.Account(account)
	if src == nil {
		WriteError(w, http.StatusNotFound, "CannotVerifyCopySource",
			"The copy source is in storage account "+account+", which does not exist.")
		return nil, nil, false
	}
	return u, src, true
}

// sourceHost reads {account}.{service}.{suffix}. Without a suffix, which only
// a test leaves out, the first two labels are taken at their word.
func (h *Handler) sourceHost(host string) (account string, svc Service, ok bool) {
	if h.Suffix != "" {
		t, ok := ParseHost(host, h.Suffix)
		return t.Account, t.Service, ok
	}
	labels := strings.Split(stripPort(strings.ToLower(host)), ".")
	if len(labels) < 2 {
		return "", "", false
	}
	return labels[0], Service(labels[1]), true
}

// readCopySource is the source as a blob, whichever service it is in.
func (h *Handler) readCopySource(w http.ResponseWriter, r *http.Request, dst *Account, ownCredential bool) (*Blob, bool) {
	b, file, ok := h.openCopySource(w, r, dst, ownCredential)
	if !ok || b != nil {
		return b, ok
	}
	// A blob holds every byte it has, so a file's holes become zeros here.
	if !withinCopyLimit(w, file.Size, putBlobURLMax) {
		return nil, false
	}
	return blobOfNode(file), true
}

// openCopySource finds, authorizes and conditions the source of a copy: a blob
// or a file in any account of this Nimbus. ownCredential says the request's own
// credential may read it when the source is in the account it is for.
func (h *Handler) openCopySource(w http.ResponseWriter, r *http.Request, dst *Account, ownCredential bool) (*Blob, *node, bool) {
	u, srcAcct, ok := h.parseCopySource(w, r)
	if !ok {
		return nil, nil, false
	}
	// Whether the caller may read it is settled before anything says it exists.
	if msg, ok := h.copySourceAuthorized(r, srcAcct, u, ownCredential && srcAcct == dst); !ok {
		WriteError(w, http.StatusForbidden, "CannotVerifyCopySource",
			"This request is not authorized to read the copy source. "+msg)
		return nil, nil, false
	}
	b, file := h.findCopySource(srcAcct, u, r.Header.Get("x-ms-source-allow-trailing-dot"))
	seen := b // what the conditions are about
	if file != nil {
		seen = &Blob{ETag: file.ETag, Modified: file.Modified}
	}
	if seen == nil {
		WriteError(w, http.StatusNotFound, "CannotVerifyCopySource",
			"The copy source "+r.Header.Get(copySourceHeader)+" does not exist.")
		return nil, nil, false
	}
	if b.copying() {
		// Nimbus's choice: no page speaks of a source that is being written.
		WriteError(w, http.StatusConflict, "PendingCopyOperation", "The copy source is itself the destination of a pending copy operation.")
		return nil, nil, false
	}
	if !checkSourceIfTags(w, r, seen) || !sourceConditionsHold(w, r, seen) {
		return nil, nil, false
	}
	return b, file, true
}

// findCopySource is the blob or the file a copy source's URL names, if any.
func (h *Handler) findCopySource(a *Account, u *url.URL, trailingDot string) (*Blob, *node) {
	container, name := splitBlobPath(u.Path)
	if h.sourceService(u) == ServiceFile {
		return nil, a.copyOfFile(container, filePath(name, trailingDot), u.Query())
	}
	return h.copySource(a, container, name, u.Query()), nil
}

// sourceService is the service a copy source's URL is in.
func (h *Handler) sourceService(u *url.URL) Service {
	_, svc, _ := h.sourceHost(u.Host)
	return svc
}

// checkSourceHash compares x-ms-source-content-md5 or -crc64 with the bytes
// taken, and puts the hash Microsoft says each answer carries on the
// response. It answers the refusal itself.
func checkSourceHash(w http.ResponseWriter, r *http.Request, data []byte) bool {
	wantMD5, wantCRC := r.Header.Get(sourceMD5Header), r.Header.Get(sourceCRCHeader)
	sum := md5.Sum(data)
	gotMD5, gotCRC := base64.StdEncoding.EncodeToString(sum[:]), crc64Header(data)
	switch {
	case wantMD5 != "" && wantCRC != "":
		// 400 is documented; the code is Nimbus's choice.
		WriteError(w, 400, "InvalidHeaderValue",
			sourceMD5Header+" and "+sourceCRCHeader+" must not both be sent for one copy source.")
		return false
	case wantMD5 != "" && wantMD5 != gotMD5:
		WriteError(w, 400, "Md5Mismatch",
			"The MD5 of the copy source is "+gotMD5+" and "+sourceMD5Header+" says "+wantMD5+".")
		return false
	case wantCRC != "" && wantCRC != gotCRC:
		// 400 is documented; the code, after Md5Mismatch, is Nimbus's.
		WriteError(w, 400, "Crc64Mismatch",
			"The CRC64 of the copy source is "+gotCRC+" and "+sourceCRCHeader+" says "+wantCRC+".")
		return false
	}
	if wantMD5 != "" {
		w.Header().Set("Content-MD5", gotMD5)
	} else {
		w.Header().Set("x-ms-content-crc64", gotCRC)
	}
	return true
}

// writeFromURL is Put Block, Put Page and Append Block From URL: the bytes of
// the source, or of x-ms-source-range in it, take the place of a body and the
// operation goes on as it does with one.
func (h *Handler) writeFromURL(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name, comp string) string {
	if !emptyBody(w, r) {
		return "from url: a body was sent"
	}
	src, ok := h.readCopySource(w, r, a, false)
	if !ok {
		return "from url: source refused"
	}
	data := src.Content
	raw := r.Header.Get("x-ms-source-range")
	if raw == "" && comp == "page" {
		WriteError(w, 400, "MissingRequiredHeader", "Put Page From URL needs x-ms-source-range, the bytes of the copy source to write.")
		return "from url: no source range"
	}
	if raw != "" {
		start, end, ok := sourceRange(raw, int64(len(data)), comp == "page")
		if !ok {
			WriteError(w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange",
				fmt.Sprintf("x-ms-source-range %s is not a range of the copy source, which has %d bytes.", raw, len(data)))
			return "from url: bad source range"
		}
		data = data[start : end+1]
	}
	limit := map[string]int64{"block": putBlockURLMax, "page": putPageURLMax, "appendblock": appendURLMax}[comp]
	if comp == "appendblock" && r.Header.Get("x-ms-version") < appendURLMaxFrom {
		limit = appendURLMaxOld
	}
	if int64(len(data)) > limit {
		WriteError(w, http.StatusRequestEntityTooLarge, "RequestBodyTooLarge",
			fmt.Sprintf("The copy source gives %d bytes and this operation takes at most %d.", len(data), limit))
		return "from url: too large"
	}
	if !checkSourceHash(w, r, data) {
		return "from url: hash"
	}
	// A copy of the bytes: a page blob is written in place, so a block staged
	// from one would otherwise change with it.
	with := r.Clone(r.Context())
	with.Header.Del(copySourceHeader)
	with.Body = io.NopCloser(bytes.NewReader(data))
	with.ContentLength = int64(len(data))
	switch comp {
	case "page":
		return h.putPage(w, with, a, c, name)
	case "appendblock":
		return h.appendBlock(w, with, a, c, name)
	}
	return h.putBlock(w, with, c, name)
}

// sourceRange reads x-ms-source-range. Put Page From URL needs both ends
// inside the source; the others clamp the last, as a read does.
func sourceRange(raw string, size int64, exact bool) (start, end int64, ok bool) {
	start, end, ok = parseRange(raw, size)
	if !ok || !exact {
		return start, end, ok
	}
	_, last, _ := strings.Cut(strings.TrimPrefix(raw, "bytes="), "-")
	want, err := strconv.ParseInt(last, 10, 64)
	return start, end, err == nil && want == end
}

// emptyBody refuses a request whose bytes are in its source and which carries
// some of its own too. Microsoft: "When the length isn't 0, the operation
// fails with the status code 400 (Bad Request)."
func emptyBody(w http.ResponseWriter, r *http.Request) bool {
	if n, _ := io.Copy(io.Discard, r.Body); n > 0 {
		WriteError(w, 400, "InvalidHeaderValue",
			"Content-Length must be 0 on a request that names a copy source: the bytes come from x-ms-copy-source.")
		return false
	}
	return true
}

// putBlobFromURL is Put Blob From URL: a new BLOCK blob with the bytes of a
// source of any type.
func (h *Handler) putBlobFromURL(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	if t := r.Header.Get("x-ms-blob-type"); t != "BlockBlob" {
		WriteError(w, 400, "InvalidHeaderValue",
			"Put Blob From URL makes a BlockBlob from its copy source; x-ms-blob-type is "+t+".")
		return "put blob from url: blob type"
	}
	if !emptyBody(w, r) {
		return "put blob from url: a body was sent"
	}
	src, ok := h.readCopySource(w, r, a, false)
	if !ok {
		return "put blob from url: source refused"
	}
	if !withinCopyLimit(w, int64(len(src.Content)), putBlobURLMax) {
		return "put blob from url: too large"
	}
	tags, ok := h.copyTags(w, r, a, src, false)
	if !ok {
		return "put blob from url: tags"
	}
	tier, ok := requestTier(w, r)
	if !ok || !checkSourceHash(w, r, src.Content) {
		return "put blob from url: refused"
	}
	if !typeHolds(w, c, name, "BlockBlob") {
		return "put blob from url: blob type"
	}
	b := &Blob{Name: name, BlobType: "BlockBlob", Content: append([]byte{}, src.Content...),
		Metadata: metadataFrom(r.Header), Tags: tags, AccessTier: tier}
	if !strings.EqualFold(r.Header.Get("x-ms-copy-source-blob-properties"), "false") {
		b.ContentType, b.Encoding, b.Language = src.ContentType, src.Encoding, src.Language
		b.CacheControl, b.Disposition, b.ContentMD5 = src.CacheControl, src.Disposition, src.ContentMD5
		// "If the application metadata is specified in the request, it's
		// stored without copying the source blob metadata."
		if len(b.Metadata) == 0 {
			b.Metadata = cloneBlob(src).Metadata
		}
	}
	applyBlobHeaders(b, r.Header)
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	h.blobEvent("BlobCreated", "PutBlob", a, c, b)
	writeBlobWriteResponse(w, b, 201)
	return ""
}

// withinCopyLimit answers the 409 Microsoft gives a source over the limit;
// the code is Nimbus's choice.
func withinCopyLimit(w http.ResponseWriter, size, limit int64) bool {
	if size <= limit {
		return true
	}
	WriteError(w, http.StatusConflict, "CopySourceTooLarge",
		fmt.Sprintf("The copy source is %d bytes and this operation copies at most %d.", size, limit))
	return false
}

// copyTags is the tag set a copy gives its destination. "Tags are not copied
// from the copy source" unless x-ms-copy-source-tag-option is COPY, which
// needs leave to read the source's tags and cannot be sent with x-ms-tags.
func (h *Handler) copyTags(w http.ResponseWriter, r *http.Request, dst *Account, src *Blob, ownCredential bool) (map[string]string, bool) {
	tags, ok := requestTags(w, r)
	if !ok {
		return nil, false
	}
	switch opt := r.Header.Get(tagOptionHeader); opt {
	case "", "REPLACE":
		return tags, true
	case "COPY": // "case-sensitive"
	default:
		WriteError(w, 400, "InvalidHeaderValue", tagOptionHeader+" must be REPLACE or COPY for a copy; got "+opt+".")
		return nil, false
	}
	if tags != nil {
		// 409 is documented; the code is Nimbus's choice.
		WriteError(w, http.StatusConflict, "InvalidHeaderValue",
			tagOptionHeader+": COPY cannot be sent with x-ms-tags: the copy's tags come from one or the other.")
		return nil, false
	}
	u, srcAcct, ok := h.parseCopySource(w, r)
	if !ok {
		return nil, false
	}
	u.RawQuery = strings.TrimPrefix(u.RawQuery+"&comp=tags", "&")
	if msg, ok := h.copySourceAuthorized(r, srcAcct, u, ownCredential && srcAcct == dst); !ok {
		WriteError(w, http.StatusForbidden, "CannotVerifyCopySource",
			"This request is not authorized to read the tags of the copy source. "+msg)
		return nil, false
	}
	return cloneBlob(src).Tags, true
}

// requestTier reads x-ms-access-tier, "" when absent.
func requestTier(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw := r.Header.Get("x-ms-access-tier")
	if raw == "" {
		return "", true
	}
	tier := canonicalTier(raw)
	if tier == "" {
		WriteError(w, 400, "InvalidHeaderValue", "x-ms-access-tier "+raw+" is not a tier Nimbus accepts.")
		return "", false
	}
	return tier, true
}
